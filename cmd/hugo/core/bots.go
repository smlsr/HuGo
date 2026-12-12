package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

var ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// NewBotsCommand constructs `hugo bots` with `list`, `create`, and `show`.
func NewBotsCommand(deps *Deps) *cobra.Command {
	botsCmd := &cobra.Command{
		Use:                "bots",
		Short:              "Manage HUGO bots (list, create, show)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &UsageError{Msg: "hugo bots: unknown subcommand (valid: list, create, show)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	botsCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo bots: invalid flag"}
	})
	botsCmd.AddCommand(
		newBotsListCommand(deps),
		newBotsCreateCommand(deps),
		newBotsShowCommand(deps),
	)
	return botsCmd
}

func newBotsListCommand(deps *Deps) *cobra.Command {
	var (
		limit  int
		cursor string
	)
	cmd := &cobra.Command{
		Use:                "list",
		Short:              "List bots visible to the current identity",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &UsageError{Msg: "hugo bots list: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("limit") && (limit < 1 || limit > 200) {
				return &UsageError{Msg: "hugo bots list: --limit must be between 1 and 200"}
			}
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}
			params := &gen.ListBotsParams{}
			if cmd.Flags().Changed("limit") {
				l := gen.Limit(limit)
				params.Limit = &l
			}
			if c := strings.TrimSpace(cursor); c != "" {
				cur := gen.Cursor(c)
				params.Cursor = &cur
			}

			resp, err := client.ListBotsWithResponse(cmd.Context(), params)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "bots_list_error")
				return fmt.Errorf("list bots: %w", err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "bots_list_failed")
				return FormatAPIError("list bots", resp.StatusCode(), resp.Body, nil)
			}

			deps.EmitEvent(cmd.Context(), "", "", "", "bots_list_ok")
			if deps.opts().JSON {
				return WriteJSON(deps.out(), resp.JSON200)
			}
			return writeBotsTable(deps.out(), resp.JSON200.Items)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo bots list: invalid flag"}
	})
	cmd.Flags().IntVar(&limit, "limit", 0, "Maximum number of bots to return (1-200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from a previous list call")
	return cmd
}

func newBotsCreateCommand(deps *Deps) *cobra.Command {
	var (
		name         string
		instructions string
		placement    string
		approvalMode string
		memoryOn     bool
	)
	cmd := &cobra.Command{
		Use:                "create",
		Short:              "Create a new bot",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &UsageError{Msg: "hugo bots create: unexpected argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			n := strings.TrimSpace(name)
			if n == "" {
				return &UsageError{Msg: "hugo bots create: --name is required"}
			}
			pl := strings.TrimSpace(placement)
			if pl != "" && pl != "host" && pl != "companion" && pl != "host_with_failover" {
				return &UsageError{Msg: "hugo bots create: --placement must be host, companion, or host_with_failover"}
			}
			am := strings.TrimSpace(approvalMode)
			if am != "" && am != "ask" && am != "auto" && am != "full" {
				return &UsageError{Msg: "hugo bots create: --approval-mode must be ask, auto, or full"}
			}

			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}

			body := gen.CreateBotJSONRequestBody{
				"name": n,
			}
			if cmd.Flags().Changed("instructions") {
				body["instructions"] = instructions
			}
			if pl != "" {
				body["placement"] = pl
			}
			if am != "" {
				body["approval_mode"] = am
			}
			if cmd.Flags().Changed("memory") {
				body["memory_on"] = memoryOn
			}

			idemKey := deps.nextIdempotencyKey()
			resp, err := client.CreateBotWithResponse(cmd.Context(), &gen.CreateBotParams{
				IdempotencyKey: &idemKey,
			}, body)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "bots_create_error")
				return fmt.Errorf("create bot: %w", err)
			}
			if (resp.StatusCode() != http.StatusOK && resp.StatusCode() != http.StatusCreated) || resp.JSON200 == nil {
				// Allow 201 Created decoded directly into gen.Bot if server returns 201.
				if resp.StatusCode() == http.StatusCreated && len(resp.Body) > 0 {
					var created gen.Bot
					if uErr := json.Unmarshal(resp.Body, &created); uErr == nil {
						deps.EmitEvent(cmd.Context(), "", derefString(created.Id), "", "bots_create_ok")
						if deps.opts().JSON {
							return WriteJSON(deps.out(), created)
						}
						return writeBotDetail(deps.out(), created)
					}
				}
				deps.EmitEvent(cmd.Context(), "", "", "", "bots_create_failed")
				return FormatAPIError("create bot", resp.StatusCode(), resp.Body, nil)
			}

			bot := *resp.JSON200
			deps.EmitEvent(cmd.Context(), "", derefString(bot.Id), "", "bots_create_ok")
			if deps.opts().JSON {
				return WriteJSON(deps.out(), bot)
			}
			return writeBotDetail(deps.out(), bot)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo bots create: invalid flag"}
	})
	cmd.Flags().StringVar(&name, "name", "", "Bot name (required)")
	cmd.Flags().StringVar(&instructions, "instructions", "", "System instructions for the bot")
	cmd.Flags().StringVar(&placement, "placement", "", "Bot placement: host, companion, or host_with_failover")
	cmd.Flags().StringVar(&approvalMode, "approval-mode", "", "Approval mode: ask, auto, or full")
	cmd.Flags().BoolVar(&memoryOn, "memory", true, "Enable long-term bot memory")
	return cmd
}

func newBotsShowCommand(deps *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "show <bot>",
		Short:              "Show details for a bot by ID or name",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &UsageError{Msg: "hugo bots show: requires <bot> argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}
			bot, err := resolveBot(cmd.Context(), client, strings.TrimSpace(args[0]))
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", "", "bots_show_failed")
				return err
			}
			deps.EmitEvent(cmd.Context(), "", derefString(bot.Id), "", "bots_show_ok")
			if deps.opts().JSON {
				return WriteJSON(deps.out(), bot)
			}
			return writeBotDetail(deps.out(), bot)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo bots show: invalid flag"}
	})
	return cmd
}

// NewChatCommand constructs `hugo chat <bot> <text>`, sending a message to a
// bot conversation and streaming run events to stdout.
func NewChatCommand(deps *Deps) *cobra.Command {
	var conversationID string
	cmd := &cobra.Command{
		Use:                "chat <bot> <text>",
		Short:              "Send a message to a bot and stream the response",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) < 2 || strings.TrimSpace(args[0]) == "" || strings.TrimSpace(strings.Join(args[1:], " ")) == "" {
				return &UsageError{Msg: "hugo chat: requires <bot> and <text> arguments"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			botRef := strings.TrimSpace(args[0])
			text := strings.TrimSpace(strings.Join(args[1:], " "))
			return runChat(cmd.Context(), deps, botRef, text, strings.TrimSpace(conversationID))
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo chat: invalid flag"}
	})
	cmd.Flags().StringVar(&conversationID, "conversation", "", "Existing conversation ID to append to")
	return cmd
}

func runChat(ctx context.Context, deps *Deps, botRef, text, conversationID string) error {
	target, err := deps.ResolveTarget(true, false)
	if err != nil {
		return err
	}
	client, _, err := deps.NewAPIClient(ctx, target, false)
	if err != nil {
		return err
	}

	botID, err := resolveBotID(ctx, client, botRef)
	if err != nil {
		deps.EmitEvent(ctx, "", "", "", "chat_bot_resolve_failed")
		return err
	}

	convID := conversationID
	if convID == "" {
		createKey := deps.nextIdempotencyKey()
		convResp, err := client.CreateConversationWithResponse(ctx, botID, &gen.CreateConversationParams{
			IdempotencyKey: &createKey,
		}, gen.CreateConversationJSONRequestBody{
			"kind": "direct",
		})
		if err != nil {
			deps.EmitEvent(ctx, "", botID, "", "chat_conv_error")
			return fmt.Errorf("create conversation: %w", err)
		}
		if (convResp.StatusCode() != http.StatusOK && convResp.StatusCode() != http.StatusCreated) || convResp.JSON200 == nil {
			if convResp.StatusCode() == http.StatusCreated && len(convResp.Body) > 0 {
				var conv gen.Conversation
				if uErr := json.Unmarshal(convResp.Body, &conv); uErr == nil && derefString(conv.Id) != "" {
					convID = derefString(conv.Id)
				}
			}
			if convID == "" {
				deps.EmitEvent(ctx, "", botID, "", "chat_conv_failed")
				return FormatAPIError("create conversation", convResp.StatusCode(), convResp.Body, nil)
			}
		} else {
			convID = derefString(convResp.JSON200.Id)
		}
		if convID == "" {
			return errors.New("create conversation returned empty id")
		}
	}

	sendKey := deps.nextIdempotencyKey()
	sendResp, err := client.SendMessageWithResponse(ctx, convID, &gen.SendMessageParams{
		IdempotencyKey: &sendKey,
	}, gen.SendMessageJSONRequestBody{
		"content": text,
		"blocks": []map[string]any{
			{"kind": "text", "text": text},
		},
	})
	if err != nil {
		deps.EmitEvent(ctx, "", botID, "", "chat_send_error")
		return fmt.Errorf("send message: %w", err)
	}

	if sendResp.StatusCode() == http.StatusAccepted {
		deps.EmitEvent(ctx, "", botID, "", "chat_queued")
		if deps.opts().JSON {
			return WriteJSON(deps.out(), map[string]any{
				"status":          "queued",
				"bot_id":          botID,
				"conversation_id": convID,
			})
		}
		_, err = fmt.Fprintf(deps.out(), "Message queued (bot offline, conversation=%s).\n", convID)
		return err
	}

	if sendResp.StatusCode() < 200 || sendResp.StatusCode() >= 300 {
		deps.EmitEvent(ctx, "", botID, "", "chat_send_failed")
		return FormatAPIError("send message", sendResp.StatusCode(), sendResp.Body, nil)
	}

	runID := extractRunID(sendResp.Body, sendResp.HTTPResponse)
	if runID == "" {
		// Synchronous fallback if the server returned an inline text response.
		fields := decodeJSONMap(sendResp.Body)
		if reply := firstStringField(fields, "text", "reply", "content"); reply != "" {
			deps.EmitEvent(ctx, "", botID, "", "chat_sync_ok")
			if deps.opts().JSON {
				return WriteJSON(deps.out(), fields)
			}
			_, err = fmt.Fprintln(deps.out(), reply)
			return err
		}
		return errors.New("send message response missing run_id")
	}

	streamClient, _, err := deps.NewAPIClient(ctx, target, true)
	if err != nil {
		return err
	}
	httpResp, err := streamClient.ClientInterface.StreamRunEvents(ctx, runID, nil, func(_ context.Context, req *http.Request) error {
		req.Header.Set("Accept", "text/event-stream, application/x-ndjson, application/json")
		return nil
	})
	if err != nil {
		deps.EmitEvent(ctx, "", botID, runID, "chat_stream_error")
		return fmt.Errorf("stream run events: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	if httpResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(httpResp.Body, 1<<20))
		deps.EmitEvent(ctx, "", botID, runID, "chat_stream_failed")
		return FormatAPIError("stream run events", httpResp.StatusCode, body, nil)
	}

	return consumeRunStream(ctx, deps, botID, runID, httpResp.Header.Get("Content-Type"), httpResp.Body)
}

func extractRunID(body []byte, resp *http.Response) string {
	if resp != nil {
		if h := strings.TrimSpace(resp.Header.Get("X-Hugo-Run-Id")); h != "" {
			return h
		}
	}
	fields := decodeJSONMap(body)
	if id := firstStringField(fields, "run_id"); id != "" {
		return id
	}
	if nested, ok := fields["run"].(map[string]any); ok {
		if id := firstStringField(nested, "id", "run_id"); id != "" {
			return id
		}
	}
	return ""
}

func consumeRunStream(ctx context.Context, deps *Deps, botID, runID, contentType string, r io.Reader) error {
	ct := strings.ToLower(contentType)
	var frames [][]byte
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "ndjson") {
		raw, err := io.ReadAll(io.LimitReader(r, maxResponseBodyBytes))
		if err != nil {
			return fmt.Errorf("read run events: %w", err)
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			deps.EmitEvent(ctx, "", botID, runID, "chat_finished")
			return nil
		}
		if trimmed[0] == '[' {
			var arr []json.RawMessage
			if err := json.Unmarshal(trimmed, &arr); err != nil {
				return fmt.Errorf("decode run events array: %w", err)
			}
			for _, item := range arr {
				frames = append(frames, item)
			}
		} else {
			var wrapper struct {
				Items []json.RawMessage `json:"items"`
			}
			if err := json.Unmarshal(trimmed, &wrapper); err == nil && len(wrapper.Items) > 0 {
				for _, item := range wrapper.Items {
					frames = append(frames, item)
				}
			} else {
				frames = append(frames, trimmed)
			}
		}
		state := &streamState{}
		for _, frame := range frames {
			done, err := handleStreamFrame(ctx, deps, botID, runID, frame, state)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		}
		return finalizeTextStream(deps, state)
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	isSSE := strings.Contains(ct, "text/event-stream")
	state := &streamState{}
	var sseBuf []string

	flushSSE := func() (bool, error) {
		if len(sseBuf) == 0 {
			return false, nil
		}
		payload := strings.TrimSpace(strings.Join(sseBuf, "\n"))
		sseBuf = sseBuf[:0]
		if payload == "" || payload == "[DONE]" {
			return payload == "[DONE]", nil
		}
		return handleStreamFrame(ctx, deps, botID, runID, []byte(payload), state)
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if isSSE || strings.HasPrefix(line, "data:") || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "id:") || strings.HasPrefix(line, ":") {
			isSSE = true
			if line == "" {
				done, err := flushSSE()
				if err != nil {
					return err
				}
				if done {
					return nil
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if strings.HasPrefix(line, "data:") {
				sseBuf = append(sseBuf, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
			continue
		}

		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		done, err := handleStreamFrame(ctx, deps, botID, runID, []byte(trimmed), state)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		deps.EmitEvent(ctx, "", botID, runID, "chat_stream_read_error")
		return fmt.Errorf("read run stream: %w", err)
	}
	if done, err := flushSSE(); err != nil {
		return err
	} else if done {
		return nil
	}
	return finalizeTextStream(deps, state)
}

type streamState struct {
	wroteText    bool
	endedNewline bool
}

func handleStreamFrame(ctx context.Context, deps *Deps, botID, runID string, raw []byte, state *streamState) (bool, error) {
	env, ev, err := gen.DecodeEventEnvelope(raw)
	if err != nil {
		return false, fmt.Errorf("decode stream event: %w", err)
	}

	if deps.opts().JSON {
		if err := WriteJSON(deps.out(), env); err != nil {
			return false, err
		}
	}

	switch e := ev.(type) {
	case *gen.RunDeltaEvent:
		if !deps.opts().JSON && e.Text != "" {
			if _, err := io.WriteString(deps.out(), e.Text); err != nil {
				return false, err
			}
			state.wroteText = true
			state.endedNewline = strings.HasSuffix(e.Text, "\n")
		}
	case *gen.MessageCreatedEvent:
		if !deps.opts().JSON && !state.wroteText && strings.EqualFold(e.Role, "assistant") {
			for _, b := range e.Blocks {
				if b.Text != "" {
					if _, err := io.WriteString(deps.out(), b.Text); err != nil {
						return false, err
					}
					state.wroteText = true
					state.endedNewline = strings.HasSuffix(b.Text, "\n")
				}
			}
		}
	case *gen.RunFinishedEvent:
		if err := finalizeTextStream(deps, state); err != nil {
			return false, err
		}
		deps.EmitEvent(ctx, env.AccountID, botID, runID, "chat_finished")
		return true, nil
	case *gen.RunFailedEvent:
		_ = finalizeTextStream(deps, state)
		deps.EmitEvent(ctx, env.AccountID, botID, runID, "chat_failed")
		msg := telemetry.ScrubString(strings.TrimSpace(e.ErrorMessage), false)
		if msg == "" {
			msg = strings.TrimSpace(e.ErrorCode)
		}
		if msg == "" {
			msg = "run failed"
		}
		return true, fmt.Errorf("run %s failed: %s", runID, msg)
	case *gen.RunCancelledEvent:
		_ = finalizeTextStream(deps, state)
		deps.EmitEvent(ctx, env.AccountID, botID, runID, "chat_cancelled")
		return true, &ExitError{Code: 1, Msg: fmt.Sprintf("run %s cancelled", runID)}
	case *gen.RunInterruptedEvent:
		_ = finalizeTextStream(deps, state)
		deps.EmitEvent(ctx, env.AccountID, botID, runID, "chat_interrupted")
		return true, &ExitError{Code: 1, Msg: fmt.Sprintf("run %s interrupted", runID)}
	}
	return false, nil
}

func finalizeTextStream(deps *Deps, state *streamState) error {
	if !deps.opts().JSON && state.wroteText && !state.endedNewline {
		state.endedNewline = true
		_, err := io.WriteString(deps.out(), "\n")
		return err
	}
	return nil
}

// NewRunsCommand constructs `hugo runs` with `show` and `cancel`.
func NewRunsCommand(deps *Deps) *cobra.Command {
	runsCmd := &cobra.Command{
		Use:                "runs",
		Short:              "Inspect or cancel bot runs (show, cancel)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &UsageError{Msg: "hugo runs: unknown subcommand (valid: show, cancel)"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	runsCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo runs: invalid flag"}
	})
	runsCmd.AddCommand(
		newRunsShowCommand(deps),
		newRunsCancelCommand(deps),
	)
	return runsCmd
}

func newRunsShowCommand(deps *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "show <run-id>",
		Short:              "Show details for a run",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &UsageError{Msg: "hugo runs show: requires <run-id> argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			runID := strings.TrimSpace(args[0])
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}
			resp, err := client.GetRunWithResponse(cmd.Context(), runID)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", runID, "runs_show_error")
				return fmt.Errorf("get run: %w", err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				deps.EmitEvent(cmd.Context(), "", "", runID, "runs_show_failed")
				return FormatAPIError("get run", resp.StatusCode(), resp.Body, nil)
			}

			r := *resp.JSON200
			deps.EmitEvent(cmd.Context(), "", derefString(r.BotId), derefString(r.Id), "runs_show_ok")
			if deps.opts().JSON {
				return WriteJSON(deps.out(), r)
			}
			return writeRunDetail(deps.out(), r)
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo runs show: invalid flag"}
	})
	return cmd
}

func newRunsCancelCommand(deps *Deps) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:                "cancel <run-id>",
		Short:              "Cancel a running bot execution",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return &UsageError{Msg: "hugo runs cancel: requires <run-id> argument"}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			runID := strings.TrimSpace(args[0])
			target, err := deps.ResolveTarget(true, false)
			if err != nil {
				return err
			}
			client, _, err := deps.NewAPIClient(cmd.Context(), target, false)
			if err != nil {
				return err
			}
			body := gen.CancelRunJSONRequestBody{}
			if strings.TrimSpace(reason) != "" {
				body["reason"] = strings.TrimSpace(reason)
			}
			idemKey := deps.nextIdempotencyKey()
			resp, err := client.CancelRunWithResponse(cmd.Context(), runID, &gen.CancelRunParams{
				IdempotencyKey: &idemKey,
			}, body)
			if err != nil {
				deps.EmitEvent(cmd.Context(), "", "", runID, "runs_cancel_error")
				return fmt.Errorf("cancel run: %w", err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				deps.EmitEvent(cmd.Context(), "", "", runID, "runs_cancel_failed")
				return FormatAPIError("cancel run", resp.StatusCode(), resp.Body, nil)
			}

			r := *resp.JSON200
			deps.EmitEvent(cmd.Context(), "", derefString(r.BotId), derefString(r.Id), "runs_cancel_ok")
			if deps.opts().JSON {
				return WriteJSON(deps.out(), r)
			}
			status := derefString(r.Status)
			if status == "" {
				status = "cancelled"
			}
			_, err = fmt.Fprintf(deps.out(), "run %s: %s\n", derefString(r.Id), status)
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "hugo runs cancel: invalid flag"}
	})
	cmd.Flags().StringVar(&reason, "reason", "", "Optional cancellation reason")
	return cmd
}

func resolveBot(ctx context.Context, client *gen.ClientWithResponses, ref string) (gen.Bot, error) {
	if ulidPattern.MatchString(ref) {
		return fetchBotByID(ctx, client, ref)
	}
	listResp, err := client.ListBotsWithResponse(ctx, &gen.ListBotsParams{})
	if err == nil && listResp.StatusCode() == http.StatusOK && listResp.JSON200 != nil {
		for _, b := range listResp.JSON200.Items {
			if strings.EqualFold(derefString(b.Name), ref) || derefString(b.Id) == ref {
				if id := derefString(b.Id); id != "" {
					return fetchBotByID(ctx, client, id)
				}
				return b, nil
			}
		}
	}
	return fetchBotByID(ctx, client, ref)
}

func resolveBotID(ctx context.Context, client *gen.ClientWithResponses, ref string) (string, error) {
	if ulidPattern.MatchString(ref) {
		return ref, nil
	}
	listResp, err := client.ListBotsWithResponse(ctx, &gen.ListBotsParams{})
	if err != nil {
		return "", fmt.Errorf("list bots: %w", err)
	}
	if listResp.StatusCode() == http.StatusOK && listResp.JSON200 != nil {
		for _, b := range listResp.JSON200.Items {
			if strings.EqualFold(derefString(b.Name), ref) || derefString(b.Id) == ref {
				if id := derefString(b.Id); id != "" {
					return id, nil
				}
			}
		}
	}
	return ref, nil
}

func fetchBotByID(ctx context.Context, client *gen.ClientWithResponses, botID string) (gen.Bot, error) {
	resp, err := client.GetBotWithResponse(ctx, botID)
	if err != nil {
		return gen.Bot{}, fmt.Errorf("get bot: %w", err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return gen.Bot{}, FormatAPIError("get bot", resp.StatusCode(), resp.Body, nil)
	}
	return *resp.JSON200, nil
}

func writeBotsTable(w io.Writer, items []gen.Bot) error {
	if len(items) == 0 {
		_, err := fmt.Fprintln(w, "No bots found.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tPLACEMENT\tAPPROVAL\tMEMORY\tVERSION")
	for _, b := range items {
		mem := "off"
		if derefBool(b.MemoryOn) {
			mem = "on"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\n",
			dashIfEmpty(derefString(b.Id)),
			dashIfEmpty(derefString(b.Name)),
			dashIfEmpty(derefString(b.Placement)),
			dashIfEmpty(derefString(b.ApprovalMode)),
			mem,
			derefInt64(b.Version),
		)
	}
	return tw.Flush()
}

func writeBotDetail(w io.Writer, b gen.Bot) error {
	mem := "off"
	if derefBool(b.MemoryOn) {
		mem = "on"
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "ID:\t%s\n", dashIfEmpty(derefString(b.Id)))
	_, _ = fmt.Fprintf(tw, "Name:\t%s\n", dashIfEmpty(derefString(b.Name)))
	_, _ = fmt.Fprintf(tw, "Placement:\t%s\n", dashIfEmpty(derefString(b.Placement)))
	_, _ = fmt.Fprintf(tw, "Approval Mode:\t%s\n", dashIfEmpty(derefString(b.ApprovalMode)))
	_, _ = fmt.Fprintf(tw, "Memory:\t%s\n", mem)
	_, _ = fmt.Fprintf(tw, "Version:\t%d\n", derefInt64(b.Version))
	if cid := derefString(b.ComputerId); cid != "" {
		_, _ = fmt.Fprintf(tw, "Computer ID:\t%s\n", cid)
	}
	if instr := derefString(b.Instructions); instr != "" {
		_, _ = fmt.Fprintf(tw, "Instructions:\t%s\n", instr)
	}
	return tw.Flush()
}

func writeRunDetail(w io.Writer, r gen.Run) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "ID:\t%s\n", dashIfEmpty(derefString(r.Id)))
	_, _ = fmt.Fprintf(tw, "Bot ID:\t%s\n", dashIfEmpty(derefString(r.BotId)))
	_, _ = fmt.Fprintf(tw, "Conversation:\t%s\n", dashIfEmpty(derefString(r.ConversationId)))
	_, _ = fmt.Fprintf(tw, "Status:\t%s\n", dashIfEmpty(derefString(r.Status)))
	_, _ = fmt.Fprintf(tw, "Origin:\t%s\n", dashIfEmpty(derefString(r.Origin)))
	_, _ = fmt.Fprintf(tw, "Fence:\t%d\n", derefInt64(r.Fence))
	_, _ = fmt.Fprintf(tw, "Started At:\t%s\n", formatTimePtr(r.StartedAt))
	_, _ = fmt.Fprintf(tw, "Ended At:\t%s\n", formatTimePtr(r.EndedAt))
	return tw.Flush()
}

func formatTimePtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
