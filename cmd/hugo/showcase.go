package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
	rostershowcase "github.com/hugo-ai/hugo/internal/roster/showcase"
)

func init() {
	registerCommand(newShowcaseCommand)
}

func newShowcaseCommand(deps *core.Deps) *cobra.Command {
	root := &cobra.Command{
		Use:                "showcase",
		Short:              "List, plan, and create the hugo.smldev.net showcase bot task templates",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo showcase: unknown subcommand (valid: list, show, plan, create)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo showcase: invalid flag"}
	})
	root.AddCommand(
		newShowcaseListCommand(deps),
		newShowcaseShowCommand(deps),
		newShowcasePlanCommand(deps),
		newShowcaseCreateCommand(deps),
	)
	return root
}

func showcaseSubcommand(use, short string, nargs int, run func(cmd *cobra.Command, args []string) error) *cobra.Command {
	name := strings.Fields(use)[0]
	cmd := &cobra.Command{
		Use:                use,
		Short:              short,
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != nargs {
				return &core.UsageError{Msg: "usage: hugo showcase " + use}
			}
			return nil
		},
		RunE: run,
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo showcase " + name + ": invalid flag"}
	})
	return cmd
}

func showcaseClient(cmd *cobra.Command, deps *core.Deps) (*gen.ClientWithResponses, error) {
	target, err := deps.ResolveTarget(true, true)
	if err != nil {
		return nil, err
	}
	client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
	return client, err
}

func newShowcaseListCommand(deps *core.Deps) *cobra.Command {
	var realm string
	cmd := showcaseSubcommand("list", "List showcase templates in website order", 0, func(cmd *cobra.Command, _ []string) error {
		params := &gen.ListShowcaseTemplatesParams{}
		if r := strings.TrimSpace(realm); r != "" {
			parsed, err := rostershowcase.ParseRealm(r)
			if err != nil {
				return &core.UsageError{Msg: "hugo showcase list: --realm must be at_home, at_work, for_builders, or for_founders"}
			}
			sr := gen.ShowcaseRealm(parsed)
			params.Realm = &sr
		}
		client, err := showcaseClient(cmd, deps)
		if err != nil {
			return err
		}
		resp, err := client.ListShowcaseTemplatesWithResponse(cmd.Context(), params)
		if err != nil {
			return fmt.Errorf("list showcase templates: %w", err)
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return core.FormatAPIError("list showcase templates", resp.StatusCode(), resp.Body, nil)
		}
		if jsonOutput(deps) {
			return core.WriteJSON(stdoutOf(deps), resp.JSON200)
		}
		tw := tabwriter.NewWriter(stdoutOf(deps), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tREALM\tHEADLINE\tBOTS\tROUTINES")
		for _, it := range resp.JSON200.Items {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\n", it.Id, it.Realm, it.Headline, it.BotCount, it.RoutineCount)
		}
		return tw.Flush()
	})
	cmd.Flags().StringVar(&realm, "realm", "", "Filter by realm: at_home, at_work, for_builders, for_founders")
	return cmd
}

func newShowcaseShowCommand(deps *core.Deps) *cobra.Command {
	return showcaseSubcommand("show <template>", "Show a showcase template", 1, func(cmd *cobra.Command, args []string) error {
		client, err := showcaseClient(cmd, deps)
		if err != nil {
			return err
		}
		resp, err := client.GetShowcaseTemplateWithResponse(cmd.Context(), strings.TrimSpace(args[0]))
		if err != nil {
			return fmt.Errorf("get showcase template: %w", err)
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			return core.FormatAPIError("get showcase template", resp.StatusCode(), resp.Body, nil)
		}
		tpl := resp.JSON200
		if jsonOutput(deps) {
			return core.WriteJSON(stdoutOf(deps), tpl)
		}
		w := stdoutOf(deps)
		_, _ = fmt.Fprintf(w, "%s (%s): %s\n%s\n\n", tpl.Id, tpl.Realm, tpl.Headline, tpl.Summary)
		for _, b := range tpl.Bots {
			_, _ = fmt.Fprintf(w, "bot      %s  %s  approval=%s\n", b.Key, b.Name, b.ApprovalMode)
		}
		for _, r := range tpl.Routines {
			_, _ = fmt.Fprintf(w, "routine  %s  bot=%s  triggers=%d  steps=%d\n", r.Key, r.Bot, len(r.Triggers), stepCount(r.Steps))
		}
		for _, t := range tpl.Tools {
			_, _ = fmt.Fprintf(w, "tool     %s  kind=%s\n", t.Name, t.Kind)
		}
		for _, v := range tpl.Variables {
			_, _ = fmt.Fprintf(w, "var      %s (%s) default=%v\n", v.Key, v.Type, v.Default)
		}
		return nil
	})
}

func newShowcasePlanCommand(deps *core.Deps) *cobra.Command {
	var vars []string
	cmd := showcaseSubcommand("plan <template>", "Render the API calls that would create a showcase template", 1, func(cmd *cobra.Command, args []string) error {
		plan, raw, err := fetchShowcasePlan(cmd, deps, args[0], vars)
		if err != nil {
			return err
		}
		if jsonOutput(deps) {
			_, err := stdoutOf(deps).Write(append(raw, '\n'))
			return err
		}
		w := stdoutOf(deps)
		_, _ = fmt.Fprintf(w, "%s: %s\n", plan.TemplateID, plan.Headline)
		for i, s := range plan.Steps {
			_, _ = fmt.Fprintf(w, "%2d. %-15s %s %s (%s:%s)\n", i+1, s.Operation, s.Method, s.Path, s.Authz.Obj, s.Authz.Act)
		}
		for _, p := range plan.Prerequisites {
			_, _ = fmt.Fprintf(w, "requires %s %s: %s\n", p.Kind, p.Ref, p.Note)
		}
		return nil
	})
	cmd.Flags().StringArrayVar(&vars, "var", nil, "Variable override key=value (repeatable; parsed according to the template's variable type)")
	return cmd
}

func newShowcaseCreateCommand(deps *core.Deps) *cobra.Command {
	var (
		vars  []string
		scope string
	)
	cmd := showcaseSubcommand("create <template>", "Create a showcase template's bots, policy rules, channel and routines", 1, func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("idempotency-scope") {
			if err := rostershowcase.ValidateIdempotencyKey(scope); err != nil {
				return &core.UsageError{Msg: fmt.Sprintf("hugo showcase create: invalid --idempotency-scope: %v", err)}
			}
		}
		plan, _, err := fetchShowcasePlan(cmd, deps, args[0], vars)
		if err != nil {
			return err
		}
		client, err := showcaseClient(cmd, deps)
		if err != nil {
			return err
		}
		s := scope
		if !cmd.Flags().Changed("idempotency-scope") {
			s, err = newShowcaseScope(deps)
			if err != nil {
				return err
			}
		}
		if err := rostershowcase.ValidateScope(s, plan); err != nil {
			return &core.UsageError{Msg: fmt.Sprintf("hugo showcase create: invalid --idempotency-scope: %v", err)}
		}
		if err := preflightShowcasePermissions(cmd, client, plan); err != nil {
			return err
		}
		exec, err := rostershowcase.NewExecutor(rostershowcase.NewGenClient(client.ClientInterface), s)
		if err != nil {
			return err
		}
		res, err := exec.Apply(cmd.Context(), plan)
		if err != nil {
			if jsonOutput(deps) {
				_ = core.WriteJSON(stdoutOf(deps), res)
			}
			return &core.ExitError{Code: 1, Msg: fmt.Sprintf("create %s: %v (rerun with --idempotency-scope %s to resume)", plan.TemplateID, err, s)}
		}
		if jsonOutput(deps) {
			return core.WriteJSON(stdoutOf(deps), res)
		}
		w := stdoutOf(deps)
		_, _ = fmt.Fprintf(w, "Created %s (idempotency scope %s)\n", res.TemplateID, s)
		botKeys := make([]string, 0, len(res.Bots))
		for key := range res.Bots {
			botKeys = append(botKeys, key)
		}
		sort.Strings(botKeys)
		for _, key := range botKeys {
			_, _ = fmt.Fprintf(w, "bot      %s  %s\n", key, res.Bots[key])
		}
		if res.ChannelID != "" {
			_, _ = fmt.Fprintf(w, "channel  %s\n", res.ChannelID)
		}
		enabledByKey := routineEnabledByKey(plan)
		routineKeys := make([]string, 0, len(res.Routines))
		for key := range res.Routines {
			routineKeys = append(routineKeys, key)
		}
		sort.Strings(routineKeys)
		for _, key := range routineKeys {
			state := "disabled until you enable it"
			if enabledByKey[key] {
				state = "enabled"
			}
			_, _ = fmt.Fprintf(w, "routine  %s  %s (%s)\n", key, res.Routines[key], state)
		}
		_, _ = fmt.Fprintf(w, "policy   %d rules\n", len(res.PolicyRules))
		return nil
	})
	cmd.Flags().StringArrayVar(&vars, "var", nil, "Variable override key=value (repeatable; parsed according to the template's variable type)")
	cmd.Flags().StringVar(&scope, "idempotency-scope", "", "Reuse a previous run's scope to resume it without creating duplicates")
	return cmd
}

func preflightShowcasePermissions(cmd *cobra.Command, client *gen.ClientWithResponses, plan rostershowcase.Plan) error {
	required := make(map[rostershowcase.Authz]struct{})
	for _, s := range plan.Steps {
		if s.Authz.Obj != "" && s.Authz.Act != "" {
			required[s.Authz] = struct{}{}
		}
	}
	if len(required) == 0 {
		return nil
	}
	resp, err := client.GetMyPermissionsWithResponse(cmd.Context())
	if err != nil {
		return fmt.Errorf("check permissions before create: %w", err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return core.FormatAPIError("check permissions", resp.StatusCode(), resp.Body, nil)
	}
	granted := make(map[rostershowcase.Authz]bool, len(resp.JSON200.Permissions))
	for _, p := range resp.JSON200.Permissions {
		granted[rostershowcase.Authz{Obj: p.Obj, Act: p.Act}] = true
	}
	var missing []string
	for need := range required {
		if !granted[need] {
			missing = append(missing, need.Obj+":"+need.Act)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return &core.ExitError{
			Code: 1,
			Msg:  fmt.Sprintf("create %s: missing required permission(s) %s; no resources were created", plan.TemplateID, strings.Join(missing, ", ")),
		}
	}
	return nil
}

func routineEnabledByKey(plan rostershowcase.Plan) map[string]bool {
	out := make(map[string]bool)
	for _, step := range plan.Steps {
		if step.Operation != rostershowcase.OpCreateRoutine {
			continue
		}
		key := strings.TrimPrefix(step.Key, "routine:")
		enabled := true
		if v, ok := step.Body["enabled"].(bool); ok {
			enabled = v
		}
		out[key] = enabled
	}
	return out
}

func fetchShowcasePlan(cmd *cobra.Command, deps *core.Deps, templateID string, vars []string) (rostershowcase.Plan, []byte, error) {
	pairs, err := splitShowcaseVarPairs(vars)
	if err != nil {
		return rostershowcase.Plan{}, nil, err
	}
	client, err := showcaseClient(cmd, deps)
	if err != nil {
		return rostershowcase.Plan{}, nil, err
	}
	id := strings.TrimSpace(templateID)
	body := gen.PlanShowcaseTemplateJSONRequestBody{}
	if len(pairs) > 0 {
		tplResp, err := client.GetShowcaseTemplateWithResponse(cmd.Context(), id)
		if err != nil {
			return rostershowcase.Plan{}, nil, fmt.Errorf("get showcase template: %w", err)
		}
		if tplResp.StatusCode() != http.StatusOK || tplResp.JSON200 == nil {
			return rostershowcase.Plan{}, nil, core.FormatAPIError("get showcase template", tplResp.StatusCode(), tplResp.Body, nil)
		}
		varTypes := make(map[string]gen.ShowcaseVariableType, len(tplResp.JSON200.Variables))
		for _, v := range tplResp.JSON200.Variables {
			varTypes[v.Key] = v.Type
		}
		overrides := parseTypedShowcaseVars(pairs, varTypes)
		body.Variables = &overrides
	}
	resp, err := client.PlanShowcaseTemplateWithResponse(cmd.Context(), id, body)
	if err != nil {
		return rostershowcase.Plan{}, nil, fmt.Errorf("plan showcase template: %w", err)
	}
	if resp.StatusCode() != http.StatusOK {
		return rostershowcase.Plan{}, nil, core.FormatAPIError("plan showcase template", resp.StatusCode(), resp.Body, nil)
	}
	var plan rostershowcase.Plan
	if err := json.Unmarshal(resp.Body, &plan); err != nil {
		return rostershowcase.Plan{}, nil, fmt.Errorf("decode showcase plan: %w", err)
	}
	return plan, resp.Body, nil
}

type varPair struct {
	key, val string
}

func splitShowcaseVarPairs(raw []string) ([]varPair, error) {
	out := make([]varPair, 0, len(raw))
	for _, p := range raw {
		k, v, ok := strings.Cut(p, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, &core.UsageError{Msg: "hugo showcase: --var must be key=value"}
		}
		out = append(out, varPair{key: k, val: v})
	}
	return out, nil
}

func parseTypedShowcaseVars(pairs []varPair, types map[string]gen.ShowcaseVariableType) map[string]any {
	out := make(map[string]any, len(pairs))
	for _, p := range pairs {
		switch types[p.key] {
		case gen.ShowcaseVariableTypeString:
			out[p.key] = p.val
		case gen.ShowcaseVariableTypeInt:
			if n, err := strconv.ParseInt(strings.TrimSpace(p.val), 10, 64); err == nil {
				out[p.key] = n
			} else {
				out[p.key] = p.val
			}
		case gen.ShowcaseVariableTypeNumber:
			if n, err := strconv.ParseFloat(strings.TrimSpace(p.val), 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
				out[p.key] = n
			} else {
				out[p.key] = p.val
			}
		case gen.ShowcaseVariableTypeBool:
			switch strings.TrimSpace(p.val) {
			case "true":
				out[p.key] = true
			case "false":
				out[p.key] = false
			default:
				out[p.key] = p.val
			}
		default:
			out[p.key] = p.val
		}
	}
	return out
}

func newShowcaseScope(deps *core.Deps) (string, error) {
	if deps.IdempotencyKeyFn != nil {
		if k := strings.TrimSpace(deps.IdempotencyKeyFn()); k != "" {
			return k, nil
		}
	}
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "showcase-" + hex.EncodeToString(buf), nil
}

func stepCount(steps *[]gen.ShowcaseStep) int {
	if steps == nil {
		return 0
	}
	return len(*steps)
}

func jsonOutput(deps *core.Deps) bool {
	return deps.Options != nil && deps.Options.JSON
}
