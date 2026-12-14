package channels

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/hydrate"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// MemberKind distinguishes bot and human members in a channel.
type MemberKind string

const (
	// MemberKindBot identifies a roster bot participating in a channel.
	MemberKindBot MemberKind = "bot"

	// MemberKindUser identifies a person participating in a channel.
	MemberKindUser MemberKind = "user"

	// MemberKindSystem identifies system notices (turn limit or escalation notices).
	MemberKindSystem MemberKind = "system"
)

// Valid reports whether k is a valid persistent channel member kind ("bot" or "user").
func (k MemberKind) Valid() bool {
	return k == MemberKindBot || k == MemberKindUser
}

// DefaultMaxSharedFileBytes caps single file writes into a channel's shared folder (16 MiB).
const DefaultMaxSharedFileBytes = 16 << 20

// MemberSpec defines one member to add to a channel.
type MemberSpec struct {
	Kind MemberKind
	ID   string
}

// ChannelView aggregates a channel record, its backing conversation, member list,
// resolved bot profiles, and confined shared folder path.
type ChannelView struct {
	Channel        bots.Channel
	ConversationID string
	Members        []bots.ChannelMember
	Bots           []BotProfile
	SharedFolder   string
}

// CreateChannelInput configures a new multi-bot channel.
type CreateChannelInput struct {
	ID           string
	Name         string
	Instructions string
	Routing      RoutingMode
	LeadBotID    string
	Members      []MemberSpec
}

// UpdateChannelInput updates mutable fields on an existing channel.
type UpdateChannelInput struct {
	ChannelID    string
	Name         *string
	Instructions *string
	Routing      *RoutingMode
	LeadBotID    *string
	BaseVersion  int64
}

// ChannelMessage is a persisted message in a channel conversation transcript.
type ChannelMessage struct {
	ID             string     `json:"id"`
	AccountID      string     `json:"account_id"`
	ChannelID      string     `json:"channel_id"`
	ConversationID string     `json:"conversation_id"`
	SenderKind     MemberKind `json:"sender_kind"`
	SenderID       string     `json:"sender_id"`
	SenderName     string     `json:"sender_name,omitempty"`
	Text           string     `json:"text"`
	RunID          string     `json:"run_id,omitempty"`
	Notice         bool       `json:"notice,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// storedMessageBlock is the structured JSON block persisted in bots.Message.Blocks.
type storedMessageBlock struct {
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	SenderKind string `json:"sender_kind,omitempty"`
	SenderID   string `json:"sender_id,omitempty"`
	SenderName string `json:"sender_name,omitempty"`
	Notice     bool   `json:"notice,omitempty"`
}

// EscalationEvent describes a @user escalation raised by a channel bot.
// It carries only non-secret correlation metadata and a static summary.
type EscalationEvent struct {
	AccountID      string    `json:"account_id"`
	ChannelID      string    `json:"channel_id"`
	ChannelName    string    `json:"channel_name"`
	ConversationID string    `json:"conversation_id"`
	BotID          string    `json:"bot_id"`
	RunID          string    `json:"run_id,omitempty"`
	Summary        string    `json:"summary"`
	At             time.Time `json:"at"`
}

// EscalationNotifier receives notifications when a bot escalates to @user.
type EscalationNotifier interface {
	NotifyEscalation(ctx context.Context, ev EscalationEvent) error
}

// EscalationNotifierFunc adapts a function to EscalationNotifier.
type EscalationNotifierFunc func(ctx context.Context, ev EscalationEvent) error

// NotifyEscalation invokes f(ctx, ev).
func (f EscalationNotifierFunc) NotifyEscalation(ctx context.Context, ev EscalationEvent) error {
	return f(ctx, ev)
}

// BotTurnInput supplies everything a channel bot needs to produce one channel reply.
type BotTurnInput struct {
	AccountID      string
	Channel        *ChannelView
	Bot            bots.Bot
	Profile        BotProfile
	ConversationID string
	RunID          string
	Origin         string
	PolicyMode     ports.PolicyMode
	GuestTurn      bool
	ChannelContext *contextasm.ChannelContext
	History        []ports.Message
	SharedFolder   string
}

// BotTurnOutput holds the bot's reply and run metadata returned by a BotTurnRunner.
type BotTurnOutput struct {
	RunID string
	Text  string
	Usage ports.TokenUsage
}

// BotTurnRunner executes a single bot turn inside a channel conversation.
// LoopBotRunner adapts loop.Executor (*loop.Runner) to BotTurnRunner.
type BotTurnRunner interface {
	RunBotTurn(ctx context.Context, in BotTurnInput) (BotTurnOutput, error)
}

// BotTurnRunnerFunc adapts a function to BotTurnRunner.
type BotTurnRunnerFunc func(ctx context.Context, in BotTurnInput) (BotTurnOutput, error)

// RunBotTurn invokes f(ctx, in).
func (f BotTurnRunnerFunc) RunBotTurn(ctx context.Context, in BotTurnInput) (BotTurnOutput, error) {
	return f(ctx, in)
}

// LoopBotRunner adapts an internal/agent/loop Executor (*loop.Runner) to BotTurnRunner,
// passing the channel context, untrusted-tagged history, and conversation policy mode.
type LoopBotRunner struct {
	Exec          loop.Executor
	DefaultModels registry.ModelRoles
	MaxSteps      int
	// Hydrator optionally hydrates memory, skills, and collaboration snapshots
	// onto each channel bot turn before Exec.Execute (CAP-AGENT-PIPELINE-03).
	Hydrator *hydrate.Hydrator
}

// RunBotTurn executes one channel bot turn through the HUGO run loop.
func (r *LoopBotRunner) RunBotTurn(ctx context.Context, in BotTurnInput) (BotTurnOutput, error) {
	if r == nil || r.Exec == nil {
		return BotTurnOutput{}, fmt.Errorf("%w: loop executor is required", ports.ErrInvalidInput)
	}
	models := r.DefaultModels
	if len(in.Bot.Models) > 0 {
		var parsed registry.ModelRoles
		if err := json.Unmarshal(in.Bot.Models, &parsed); err == nil &&
			strings.TrimSpace(parsed.Main.Engine) != "" &&
			strings.TrimSpace(parsed.Main.Model) != "" {
			models = parsed
		}
	}

	effectivePolicy := strictestPolicyMode(in.PolicyMode, parsePolicyMode(in.Bot.ApprovalMode))

	chIdentity := interpolate.Identity{
		BotID:        in.Bot.ID,
		Name:         strings.TrimSpace(in.Bot.Name),
		DisplayName:  interpolate.ResolveDisplayName("", in.Bot.Name, ""),
		AccountID:    in.AccountID,
		PlatformName: interpolate.DefaultPlatformName,
		RoutingMode:  interpolate.ParseRoutingFromModelsJSON(string(in.Bot.Models), models.Main.Effort, models.Main.Model),
		Model:        models.Main.Model,
		Scenario:     "channel",
	}.WithClock(time.Now().UTC(), "UTC").Normalized()

	run := &loop.Run{
		ID:             in.RunID,
		AccountID:      in.AccountID,
		BotID:          in.Bot.ID,
		ConversationID: in.ConversationID,
		Origin:         firstNonEmpty(in.Origin, "user"),
		PolicyMode:     effectivePolicy,
		Models:         models,
		Identity:       &chIdentity,
		Soul:           in.Bot.Instructions,
		MemoryOn:       in.Bot.MemoryOn,
		GuestTurn:      in.GuestTurn,
		Channel:        in.ChannelContext,
		History:        in.History,
		MaxSteps:       r.MaxSteps,
		Metadata: map[string]string{
			"channel_id": in.Channel.Channel.ID,
		},
	}

	if r.Hydrator != nil {
		if _, err := r.Hydrator.Hydrate(ctx, run, hydrate.Options{
			ConversationID: in.ConversationID,
			ChannelID:      in.Channel.Channel.ID,
		}); err != nil {
			return BotTurnOutput{}, err
		}
	}

	res, err := r.Exec.Execute(ctx, run)
	if err != nil {
		return BotTurnOutput{}, err
	}
	out := BotTurnOutput{
		RunID: in.RunID,
	}
	if res != nil {
		if res.RunID != "" {
			out.RunID = res.RunID
		}
		out.Usage = res.Usage
		if res.FinalMessage != nil {
			out.Text = res.FinalMessage.Text()
		}
	}
	return out, nil
}

// PostMessageInput describes a person's message posted into a channel.
type PostMessageInput struct {
	ChannelID      string
	SenderUserID   string
	SenderName     string
	OwnerUserID    string
	Text           string
	Origin         string
	PolicyMode     ports.PolicyMode
	IdempotencyKey string
}

// PostMessageResult summarizes the full routed exchange triggered by one person message.
type PostMessageResult struct {
	ChannelID       string
	ConversationID  string
	UserMessage     ChannelMessage
	InitialRoute    RouteDecision
	BotMessages     []ChannelMessage
	RoundsUsed      int
	StopReason      StopReason
	Notice          string
	NoticeMessage   *ChannelMessage
	EscalatedToUser bool
}

// ServiceConfig wires the port dependencies for a channels Service.
type ServiceConfig struct {
	Channels       ports.ChannelRepo[bots.Channel]
	ChannelMembers ports.Repo[bots.ChannelMember]
	Bots           ports.BotRepo[bots.Bot]
	Conversations  ports.ConversationRepo[bots.Conversation]
	Messages       ports.MessageRepo[bots.Message]
	Tx             ports.Tx
	Router         *Router
	TurnRunner     BotTurnRunner
	Limits         Limits
	Clock          ports.Clock
	Bus            ports.Bus
	Push           ports.Push
	Escalation     EscalationNotifier
	PushTargets    func(ctx context.Context, ev EscalationEvent) ([]ports.PushMessage, error)
	SharedRoot     string
	MaxFileBytes   int64
	Telemetry      *telemetry.Providers
	Logger         *slog.Logger
}

const maxIdempotencyEntries = 4096

type idempotencyRecord struct {
	payloadHash string
	done        chan struct{}
	result      PostMessageResult
	err         error
}

// Service coordinates multi-bot channels: creation/membership validation (2..6 bots),
// channel instructions and shared read-write folder confinement, routing (@mention,
// lead bot, cheap-model auto routing), and per-person-message turn limits (3 rounds,
// 10 bot messages, loop guard, and @user escalation).
type Service struct {
	channels       ports.ChannelRepo[bots.Channel]
	channelMembers ports.Repo[bots.ChannelMember]
	bots           ports.BotRepo[bots.Bot]
	conversations  ports.ConversationRepo[bots.Conversation]
	messages       ports.MessageRepo[bots.Message]
	tx             ports.Tx
	router         *Router
	turnRunner     BotTurnRunner
	limits         Limits
	clock          ports.Clock
	bus            ports.Bus
	push           ports.Push
	escalation     EscalationNotifier
	pushTargets    func(ctx context.Context, ev EscalationEvent) ([]ports.PushMessage, error)
	sharedRoot     string
	maxFileBytes   int64
	tracer         trace.Tracer
	logger         *slog.Logger

	idemMu    sync.Mutex
	idem      map[string]*idempotencyRecord
	idemOrder []string
}

// NewService constructs a Service backed by the supplied pkg/ports interfaces.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Channels == nil {
		return nil, fmt.Errorf("%w: channels repo is required", ports.ErrInvalidInput)
	}
	if cfg.ChannelMembers == nil {
		return nil, fmt.Errorf("%w: channel_members repo is required", ports.ErrInvalidInput)
	}
	if cfg.Bots == nil {
		return nil, fmt.Errorf("%w: bots repo is required", ports.ErrInvalidInput)
	}
	if cfg.Conversations == nil {
		return nil, fmt.Errorf("%w: conversations repo is required", ports.ErrInvalidInput)
	}
	if cfg.Messages == nil {
		return nil, fmt.Errorf("%w: messages repo is required", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.roster.channels")
		}
		logger = cfg.Telemetry.Logger
	}
	if cfg.Logger != nil {
		logger = cfg.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.roster.channels")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	router := cfg.Router
	if router == nil {
		router = NewRouter(RouterConfig{
			Telemetry: cfg.Telemetry,
			Logger:    logger,
		})
	}

	maxFileBytes := cfg.MaxFileBytes
	if maxFileBytes <= 0 {
		maxFileBytes = DefaultMaxSharedFileBytes
	}

	return &Service{
		channels:       cfg.Channels,
		channelMembers: cfg.ChannelMembers,
		bots:           cfg.Bots,
		conversations:  cfg.Conversations,
		messages:       cfg.Messages,
		tx:             cfg.Tx,
		router:         router,
		turnRunner:     cfg.TurnRunner,
		limits:         cfg.Limits.Normalize(),
		clock:          clk,
		bus:            cfg.Bus,
		push:           cfg.Push,
		escalation:     cfg.Escalation,
		pushTargets:    cfg.PushTargets,
		sharedRoot:     strings.TrimSpace(cfg.SharedRoot),
		maxFileBytes:   maxFileBytes,
		tracer:         tracer,
		logger:         logger,
		idem:           make(map[string]*idempotencyRecord),
	}, nil
}

// CreateChannel creates a tenant-scoped channel with its instructions, validated member
// roster (2..6 bots), backing channel conversation, and confined shared folder.
func (s *Service) CreateChannel(ctx context.Context, in CreateChannelInput) (*ChannelView, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: channel name is required", ports.ErrInvalidInput)
	}

	routing := in.Routing
	if routing == "" {
		if strings.TrimSpace(in.LeadBotID) != "" {
			routing = RoutingLead
		} else {
			routing = RoutingAuto
		}
	}
	if !routing.Valid() {
		return nil, fmt.Errorf("%w: %q", ErrInvalidRoutingMode, routing)
	}

	members, botProfiles, err := s.validateMembers(ctx, accountID, in.Members)
	if err != nil {
		return nil, err
	}

	leadBotID := strings.TrimSpace(in.LeadBotID)
	if err := validateLeadForRouting(routing, leadBotID, botProfiles); err != nil {
		return nil, err
	}

	channelID := strings.TrimSpace(in.ID)
	if channelID == "" {
		channelID = bots.NewULID(s.clock)
	}
	if err := validatePathToken("channel_id", channelID); err != nil {
		return nil, err
	}
	if strings.Contains(channelID, ":") {
		return nil, fmt.Errorf("%w: channel_id must not contain ':'", ports.ErrInvalidInput)
	}

	var instPtr *string
	if inst := strings.TrimSpace(in.Instructions); inst != "" {
		instPtr = &inst
	}
	var leadPtr *string
	if leadBotID != "" {
		leadPtr = &leadBotID
	}

	ch := bots.Channel{
		ID:           channelID,
		AccountID:    accountID,
		Name:         name,
		Instructions: instPtr,
		LeadBotID:    leadPtr,
		Routing:      string(routing),
		Version:      1,
	}

	convID := bots.NewULID(s.clock)
	title := name
	conv := bots.Conversation{
		ID:        convID,
		AccountID: accountID,
		ChannelID: &channelID,
		Kind:      "channel",
		Title:     &title,
		CreatedAt: s.clock.Now().UTC(),
	}

	memberRows := make([]bots.ChannelMember, 0, len(members))
	for _, m := range members {
		memberRows = append(memberRows, bots.ChannelMember{
			ChannelID:  channelID,
			MemberKind: string(m.Kind),
			MemberID:   m.ID,
			AccountID:  accountID,
		})
	}

	if err := s.inTx(ctx, func(txCtx context.Context) error {
		if vRepo, ok := s.channels.(ports.VersionedRepo[bots.Channel]); ok {
			if err := vRepo.PutIfVersion(txCtx, ch, 0); err != nil {
				return err
			}
		} else if err := s.channels.Put(txCtx, ch); err != nil {
			return err
		}
		for _, mr := range memberRows {
			if err := s.channelMembers.Put(txCtx, mr); err != nil {
				return err
			}
		}
		return s.conversations.Put(txCtx, conv)
	}); err != nil {
		return nil, err
	}

	sharedPath, err := s.ensureSharedFolder(accountID, channelID)
	if err != nil {
		return nil, err
	}

	s.logEvent(ctx, accountID, leadBotID, "", "channel_created",
		slog.String("channel_id", channelID),
		slog.String("routing", string(routing)),
		slog.Int("bot_count", len(botProfiles)),
	)

	return &ChannelView{
		Channel:        ch,
		ConversationID: convID,
		Members:        memberRows,
		Bots:           botProfiles,
		SharedFolder:   sharedPath,
	}, nil
}

// GetChannel loads a tenant-scoped channel along with its members, bot profiles,
// backing conversation ID, and shared folder path.
func (s *Service) GetChannel(ctx context.Context, channelID string) (*ChannelView, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return nil, ports.ErrNotFound
	}

	ch, err := s.channels.Get(ctx, channelID)
	if err != nil {
		return nil, err
	}

	members, err := s.listChannelMembers(ctx, channelID)
	if err != nil {
		return nil, err
	}

	botProfiles, err := s.loadBotProfiles(ctx, members)
	if err != nil {
		return nil, err
	}

	convID, err := s.findChannelConversationID(ctx, channelID)
	if err != nil {
		return nil, err
	}

	sharedPath := ""
	if s.sharedRoot != "" {
		if p, pErr := s.SharedFolderPath(accountID, channelID); pErr == nil {
			sharedPath = p
		}
	}

	return &ChannelView{
		Channel:        ch,
		ConversationID: convID,
		Members:        members,
		Bots:           botProfiles,
		SharedFolder:   sharedPath,
	}, nil
}

// UpdateChannel updates channel metadata (name, instructions, routing, lead bot)
// with optimistic version checking when BaseVersion > 0 and the underlying
// ChannelRepo implements ports.VersionedRepo[bots.Channel].
func (s *Service) UpdateChannel(ctx context.Context, in UpdateChannelInput) (*ChannelView, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	view, err := s.GetChannel(ctx, in.ChannelID)
	if err != nil {
		return nil, err
	}

	ch := view.Channel
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: channel name cannot be empty", ports.ErrInvalidInput)
		}
		ch.Name = name
	}
	if in.Instructions != nil {
		inst := strings.TrimSpace(*in.Instructions)
		if inst == "" {
			ch.Instructions = nil
		} else {
			ch.Instructions = &inst
		}
	}
	routing := RoutingMode(ch.Routing)
	if in.Routing != nil {
		if !in.Routing.Valid() {
			return nil, fmt.Errorf("%w: %q", ErrInvalidRoutingMode, *in.Routing)
		}
		routing = *in.Routing
		ch.Routing = string(routing)
	}
	leadBotID := ""
	if ch.LeadBotID != nil {
		leadBotID = *ch.LeadBotID
	}
	if in.LeadBotID != nil {
		leadBotID = strings.TrimSpace(*in.LeadBotID)
		if leadBotID == "" {
			ch.LeadBotID = nil
		} else {
			cp := leadBotID
			ch.LeadBotID = &cp
		}
	}

	if err := validateLeadForRouting(routing, leadBotID, view.Bots); err != nil {
		return nil, err
	}

	if in.BaseVersion < 0 {
		return nil, fmt.Errorf("%w: negative base version", ports.ErrInvalidInput)
	}
	if in.BaseVersion > 0 {
		if vRepo, ok := s.channels.(ports.VersionedRepo[bots.Channel]); ok {
			ch.Version = in.BaseVersion + 1
			if err := vRepo.PutIfVersion(ctx, ch, in.BaseVersion); err != nil {
				return nil, err
			}
		} else {
			if ch.Version != in.BaseVersion {
				return nil, ports.ErrConflict
			}
			ch.Version++
			if err := s.channels.Put(ctx, ch); err != nil {
				return nil, err
			}
		}
	} else {
		ch.Version++
		if err := s.channels.Put(ctx, ch); err != nil {
			return nil, err
		}
	}

	s.logEvent(ctx, accountID, leadBotID, "", "channel_updated",
		slog.String("channel_id", ch.ID),
		slog.String("routing", ch.Routing),
	)

	return s.GetChannel(ctx, ch.ID)
}

// SetMembers atomically replaces the channel's member roster after validating
// the 2..6 bot constraint, tenant bot ownership, and lead bot compatibility.
func (s *Service) SetMembers(ctx context.Context, channelID string, specs []MemberSpec, leadBotID *string) (*ChannelView, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	view, err := s.GetChannel(ctx, channelID)
	if err != nil {
		return nil, err
	}

	members, botProfiles, err := s.validateMembers(ctx, accountID, specs)
	if err != nil {
		return nil, err
	}

	effectiveLead := ""
	if view.Channel.LeadBotID != nil {
		effectiveLead = *view.Channel.LeadBotID
	}
	if leadBotID != nil {
		effectiveLead = strings.TrimSpace(*leadBotID)
	}
	if err := validateLeadForRouting(RoutingMode(view.Channel.Routing), effectiveLead, botProfiles); err != nil {
		return nil, err
	}

	existing := view.Members
	if err := s.inTx(ctx, func(txCtx context.Context) error {
		for _, old := range existing {
			if err := s.channelMembers.Delete(txCtx, old.Key()); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		}
		for _, m := range members {
			if err := s.channelMembers.Put(txCtx, bots.ChannelMember{
				ChannelID:  view.Channel.ID,
				MemberKind: string(m.Kind),
				MemberID:   m.ID,
				AccountID:  accountID,
			}); err != nil {
				return err
			}
		}
		ch := view.Channel
		baseVer := ch.Version
		if leadBotID != nil {
			if effectiveLead == "" {
				ch.LeadBotID = nil
			} else {
				cp := effectiveLead
				ch.LeadBotID = &cp
			}
		}
		ch.Version = baseVer + 1
		if vRepo, ok := s.channels.(ports.VersionedRepo[bots.Channel]); ok {
			if err := vRepo.PutIfVersion(txCtx, ch, baseVer); err != nil {
				return err
			}
		} else if err := s.channels.Put(txCtx, ch); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}

	s.logEvent(ctx, accountID, effectiveLead, "", "channel_members_updated",
		slog.String("channel_id", view.Channel.ID),
		slog.Int("bot_count", len(botProfiles)),
	)

	return s.GetChannel(ctx, view.Channel.ID)
}

// BuildChannelContext builds the contextasm.ChannelContext passed into a bot's
// TurnContext when executing inside this channel (DESIGN.md §17).
func (s *Service) BuildChannelContext(view *ChannelView) *contextasm.ChannelContext {
	if view == nil {
		return nil
	}
	instructions := ""
	if view.Channel.Instructions != nil {
		instructions = *view.Channel.Instructions
	}
	if view.SharedFolder != "" {
		folderNote := fmt.Sprintf("Shared channel folder (read-write for channel members): %s", view.SharedFolder)
		if instructions == "" {
			instructions = folderNote
		} else {
			instructions = instructions + "\n\n" + folderNote
		}
	}

	participants := make([]string, 0, len(view.Members))
	botByID := make(map[string]BotProfile, len(view.Bots))
	for _, b := range view.Bots {
		botByID[b.ID] = b
	}
	for _, m := range view.Members {
		if m.MemberKind == string(MemberKindBot) {
			if bp, ok := botByID[m.MemberID]; ok {
				participants = append(participants, fmt.Sprintf("@%s (%s)", bp.EffectiveHandle(), collapseWhitespace(bp.Name)))
				continue
			}
		}
		participants = append(participants, fmt.Sprintf("%s:%s", m.MemberKind, m.MemberID))
	}
	sort.Strings(participants)

	return &contextasm.ChannelContext{
		ID:           view.Channel.ID,
		Name:         view.Channel.Name,
		Instructions: instructions,
		Participants: participants,
		BotTurnLimit: s.limits.MaxBotMessages,
	}
}

// PostMessage persists a person's message to the channel conversation, routes it via
// @mention / lead / auto routing, runs subsequent bot-to-bot handoffs under the
// per-person-message limits (3 rounds, 10 bot messages, loop guard, @user escalation),
// and persists every bot reply and stop/escalation notice.
func (s *Service) PostMessage(ctx context.Context, in PostMessageInput) (*PostMessageResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if s.turnRunner == nil {
		return nil, fmt.Errorf("%w: turn runner is required", ports.ErrInvalidInput)
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return nil, fmt.Errorf("%w: message text is required", ports.ErrInvalidInput)
	}
	senderID := strings.TrimSpace(in.SenderUserID)
	if senderID == "" {
		return nil, fmt.Errorf("%w: sender_user_id is required", ports.ErrInvalidInput)
	}

	idemKey := strings.TrimSpace(in.IdempotencyKey)
	var (
		idemCacheKey string
		idemRec      *idempotencyRecord
	)
	if idemKey != "" {
		idemPayloadHash := hashString(accountID + "\x00" + strings.TrimSpace(in.ChannelID) + "\x00" + senderID + "\x00" + text)
		idemCacheKey = accountID + "\x00" + strings.TrimSpace(in.ChannelID) + "\x00" + idemKey

		s.idemMu.Lock()
		existing, exists := s.idem[idemCacheKey]
		if !exists {
			idemRec = &idempotencyRecord{
				payloadHash: idemPayloadHash,
				done:        make(chan struct{}),
			}
			s.idem[idemCacheKey] = idemRec
			s.idemOrder = append(s.idemOrder, idemCacheKey)
			s.pruneIdempotencyLocked()
		}
		s.idemMu.Unlock()

		if exists {
			if existing.payloadHash != idemPayloadHash {
				return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
			}
			select {
			case <-existing.done:
				if existing.err != nil {
					return nil, existing.err
				}
				cp := clonePostMessageResult(existing.result)
				return &cp, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}

	res, postErr := s.postMessageLocked(ctx, accountID, senderID, text, in)
	if idemRec != nil {
		if postErr != nil {
			idemRec.err = postErr
			s.idemMu.Lock()
			if s.idem[idemCacheKey] == idemRec {
				delete(s.idem, idemCacheKey)
			}
			s.idemMu.Unlock()
		} else if res != nil {
			idemRec.result = clonePostMessageResult(*res)
		}
		close(idemRec.done)
	}
	return res, postErr
}

func (s *Service) pruneIdempotencyLocked() {
	for len(s.idem) > maxIdempotencyEntries && len(s.idemOrder) > 0 {
		oldest := s.idemOrder[0]
		s.idemOrder = s.idemOrder[1:]
		if rec, ok := s.idem[oldest]; ok {
			select {
			case <-rec.done:
				delete(s.idem, oldest)
			default:
				// Leave still-in-flight entries alone.
			}
		}
	}
}

func (s *Service) postMessageLocked(ctx context.Context, accountID, senderID, text string, in PostMessageInput) (*PostMessageResult, error) {

	ctx, span := s.tracer.Start(ctx, "roster.channel.post_message",
		trace.WithAttributes(
			attribute.String("channel_id", strings.TrimSpace(in.ChannelID)),
		),
	)
	defer span.End()

	view, err := s.GetChannel(ctx, in.ChannelID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "channel_lookup_failed")
		return nil, err
	}
	if err := s.limits.ValidateBotCount(len(view.Bots)); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_bot_count")
		return nil, err
	}
	if !userAllowedInChannel(view.Members, senderID) {
		span.SetStatus(codes.Error, "user_not_member")
		return nil, ErrMemberNotFound
	}
	if view.ConversationID == "" {
		convID := bots.NewULID(s.clock)
		title := view.Channel.Name
		chID := view.Channel.ID
		if err := s.conversations.Put(ctx, bots.Conversation{
			ID:        convID,
			AccountID: accountID,
			ChannelID: &chID,
			Kind:      "channel",
			Title:     &title,
			CreatedAt: s.clock.Now().UTC(),
		}); err != nil {
			return nil, err
		}
		view.ConversationID = convID
	}

	// Persist the person's incoming message.
	userMsg, err := s.appendChannelMessage(ctx, accountID, view.Channel.ID, view.ConversationID, ChannelMessage{
		SenderKind: MemberKindUser,
		SenderID:   senderID,
		SenderName: strings.TrimSpace(in.SenderName),
		Text:       text,
		CreatedAt:  s.clock.Now().UTC(),
	})
	if err != nil {
		return nil, err
	}

	transcript, err := s.listConversationMessages(ctx, accountID, view.Channel.ID, view.ConversationID)
	if err != nil {
		return nil, err
	}

	leadBotID := ""
	if view.Channel.LeadBotID != nil {
		leadBotID = *view.Channel.LeadBotID
	}

	initialRoute, err := s.router.Route(ctx, RouteRequest{
		AccountID:   accountID,
		ChannelID:   view.Channel.ID,
		Routing:     RoutingMode(view.Channel.Routing),
		LeadBotID:   leadBotID,
		Bots:        view.Bots,
		MessageText: text,
		SenderKind:  MemberKindUser,
		SenderID:    senderID,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "routing_failed")
		return nil, err
	}

	result := PostMessageResult{
		ChannelID:      view.Channel.ID,
		ConversationID: view.ConversationID,
		UserMessage:    userMsg,
		InitialRoute:   initialRoute,
	}

	policyMode := in.PolicyMode
	if policyMode == "" {
		policyMode = ports.PolicyModeAsk
	}

	guestTurn := strings.TrimSpace(in.OwnerUserID) != "" && strings.TrimSpace(in.OwnerUserID) != senderID
	chCtx := s.BuildChannelContext(view)

	botProfileByID := make(map[string]BotProfile, len(view.Bots))
	for _, bp := range view.Bots {
		botProfileByID[bp.ID] = bp
	}

	tracker := NewExchangeTracker(s.limits)
	queue := slices.Clone(initialRoute.BotIDs)
	lastBotID := initialRoute.BotID
	lastRunID := ""

	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		targetBotID := queue[0]
		queue = queue[1:]

		preCheck := tracker.CheckNextTurn(targetBotID)
		if !preCheck.Allowed {
			noticeMsg, nErr := s.appendChannelMessage(ctx, accountID, view.Channel.ID, view.ConversationID, ChannelMessage{
				SenderKind: MemberKindSystem,
				SenderID:   "system",
				Text:       preCheck.Notice,
				Notice:     true,
				CreatedAt:  s.clock.Now().UTC(),
			})
			if nErr != nil {
				return nil, nErr
			}
			result.StopReason = preCheck.Reason
			result.Notice = preCheck.Notice
			result.NoticeMessage = &noticeMsg
			result.EscalatedToUser = preCheck.EscalatedToUser
			break
		}

		botRow, err := s.bots.Get(ctx, targetBotID)
		if err != nil {
			return nil, err
		}
		profile := botProfileByID[targetBotID]
		runID := bots.NewULID(s.clock)

		history := buildHistoryForBot(transcript, targetBotID)
		turnOut, err := s.turnRunner.RunBotTurn(ctx, BotTurnInput{
			AccountID:      accountID,
			Channel:        view,
			Bot:            botRow,
			Profile:        profile,
			ConversationID: view.ConversationID,
			RunID:          runID,
			Origin:         firstNonEmpty(in.Origin, "user"),
			PolicyMode:     policyMode,
			GuestTurn:      guestTurn,
			ChannelContext: chCtx,
			History:        history,
			SharedFolder:   view.SharedFolder,
		})
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "bot_turn_failed")
			return nil, err
		}
		if turnOut.RunID != "" {
			runID = turnOut.RunID
		}
		lastBotID = targetBotID
		lastRunID = runID

		botMsg, err := s.appendChannelMessage(ctx, accountID, view.Channel.ID, view.ConversationID, ChannelMessage{
			SenderKind: MemberKindBot,
			SenderID:   targetBotID,
			SenderName: botRow.Name,
			Text:       turnOut.Text,
			RunID:      runID,
			CreatedAt:  s.clock.Now().UTC(),
		})
		if err != nil {
			return nil, err
		}
		transcript = append(transcript, botMsg)
		result.BotMessages = append(result.BotMessages, botMsg)

		postDecision := tracker.RecordBotMessage(targetBotID, turnOut.Text)
		if postDecision.Stop {
			noticeMsg, nErr := s.appendChannelMessage(ctx, accountID, view.Channel.ID, view.ConversationID, ChannelMessage{
				SenderKind: MemberKindSystem,
				SenderID:   "system",
				Text:       postDecision.Notice,
				RunID:      runID,
				Notice:     true,
				CreatedAt:  s.clock.Now().UTC(),
			})
			if nErr != nil {
				return nil, nErr
			}
			result.StopReason = postDecision.Reason
			result.Notice = postDecision.Notice
			result.NoticeMessage = &noticeMsg
			result.EscalatedToUser = postDecision.EscalatedToUser

			if postDecision.EscalatedToUser {
				if escErr := s.emitEscalation(ctx, EscalationEvent{
					AccountID:      accountID,
					ChannelID:      view.Channel.ID,
					ChannelName:    view.Channel.Name,
					ConversationID: view.ConversationID,
					BotID:          targetBotID,
					RunID:          runID,
					Summary:        fmt.Sprintf("Bot requested human input in #%s", view.Channel.Name),
					At:             s.clock.Now().UTC(),
				}); escErr != nil {
					return nil, escErr
				}
			}
			break
		}

		nextRoute, err := s.router.Route(ctx, RouteRequest{
			AccountID:   accountID,
			ChannelID:   view.Channel.ID,
			RunID:       runID,
			Routing:     RoutingMode(view.Channel.Routing),
			LeadBotID:   leadBotID,
			Bots:        view.Bots,
			MessageText: turnOut.Text,
			SenderKind:  MemberKindBot,
			SenderID:    targetBotID,
		})
		if err != nil {
			return nil, err
		}
		if nextRoute.Method == RouteMethodMention && len(nextRoute.BotIDs) > 0 {
			for _, nextID := range nextRoute.BotIDs {
				if !slices.Contains(queue, nextID) {
					queue = append(queue, nextID)
				}
			}
		}
	}

	result.RoundsUsed = tracker.Round()
	if result.StopReason == "" {
		result.StopReason = StopReasonCompleted
	}

	span.SetAttributes(
		attribute.String("stop_reason", string(result.StopReason)),
		attribute.Int("bot_messages", len(result.BotMessages)),
		attribute.Int("rounds_used", result.RoundsUsed),
	)
	span.SetStatus(codes.Ok, string(result.StopReason))

	s.logEvent(ctx, accountID, lastBotID, lastRunID, string(result.StopReason),
		slog.String("channel_id", view.Channel.ID),
		slog.Int("bot_messages", len(result.BotMessages)),
		slog.Int("rounds_used", result.RoundsUsed),
	)

	return &result, nil
}

// ListMessages returns all persisted messages for channelID in chronological order.
func (s *Service) ListMessages(ctx context.Context, channelID string) ([]ChannelMessage, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	view, err := s.GetChannel(ctx, channelID)
	if err != nil {
		return nil, err
	}
	return s.listConversationMessages(ctx, accountID, view.Channel.ID, view.ConversationID)
}

func (s *Service) listConversationMessages(ctx context.Context, accountID, channelID, convID string) ([]ChannelMessage, error) {
	if convID == "" {
		return nil, nil
	}

	var rows []bots.Message
	cursor := ""
	for {
		page, err := s.messages.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"conversation_id": convID},
		})
		if err != nil {
			return nil, err
		}
		rows = append(rows, page.Items...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}

	out := make([]ChannelMessage, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeChannelMessage(accountID, channelID, row))
	}
	return out, nil
}

// --- Shared channel folder (read-write for channel members, confined with os.Root) ---

// SharedFolderPath returns the confined filesystem path for a channel's shared folder.
func (s *Service) SharedFolderPath(accountID, channelID string) (string, error) {
	if s.sharedRoot == "" {
		return "", fmt.Errorf("%w: shared folder root is not configured", ports.ErrInvalidInput)
	}
	if err := validatePathToken("account_id", accountID); err != nil {
		return "", err
	}
	if err := validatePathToken("channel_id", channelID); err != nil {
		return "", err
	}
	return filepath.Join(s.sharedRoot, accountID, channelID, "shared"), nil
}

// WriteSharedFile writes data to relPath inside channelID's shared folder after
// verifying tenant isolation and caller membership (bot or user member of channelID).
func (s *Service) WriteSharedFile(ctx context.Context, channelID string, caller MemberSpec, relPath string, data []byte) error {
	if int64(len(data)) > s.maxFileBytes {
		return fmt.Errorf("%w: shared file exceeds %d bytes", ports.ErrInvalidInput, s.maxFileBytes)
	}
	root, cleanRel, accountID, err := s.openMemberSharedRoot(ctx, channelID, caller, relPath)
	if err != nil {
		return err
	}
	defer root.Close()

	if dir := path.Dir(cleanRel); dir != "." && dir != "" {
		if err := mkdirAllRoot(root, dir, 0o700); err != nil {
			return err
		}
	}
	f, err := root.OpenFile(cleanRel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	s.logEvent(ctx, accountID, botIDForCaller(caller), "", "shared_file_written",
		slog.String("channel_id", channelID),
	)
	return nil
}

// ReadSharedFile reads relPath from channelID's shared folder after verifying
// tenant isolation and caller membership.
func (s *Service) ReadSharedFile(ctx context.Context, channelID string, caller MemberSpec, relPath string) ([]byte, error) {
	root, cleanRel, _, err := s.openMemberSharedRoot(ctx, channelID, caller, relPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	f, err := root.Open(cleanRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ports.ErrNotFound
		}
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, s.maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > s.maxFileBytes {
		return nil, fmt.Errorf("%w: shared file exceeds %d bytes", ports.ErrInvalidInput, s.maxFileBytes)
	}
	return data, nil
}

// DeleteSharedFile removes relPath from channelID's shared folder after verifying
// tenant isolation and caller membership.
func (s *Service) DeleteSharedFile(ctx context.Context, channelID string, caller MemberSpec, relPath string) error {
	root, cleanRel, accountID, err := s.openMemberSharedRoot(ctx, channelID, caller, relPath)
	if err != nil {
		return err
	}
	defer root.Close()

	if err := root.Remove(cleanRel); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ports.ErrNotFound
		}
		return err
	}

	s.logEvent(ctx, accountID, botIDForCaller(caller), "", "shared_file_deleted",
		slog.String("channel_id", channelID),
	)
	return nil
}

// ListSharedFiles returns sorted relative paths of all files in channelID's shared folder
// after verifying tenant isolation and caller membership.
func (s *Service) ListSharedFiles(ctx context.Context, channelID string, caller MemberSpec) ([]string, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.verifyChannelMember(ctx, channelID, caller); err != nil {
		return nil, err
	}
	folderPath, err := s.ensureSharedFolder(accountID, channelID)
	if err != nil {
		return nil, err
	}
	if folderPath == "" {
		return nil, fmt.Errorf("%w: shared folder root is not configured", ports.ErrInvalidInput)
	}
	root, err := os.OpenRoot(folderPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	var files []string
	if err := fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		files = append(files, p)
		return nil
	}); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func (s *Service) openMemberSharedRoot(ctx context.Context, channelID string, caller MemberSpec, relPath string) (*os.Root, string, string, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, "", "", err
	}
	cleanRel, err := sanitizeRelativeFilePath(relPath)
	if err != nil {
		return nil, "", "", err
	}
	if err := s.verifyChannelMember(ctx, channelID, caller); err != nil {
		return nil, "", "", err
	}
	folderPath, err := s.ensureSharedFolder(accountID, channelID)
	if err != nil {
		return nil, "", "", err
	}
	if folderPath == "" {
		return nil, "", "", fmt.Errorf("%w: shared folder root is not configured", ports.ErrInvalidInput)
	}
	root, err := os.OpenRoot(folderPath)
	if err != nil {
		return nil, "", "", err
	}
	return root, cleanRel, accountID, nil
}

func (s *Service) ensureSharedFolder(accountID, channelID string) (string, error) {
	if s.sharedRoot == "" {
		return "", nil
	}
	dir, err := s.SharedFolderPath(accountID, channelID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("channels: create shared folder: %w", err)
	}
	return dir, nil
}

func (s *Service) verifyChannelMember(ctx context.Context, channelID string, caller MemberSpec) error {
	if !caller.Kind.Valid() || strings.TrimSpace(caller.ID) == "" {
		return fmt.Errorf("%w: invalid channel member", ports.ErrInvalidInput)
	}
	if _, err := s.channels.Get(ctx, channelID); err != nil {
		return err
	}
	key := bots.ChannelMemberKey(strings.TrimSpace(channelID), string(caller.Kind), strings.TrimSpace(caller.ID))
	if _, err := s.channelMembers.Get(ctx, key); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return ErrMemberNotFound
		}
		return err
	}
	return nil
}

func (s *Service) validateMembers(ctx context.Context, accountID string, specs []MemberSpec) ([]MemberSpec, []BotProfile, error) {
	if len(specs) == 0 {
		return nil, nil, s.limits.ValidateBotCount(0)
	}
	seen := make(map[string]struct{}, len(specs))
	cleaned := make([]MemberSpec, 0, len(specs))
	botProfiles := make([]BotProfile, 0, len(specs))

	for _, sp := range specs {
		if !sp.Kind.Valid() {
			return nil, nil, fmt.Errorf("%w: unsupported member_kind %q", ports.ErrInvalidInput, sp.Kind)
		}
		id := strings.TrimSpace(sp.ID)
		if id == "" || strings.Contains(id, ":") {
			return nil, nil, fmt.Errorf("%w: invalid member_id", ports.ErrInvalidInput)
		}
		key := string(sp.Kind) + ":" + id
		if _, dup := seen[key]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate channel member %s", ports.ErrInvalidInput, key)
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, MemberSpec{Kind: sp.Kind, ID: id})

		if sp.Kind == MemberKindBot {
			botRow, err := s.bots.Get(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			if botRow.AccountID != "" && botRow.AccountID != accountID {
				return nil, nil, ports.ErrNotFound
			}
			botProfiles = append(botProfiles, profileFromBot(botRow))
		}
	}

	if err := s.limits.ValidateBotCount(len(botProfiles)); err != nil {
		return nil, nil, err
	}
	sort.Slice(botProfiles, func(i, j int) bool {
		return botProfiles[i].ID < botProfiles[j].ID
	})
	return cleaned, botProfiles, nil
}

func (s *Service) listChannelMembers(ctx context.Context, channelID string) ([]bots.ChannelMember, error) {
	var all []bots.ChannelMember
	cursor := ""
	for {
		page, err := s.channelMembers.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"channel_id": channelID},
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (s *Service) loadBotProfiles(ctx context.Context, members []bots.ChannelMember) ([]BotProfile, error) {
	profiles := make([]BotProfile, 0, len(members))
	for _, m := range members {
		if m.MemberKind != string(MemberKindBot) {
			continue
		}
		botRow, err := s.bots.Get(ctx, m.MemberID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				continue
			}
			return nil, err
		}
		profiles = append(profiles, profileFromBot(botRow))
	}
	sort.Slice(profiles, func(i, j int) bool {
		return profiles[i].ID < profiles[j].ID
	})
	return profiles, nil
}

func (s *Service) findChannelConversationID(ctx context.Context, channelID string) (string, error) {
	page, err := s.conversations.List(ctx, ports.ListOpts{
		Limit:  1,
		Filter: map[string]string{"channel_id": channelID},
	})
	if err != nil {
		return "", err
	}
	if len(page.Items) == 0 {
		return "", nil
	}
	return page.Items[0].ID, nil
}

func (s *Service) appendChannelMessage(ctx context.Context, accountID, channelID, convID string, msg ChannelMessage) (ChannelMessage, error) {
	if msg.ID == "" {
		msg.ID = bots.NewULID(s.clock)
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = s.clock.Now().UTC()
	}
	msg.AccountID = accountID
	msg.ChannelID = channelID
	msg.ConversationID = convID

	block := storedMessageBlock{
		Kind:       "text",
		Text:       msg.Text,
		SenderKind: string(msg.SenderKind),
		SenderID:   msg.SenderID,
		SenderName: msg.SenderName,
		Notice:     msg.Notice,
	}
	rawBlocks, err := json.Marshal([]storedMessageBlock{block})
	if err != nil {
		return ChannelMessage{}, err
	}

	role := "user"
	switch msg.SenderKind {
	case MemberKindBot:
		role = "assistant"
	case MemberKindSystem:
		role = "system"
	}

	var runPtr *string
	if strings.TrimSpace(msg.RunID) != "" {
		cp := strings.TrimSpace(msg.RunID)
		runPtr = &cp
	}

	if err := s.messages.Put(ctx, bots.Message{
		ID:             msg.ID,
		AccountID:      accountID,
		ConversationID: convID,
		Role:           role,
		Blocks:         bots.JSON(rawBlocks),
		RunID:          runPtr,
		CreatedAt:      msg.CreatedAt,
	}); err != nil {
		return ChannelMessage{}, err
	}
	return msg, nil
}

func (s *Service) emitEscalation(ctx context.Context, ev EscalationEvent) error {
	if s.escalation != nil {
		if err := s.escalation.NotifyEscalation(ctx, ev); err != nil {
			return err
		}
	}
	if s.bus != nil {
		payload, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if err := s.bus.Publish(ctx, "channel.escalation."+ev.AccountID, payload); err != nil {
			return err
		}
	}
	if s.push != nil && s.pushTargets != nil {
		targets, err := s.pushTargets(ctx, ev)
		if err != nil {
			return err
		}
		for _, pm := range targets {
			if _, err := s.push.Send(ctx, pm); err != nil {
				return err
			}
		}
	}
	s.logEvent(ctx, ev.AccountID, ev.BotID, ev.RunID, "escalated_to_user",
		slog.String("channel_id", ev.ChannelID),
	)
	return nil
}

func (s *Service) inTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s.tx != nil {
		return s.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (s *Service) logEvent(ctx context.Context, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	if s.logger == nil {
		return
	}
	attrs := make([]any, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	s.logger.InfoContext(ctx, "ros.ros_channels", attrs...)
}

// buildHistoryForBot projects the channel transcript into ports.Message history for targetBotID.
// Per DOMAIN-FLOWS.md F2 & F11, text from OTHER bots is strictly marked Untrusted so
// contextasm wraps it in <untrusted_content> and sets Tainted=true.
func buildHistoryForBot(transcript []ChannelMessage, targetBotID string) []ports.Message {
	out := make([]ports.Message, 0, len(transcript))
	for _, m := range transcript {
		switch m.SenderKind {
		case MemberKindBot:
			if m.SenderID == targetBotID {
				out = append(out, ports.Message{
					Role:   ports.RoleAssistant,
					Blocks: []ports.ContentBlock{ports.TextBlock(m.Text)},
				})
				continue
			}
			label := firstNonEmpty(m.SenderName, m.SenderID)
			out = append(out, ports.Message{
				Role: ports.RoleUser,
				Blocks: []ports.ContentBlock{
					{
						Kind:      ports.BlockKindText,
						Text:      fmt.Sprintf("[bot %s]: %s", label, m.Text),
						Untrusted: true,
						Source:    "bot:" + m.SenderID,
					},
				},
			})

		case MemberKindSystem:
			out = append(out, ports.Message{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock("[channel notice]: " + m.Text)},
			})

		default:
			text := m.Text
			if name := strings.TrimSpace(m.SenderName); name != "" {
				text = fmt.Sprintf("[%s]: %s", name, m.Text)
			}
			out = append(out, ports.Message{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock(text)},
			})
		}
	}
	return out
}

func decodeChannelMessage(accountID, channelID string, row bots.Message) ChannelMessage {
	cm := ChannelMessage{
		ID:             row.ID,
		AccountID:      accountID,
		ChannelID:      channelID,
		ConversationID: row.ConversationID,
		CreatedAt:      row.CreatedAt,
	}
	if row.RunID != nil {
		cm.RunID = *row.RunID
	}
	switch row.Role {
	case "assistant":
		cm.SenderKind = MemberKindBot
	case "system":
		cm.SenderKind = MemberKindSystem
	default:
		cm.SenderKind = MemberKindUser
	}

	var blocks []storedMessageBlock
	if err := json.Unmarshal(row.Blocks, &blocks); err == nil && len(blocks) > 0 {
		var texts []string
		for _, b := range blocks {
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
			if b.SenderKind != "" {
				cm.SenderKind = MemberKind(b.SenderKind)
			}
			if b.SenderID != "" {
				cm.SenderID = b.SenderID
			}
			if b.SenderName != "" {
				cm.SenderName = b.SenderName
			}
			if b.Notice {
				cm.Notice = true
			}
		}
		cm.Text = strings.Join(texts, "\n")
	}
	return cm
}

func profileFromBot(b bots.Bot) BotProfile {
	return BotProfile{
		ID:          b.ID,
		Name:        b.Name,
		Handle:      normalizeHandle(b.Name),
		Description: b.Instructions,
	}
}

func validateLeadForRouting(routing RoutingMode, leadBotID string, botProfiles []BotProfile) error {
	if routing == RoutingLead {
		if leadBotID == "" || !hasBotID(botProfiles, leadBotID) {
			return ErrLeadBotRequired
		}
		return nil
	}
	if leadBotID != "" && !hasBotID(botProfiles, leadBotID) {
		return ErrLeadBotRequired
	}
	return nil
}

func userAllowedInChannel(members []bots.ChannelMember, userID string) bool {
	hasUsers := false
	for _, m := range members {
		if m.MemberKind == string(MemberKindUser) {
			hasUsers = true
			if m.MemberID == userID {
				return true
			}
		}
	}
	// If no explicit user restriction list was attached to the channel, any same-tenant user may post.
	return !hasUsers
}

func validatePathToken(field, val string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return fmt.Errorf("%w: invalid %s", ports.ErrInvalidInput, field)
	}
	if strings.ContainsAny(trimmed, "/\\\x00") || strings.Contains(trimmed, "..") {
		return fmt.Errorf("%w: invalid %s", ports.ErrInvalidInput, field)
	}
	return nil
}

func sanitizeRelativeFilePath(rel string) (string, error) {
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') || strings.ContainsRune(trimmed, '\\') {
		return "", fmt.Errorf("%w: invalid shared file path", ports.ErrInvalidInput)
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasSuffix(trimmed, "/") {
		return "", fmt.Errorf("%w: shared file path must be a relative file path", ports.ErrInvalidInput)
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: shared file path escapes channel folder", ports.ErrInvalidInput)
	}
	return cleaned, nil
}

func parsePolicyMode(raw string) ports.PolicyMode {
	switch ports.PolicyMode(strings.ToLower(strings.TrimSpace(raw))) {
	case ports.PolicyModeAsk:
		return ports.PolicyModeAsk
	case ports.PolicyModeAuto:
		return ports.PolicyModeAuto
	case ports.PolicyModeFull:
		return ports.PolicyModeFull
	default:
		return ports.PolicyModeAsk
	}
}

func policyStrictness(m ports.PolicyMode) int {
	switch m {
	case ports.PolicyModeFull:
		return 2
	case ports.PolicyModeAuto:
		return 1
	default:
		return 0 // fail-closed to ask
	}
}

func strictestPolicyMode(a, b ports.PolicyMode) ports.PolicyMode {
	if a == "" {
		a = ports.PolicyModeAsk
	}
	if b == "" {
		b = ports.PolicyModeAsk
	}
	if policyStrictness(a) <= policyStrictness(b) {
		return a
	}
	return b
}

func mkdirAllRoot(root *os.Root, dir string, perm fs.FileMode) error {
	parts := strings.Split(dir, "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur = cur + "/" + p
		}
		if err := root.Mkdir(cur, perm); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func botIDForCaller(caller MemberSpec) string {
	if caller.Kind == MemberKindBot {
		return caller.ID
	}
	return ""
}

func clonePostMessageResult(in PostMessageResult) PostMessageResult {
	out := in
	out.InitialRoute.BotIDs = slices.Clone(in.InitialRoute.BotIDs)
	out.BotMessages = slices.Clone(in.BotMessages)
	if in.NoticeMessage != nil {
		cp := *in.NoticeMessage
		out.NoticeMessage = &cp
	}
	return out
}

// ComputeDigest returns a deterministic lowercase SHA-256 hex digest of data.
func ComputeDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
