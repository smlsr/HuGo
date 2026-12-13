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

func newPolicyCommand(deps *core.Deps) *cobra.Command {
	policyCmd := &cobra.Command{
		Use:                "policy",
		Short:              "Inspect and configure account model governance policies (get, effective, set)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models policy: unknown subcommand (valid: get, effective, set)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	policyCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models policy: invalid flag"}
	})
	policyCmd.AddCommand(
		newPolicyGetCommand(deps),
		newPolicyEffectiveCommand(deps),
		newPolicySetCommand(deps),
	)
	return policyCmd
}

func newPolicyGetCommand(deps *core.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "get",
		Short:              "Show account model governance policy and overrides",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models policy get: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			resp, err := client.GetAccountModelPolicyWithResponse(cmd.Context())
			if err != nil {
				return scrubErr(fmt.Errorf("get model policy: %w", err), token)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				prob := firstProblem(
					resp.ApplicationproblemJSON400,
					resp.ApplicationproblemJSON401,
					resp.ApplicationproblemJSON403,
					resp.ApplicationproblemJSON429,
					resp.ApplicationproblemJSON500,
					resp.ApplicationproblemJSON503,
				)
				return formatAPIError("get model policy", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writePolicyBundle(stdoutWriter(deps), *resp.JSON200)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models policy get: invalid flag"}
	})
	return cmd
}

func newPolicyEffectiveCommand(deps *core.Deps) *cobra.Command {
	var (
		botID    string
		roleName string
	)
	cmd := &cobra.Command{
		Use:                "effective",
		Short:              "Resolve effective strictest-wins model governance policy",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models policy effective: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			params := &gen.GetEffectiveModelPolicyParams{}
			if b := strings.TrimSpace(botID); b != "" {
				params.BotId = &b
			}
			if r := strings.TrimSpace(roleName); r != "" {
				params.RoleName = &r
			}

			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			resp, err := client.GetEffectiveModelPolicyWithResponse(cmd.Context(), params)
			if err != nil {
				return scrubErr(fmt.Errorf("get effective model policy: %w", err), token)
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
				return formatAPIError("get effective model policy", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writeEffectivePolicy(stdoutWriter(deps), *resp.JSON200)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models policy effective: invalid flag"}
	})
	cmd.Flags().StringVar(&botID, "bot", "", "Optional bot ID to include bot-scoped overrides")
	cmd.Flags().StringVar(&roleName, "role", "", "Optional role name preview")
	return cmd
}

func newPolicySetCommand(deps *core.Deps) *cobra.Command {
	var (
		lockMode              string
		roleName              string
		botID                 string
		lockedProfileID       string
		allowLocal            bool
		allowCustomText       bool
		maxEffort             string
		maxCost               string
		allowedModes          []string
		defaultCloudModel     string
		allowedCloudModels    []string
		allowedLocalProviders []string
		version               int64
		idempotencyKey        string
	)
	cmd := &cobra.Command{
		Use:                "set",
		Short:              "Upsert account default or scoped model governance policy",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models policy set: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(lockMode) == "" {
				return &core.UsageError{Msg: "hugo models policy set: --lock-mode is required"}
			}
			parsedLock, err := parseLockMode(lockMode)
			if err != nil {
				return err
			}
			lockedProf := strings.TrimSpace(lockedProfileID)
			if parsedLock == gen.ModelLockModeProfileLocked && lockedProf == "" {
				return &core.UsageError{Msg: "hugo models policy set: --locked-profile is required when --lock-mode is profile_locked"}
			}

			body := gen.PutAccountModelPolicyRequest{
				LockMode: parsedLock,
			}
			if r := strings.TrimSpace(roleName); r != "" {
				body.RoleName = &r
			}
			if b := strings.TrimSpace(botID); b != "" {
				body.BotId = &b
			}
			if lockedProf != "" {
				body.LockedProfileId = &lockedProf
			}
			if cmd.Flags().Changed("allow-local") {
				v := allowLocal
				body.AllowLocalByok = &v
			}
			if cmd.Flags().Changed("allow-custom-text") {
				v := allowCustomText
				body.AllowCustomProfileText = &v
			}
			if cmd.Flags().Changed("max-effort") {
				effort, err := parseReasoningEffort(maxEffort)
				if err != nil {
					return err
				}
				body.MaxReasoningEffort = &effort
			}
			if cmd.Flags().Changed("max-cost") {
				cost, err := parseCostTier(maxCost)
				if err != nil {
					return err
				}
				body.MaxCostTier = &cost
			}
			if cmd.Flags().Changed("allowed-modes") {
				modes, err := parseRoutingModes(allowedModes)
				if err != nil {
					return err
				}
				body.AllowedModes = &modes
			}
			if cmd.Flags().Changed("default-cloud-model") {
				trimmed := strings.TrimSpace(defaultCloudModel)
				if trimmed == "" {
					empty := ""
					body.DefaultCloudModel = &empty
				} else {
					dcm, err := validateCloudModelRef(trimmed)
					if err != nil {
						return err
					}
					body.DefaultCloudModel = &dcm
				}
			}
			if cmd.Flags().Changed("allowed-cloud-models") {
				cleaned := splitCleanCSV(allowedCloudModels)
				body.AllowedCloudModels = &cleaned
			}
			if cmd.Flags().Changed("allowed-local-providers") {
				cleaned := splitCleanCSV(allowedLocalProviders)
				body.AllowedLocalProviders = &cleaned
			}
			if cmd.Flags().Changed("version") {
				if version < 1 {
					return &core.UsageError{Msg: "hugo models policy set: --version must be >= 1"}
				}
				v := version
				body.Version = &v
			}

			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			idemKey := nextIdempotencyKey(deps, idempotencyKey)
			resp, err := client.PutAccountModelPolicyWithResponse(cmd.Context(), &gen.PutAccountModelPolicyParams{
				IdempotencyKey: &idemKey,
			}, body)
			if err != nil {
				return scrubErr(fmt.Errorf("set model policy: %w", err), token)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				prob := firstProblem(
					resp.ApplicationproblemJSON400,
					resp.ApplicationproblemJSON401,
					resp.ApplicationproblemJSON403,
					resp.ApplicationproblemJSON404,
					resp.ApplicationproblemJSON409,
					resp.ApplicationproblemJSON422,
					resp.ApplicationproblemJSON429,
					resp.ApplicationproblemJSON500,
					resp.ApplicationproblemJSON503,
				)
				return formatAPIError("set model policy", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writeAccountPolicy(stdoutWriter(deps), *resp.JSON200)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models policy set: invalid flag"}
	})
	cmd.Flags().StringVar(&lockMode, "lock-mode", "", "Governance lock mode: unrestricted, curated, profile_locked, or cloud_auto_only (required)")
	cmd.Flags().StringVar(&roleName, "role", "", "Optional role scope for override")
	cmd.Flags().StringVar(&botID, "bot", "", "Optional bot ID scope for override")
	cmd.Flags().StringVar(&lockedProfileID, "locked-profile", "", "Mandatory profile ID when --lock-mode is profile_locked")
	cmd.Flags().BoolVar(&allowLocal, "allow-local", false, "Allow local BYOK/engine models")
	cmd.Flags().BoolVar(&allowCustomText, "allow-custom-text", false, "Allow ad-hoc inline profile instructions")
	cmd.Flags().StringVar(&maxEffort, "max-effort", "", "Maximum reasoning effort: auto, none, low, medium, high, or max")
	cmd.Flags().StringVar(&maxCost, "max-cost", "", "Maximum cost tier: economy, standard, flagship, or unlimited")
	cmd.Flags().StringSliceVar(&allowedModes, "allowed-modes", nil, "Permitted selection modes (comma-separated: cloud,profile,manual)")
	cmd.Flags().StringVar(&defaultCloudModel, "default-cloud-model", "", "Default canonical cloud model ref")
	cmd.Flags().StringSliceVar(&allowedCloudModels, "allowed-cloud-models", nil, "Allowed cloud model glob patterns")
	cmd.Flags().StringSliceVar(&allowedLocalProviders, "allowed-local-providers", nil, "Allowed local engine/provider names")
	cmd.Flags().Int64Var(&version, "version", 0, "Expected policy version for optimistic concurrency")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Optional Idempotency-Key header value")
	return cmd
}

func splitCleanCSV(values []string) []string {
	out := make([]string, 0, len(values))
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func writePolicyBundle(w io.Writer, b gen.AccountModelPolicyBundle) error {
	if b.DefaultPolicy != nil {
		if err := writeAccountPolicy(w, *b.DefaultPolicy); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintln(w, "Default Policy: (not configured)"); err != nil {
			return err
		}
	}
	if len(b.Items) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tTARGET\tLOCK MODE\tALLOWED MODES\tLOCAL BYOK\tCUSTOM TEXT\tMAX EFFORT\tMAX COST\tVERSION")
	for _, p := range b.Items {
		target := "account"
		switch {
		case derefString(p.BotId) != "" && derefString(p.RoleName) != "":
			target = "bot:" + derefString(p.BotId) + ",role:" + derefString(p.RoleName)
		case derefString(p.BotId) != "":
			target = "bot:" + derefString(p.BotId)
		case derefString(p.RoleName) != "":
			target = "role:" + derefString(p.RoleName)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\n",
			dashIfEmpty(p.Id),
			target,
			dashIfEmpty(string(p.LockMode)),
			joinRoutingModes(p.AllowedModes),
			onOff(p.AllowLocalByok),
			onOff(p.AllowCustomProfileText),
			dashIfEmpty(string(p.MaxReasoningEffort)),
			dashIfEmpty(string(p.MaxCostTier)),
			p.Version,
		)
	}
	return tw.Flush()
}

func writeAccountPolicy(w io.Writer, p gen.AccountModelPolicy) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "ID:\t%s\n", dashIfEmpty(p.Id))
	if b := derefString(p.BotId); b != "" {
		_, _ = fmt.Fprintf(tw, "Bot ID:\t%s\n", b)
	}
	if r := derefString(p.RoleName); r != "" {
		_, _ = fmt.Fprintf(tw, "Role:\t%s\n", r)
	}
	_, _ = fmt.Fprintf(tw, "Lock Mode:\t%s\n", dashIfEmpty(string(p.LockMode)))
	_, _ = fmt.Fprintf(tw, "Allowed Modes:\t%s\n", joinRoutingModes(p.AllowedModes))
	if dcm := derefString(p.DefaultCloudModel); dcm != "" {
		_, _ = fmt.Fprintf(tw, "Default Cloud Model:\t%s\n", dcm)
	}
	if lp := derefString(p.LockedProfileId); lp != "" {
		_, _ = fmt.Fprintf(tw, "Locked Profile:\t%s\n", lp)
	}
	_, _ = fmt.Fprintf(tw, "Allow Local BYOK:\t%s\n", onOff(p.AllowLocalByok))
	_, _ = fmt.Fprintf(tw, "Allow Custom Text:\t%s\n", onOff(p.AllowCustomProfileText))
	_, _ = fmt.Fprintf(tw, "Max Reasoning Effort:\t%s\n", dashIfEmpty(string(p.MaxReasoningEffort)))
	_, _ = fmt.Fprintf(tw, "Max Cost Tier:\t%s\n", dashIfEmpty(string(p.MaxCostTier)))
	if acm := derefStringSlice(p.AllowedCloudModels); len(acm) > 0 {
		_, _ = fmt.Fprintf(tw, "Allowed Cloud Models:\t%s\n", strings.Join(acm, ","))
	}
	if alp := derefStringSlice(p.AllowedLocalProviders); len(alp) > 0 {
		_, _ = fmt.Fprintf(tw, "Allowed Local Providers:\t%s\n", strings.Join(alp, ","))
	}
	_, _ = fmt.Fprintf(tw, "Version:\t%d\n", p.Version)
	_, _ = fmt.Fprintf(tw, "Updated At:\t%s\n", formatTime(p.UpdatedAt))
	return tw.Flush()
}

func writeEffectivePolicy(w io.Writer, p gen.EffectiveModelPolicy) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if b := derefString(p.BotId); b != "" {
		_, _ = fmt.Fprintf(tw, "Bot ID:\t%s\n", b)
	}
	if r := derefString(p.RoleName); r != "" {
		_, _ = fmt.Fprintf(tw, "Role:\t%s\n", r)
	}
	_, _ = fmt.Fprintf(tw, "Lock Mode:\t%s\n", dashIfEmpty(string(p.LockMode)))
	_, _ = fmt.Fprintf(tw, "Allowed Modes:\t%s\n", joinRoutingModes(p.AllowedModes))
	if dcm := derefString(p.DefaultCloudModel); dcm != "" {
		_, _ = fmt.Fprintf(tw, "Default Cloud Model:\t%s\n", dcm)
	}
	if lp := derefString(p.LockedProfileId); lp != "" {
		_, _ = fmt.Fprintf(tw, "Locked Profile:\t%s\n", lp)
	}
	_, _ = fmt.Fprintf(tw, "Allow Local BYOK:\t%s\n", onOff(p.AllowLocalByok))
	_, _ = fmt.Fprintf(tw, "Allow Custom Text:\t%s\n", onOff(p.AllowCustomProfileText))
	_, _ = fmt.Fprintf(tw, "Max Reasoning Effort:\t%s\n", dashIfEmpty(string(p.MaxReasoningEffort)))
	_, _ = fmt.Fprintf(tw, "Max Cost Tier:\t%s\n", dashIfEmpty(string(p.MaxCostTier)))
	if acm := derefStringSlice(p.AllowedCloudModels); len(acm) > 0 {
		_, _ = fmt.Fprintf(tw, "Allowed Cloud Models:\t%s\n", strings.Join(acm, ","))
	}
	if alp := derefStringSlice(p.AllowedLocalProviders); len(alp) > 0 {
		_, _ = fmt.Fprintf(tw, "Allowed Local Providers:\t%s\n", strings.Join(alp, ","))
	}
	if len(p.AppliedPolicyIds) > 0 {
		_, _ = fmt.Fprintf(tw, "Applied Policy IDs:\t%s\n", strings.Join(p.AppliedPolicyIds, ","))
	}
	return tw.Flush()
}
