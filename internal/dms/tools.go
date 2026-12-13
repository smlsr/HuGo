package dms

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	store "github.com/hugo-ai/hugo/internal/store/dms"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolDMSend opens or reuses a 1:1 DM and sends a message to another bot or named task.
	ToolDMSend = "dm_send"

	// ToolDMRead reads recent messages in a 1:1 DM conversation.
	ToolDMRead = "dm_read"

	// ToolDMList lists a bot's active 1:1 DM conversations.
	ToolDMList = "dm_list"

	// ToolMessageBotAlias provides backwards-compatible alias routing through dm_send.
	ToolMessageBotAlias = "message_bot"
)

// ToolRegistrationOptions configures how dm_* tools are registered for a running bot.
type ToolRegistrationOptions struct {
	AccountID           string
	BotID               string
	FromAddress         string
	RootID              string
	IncludeMessageAlias bool
}

// RegisterTools registers `dm_send`, `dm_read`, `dm_list` (and optionally `message_bot` alias)
// onto reg with ActionKindShare / ReadOnly annotations and untrusted inter-agent provenance.
func RegisterTools(reg *loop.ToolRegistry, svc *Service, opts ToolRegistrationOptions) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	if svc == nil {
		return fmt.Errorf("%w: dm service is required", ports.ErrInvalidInput)
	}

	sendHandler := func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			DMID         string                 `json:"dm_id"`
			ToAddress    string                 `json:"to_address"`
			To           string                 `json:"to"`
			FromAddress  string                 `json:"from_address"`
			Intent       string                 `json:"intent"`
			Text         string                 `json:"text"`
			Data         map[string]any         `json:"data"`
			ArtifactRefs []store.ArtifactRefRow `json:"artifact_refs"`
			Reply        string                 `json:"reply"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid dm_send args: %v", ports.ErrInvalidInput, err)
		}
		acctID := firstNonEmpty(opts.AccountID, accountFromCtx(ctx))
		boundFrom := strings.TrimSpace(opts.FromAddress)
		if boundFrom == "" {
			return loop.ToolResult{}, fmt.Errorf("%w: sender address is not bound in tool harness", ports.ErrInvalidInput)
		}
		if argFrom := strings.TrimSpace(args.FromAddress); argFrom != "" && !strings.EqualFold(argFrom, boundFrom) {
			return loop.ToolResult{}, fmt.Errorf("%w: from_address must match bound bot address %s", ports.ErrInvalidInput, boundFrom)
		}
		fromAddr := boundFrom
		toAddr := firstNonEmpty(args.ToAddress, args.To)
		rootID := firstNonEmpty(opts.RootID, tc.RunID)

		if strings.TrimSpace(args.DMID) != "" {
			res, err := svc.SendDirectMessage(ports.WithAccount(ctx, acctID), SendInput{
				AccountID:    acctID,
				DMID:         args.DMID,
				FromAddress:  fromAddr,
				Intent:       args.Intent,
				Text:         args.Text,
				Data:         args.Data,
				ArtifactRefs: args.ArtifactRefs,
				Reply:        args.Reply,
				RootID:       rootID,
				Unattended:   true,
			})
			if err != nil {
				return loop.ToolResult{}, err
			}
			payload := map[string]any{
				"dm_id":      res.DM.ID,
				"message_id": res.Message.ID,
				"delivery":   res.Delivery,
				"hop":        res.Message.Hop,
			}
			if res.PeerRequest != nil {
				payload["peer_request_id"] = res.PeerRequest.ID
			}
			raw, _ := json.Marshal(payload)
			return loop.ToolResult{
				Content:   string(raw),
				Untrusted: true,
				Source:    "inter_agent",
				Summary:   fmt.Sprintf("sent DM message to %s (%s)", res.Message.ToAddress, res.Delivery),
			}, nil
		}

		res, err := svc.OpenDirectMessage(ports.WithAccount(ctx, acctID), OpenInput{
			AccountID:    acctID,
			FromAddress:  fromAddr,
			ToAddress:    toAddr,
			Intent:       args.Intent,
			Text:         args.Text,
			Data:         args.Data,
			ArtifactRefs: args.ArtifactRefs,
			Reply:        args.Reply,
			RootID:       rootID,
			Unattended:   true,
		})
		if err != nil {
			return loop.ToolResult{}, err
		}
		payload := map[string]any{
			"dm_id":      res.DM.ID,
			"message_id": res.Message.ID,
			"delivery":   res.Delivery,
			"hop":        res.Message.Hop,
		}
		if res.PeerRequest != nil {
			payload["peer_request_id"] = res.PeerRequest.ID
		}
		raw, _ := json.Marshal(payload)
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "inter_agent",
			Summary:   fmt.Sprintf("opened DM %s with %s (%s)", res.DM.ID, toAddr, res.Delivery),
		}, nil
	}

	if err := reg.Register(ToolDMSend, sendHandler, nil,
		loop.WithActionKind(ports.ActionKindShare),
		loop.WithUntrusted("inter_agent"),
	); err != nil {
		return err
	}

	if opts.IncludeMessageAlias {
		_ = reg.Replace(ToolMessageBotAlias, sendHandler, nil,
			loop.WithActionKind(ports.ActionKindShare),
			loop.WithUntrusted("inter_agent"),
		)
	}

	if err := reg.Register(ToolDMRead, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			DMID   string `json:"dm_id"`
			Cursor string `json:"cursor"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid dm_read args: %v", ports.ErrInvalidInput, err)
		}
		acctID := firstNonEmpty(opts.AccountID, accountFromCtx(ctx))
		acctCtx := ports.WithAccount(ctx, acctID)

		// Verify the bound caller endpoint is a participant in args.DMID (404 otherwise).
		dm, err := svc.GetDirectMessage(acctCtx, acctID, args.DMID)
		if err != nil {
			return loop.ToolResult{}, err
		}
		boundFrom := strings.TrimSpace(opts.FromAddress)
		boundBot := firstNonEmpty(opts.BotID, tc.BotID)
		isParticipant := false
		if boundFrom != "" {
			if callerEP, rErr := svc.resolver.Resolve(acctCtx, boundFrom); rErr == nil && callerEP.AccountID == acctID {
				isParticipant = matchesParticipant(callerEP, dm.Initiator) || matchesParticipant(callerEP, dm.Recipient)
			}
		} else if boundBot != "" {
			isParticipant = (dm.Initiator.ParticipantAccountID == acctID && dm.Initiator.ParticipantBotID == boundBot) ||
				(dm.Recipient.ParticipantAccountID == acctID && dm.Recipient.ParticipantBotID == boundBot)
		}
		if !isParticipant {
			return loop.ToolResult{}, ports.ErrNotFound
		}

		msgs, nextCursor, err := svc.ListDirectMessageMessages(acctCtx, acctID, args.DMID, args.Cursor, args.Limit)
		if err != nil {
			return loop.ToolResult{}, err
		}
		payload := map[string]any{
			"dm_id":    args.DMID,
			"messages": msgs,
		}
		if nextCursor != "" {
			payload["next_cursor"] = nextCursor
		}
		raw, _ := json.Marshal(payload)
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "inter_agent",
			Summary:   fmt.Sprintf("read %d messages from DM %s", len(msgs), args.DMID),
		}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: true}, loop.WithUntrusted("inter_agent")); err != nil {
		return err
	}

	if err := reg.Register(ToolDMList, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			TaskSlug string `json:"task_slug"`
			Status   string `json:"status"`
			Cursor   string `json:"cursor"`
			Limit    int    `json:"limit"`
		}
		if len(tc.Call.Arguments) > 0 {
			_ = json.Unmarshal(tc.Call.Arguments, &args)
		}
		acctID := firstNonEmpty(opts.AccountID, accountFromCtx(ctx))
		botID := firstNonEmpty(opts.BotID, tc.BotID)
		if strings.TrimSpace(botID) == "" {
			return loop.ToolResult{}, fmt.Errorf("%w: bot_id is required for dm_list", ports.ErrInvalidInput)
		}
		dms, nextCursor, err := svc.ListBotDirectMessages(ports.WithAccount(ctx, acctID), acctID, botID, args.TaskSlug, args.Status, args.Cursor, args.Limit)
		if err != nil {
			return loop.ToolResult{}, err
		}
		payload := map[string]any{
			"dms": dms,
		}
		if nextCursor != "" {
			payload["next_cursor"] = nextCursor
		}
		raw, _ := json.Marshal(payload)
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "inter_agent",
			Summary:   fmt.Sprintf("listed %d DMs for bot %s", len(dms), botID),
		}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: true}, loop.WithUntrusted("inter_agent")); err != nil {
		return err
	}

	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func accountFromCtx(ctx context.Context) string {
	acct, _ := ports.RequireAccount(ctx)
	return acct
}
