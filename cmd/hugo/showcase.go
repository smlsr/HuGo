package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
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
			if _, err := rostershowcase.ParseRealm(r); err != nil {
				return &core.UsageError{Msg: "hugo showcase list: --realm must be at_home, at_work, for_builders, or for_founders"}
			}
			sr := gen.ShowcaseRealm(r)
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
	cmd.Flags().StringArrayVar(&vars, "var", nil, "Variable override key=value (repeatable; JSON values such as 5 or true are typed)")
	return cmd
}

func newShowcaseCreateCommand(deps *core.Deps) *cobra.Command {
	var (
		vars  []string
		scope string
	)
	cmd := showcaseSubcommand("create <template>", "Create a showcase template's bots, channel, routines and policy rules", 1, func(cmd *cobra.Command, args []string) error {
		plan, _, err := fetchShowcasePlan(cmd, deps, args[0], vars)
		if err != nil {
			return err
		}
		client, err := showcaseClient(cmd, deps)
		if err != nil {
			return err
		}
		s := strings.TrimSpace(scope)
		if s == "" {
			s, err = newShowcaseScope(deps)
			if err != nil {
				return err
			}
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
		for key, id := range res.Bots {
			_, _ = fmt.Fprintf(w, "bot      %s  %s\n", key, id)
		}
		if res.ChannelID != "" {
			_, _ = fmt.Fprintf(w, "channel  %s\n", res.ChannelID)
		}
		for key, id := range res.Routines {
			_, _ = fmt.Fprintf(w, "routine  %s  %s (disabled until you enable it)\n", key, id)
		}
		_, _ = fmt.Fprintf(w, "policy   %d rules\n", len(res.PolicyRules))
		return nil
	})
	cmd.Flags().StringArrayVar(&vars, "var", nil, "Variable override key=value (repeatable; JSON values such as 5 or true are typed)")
	cmd.Flags().StringVar(&scope, "idempotency-scope", "", "Reuse a previous run's scope to resume it without creating duplicates")
	return cmd
}

func fetchShowcasePlan(cmd *cobra.Command, deps *core.Deps, templateID string, vars []string) (rostershowcase.Plan, []byte, error) {
	overrides, err := parseShowcaseVars(vars)
	if err != nil {
		return rostershowcase.Plan{}, nil, err
	}
	client, err := showcaseClient(cmd, deps)
	if err != nil {
		return rostershowcase.Plan{}, nil, err
	}
	body := gen.PlanShowcaseTemplateJSONRequestBody{}
	if len(overrides) > 0 {
		body.Variables = &overrides
	}
	resp, err := client.PlanShowcaseTemplateWithResponse(cmd.Context(), strings.TrimSpace(templateID), body)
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

func parseShowcaseVars(pairs []string) (map[string]any, error) {
	out := make(map[string]any, len(pairs))
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, &core.UsageError{Msg: "hugo showcase: --var must be key=value"}
		}
		var typed any
		if err := json.Unmarshal([]byte(v), &typed); err == nil {
			switch typed.(type) {
			case float64, bool:
				out[k] = typed
				continue
			}
		}
		out[k] = v
	}
	return out, nil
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
