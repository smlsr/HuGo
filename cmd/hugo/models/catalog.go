package models

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
)

func newCatalogCommand(deps *core.Deps) *cobra.Command {
	var (
		botID          string
		scope          string
		requiresTools  bool
		requiresVision bool
	)

	cmd := &cobra.Command{
		Use:                "catalog",
		Short:              "List permitted cloud:* and local:* selectable models and active policy",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models catalog: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			params := &gen.ListSelectableModelsParams{}
			if b := strings.TrimSpace(botID); b != "" {
				params.BotId = &b
			}
			if s := strings.TrimSpace(scope); s != "" {
				parsed, err := parseProviderScope(s)
				if err != nil {
					return err
				}
				params.Scope = &parsed
			}
			if cmd.Flags().Changed("requires-tools") {
				v := requiresTools
				params.RequiresTools = &v
			}
			if cmd.Flags().Changed("requires-vision") {
				v := requiresVision
				params.RequiresVision = &v
			}

			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}

			resp, err := client.ListSelectableModelsWithResponse(cmd.Context(), params)
			if err != nil {
				return scrubErr(fmt.Errorf("list selectable models: %w", err), token)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				prob := firstProblem(
					resp.ApplicationproblemJSON400,
					resp.ApplicationproblemJSON401,
					resp.ApplicationproblemJSON403,
					resp.ApplicationproblemJSON404,
					resp.ApplicationproblemJSON422,
					resp.ApplicationproblemJSON429,
					resp.ApplicationproblemJSON500,
					resp.ApplicationproblemJSON503,
				)
				return formatAPIError("list selectable models", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writeCatalogTable(stdoutWriter(deps), *resp.JSON200)
		},
	}

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models catalog: invalid flag"}
	})
	cmd.Flags().StringVar(&botID, "bot", "", "Optional bot ID for bot-scoped policy resolution")
	cmd.Flags().StringVar(&scope, "scope", "", "Filter by provider scope: cloud or local")
	cmd.Flags().BoolVar(&requiresTools, "requires-tools", false, "Return only models supporting tool calls")
	cmd.Flags().BoolVar(&requiresVision, "requires-vision", false, "Return only models supporting vision inputs")
	return cmd
}

func writeCatalogTable(w io.Writer, cat gen.SelectableModelCatalog) error {
	pol := cat.EffectivePolicy
	banner := fmt.Sprintf(
		"Policy: lock_mode=%s allowed_modes=%s local_byok=%s custom_profile_text=%s max_effort=%s max_cost=%s",
		dashIfEmpty(string(pol.LockMode)),
		joinRoutingModes(pol.AllowedModes),
		onOff(pol.AllowLocalByok),
		onOff(pol.AllowCustomProfileText),
		dashIfEmpty(string(pol.MaxReasoningEffort)),
		dashIfEmpty(string(pol.MaxCostTier)),
	)
	if pol.LockMode == gen.ModelLockModeCloudAutoOnly {
		banner += " [Auto Lockdown: CLOUD (Managed)]"
	}
	if pid := derefString(pol.LockedProfileId); pid != "" {
		banner += " locked_profile=" + pid
	}
	if _, err := fmt.Fprintln(w, banner); err != nil {
		return err
	}

	if len(cat.Items) == 0 {
		_, err := fmt.Fprintln(w, "No selectable models available.")
		return err
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "MODEL REF\tSCOPE\tCOST TIER\tEFFORT\tTOOLS\tVISION\tALIASES")
	for _, item := range cat.Items {
		aliases := "-"
		if item.Aliases != nil && len(*item.Aliases) > 0 {
			aliases = strings.Join(*item.Aliases, ",")
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			dashIfEmpty(item.ModelRef),
			dashIfEmpty(string(item.ProviderScope)),
			dashIfEmpty(string(item.CostTier)),
			onOff(derefBool(item.SupportsReasoningEffort)),
			onOff(derefBool(item.SupportsTools)),
			onOff(derefBool(item.SupportsVision)),
			aliases,
		)
	}
	return tw.Flush()
}
