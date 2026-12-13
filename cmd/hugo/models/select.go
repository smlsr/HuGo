package models

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
)

func newSelectCommand(deps *core.Deps) *cobra.Command {
	var (
		botID          string
		mode           string
		profileID      string
		profileText    string
		modelRef       string
		effort         string
		prompt         string
		conversationID string
		dryRun         bool
		idempotencyKey string
	)

	cmd := &cobra.Command{
		Use:                "select",
		Short:              "Pre-flight model selection for a bot run (F22 Step 1)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models select: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			bID := strings.TrimSpace(botID)
			if bID == "" {
				return &core.UsageError{Msg: "hugo models select: --bot is required"}
			}

			sel, err := buildModelSelection(mode, profileID, profileText, modelRef, effort, true)
			if err != nil {
				return err
			}

			body := gen.SelectRunModelRequest{
				Selection: sel,
			}
			if cid := strings.TrimSpace(conversationID); cid != "" {
				body.ConversationId = &cid
			}
			if p := strings.TrimSpace(prompt); p != "" {
				body.TaskExcerpt = &p
				if !dryRun {
					payload := map[string]any{
						"blocks": []map[string]any{
							{"kind": "text", "text": p},
						},
					}
					body.PromptPayload = &payload
				}
			}
			stagePrompt := !dryRun && body.PromptPayload != nil
			body.StagePrompt = &stagePrompt

			client, token, err := resolveClient(cmd.Context(), deps)
			if err != nil {
				return err
			}
			idemKey := nextIdempotencyKey(deps, idempotencyKey)
			resp, err := client.SelectRunModelWithResponse(cmd.Context(), bID, &gen.SelectRunModelParams{
				IdempotencyKey: &idemKey,
			}, body)
			if err != nil {
				return scrubErr(fmt.Errorf("select run model: %w", err), token)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				prob := firstProblem(
					resp.ApplicationproblemJSON400,
					resp.ApplicationproblemJSON401,
					resp.ApplicationproblemJSON403,
					resp.ApplicationproblemJSON404,
					resp.ApplicationproblemJSON409,
					resp.ApplicationproblemJSON413,
					resp.ApplicationproblemJSON422,
					resp.ApplicationproblemJSON429,
					resp.ApplicationproblemJSON500,
					resp.ApplicationproblemJSON503,
				)
				return formatAPIError("select run model", resp.StatusCode(), resp.Body, prob, token)
			}

			if isJSONOutput(deps) {
				return core.WriteJSON(stdoutWriter(deps), resp.JSON200)
			}
			return writeDecisionDetail(stdoutWriter(deps), *resp.JSON200)
		},
	}

	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models select: invalid flag"}
	})
	cmd.Flags().StringVar(&botID, "bot", "", "Bot ID (required)")
	cmd.Flags().StringVar(&mode, "mode", "", "Selection mode: cloud, profile, or manual")
	cmd.Flags().StringVar(&profileID, "profile", "", "Stored model profile ID (mode=profile)")
	cmd.Flags().StringVar(&profileText, "profile-text", "", "Inline natural-language routing instructions (mode=profile)")
	cmd.Flags().StringVar(&modelRef, "model", "", "Canonical model ref: cloud:<provider>/<model> or local:<engine>/<model> (mode=manual)")
	cmd.Flags().StringVar(&effort, "effort", "", "Reasoning effort: auto, none, low, medium, high, or max")
	cmd.Flags().StringVar(&prompt, "prompt", "", "Optional prompt text to evaluate (and stage unless --dry-run)")
	cmd.Flags().StringVar(&conversationID, "conversation", "", "Optional existing conversation ID")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Evaluate model selection without staging prompt payload")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Optional Idempotency-Key header value")
	return cmd
}
