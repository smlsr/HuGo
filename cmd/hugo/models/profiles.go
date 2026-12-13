package models

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
)

func newProfilesCommand(deps *core.Deps) *cobra.Command {
	profilesCmd := &cobra.Command{
		Use:                "profiles",
		Short:              "Manage natural-language model profiles (list, get, create, update, delete, test)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models profiles: unknown subcommand (valid: list, get, create, update, delete, test)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	profilesCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models profiles: invalid flag"}
	})
	profilesCmd.AddCommand(
		newProfilesListCommand(deps),
		newProfilesGetCommand(deps),
		newProfilesCreateCommand(deps),
		newProfilesUpdateCommand(deps),
		newProfilesDeleteCommand(deps),
		newProfilesTestCommand(deps),
	)
	return profilesCmd
}

func newProfilesListCommand(deps *core.Deps) *cobra.Command {
	var (
		scope  string
		botID  string
		limit  int
		cursor string
	)
	cmd := &cobra.Command{
		Use:                "list",
		Short:              "List visible model profiles",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models profiles list: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("limit") && (limit < 1 || limit > 200) {
				return &core.UsageError{Msg: "hugo models profiles list: --limit must be between 1 and 200"}
			}
			params := &gen.ListModelProfilesParams{}
			if s := strings.TrimSpace(scope); s != "" {
				parsed, err := parseProfileScope(s)
				if err != nil {
					return err
				}
				params.Scope = &parsed
			}
			if b := strings.TrimSpace(botID); b != "" {
				params.BotId = &b
			}
			if cmd.Flags().Changed("limit") {
				l := gen.Limit(limit)
				params.Limit = &l
			}
			if c := strings.TrimSpace(cursor); c != "" {
				cur := gen.Cursor(c)
				params.Cursor = &cur
			}

			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			resp, err := client.ListModelProfilesWithResponse(cmd.Context(), params)
			if err != nil {
				return scrubErr(fmt.Errorf("list model profiles: %w", err), token)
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
				return formatAPIError("list model profiles", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writeProfilesTable(stdoutWriter(deps), resp.JSON200.Items)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models profiles list: invalid flag"}
	})
	cmd.Flags().StringVar(&scope, "scope", "", "Filter by profile scope: user, bot, or account")
	cmd.Flags().StringVar(&botID, "bot", "", "Filter by bot ID")
	cmd.Flags().IntVar(&limit, "limit", 0, "Maximum number of profiles to return (1-200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from a previous list call")
	return cmd
}

func newProfilesGetCommand(deps *core.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "get <profile-id>",
		Short:              "Show details for a model profile",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &core.UsageError{Msg: "hugo models profiles get: requires <profile-id> argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			profileID := strings.TrimSpace(args[0])
			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			resp, err := client.GetModelProfileWithResponse(cmd.Context(), profileID)
			if err != nil {
				return scrubErr(fmt.Errorf("get model profile: %w", err), token)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				prob := firstProblem(
					resp.ApplicationproblemJSON400,
					resp.ApplicationproblemJSON401,
					resp.ApplicationproblemJSON403,
					resp.ApplicationproblemJSON404,
					resp.ApplicationproblemJSON429,
					resp.ApplicationproblemJSON500,
					resp.ApplicationproblemJSON503,
				)
				return formatAPIError("get model profile", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writeProfileDetail(stdoutWriter(deps), *resp.JSON200)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models profiles get: invalid flag"}
	})
	return cmd
}

func newProfilesCreateCommand(deps *core.Deps) *cobra.Command {
	var (
		scope          string
		botID          string
		name           string
		slug           string
		description    string
		instructions   string
		fallback       string
		defaultEffort  string
		isDefault      bool
		lockedByOrg    bool
		idempotencyKey string
	)
	cmd := &cobra.Command{
		Use:                "create",
		Short:              "Create a natural-language model profile",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models profiles create: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			n := strings.TrimSpace(name)
			if n == "" {
				return &core.UsageError{Msg: "hugo models profiles create: --name is required"}
			}
			instr := strings.TrimSpace(instructions)
			if instr == "" {
				return &core.UsageError{Msg: "hugo models profiles create: --instructions is required"}
			}
			fbRaw := strings.TrimSpace(fallback)
			if fbRaw == "" {
				return &core.UsageError{Msg: "hugo models profiles create: --fallback is required"}
			}
			fb, err := validateCanonicalModelRef(fbRaw)
			if err != nil {
				return err
			}

			scopeStr := strings.TrimSpace(scope)
			if scopeStr == "" {
				scopeStr = string(gen.ModelProfileScopeUser)
			}
			parsedScope, err := parseProfileScope(scopeStr)
			if err != nil {
				return err
			}

			bID := strings.TrimSpace(botID)
			if parsedScope == gen.ModelProfileScopeBot && bID == "" {
				return &core.UsageError{Msg: "hugo models profiles create: --bot is required when --scope is bot"}
			}
			if parsedScope != gen.ModelProfileScopeBot && bID != "" {
				return &core.UsageError{Msg: "hugo models profiles create: --bot is only valid when --scope is bot"}
			}

			s := strings.TrimSpace(slug)
			if s == "" {
				s = slugify(n)
			}

			body := gen.CreateModelProfileRequest{
				Scope:            parsedScope,
				Slug:             s,
				Name:             n,
				Instructions:     instr,
				FallbackModelRef: fb,
			}
			if bID != "" {
				body.BotId = &bID
			}
			if cmd.Flags().Changed("description") {
				d := strings.TrimSpace(description)
				body.Description = &d
			}
			if strings.TrimSpace(defaultEffort) != "" {
				effort, err := parseReasoningEffort(defaultEffort)
				if err != nil {
					return err
				}
				body.DefaultReasoningEffort = &effort
			}
			if cmd.Flags().Changed("default") {
				v := isDefault
				body.IsDefault = &v
			}
			if cmd.Flags().Changed("locked-by-org") {
				v := lockedByOrg
				body.LockedByOrg = &v
			}

			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			idemKey := nextIdempotencyKey(deps, idempotencyKey)
			resp, err := client.CreateModelProfileWithResponse(cmd.Context(), &gen.CreateModelProfileParams{
				IdempotencyKey: &idemKey,
			}, body)
			if err != nil {
				return scrubErr(fmt.Errorf("create model profile: %w", err), token)
			}

			var created *gen.ModelProfile
			switch {
			case resp.StatusCode() == http.StatusCreated && resp.JSON201 != nil:
				created = resp.JSON201
			case resp.StatusCode() == http.StatusOK && len(resp.Body) > 0:
				var p gen.ModelProfile
				if uErr := json.Unmarshal(resp.Body, &p); uErr == nil && p.Id != "" {
					created = &p
				}
			}
			if created == nil {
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
				return formatAPIError("create model profile", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), created)
			}
			return writeProfileDetail(stdoutWriter(deps), *created)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models profiles create: invalid flag"}
	})
	cmd.Flags().StringVar(&scope, "scope", "user", "Profile scope: user, bot, or account")
	cmd.Flags().StringVar(&botID, "bot", "", "Bot ID (required when --scope is bot)")
	cmd.Flags().StringVar(&name, "name", "", "Human-readable profile name (required)")
	cmd.Flags().StringVar(&slug, "slug", "", "URL-safe profile slug (derived from --name if omitted)")
	cmd.Flags().StringVar(&description, "description", "", "Optional profile description")
	cmd.Flags().StringVar(&instructions, "instructions", "", "Natural-language routing instructions (required)")
	cmd.Flags().StringVar(&fallback, "fallback", "", "Canonical fallback model ref (cloud:<provider>/<model> or local:<engine>/<model>, required)")
	cmd.Flags().StringVar(&defaultEffort, "default-effort", "", "Default reasoning effort: auto, none, low, medium, high, or max")
	cmd.Flags().BoolVar(&isDefault, "default", false, "Mark as default profile for its scope")
	cmd.Flags().BoolVar(&lockedByOrg, "locked-by-org", false, "Lock profile to org admins only")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Optional Idempotency-Key header value")
	return cmd
}

func newProfilesUpdateCommand(deps *core.Deps) *cobra.Command {
	var (
		version        int64
		name           string
		slug           string
		description    string
		instructions   string
		fallback       string
		defaultEffort  string
		isDefault      bool
		lockedByOrg    bool
		idempotencyKey string
	)
	cmd := &cobra.Command{
		Use:                "update <profile-id>",
		Short:              "Update a model profile with optimistic concurrency",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &core.UsageError{Msg: "hugo models profiles update: requires <profile-id> argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			profileID := strings.TrimSpace(args[0])
			if !cmd.Flags().Changed("version") || version < 1 {
				return &core.UsageError{Msg: "hugo models profiles update: --version (>= 1) is required"}
			}

			body := gen.UpdateModelProfileRequest{
				Version: version,
			}
			if cmd.Flags().Changed("name") {
				v := strings.TrimSpace(name)
				if v == "" {
					return &core.UsageError{Msg: "hugo models profiles update: --name cannot be empty"}
				}
				body.Name = &v
			}
			if cmd.Flags().Changed("slug") {
				v := strings.TrimSpace(slug)
				if v == "" {
					return &core.UsageError{Msg: "hugo models profiles update: --slug cannot be empty"}
				}
				body.Slug = &v
			}
			if cmd.Flags().Changed("description") {
				v := strings.TrimSpace(description)
				body.Description = &v
			}
			if cmd.Flags().Changed("instructions") {
				v := strings.TrimSpace(instructions)
				if v == "" {
					return &core.UsageError{Msg: "hugo models profiles update: --instructions cannot be empty"}
				}
				body.Instructions = &v
			}
			if cmd.Flags().Changed("fallback") {
				fb, err := validateCanonicalModelRef(fallback)
				if err != nil {
					return err
				}
				body.FallbackModelRef = &fb
			}
			if cmd.Flags().Changed("default-effort") {
				effort, err := parseReasoningEffort(defaultEffort)
				if err != nil {
					return err
				}
				body.DefaultReasoningEffort = &effort
			}
			if cmd.Flags().Changed("default") {
				v := isDefault
				body.IsDefault = &v
			}
			if cmd.Flags().Changed("locked-by-org") {
				v := lockedByOrg
				body.LockedByOrg = &v
			}

			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			idemKey := nextIdempotencyKey(deps, idempotencyKey)
			resp, err := client.UpdateModelProfileWithResponse(cmd.Context(), profileID, &gen.UpdateModelProfileParams{
				IdempotencyKey: &idemKey,
			}, body)
			if err != nil {
				return scrubErr(fmt.Errorf("update model profile: %w", err), token)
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
				return formatAPIError("update model profile", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writeProfileDetail(stdoutWriter(deps), *resp.JSON200)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models profiles update: invalid flag"}
	})
	cmd.Flags().Int64Var(&version, "version", 0, "Expected current profile version for optimistic concurrency (required)")
	cmd.Flags().StringVar(&name, "name", "", "Updated profile name")
	cmd.Flags().StringVar(&slug, "slug", "", "Updated profile slug")
	cmd.Flags().StringVar(&description, "description", "", "Updated description")
	cmd.Flags().StringVar(&instructions, "instructions", "", "Updated natural-language routing instructions")
	cmd.Flags().StringVar(&fallback, "fallback", "", "Updated canonical fallback model ref")
	cmd.Flags().StringVar(&defaultEffort, "default-effort", "", "Updated default reasoning effort")
	cmd.Flags().BoolVar(&isDefault, "default", false, "Set or clear default profile flag")
	cmd.Flags().BoolVar(&lockedByOrg, "locked-by-org", false, "Set or clear locked-by-org flag")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Optional Idempotency-Key header value")
	return cmd
}

func newProfilesDeleteCommand(deps *core.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "delete <profile-id>",
		Short:              "Delete a model profile",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &core.UsageError{Msg: "hugo models profiles delete: requires <profile-id> argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			profileID := strings.TrimSpace(args[0])
			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			resp, err := client.DeleteModelProfileWithResponse(cmd.Context(), profileID)
			if err != nil {
				return scrubErr(fmt.Errorf("delete model profile: %w", err), token)
			}
			if resp.StatusCode() != http.StatusNoContent && resp.StatusCode() != http.StatusOK {
				prob := firstProblem(
					resp.ApplicationproblemJSON400,
					resp.ApplicationproblemJSON401,
					resp.ApplicationproblemJSON403,
					resp.ApplicationproblemJSON404,
					resp.ApplicationproblemJSON409,
					resp.ApplicationproblemJSON429,
					resp.ApplicationproblemJSON500,
					resp.ApplicationproblemJSON503,
				)
				return formatAPIError("delete model profile", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), map[string]any{
					"id":      profileID,
					"deleted": true,
				})
			}
			_, err = fmt.Fprintf(stdoutWriter(deps), "Deleted model profile %s.\n", profileID)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models profiles delete: invalid flag"}
	})
	return cmd
}

func newProfilesTestCommand(deps *core.Deps) *cobra.Command {
	var (
		profileID    string
		instructions string
		fallback     string
		botID        string
		prompt       string
	)
	cmd := &cobra.Command{
		Use:                "test [profile-id]",
		Short:              "Dry-run a stored or inline model profile against a sample prompt",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return &core.UsageError{Msg: "hugo models profiles test: accepts at most one [profile-id] argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			p := strings.TrimSpace(prompt)
			if p == "" {
				return &core.UsageError{Msg: "hugo models profiles test: --prompt is required"}
			}

			pid := strings.TrimSpace(profileID)
			if len(args) == 1 && strings.TrimSpace(args[0]) != "" {
				if pid != "" {
					return &core.UsageError{Msg: "hugo models profiles test: specify profile ID as argument or --profile, not both"}
				}
				pid = strings.TrimSpace(args[0])
			}
			instr := strings.TrimSpace(instructions)
			if pid != "" && instr != "" {
				return &core.UsageError{Msg: "hugo models profiles test: --profile and --instructions are mutually exclusive"}
			}
			if pid == "" && instr == "" {
				return &core.UsageError{Msg: "hugo models profiles test: requires --profile <id> or --instructions <text>"}
			}

			body := gen.TestModelProfileRequest{
				SamplePrompt: p,
			}
			if pid != "" {
				body.ProfileId = &pid
			}
			if instr != "" {
				body.ProfileText = &instr
			}
			if b := strings.TrimSpace(botID); b != "" {
				body.BotId = &b
			}
			if strings.TrimSpace(fallback) != "" {
				fb, err := validateCanonicalModelRef(fallback)
				if err != nil {
					return err
				}
				body.FallbackModelRef = &fb
			}

			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			resp, err := client.TestModelProfileWithResponse(cmd.Context(), body)
			if err != nil {
				return scrubErr(fmt.Errorf("test model profile: %w", err), token)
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
				return formatAPIError("test model profile", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writeDecisionDetail(stdoutWriter(deps), *resp.JSON200)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models profiles test: invalid flag"}
	})
	cmd.Flags().StringVar(&profileID, "profile", "", "Stored model profile ID to evaluate")
	cmd.Flags().StringVar(&instructions, "instructions", "", "Inline natural-language routing instructions to evaluate")
	cmd.Flags().StringVar(&fallback, "fallback", "", "Optional canonical fallback model ref")
	cmd.Flags().StringVar(&botID, "bot", "", "Optional bot ID for bot-scoped policy evaluation")
	cmd.Flags().StringVar(&prompt, "prompt", "", "Sample prompt to evaluate (required)")
	return cmd
}

func writeProfilesTable(w io.Writer, items []gen.ModelProfile) error {
	if len(items) == 0 {
		_, err := fmt.Fprintln(w, "No model profiles found.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tSCOPE\tSLUG\tNAME\tFALLBACK\tEFFORT\tDEFAULT\tLOCKED\tVERSION")
	for _, p := range items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\n",
			dashIfEmpty(p.Id),
			dashIfEmpty(string(p.Scope)),
			dashIfEmpty(p.Slug),
			dashIfEmpty(p.Name),
			dashIfEmpty(p.FallbackModelRef),
			dashIfEmpty(string(p.DefaultReasoningEffort)),
			onOff(p.IsDefault),
			onOff(p.LockedByOrg),
			p.Version,
		)
	}
	return tw.Flush()
}

func writeProfileDetail(w io.Writer, p gen.ModelProfile) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "ID:\t%s\n", dashIfEmpty(p.Id))
	_, _ = fmt.Fprintf(tw, "Scope:\t%s\n", dashIfEmpty(string(p.Scope)))
	if b := derefString(p.BotId); b != "" {
		_, _ = fmt.Fprintf(tw, "Bot ID:\t%s\n", b)
	}
	_, _ = fmt.Fprintf(tw, "Slug:\t%s\n", dashIfEmpty(p.Slug))
	_, _ = fmt.Fprintf(tw, "Name:\t%s\n", dashIfEmpty(p.Name))
	if d := derefString(p.Description); d != "" {
		_, _ = fmt.Fprintf(tw, "Description:\t%s\n", d)
	}
	_, _ = fmt.Fprintf(tw, "Instructions:\t%s\n", dashIfEmpty(p.Instructions))
	_, _ = fmt.Fprintf(tw, "Fallback Model:\t%s\n", dashIfEmpty(p.FallbackModelRef))
	_, _ = fmt.Fprintf(tw, "Default Effort:\t%s\n", dashIfEmpty(string(p.DefaultReasoningEffort)))
	_, _ = fmt.Fprintf(tw, "Default:\t%s\n", onOff(p.IsDefault))
	_, _ = fmt.Fprintf(tw, "Locked By Org:\t%s\n", onOff(p.LockedByOrg))
	_, _ = fmt.Fprintf(tw, "Version:\t%d\n", p.Version)
	_, _ = fmt.Fprintf(tw, "Created At:\t%s\n", formatTime(p.CreatedAt))
	_, _ = fmt.Fprintf(tw, "Updated At:\t%s\n", formatTime(p.UpdatedAt))
	return tw.Flush()
}
