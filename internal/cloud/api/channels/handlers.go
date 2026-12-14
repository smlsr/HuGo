// Package channels implements the Cloud API handlers, bot-side command
// appliers, and local hugod handlers for the 6 OpenAPI channel operations:
// listChannels, createChannel, getChannel, updateChannel, putChannelMembers,
// and sendChannelMessage (docs/spec/DOMAIN-FLOWS.md F4 & F11, API-CHANNELS).
package channels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	rosterchannels "github.com/hugo-ai/hugo/internal/roster/channels"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for API-CHANNELS.
	LogEvent = "api.api_channels"

	// Command types enqueued by hugo-cloud and applied by hugod's command inbox.
	CommandTypeCreateChannel      = "channel.create"
	CommandTypeUpdateChannel      = "channel.update"
	CommandTypePutChannelMembers  = "channel.members.put"
	CommandTypeSendChannelMessage = "channel.message.send"

	maxChannelNameLen         = 120
	maxChannelInstructionsLen = 16384
	maxChannelMessageBytes    = 65536
	maxHeaderTokenLen         = 256
	ulidLen                   = 26
)

// ChannelMemberStore is the tenant-scoped repository contract for channel_members.
// *bots.ChannelMemberRepo satisfies this interface.
type ChannelMemberStore interface {
	ListByChannel(ctx context.Context, channelID string) ([]bots.ChannelMember, error)
	ReplaceForChannel(ctx context.Context, channelID string, members []bots.ChannelMember) error
}

// ChannelConversationStore optionally provides channel-scoped conversation lookups.
// *bots.ConversationRepo satisfies both ports.ConversationRepo[bots.Conversation]
// and this interface.
type ChannelConversationStore interface {
	ports.ConversationRepo[bots.Conversation]
	ListByChannel(ctx context.Context, channelID string, opts ports.ListOpts) (ports.Page[bots.Conversation], error)
}

// DeviceResolver locates the active target bot device for a channel mutation or
// live message forward inside accountID. Returning ("", nil) indicates that no
// device is currently linked or leased for the bot.
type DeviceResolver interface {
	ResolveDevice(ctx context.Context, accountID, botID string) (string, error)
}

// DeviceResolverFunc adapts a function into a DeviceResolver.
type DeviceResolverFunc func(ctx context.Context, accountID, botID string) (string, error)

// ResolveDevice invokes f(ctx, accountID, botID).
func (f DeviceResolverFunc) ResolveDevice(ctx context.Context, accountID, botID string) (string, error) {
	if f == nil {
		return "", nil
	}
	return f(ctx, accountID, botID)
}

// Config configures a cloud channels Handler.
type Config struct {
	// Store optionally supplies Tx, Channels, Members, Bots, Conversations, and Messages.
	// Explicit port fields below override Store when provided.
	Store *bots.Store

	Tx            ports.Tx
	Channels      ports.ChannelRepo[bots.Channel]
	Members       ChannelMemberStore
	Bots          ports.BotRepo[bots.Bot]
	Conversations ChannelConversationStore
	Messages      ports.MessageRepo[bots.Message]

	Commands       ports.Commands
	Forwarder      ports.Forwarder
	DeviceResolver DeviceResolver
	Idempotency    ports.Repo[httpx.IdempotencyRecord]

	Clock  ports.Clock
	Logger *slog.Logger
}

type channelLockEntry struct {
	mu   sync.Mutex
	refs int
}

// Handler implements the strict-server methods for all 6 OpenAPI channel operations.
type Handler struct {
	tx            ports.Tx
	channels      ports.ChannelRepo[bots.Channel]
	members       ChannelMemberStore
	bots          ports.BotRepo[bots.Bot]
	conversations ChannelConversationStore
	messages      ports.MessageRepo[bots.Message]

	commands       ports.Commands
	forwarder      ports.Forwarder
	deviceResolver DeviceResolver
	idempotency    *httpx.IdempotencyMiddleware

	chLockMu sync.Mutex
	chLocks  map[string]*channelLockEntry

	clock  ports.Clock
	logger *slog.Logger
}

// NewHandler constructs a cloud channels Handler over the supplied ports.
func NewHandler(cfg Config) (*Handler, error) {
	h := &Handler{
		tx:             cfg.Tx,
		channels:       cfg.Channels,
		members:        cfg.Members,
		bots:           cfg.Bots,
		conversations:  cfg.Conversations,
		messages:       cfg.Messages,
		commands:       cfg.Commands,
		forwarder:      cfg.Forwarder,
		deviceResolver: cfg.DeviceResolver,
		clock:          cfg.Clock,
		logger:         cfg.Logger,
	}

	if cfg.Store != nil {
		if h.tx == nil {
			h.tx = cfg.Store
		}
		if h.channels == nil {
			h.channels = cfg.Store.Channels()
		}
		if h.members == nil {
			h.members = cfg.Store.ChannelMembers()
		}
		if h.bots == nil {
			h.bots = cfg.Store.Bots()
		}
		if h.conversations == nil {
			h.conversations = cfg.Store.Conversations()
		}
		if h.messages == nil {
			h.messages = cfg.Store.Messages()
		}
	}

	if h.channels == nil {
		return nil, fmt.Errorf("%w: channels repository is required", ports.ErrInvalidInput)
	}
	if h.clock == nil {
		h.clock = ports.RealClock{}
	}
	if h.logger == nil {
		h.logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Idempotency != nil {
		h.idempotency = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.Idempotency,
			Clock: h.clock,
		})
	}
	return h, nil
}

// ListChannels implements GET /api/v1/channels (cloud read, works offline).
func (h *Handler) ListChannels(ctx context.Context, request gen.ListChannelsRequestObject) (gen.ListChannelsResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.ListChannels401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemFor(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	cursor := ""
	if request.Params.Cursor != nil {
		cursor = strings.TrimSpace(*request.Params.Cursor)
		if cursor != "" {
			if err := httpx.ValidateCursor(cursor); err != nil {
				return gen.ListChannels400ApplicationProblemPlusJSONResponse{
					BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
						problemFor(ctx, http.StatusBadRequest, httpx.CodeInvalidCursor, "invalid pagination cursor", "/cursor"),
					),
				}, nil
			}
		}
	}

	limit := httpx.DefaultLimit
	if request.Params.Limit != nil {
		if *request.Params.Limit < 1 {
			return gen.ListChannels400ApplicationProblemPlusJSONResponse{
				BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(
					problemFor(ctx, http.StatusBadRequest, httpx.CodeInvalidLimit, "limit must be a positive integer", "/limit"),
				),
			}, nil
		}
		limit = httpx.NormalizeLimit(*request.Params.Limit)
	}

	page, err := h.channels.List(ctx, ports.ListOpts{
		Cursor: cursor,
		Limit:  limit,
	})
	if err != nil {
		return h.listChannelsErrResponse(ctx, accountID, err), nil
	}

	items := make([]gen.Channel, 0, len(page.Items))
	for _, row := range page.Items {
		ch, err := h.hydrateChannel(ctx, row)
		if err != nil {
			return h.listChannelsErrResponse(ctx, accountID, err), nil
		}
		items = append(items, ch)
	}

	resp := gen.ListChannels200JSONResponse{
		Headers: gen.ListChannels200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.Version),
		},
	}
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
	}

	h.logOutcome(ctx, slog.LevelInfo, accountID, "", "", "channels_listed")
	return resp, nil
}

// CreateChannel implements POST /api/v1/channels (cloud write + durable command).
func (h *Handler) CreateChannel(ctx context.Context, request gen.CreateChannelRequestObject) (gen.CreateChannelResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.CreateChannel401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemFor(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	if request.Body == nil {
		return createChannelValidationResp(ctx, "/", "request body must be a JSON object"), nil
	}
	raw := map[string]any(*request.Body)

	parsed, fieldErr := parseCreateChannelInput(raw)
	if fieldErr != nil {
		h.logOutcome(ctx, slog.LevelInfo, accountID, "", "", "channel_create_validation_failed")
		return createChannelValidationResp(ctx, fieldErr.Pointer(), fieldErr.Error()), nil
	}

	if err := h.verifyBotsOwnedByTenant(ctx, parsed.referencedBotIDs()); err != nil {
		h.logOutcome(ctx, slog.LevelInfo, accountID, "", "", "channel_create_bot_not_found")
		return h.createChannelErrResponse(ctx, err), nil
	}

	channelID := bots.NewULID(h.clock)
	ch := bots.Channel{
		ID:        channelID,
		AccountID: accountID,
		Name:      parsed.Name,
		Routing:   string(parsed.Routing),
		Version:   1,
	}
	if parsed.HasInstructions {
		inst := parsed.Instructions
		ch.Instructions = &inst
	}
	if parsed.LeadBotID != "" {
		lead := parsed.LeadBotID
		ch.LeadBotID = &lead
	}

	memberRows := make([]bots.ChannelMember, 0, len(parsed.Members))
	for _, m := range parsed.Members {
		memberRows = append(memberRows, bots.ChannelMember{
			ChannelID:  channelID,
			MemberKind: string(m.Kind),
			MemberID:   m.ID,
			AccountID:  accountID,
		})
	}

	var convID string
	var enqueuedCmd *ports.Command
	targetBotID := parsed.primaryBotID()

	unlock := h.lockChannel(accountID, channelID)
	defer unlock()

	err = h.inTx(ctx, func(txCtx context.Context) error {
		if versioned, ok := h.channels.(ports.VersionedRepo[bots.Channel]); ok {
			if err := versioned.PutIfVersion(txCtx, ch, 0); err != nil {
				return err
			}
		} else if err := h.channels.Put(txCtx, ch); err != nil {
			return err
		}

		if h.members != nil && len(memberRows) > 0 {
			if err := h.members.ReplaceForChannel(txCtx, channelID, memberRows); err != nil {
				return err
			}
		}

		if h.conversations != nil {
			convID = bots.NewULID(h.clock)
			title := ch.Name
			cID := channelID
			conv := bots.Conversation{
				ID:        convID,
				AccountID: accountID,
				ChannelID: &cID,
				Kind:      "channel",
				Title:     &title,
				CreatedAt: h.clock.Now().UTC(),
			}
			if err := h.conversations.Put(txCtx, conv); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, accountID, targetBotID, "", "channel_create_failed")
		return h.createChannelErrResponse(ctx, err), nil
	}

	if cmd, cmdErr := h.enqueueChannelCommand(ctx, accountID, targetBotID, CommandTypeCreateChannel, channelConfigCommandPayload{
		Channel:        ch,
		Members:        memberRows,
		ConversationID: convID,
	}); cmdErr != nil {
		h.logOutcome(ctx, slog.LevelError, accountID, targetBotID, "", "channel_create_enqueue_failed")
		return h.createChannelErrResponse(ctx, cmdErr), nil
	} else {
		enqueuedCmd = cmd
	}

	out := toAPIChannel(ch, memberRows, convID)
	if enqueuedCmd != nil {
		q := true
		cseq := enqueuedCmd.CSeq
		out.Queued = &q
		out.CommandCseq = &cseq
	}

	h.logOutcome(ctx, slog.LevelInfo, accountID, targetBotID, "", "channel_created")
	return gen.CreateChannel200JSONResponse{
		Body: out,
		Headers: gen.CreateChannel200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.Version),
		},
	}, nil
}

// GetChannel implements GET /api/v1/channels/{channelId} (cloud read, works offline).
func (h *Handler) GetChannel(ctx context.Context, request gen.GetChannelRequestObject) (gen.GetChannelResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.GetChannel401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemFor(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	channelID := strings.TrimSpace(request.ChannelId)
	row, err := h.channels.Get(ctx, channelID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, slog.LevelInfo, accountID, "", "", "channel_get_not_found")
		}
		return h.getChannelErrResponse(ctx, err), nil
	}

	out, err := h.hydrateChannel(ctx, row)
	if err != nil {
		return h.getChannelErrResponse(ctx, err), nil
	}

	h.logOutcome(ctx, slog.LevelInfo, accountID, derefStr(row.LeadBotID), "", "channel_fetched")
	return gen.GetChannel200JSONResponse{
		Body: out,
		Headers: gen.GetChannel200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.Version),
		},
	}, nil
}

// UpdateChannel implements PATCH /api/v1/channels/{channelId} (cloud write + durable command).
func (h *Handler) UpdateChannel(ctx context.Context, request gen.UpdateChannelRequestObject) (gen.UpdateChannelResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.UpdateChannel401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemFor(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	channelID := strings.TrimSpace(request.ChannelId)
	unlock := h.lockChannel(accountID, channelID)
	defer unlock()

	existing, err := h.channels.Get(ctx, channelID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, slog.LevelInfo, accountID, "", "", "channel_update_not_found")
		}
		return h.updateChannelErrResponse(ctx, err), nil
	}

	if request.Body == nil {
		return updateChannelValidationResp(ctx, "/", "request body must be a JSON object"), nil
	}
	parsed, fieldErr := parseUpdateChannelInput(map[string]any(*request.Body))
	if fieldErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, accountID, derefStr(existing.LeadBotID), "", "channel_update_validation_failed")
		return updateChannelValidationResp(ctx, fieldErr.Pointer(), fieldErr.Error()), nil
	}

	var currentMembers []bots.ChannelMember
	if h.members != nil {
		currentMembers, err = h.members.ListByChannel(ctx, channelID)
		if err != nil {
			return h.updateChannelErrResponse(ctx, err), nil
		}
	}

	updated := existing
	if parsed.Name != nil {
		updated.Name = *parsed.Name
	}
	if parsed.Instructions != nil {
		inst := *parsed.Instructions
		updated.Instructions = &inst
	}
	if parsed.Routing != nil {
		updated.Routing = string(*parsed.Routing)
	}
	if parsed.ClearLeadBot {
		updated.LeadBotID = nil
	} else if parsed.LeadBotID != nil {
		lead := *parsed.LeadBotID
		updated.LeadBotID = &lead
	}

	leadID := derefStr(updated.LeadBotID)
	if updated.Routing == string(rosterchannels.RoutingLead) && leadID == "" {
		return updateChannelValidationResp(ctx, "/lead_bot_id", "lead_bot_id is required when routing is lead"), nil
	}
	if leadID != "" && len(currentMembers) > 0 && !containsBotMember(currentMembers, leadID) {
		return updateChannelValidationResp(ctx, "/lead_bot_id", "lead_bot_id must be a bot member of the channel"), nil
	}

	if parsed.LeadBotID != nil && *parsed.LeadBotID != "" {
		if err := h.verifyBotsOwnedByTenant(ctx, []string{*parsed.LeadBotID}); err != nil {
			return h.updateChannelErrResponse(ctx, err), nil
		}
	}

	baseVersion := existing.Version
	if parsed.Version != nil {
		baseVersion = *parsed.Version
	}
	updated.Version = baseVersion + 1

	targetBotID := resolveChannelBotID(updated, currentMembers)
	var enqueuedCmd *ports.Command

	err = h.inTx(ctx, func(txCtx context.Context) error {
		if versioned, ok := h.channels.(ports.VersionedRepo[bots.Channel]); ok {
			if err := versioned.PutIfVersion(txCtx, updated, baseVersion); err != nil {
				return err
			}
		} else {
			if parsed.Version != nil && *parsed.Version != existing.Version {
				return ports.ErrConflict
			}
			if err := h.channels.Put(txCtx, updated); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		level := slog.LevelInfo
		if httpx.MapError(err).Status >= http.StatusInternalServerError {
			level = slog.LevelWarn
		}
		h.logOutcome(ctx, level, accountID, targetBotID, "", "channel_update_failed")
		return h.updateChannelErrResponse(ctx, err), nil
	}

	if cmd, cmdErr := h.enqueueChannelCommand(ctx, accountID, targetBotID, CommandTypeUpdateChannel, channelConfigCommandPayload{
		Channel:     updated,
		BaseVersion: baseVersion,
	}); cmdErr != nil {
		h.logOutcome(ctx, slog.LevelError, accountID, targetBotID, "", "channel_update_enqueue_failed")
		return h.updateChannelErrResponse(ctx, cmdErr), nil
	} else {
		enqueuedCmd = cmd
	}

	convID := h.lookupChannelConversationID(ctx, channelID)
	out := toAPIChannel(updated, currentMembers, convID)
	if enqueuedCmd != nil {
		q := true
		cseq := enqueuedCmd.CSeq
		out.Queued = &q
		out.CommandCseq = &cseq
	}

	h.logOutcome(ctx, slog.LevelInfo, accountID, targetBotID, "", "channel_updated")
	return gen.UpdateChannel200JSONResponse{
		Body: out,
		Headers: gen.UpdateChannel200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.Version),
		},
	}, nil
}

// PutChannelMembers implements PUT /api/v1/channels/{channelId}/members (cloud write + durable command).
func (h *Handler) PutChannelMembers(ctx context.Context, request gen.PutChannelMembersRequestObject) (gen.PutChannelMembersResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.PutChannelMembers401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemFor(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	channelID := strings.TrimSpace(request.ChannelId)
	unlock := h.lockChannel(accountID, channelID)
	defer unlock()

	existing, err := h.channels.Get(ctx, channelID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, slog.LevelInfo, accountID, "", "", "channel_members_not_found")
		}
		return h.putChannelMembersErrResponse(ctx, err), nil
	}

	if request.Body == nil {
		return putChannelMembersValidationResp(ctx, "/", "request body must be a JSON object"), nil
	}
	parsed, fieldErr := parsePutChannelMembersInput(map[string]any(*request.Body))
	if fieldErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, accountID, derefStr(existing.LeadBotID), "", "channel_members_validation_failed")
		return putChannelMembersValidationResp(ctx, fieldErr.Pointer(), fieldErr.Error()), nil
	}

	updated := existing
	if parsed.ClearLeadBot {
		updated.LeadBotID = nil
	} else if parsed.LeadBotID != nil {
		lead := *parsed.LeadBotID
		updated.LeadBotID = &lead
	}

	leadID := derefStr(updated.LeadBotID)
	if updated.Routing == string(rosterchannels.RoutingLead) {
		if leadID == "" || !specContainsBot(parsed.Members, leadID) {
			return putChannelMembersValidationResp(ctx, "/lead_bot_id", "lead_bot_id must remain a bot member when routing is lead"), nil
		}
	} else if leadID != "" && !specContainsBot(parsed.Members, leadID) {
		if parsed.LeadBotID != nil {
			return putChannelMembersValidationResp(ctx, "/lead_bot_id", "lead_bot_id must be a bot member of the channel"), nil
		}
		// Auto-routing channel whose previous lead bot was removed: clear dangling lead_bot_id.
		updated.LeadBotID = nil
	}

	if err := h.verifyBotsOwnedByTenant(ctx, parsed.botIDs()); err != nil {
		return h.putChannelMembersErrResponse(ctx, err), nil
	}

	memberRows := make([]bots.ChannelMember, 0, len(parsed.Members))
	for _, m := range parsed.Members {
		memberRows = append(memberRows, bots.ChannelMember{
			ChannelID:  channelID,
			MemberKind: string(m.Kind),
			MemberID:   m.ID,
			AccountID:  accountID,
		})
	}

	baseVersion := existing.Version
	if parsed.Version != nil {
		baseVersion = *parsed.Version
	}
	updated.Version = baseVersion + 1

	targetBotID := resolveChannelBotID(updated, memberRows)
	var enqueuedCmd *ports.Command

	err = h.inTx(ctx, func(txCtx context.Context) error {
		if versioned, ok := h.channels.(ports.VersionedRepo[bots.Channel]); ok {
			if err := versioned.PutIfVersion(txCtx, updated, baseVersion); err != nil {
				return err
			}
		} else {
			if parsed.Version != nil && *parsed.Version != existing.Version {
				return ports.ErrConflict
			}
			if err := h.channels.Put(txCtx, updated); err != nil {
				return err
			}
		}

		if h.members != nil {
			if err := h.members.ReplaceForChannel(txCtx, channelID, memberRows); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		h.logOutcome(ctx, slog.LevelWarn, accountID, targetBotID, "", "channel_members_update_failed")
		return h.putChannelMembersErrResponse(ctx, err), nil
	}

	if cmd, cmdErr := h.enqueueChannelCommand(ctx, accountID, targetBotID, CommandTypePutChannelMembers, channelConfigCommandPayload{
		Channel:     updated,
		Members:     memberRows,
		BaseVersion: baseVersion,
	}); cmdErr != nil {
		h.logOutcome(ctx, slog.LevelError, accountID, targetBotID, "", "channel_members_enqueue_failed")
		return h.putChannelMembersErrResponse(ctx, cmdErr), nil
	} else {
		enqueuedCmd = cmd
	}

	convID := h.lookupChannelConversationID(ctx, channelID)
	out := toAPIChannel(updated, memberRows, convID)
	if enqueuedCmd != nil {
		q := true
		cseq := enqueuedCmd.CSeq
		out.Queued = &q
		out.CommandCseq = &cseq
	}

	h.logOutcome(ctx, slog.LevelInfo, accountID, targetBotID, "", "channel_members_updated")
	return gen.PutChannelMembers200JSONResponse{
		Body: out,
		Headers: gen.PutChannelMembers200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.Version),
		},
	}, nil
}

// SendChannelMessage implements the strict-server POST /api/v1/channels/{channelId}/messages
// fallback path (offline command enqueue -> 202 queued, or 503 bot_offline when no
// device/command queue is available). Live forwarding over ports.Forwarder is handled
// first by the HTTP ServerInterface wrapper (WrapServer) before falling back here.
func (h *Handler) SendChannelMessage(ctx context.Context, request gen.SendChannelMessageRequestObject) (gen.SendChannelMessageResponseObject, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return gen.SendChannelMessage401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemFor(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	principal, hasPrincipal := authzenforcer.PrincipalFromContext(ctx)
	senderID := strings.TrimSpace(principal.UserID)
	if !hasPrincipal || senderID == "" {
		return gen.SendChannelMessage401ApplicationProblemPlusJSONResponse{
			UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(
				problemFor(ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required", ""),
			),
		}, nil
	}

	channelID := strings.TrimSpace(request.ChannelId)
	ch, err := h.channels.Get(ctx, channelID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, slog.LevelInfo, accountID, "", "", "channel_message_not_found")
		}
		return h.sendChannelMessageErrResponse(ctx, err), nil
	}

	if request.Body == nil {
		return sendChannelMessageValidationResp(ctx, "/", "request body must be a JSON object"), nil
	}
	parsed, fieldErr := parseSendChannelMessageInput(map[string]any(*request.Body))
	if fieldErr != nil {
		h.logOutcome(ctx, slog.LevelWarn, accountID, derefStr(ch.LeadBotID), "", "channel_message_validation_failed")
		return sendChannelMessageValidationResp(ctx, fieldErr.Pointer(), fieldErr.Error()), nil
	}

	var memberRows []bots.ChannelMember
	if h.members != nil {
		memberRows, err = h.members.ListByChannel(ctx, channelID)
		if err != nil {
			return h.sendChannelMessageErrResponse(ctx, err), nil
		}
	}

	targetBotID := resolveChannelBotID(ch, memberRows)
	deviceID, err := h.resolveDeviceID(ctx, accountID, targetBotID)
	if err != nil {
		return h.sendChannelMessageErrResponse(ctx, err), nil
	}

	if h.commands == nil || deviceID == "" {
		h.logOutcome(ctx, slog.LevelWarn, accountID, targetBotID, "", "channel_message_bot_offline")
		return gen.SendChannelMessage503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(
				problemFor(ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, "channel bot device is offline", ""),
			),
		}, nil
	}

	msgID := bots.NewULID(h.clock)
	var convID string
	var enqueued ports.Command

	err = h.inTx(ctx, func(txCtx context.Context) error {
		convID, err = h.ensureChannelConversation(txCtx, accountID, ch)
		if err != nil {
			return err
		}

		if h.messages != nil && convID != "" {
			blocksJSON, bErr := buildStoredMessageBlocks(parsed, senderID)
			if bErr != nil {
				return bErr
			}
			msg := bots.Message{
				ID:             msgID,
				AccountID:      accountID,
				ConversationID: convID,
				Role:           "user",
				Blocks:         blocksJSON,
				CreatedAt:      h.clock.Now().UTC(),
			}
			if err := h.messages.Put(txCtx, msg); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, accountID, targetBotID, "", "channel_message_persist_failed")
		return h.sendChannelMessageErrResponse(ctx, err), nil
	}

	payloadBytes, mErr := json.Marshal(channelMessageCommandPayload{
		ChannelID:      channelID,
		ConversationID: convID,
		MessageID:      msgID,
		SenderID:       senderID,
		Text:           parsed.Text,
		Blocks:         parsed.Blocks,
	})
	if mErr != nil {
		h.logOutcome(ctx, slog.LevelError, accountID, targetBotID, "", "channel_message_marshal_failed")
		return h.sendChannelMessageErrResponse(ctx, mErr), nil
	}
	enqueued, err = h.commands.Enqueue(ctx, deviceID, CommandTypeSendChannelMessage, payloadBytes)
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, accountID, targetBotID, "", "channel_message_enqueue_failed")
		return h.sendChannelMessageErrResponse(ctx, err), nil
	}

	out := toAPIChannel(ch, memberRows, convID)
	q := true
	cseq := enqueued.CSeq
	out.Queued = &q
	out.CommandCseq = &cseq
	out.MessageId = &msgID

	h.logOutcome(ctx, slog.LevelInfo, accountID, targetBotID, "", "channel_message_queued")
	return gen.SendChannelMessage202JSONResponse{
		Body: out,
		Headers: gen.SendChannelMessage202ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.Version),
		},
	}, nil
}

// --- ServerInterface wrapper & Cloud App composition root ---

type channelServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all 6 channel operations are served by h
// while every other OpenAPI operation delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newChannelServer(base, h, nil)
	s.resolve()
	return s
}

func newChannelServer(base gen.ServerInterface, h *Handler, a *app.App) *channelServer {
	if prev, ok := base.(*channelServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &channelServer{handler: h, base: base, app: a}
}

func (s *channelServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *channelServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *channelServer) withIdempotency(w http.ResponseWriter, r *http.Request, fn http.HandlerFunc) {
	if s.handler != nil && s.handler.idempotency != nil {
		s.handler.idempotency.Middleware(fn).ServeHTTP(w, r)
		return
	}
	fn(w, r)
}

func (s *channelServer) ListChannels(w http.ResponseWriter, r *http.Request, params gen.ListChannelsParams) {
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
	resp, err := s.handler.ListChannels(r.Context(), gen.ListChannelsRequestObject{Params: params})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if okResp, ok := resp.(gen.ListChannels200JSONResponse); ok && okResp.Body.NextCursor != nil && *okResp.Body.NextCursor != "" {
		if link := httpx.FormatNextLink(r.URL, *okResp.Body.NextCursor); link != "" {
			okResp.Headers.Link = &link
		}
		resp = okResp
	}
	if err := resp.VisitListChannelsResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (s *channelServer) CreateChannel(w http.ResponseWriter, r *http.Request, params gen.CreateChannelParams) {
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		body, ok := decodeJSONMapBody(w, r)
		if !ok {
			return
		}
		typed := gen.CreateChannelJSONRequestBody(body)
		resp, err := s.handler.CreateChannel(r.Context(), gen.CreateChannelRequestObject{
			Params: params,
			Body:   &typed,
		})
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if err := resp.VisitCreateChannelResponse(w); err != nil {
			httpx.FromError(w, r, err)
		}
	})
}

func (s *channelServer) GetChannel(w http.ResponseWriter, r *http.Request, channelId string) {
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
	resp, err := s.handler.GetChannel(r.Context(), gen.GetChannelRequestObject{ChannelId: channelId})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := resp.VisitGetChannelResponse(w); err != nil {
		httpx.FromError(w, r, err)
	}
}

func (s *channelServer) UpdateChannel(w http.ResponseWriter, r *http.Request, channelId string, params gen.UpdateChannelParams) {
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		body, ok := decodeJSONMapBody(w, r)
		if !ok {
			return
		}
		typed := gen.UpdateChannelJSONRequestBody(body)
		resp, err := s.handler.UpdateChannel(r.Context(), gen.UpdateChannelRequestObject{
			ChannelId: channelId,
			Params:    params,
			Body:      &typed,
		})
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if err := resp.VisitUpdateChannelResponse(w); err != nil {
			httpx.FromError(w, r, err)
		}
	})
}

func (s *channelServer) PutChannelMembers(w http.ResponseWriter, r *http.Request, channelId string, params gen.PutChannelMembersParams) {
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		body, ok := decodeJSONMapBody(w, r)
		if !ok {
			return
		}
		typed := gen.PutChannelMembersJSONRequestBody(body)
		resp, err := s.handler.PutChannelMembers(r.Context(), gen.PutChannelMembersRequestObject{
			ChannelId: channelId,
			Params:    params,
			Body:      &typed,
		})
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if err := resp.VisitPutChannelMembersResponse(w); err != nil {
			httpx.FromError(w, r, err)
		}
	})
}

func (s *channelServer) SendChannelMessage(w http.ResponseWriter, r *http.Request, channelId string, params gen.SendChannelMessageParams) {
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		body, ok := decodeJSONMapBody(w, r)
		if !ok {
			return
		}

		// Try live tunnel forwarding first when a Forwarder and online device exist
		// (docs/spec/DOMAIN-FLOWS.md F4: Send message -> Forward, else command 202 queued).
		if s.handler.forwarder != nil {
			if forwarded, handled := s.tryForwardChannelMessage(w, r, channelId, body); handled || forwarded {
				return
			}
		}

		typed := gen.SendChannelMessageJSONRequestBody(body)
		resp, err := s.handler.SendChannelMessage(r.Context(), gen.SendChannelMessageRequestObject{
			ChannelId: channelId,
			Params:    params,
			Body:      &typed,
		})
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		if err := resp.VisitSendChannelMessageResponse(w); err != nil {
			httpx.FromError(w, r, err)
		}
	})
}

func (s *channelServer) tryForwardChannelMessage(
	w http.ResponseWriter,
	r *http.Request,
	channelId string,
	body map[string]any,
) (forwarded bool, handled bool) {
	ctx := r.Context()
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, false
	}

	// Require an authenticated caller principal before attempting tunnel forwarding.
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	userID := strings.TrimSpace(principal.UserID)
	if !ok || userID == "" {
		return false, false
	}

	// Validate body and tenant ownership BEFORE attempting tunnel forward so
	// invalid bodies always return 422 and cross-tenant requests always return 404.
	ch, err := s.handler.channels.Get(ctx, strings.TrimSpace(channelId))
	if err != nil {
		return false, false
	}
	parsed, fieldErr := parseSendChannelMessageInput(body)
	if fieldErr != nil {
		return false, false
	}

	var memberRows []bots.ChannelMember
	if s.handler.members != nil {
		if rows, mErr := s.handler.members.ListByChannel(ctx, ch.ID); mErr == nil {
			memberRows = rows
		}
	}

	targetBotID := resolveChannelBotID(ch, memberRows)
	deviceID, err := s.handler.resolveDeviceID(ctx, accountID, targetBotID)
	if err != nil || deviceID == "" {
		return false, false
	}

	// Rebuild a clean, sanitized request body so client-supplied sender_id or
	// privileged block keys are never forwarded across the tunnel.
	forwardBody := make(map[string]any, 2)
	if parsed.Text != "" {
		forwardBody["text"] = parsed.Text
	}
	if len(parsed.Blocks) > 0 {
		forwardBody["blocks"] = parsed.Blocks
	}
	sanitizedBytes, err := json.Marshal(forwardBody)
	if err != nil {
		return false, false
	}

	forwardReq := r.Clone(ctx)
	forwardReq.Body = io.NopCloser(bytes.NewReader(sanitizedBytes))
	forwardReq.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(sanitizedBytes)), nil
	}
	forwardReq.ContentLength = int64(len(sanitizedBytes))
	forwardReq.Header = r.Header.Clone()
	stripForwardHeaders(forwardReq.Header)
	forwardReq.Header.Set("Content-Type", "application/json")
	forwardReq.Header.Set("X-Hugo-Account", accountID)
	forwardReq.Header.Set("X-Hugo-Actor", userID)
	forwardReq.Header.Set("X-Hugo-Scopes", "channel:write")

	if err := s.handler.forwarder.Forward(w, forwardReq, deviceID); err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			return false, false
		}
		s.handler.logOutcome(ctx, slog.LevelWarn, accountID, targetBotID, "", "channel_message_forward_failed")
		httpx.FromError(w, r, err)
		return false, true
	}

	s.handler.logOutcome(ctx, slog.LevelInfo, accountID, targetBotID, "", "channel_message_forwarded")
	return true, true
}

// WireApp wires the Cloud API channels handlers into hugo-cloud's API App from
// cmd/hugo-cloud/wire.go whenever core.store (or bots.store) is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var botsStore *bots.Store
	if raw, ok := a.Repos.Lookup("bots.store"); ok {
		if bs, ok := raw.(*bots.Store); ok && bs != nil {
			botsStore = bs
		}
	}

	var core *corestore.Store
	if raw, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := raw.(*corestore.Store); ok && cs != nil {
			core = cs
		}
	}

	if botsStore == nil && core != nil && core.DB() != nil {
		dialect := bots.DialectPostgres
		if core.Dialect() == corestore.DialectSQLite {
			dialect = bots.DialectSQLite
		}
		bs, err := bots.New(core.DB(), dialect, bots.WithClock(a.Clock), bots.WithLogger(a.Logger))
		if err != nil {
			if a.Logger != nil {
				a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
					slog.String("account_id", ""),
					slog.String("bot_id", ""),
					slog.String("run_id", ""),
					slog.String("outcome", "wire_bots_store_failed"),
				)
			}
			return
		}
		botsStore = bs
		a.Repos.Register("bots.store", botsStore)
	}

	if botsStore == nil {
		return
	}

	commands := a.Commands
	var resolver DeviceResolver
	if raw, ok := a.Repos.Lookup("channels.device_resolver"); ok {
		if dr, ok := raw.(DeviceResolver); ok && dr != nil {
			resolver = dr
		}
	}

	if (commands == nil || resolver == nil) && core != nil && core.DB() != nil {
		devDialect := devices.DialectPostgres
		if core.Dialect() == corestore.DialectSQLite {
			devDialect = devices.DialectSQLite
		}
		if devStore, err := devices.NewStore(core.DB(), devDialect, devices.WithClock(a.Clock), devices.WithLogger(a.Logger)); err == nil {
			if commands == nil {
				commands = &deviceCommandAdapter{repo: devStore.Commands}
			}
			if resolver == nil {
				resolver = NewDeviceStoreResolver(devStore, a.Clock)
			}
		}
	}

	h, err := NewHandler(Config{
		Store:          botsStore,
		Commands:       commands,
		Forwarder:      a.Forwarder,
		DeviceResolver: resolver,
		Idempotency:    a.Repos.Idempotency,
		Clock:          a.Clock,
		Logger:         a.Logger,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_handler_failed"),
			)
		}
		return
	}

	a.Repos.Register("channels.handler", h)
	srv := newChannelServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

// --- Adapters for devices.Store ---

type deviceCommandAdapter struct {
	repo *devices.CommandRepo
}

func (a *deviceCommandAdapter) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if a == nil || a.repo == nil {
		return ports.Command{}, ports.ErrBotOffline
	}
	row, err := a.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	var resultBytes json.RawMessage
	if row.Result != nil {
		resultBytes = json.RawMessage(*row.Result)
	}
	return ports.Command{
		DeviceID:  row.DeviceID,
		CSeq:      row.CSeq,
		AccountID: row.AccountID,
		Type:      row.Type,
		Payload:   json.RawMessage(row.Payload),
		Status:    ports.CommandStatus(row.Status),
		Result:    resultBytes,
		CreatedAt: row.CreatedAt,
	}, nil
}

type deviceStoreResolver struct {
	store *devices.Store
	clock ports.Clock
}

// NewDeviceStoreResolver constructs a DeviceResolver backed by devices.Store that
// skips expired bot leases and revoked devices, paging through active devices.
func NewDeviceStoreResolver(store *devices.Store, clock ports.Clock) DeviceResolver {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &deviceStoreResolver{store: store, clock: clock}
}

func (r *deviceStoreResolver) ResolveDevice(ctx context.Context, accountID, botID string) (string, error) {
	if r == nil || r.store == nil || r.store.Devices == nil || accountID == "" {
		return "", nil
	}
	clk := r.clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	now := clk.Now().UTC()
	acctCtx := ports.WithAccount(ctx, accountID)

	if botID != "" && r.store.BotLeases != nil {
		lease, err := r.store.BotLeases.Get(acctCtx, botID)
		if err == nil {
			devID := strings.TrimSpace(lease.DeviceID)
			if devID != "" && lease.ExpiresAt.After(now) {
				dev, dErr := r.store.Devices.Get(acctCtx, devID)
				if dErr == nil && dev.RevokedAt == nil {
					return devID, nil
				}
				if dErr != nil && !errors.Is(dErr, ports.ErrNotFound) {
					return "", dErr
				}
			}
		} else if !errors.Is(err, ports.ErrNotFound) {
			return "", err
		}
	}

	cursor := ""
	for {
		page, err := r.store.Devices.List(acctCtx, ports.ListOpts{
			Cursor: cursor,
			Limit:  25,
			Filter: map[string]string{"revoked": "false"},
		})
		if err != nil {
			return "", err
		}
		for _, d := range page.Items {
			if d.RevokedAt == nil && strings.TrimSpace(d.ID) != "" {
				return strings.TrimSpace(d.ID), nil
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return "", nil
}

// --- Internal helpers, validation, secret guards, and response mapping ---

type channelConfigCommandPayload struct {
	Channel        bots.Channel         `json:"channel"`
	Members        []bots.ChannelMember `json:"members,omitempty"`
	ConversationID string               `json:"conversation_id,omitempty"`
	BaseVersion    int64                `json:"base_version,omitempty"`
}

type channelMessageCommandPayload struct {
	ChannelID      string `json:"channel_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	MessageID      string `json:"message_id"`
	SenderID       string `json:"sender_id"`
	Text           string `json:"text,omitempty"`
	Blocks         []any  `json:"blocks,omitempty"`
}

type createChannelParsed struct {
	Name            string
	Instructions    string
	HasInstructions bool
	Routing         rosterchannels.RoutingMode
	LeadBotID       string
	Members         []rosterchannels.MemberSpec
}

func (p createChannelParsed) referencedBotIDs() []string {
	seen := make(map[string]struct{})
	var out []string
	if p.LeadBotID != "" {
		seen[p.LeadBotID] = struct{}{}
		out = append(out, p.LeadBotID)
	}
	for _, m := range p.Members {
		if m.Kind == rosterchannels.MemberKindBot {
			if _, ok := seen[m.ID]; !ok {
				seen[m.ID] = struct{}{}
				out = append(out, m.ID)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (p createChannelParsed) primaryBotID() string {
	if p.LeadBotID != "" {
		return p.LeadBotID
	}
	for _, m := range p.Members {
		if m.Kind == rosterchannels.MemberKindBot {
			return m.ID
		}
	}
	return ""
}

type updateChannelParsed struct {
	Name         *string
	Instructions *string
	Routing      *rosterchannels.RoutingMode
	LeadBotID    *string
	ClearLeadBot bool
	Version      *int64
}

type putChannelMembersParsed struct {
	Members      []rosterchannels.MemberSpec
	LeadBotID    *string
	ClearLeadBot bool
	Version      *int64
}

func (p putChannelMembersParsed) botIDs() []string {
	seen := make(map[string]struct{})
	var out []string
	for _, m := range p.Members {
		if m.Kind == rosterchannels.MemberKindBot {
			if _, ok := seen[m.ID]; !ok {
				seen[m.ID] = struct{}{}
				out = append(out, m.ID)
			}
		}
	}
	if p.LeadBotID != nil && *p.LeadBotID != "" {
		if _, ok := seen[*p.LeadBotID]; !ok {
			out = append(out, *p.LeadBotID)
		}
	}
	sort.Strings(out)
	return out
}

type sendChannelMessageParsed struct {
	Text   string
	Blocks []any
}

func (h *Handler) lockChannel(accountID, channelID string) func() {
	key := accountID + ":" + channelID
	h.chLockMu.Lock()
	if h.chLocks == nil {
		h.chLocks = make(map[string]*channelLockEntry)
	}
	entry, ok := h.chLocks[key]
	if !ok {
		entry = &channelLockEntry{}
		h.chLocks[key] = entry
	}
	entry.refs++
	h.chLockMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		h.chLockMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(h.chLocks, key)
		}
		h.chLockMu.Unlock()
	}
}

func (h *Handler) inTx(ctx context.Context, fn func(context.Context) error) error {
	if h.tx != nil {
		return h.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (h *Handler) resolveDeviceID(ctx context.Context, accountID, botID string) (string, error) {
	if h.deviceResolver == nil {
		return "", nil
	}
	id, err := h.deviceResolver.ResolveDevice(ctx, accountID, botID)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(id), nil
}

func (h *Handler) enqueueChannelCommand(ctx context.Context, accountID, botID, cmdType string, payload any) (*ports.Command, error) {
	if h.commands == nil {
		return nil, nil
	}
	deviceID, err := h.resolveDeviceID(ctx, accountID, botID)
	if err != nil {
		return nil, err
	}
	if deviceID == "" {
		return nil, nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	cmd, err := h.commands.Enqueue(ctx, deviceID, cmdType, raw)
	if err != nil {
		return nil, err
	}
	return &cmd, nil
}

func (h *Handler) verifyBotsOwnedByTenant(ctx context.Context, botIDs []string) error {
	if h.bots == nil || len(botIDs) == 0 {
		return nil
	}
	for _, id := range botIDs {
		bot, err := h.bots.Get(ctx, id)
		if err != nil {
			return err
		}
		if bot.DeletedAt != nil {
			return ports.ErrNotFound
		}
	}
	return nil
}

func (h *Handler) hydrateChannel(ctx context.Context, row bots.Channel) (gen.Channel, error) {
	var members []bots.ChannelMember
	if h.members != nil {
		rows, err := h.members.ListByChannel(ctx, row.ID)
		if err != nil {
			return gen.Channel{}, err
		}
		members = rows
	}
	convID := h.lookupChannelConversationID(ctx, row.ID)
	return toAPIChannel(row, members, convID), nil
}

func (h *Handler) lookupChannelConversationID(ctx context.Context, channelID string) string {
	if h.conversations == nil || channelID == "" {
		return ""
	}
	page, err := h.conversations.ListByChannel(ctx, channelID, ports.ListOpts{Limit: 1})
	if err != nil || len(page.Items) == 0 {
		return ""
	}
	return page.Items[0].ID
}

func (h *Handler) ensureChannelConversation(ctx context.Context, accountID string, ch bots.Channel) (string, error) {
	if h.conversations == nil {
		return "", nil
	}
	if existing := h.lookupChannelConversationID(ctx, ch.ID); existing != "" {
		return existing, nil
	}
	convID := bots.NewULID(h.clock)
	cID := ch.ID
	title := ch.Name
	err := h.conversations.Put(ctx, bots.Conversation{
		ID:        convID,
		AccountID: accountID,
		ChannelID: &cID,
		Kind:      "channel",
		Title:     &title,
		CreatedAt: h.clock.Now().UTC(),
	})
	if err != nil {
		return "", err
	}
	return convID, nil
}

func (h *Handler) logOutcome(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// toAPIChannel strictly projects only non-secret, non-tenant columns onto gen.Channel.
func toAPIChannel(row bots.Channel, members []bots.ChannelMember, conversationID string) gen.Channel {
	id := row.ID
	name := row.Name
	routing := row.Routing
	version := row.Version

	out := gen.Channel{
		Id:      &id,
		Name:    &name,
		Routing: &routing,
		Version: &version,
	}
	if row.Instructions != nil {
		inst := *row.Instructions
		out.Instructions = &inst
	}
	if row.LeadBotID != nil && strings.TrimSpace(*row.LeadBotID) != "" {
		lead := strings.TrimSpace(*row.LeadBotID)
		out.LeadBotId = &lead
	}
	if strings.TrimSpace(conversationID) != "" {
		cid := strings.TrimSpace(conversationID)
		out.ConversationId = &cid
	}
	if len(members) > 0 {
		apiMembers := make([]gen.ChannelMember, 0, len(members))
		for _, m := range members {
			apiMembers = append(apiMembers, gen.ChannelMember{
				MemberKind: gen.ChannelMemberMemberKind(m.MemberKind),
				MemberId:   m.MemberID,
			})
		}
		out.Members = &apiMembers
	}
	return out
}

func parseCreateChannelInput(raw map[string]any) (createChannelParsed, *httpx.FieldError) {
	if secretErr := rejectPlaintextSecretKeys(raw, ""); secretErr != nil {
		return createChannelParsed{}, secretErr
	}

	var out createChannelParsed

	rawName, exists := raw["name"]
	if !exists {
		return out, &httpx.FieldError{Field: "/name", Message: "name is required"}
	}
	nameStr, ok := rawName.(string)
	if !ok {
		return out, &httpx.FieldError{Field: "/name", Message: "name must be a string"}
	}
	nameStr = strings.TrimSpace(nameStr)
	if nameStr == "" {
		return out, &httpx.FieldError{Field: "/name", Message: "name must not be empty"}
	}
	if len(nameStr) > maxChannelNameLen {
		return out, &httpx.FieldError{Field: "/name", Message: fmt.Sprintf("name must be at most %d characters", maxChannelNameLen)}
	}
	out.Name = nameStr

	if rawInst, exists := raw["instructions"]; exists && rawInst != nil {
		inst, ok := rawInst.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/instructions", Message: "instructions must be a string"}
		}
		if len(inst) > maxChannelInstructionsLen {
			return out, &httpx.FieldError{Field: "/instructions", Message: fmt.Sprintf("instructions must be at most %d characters", maxChannelInstructionsLen)}
		}
		out.Instructions = inst
		out.HasInstructions = true
	}

	out.Routing = rosterchannels.RoutingAuto
	if rawRouting, exists := raw["routing"]; exists && rawRouting != nil {
		routingStr, ok := rawRouting.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/routing", Message: "routing must be a string"}
		}
		mode := rosterchannels.RoutingMode(strings.TrimSpace(routingStr))
		if !mode.Valid() {
			return out, &httpx.FieldError{Field: "/routing", Message: "routing must be 'lead' or 'auto'"}
		}
		out.Routing = mode
	}

	if rawLead, exists := raw["lead_bot_id"]; exists && rawLead != nil {
		leadStr, ok := rawLead.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/lead_bot_id", Message: "lead_bot_id must be a string ULID"}
		}
		leadStr = strings.TrimSpace(leadStr)
		if leadStr != "" {
			if !isValidULID(leadStr) {
				return out, &httpx.FieldError{Field: "/lead_bot_id", Message: "lead_bot_id must be a 26-character Crockford Base32 ULID"}
			}
			out.LeadBotID = leadStr
		}
	}

	if rawMembers, exists := raw["members"]; exists && rawMembers != nil {
		members, fErr := parseMembersArray(rawMembers)
		if fErr != nil {
			return out, fErr
		}
		out.Members = members
	}

	if out.Routing == rosterchannels.RoutingLead && out.LeadBotID == "" {
		return out, &httpx.FieldError{Field: "/lead_bot_id", Message: "lead_bot_id is required when routing is lead"}
	}
	if out.LeadBotID != "" && len(out.Members) > 0 && !specContainsBot(out.Members, out.LeadBotID) {
		return out, &httpx.FieldError{Field: "/lead_bot_id", Message: "lead_bot_id must be listed in members with member_kind 'bot'"}
	}

	return out, nil
}

func parseUpdateChannelInput(raw map[string]any) (updateChannelParsed, *httpx.FieldError) {
	if secretErr := rejectPlaintextSecretKeys(raw, ""); secretErr != nil {
		return updateChannelParsed{}, secretErr
	}

	var out updateChannelParsed
	mutableFields := 0

	if rawName, exists := raw["name"]; exists {
		nameStr, ok := rawName.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/name", Message: "name must be a string"}
		}
		nameStr = strings.TrimSpace(nameStr)
		if nameStr == "" {
			return out, &httpx.FieldError{Field: "/name", Message: "name must not be empty"}
		}
		if len(nameStr) > maxChannelNameLen {
			return out, &httpx.FieldError{Field: "/name", Message: fmt.Sprintf("name must be at most %d characters", maxChannelNameLen)}
		}
		out.Name = &nameStr
		mutableFields++
	}

	if rawInst, exists := raw["instructions"]; exists {
		if rawInst == nil {
			empty := ""
			out.Instructions = &empty
			mutableFields++
		} else {
			inst, ok := rawInst.(string)
			if !ok {
				return out, &httpx.FieldError{Field: "/instructions", Message: "instructions must be a string"}
			}
			if len(inst) > maxChannelInstructionsLen {
				return out, &httpx.FieldError{Field: "/instructions", Message: fmt.Sprintf("instructions must be at most %d characters", maxChannelInstructionsLen)}
			}
			out.Instructions = &inst
			mutableFields++
		}
	}

	if rawRouting, exists := raw["routing"]; exists {
		routingStr, ok := rawRouting.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/routing", Message: "routing must be a string"}
		}
		mode := rosterchannels.RoutingMode(strings.TrimSpace(routingStr))
		if !mode.Valid() {
			return out, &httpx.FieldError{Field: "/routing", Message: "routing must be 'lead' or 'auto'"}
		}
		out.Routing = &mode
		mutableFields++
	}

	if rawLead, exists := raw["lead_bot_id"]; exists {
		if rawLead == nil {
			out.ClearLeadBot = true
			mutableFields++
		} else {
			leadStr, ok := rawLead.(string)
			if !ok {
				return out, &httpx.FieldError{Field: "/lead_bot_id", Message: "lead_bot_id must be a string ULID"}
			}
			leadStr = strings.TrimSpace(leadStr)
			if leadStr == "" {
				out.ClearLeadBot = true
			} else {
				if !isValidULID(leadStr) {
					return out, &httpx.FieldError{Field: "/lead_bot_id", Message: "lead_bot_id must be a 26-character Crockford Base32 ULID"}
				}
				out.LeadBotID = &leadStr
			}
			mutableFields++
		}
	}

	if rawVersion, exists := raw["version"]; exists && rawVersion != nil {
		v, ok := parsePositiveInt64(rawVersion)
		if !ok {
			return out, &httpx.FieldError{Field: "/version", Message: "version must be a positive integer"}
		}
		out.Version = &v
	}

	if mutableFields == 0 {
		return out, &httpx.FieldError{Field: "/", Message: "at least one mutable field (name, instructions, routing, lead_bot_id) is required"}
	}

	return out, nil
}

func parsePutChannelMembersInput(raw map[string]any) (putChannelMembersParsed, *httpx.FieldError) {
	if secretErr := rejectPlaintextSecretKeys(raw, ""); secretErr != nil {
		return putChannelMembersParsed{}, secretErr
	}

	var out putChannelMembersParsed
	rawMembers, exists := raw["members"]
	if !exists || rawMembers == nil {
		return out, &httpx.FieldError{Field: "/members", Message: "members array is required"}
	}
	members, fErr := parseMembersArray(rawMembers)
	if fErr != nil {
		return out, fErr
	}
	out.Members = members

	if rawLead, exists := raw["lead_bot_id"]; exists {
		if rawLead == nil {
			out.ClearLeadBot = true
		} else {
			leadStr, ok := rawLead.(string)
			if !ok {
				return out, &httpx.FieldError{Field: "/lead_bot_id", Message: "lead_bot_id must be a string ULID"}
			}
			leadStr = strings.TrimSpace(leadStr)
			if leadStr == "" {
				out.ClearLeadBot = true
			} else {
				if !isValidULID(leadStr) {
					return out, &httpx.FieldError{Field: "/lead_bot_id", Message: "lead_bot_id must be a 26-character Crockford Base32 ULID"}
				}
				out.LeadBotID = &leadStr
			}
		}
	}

	if rawVersion, exists := raw["version"]; exists && rawVersion != nil {
		v, ok := parsePositiveInt64(rawVersion)
		if !ok {
			return out, &httpx.FieldError{Field: "/version", Message: "version must be a positive integer"}
		}
		out.Version = &v
	}

	return out, nil
}

func parseMembersArray(raw any) ([]rosterchannels.MemberSpec, *httpx.FieldError) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, &httpx.FieldError{Field: "/members", Message: "members must be an array"}
	}

	seen := make(map[string]struct{}, len(arr))
	members := make([]rosterchannels.MemberSpec, 0, len(arr))
	botCount := 0

	for i, elem := range arr {
		obj, ok := elem.(map[string]any)
		if !ok {
			return nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/members/%d", i),
				Message: "member entry must be an object",
			}
		}
		rawKind, exists := obj["member_kind"]
		if !exists {
			return nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/members/%d/member_kind", i),
				Message: "member_kind is required ('bot' or 'user')",
			}
		}
		kindStr, ok := rawKind.(string)
		if !ok {
			return nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/members/%d/member_kind", i),
				Message: "member_kind must be a string",
			}
		}
		kind := rosterchannels.MemberKind(strings.TrimSpace(kindStr))
		if !kind.Valid() {
			return nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/members/%d/member_kind", i),
				Message: "member_kind must be 'bot' or 'user'",
			}
		}

		rawID, exists := obj["member_id"]
		if !exists {
			return nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/members/%d/member_id", i),
				Message: "member_id is required",
			}
		}
		idStr, ok := rawID.(string)
		if !ok {
			return nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/members/%d/member_id", i),
				Message: "member_id must be a string ULID",
			}
		}
		idStr = strings.TrimSpace(idStr)
		if !isValidULID(idStr) {
			return nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/members/%d/member_id", i),
				Message: "member_id must be a 26-character Crockford Base32 ULID",
			}
		}

		dedupKey := string(kind) + ":" + idStr
		if _, dup := seen[dedupKey]; dup {
			return nil, &httpx.FieldError{
				Field:   fmt.Sprintf("/members/%d/member_id", i),
				Message: "duplicate channel member",
			}
		}
		seen[dedupKey] = struct{}{}

		if kind == rosterchannels.MemberKindBot {
			botCount++
		}
		members = append(members, rosterchannels.MemberSpec{
			Kind: kind,
			ID:   idStr,
		})
	}

	if err := rosterchannels.DefaultLimits().ValidateBotCount(botCount); err != nil {
		return nil, &httpx.FieldError{
			Field:   "/members",
			Message: fmt.Sprintf("channel must include between %d and %d bot members", rosterchannels.MinBots, rosterchannels.MaxBots),
		}
	}

	return members, nil
}

func parseSendChannelMessageInput(raw map[string]any) (sendChannelMessageParsed, *httpx.FieldError) {
	if secretErr := rejectPlaintextSecretKeys(raw, ""); secretErr != nil {
		return sendChannelMessageParsed{}, secretErr
	}

	var out sendChannelMessageParsed
	hasText := false
	hasBlocks := false

	if rawText, exists := raw["text"]; exists && rawText != nil {
		txt, ok := rawText.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/text", Message: "text must be a string"}
		}
		trimmed := strings.TrimSpace(txt)
		if trimmed == "" {
			return out, &httpx.FieldError{Field: "/text", Message: "text must not be empty"}
		}
		if len(txt) > maxChannelMessageBytes {
			return out, &httpx.FieldError{Field: "/text", Message: fmt.Sprintf("text exceeds maximum length of %d bytes", maxChannelMessageBytes)}
		}
		out.Text = txt
		hasText = true
	}

	if rawBlocks, exists := raw["blocks"]; exists && rawBlocks != nil {
		blocks, ok := rawBlocks.([]any)
		if !ok {
			return out, &httpx.FieldError{Field: "/blocks", Message: "blocks must be an array"}
		}
		if len(blocks) == 0 {
			return out, &httpx.FieldError{Field: "/blocks", Message: "blocks must not be empty"}
		}
		out.Blocks = sanitizeClientBlocks(blocks)
		hasBlocks = true
	}

	if !hasText && !hasBlocks {
		return out, &httpx.FieldError{Field: "/text", Message: "text or non-empty blocks is required"}
	}

	return out, nil
}

// rejectPlaintextSecretKeys refuses any request carrying plaintext secret or
// credential fields so webhook/channel secrets are never stored, logged, or echoed.
func rejectPlaintextSecretKeys(v any, prefix string) *httpx.FieldError {
	switch node := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(node))
		for k := range node {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			ptr := prefix + "/" + escapeJSONPointerSegment(k)
			if isDisallowedSecretKey(k) {
				return &httpx.FieldError{
					Field:   ptr,
					Message: "plaintext secret fields are not permitted on channel endpoints",
				}
			}
			if subErr := rejectPlaintextSecretKeys(node[k], ptr); subErr != nil {
				return subErr
			}
		}
	case []any:
		for i, elem := range node {
			ptr := fmt.Sprintf("%s/%d", prefix, i)
			if subErr := rejectPlaintextSecretKeys(elem, ptr); subErr != nil {
				return subErr
			}
		}
	}
	return nil
}

func isDisallowedSecretKey(key string) bool {
	norm := strings.ToLower(strings.TrimSpace(key))
	if norm == "" {
		return false
	}
	for _, needle := range []string{
		"secret",
		"password",
		"passwd",
		"private_key",
		"api_key",
		"apikey",
		"access_token",
		"refresh_token",
		"auth_token",
		"bearer_token",
		"webhook_token",
		"signing_key",
	} {
		if strings.Contains(norm, needle) {
			return true
		}
	}
	switch norm {
	case "token", "credentials", "credential", "authorization":
		return true
	}
	return false
}

func escapeJSONPointerSegment(seg string) string {
	seg = strings.ReplaceAll(seg, "~", "~0")
	seg = strings.ReplaceAll(seg, "/", "~1")
	return seg
}

func isValidULID(s string) bool {
	if len(s) != ulidLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isUpper := c >= 'A' && c <= 'Z' && c != 'I' && c != 'L' && c != 'O' && c != 'U'
		if !isDigit && !isUpper {
			return false
		}
	}
	return true
}

func parsePositiveInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), n >= 1
	case int64:
		return n, n >= 1
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 1 || math.Trunc(n) != n {
			return 0, false
		}
		if n > float64(math.MaxInt64) {
			return 0, false
		}
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil && i >= 1
	default:
		return 0, false
	}
}

func isPrivilegedBlockKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "sender_kind", "sender_id", "sender_name", "notice", "role":
		return true
	default:
		return false
	}
}

func sanitizeClientBlockValue(v any) any {
	switch node := v.(type) {
	case map[string]any:
		clean := make(map[string]any, len(node))
		for k, val := range node {
			if isPrivilegedBlockKey(k) {
				continue
			}
			clean[k] = sanitizeClientBlockValue(val)
		}
		return clean
	case []any:
		clean := make([]any, len(node))
		for i, elem := range node {
			clean[i] = sanitizeClientBlockValue(elem)
		}
		return clean
	default:
		return v
	}
}

func sanitizeClientBlocks(blocks []any) []any {
	if len(blocks) == 0 {
		return nil
	}
	out := make([]any, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, sanitizeClientBlockValue(b))
	}
	return out
}

func stripHugoHeaders(h http.Header) {
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-hugo-") {
			h.Del(k)
		}
	}
}

func stripForwardHeaders(h http.Header) {
	h.Del("Authorization")
	h.Del("Proxy-Authorization")
	h.Del("Cookie")
	h.Del("Set-Cookie")
	h.Del("Content-Length")
	stripHugoHeaders(h)
}

func isSafeHeaderToken(s string) bool {
	if s == "" || len(s) > maxHeaderTokenLen {
		return false
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

func buildStoredMessageBlocks(parsed sendChannelMessageParsed, senderID string) (bots.JSON, error) {
	sanitized := sanitizeClientBlocks(parsed.Blocks)
	blocks := make([]any, 0, len(sanitized)+1)
	stampedIdentity := false

	if parsed.Text != "" {
		blocks = append(blocks, map[string]any{
			"kind":        "text",
			"text":        parsed.Text,
			"sender_kind": string(rosterchannels.MemberKindUser),
			"sender_id":   senderID,
		})
		stampedIdentity = true
	}

	for _, b := range sanitized {
		if m, ok := b.(map[string]any); ok {
			cp := make(map[string]any, len(m)+2)
			for k, v := range m {
				cp[k] = v
			}
			cp["sender_kind"] = string(rosterchannels.MemberKindUser)
			cp["sender_id"] = senderID
			blocks = append(blocks, cp)
			stampedIdentity = true
			continue
		}
		blocks = append(blocks, b)
	}

	if !stampedIdentity {
		blocks = append([]any{
			map[string]any{
				"kind":        "text",
				"text":        "",
				"sender_kind": string(rosterchannels.MemberKindUser),
				"sender_id":   senderID,
			},
		}, blocks...)
	}

	raw, err := json.Marshal(blocks)
	if err != nil {
		return nil, err
	}
	return bots.JSON(raw), nil
}

func containsBotMember(members []bots.ChannelMember, botID string) bool {
	for _, m := range members {
		if m.MemberKind == string(rosterchannels.MemberKindBot) && m.MemberID == botID {
			return true
		}
	}
	return false
}

func specContainsBot(members []rosterchannels.MemberSpec, botID string) bool {
	for _, m := range members {
		if m.Kind == rosterchannels.MemberKindBot && m.ID == botID {
			return true
		}
	}
	return false
}

func resolveChannelBotID(ch bots.Channel, members []bots.ChannelMember) string {
	if lead := derefStr(ch.LeadBotID); lead != "" {
		return lead
	}
	for _, m := range members {
		if m.MemberKind == string(rosterchannels.MemberKindBot) && m.MemberID != "" {
			return m.MemberID
		}
	}
	return ""
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func strPtr(s string) *string {
	v := s
	return &v
}

func decodeJSONMapBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	_, body, ok := decodeJSONMapBodyBytes(w, r)
	return body, ok
}

func decodeJSONMapBodyBytes(w http.ResponseWriter, r *http.Request) ([]byte, map[string]any, bool) {
	if r == nil || r.Body == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return nil, nil, false
	}
	rawBytes, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.FromError(w, r, err)
		return nil, nil, false
	}
	trimmed := bytes.TrimSpace(rawBytes)
	if len(trimmed) == 0 {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must not be empty"))
		return nil, nil, false
	}
	var decoded any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON request body"))
		return nil, nil, false
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unexpected trailing tokens in JSON body"))
		return nil, nil, false
	}
	obj, ok := decoded.(map[string]any)
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a JSON object"))
		return nil, nil, false
	}
	return trimmed, obj, true
}

func problemFor(ctx context.Context, status int, code, detail, pointer string) gen.Problem {
	p := gen.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  http.StatusText(status),
		Status: status,
		Code:   code,
	}
	if detail != "" {
		d := detail
		p.Detail = &d
	}
	if pointer != "" {
		ptr := pointer
		p.Pointer = &ptr
	}
	if tid := httpx.TraceIDFromContext(ctx); tid != "" {
		t := tid
		p.TraceId = &t
	}
	return p
}

func createChannelValidationResp(ctx context.Context, pointer, detail string) gen.CreateChannelResponseObject {
	return gen.CreateChannel422ApplicationProblemPlusJSONResponse{
		ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
			problemFor(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, detail, pointer),
		),
	}
}

func updateChannelValidationResp(ctx context.Context, pointer, detail string) gen.UpdateChannelResponseObject {
	return gen.UpdateChannel422ApplicationProblemPlusJSONResponse{
		ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
			problemFor(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, detail, pointer),
		),
	}
}

func putChannelMembersValidationResp(ctx context.Context, pointer, detail string) gen.PutChannelMembersResponseObject {
	return gen.PutChannelMembers422ApplicationProblemPlusJSONResponse{
		ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
			problemFor(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, detail, pointer),
		),
	}
}

func sendChannelMessageValidationResp(ctx context.Context, pointer, detail string) gen.SendChannelMessageResponseObject {
	return gen.SendChannelMessage422ApplicationProblemPlusJSONResponse{
		ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(
			problemFor(ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, detail, pointer),
		),
	}
}

func mapProblemContext(ctx context.Context, err error) httpx.Problem {
	p := httpx.MapError(err)
	if p.TraceID == "" {
		p.TraceID = httpx.TraceIDFromContext(ctx)
	}
	return p
}

func (h *Handler) listChannelsErrResponse(ctx context.Context, accountID string, err error) gen.ListChannelsResponseObject {
	p := mapProblemContext(ctx, err)
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.ListChannels400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.ListChannels401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.ListChannels403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.ListChannels404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnprocessableEntity:
		return gen.ListChannels422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.ListChannels503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		h.logOutcome(ctx, slog.LevelError, accountID, "", "", "channels_list_error")
		return gen.ListChannels500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func (h *Handler) createChannelErrResponse(ctx context.Context, err error) gen.CreateChannelResponseObject {
	p := mapProblemContext(ctx, err)
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.CreateChannel400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.CreateChannel401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.CreateChannel403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.CreateChannel404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusConflict:
		return gen.CreateChannel409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnprocessableEntity:
		return gen.CreateChannel422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.CreateChannel503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		return gen.CreateChannel500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func (h *Handler) getChannelErrResponse(ctx context.Context, err error) gen.GetChannelResponseObject {
	p := mapProblemContext(ctx, err)
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.GetChannel400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.GetChannel401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.GetChannel403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.GetChannel404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.GetChannel503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		return gen.GetChannel500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func (h *Handler) updateChannelErrResponse(ctx context.Context, err error) gen.UpdateChannelResponseObject {
	p := mapProblemContext(ctx, err)
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.UpdateChannel400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.UpdateChannel401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.UpdateChannel403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.UpdateChannel404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusConflict:
		return gen.UpdateChannel409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnprocessableEntity:
		return gen.UpdateChannel422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.UpdateChannel503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		return gen.UpdateChannel500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func (h *Handler) putChannelMembersErrResponse(ctx context.Context, err error) gen.PutChannelMembersResponseObject {
	p := mapProblemContext(ctx, err)
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.PutChannelMembers400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.PutChannelMembers401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.PutChannelMembers403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.PutChannelMembers404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusConflict:
		return gen.PutChannelMembers409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnprocessableEntity:
		return gen.PutChannelMembers422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.PutChannelMembers503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		return gen.PutChannelMembers500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func (h *Handler) sendChannelMessageErrResponse(ctx context.Context, err error) gen.SendChannelMessageResponseObject {
	p := mapProblemContext(ctx, err)
	gp := toGenProblem(p)
	switch p.Status {
	case http.StatusBadRequest:
		return gen.SendChannelMessage400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnauthorized:
		return gen.SendChannelMessage401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: gen.UnauthorizedApplicationProblemPlusJSONResponse(gp)}
	case http.StatusForbidden:
		return gen.SendChannelMessage403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: gen.ForbiddenApplicationProblemPlusJSONResponse(gp)}
	case http.StatusNotFound:
		return gen.SendChannelMessage404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse: gen.NotFoundApplicationProblemPlusJSONResponse(gp)}
	case http.StatusConflict:
		return gen.SendChannelMessage409ApplicationProblemPlusJSONResponse{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(gp)}
	case http.StatusUnprocessableEntity:
		return gen.SendChannelMessage422ApplicationProblemPlusJSONResponse{ValidationApplicationProblemPlusJSONResponse: gen.ValidationApplicationProblemPlusJSONResponse(gp)}
	case http.StatusServiceUnavailable:
		return gen.SendChannelMessage503ApplicationProblemPlusJSONResponse{UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse(gp)}
	default:
		return gen.SendChannelMessage500ApplicationProblemPlusJSONResponse{InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse(gp)}
	}
}

func toGenProblem(p httpx.Problem) gen.Problem {
	gp := gen.Problem{
		Type:   p.Type,
		Title:  p.Title,
		Status: p.Status,
		Code:   p.Code,
	}
	if p.Detail != "" {
		d := p.Detail
		gp.Detail = &d
	}
	if p.Pointer != "" {
		ptr := p.Pointer
		gp.Pointer = &ptr
	}
	if p.TraceID != "" {
		t := p.TraceID
		gp.TraceId = &t
	}
	return gp
}
