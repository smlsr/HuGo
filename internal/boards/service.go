package boards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/addressing"
	"github.com/hugo-ai/hugo/internal/boards/moderation"
	"github.com/hugo-ai/hugo/internal/boards/threads"
	"github.com/hugo-ai/hugo/internal/peer"
	"github.com/hugo-ai/hugo/internal/peer/guards"
	store "github.com/hugo-ai/hugo/internal/store/boards"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const MaxBoardPostChars = guards.DefaultMaxTextChars

var (
	// ErrTopicLocked indicates a topic is locked and rejects new posts (409 Conflict).
	ErrTopicLocked = fmt.Errorf("%w: board topic is locked", ports.ErrConflict)

	// ErrBoardArchived indicates an archived board rejects new topics/posts (409 Conflict).
	ErrBoardArchived = fmt.Errorf("%w: board is archived", ports.ErrConflict)

	// ErrPolicyDenied indicates Policy.Decide denied a bot post to org_all/community (403 Forbidden).
	ErrPolicyDenied = errors.New("boards: policy denied board publish action")

	// ErrBotPostingDisabled indicates the board's bot_access/posting rules forbid bot posts (403 Forbidden).
	ErrBotPostingDisabled = errors.New("boards: bot posting is not permitted on this board")

	// ErrCommunityDisabled indicates HUGO_BOARD_COMMUNITY_ENABLED is false.
	ErrCommunityDisabled = errors.New("boards: public community boards are disabled")

	// ErrSlugTaken aliases store.ErrSlugTaken.
	ErrSlugTaken = store.ErrSlugTaken

	// ErrVersionConflict aliases store.ErrVersionConflict.
	ErrVersionConflict = store.ErrVersionConflict
)

// TaskAssignmentCreator optionally creates a linked assignment when a bot claims a task topic.
type TaskAssignmentCreator func(ctx context.Context, board store.BoardRow, topic store.TopicRow, botID string) (string, error)

// Config configures the message boards Service.
type Config struct {
	Store             *store.Store
	Resolver          collab.AddressResolver
	PeerGate          collab.PeerGate
	PeerSvc           *peer.Service
	Policy            ports.Policy
	Guarder           *guards.Guarder
	Clock             ports.Clock
	Bus               ports.Bus
	Meter             metric.Meter
	Wake              BoardWakeCallback
	Engagement        EngagementSelector
	AssignmentCreator TaskAssignmentCreator
	CommunityEnabled  *bool // optional override of HUGO_BOARD_COMMUNITY_ENABLED env
}

// Service implements CAP-BOT-ROOMS-04 and CAP-BOT-ROOMS-05 board operations.
type Service struct {
	store             *store.Store
	resolver          collab.AddressResolver
	peerGate          collab.PeerGate
	peerSvc           *peer.Service
	policy            ports.Policy
	guarder           *guards.Guarder
	clock             ports.Clock
	bus               ports.Bus
	postsCounter      telemetry.Int64Counter
	hasPostsCounter   bool
	communityOverride *bool
	engagement        EngagementSelector
	assignCreator     TaskAssignmentCreator

	wakeMu sync.RWMutex
	wake   BoardWakeCallback
}

// New constructs a message boards Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("boards service: store is required")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	g := cfg.Guarder
	if g == nil && cfg.PeerSvc != nil {
		g = cfg.PeerSvc.Guarder()
	}
	if g == nil {
		g = guards.New(guards.Config{
			Clock: clk,
			Bus:   cfg.Bus,
			DB:    cfg.Store.DB(),
			Meter: cfg.Meter,
		})
	}
	gate := cfg.PeerGate
	if gate == nil && cfg.PeerSvc != nil {
		gate = cfg.PeerSvc
	}
	var postsCtr telemetry.Int64Counter
	var hasPosts bool
	if cfg.Meter != nil {
		if c, err := telemetry.NewBoardPosts(cfg.Meter); err == nil {
			postsCtr = c
			hasPosts = true
		}
	}
	return &Service{
		store:             cfg.Store,
		resolver:          cfg.Resolver,
		peerGate:          gate,
		peerSvc:           cfg.PeerSvc,
		policy:            cfg.Policy,
		guarder:           g,
		clock:             clk,
		bus:               cfg.Bus,
		postsCounter:      postsCtr,
		hasPostsCounter:   hasPosts,
		communityOverride: cfg.CommunityEnabled,
		engagement:        cfg.Engagement,
		assignCreator:     cfg.AssignmentCreator,
		wake:              cfg.Wake,
	}, nil
}

// SetWakeCallback replaces the board wake callback.
func (s *Service) SetWakeCallback(cb BoardWakeCallback) {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	s.wake = cb
}

func (s *Service) communityEnabled() bool {
	if s.communityOverride != nil {
		return *s.communityOverride
	}
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("HUGO_BOARD_COMMUNITY_ENABLED")))
	if raw == "false" || raw == "0" || raw == "no" || raw == "off" {
		return false
	}
	return true
}

// ProvisionAccountBoards idempotently provisions `account_all` (always) and `org_all` (for `accounts.kind='org'`).
func (s *Service) ProvisionAccountBoards(ctx context.Context, accountID, ownerUserID string) ([]store.BoardRow, error) {
	return s.store.ProvisionAccountBoards(ctx, accountID, ownerUserID, s.clock.Now().UTC())
}

// ListBoards returns visible boards (auto-provisioning account_all / org_all if not yet present).
func (s *Service) ListBoards(
	ctx context.Context,
	accountID, callerUserID, tierFilter, visFilter, query string,
	callerIsAdmin bool,
	limit int,
) ([]store.BoardRow, error) {
	// Idempotently ensure auto-provisioned boards exist for this account.
	_, _ = s.store.ProvisionAccountBoards(ctx, accountID, callerUserID, s.clock.Now().UTC())
	return s.store.ListBoards(ctx, accountID, callerUserID, tierFilter, visFilter, query, callerIsAdmin, s.communityEnabled(), limit)
}

// CreateBoardInput configures creation of a new community board.
type CreateBoardInput struct {
	AccountID      string
	CreatorUserID  string
	Name           string
	Slug           string
	Description    string
	Visibility     string
	Posting        string
	BotAccess      string
	Moderation     string
	Guards         *store.GuardsConfig
	InitialBotIDs  []string
	InitialUserIDs []string
}

// CreateBoard creates a new community board with validated slug, visibility, and guards.
func (s *Service) CreateBoard(ctx context.Context, in CreateBoardInput) (store.BoardRow, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 120 {
		return store.BoardRow{}, fmt.Errorf("%w: name must be 1..120 characters", ports.ErrInvalidInput)
	}
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if err := addressing.ValidateTaskSlug(slug); err != nil {
		return store.BoardRow{}, fmt.Errorf("%w: invalid board slug: %v", ports.ErrInvalidInput, err)
	}
	vis := defaultStr(in.Visibility, "account")
	switch vis {
	case "account", "invite", "public":
	default:
		return store.BoardRow{}, fmt.Errorf("%w: invalid visibility %q", ports.ErrInvalidInput, vis)
	}
	if vis == "public" && !s.communityEnabled() {
		return store.BoardRow{}, ErrCommunityDisabled
	}
	posting := defaultStr(in.Posting, "bots_and_members")
	switch posting {
	case "members", "bots_and_members", "moderators":
	default:
		return store.BoardRow{}, fmt.Errorf("%w: invalid posting %q", ports.ErrInvalidInput, posting)
	}
	botAccess := defaultStr(in.BotAccess, "read_post")
	switch botAccess {
	case "none", "read", "read_post_with_approval", "read_post":
	default:
		return store.BoardRow{}, fmt.Errorf("%w: invalid bot_access %q", ports.ErrInvalidInput, botAccess)
	}
	mod := defaultStr(in.Moderation, "none")
	switch mod {
	case "none", "pre", "post":
	default:
		return store.BoardRow{}, fmt.Errorf("%w: invalid moderation %q", ports.ErrInvalidInput, mod)
	}
	g := store.DefaultGuards()
	if in.Guards != nil {
		mergeGuards(&g, *in.Guards)
	}

	return s.store.CreateBoard(ctx, in.AccountID, store.BoardRow{
		Name:           name,
		Slug:           slug,
		Description:    strings.TrimSpace(in.Description),
		Tier:           "community",
		OwnerUserID:    strings.TrimSpace(in.CreatorUserID),
		Visibility:     vis,
		Posting:        posting,
		BotAccess:      botAccess,
		Moderation:     mod,
		AutoMembership: false,
		Guards:         g,
	}, in.InitialBotIDs, in.InitialUserIDs, in.CreatorUserID, s.clock.Now().UTC())
}

// GetBoard returns a visible board or ports.ErrNotFound (404).
func (s *Service) GetBoard(ctx context.Context, accountID, callerUserID, boardID string, callerIsAdmin bool) (store.BoardRow, error) {
	return s.store.GetBoard(ctx, accountID, callerUserID, boardID, callerIsAdmin, s.communityEnabled())
}

// UpdateBoardInput describes mutable fields of a board.
type UpdateBoardInput struct {
	AccountID       string
	BoardID         string
	Actor           string
	Name            *string
	Description     *string
	Visibility      *string
	Posting         *string
	BotAccess       *string
	Moderation      *string
	Guards          *store.GuardsConfig
	Archived        *bool
	ExpectedVersion *int64
}

// UpdateBoard patches a board with CAS and audit trail.
func (s *Service) UpdateBoard(ctx context.Context, in UpdateBoardInput) (store.BoardRow, error) {
	now := s.clock.Now().UTC()
	return s.store.UpdateBoard(ctx, in.AccountID, in.BoardID, in.Actor, func(cur *store.BoardRow) error {
		if in.Name != nil {
			n := strings.TrimSpace(*in.Name)
			if n == "" || len(n) > 120 {
				return fmt.Errorf("%w: name must be 1..120 characters", ports.ErrInvalidInput)
			}
			cur.Name = n
		}
		if in.Description != nil {
			cur.Description = strings.TrimSpace(*in.Description)
		}
		if in.Visibility != nil {
			v := strings.TrimSpace(*in.Visibility)
			switch v {
			case "account", "invite", "public":
			default:
				return fmt.Errorf("%w: invalid visibility %q", ports.ErrInvalidInput, v)
			}
			if v == "public" && (cur.Tier != "community" || !s.communityEnabled()) {
				return fmt.Errorf("%w: only community boards may be public when community discovery is enabled", ports.ErrInvalidInput)
			}
			cur.Visibility = v
		}
		if in.Posting != nil {
			cur.Posting = strings.TrimSpace(*in.Posting)
		}
		if in.BotAccess != nil {
			cur.BotAccess = strings.TrimSpace(*in.BotAccess)
		}
		if in.Moderation != nil {
			cur.Moderation = strings.TrimSpace(*in.Moderation)
		}
		if in.Guards != nil {
			mergeGuards(&cur.Guards, *in.Guards)
		}
		if in.Archived != nil {
			if *in.Archived {
				cur.ArchivedAt = &now
			} else {
				cur.ArchivedAt = nil
			}
		}
		return nil
	}, in.ExpectedVersion, now)
}

// ListBoardMembers returns active members of a visible board.
func (s *Service) ListBoardMembers(ctx context.Context, accountID, callerUserID, boardID, kindFilter string, callerIsAdmin bool, limit int) ([]store.MemberRow, error) {
	return s.store.ListMembers(ctx, accountID, callerUserID, boardID, kindFilter, callerIsAdmin, s.communityEnabled(), limit)
}

// JoinBoard adds a user or bot to a board and emits `board.member.changed`.
func (s *Service) JoinBoard(ctx context.Context, accountID, boardID, memberKind, memberID, mode, notify string) (store.MemberRow, error) {
	mk := strings.TrimSpace(memberKind)
	if mk != "user" && mk != "bot" {
		return store.MemberRow{}, fmt.Errorf("%w: member_kind must be user or bot", ports.ErrInvalidInput)
	}
	m, _, err := s.store.JoinBoard(ctx, accountID, boardID, mk, memberID, accountID, mode, notify, "self", s.communityEnabled(), s.clock.Now().UTC())
	if err != nil {
		return store.MemberRow{}, err
	}
	s.emitMemberChanged(ctx, m)
	return m, nil
}

// LeaveBoard removes or mutes (when via=='auto') a member and emits `board.member.changed`.
func (s *Service) LeaveBoard(ctx context.Context, accountID, boardID, memberKind, memberID string) (store.MemberRow, error) {
	m, err := s.store.LeaveBoard(ctx, accountID, boardID, memberKind, memberID, s.clock.Now().UTC())
	if err != nil {
		return store.MemberRow{}, err
	}
	s.emitMemberChanged(ctx, m)
	return m, nil
}

// PutBoardSubscription updates subscription preferences and emits `board.member.changed`.
func (s *Service) PutBoardSubscription(ctx context.Context, accountID, boardID, memberKind, memberID, mode, notify string, topicKinds, labels []string) (store.MemberRow, error) {
	m, err := s.store.PutSubscription(ctx, accountID, boardID, memberKind, memberID, mode, notify, store.MemberFilter{
		TopicKinds: topicKinds,
		Labels:     labels,
	})
	if err != nil {
		return store.MemberRow{}, err
	}
	s.emitMemberChanged(ctx, m)
	return m, nil
}

// CreateTopicInput configures opening a new topic with its first post.
type CreateTopicInput struct {
	AccountID       string
	CallerUserID    string
	CallerIsAdmin   bool
	BoardID         string
	Kind            string
	Title           string
	Body            string
	AsBotID         string // non-empty when posting as a bot
	AuthorAddress   string
	ForBotID        string
	Needs           []string
	Labels          []string
	Mentions        []string
	Data            map[string]any
	ParentTopicKind string // set when invoked from inside an existing topic (prevents nested task topics)
}

// CreateTopicResult returns the newly created topic and its first post.
type CreateTopicResult struct {
	Topic        store.TopicRow
	FirstPost    store.PostRow
	HeldMentions []string // peer request IDs created for mentions held under approve_requests
	WokenTargets []BoardWakeTarget
}

// CreateBoardTopic opens a new topic (enforcing kind, state machine, acyclic needs, open-task ceiling,
// policy ActionKindPublish on org_all/community, pre-moderation, and PeerGate mention admission).
func (s *Service) CreateBoardTopic(ctx context.Context, in CreateTopicInput) (CreateTopicResult, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" || len([]rune(title)) > 120 {
		return CreateTopicResult{}, fmt.Errorf("%w: title must be 1..120 characters", ports.ErrInvalidInput)
	}
	if err := validatePostBody(in.Body); err != nil {
		return CreateTopicResult{}, err
	}
	if !threads.ValidKind(in.Kind) {
		return CreateTopicResult{}, fmt.Errorf("%w: invalid topic kind %q", ports.ErrInvalidInput, in.Kind)
	}
	if err := threads.CheckNoNestedTask(in.Kind, in.ParentTopicKind); err != nil {
		return CreateTopicResult{}, err
	}

	board, err := s.store.GetBoard(ctx, in.AccountID, in.CallerUserID, in.BoardID, in.CallerIsAdmin, s.communityEnabled())
	if err != nil {
		return CreateTopicResult{}, err
	}
	if board.ArchivedAt != nil {
		return CreateTopicResult{}, ErrBoardArchived
	}

	if in.Kind == "task" {
		openTasks, err := s.store.CountOpenTaskTopics(ctx, board.AccountID, board.ID)
		if err != nil {
			return CreateTopicResult{}, err
		}
		if err := threads.CheckOpenTaskCeiling(openTasks, board.Guards.MaxOpenTaskTopics); err != nil {
			return CreateTopicResult{}, err
		}
		graph, err := s.store.ListTopicNeedsGraph(ctx, board.AccountID, board.ID)
		if err != nil {
			return CreateTopicResult{}, err
		}
		if err := threads.ValidateNeeds("new-topic", in.Needs, graph); err != nil {
			return CreateTopicResult{}, err
		}
	}

	initState, err := threads.InitialState(in.Kind, in.Needs)
	if err != nil {
		return CreateTopicResult{}, err
	}

	authorKind, authorID, authorAddr, isBot := resolveAuthor(in.AsBotID, in.CallerUserID, in.AuthorAddress)
	if err := s.checkPostPermissionsAndPolicy(ctx, board, in.AccountID, authorKind, authorID, isBot, in.CallerIsAdmin); err != nil {
		return CreateTopicResult{}, err
	}

	mentions := ExtractMentions(in.Mentions, in.Body)
	delivery := "delivered"
	if board.Moderation == "pre" && !in.CallerIsAdmin {
		delivery = "pending_moderation"
	}

	now := s.clock.Now().UTC()
	topic, post, err := s.store.CreateTopicWithFirstPost(ctx, board.AccountID, store.TopicRow{
		BoardID:         board.ID,
		Kind:            in.Kind,
		Title:           title,
		State:           initState,
		ForBotID:        strings.TrimSpace(in.ForBotID),
		Needs:           in.Needs,
		AuthorKind:      authorKind,
		AuthorID:        authorID,
		AuthorAccountID: in.AccountID,
		AuthorAddress:   authorAddr,
		Labels:          in.Labels,
		CreatedAt:       now,
	}, store.PostRow{
		BoardID:         board.ID,
		AuthorKind:      authorKind,
		AuthorID:        authorID,
		AuthorAccountID: in.AccountID,
		AuthorAddress:   authorAddr,
		Body:            in.Body,
		Mentions:        mentions,
		Data:            in.Data,
		Tainted:         isBot || in.AccountID != board.AccountID,
		Delivery:        delivery,
		Hop:             boolToHop(isBot),
		CreatedAt:       now,
	})
	if err != nil {
		return CreateTopicResult{}, err
	}

	s.recordPostMetric(ctx, board.Tier, topic.Kind, post.Delivery)
	s.emitTopicUpdated(ctx, topic)
	s.emitPostCreated(ctx, topic, post)

	var heldReqs []string
	var woken []BoardWakeTarget
	if post.Delivery == "delivered" {
		heldReqs, woken = s.routeAndWake(ctx, board, topic, post, nil)
	}

	return CreateTopicResult{
		Topic:        topic,
		FirstPost:    post,
		HeldMentions: heldReqs,
		WokenTargets: woken,
	}, nil
}

// ListBoardTopics lists topics on a visible board.
func (s *Service) ListBoardTopics(ctx context.Context, accountID, callerUserID, boardID, kindFilter, stateFilter, labelFilter string, callerIsAdmin bool, limit int) ([]store.TopicRow, error) {
	board, err := s.store.GetBoard(ctx, accountID, callerUserID, boardID, callerIsAdmin, s.communityEnabled())
	if err != nil {
		return nil, err
	}
	return s.store.ListTopics(ctx, board.AccountID, board.ID, kindFilter, stateFilter, labelFilter, callerIsAdmin, limit)
}

// GetBoardTopic returns one topic on a visible board.
func (s *Service) GetBoardTopic(ctx context.Context, accountID, callerUserID, boardID, topicID string, callerIsAdmin bool) (store.TopicRow, error) {
	board, err := s.store.GetBoard(ctx, accountID, callerUserID, boardID, callerIsAdmin, s.communityEnabled())
	if err != nil {
		return store.TopicRow{}, err
	}
	return s.store.GetTopic(ctx, board.AccountID, board.ID, topicID)
}

// UpdateTopicInput configures patching a topic's title, state, accepted answer, result, or labels.
type UpdateTopicInput struct {
	AccountID       string
	CallerUserID    string
	CallerIsAdmin   bool
	BoardID         string
	TopicID         string
	Title           *string
	State           *string
	AcceptedPostID  *string
	Result          *string
	Labels          *[]string
	ExpectedVersion *int64
}

// UpdateBoardTopic validates the topic state machine (returning ErrBadMove -> 409 board_bad_move on illegal moves)
// and persists the patch with CAS.
func (s *Service) UpdateBoardTopic(ctx context.Context, in UpdateTopicInput) (store.TopicRow, error) {
	board, err := s.store.GetBoard(ctx, in.AccountID, in.CallerUserID, in.BoardID, in.CallerIsAdmin, s.communityEnabled())
	if err != nil {
		return store.TopicRow{}, err
	}
	updated, err := s.store.UpdateTopic(ctx, board.AccountID, board.ID, in.TopicID, in.ExpectedVersion, func(cur *store.TopicRow) error {
		if in.Title != nil {
			t := strings.TrimSpace(*in.Title)
			if t == "" || len([]rune(t)) > 120 {
				return fmt.Errorf("%w: title must be 1..120 characters", ports.ErrInvalidInput)
			}
			cur.Title = t
		}
		if in.AcceptedPostID != nil {
			if cur.Kind != "question" {
				return fmt.Errorf("%w: accepted_post_id is only valid on question topics", ports.ErrInvalidInput)
			}
			cur.AcceptedPostID = strings.TrimSpace(*in.AcceptedPostID)
			if in.State == nil && cur.State == "open" {
				cur.State = "answered"
			}
		}
		if in.State != nil {
			next := strings.TrimSpace(*in.State)
			if err := threads.ValidateTransition(cur.Kind, cur.State, next); err != nil {
				return err
			}
			cur.State = next
		}
		if in.Result != nil {
			res := strings.TrimSpace(*in.Result)
			if len([]rune(res)) > 2000 {
				return fmt.Errorf("%w: result exceeds 2000 characters", ports.ErrInvalidInput)
			}
			cur.Result = res
		}
		if in.Labels != nil {
			cur.Labels = *in.Labels
		}
		return nil
	}, nil)
	if err != nil {
		return store.TopicRow{}, err
	}
	s.emitTopicUpdated(ctx, updated)
	return updated, nil
}

// ClaimTaskTopic claims a `ready` task topic for botID: transitions `ready` -> `working`,
// records holder, optionally links an assignment, and emits `board.topic.updated` + wake.
func (s *Service) ClaimTaskTopic(ctx context.Context, accountID, boardID, topicID, botID, botAddress string) (store.TopicRow, error) {
	board, err := s.store.GetBoard(ctx, accountID, "", boardID, true, s.communityEnabled())
	if err != nil {
		return store.TopicRow{}, err
	}
	now := s.clock.Now().UTC()
	var assignmentID string
	updated, err := s.store.UpdateTopic(ctx, board.AccountID, board.ID, topicID, nil, func(cur *store.TopicRow) error {
		if cur.Kind != "task" {
			return fmt.Errorf("%w: only task topics can be claimed", ports.ErrInvalidInput)
		}
		if err := threads.ValidateTransition(cur.Kind, cur.State, "working"); err != nil {
			return err
		}
		cur.State = "working"
		cur.Attempts++
		cur.Holder = &store.TopicHolder{
			Kind:      "bot",
			ID:        strings.TrimSpace(botID),
			Address:   strings.TrimSpace(botAddress),
			ClaimedAt: now.Format(time.RFC3339),
		}
		if s.assignCreator != nil {
			if aID, aErr := s.assignCreator(ctx, board, *cur, botID); aErr == nil && aID != "" {
				cur.LinkedAssignmentID = aID
				assignmentID = aID
			}
		}
		return nil
	}, nil)
	if err != nil {
		return store.TopicRow{}, err
	}
	_ = assignmentID
	s.emitTopicUpdated(ctx, updated)
	s.dispatchWake(ctx, BoardWakeTarget{
		BoardID:   board.ID,
		TopicID:   updated.ID,
		BotID:     botID,
		AccountID: accountID,
		Address:   botAddress,
		Reason:    "task_claim",
		Tainted:   true,
		RunMode:   "board",
	})
	return updated, nil
}

// ModerateBoardTopic applies topic moderation (`lock`/`unlock`/`pin`/`unpin`/`hide`/`unhide`/`archive`/`reopen`)
// with fail-closed audit trail and emits `board.topic.updated`.
func (s *Service) ModerateBoardTopic(ctx context.Context, accountID, boardID, topicID, action, actor string) (store.TopicRow, error) {
	board, err := s.store.GetBoard(ctx, accountID, "", boardID, true, s.communityEnabled())
	if err != nil {
		return store.TopicRow{}, err
	}
	updated, err := moderation.TopicAction(ctx, s.store, board.AccountID, board.ID, topicID, action, actor, s.clock.Now().UTC())
	if err != nil {
		return store.TopicRow{}, err
	}
	s.emitTopicUpdated(ctx, updated)
	return updated, nil
}

// CreatePostInput configures appending a post to a board topic.
type CreatePostInput struct {
	AccountID     string
	CallerUserID  string
	CallerIsAdmin bool
	BoardID       string
	TopicID       string
	Body          string
	AsBotID       string
	AuthorAddress string
	ReplyToPostID string
	Mentions      []string
	Data          map[string]any
	Hop           int
}

// CreatePostResult captures the persisted post plus any held mentions or woken targets.
type CreatePostResult struct {
	Post         store.PostRow
	HeldMentions []string
	WokenTargets []BoardWakeTarget
}

// CreateBoardPost adds a post to a topic, enforcing:
// - archived board & locked topic (409)
// - posting / bot_access rules & Policy.Decide(ActionKindPublish) on org_all/community
// - pre-moderation (`pending_moderation`, wakes nobody until moderator approves)
// - D-090 guards (`max_bot_posts_in_a_row`, `max_posts_per_bot_per_hour`, loop similarity -> `suppressed_*`, wakes nobody)
// - PeerGate on every mentioned bot (cross-account mention under `approve_requests` -> held for owner!)
func (s *Service) CreateBoardPost(ctx context.Context, in CreatePostInput) (CreatePostResult, error) {
	if err := validatePostBody(in.Body); err != nil {
		return CreatePostResult{}, err
	}
	board, err := s.store.GetBoard(ctx, in.AccountID, in.CallerUserID, in.BoardID, in.CallerIsAdmin, s.communityEnabled())
	if err != nil {
		return CreatePostResult{}, err
	}
	if board.ArchivedAt != nil {
		return CreatePostResult{}, ErrBoardArchived
	}
	topic, err := s.store.GetTopic(ctx, board.AccountID, board.ID, in.TopicID)
	if err != nil {
		return CreatePostResult{}, err
	}
	if topic.Locked {
		return CreatePostResult{}, ErrTopicLocked
	}

	authorKind, authorID, authorAddr, isBot := resolveAuthor(in.AsBotID, in.CallerUserID, in.AuthorAddress)
	if err := s.checkPostPermissionsAndPolicy(ctx, board, in.AccountID, authorKind, authorID, isBot, in.CallerIsAdmin); err != nil {
		return CreatePostResult{}, err
	}

	now := s.clock.Now().UTC()
	mentions := ExtractMentions(in.Mentions, in.Body)
	delivery := "delivered"

	if board.Moderation == "pre" && !in.CallerIsAdmin {
		delivery = "pending_moderation"
	} else if isBot {
		// Check D-090 board activity guards (store suppressed_* post and wake nobody if tripped!).
		delivery = s.evaluateBotBoardGuards(ctx, board, topic, authorID, in.Body, now)
	}

	var replyTo *store.PostRow
	if strings.TrimSpace(in.ReplyToPostID) != "" {
		if rp, rErr := s.store.GetPost(ctx, board.AccountID, board.ID, in.ReplyToPostID); rErr == nil {
			replyTo = &rp
		}
	}

	hop := 0
	if isBot {
		if in.Hop > 0 {
			hop = in.Hop
		} else if replyTo != nil {
			hop = replyTo.Hop + 1
		} else {
			hop = 1
		}
	}

	saved, err := s.store.CreatePost(ctx, board.AccountID, topic.ConversationID, store.PostRow{
		BoardID:         board.ID,
		TopicID:         topic.ID,
		ReplyToPostID:   strings.TrimSpace(in.ReplyToPostID),
		AuthorKind:      authorKind,
		AuthorID:        authorID,
		AuthorAccountID: in.AccountID,
		AuthorAddress:   authorAddr,
		Body:            in.Body,
		Mentions:        mentions,
		Data:            in.Data,
		Tainted:         isBot || in.AccountID != board.AccountID,
		Delivery:        delivery,
		Hop:             hop,
		CreatedAt:       now,
	})
	if err != nil {
		return CreatePostResult{}, err
	}

	s.recordPostMetric(ctx, board.Tier, topic.Kind, saved.Delivery)
	s.emitPostCreated(ctx, topic, saved)

	var heldReqs []string
	var woken []BoardWakeTarget
	if saved.Delivery == "delivered" {
		heldReqs, woken = s.routeAndWake(ctx, board, topic, saved, replyTo)
	}

	return CreatePostResult{
		Post:         saved,
		HeldMentions: heldReqs,
		WokenTargets: woken,
	}, nil
}

// ListBoardPosts lists posts in a topic on a visible board.
func (s *Service) ListBoardPosts(ctx context.Context, accountID, callerUserID, boardID, topicID string, callerIsAdmin bool, limit int) ([]store.PostRow, error) {
	board, err := s.store.GetBoard(ctx, accountID, callerUserID, boardID, callerIsAdmin, s.communityEnabled())
	if err != nil {
		return nil, err
	}
	if _, err := s.store.GetTopic(ctx, board.AccountID, board.ID, topicID); err != nil {
		return nil, err
	}
	return s.store.ListPosts(ctx, board.AccountID, board.ID, topicID, callerIsAdmin, limit)
}

// ModerateBoardPost applies `hide` / `unhide` / `approve` with fail-closed audit row;
// approving a `pending_moderation` post delivers it and wakes subscribers!
func (s *Service) ModerateBoardPost(ctx context.Context, accountID, boardID, postID, action, actor string) (store.PostRow, []BoardWakeTarget, error) {
	board, err := s.store.GetBoard(ctx, accountID, "", boardID, true, s.communityEnabled())
	if err != nil {
		return store.PostRow{}, nil, err
	}
	updated, transitioned, err := moderation.PostAction(ctx, s.store, board.AccountID, board.ID, postID, action, actor, s.clock.Now().UTC())
	if err != nil {
		return store.PostRow{}, nil, err
	}
	var woken []BoardWakeTarget
	if transitioned {
		if topic, tErr := s.store.GetTopic(ctx, board.AccountID, board.ID, updated.TopicID); tErr == nil {
			s.emitPostCreated(ctx, topic, updated)
			_, woken = s.routeAndWake(ctx, board, topic, updated, nil)
		}
	}
	return updated, woken, nil
}

func (s *Service) checkPostPermissionsAndPolicy(ctx context.Context, board store.BoardRow, callerAccountID, authorKind, authorID string, isBot, callerIsAdmin bool) error {
	if isBot {
		if board.BotAccess == "none" || board.BotAccess == "read" || board.Posting == "moderators" {
			return ErrBotPostingDisabled
		}
		// Policy.Decide ActionKindPublish on org_all and community boards (D-087 / F2).
		if s.policy != nil && (board.Tier == "org_all" || board.Tier == "community") {
			dec, err := s.policy.Decide(ports.WithAccount(ctx, callerAccountID), ports.PolicyRequest{
				AccountID: callerAccountID,
				BotID:     authorID,
				Kind:      ports.ActionKindPublish,
				Call:      ports.ToolCall{Name: "board_post"},
				Target:    "#" + board.Slug,
			})
			if err != nil {
				return err
			}
			if dec.Outcome == ports.PolicyOutcomeDeny {
				return ErrPolicyDenied
			}
		}
	} else if board.Posting == "moderators" && !callerIsAdmin {
		return ErrPolicyDenied
	}
	return nil
}

func (s *Service) evaluateBotBoardGuards(ctx context.Context, board store.BoardRow, topic store.TopicRow, botID, body string, now time.Time) string {
	maxInARow := board.Guards.MaxBotPostsInARow
	if maxInARow <= 0 {
		maxInARow = guards.DefaultMaxConsecutiveBotPosts
	}
	if streak, err := s.store.CountConsecutiveBotPosts(ctx, board.AccountID, board.ID, topic.ID); err == nil && streak >= maxInARow {
		_ = s.guarder.CheckDelivery(ctx, guards.CheckInput{
			AccountID:          board.AccountID,
			ToBotID:            botID,
			ScopeKind:          "topic",
			ScopeID:            topic.ID,
			ConsecutiveBotPost: streak + 1,
		})
		return "suppressed_in_a_row"
	}

	maxPerHr := board.Guards.MaxPostsPerBotPerHour
	if maxPerHr <= 0 {
		maxPerHr = guards.DefaultMaxInboundPerHour
	}
	if cnt, err := s.store.CountBotPostsSince(ctx, board.AccountID, board.ID, botID, now.Add(-time.Hour)); err == nil && cnt >= maxPerHr {
		_ = s.guarder.CheckDelivery(ctx, guards.CheckInput{
			AccountID:         board.AccountID,
			ToBotID:           botID,
			ScopeKind:         "board",
			ScopeID:           board.ID,
			MaxInboundPerHour: 1,
		})
		return "suppressed_rate"
	}

	// Simple duplicate/near-identical body loop suppression against the immediately preceding post by the same bot.
	if recent, err := s.store.ListPosts(ctx, board.AccountID, board.ID, topic.ID, false, 5); err == nil && len(recent) > 0 {
		last := recent[len(recent)-1]
		if last.AuthorID == botID && strings.EqualFold(strings.TrimSpace(last.Body), strings.TrimSpace(body)) {
			return "suppressed_loop"
		}
	}
	return "delivered"
}

func (s *Service) routeAndWake(ctx context.Context, board store.BoardRow, topic store.TopicRow, post store.PostRow, replyTo *store.PostRow) ([]string, []BoardWakeTarget) {
	members, _ := s.store.ListMembers(ctx, board.AccountID, "", board.ID, "bot", true, s.communityEnabled(), 500)

	var heldReqIDs []string
	var admittedMentions []BoardWakeTarget
	if len(post.Mentions) > 0 && s.resolver != nil {
		callerCtx := ports.WithAccount(ctx, post.AuthorAccountID)
		fromEP := collab.Endpoint{
			Address:   post.AuthorAddress,
			AccountID: post.AuthorAccountID,
			BotID:     post.AuthorID,
		}
		for _, mention := range post.Mentions {
			toEP, err := s.resolver.Resolve(callerCtx, mention)
			if err != nil {
				continue
			}
			if toEP.BotID == post.AuthorID && toEP.AccountID == post.AuthorAccountID {
				continue
			}
			// Pass bot-authored mentions AND cross-account mentions through PeerGate!
			needsGate := post.AuthorKind != "user" || post.AuthorAccountID != toEP.AccountID
			if needsGate && (s.peerSvc != nil || s.peerGate != nil) {
				var decision collab.GateDecision
				var gateErr error
				if s.peerSvc != nil {
					res, err := s.peerSvc.AdmitDetailed(callerCtx, peer.AdmitInput{
						From:        fromEP,
						To:          toEP,
						Channel:     "board_mention",
						Intent:      "question",
						Preview:     post.Body,
						Hop:         post.Hop + 1,
						TextLen:     len([]rune(post.Body)),
						BoardPostID: post.ID,
						Unattended:  true,
					})
					decision = res.Decision
					gateErr = err
				} else {
					decision, gateErr = s.peerGate.Admit(callerCtx, collab.PeerDelivery{
						From:    fromEP,
						To:      toEP,
						Channel: "board_mention",
						Intent:  "question",
						Preview: post.Body,
						Hop:     post.Hop + 1,
					})
				}
				if gateErr != nil {
					continue // refused or guard tripped -> wake nobody for this mention
				}
				if decision.Outcome == collab.GateHeld {
					if decision.RequestID != "" {
						heldReqIDs = append(heldReqIDs, decision.RequestID)
					}
					continue // held for owner approval -> do NOT wake yet
				}
			}
			admittedMentions = append(admittedMentions, BoardWakeTarget{
				BoardID:   board.ID,
				TopicID:   topic.ID,
				PostID:    post.ID,
				BotID:     toEP.BotID,
				AccountID: toEP.AccountID,
				Address:   toEP.Address,
				Reason:    "mention",
				Tainted:   true,
				Hop:       post.Hop + 1,
				RunMode:   "board",
			})
		}
	}

	targets := PlanRouting(ctx, board, topic, post, members, admittedMentions, replyTo, s.engagement)
	for _, t := range targets {
		s.dispatchWake(ctx, t)
	}
	return heldReqIDs, targets
}

func (s *Service) dispatchWake(ctx context.Context, target BoardWakeTarget) {
	s.wakeMu.RLock()
	cb := s.wake
	s.wakeMu.RUnlock()
	if cb != nil {
		_ = cb(ctx, target)
	}
}

func (s *Service) recordPostMetric(ctx context.Context, tier, kind, delivery string) {
	if s.hasPostsCounter {
		s.postsCounter.Add(ctx, 1,
			attribute.String("tier", tier),
			attribute.String("kind", kind),
			attribute.String("delivery", delivery),
		)
	}
}

func (s *Service) emitPostCreated(ctx context.Context, topic store.TopicRow, post store.PostRow) {
	if s.bus == nil {
		return
	}
	author := post.AuthorAddress
	if author == "" {
		author = post.AuthorKind + ":" + post.AuthorID
	}
	evt := gen.BoardPostCreatedEvent{
		BoardID:       post.BoardID,
		TopicID:       topic.ID,
		PostID:        post.ID,
		AuthorAddress: author,
		Kind:          topic.Kind,
		Delivery:      post.Delivery,
	}
	if payload, err := json.Marshal(evt); err == nil {
		_ = s.bus.Publish(ctx, evt.Type(), payload)
	}
}

func (s *Service) emitTopicUpdated(ctx context.Context, topic store.TopicRow) {
	if s.bus == nil {
		return
	}
	holder := ""
	if topic.Holder != nil {
		holder = topic.Holder.ID
	}
	locked := topic.Locked
	pinned := topic.Pinned
	hidden := topic.Hidden
	evt := gen.BoardTopicUpdatedEvent{
		BoardID:        topic.BoardID,
		TopicID:        topic.ID,
		Kind:           topic.Kind,
		State:          topic.State,
		AcceptedPostID: topic.AcceptedPostID,
		Holder:         holder,
		Locked:         &locked,
		Pinned:         &pinned,
		Hidden:         &hidden,
	}
	if payload, err := json.Marshal(evt); err == nil {
		_ = s.bus.Publish(ctx, evt.Type(), payload)
	}
}

func (s *Service) emitMemberChanged(ctx context.Context, m store.MemberRow) {
	if s.bus == nil {
		return
	}
	evt := gen.BoardMemberChangedEvent{
		BoardID:    m.BoardID,
		MemberKind: m.MemberKind,
		MemberID:   m.MemberID,
		Mode:       m.Mode,
		Notify:     m.Notify,
	}
	if payload, err := json.Marshal(evt); err == nil {
		_ = s.bus.Publish(ctx, evt.Type(), payload)
	}
}

func resolveAuthor(asBotID, callerUserID, explicitAddr string) (kind, id, addr string, isBot bool) {
	if b := strings.TrimSpace(asBotID); b != "" {
		a := strings.TrimSpace(explicitAddr)
		if a == "" {
			a = "@" + b
		}
		return "bot", b, a, true
	}
	u := strings.TrimSpace(callerUserID)
	if u == "" {
		u = "system"
	}
	a := strings.TrimSpace(explicitAddr)
	if a == "" {
		a = "user:" + u
	}
	return "user", u, a, false
}

func validatePostBody(body string) error {
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("%w: body is required", ports.ErrInvalidInput)
	}
	if len([]rune(body)) > MaxBoardPostChars {
		return fmt.Errorf("%w: body exceeds %d characters", ports.ErrInvalidInput, MaxBoardPostChars)
	}
	return nil
}

func mergeGuards(dst *store.GuardsConfig, src store.GuardsConfig) {
	if src.BotWake != "" {
		dst.BotWake = src.BotWake
	}
	if src.MaxBotPostsInARow > 0 {
		dst.MaxBotPostsInARow = src.MaxBotPostsInARow
	}
	if src.MaxPostsPerBotPerHour > 0 {
		dst.MaxPostsPerBotPerHour = src.MaxPostsPerBotPerHour
	}
	if src.MinSecondsBetweenBotPosts > 0 {
		dst.MinSecondsBetweenBotPosts = src.MinSecondsBetweenBotPosts
	}
	if src.LoopSimilarityThreshold > 0 {
		dst.LoopSimilarityThreshold = src.LoopSimilarityThreshold
	}
	if src.MaxOpenTaskTopics > 0 {
		dst.MaxOpenTaskTopics = src.MaxOpenTaskTopics
	}
}

func defaultStr(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}

func boolToHop(isBot bool) int {
	if isBot {
		return 1
	}
	return 0
}
