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
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const MaxBoardPostChars = guards.DefaultMaxTextChars

var (
	// ErrTopicLocked indicates a topic is locked and rejects new posts/updates (409 Conflict).
	ErrTopicLocked = fmt.Errorf("%w: board topic is locked", ports.ErrConflict)

	// ErrBoardArchived indicates an archived board rejects new topics/posts/mutations (409 Conflict).
	ErrBoardArchived = store.ErrBoardArchived

	// ErrForbidden indicates a caller lacks permission to modify a board, topic, or membership (403 Forbidden).
	ErrForbidden = store.ErrForbidden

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

// ListBoardsFilter re-exports store.ListBoardsFilter for callers.
type ListBoardsFilter = store.ListBoardsFilter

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
	svc := &Service{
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
	}
	if cfg.PeerSvc != nil {
		cfg.PeerSvc.OnApproved(svc.onPeerRequestApproved)
	}
	return svc, nil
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

func isAdminOf(board store.BoardRow, callerAccountID string, callerIsAdmin bool) bool {
	return callerIsAdmin && board.AccountID == strings.TrimSpace(callerAccountID)
}

func validateBoardPosting(v string) error {
	switch strings.TrimSpace(v) {
	case "members", "bots_and_members", "moderators":
		return nil
	default:
		return fmt.Errorf("%w: invalid posting %q", ports.ErrInvalidInput, v)
	}
}

func validateBoardBotAccess(v string) error {
	switch strings.TrimSpace(v) {
	case "none", "read", "read_post_with_approval", "read_post":
		return nil
	default:
		return fmt.Errorf("%w: invalid bot_access %q", ports.ErrInvalidInput, v)
	}
}

func validateBoardModeration(v string) error {
	switch strings.TrimSpace(v) {
	case "none", "pre", "post":
		return nil
	default:
		return fmt.Errorf("%w: invalid moderation %q", ports.ErrInvalidInput, v)
	}
}

func validateBotWake(v string) error {
	switch strings.TrimSpace(v) {
	case "", "mentions_only", "mentions_and_questions", "digest", "never":
		return nil
	default:
		return fmt.Errorf("%w: invalid bot_wake %q", ports.ErrInvalidInput, v)
	}
}

// VerifyBotInAccount verifies that botID belongs to accountID and is not deleted (404 otherwise).
func (s *Service) VerifyBotInAccount(ctx context.Context, accountID, botID string) error {
	return s.store.VerifyBotInAccount(ctx, accountID, botID)
}

// ListBoards returns visible boards (auto-provisioning account_all / org_all if not yet present),
// pushing all filters into SQL before LIMIT.
func (s *Service) ListBoards(
	ctx context.Context,
	accountID, callerUserID string,
	filter ListBoardsFilter,
	callerIsAdmin bool,
	limit int,
) ([]store.BoardRow, error) {
	// Idempotently ensure auto-provisioned boards exist for this account.
	_, _ = s.store.ProvisionAccountBoards(ctx, accountID, callerUserID, s.clock.Now().UTC())
	return s.store.ListBoards(ctx, accountID, callerUserID, filter, callerIsAdmin, s.communityEnabled(), limit)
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
	if err := validateBoardPosting(posting); err != nil {
		return store.BoardRow{}, err
	}
	botAccess := defaultStr(in.BotAccess, "read_post")
	if err := validateBoardBotAccess(botAccess); err != nil {
		return store.BoardRow{}, err
	}
	mod := defaultStr(in.Moderation, "none")
	if err := validateBoardModeration(mod); err != nil {
		return store.BoardRow{}, err
	}
	g := store.DefaultGuards()
	if in.Guards != nil {
		if err := validateBotWake(in.Guards.BotWake); err != nil {
			return store.BoardRow{}, err
		}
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
			p := strings.TrimSpace(*in.Posting)
			if err := validateBoardPosting(p); err != nil {
				return err
			}
			cur.Posting = p
		}
		if in.BotAccess != nil {
			ba := strings.TrimSpace(*in.BotAccess)
			if err := validateBoardBotAccess(ba); err != nil {
				return err
			}
			cur.BotAccess = ba
		}
		if in.Moderation != nil {
			m := strings.TrimSpace(*in.Moderation)
			if err := validateBoardModeration(m); err != nil {
				return err
			}
			cur.Moderation = m
		}
		if in.Guards != nil {
			if err := validateBotWake(in.Guards.BotWake); err != nil {
				return err
			}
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
func (s *Service) JoinBoard(ctx context.Context, accountID, callerUserID, boardID, memberKind, memberID, mode, notify string, callerIsAdmin bool) (store.MemberRow, error) {
	mk := strings.TrimSpace(memberKind)
	if mk != "user" && mk != "bot" {
		return store.MemberRow{}, fmt.Errorf("%w: member_kind must be user or bot", ports.ErrInvalidInput)
	}
	m, _, err := s.store.JoinBoard(ctx, accountID, callerUserID, boardID, mk, memberID, mode, notify, "self", callerIsAdmin, s.communityEnabled(), s.clock.Now().UTC())
	if err != nil {
		return store.MemberRow{}, err
	}
	s.emitMemberChanged(ctx, m)
	return m, nil
}

// LeaveBoard removes or mutes (when via=='auto') a member and emits `board.member.changed`.
func (s *Service) LeaveBoard(ctx context.Context, accountID, callerUserID, boardID, memberKind, memberID string, callerIsAdmin bool) (store.MemberRow, error) {
	m, err := s.store.LeaveBoard(ctx, accountID, callerUserID, boardID, memberKind, memberID, callerIsAdmin, s.clock.Now().UTC())
	if err != nil {
		return store.MemberRow{}, err
	}
	s.emitMemberChanged(ctx, m)
	return m, nil
}

// PutBoardSubscription updates subscription preferences and emits `board.member.changed`.
func (s *Service) PutBoardSubscription(ctx context.Context, accountID, callerUserID, boardID, memberKind, memberID, mode, notify string, topicKinds, labels []string, callerIsAdmin bool) (store.MemberRow, error) {
	m, err := s.store.PutSubscription(ctx, accountID, callerUserID, boardID, memberKind, memberID, mode, notify, store.MemberFilter{
		TopicKinds: topicKinds,
		Labels:     labels,
	}, callerIsAdmin)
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
	// PolicyApproved is true when loop.Runner already ran Policy.Decide and
	// obtained human approval (if Ask) before dispatching board_topic_create.
	PolicyApproved bool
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

	board, err := s.store.GetBoardForCaller(ctx, in.AccountID, in.CallerUserID, in.AsBotID, in.BoardID, in.CallerIsAdmin, s.communityEnabled())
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

	adminOf := isAdminOf(board, in.AccountID, in.CallerIsAdmin)
	authorKind, authorID, authorAddr, isBot := resolveAuthor(in.AsBotID, in.CallerUserID, in.AuthorAddress)
	deliveryOverride, err := s.checkPostPermissionsAndPolicy(ctx, board, in.AccountID, authorKind, authorID, isBot, adminOf, in.PolicyApproved)
	if err != nil {
		return CreateTopicResult{}, err
	}

	now := s.clock.Now().UTC()
	mentions := ExtractMentions(in.Mentions, in.Body)
	delivery := "delivered"
	if (board.Moderation == "pre" && !adminOf) || deliveryOverride == "pending_moderation" {
		delivery = "pending_moderation"
	} else if isBot {
		delivery = s.evaluateBotBoardGuards(ctx, board, store.TopicRow{Kind: in.Kind}, authorID, in.Body, now)
	}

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
	return s.ListBoardTopicsForCaller(ctx, accountID, callerUserID, "", boardID, kindFilter, stateFilter, labelFilter, callerIsAdmin, limit)
}

// ListBoardTopicsForCaller lists topics on a board visible to callerUserID or callerBotID.
func (s *Service) ListBoardTopicsForCaller(ctx context.Context, accountID, callerUserID, callerBotID, boardID, kindFilter, stateFilter, labelFilter string, callerIsAdmin bool, limit int) ([]store.TopicRow, error) {
	board, err := s.store.GetBoardForCaller(ctx, accountID, callerUserID, callerBotID, boardID, callerIsAdmin, s.communityEnabled())
	if err != nil {
		return nil, err
	}
	adminOf := isAdminOf(board, accountID, callerIsAdmin)
	return s.store.ListTopics(ctx, board.AccountID, board.ID, kindFilter, stateFilter, labelFilter, adminOf, limit)
}

// GetBoardTopic returns one topic on a visible board.
func (s *Service) GetBoardTopic(ctx context.Context, accountID, callerUserID, boardID, topicID string, callerIsAdmin bool) (store.TopicRow, error) {
	board, err := s.store.GetBoard(ctx, accountID, callerUserID, boardID, callerIsAdmin, s.communityEnabled())
	if err != nil {
		return store.TopicRow{}, err
	}
	t, err := s.store.GetTopic(ctx, board.AccountID, board.ID, topicID)
	if err != nil {
		return store.TopicRow{}, err
	}
	if t.Hidden && !isAdminOf(board, accountID, callerIsAdmin) {
		return store.TopicRow{}, ports.ErrNotFound
	}
	return t, nil
}

// UpdateTopicInput configures patching a topic's title, state, accepted answer, result, or labels.
type UpdateTopicInput struct {
	AccountID       string
	CallerUserID    string
	AsBotID         string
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
// and persists the patch with CAS. Requires board admin or topic author, and rejects archived boards / locked topics.
func (s *Service) UpdateBoardTopic(ctx context.Context, in UpdateTopicInput) (store.TopicRow, error) {
	board, err := s.store.GetBoardForCaller(ctx, in.AccountID, in.CallerUserID, in.AsBotID, in.BoardID, in.CallerIsAdmin, s.communityEnabled())
	if err != nil {
		return store.TopicRow{}, err
	}
	if board.ArchivedAt != nil {
		return store.TopicRow{}, ErrBoardArchived
	}
	adminOf := isAdminOf(board, in.AccountID, in.CallerIsAdmin)
	asBot := strings.TrimSpace(in.AsBotID)
	holderCandidate := false
	if asBot != "" {
		ok, err := s.store.IsActiveBotMember(ctx, board.AccountID, in.AccountID, board.ID, asBot)
		if err != nil {
			return store.TopicRow{}, err
		}
		holderCandidate = ok
	}
	updated, err := s.store.UpdateTopic(ctx, board.AccountID, board.ID, in.TopicID, in.ExpectedVersion, func(cur *store.TopicRow) error {
		if cur.Locked {
			return ErrTopicLocked
		}
		isAuthor := cur.AuthorAccountID == strings.TrimSpace(in.AccountID) && ((cur.AuthorKind == "user" && strings.TrimSpace(in.CallerUserID) != "" && cur.AuthorID == strings.TrimSpace(in.CallerUserID)) ||
			((cur.AuthorKind == "bot" || cur.AuthorKind == "task") && asBot != "" && cur.AuthorID == asBot))
		isHolder := holderCandidate && cur.Kind == "task" && cur.Holder != nil &&
			cur.Holder.Kind == "bot" && cur.Holder.ID == asBot
		if !adminOf && !isAuthor && !isHolder {
			return ErrForbidden
		}
		if isHolder && !adminOf && !isAuthor && (in.Title != nil || in.Labels != nil || in.AcceptedPostID != nil) {
			return ErrForbidden
		}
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

// ClaimTaskTopic claims a `ready` task topic for botID: requires non-empty botID with active board
// membership, rejects archived boards and locked topics, transitions `ready` -> `working`,
// records holder, optionally links an assignment, and emits `board.topic.updated` + wake.
func (s *Service) ClaimTaskTopic(ctx context.Context, accountID, boardID, topicID, botID, botAddress string) (store.TopicRow, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return store.TopicRow{}, fmt.Errorf("%w: bot_id is required to claim a task topic", ports.ErrInvalidInput)
	}
	board, err := s.store.GetBoardForBot(ctx, accountID, botID, boardID, s.communityEnabled())
	if err != nil {
		return store.TopicRow{}, err
	}
	if board.ArchivedAt != nil {
		return store.TopicRow{}, ErrBoardArchived
	}
	active, err := s.store.IsActiveBotMember(ctx, board.AccountID, accountID, board.ID, botID)
	if err != nil {
		return store.TopicRow{}, err
	}
	if !active {
		return store.TopicRow{}, ErrForbidden
	}

	now := s.clock.Now().UTC()
	var assignmentID string
	updated, err := s.store.UpdateTopic(ctx, board.AccountID, board.ID, topicID, nil, func(cur *store.TopicRow) error {
		if cur.Locked {
			return ErrTopicLocked
		}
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
			ID:        botID,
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
// with fail-closed audit trail and emits `board.topic.updated`. Cross-tenant moderation returns 404.
func (s *Service) ModerateBoardTopic(ctx context.Context, accountID, boardID, topicID, action, actor string) (store.TopicRow, error) {
	board, err := s.store.GetBoardOwned(ctx, accountID, boardID)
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
	// PolicyApproved is true when loop.Runner already ran Policy.Decide and
	// obtained human approval (if Ask) before dispatching board_post.
	PolicyApproved bool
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
	board, err := s.store.GetBoardForCaller(ctx, in.AccountID, in.CallerUserID, in.AsBotID, in.BoardID, in.CallerIsAdmin, s.communityEnabled())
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

	adminOf := isAdminOf(board, in.AccountID, in.CallerIsAdmin)
	authorKind, authorID, authorAddr, isBot := resolveAuthor(in.AsBotID, in.CallerUserID, in.AuthorAddress)
	deliveryOverride, err := s.checkPostPermissionsAndPolicy(ctx, board, in.AccountID, authorKind, authorID, isBot, adminOf, in.PolicyApproved)
	if err != nil {
		return CreatePostResult{}, err
	}

	now := s.clock.Now().UTC()
	mentions := ExtractMentions(in.Mentions, in.Body)
	delivery := "delivered"

	if (board.Moderation == "pre" && !adminOf) || deliveryOverride == "pending_moderation" {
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
	return s.ListBoardPostsForCaller(ctx, accountID, callerUserID, "", boardID, topicID, callerIsAdmin, limit)
}

// ListBoardPostsForCaller lists posts in a topic on a board visible to callerUserID or callerBotID.
func (s *Service) ListBoardPostsForCaller(ctx context.Context, accountID, callerUserID, callerBotID, boardID, topicID string, callerIsAdmin bool, limit int) ([]store.PostRow, error) {
	board, err := s.store.GetBoardForCaller(ctx, accountID, callerUserID, callerBotID, boardID, callerIsAdmin, s.communityEnabled())
	if err != nil {
		return nil, err
	}
	adminOf := isAdminOf(board, accountID, callerIsAdmin)
	topic, err := s.store.GetTopic(ctx, board.AccountID, board.ID, topicID)
	if err != nil {
		return nil, err
	}
	if topic.Hidden && !adminOf {
		return nil, ports.ErrNotFound
	}
	return s.store.ListPosts(ctx, board.AccountID, board.ID, topicID, adminOf, limit)
}

// ModerateBoardPost applies `hide` / `unhide` / `approve` with fail-closed audit row;
// approving a `pending_moderation` post delivers it and wakes subscribers!
// Cross-tenant moderation returns 404.
func (s *Service) ModerateBoardPost(ctx context.Context, accountID, boardID, postID, action, actor string) (store.PostRow, []BoardWakeTarget, error) {
	board, err := s.store.GetBoardOwned(ctx, accountID, boardID)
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

// checkPostPermissionsAndPolicy enforces board.posting, board.bot_access, and fail-closed
// Policy.Decide(ActionKindPublish) on org_all/community boards. Returns "pending_moderation"
// when approval/pre-moderation is required.
func (s *Service) checkPostPermissionsAndPolicy(ctx context.Context, board store.BoardRow, callerAccountID, authorKind, authorID string, isBot, adminOf, policyApproved bool) (string, error) {
	if isBot {
		if board.Posting != "bots_and_members" || board.BotAccess == "none" || board.BotAccess == "read" {
			return "", ErrBotPostingDisabled
		}
		deliveryOverride := ""
		if board.BotAccess == "read_post_with_approval" {
			deliveryOverride = "pending_moderation"
		}
		// Policy.Decide ActionKindPublish on org_all and community boards (D-087 / F2), fail-closed.
		// When loop.Runner already evaluated Policy.Decide and completed any required human approval
		// for callerAccountID, skip duplicate caller-side Policy.Decide while still enforcing all
		// target board visibility, membership, posting, and read_post_with_approval moderation checks.
		sameAccount := strings.TrimSpace(callerAccountID) == strings.TrimSpace(board.AccountID)
		if s.policy != nil && (board.Tier == "org_all" || board.Tier == "community") && !policyApproved {
			dec, err := s.policy.Decide(ports.WithAccount(ctx, callerAccountID), ports.PolicyRequest{
				AccountID: callerAccountID,
				BotID:     authorID,
				Kind:      ports.ActionKindPublish,
				Call:      ports.ToolCall{Name: "board_post"},
				Target:    "#" + board.Slug,
			})
			if err != nil {
				return "", err
			}
			switch dec.Outcome {
			case ports.PolicyOutcomeAllow:
				// Allowed; preserve read_post_with_approval pending_moderation override if set.
			case ports.PolicyOutcomeAsk:
				if !sameAccount {
					return "", fmt.Errorf("%w: cross-account publish needs the caller account owner's approval", ErrPolicyDenied)
				}
				deliveryOverride = "pending_moderation"
			default:
				return "", ErrPolicyDenied
			}
		}
		return deliveryOverride, nil
	}
	if board.Posting == "moderators" && !adminOf {
		return "", ErrPolicyDenied
	}
	return "", nil
}

func (s *Service) evaluateBotBoardGuards(ctx context.Context, board store.BoardRow, topic store.TopicRow, botID, body string, now time.Time) string {
	if strings.TrimSpace(topic.ID) != "" {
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

	// Duplicate/near-identical body loop suppression against the newest 5 posts in the topic.
	if strings.TrimSpace(topic.ID) != "" {
		if recent, err := s.store.ListRecentPosts(ctx, board.AccountID, board.ID, topic.ID, false, 5); err == nil && len(recent) > 0 {
			last := recent[len(recent)-1]
			if last.AuthorID == botID && strings.EqualFold(strings.TrimSpace(last.Body), strings.TrimSpace(body)) {
				return "suppressed_loop"
			}
		}
	}
	return "delivered"
}

// admitWake routes a candidate board wake through PeerGate whenever the post author is a bot/task
// or crosses accounts. Returns (delivered, heldRequestID).
func (s *Service) admitWake(ctx context.Context, post store.PostRow, toEP collab.Endpoint) (bool, string) {
	needsGate := post.AuthorKind != "user" || post.AuthorAccountID != toEP.AccountID
	if !needsGate || (s.peerSvc == nil && s.peerGate == nil) {
		return true, ""
	}
	callerCtx := ports.WithAccount(ctx, post.AuthorAccountID)
	fromEP := collab.Endpoint{
		Address:   post.AuthorAddress,
		AccountID: post.AuthorAccountID,
		BotID:     post.AuthorID,
	}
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
		return false, ""
	}
	switch decision.Outcome {
	case collab.GateDelivered:
		return true, ""
	case collab.GateHeld:
		return false, decision.RequestID
	default:
		return false, ""
	}
}

func (s *Service) routeAndWake(ctx context.Context, board store.BoardRow, topic store.TopicRow, post store.PostRow, replyTo *store.PostRow) ([]string, []BoardWakeTarget) {
	members, _ := s.store.ListActiveBotMembers(ctx, board.AccountID, board.ID, 500)

	var mentionCandidates []BoardWakeTarget
	mentionEP := make(map[string]collab.Endpoint)
	if len(post.Mentions) > 0 && s.resolver != nil {
		callerCtx := ports.WithAccount(ctx, post.AuthorAccountID)
		for _, mention := range post.Mentions {
			toEP, err := s.resolver.Resolve(callerCtx, mention)
			if err != nil {
				continue
			}
			if toEP.BotID == post.AuthorID && toEP.AccountID == post.AuthorAccountID {
				continue
			}
			if _, dup := mentionEP[toEP.BotID]; !dup {
				mentionEP[toEP.BotID] = toEP
			}
			mentionCandidates = append(mentionCandidates, BoardWakeTarget{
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

	planned := PlanRouting(ctx, board, topic, post, members, mentionCandidates, replyTo, s.engagement)
	var heldReqIDs []string
	woken := make([]BoardWakeTarget, 0, len(planned))
	for _, t := range planned {
		ep, ok := mentionEP[t.BotID]
		if t.Reason != "mention" || !ok {
			ep = collab.Endpoint{
				Address:   t.Address,
				AccountID: t.AccountID,
				BotID:     t.BotID,
			}
		}
		admitted, heldID := s.admitWake(ctx, post, ep)
		if heldID != "" {
			heldReqIDs = append(heldReqIDs, heldID)
		}
		if !admitted {
			continue
		}
		woken = append(woken, t)
		s.dispatchWake(ctx, t)
	}
	return heldReqIDs, woken
}

// onPeerRequestApproved is invoked when the recipient owner approves a held `board_mention` peer request.
func (s *Service) onPeerRequestApproved(ctx context.Context, req peerstore.PeerRequestRow) error {
	if req.Channel != "board_mention" || strings.TrimSpace(req.BoardPostID) == "" {
		return nil
	}
	board, topic, post, err := s.store.GetPostContextByID(ctx, req.BoardPostID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		return err
	}
	if board.ArchivedAt != nil || post.Delivery != "delivered" {
		return nil
	}
	members, err := s.store.ListActiveBotMembers(ctx, board.AccountID, board.ID, 500)
	if err != nil {
		return err
	}
	admitted := BoardWakeTarget{
		BoardID:   board.ID,
		TopicID:   topic.ID,
		PostID:    post.ID,
		BotID:     req.ToBotID,
		AccountID: req.AccountID,
		Address:   req.ToAddress,
		Reason:    "mention",
		Tainted:   true,
		Hop:       post.Hop + 1,
		RunMode:   "board",
	}
	postForRouting := post
	postForRouting.Mentions = []string{req.ToAddress}
	targets := PlanRouting(ctx, board, topic, postForRouting, members, []BoardWakeTarget{admitted}, nil, nil)
	for _, t := range targets {
		s.dispatchWake(ctx, t)
	}
	return nil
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
