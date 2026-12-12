package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	rosterchannels "github.com/hugo-ai/hugo/internal/roster/channels"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// MessageRunInput carries validated metadata for a local bot turn triggered
// by a live forwarded or command-applied channel message on hugod.
type MessageRunInput struct {
	AccountID      string
	Channel        bots.Channel
	ConversationID string
	MessageID      string
	SenderID       string
	Text           string
	Blocks         []any
}

// MessageRunner executes or schedules the local bot response for a channel message
// on hugod and returns the started run ULID (if any).
type MessageRunner interface {
	RunChannelMessage(ctx context.Context, in MessageRunInput) (runID string, err error)
}

// MessageRunnerFunc adapts a function into a MessageRunner.
type MessageRunnerFunc func(ctx context.Context, in MessageRunInput) (string, error)

// RunChannelMessage invokes f(ctx, in).
func (f MessageRunnerFunc) RunChannelMessage(ctx context.Context, in MessageRunInput) (string, error) {
	if f == nil {
		return "", nil
	}
	return f(ctx, in)
}

// ApplierConfig configures the bot-side channel command appliers and local hugod handlers.
type ApplierConfig struct {
	Store *bots.Store

	Tx            ports.Tx
	Channels      ports.ChannelRepo[bots.Channel]
	Members       ChannelMemberStore
	Bots          ports.BotRepo[bots.Bot]
	Conversations ChannelConversationStore
	Messages      ports.MessageRepo[bots.Message]

	Runner         MessageRunner
	DefaultAccount string
	Clock          ports.Clock
	Logger         *slog.Logger
}

// ApplierSet bundles the bot-side command appliers for all channel mutation commands.
type ApplierSet struct {
	tx            ports.Tx
	channels      ports.ChannelRepo[bots.Channel]
	members       ChannelMemberStore
	bots          ports.BotRepo[bots.Bot]
	conversations ChannelConversationStore
	messages      ports.MessageRepo[bots.Message]

	runner MessageRunner
	clock  ports.Clock
	logger *slog.Logger
}

// NewApplierSet constructs bot-side command appliers backed by the bot SQLite store (or port fakes).
func NewApplierSet(cfg ApplierConfig) (*ApplierSet, error) {
	a := &ApplierSet{
		tx:            cfg.Tx,
		channels:      cfg.Channels,
		members:       cfg.Members,
		bots:          cfg.Bots,
		conversations: cfg.Conversations,
		messages:      cfg.Messages,
		runner:        cfg.Runner,
		clock:         cfg.Clock,
		logger:        cfg.Logger,
	}
	if cfg.Store != nil {
		if a.tx == nil {
			a.tx = cfg.Store
		}
		if a.channels == nil {
			a.channels = cfg.Store.Channels()
		}
		if a.members == nil {
			a.members = cfg.Store.ChannelMembers()
		}
		if a.bots == nil {
			a.bots = cfg.Store.Bots()
		}
		if a.conversations == nil {
			a.conversations = cfg.Store.Conversations()
		}
		if a.messages == nil {
			a.messages = cfg.Store.Messages()
		}
	}
	if a.channels == nil {
		return nil, fmt.Errorf("%w: channels repository is required", ports.ErrInvalidInput)
	}
	if a.clock == nil {
		a.clock = ports.RealClock{}
	}
	if a.logger == nil {
		a.logger = slog.New(slog.DiscardHandler)
	}
	return a, nil
}

// RegisterAppliers registers all 4 channel command appliers on reg.
func RegisterAppliers(reg ports.Appliers, cfg ApplierConfig) (*ApplierSet, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	set, err := NewApplierSet(cfg)
	if err != nil {
		return nil, err
	}
	registrations := []struct {
		cmdType string
		fn      ports.CommandApplier
	}{
		{CommandTypeCreateChannel, set.ApplyCreateChannel},
		{CommandTypeUpdateChannel, set.ApplyUpdateChannel},
		{CommandTypePutChannelMembers, set.ApplyPutChannelMembers},
		{CommandTypeSendChannelMessage, set.ApplySendChannelMessage},
	}
	for _, entry := range registrations {
		if err := reg.Register(entry.cmdType, entry.fn); err != nil {
			return nil, err
		}
	}
	return set, nil
}

// ApplyCreateChannel applies a cloud-enqueued channel.create command idempotently on hugod.
func (a *ApplierSet) ApplyCreateChannel(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acctCtx, accountID, rejected := a.accountContext(ctx, cmd)
	if rejected != nil {
		return *rejected, nil
	}

	if res, ok := rejectIfPayloadContainsSecrets(cmd.Payload); ok {
		return res, nil
	}

	var payload channelConfigCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectCmd("invalid_payload"), nil
	}

	ch := payload.Channel
	ch.ID = strings.TrimSpace(ch.ID)
	ch.Name = strings.TrimSpace(ch.Name)
	ch.AccountID = accountID
	if !isValidULID(ch.ID) || ch.Name == "" || len(ch.Name) > maxChannelNameLen {
		return rejectCmd("invalid_channel"), nil
	}
	mode := rosterchannels.RoutingMode(strings.TrimSpace(ch.Routing))
	if !mode.Valid() {
		return rejectCmd("invalid_routing"), nil
	}
	ch.Routing = string(mode)
	if ch.Version <= 0 {
		ch.Version = 1
	}

	if len(payload.Members) > 0 {
		if err := validateMemberRows(payload.Members); err != nil {
			return rejectCmd("invalid_members"), nil
		}
	}
	lead := derefStr(ch.LeadBotID)
	if mode == rosterchannels.RoutingLead && !isValidULID(lead) {
		return rejectCmd("invalid_lead_bot_id"), nil
	}
	if lead != "" {
		if !isValidULID(lead) {
			return rejectCmd("invalid_lead_bot_id"), nil
		}
		if len(payload.Members) > 0 && !containsBotMember(payload.Members, lead) {
			return rejectCmd("lead_bot_not_member"), nil
		}
	}

	err := a.inTx(acctCtx, func(txCtx context.Context) error {
		if existing, getErr := a.channels.Get(txCtx, ch.ID); getErr == nil {
			// Idempotent replay when already applied at or past this version.
			if existing.Version >= ch.Version {
				return nil
			}
		} else if !errors.Is(getErr, ports.ErrNotFound) {
			return getErr
		}

		if err := a.channels.Put(txCtx, ch); err != nil {
			return err
		}
		if a.members != nil && len(payload.Members) > 0 {
			rows := normalizeMemberRows(accountID, ch.ID, payload.Members)
			if err := a.members.ReplaceForChannel(txCtx, ch.ID, rows); err != nil {
				return err
			}
		}
		if a.conversations != nil && strings.TrimSpace(payload.ConversationID) != "" {
			cid := ch.ID
			title := ch.Name
			if _, cErr := a.conversations.Get(txCtx, payload.ConversationID); errors.Is(cErr, ports.ErrNotFound) {
				if err := a.conversations.Put(txCtx, bots.Conversation{
					ID:        strings.TrimSpace(payload.ConversationID),
					AccountID: accountID,
					ChannelID: &cid,
					Kind:      "channel",
					Title:     &title,
					CreatedAt: a.clock.Now().UTC(),
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) || errors.Is(err, ports.ErrConflict) {
			return rejectCmd("create_conflict"), nil
		}
		return ports.CommandResult{}, err
	}

	a.logOutcome(acctCtx, slog.LevelInfo, accountID, derefStr(ch.LeadBotID), "", "applier_channel_created")
	return ackChannelData(ch, payload.Members, payload.ConversationID)
}

// ApplyUpdateChannel applies a cloud-enqueued channel.update command on hugod.
func (a *ApplierSet) ApplyUpdateChannel(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acctCtx, accountID, rejected := a.accountContext(ctx, cmd)
	if rejected != nil {
		return *rejected, nil
	}

	if res, ok := rejectIfPayloadContainsSecrets(cmd.Payload); ok {
		return res, nil
	}

	var payload channelConfigCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectCmd("invalid_payload"), nil
	}

	ch := payload.Channel
	ch.ID = strings.TrimSpace(ch.ID)
	ch.Name = strings.TrimSpace(ch.Name)
	ch.AccountID = accountID
	if !isValidULID(ch.ID) || ch.Name == "" || len(ch.Name) > maxChannelNameLen || ch.Version <= 0 {
		return rejectCmd("invalid_channel"), nil
	}
	mode := rosterchannels.RoutingMode(strings.TrimSpace(ch.Routing))
	if !mode.Valid() {
		return rejectCmd("invalid_routing"), nil
	}
	ch.Routing = string(mode)
	lead := derefStr(ch.LeadBotID)
	if mode == rosterchannels.RoutingLead && !isValidULID(lead) {
		return rejectCmd("invalid_lead_bot_id"), nil
	}
	if lead != "" && !isValidULID(lead) {
		return rejectCmd("invalid_lead_bot_id"), nil
	}

	var conflict bool
	var notFound bool
	err := a.inTx(acctCtx, func(txCtx context.Context) error {
		existing, getErr := a.channels.Get(txCtx, ch.ID)
		if errors.Is(getErr, ports.ErrNotFound) {
			notFound = true
			return nil
		}
		if getErr != nil {
			return getErr
		}
		// Idempotent replay: already at target version.
		if existing.Version == ch.Version {
			return nil
		}
		// Stale out-of-order update must never overwrite newer local state.
		if existing.Version > ch.Version {
			conflict = true
			return nil
		}
		if payload.BaseVersion > 0 && existing.Version != payload.BaseVersion {
			conflict = true
			return nil
		}
		if lead != "" && a.members != nil {
			currentMembers, mErr := a.members.ListByChannel(txCtx, ch.ID)
			if mErr != nil {
				return mErr
			}
			if len(currentMembers) > 0 && !containsBotMember(currentMembers, lead) {
				conflict = true
				return nil
			}
		}
		if versioned, ok := a.channels.(ports.VersionedRepo[bots.Channel]); ok && payload.BaseVersion > 0 {
			if err := versioned.PutIfVersion(txCtx, ch, payload.BaseVersion); err != nil {
				if errors.Is(err, ports.ErrConflict) {
					conflict = true
					return nil
				}
				return err
			}
			return nil
		}
		return a.channels.Put(txCtx, ch)
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	if notFound {
		return rejectCmd("channel_not_found"), nil
	}
	if conflict {
		return rejectCmd("config_conflict"), nil
	}

	a.logOutcome(acctCtx, slog.LevelInfo, accountID, derefStr(ch.LeadBotID), "", "applier_channel_updated")
	return ackChannelData(ch, nil, "")
}

// ApplyPutChannelMembers applies a cloud-enqueued channel.members.put command on hugod.
func (a *ApplierSet) ApplyPutChannelMembers(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acctCtx, accountID, rejected := a.accountContext(ctx, cmd)
	if rejected != nil {
		return *rejected, nil
	}

	if res, ok := rejectIfPayloadContainsSecrets(cmd.Payload); ok {
		return res, nil
	}

	var payload channelConfigCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectCmd("invalid_payload"), nil
	}

	ch := payload.Channel
	ch.ID = strings.TrimSpace(ch.ID)
	ch.AccountID = accountID
	if !isValidULID(ch.ID) || ch.Version <= 0 {
		return rejectCmd("invalid_channel"), nil
	}
	if err := validateMemberRows(payload.Members); err != nil {
		return rejectCmd("invalid_members"), nil
	}

	var notFound bool
	var conflict bool
	err := a.inTx(acctCtx, func(txCtx context.Context) error {
		existing, getErr := a.channels.Get(txCtx, ch.ID)
		if errors.Is(getErr, ports.ErrNotFound) {
			notFound = true
			return nil
		}
		if getErr != nil {
			return getErr
		}

		// Idempotent replay at exact target version: leave channel & members untouched.
		if ch.Version == existing.Version {
			return nil
		}
		// Stale out-of-order command: reject without overwriting newer members.
		if ch.Version < existing.Version {
			conflict = true
			return nil
		}
		if payload.BaseVersion > 0 && existing.Version != payload.BaseVersion {
			conflict = true
			return nil
		}

		lead := derefStr(ch.LeadBotID)
		if existing.Routing == string(rosterchannels.RoutingLead) {
			if lead == "" || !containsBotMember(payload.Members, lead) {
				conflict = true
				return nil
			}
		} else if lead != "" && !containsBotMember(payload.Members, lead) {
			conflict = true
			return nil
		}

		updated := existing
		updated.Version = ch.Version
		if lead != "" {
			l := lead
			updated.LeadBotID = &l
		} else {
			updated.LeadBotID = nil
		}
		if versioned, ok := a.channels.(ports.VersionedRepo[bots.Channel]); ok && payload.BaseVersion > 0 {
			if err := versioned.PutIfVersion(txCtx, updated, payload.BaseVersion); err != nil {
				if errors.Is(err, ports.ErrConflict) {
					conflict = true
					return nil
				}
				return err
			}
		} else if err := a.channels.Put(txCtx, updated); err != nil {
			return err
		}

		if a.members != nil {
			rows := normalizeMemberRows(accountID, ch.ID, payload.Members)
			if err := a.members.ReplaceForChannel(txCtx, ch.ID, rows); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	if notFound {
		return rejectCmd("channel_not_found"), nil
	}
	if conflict {
		return rejectCmd("config_conflict"), nil
	}

	a.logOutcome(acctCtx, slog.LevelInfo, accountID, derefStr(ch.LeadBotID), "", "applier_channel_members_updated")
	return ackChannelData(ch, payload.Members, "")
}

// ApplySendChannelMessage applies a cloud-enqueued channel.message.send command on hugod.
func (a *ApplierSet) ApplySendChannelMessage(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	acctCtx, accountID, rejected := a.accountContext(ctx, cmd)
	if rejected != nil {
		return *rejected, nil
	}

	if res, ok := rejectIfPayloadContainsSecrets(cmd.Payload); ok {
		return res, nil
	}

	var payload channelMessageCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		return rejectCmd("invalid_payload"), nil
	}

	channelID := strings.TrimSpace(payload.ChannelID)
	if channelID == "" {
		return rejectCmd("invalid_channel"), nil
	}
	if strings.TrimSpace(payload.Text) == "" && len(payload.Blocks) == 0 {
		return rejectCmd("empty_message"), nil
	}

	ch, err := a.channels.Get(acctCtx, channelID)
	if errors.Is(err, ports.ErrNotFound) {
		return rejectCmd("channel_not_found"), nil
	}
	if err != nil {
		return ports.CommandResult{}, err
	}

	msgID := strings.TrimSpace(payload.MessageID)
	if msgID == "" {
		return rejectCmd("invalid_message_id"), nil
	}
	senderID := strings.TrimSpace(payload.SenderID)
	if senderID == "" {
		return rejectCmd("missing_sender_id"), nil
	}
	sanitizedBlocks := sanitizeClientBlocks(payload.Blocks)

	convID := strings.TrimSpace(payload.ConversationID)
	alreadyApplied := false
	existingRunID := ""
	var storedMsg bots.Message
	hasStoredMsg := false
	err = a.inTx(acctCtx, func(txCtx context.Context) error {
		if a.messages != nil {
			existingMsg, mErr := a.messages.Get(txCtx, msgID)
			if mErr == nil {
				storedMsg = existingMsg
				hasStoredMsg = true
				if convID == "" {
					convID = existingMsg.ConversationID
				}
				if existingMsg.RunID != nil && strings.TrimSpace(*existingMsg.RunID) != "" {
					existingRunID = strings.TrimSpace(*existingMsg.RunID)
					alreadyApplied = true
				} else if a.runner == nil {
					alreadyApplied = true
				}
				return nil
			}
			if !errors.Is(mErr, ports.ErrNotFound) {
				return mErr
			}
		}

		if a.conversations != nil {
			if convID != "" {
				if _, cErr := a.conversations.Get(txCtx, convID); errors.Is(cErr, ports.ErrNotFound) {
					cid := ch.ID
					title := ch.Name
					if putErr := a.conversations.Put(txCtx, bots.Conversation{
						ID:        convID,
						AccountID: accountID,
						ChannelID: &cid,
						Kind:      "channel",
						Title:     &title,
						CreatedAt: a.clock.Now().UTC(),
					}); putErr != nil {
						return putErr
					}
				} else if cErr != nil {
					return cErr
				}
			} else {
				page, lErr := a.conversations.ListByChannel(txCtx, ch.ID, ports.ListOpts{Limit: 1})
				if lErr != nil {
					return lErr
				}
				if len(page.Items) > 0 {
					convID = page.Items[0].ID
				} else {
					convID = bots.NewULID(a.clock)
					cid := ch.ID
					title := ch.Name
					if putErr := a.conversations.Put(txCtx, bots.Conversation{
						ID:        convID,
						AccountID: accountID,
						ChannelID: &cid,
						Kind:      "channel",
						Title:     &title,
						CreatedAt: a.clock.Now().UTC(),
					}); putErr != nil {
						return putErr
					}
				}
			}
		}

		if a.messages != nil && convID != "" {
			blocksJSON, bErr := buildStoredMessageBlocks(sendChannelMessageParsed{
				Text:   payload.Text,
				Blocks: sanitizedBlocks,
			}, senderID)
			if bErr != nil {
				return bErr
			}
			storedMsg = bots.Message{
				ID:             msgID,
				AccountID:      accountID,
				ConversationID: convID,
				Role:           "user",
				Blocks:         blocksJSON,
				CreatedAt:      a.clock.Now().UTC(),
			}
			if putErr := a.messages.Put(txCtx, storedMsg); putErr != nil {
				return putErr
			}
			hasStoredMsg = true
		}
		return nil
	})
	if err != nil {
		return ports.CommandResult{}, err
	}

	var runID string
	if alreadyApplied {
		runID = existingRunID
	} else if a.runner != nil {
		runID, err = a.runner.RunChannelMessage(acctCtx, MessageRunInput{
			AccountID:      accountID,
			Channel:        ch,
			ConversationID: convID,
			MessageID:      msgID,
			SenderID:       senderID,
			Text:           payload.Text,
			Blocks:         sanitizedBlocks,
		})
		if err != nil {
			return ports.CommandResult{}, err
		}
		runID = strings.TrimSpace(runID)
		if a.messages != nil && hasStoredMsg && runID != "" {
			if putErr := a.inTx(acctCtx, func(txCtx context.Context) error {
				rID := runID
				storedMsg.RunID = &rID
				return a.messages.Put(txCtx, storedMsg)
			}); putErr != nil {
				return ports.CommandResult{}, putErr
			}
		}
	}

	a.logOutcome(acctCtx, slog.LevelInfo, accountID, derefStr(ch.LeadBotID), runID, "applier_channel_message_applied")
	out := toAPIChannel(ch, nil, convID)
	out.MessageId = &msgID
	if runID != "" {
		rID := runID
		out.RunId = &rID
	}
	queued := false
	out.Queued = &queued
	data, mErr := json.Marshal(out)
	if mErr != nil {
		return ports.CommandResult{}, mErr
	}
	return ports.CommandResult{Data: data}, nil
}

func (a *ApplierSet) accountContext(ctx context.Context, cmd ports.Command) (context.Context, string, *ports.CommandResult) {
	acct := strings.TrimSpace(cmd.AccountID)
	if acct == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(ctxAcct) != "" {
			acct = strings.TrimSpace(ctxAcct)
		}
	}
	if acct == "" {
		res := rejectCmd("missing_account_id")
		return ctx, "", &res
	}
	return ports.WithAccount(ctx, acct), acct, nil
}

func (a *ApplierSet) inTx(ctx context.Context, fn func(context.Context) error) error {
	if a.tx != nil {
		return a.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (a *ApplierSet) logOutcome(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if a == nil || a.logger == nil {
		return
	}
	a.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// --- Local hugod HTTP handlers for all 6 channel operations ---

// LocalHandler serves the 6 OpenAPI channel operations directly on hugod
// (both for local loopback/socket callers and for cloud-forwarded tunnel streams).
type LocalHandler struct {
	cloud          *Handler
	runner         MessageRunner
	defaultAccount string
	logger         *slog.Logger
}

// NewLocalHandler constructs a hugod local channel handler backed by SQLite (or port fakes).
func NewLocalHandler(cfg ApplierConfig) (*LocalHandler, error) {
	h, err := NewHandler(Config{
		Store:         cfg.Store,
		Tx:            cfg.Tx,
		Channels:      cfg.Channels,
		Members:       cfg.Members,
		Bots:          cfg.Bots,
		Conversations: cfg.Conversations,
		Messages:      cfg.Messages,
		Clock:         cfg.Clock,
		Logger:        cfg.Logger,
	})
	if err != nil {
		return nil, err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &LocalHandler{
		cloud:          h,
		runner:         cfg.Runner,
		defaultAccount: strings.TrimSpace(cfg.DefaultAccount),
		logger:         logger,
	}, nil
}

// RegisterLocalRoutes mounts all 6 channel operations on a hugod Chi router.
func RegisterLocalRoutes(r chi.Router, h *LocalHandler) {
	if r == nil || h == nil {
		return
	}
	r.Get("/api/v1/channels", func(w http.ResponseWriter, req *http.Request) {
		params, ok := parseLocalListParams(w, req)
		if !ok {
			return
		}
		h.ListChannels(w, req, params)
	})
	r.Post("/api/v1/channels", func(w http.ResponseWriter, req *http.Request) {
		h.CreateChannel(w, req, gen.CreateChannelParams{})
	})
	r.Get("/api/v1/channels/{channelId}", func(w http.ResponseWriter, req *http.Request) {
		h.GetChannel(w, req, chi.URLParam(req, "channelId"))
	})
	r.Patch("/api/v1/channels/{channelId}", func(w http.ResponseWriter, req *http.Request) {
		h.UpdateChannel(w, req, chi.URLParam(req, "channelId"), gen.UpdateChannelParams{})
	})
	r.Put("/api/v1/channels/{channelId}/members", func(w http.ResponseWriter, req *http.Request) {
		h.PutChannelMembers(w, req, chi.URLParam(req, "channelId"), gen.PutChannelMembersParams{})
	})
	r.Post("/api/v1/channels/{channelId}/messages", func(w http.ResponseWriter, req *http.Request) {
		h.SendChannelMessage(w, req, chi.URLParam(req, "channelId"), gen.SendChannelMessageParams{})
	})
}

// WrapLocalServer composes h onto base so hugod's gen.ServerInterface serves all 6 channel operations.
func WrapLocalServer(base gen.ServerInterface, h *LocalHandler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	return &localChannelServer{ServerInterface: base, handler: h}
}

type localChannelServer struct {
	gen.ServerInterface
	handler *LocalHandler
}

func (s *localChannelServer) ListChannels(w http.ResponseWriter, r *http.Request, params gen.ListChannelsParams) {
	s.handler.ListChannels(w, r, params)
}

func (s *localChannelServer) CreateChannel(w http.ResponseWriter, r *http.Request, params gen.CreateChannelParams) {
	s.handler.CreateChannel(w, r, params)
}

func (s *localChannelServer) GetChannel(w http.ResponseWriter, r *http.Request, channelId string) {
	s.handler.GetChannel(w, r, channelId)
}

func (s *localChannelServer) UpdateChannel(w http.ResponseWriter, r *http.Request, channelId string, params gen.UpdateChannelParams) {
	s.handler.UpdateChannel(w, r, channelId, params)
}

func (s *localChannelServer) PutChannelMembers(w http.ResponseWriter, r *http.Request, channelId string, params gen.PutChannelMembersParams) {
	s.handler.PutChannelMembers(w, r, channelId, params)
}

func (s *localChannelServer) SendChannelMessage(w http.ResponseWriter, r *http.Request, channelId string, params gen.SendChannelMessageParams) {
	s.handler.SendChannelMessage(w, r, channelId, params)
}

// authenticateLocalRequest binds caller identity and tenant account safely per transport:
//   - On botapp.TransportTunnel streams, X-Hugo-Actor (required) and optional
//     X-Hugo-Account are honored after safe-token validation.
//   - On local transports (loopback, socket, or untagged), all X-Hugo-* headers
//     are stripped/ignored and an authenticated local CallerIdentity must already
//     be attached to the context (fail closed with 401 otherwise).
func (h *LocalHandler) authenticateLocalRequest(w http.ResponseWriter, r *http.Request) (*http.Request, string, bool) {
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
	ctx := r.Context()
	transport := botapp.TransportFromContext(ctx)

	if transport == botapp.TransportTunnel {
		actor := ""
		if caller, ok := botapp.CallerFromContext(ctx); ok && caller.Transport == botapp.TransportTunnel {
			actor = strings.TrimSpace(caller.Actor)
		}
		if actor == "" {
			actor = strings.TrimSpace(r.Header.Get("X-Hugo-Actor"))
		}
		if !isSafeHeaderToken(actor) {
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return nil, "", false
		}

		accountID := ""
		if existing, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(existing) != "" {
			accountID = strings.TrimSpace(existing)
		} else if hdr := strings.TrimSpace(r.Header.Get("X-Hugo-Account")); hdr != "" {
			if !isSafeHeaderToken(hdr) {
				httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
				return nil, "", false
			}
			accountID = hdr
		} else if h.defaultAccount != "" {
			accountID = h.defaultAccount
		}
		if accountID == "" {
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return nil, "", false
		}

		ctx = ports.WithAccount(ctx, accountID)
		if _, ok := botapp.CallerFromContext(ctx); !ok {
			ctx = botapp.WithCaller(ctx, botapp.CallerIdentity{
				Transport: botapp.TransportTunnel,
				IsOwner:   false,
				Actor:     actor,
			})
		}
		return r.WithContext(ctx), actor, true
	}

	// Non-tunnel (loopback/socket): strip spoofable X-Hugo-* headers and fail
	// closed unless local authentication middleware bound a local caller.
	reqCopy := r.Clone(ctx)
	reqCopy.Header = r.Header.Clone()
	stripHugoHeaders(reqCopy.Header)

	caller, ok := botapp.CallerFromContext(ctx)
	actor := strings.TrimSpace(caller.Actor)
	if !ok || actor == "" || caller.Transport == botapp.TransportTunnel {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return nil, "", false
	}

	accountID := ""
	if existing, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(existing) != "" {
		accountID = strings.TrimSpace(existing)
	} else if h.defaultAccount != "" {
		accountID = h.defaultAccount
	}
	if accountID == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return nil, "", false
	}

	ctx = ports.WithAccount(ctx, accountID)
	return reqCopy.WithContext(ctx), actor, true
}

// ListChannels serves GET /api/v1/channels locally on hugod.
func (h *LocalHandler) ListChannels(w http.ResponseWriter, r *http.Request, params gen.ListChannelsParams) {
	r, _, ok := h.authenticateLocalRequest(w, r)
	if !ok {
		return
	}
	srv := WrapServer(nil, h.cloud)
	srv.ListChannels(w, r, params)
}

// CreateChannel serves POST /api/v1/channels locally on hugod.
func (h *LocalHandler) CreateChannel(w http.ResponseWriter, r *http.Request, params gen.CreateChannelParams) {
	r, _, ok := h.authenticateLocalRequest(w, r)
	if !ok {
		return
	}
	srv := WrapServer(nil, h.cloud)
	srv.CreateChannel(w, r, params)
}

// GetChannel serves GET /api/v1/channels/{channelId} locally on hugod.
func (h *LocalHandler) GetChannel(w http.ResponseWriter, r *http.Request, channelId string) {
	r, _, ok := h.authenticateLocalRequest(w, r)
	if !ok {
		return
	}
	srv := WrapServer(nil, h.cloud)
	srv.GetChannel(w, r, channelId)
}

// UpdateChannel serves PATCH /api/v1/channels/{channelId} locally on hugod.
func (h *LocalHandler) UpdateChannel(w http.ResponseWriter, r *http.Request, channelId string, params gen.UpdateChannelParams) {
	r, _, ok := h.authenticateLocalRequest(w, r)
	if !ok {
		return
	}
	srv := WrapServer(nil, h.cloud)
	srv.UpdateChannel(w, r, channelId, params)
}

// PutChannelMembers serves PUT /api/v1/channels/{channelId}/members locally on hugod.
func (h *LocalHandler) PutChannelMembers(w http.ResponseWriter, r *http.Request, channelId string, params gen.PutChannelMembersParams) {
	r, _, ok := h.authenticateLocalRequest(w, r)
	if !ok {
		return
	}
	srv := WrapServer(nil, h.cloud)
	srv.PutChannelMembers(w, r, channelId, params)
}

// SendChannelMessage serves POST /api/v1/channels/{channelId}/messages locally on hugod,
// persisting the message in SQLite, invoking the configured MessageRunner for live
// bot execution, and returning 200 OK with the projected gen.Channel payload.
func (h *LocalHandler) SendChannelMessage(w http.ResponseWriter, r *http.Request, channelId string, _ gen.SendChannelMessageParams) {
	r, senderID, ok := h.authenticateLocalRequest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return
	}

	body, ok := decodeJSONMapBody(w, r)
	if !ok {
		return
	}
	parsed, fieldErr := parseSendChannelMessageInput(body)
	if fieldErr != nil {
		resp := sendChannelMessageValidationResp(ctx, fieldErr.Pointer(), fieldErr.Error())
		_ = resp.VisitSendChannelMessageResponse(w)
		return
	}

	ch, err := h.cloud.channels.Get(ctx, strings.TrimSpace(channelId))
	if err != nil {
		resp := h.cloud.sendChannelMessageErrResponse(ctx, err)
		_ = resp.VisitSendChannelMessageResponse(w)
		return
	}

	var memberRows []bots.ChannelMember
	if h.cloud.members != nil {
		memberRows, err = h.cloud.members.ListByChannel(ctx, ch.ID)
		if err != nil {
			resp := h.cloud.sendChannelMessageErrResponse(ctx, err)
			_ = resp.VisitSendChannelMessageResponse(w)
			return
		}
	}

	msgID := bots.NewULID(h.cloud.clock)
	var convID string
	err = h.cloud.inTx(ctx, func(txCtx context.Context) error {
		convID, err = h.cloud.ensureChannelConversation(txCtx, accountID, ch)
		if err != nil {
			return err
		}
		if h.cloud.messages != nil && convID != "" {
			blocksJSON, bErr := buildStoredMessageBlocks(parsed, senderID)
			if bErr != nil {
				return bErr
			}
			return h.cloud.messages.Put(txCtx, bots.Message{
				ID:             msgID,
				AccountID:      accountID,
				ConversationID: convID,
				Role:           "user",
				Blocks:         blocksJSON,
				CreatedAt:      h.cloud.clock.Now().UTC(),
			})
		}
		return nil
	})
	if err != nil {
		resp := h.cloud.sendChannelMessageErrResponse(ctx, err)
		_ = resp.VisitSendChannelMessageResponse(w)
		return
	}

	var runID string
	if h.runner != nil {
		runID, err = h.runner.RunChannelMessage(ctx, MessageRunInput{
			AccountID:      accountID,
			Channel:        ch,
			ConversationID: convID,
			MessageID:      msgID,
			SenderID:       senderID,
			Text:           parsed.Text,
			Blocks:         parsed.Blocks,
		})
		if err != nil {
			resp := h.cloud.sendChannelMessageErrResponse(ctx, err)
			_ = resp.VisitSendChannelMessageResponse(w)
			return
		}
	}

	out := toAPIChannel(ch, memberRows, convID)
	out.MessageId = &msgID
	if runID != "" {
		rID := runID
		out.RunId = &rID
	}
	queued := false
	out.Queued = &queued

	h.cloud.logOutcome(ctx, slog.LevelInfo, accountID, resolveChannelBotID(ch, memberRows), runID, "local_channel_message_handled")
	resp := gen.SendChannelMessage200JSONResponse{
		Body: out,
		Headers: gen.SendChannelMessage200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.Version),
		},
	}
	_ = resp.VisitSendChannelMessageResponse(w)
}

func parseLocalListParams(w http.ResponseWriter, r *http.Request) (gen.ListChannelsParams, bool) {
	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return gen.ListChannelsParams{}, false
	}
	var out gen.ListChannelsParams
	if pageParams.Cursor != "" {
		c := pageParams.Cursor
		out.Cursor = &c
	}
	lim := pageParams.Limit
	out.Limit = &lim
	return out, true
}

func rejectCmd(reason string) ports.CommandResult {
	return ports.CommandResult{
		Rejected: true,
		Reason:   reason,
	}
}

func rejectIfPayloadContainsSecrets(raw json.RawMessage) (ports.CommandResult, bool) {
	if len(raw) == 0 {
		return ports.CommandResult{}, false
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return rejectCmd("invalid_payload"), true
	}
	if rejectPlaintextSecretKeys(decoded, "") != nil {
		return rejectCmd("disallowed_secret_field"), true
	}
	return ports.CommandResult{}, false
}

func validateMemberRows(members []bots.ChannelMember) error {
	seen := make(map[string]struct{}, len(members))
	botCount := 0
	for _, m := range members {
		kind := rosterchannels.MemberKind(strings.TrimSpace(m.MemberKind))
		if !kind.Valid() {
			return fmt.Errorf("%w: invalid member_kind", ports.ErrInvalidInput)
		}
		id := strings.TrimSpace(m.MemberID)
		if !isValidULID(id) {
			return fmt.Errorf("%w: invalid member_id", ports.ErrInvalidInput)
		}
		key := string(kind) + ":" + id
		if _, dup := seen[key]; dup {
			return fmt.Errorf("%w: duplicate member", ports.ErrInvalidInput)
		}
		seen[key] = struct{}{}
		if kind == rosterchannels.MemberKindBot {
			botCount++
		}
	}
	return rosterchannels.DefaultLimits().ValidateBotCount(botCount)
}

func normalizeMemberRows(accountID, channelID string, in []bots.ChannelMember) []bots.ChannelMember {
	out := make([]bots.ChannelMember, 0, len(in))
	for _, m := range in {
		out = append(out, bots.ChannelMember{
			ChannelID:  channelID,
			MemberKind: strings.TrimSpace(m.MemberKind),
			MemberID:   strings.TrimSpace(m.MemberID),
			AccountID:  accountID,
		})
	}
	return out
}

func ackChannelData(ch bots.Channel, members []bots.ChannelMember, conversationID string) (ports.CommandResult, error) {
	out := toAPIChannel(ch, members, conversationID)
	data, err := json.Marshal(out)
	if err != nil {
		return ports.CommandResult{}, err
	}
	return ports.CommandResult{Data: data}, nil
}
