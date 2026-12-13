package delegate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/dms"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// RegisterMessageBotDMAlias replaces the legacy `message_bot` tool with an adapter that
// accepts either `to_address` (CAP-BOT-ROOMS-03 addressing) or legacy `bot_id`, routing
// through the CAP-BOT-ROOMS-03 DM service so all agent-to-agent messages share the same
// 1:1 DM pair_key, PeerGate admission, and D-090 guards.
func RegisterMessageBotDMAlias(reg *loop.ToolRegistry, dmSvc *dms.Service, accountID, fromAddress, rootID string) error {
	if reg == nil || dmSvc == nil {
		return fmt.Errorf("%w: registry and dm service are required", ports.ErrInvalidInput)
	}
	return reg.Replace(ToolMessageBot, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			ToAddress string         `json:"to_address"`
			BotID     string         `json:"bot_id"`
			Text      string         `json:"text"`
			Intent    string         `json:"intent"`
			Data      map[string]any `json:"data"`
			Reply     string         `json:"reply"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid message_bot args: %v", ports.ErrInvalidInput, err)
		}
		toAddr := strings.TrimSpace(args.ToAddress)
		if toAddr == "" && strings.TrimSpace(args.BotID) != "" {
			toAddr = "@" + strings.TrimSpace(args.BotID)
		}
		res, err := dmSvc.OpenDirectMessage(ports.WithAccount(ctx, accountID), dms.OpenInput{
			AccountID:   accountID,
			FromAddress: fromAddress,
			ToAddress:   toAddr,
			Intent:      args.Intent,
			Text:        args.Text,
			Data:        args.Data,
			Reply:       args.Reply,
			RootID:      rootID,
			Unattended:  true,
		})
		if err != nil {
			return loop.ToolResult{}, err
		}
		raw, _ := json.Marshal(map[string]any{
			"dm_id":      res.DM.ID,
			"message_id": res.Message.ID,
			"delivery":   res.Delivery,
		})
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "inter_agent",
			Summary:   fmt.Sprintf("message_bot -> DM %s (%s)", res.DM.ID, res.Delivery),
		}, nil
	}, nil, loop.WithActionKind(ports.ActionKindShare), loop.WithUntrusted("inter_agent"))
}
