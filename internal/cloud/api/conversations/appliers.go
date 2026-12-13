package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// CommandKindCreateConversation is the durable cloud->bot command kind
	// enqueued when creating a conversation while the bot is offline (F4 Sync).
	CommandKindCreateConversation = "conversation.create"

	// CommandKindSendMessage is the durable cloud->bot command kind enqueued
	// when sending a message while the bot is offline (F4 Sync).
	CommandKindSendMessage = "conversation.send_message"
)

// CreateConversationCommandPayload is the JSON payload carried inside a
// CommandKindCreateConversation command.
type CreateConversationCommandPayload struct {
	ConversationID  string                      `json:"conversation_id"`
	BotID           string                      `json:"bot_id"`
	Kind            string                      `json:"kind"`
	Title           string                      `json:"title,omitempty"`
	ChannelID       string                      `json:"channel_id,omitempty"`
	ParentID        string                      `json:"parent_id,omitempty"`
	ActiveSelection *modelselect.ModelSelection `json:"active_selection,omitempty"`
	CreatedAt       time.Time                   `json:"created_at"`
}

// SendMessageCommandPayload is the JSON payload carried inside a
// CommandKindSendMessage command.
type SendMessageCommandPayload struct {
	ConversationID string                  `json:"conversation_id"`
	BotID          string                  `json:"bot_id"`
	MessageID      string                  `json:"message_id"`
	RunID          string                  `json:"run_id"`
	Role           string                  `json:"role"`
	Blocks         []gen.EventMessageBlock `json:"blocks"`
	Origin         string                  `json:"origin"`
	ParentRun      string                  `json:"parent_run,omitempty"`
	SelectionPin   *RunSelectionPin        `json:"selection_pin,omitempty"`
	CreatedAt      time.Time               `json:"created_at"`
}

// ApplierConfig configures the bot-side conversation command applier and local
// hugod handler.
type ApplierConfig struct {
	Bots             ports.BotRepo[bots.Bot]
	Conversations    ports.ConversationRepo[bots.Conversation]
	Messages         ports.MessageRepo[bots.Message]
	Runs             ports.RunRepo[bots.Run]
	Tx               ports.Tx
	Clock            ports.Clock
	Logger           *slog.Logger
	Bus              ports.Bus
	ActiveSelections ActiveSelectionStore
	RunSelections    RunSelectionStore
	OnRunQueued      func(ctx context.Context, run bots.Run, pin RunSelectionPin) error
}

// Applier applies queued cloud->bot conversation commands idempotently on hugod
// via ports.Appliers.
type Applier struct {
	bots             ports.BotRepo[bots.Bot]
	conversations    ports.ConversationRepo[bots.Conversation]
	messages         ports.MessageRepo[bots.Message]
	runs             ports.RunRepo[bots.Run]
	tx               ports.Tx
	clock            ports.Clock
	logger           *slog.Logger
	bus              ports.Bus
	activeSelections ActiveSelectionStore
	runSelections    RunSelectionStore
	onRunQueued      func(ctx context.Context, run bots.Run, pin RunSelectionPin) error
}

// NewApplier constructs a bot-side conversation command Applier.
func NewApplier(cfg ApplierConfig) (*Applier, error) {
	if cfg.Bots == nil || cfg.Conversations == nil || cfg.Messages == nil || cfg.Runs == nil {
		return nil, fmt.Errorf("%w: conversations applier requires bots, conversations, messages, and runs repos", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	selStore := cfg.ActiveSelections
	runStore := cfg.RunSelections
	if selStore == nil || runStore == nil {
		mem := NewMemorySelectionStore()
		if selStore == nil {
			selStore = mem
		}
		if runStore == nil {
			runStore = mem
		}
	}
	return &Applier{
		bots:             cfg.Bots,
		conversations:    cfg.Conversations,
		messages:         cfg.Messages,
		runs:             cfg.Runs,
		tx:               cfg.Tx,
		clock:            clk,
		logger:           cfg.Logger,
		bus:              cfg.Bus,
		activeSelections: selStore,
		runSelections:    runStore,
		onRunQueued:      cfg.OnRunQueued,
	}, nil
}

// Register registers conversation command appliers onto reg (ports.Appliers).
func (a *Applier) Register(reg ports.Appliers) error {
	if reg == nil {
		return fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	if err := reg.Register(CommandKindCreateConversation, a.ApplyCreateConversation); err != nil {
		return err
	}
	return reg.Register(CommandKindSendMessage, a.ApplySendMessage)
}

// ApplyCreateConversation idempotently applies a conversation.create command.
func (a *Applier) ApplyCreateConversation(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct, err := resolveCommandAccount(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
	}
	ctx = ports.WithAccount(ctx, acct)

	var payload CreateConversationCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	payload.ConversationID = strings.TrimSpace(payload.ConversationID)
	payload.BotID = strings.TrimSpace(payload.BotID)
	payload.Kind = strings.TrimSpace(payload.Kind)
	if payload.Kind == "" {
		payload.Kind = "direct"
	}
	if payload.ConversationID == "" || payload.BotID == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_required_fields"}, nil
	}
	if _, valid := validConversationKinds[payload.Kind]; !valid {
		return ports.CommandResult{Rejected: true, Reason: "invalid_kind"}, nil
	}
	if payload.ActiveSelection != nil {
		if err := modelselect.ValidateModelSelection(*payload.ActiveSelection); err != nil {
			return ports.CommandResult{Rejected: true, Reason: "invalid_selection"}, nil
		}
	}

	if _, err := a.bots.Get(ctx, payload.BotID); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return ports.CommandResult{Rejected: true, Reason: "bot_not_found"}, nil
		}
		return ports.CommandResult{}, err
	}

	createdAt := payload.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = a.clock.Now().UTC()
	}
	botID := payload.BotID
	rec := bots.Conversation{
		ID:        payload.ConversationID,
		AccountID: acct,
		BotID:     &botID,
		Kind:      payload.Kind,
		CreatedAt: createdAt,
	}
	if payload.Title != "" {
		t := payload.Title
		rec.Title = &t
	}
	if payload.ChannelID != "" {
		c := payload.ChannelID
		rec.ChannelID = &c
	}
	if payload.ParentID != "" {
		p := payload.ParentID
		rec.ParentID = &p
	}

	apply := func(txCtx context.Context) error {
		if err := a.conversations.Put(txCtx, rec); err != nil {
			return err
		}
		if payload.ActiveSelection != nil && a.activeSelections != nil {
			if err := a.activeSelections.SetActiveSelection(txCtx, rec.ID, *payload.ActiveSelection); err != nil {
				return err
			}
		}
		return nil
	}
	if err := a.inTx(ctx, apply); err != nil {
		return ports.CommandResult{}, err
	}

	a.logApplied(ctx, acct, payload.BotID, "", CommandKindCreateConversation)
	return ports.CommandResult{}, nil
}

// ApplySendMessage idempotently applies a conversation.send_message command.
func (a *Applier) ApplySendMessage(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acct, err := resolveCommandAccount(ctx, cmd)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
	}
	ctx = ports.WithAccount(ctx, acct)

	var payload SendMessageCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	payload.ConversationID = strings.TrimSpace(payload.ConversationID)
	payload.MessageID = strings.TrimSpace(payload.MessageID)
	payload.RunID = strings.TrimSpace(payload.RunID)
	if payload.Role == "" {
		payload.Role = "user"
	}
	if payload.Origin == "" {
		payload.Origin = "user"
	}
	if payload.ConversationID == "" || payload.MessageID == "" || payload.RunID == "" || len(payload.Blocks) == 0 {
		return ports.CommandResult{Rejected: true, Reason: "missing_required_fields"}, nil
	}

	conv, err := a.conversations.Get(ctx, payload.ConversationID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return ports.CommandResult{Rejected: true, Reason: "conversation_not_found"}, nil
		}
		return ports.CommandResult{}, err
	}

	botID := strings.TrimSpace(payload.BotID)
	if botID == "" {
		botID = strings.TrimSpace(deref(conv.BotID))
	}
	if botID == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_bot_id"}, nil
	}
	if _, err := a.bots.Get(ctx, botID); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return ports.CommandResult{Rejected: true, Reason: "bot_not_found"}, nil
		}
		return ports.CommandResult{}, err
	}

	blocksRaw, err := json.Marshal(payload.Blocks)
	if err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_blocks"}, nil
	}

	createdAt := payload.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = a.clock.Now().UTC()
	}
	runIDCopy := payload.RunID
	msgRec := bots.Message{
		ID:             payload.MessageID,
		AccountID:      acct,
		ConversationID: conv.ID,
		Role:           payload.Role,
		Blocks:         bots.JSON(blocksRaw),
		RunID:          &runIDCopy,
		CreatedAt:      createdAt,
	}

	var pin RunSelectionPin
	if payload.SelectionPin != nil {
		pin = *payload.SelectionPin
	}
	runRec := bots.Run{
		ID:             payload.RunID,
		AccountID:      acct,
		BotID:          botID,
		ConversationID: conv.ID,
		Origin:         payload.Origin,
		Status:         "queued",
		Fence:          0,
		StartedAt:      createdAt,
	}
	if payload.ParentRun != "" {
		pr := payload.ParentRun
		runRec.ParentRun = &pr
	}
	if !pin.IsZero() {
		usageRaw, mErr := marshalRunPinUsage(pin)
		if mErr != nil {
			return ports.CommandResult{}, mErr
		}
		j := bots.JSON(usageRaw)
		runRec.Usage = &j
	}

	apply := func(txCtx context.Context) error {
		if err := a.messages.Put(txCtx, msgRec); err != nil {
			return err
		}
		if err := a.runs.Put(txCtx, runRec); err != nil {
			return err
		}
		if !pin.IsZero() && a.runSelections != nil {
			if err := a.runSelections.SetRunSelection(txCtx, runRec.ID, pin); err != nil {
				return err
			}
		}
		return nil
	}
	if err := a.inTx(ctx, apply); err != nil {
		return ports.CommandResult{}, err
	}

	if a.onRunQueued != nil {
		if err := a.onRunQueued(ctx, runRec, pin); err != nil {
			return ports.CommandResult{}, err
		}
	}

	if a.bus != nil {
		if raw, err := json.Marshal(map[string]any{
			"type":            "message.created",
			"account_id":      acct,
			"bot_id":          botID,
			"conversation_id": conv.ID,
			"message_id":      msgRec.ID,
			"run_id":          runRec.ID,
			"role":            msgRec.Role,
			"at":              createdAt.UTC().Format(time.RFC3339Nano),
		}); err == nil {
			_ = a.bus.Publish(ctx, "account:"+acct+":events", raw)
		}
	}

	a.logApplied(ctx, acct, botID, runRec.ID, CommandKindSendMessage)
	return ports.CommandResult{}, nil
}

// NewLocalHandler constructs a local hugod Handler backed by the same
// repositories as cfg so hugod serves all 5 conversation operations directly
// alongside the command appliers.
func NewLocalHandler(cfg ApplierConfig) (*Handler, error) {
	return NewHandler(Config{
		Bots:             cfg.Bots,
		Conversations:    cfg.Conversations,
		Messages:         cfg.Messages,
		Runs:             cfg.Runs,
		Tx:               cfg.Tx,
		Clock:            cfg.Clock,
		Logger:           cfg.Logger,
		Bus:              cfg.Bus,
		ActiveSelections: cfg.ActiveSelections,
		RunSelections:    cfg.RunSelections,
		OnRunQueued:      cfg.OnRunQueued,
		LocalMode:        true,
	})
}

func (a *Applier) inTx(ctx context.Context, fn func(context.Context) error) error {
	if a.tx == nil {
		return fn(ctx)
	}
	return a.tx.InTx(ctx, fn)
}

func (a *Applier) logApplied(ctx context.Context, accountID, botID, runID, kind string) {
	if a.logger == nil {
		return
	}
	a.logger.LogAttrs(ctx, slog.LevelInfo, "api.api_conversations",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", "command_applied"),
		slog.String("kind", kind),
	)
}

func resolveCommandAccount(ctx context.Context, cmd ports.Command) (string, error) {
	cmdAcct := strings.TrimSpace(cmd.AccountID)
	ctxAcct, err := ports.RequireAccount(ctx)
	if err == nil {
		if cmdAcct != "" && cmdAcct != ctxAcct {
			return "", ports.ErrNotFound
		}
		return ctxAcct, nil
	}
	if cmdAcct == "" {
		return "", ports.ErrMissingAccount
	}
	return cmdAcct, nil
}
