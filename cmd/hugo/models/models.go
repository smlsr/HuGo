// Package models implements the `hugo models` CLI command tree (catalog,
// profiles, policy, select) and reusable model-selection flag helpers on top
// of generated OpenAPI client types (`api/gen`).
package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

// NewCommand constructs the root `hugo models` command wired via cmd/hugo/wire.go.
func NewCommand(deps *core.Deps) *cobra.Command {
	modelsCmd := &cobra.Command{
		Use:                "models",
		Short:              "Inspect selectable models, manage NL routing profiles, governance policies, and model selection",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &core.UsageError{Msg: "hugo models: unknown subcommand (valid: catalog, profiles, policy, select)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	modelsCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &core.UsageError{Msg: "hugo models: invalid flag"}
	})
	modelsCmd.AddCommand(
		newCatalogCommand(deps),
		newProfilesCommand(deps),
		newPolicyCommand(deps),
		newSelectCommand(deps),
	)
	return modelsCmd
}

func resolveClient(ctx context.Context, deps *core.Deps) (*gen.ClientWithResponses, string, error) {
	if deps == nil {
		deps = &core.Deps{}
	}
	target, err := deps.ResolveTarget(true, false)
	if err != nil {
		return nil, "", err
	}
	token := deps.ResolveBearerToken(ctx, target)
	client, _, err := deps.NewAPIClient(ctx, target, false)
	if err != nil {
		return nil, token, scrubErr(err, token)
	}
	return client, token, nil
}

func nextIdempotencyKey(deps *core.Deps, explicit string) gen.IdempotencyKey {
	if k := strings.TrimSpace(explicit); k != "" {
		return k
	}
	if deps != nil && deps.IdempotencyKeyFn != nil {
		if k := strings.TrimSpace(deps.IdempotencyKeyFn()); k != "" {
			return k
		}
	}
	return uuid.NewString()
}

func stdoutWriter(deps *core.Deps) io.Writer {
	if deps != nil && deps.Stdout != nil {
		return deps.Stdout
	}
	return io.Discard
}

func isJSONOutput(deps *core.Deps) bool {
	return deps != nil && deps.Options != nil && deps.Options.JSON
}

// formatAPIError formats a non-2xx API response (preferring RFC 9457
// application/problem+json fields) while scrubbing any bearer tokens, API keys,
// BYOK secrets, or auth-refusal email addresses.
func formatAPIError(op string, status int, body []byte, prob *gen.Problem, activeToken string) error {
	redactEmails := status == http.StatusUnauthorized || status == http.StatusForbidden
	if prob == nil && len(body) > 0 {
		var parsed gen.Problem
		if err := json.Unmarshal(body, &parsed); err == nil && (parsed.Code != "" || parsed.Title != "") {
			prob = &parsed
		}
	}
	if prob != nil {
		code := scrubString(strings.TrimSpace(prob.Code), activeToken, redactEmails)
		if code == "" {
			code = scrubString(strings.TrimSpace(prob.Title), activeToken, redactEmails)
		}
		detail := ""
		if prob.Detail != nil {
			detail = scrubString(strings.TrimSpace(*prob.Detail), activeToken, redactEmails)
		}
		if detail != "" {
			return &core.ExitError{
				Code: 1,
				Msg:  fmt.Sprintf("%s failed (HTTP %d %s): %s", op, status, code, detail),
			}
		}
		if code != "" {
			return &core.ExitError{
				Code: 1,
				Msg:  fmt.Sprintf("%s failed (HTTP %d %s)", op, status, code),
			}
		}
	}
	return &core.ExitError{
		Code: 1,
		Msg:  fmt.Sprintf("%s failed (HTTP %d)", op, status),
	}
}

func scrubErr(err error, activeToken string) error {
	if err == nil {
		return nil
	}
	var usageErr *core.UsageError
	if errors.As(err, &usageErr) {
		return err
	}
	var exitErr *core.ExitError
	if errors.As(err, &exitErr) {
		return &core.ExitError{
			Code: exitErr.Code,
			Msg:  scrubString(exitErr.Msg, activeToken, false),
		}
	}
	return &core.ExitError{
		Code: 1,
		Msg:  scrubString(err.Error(), activeToken, false),
	}
}

func scrubString(s, activeToken string, redactEmails bool) string {
	if s == "" {
		return s
	}
	out := s
	if tok := strings.TrimSpace(activeToken); tok != "" {
		out = strings.ReplaceAll(out, tok, telemetry.RedactedPlaceholder)
	}
	return telemetry.ScrubString(out, redactEmails)
}

func firstProblem(problems ...*gen.Problem) *gen.Problem {
	for _, p := range problems {
		if p != nil {
			return p
		}
	}
	return nil
}

func writeDecisionDetail(w io.Writer, d gen.SelectDecision) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "Selection ID:\t%s\n", dashIfEmpty(d.SelectionId))
	if cid := derefString(d.ConversationId); cid != "" {
		_, _ = fmt.Fprintf(tw, "Conversation ID:\t%s\n", cid)
	}
	_, _ = fmt.Fprintf(tw, "Mode Requested:\t%s\n", dashIfEmpty(string(d.ModeRequested)))
	_, _ = fmt.Fprintf(tw, "Resolved Target:\t%s\n", dashIfEmpty(d.ResolvedTarget))
	_, _ = fmt.Fprintf(tw, "Provider Scope:\t%s\n", dashIfEmpty(string(d.ProviderScope)))
	if p := derefString(d.Provider); p != "" {
		_, _ = fmt.Fprintf(tw, "Provider:\t%s\n", p)
	}
	if m := derefString(d.ModelId); m != "" {
		_, _ = fmt.Fprintf(tw, "Model ID:\t%s\n", m)
	}
	if pid := derefString(d.ProfileId); pid != "" {
		_, _ = fmt.Fprintf(tw, "Profile ID:\t%s\n", pid)
	}
	_, _ = fmt.Fprintf(tw, "Reasoning Effort:\t%s\n", dashIfEmpty(string(d.ReasoningEffort)))
	if d.Complexity != nil && *d.Complexity != "" {
		_, _ = fmt.Fprintf(tw, "Complexity:\t%s\n", string(*d.Complexity))
	}
	_, _ = fmt.Fprintf(tw, "Decision Source:\t%s\n", dashIfEmpty(string(d.DecisionSource)))
	if d.RouterLatencyMs != nil {
		_, _ = fmt.Fprintf(tw, "Router Latency:\t%dms\n", *d.RouterLatencyMs)
	}
	if r := derefString(d.RationaleShort); r != "" {
		_, _ = fmt.Fprintf(tw, "Rationale:\t%s\n", r)
	}
	_, _ = fmt.Fprintf(tw, "Staged:\t%s\n", onOff(d.Staged))
	if d.StageExpiresAt != nil && !d.StageExpiresAt.IsZero() {
		_, _ = fmt.Fprintf(tw, "Stage Expires At:\t%s\n", d.StageExpiresAt.UTC().Format(time.RFC3339))
	}
	return tw.Flush()
}

func slugify(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case unicode.IsSpace(r) || r == '-' || r == '_' || r == '/':
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "profile"
	}
	if len(out) > 64 {
		out = strings.TrimRight(out[:64], "-")
	}
	return out
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func derefStringSlice(p *[]string) []string {
	if p == nil {
		return nil
	}
	return *p
}

func derefBool(p *bool) bool {
	return p != nil && *p
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func onOff(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func joinRoutingModes(modes []gen.ModelRoutingMode) string {
	if len(modes) == 0 {
		return "-"
	}
	out := make([]string, len(modes))
	for i, m := range modes {
		out[i] = string(m)
	}
	return strings.Join(out, ",")
}
