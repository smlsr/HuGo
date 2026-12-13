// Package boards implements the HTTP handlers and wiring for CAP-BOT-ROOMS-04 and CAP-BOT-ROOMS-05:
//   - GET    /api/v1/boards                                                           (listBoards)
//   - POST   /api/v1/boards                                                           (createBoard)
//   - GET    /api/v1/boards/{boardId}                                                 (getBoard)
//   - PATCH  /api/v1/boards/{boardId}                                                 (updateBoard)
//   - GET    /api/v1/boards/{boardId}/topics                                          (listBoardTopics)
//   - POST   /api/v1/boards/{boardId}/topics                                          (createBoardTopic)
//   - GET    /api/v1/boards/{boardId}/topics/{topicId}                                (getBoardTopic)
//   - PATCH  /api/v1/boards/{boardId}/topics/{topicId}                                (updateBoardTopic)
//   - POST   /api/v1/boards/{boardId}/topics/{topicId}/moderate                       (moderateBoardTopic)
//   - GET    /api/v1/boards/{boardId}/topics/{topicId}/posts                          (listBoardPosts)
//   - POST   /api/v1/boards/{boardId}/topics/{topicId}/posts                          (createBoardPost)
//   - POST   /api/v1/boards/{boardId}/posts/{postId}/moderate                         (moderateBoardPost)
//   - GET    /api/v1/boards/{boardId}/members                                         (listBoardMembers)
//   - POST   /api/v1/boards/{boardId}/members                                         (joinBoard)
//   - DELETE /api/v1/boards/{boardId}/members/{memberKind}/{memberId}                 (leaveBoard)
//   - PUT    /api/v1/boards/{boardId}/members/{memberKind}/{memberId}/subscription    (putBoardSubscription)
package boards

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/addressing"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/boards"
	"github.com/hugo-ai/hugo/internal/boards/threads"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	addressesapi "github.com/hugo-ai/hugo/internal/cloud/api/addresses"
	peerapi "github.com/hugo-ai/hugo/internal/cloud/api/peer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	boardsstore "github.com/hugo-ai/hugo/internal/store/boards"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// RepoKeyService registers *boards.Service on cloud repos.
	RepoKeyService = "boards.service"

	// CodeBoardBadMove is the RFC-9457 error code for illegal board topic state transitions (409).
	CodeBoardBadMove = "board_bad_move"

	// CodeBoardTopicLocked is the RFC-9457 error code when posting to a locked topic (409).
	CodeBoardTopicLocked = "board_topic_locked"
)

// Authorizer evaluates Casbin authorization tuples.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Config configures the CAP-BOT-ROOMS-04/05 HTTP handler.
type Config struct {
	Service  *boards.Service
	Enforcer Authorizer
}

// Handler serves all 16 message board OpenAPI operations.
type Handler struct {
	svc      *boards.Service
	enforcer Authorizer
}

// New constructs a message boards Handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		return nil, errors.New("boards api: service is required")
	}
	return &Handler{svc: cfg.Service, enforcer: cfg.Enforcer}, nil
}

// Service returns the underlying boards service.
func (h *Handler) Service() *boards.Service { return h.svc }

func (h *Handler) authorize(ctx context.Context, obj, act string) (authzenforcer.Principal, string, int, string, string) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return authzenforcer.Principal{}, "", http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required"
	}
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(ctx)
	if h.enforcer == nil {
		return principal, accountID, 0, "", ""
	}
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" {
		return authzenforcer.Principal{}, "", http.StatusUnauthorized, httpx.CodeInvalidCredentials, "authentication required"
	}
	dom := authzenforcer.DomainForAccount(accountID)
	allowed, enfErr := h.enforcer.Enforce(ctx, principal.Subject, dom, obj, act)
	if enfErr != nil {
		return authzenforcer.Principal{}, "", http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable"
	}
	if !allowed {
		return authzenforcer.Principal{}, "", http.StatusForbidden, httpx.CodeForbidden, "forbidden"
	}
	return principal, accountID, 0, "", ""
}

func (h *Handler) isBoardAdmin(ctx context.Context, principal authzenforcer.Principal, accountID string) bool {
	if h.enforcer == nil {
		return false
	}
	ok, err := h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.DomainForAccount(accountID), "board", "admin")
	return err == nil && ok
}

func (h *Handler) enforceBotDelegate(ctx context.Context, principal authzenforcer.Principal, accountID string) (int, string, string) {
	if h.enforcer == nil {
		return http.StatusForbidden, httpx.CodeForbidden, "bot:delegate permission required when posting as a bot"
	}
	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.DomainForAccount(accountID), "bot", "delegate")
	if err != nil {
		return http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable"
	}
	if !allowed {
		return http.StatusForbidden, httpx.CodeForbidden, "bot:delegate permission required when posting as a bot"
	}
	return 0, "", ""
}

func (h *Handler) writeAuthProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(status),
		Status:  status,
		Code:    code,
		Detail:  detail,
		TraceID: httpx.TraceIDFromContext(r.Context()),
	})
}

func (h *Handler) writeServiceErr(w http.ResponseWriter, r *http.Request, err error, pointer string) {
	ctx := r.Context()
	switch {
	case errors.Is(err, threads.ErrBadMove):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeBoardBadMove,
			Detail:  err.Error(),
			Pointer: "/state",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, boards.ErrTopicLocked):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeBoardTopicLocked,
			Detail:  err.Error(),
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, boards.ErrBoardArchived),
		errors.Is(err, boards.ErrSlugTaken),
		errors.Is(err, boards.ErrVersionConflict),
		errors.Is(err, threads.ErrTooManyOpenTasks),
		errors.Is(err, threads.ErrNestedTaskTopic):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  err.Error(),
			Pointer: pointer,
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, boards.ErrPolicyDenied),
		errors.Is(err, boards.ErrBotPostingDisabled),
		errors.Is(err, boards.ErrCommunityDisabled),
		errors.Is(err, boards.ErrForbidden):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    httpx.CodeForbidden,
			Detail:  err.Error(),
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, ports.ErrNotFound):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusNotFound),
			Status:  http.StatusNotFound,
			Code:    httpx.CodeNotFound,
			Detail:  "resource not found",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, ports.ErrInvalidInput), errors.Is(err, threads.ErrNeedsCycle):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  err.Error(),
			Pointer: pointer,
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, ports.ErrMissingAccount):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnauthorized),
			Status:  http.StatusUnauthorized,
			Code:    httpx.CodeInvalidCredentials,
			Detail:  "authentication required",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	default:
		httpx.FromError(w, r, err)
	}
}

func decodeJSON[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var zero T
	if r.Body == nil {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "request body is required",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return zero, false
	}
	var dst T
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&dst); err != nil {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "malformed JSON request body",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return zero, false
	}
	return dst, true
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Hugo-Version", buildinfo.FullVersion())
	w.Header().Set("X-Hugo-Commit", buildinfo.ShortHash())
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func toGenGuards(g boardsstore.GuardsConfig) *gen.BoardGuards {
	bw := gen.BoardBotWake(g.BotWake)
	inRow := g.MaxBotPostsInARow
	perHr := g.MaxPostsPerBotPerHour
	minSec := g.MinSecondsBetweenBotPosts
	sim := g.LoopSimilarityThreshold
	maxTasks := g.MaxOpenTaskTopics
	return &gen.BoardGuards{
		BotWake:                   &bw,
		MaxBotPostsInARow:         &inRow,
		MaxPostsPerBotPerHour:     &perHr,
		MinSecondsBetweenBotPosts: &minSec,
		LoopSimilarityThreshold:   &sim,
		MaxOpenTaskTopics:         &maxTasks,
	}
}

func fromGenGuards(g *gen.BoardGuards) *boardsstore.GuardsConfig {
	if g == nil {
		return nil
	}
	out := &boardsstore.GuardsConfig{}
	if g.BotWake != nil {
		out.BotWake = string(*g.BotWake)
	}
	if g.MaxBotPostsInARow != nil {
		out.MaxBotPostsInARow = *g.MaxBotPostsInARow
	}
	if g.MaxPostsPerBotPerHour != nil {
		out.MaxPostsPerBotPerHour = *g.MaxPostsPerBotPerHour
	}
	if g.MinSecondsBetweenBotPosts != nil {
		out.MinSecondsBetweenBotPosts = *g.MinSecondsBetweenBotPosts
	}
	if g.LoopSimilarityThreshold != nil {
		out.LoopSimilarityThreshold = *g.LoopSimilarityThreshold
	}
	if g.MaxOpenTaskTopics != nil {
		out.MaxOpenTaskTopics = *g.MaxOpenTaskTopics
	}
	return out
}

func toGenBoard(b boardsstore.BoardRow) gen.Board {
	acct := b.AccountID
	auto := b.AutoMembership
	ba := gen.BoardBotAccess(b.BotAccess)
	botCnt := b.BotMemberCount
	cre := b.CreatedAt
	memCnt := b.MemberCount
	mod := gen.BoardModeration(b.Moderation)
	post := gen.BoardPosting(b.Posting)
	topCnt := b.TopicCount
	ver := b.Version
	vis := gen.BoardVisibility(b.Visibility)
	out := gen.Board{
		Id:             b.ID,
		AccountId:      &acct,
		Name:           b.Name,
		Slug:           b.Slug,
		Tier:           gen.BoardTier(b.Tier),
		Visibility:     &vis,
		Posting:        &post,
		BotAccess:      &ba,
		Moderation:     &mod,
		AutoMembership: &auto,
		Guards:         toGenGuards(b.Guards),
		MemberCount:    &memCnt,
		BotMemberCount: &botCnt,
		TopicCount:     &topCnt,
		Version:        &ver,
		CreatedAt:      &cre,
		ArchivedAt:     b.ArchivedAt,
	}
	if b.Description != "" {
		d := b.Description
		out.Description = &d
	}
	if b.OwnerUserID != "" {
		o := b.OwnerUserID
		out.OwnerUserId = &o
	}
	return out
}

func toGenMember(m boardsstore.MemberRow) gen.BoardMember {
	macct := m.MemberAccountID
	notify := gen.BoardNotifyLevel(m.Notify)
	via := gen.BoardMemberVia(m.Via)
	joined := m.JoinedAt
	out := gen.BoardMember{
		BoardId:         m.BoardID,
		MemberKind:      gen.BoardMemberKind(m.MemberKind),
		MemberId:        m.MemberID,
		MemberAccountId: &macct,
		Mode:            gen.BoardMemberMode(m.Mode),
		Notify:          &notify,
		Via:             &via,
		JoinedAt:        &joined,
		LeftAt:          m.LeftAt,
	}
	if m.Address != "" {
		a := m.Address
		out.Address = &a
	}
	if len(m.Filter.Labels) > 0 {
		l := append([]string(nil), m.Filter.Labels...)
		out.Labels = &l
	}
	if len(m.Filter.TopicKinds) > 0 {
		ks := make([]gen.BoardTopicKind, 0, len(m.Filter.TopicKinds))
		for _, k := range m.Filter.TopicKinds {
			ks = append(ks, gen.BoardTopicKind(k))
		}
		out.TopicKinds = &ks
	}
	return out
}

func toGenTopic(t boardsstore.TopicRow) gen.BoardTopic {
	ak := gen.BoardAuthorKind(t.AuthorKind)
	aid := t.AuthorID
	cid := t.ConversationID
	cre := t.CreatedAt
	hid := t.Hidden
	lpa := t.LastPostAt
	lck := t.Locked
	pin := t.Pinned
	rc := t.ReplyCount
	att := t.Attempts
	ver := t.Version
	labels := append([]string(nil), t.Labels...)
	needs := append([]string(nil), t.Needs...)
	out := gen.BoardTopic{
		Id:             t.ID,
		BoardId:        t.BoardID,
		ConversationId: &cid,
		Kind:           gen.BoardTopicKind(t.Kind),
		Title:          t.Title,
		State:          gen.BoardTopicState(t.State),
		Pinned:         &pin,
		Locked:         &lck,
		Hidden:         &hid,
		Attempts:       &att,
		AuthorKind:     &ak,
		AuthorId:       &aid,
		Labels:         &labels,
		Needs:          &needs,
		ReplyCount:     &rc,
		LastPostAt:     &lpa,
		Version:        &ver,
		CreatedAt:      &cre,
	}
	if t.AuthorAddress != "" {
		a := t.AuthorAddress
		out.AuthorAddress = &a
	}
	if t.AcceptedPostID != "" {
		v := t.AcceptedPostID
		out.AcceptedPostId = &v
	}
	if t.ForBotID != "" {
		v := t.ForBotID
		out.ForBotId = &v
	}
	if t.Result != "" {
		v := t.Result
		out.Result = &v
	}
	if t.LinkedAssignmentID != "" {
		v := t.LinkedAssignmentID
		out.LinkedAssignmentId = &v
	}
	return out
}

func toGenPost(p boardsstore.PostRow) gen.BoardPost {
	aa := p.AuthorAccountID
	bid := p.BoardID
	mid := p.MessageID
	cre := p.CreatedAt
	tainted := p.Tainted
	mentions := append([]string(nil), p.Mentions...)
	out := gen.BoardPost{
		Id:              p.ID,
		BoardId:         &bid,
		TopicId:         p.TopicID,
		MessageId:       &mid,
		AuthorKind:      gen.BoardAuthorKind(p.AuthorKind),
		AuthorId:        p.AuthorID,
		AuthorAccountId: &aa,
		Body:            p.Body,
		Mentions:        &mentions,
		Delivery:        gen.BoardPostDelivery(p.Delivery),
		Tainted:         &tainted,
		CreatedAt:       &cre,
	}
	if p.AuthorAddress != "" {
		a := p.AuthorAddress
		out.AuthorAddress = &a
	}
	if p.ReplyToPostID != "" {
		r := p.ReplyToPostID
		out.ReplyToPostId = &r
	}
	if len(p.Data) > 0 {
		d := p.Data
		out.Data = &d
	}
	return out
}

// ListBoards implements GET /api/v1/boards.
func (h *Handler) ListBoards(w http.ResponseWriter, r *http.Request, params gen.ListBoardsParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	filter := boards.ListBoardsFilter{
		Discover: params.Discover != nil && *params.Discover,
	}
	if params.Tier != nil {
		filter.Tier = string(*params.Tier)
	}
	if params.BotId != nil {
		filter.BotID = strings.TrimSpace(*params.BotId)
	}
	if params.SubscribedOnly != nil {
		filter.SubscribedOnly = *params.SubscribedOnly
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	rows, err := h.svc.ListBoards(r.Context(), accountID, principal.UserID, filter, isAdmin, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "")
		return
	}
	items := make([]gen.Board, 0, len(rows))
	for _, b := range rows {
		items = append(items, toGenBoard(b))
	}
	emptyCursor := ""
	writeJSON(w, http.StatusOK, gen.BoardList{Items: items, NextCursor: &emptyCursor})
}

// CreateBoard implements POST /api/v1/boards.
func (h *Handler) CreateBoard(w http.ResponseWriter, r *http.Request, _ gen.CreateBoardParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "admin")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardCreateRequest](w, r)
	if !ok {
		return
	}
	var desc, vis, posting, botAcc, mod string
	if body.Description != nil {
		desc = *body.Description
	}
	if body.Visibility != nil {
		vis = string(*body.Visibility)
	}
	if body.Posting != nil {
		posting = string(*body.Posting)
	}
	if body.BotAccess != nil {
		botAcc = string(*body.BotAccess)
	}
	if body.Moderation != nil {
		mod = string(*body.Moderation)
	}
	var initBots, initUsers []string
	if body.InitialBotIds != nil {
		initBots = *body.InitialBotIds
	}
	if body.InitialUserIds != nil {
		initUsers = *body.InitialUserIds
	}
	created, err := h.svc.CreateBoard(r.Context(), boards.CreateBoardInput{
		AccountID:      accountID,
		CreatorUserID:  principal.UserID,
		Name:           body.Name,
		Slug:           body.Slug,
		Description:    desc,
		Visibility:     vis,
		Posting:        posting,
		BotAccess:      botAcc,
		Moderation:     mod,
		Guards:         fromGenGuards(body.Guards),
		InitialBotIDs:  initBots,
		InitialUserIDs: initUsers,
	})
	if err != nil {
		h.writeServiceErr(w, r, err, "/slug")
		return
	}
	writeJSON(w, http.StatusCreated, toGenBoard(created))
}

// GetBoard implements GET /api/v1/boards/{boardId}.
func (h *Handler) GetBoard(w http.ResponseWriter, r *http.Request, boardId string) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	b, err := h.svc.GetBoard(r.Context(), accountID, principal.UserID, boardId, isAdmin)
	if err != nil {
		h.writeServiceErr(w, r, err, "/boardId")
		return
	}
	writeJSON(w, http.StatusOK, toGenBoard(b))
}

// UpdateBoard implements PATCH /api/v1/boards/{boardId}.
func (h *Handler) UpdateBoard(w http.ResponseWriter, r *http.Request, boardId string, _ gen.UpdateBoardParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "admin")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardUpdateRequest](w, r)
	if !ok {
		return
	}
	var vis, posting, botAcc, mod *string
	if body.Visibility != nil {
		s := string(*body.Visibility)
		vis = &s
	}
	if body.Posting != nil {
		s := string(*body.Posting)
		posting = &s
	}
	if body.BotAccess != nil {
		s := string(*body.BotAccess)
		botAcc = &s
	}
	if body.Moderation != nil {
		s := string(*body.Moderation)
		mod = &s
	}
	updated, err := h.svc.UpdateBoard(r.Context(), boards.UpdateBoardInput{
		AccountID:       accountID,
		BoardID:         boardId,
		Actor:           "user:" + principal.UserID,
		Name:            body.Name,
		Description:     body.Description,
		Visibility:      vis,
		Posting:         posting,
		BotAccess:       botAcc,
		Moderation:      mod,
		Guards:          fromGenGuards(body.Guards),
		Archived:        body.Archived,
		ExpectedVersion: body.ExpectedVersion,
	})
	if err != nil {
		h.writeServiceErr(w, r, err, "/boardId")
		return
	}
	writeJSON(w, http.StatusOK, toGenBoard(updated))
}

// ListBoardTopics implements GET /api/v1/boards/{boardId}/topics.
func (h *Handler) ListBoardTopics(w http.ResponseWriter, r *http.Request, boardId string, params gen.ListBoardTopicsParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	kindFilter, stateFilter := "", ""
	if params.Kind != nil {
		kindFilter = string(*params.Kind)
	}
	if params.State != nil {
		stateFilter = string(*params.State)
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	rows, err := h.svc.ListBoardTopics(r.Context(), accountID, principal.UserID, boardId, kindFilter, stateFilter, "", isAdmin, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "/boardId")
		return
	}
	items := make([]gen.BoardTopic, 0, len(rows))
	for _, row := range rows {
		items = append(items, toGenTopic(row))
	}
	emptyCursor := ""
	writeJSON(w, http.StatusOK, gen.BoardTopicList{Items: items, NextCursor: &emptyCursor})
}

// CreateBoardTopic implements POST /api/v1/boards/{boardId}/topics.
func (h *Handler) CreateBoardTopic(w http.ResponseWriter, r *http.Request, boardId string, _ gen.CreateBoardTopicParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardTopicCreateRequest](w, r)
	if !ok {
		return
	}
	asBot, forBot := "", ""
	if body.AsBotId != nil {
		asBot = strings.TrimSpace(*body.AsBotId)
	}
	if asBot != "" {
		if st, c, d := h.enforceBotDelegate(r.Context(), principal, accountID); st != 0 {
			h.writeAuthProblem(w, r, st, c, d)
			return
		}
		if err := h.svc.VerifyBotInAccount(r.Context(), accountID, asBot); err != nil {
			h.writeServiceErr(w, r, err, "/as_bot_id")
			return
		}
	}
	if body.ForBotId != nil {
		forBot = *body.ForBotId
	}
	var needs, labels, mentions []string
	if body.Needs != nil {
		needs = *body.Needs
	}
	if body.Labels != nil {
		labels = *body.Labels
	}
	if body.Mentions != nil {
		mentions = *body.Mentions
	}
	var data map[string]any
	if body.Data != nil {
		data = *body.Data
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	res, err := h.svc.CreateBoardTopic(r.Context(), boards.CreateTopicInput{
		AccountID:     accountID,
		CallerUserID:  principal.UserID,
		CallerIsAdmin: isAdmin,
		BoardID:       boardId,
		Kind:          string(body.Kind),
		Title:         body.Title,
		Body:          body.Body,
		AsBotID:       asBot,
		ForBotID:      forBot,
		Needs:         needs,
		Labels:        labels,
		Mentions:      mentions,
		Data:          data,
	})
	if err != nil {
		h.writeServiceErr(w, r, err, "/title")
		return
	}
	writeJSON(w, http.StatusCreated, toGenTopic(res.Topic))
}

// GetBoardTopic implements GET /api/v1/boards/{boardId}/topics/{topicId}.
func (h *Handler) GetBoardTopic(w http.ResponseWriter, r *http.Request, boardId string, topicId string) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	row, err := h.svc.GetBoardTopic(r.Context(), accountID, principal.UserID, boardId, topicId, isAdmin)
	if err != nil {
		h.writeServiceErr(w, r, err, "/topicId")
		return
	}
	writeJSON(w, http.StatusOK, toGenTopic(row))
}

// UpdateBoardTopic implements PATCH /api/v1/boards/{boardId}/topics/{topicId}.
func (h *Handler) UpdateBoardTopic(w http.ResponseWriter, r *http.Request, boardId string, topicId string, _ gen.UpdateBoardTopicParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardTopicUpdateRequest](w, r)
	if !ok {
		return
	}
	var statePtr *string
	if body.State != nil {
		s := string(*body.State)
		statePtr = &s
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	updated, err := h.svc.UpdateBoardTopic(r.Context(), boards.UpdateTopicInput{
		AccountID:       accountID,
		CallerUserID:    principal.UserID,
		CallerIsAdmin:   isAdmin,
		BoardID:         boardId,
		TopicID:         topicId,
		Title:           body.Title,
		State:           statePtr,
		AcceptedPostID:  body.AcceptedPostId,
		Result:          body.Result,
		Labels:          body.Labels,
		ExpectedVersion: body.ExpectedVersion,
	})
	if err != nil {
		h.writeServiceErr(w, r, err, "/state")
		return
	}
	writeJSON(w, http.StatusOK, toGenTopic(updated))
}

// ModerateBoardTopic implements POST /api/v1/boards/{boardId}/topics/{topicId}/moderate.
func (h *Handler) ModerateBoardTopic(w http.ResponseWriter, r *http.Request, boardId string, topicId string, _ gen.ModerateBoardTopicParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "admin")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardTopicModerateRequest](w, r)
	if !ok {
		return
	}
	updated, err := h.svc.ModerateBoardTopic(r.Context(), accountID, boardId, topicId, string(body.Action), "user:"+principal.UserID)
	if err != nil {
		h.writeServiceErr(w, r, err, "/action")
		return
	}
	writeJSON(w, http.StatusOK, toGenTopic(updated))
}

// ListBoardPosts implements GET /api/v1/boards/{boardId}/topics/{topicId}/posts.
func (h *Handler) ListBoardPosts(w http.ResponseWriter, r *http.Request, boardId string, topicId string, params gen.ListBoardPostsParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	rows, err := h.svc.ListBoardPosts(r.Context(), accountID, principal.UserID, boardId, topicId, isAdmin, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "/topicId")
		return
	}
	items := make([]gen.BoardPost, 0, len(rows))
	for _, row := range rows {
		items = append(items, toGenPost(row))
	}
	emptyCursor := ""
	writeJSON(w, http.StatusOK, gen.BoardPostList{Items: items, NextCursor: &emptyCursor})
}

// CreateBoardPost implements POST /api/v1/boards/{boardId}/topics/{topicId}/posts.
func (h *Handler) CreateBoardPost(w http.ResponseWriter, r *http.Request, boardId string, topicId string, _ gen.CreateBoardPostParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardPostCreateRequest](w, r)
	if !ok {
		return
	}
	asBot, replyTo := "", ""
	if body.AsBotId != nil {
		asBot = strings.TrimSpace(*body.AsBotId)
	}
	if asBot != "" {
		if st, c, d := h.enforceBotDelegate(r.Context(), principal, accountID); st != 0 {
			h.writeAuthProblem(w, r, st, c, d)
			return
		}
		if err := h.svc.VerifyBotInAccount(r.Context(), accountID, asBot); err != nil {
			h.writeServiceErr(w, r, err, "/as_bot_id")
			return
		}
	}
	if body.ReplyToPostId != nil {
		replyTo = *body.ReplyToPostId
	}
	var mentions []string
	if body.Mentions != nil {
		mentions = *body.Mentions
	}
	var data map[string]any
	if body.Data != nil {
		data = *body.Data
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	res, err := h.svc.CreateBoardPost(r.Context(), boards.CreatePostInput{
		AccountID:     accountID,
		CallerUserID:  principal.UserID,
		CallerIsAdmin: isAdmin,
		BoardID:       boardId,
		TopicID:       topicId,
		Body:          body.Body,
		AsBotID:       asBot,
		ReplyToPostID: replyTo,
		Mentions:      mentions,
		Data:          data,
	})
	if err != nil {
		h.writeServiceErr(w, r, err, "/body")
		return
	}
	writeJSON(w, http.StatusCreated, toGenPost(res.Post))
}

// ModerateBoardPost implements POST /api/v1/boards/{boardId}/posts/{postId}/moderate.
func (h *Handler) ModerateBoardPost(w http.ResponseWriter, r *http.Request, boardId string, postId string, _ gen.ModerateBoardPostParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "admin")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardPostModerateRequest](w, r)
	if !ok {
		return
	}
	updated, _, err := h.svc.ModerateBoardPost(r.Context(), accountID, boardId, postId, string(body.Action), "user:"+principal.UserID)
	if err != nil {
		h.writeServiceErr(w, r, err, "/action")
		return
	}
	writeJSON(w, http.StatusOK, toGenPost(updated))
}

// ListBoardMembers implements GET /api/v1/boards/{boardId}/members.
func (h *Handler) ListBoardMembers(w http.ResponseWriter, r *http.Request, boardId string, params gen.ListBoardMembersParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	limit := 200
	if params.Limit != nil {
		limit = *params.Limit
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	rows, err := h.svc.ListBoardMembers(r.Context(), accountID, principal.UserID, boardId, "", isAdmin, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "/boardId")
		return
	}
	items := make([]gen.BoardMember, 0, len(rows))
	for _, row := range rows {
		items = append(items, toGenMember(row))
	}
	emptyCursor := ""
	writeJSON(w, http.StatusOK, gen.BoardMemberList{Items: items, NextCursor: &emptyCursor})
}

// JoinBoard implements POST /api/v1/boards/{boardId}/members.
func (h *Handler) JoinBoard(w http.ResponseWriter, r *http.Request, boardId string, _ gen.JoinBoardParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardJoinRequest](w, r)
	if !ok {
		return
	}
	mode, notify := "subscribed", "mentions"
	if body.Mode != nil {
		mode = string(*body.Mode)
	}
	if body.Notify != nil {
		notify = string(*body.Notify)
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	m, err := h.svc.JoinBoard(r.Context(), accountID, principal.UserID, boardId, string(body.MemberKind), body.MemberId, mode, notify, isAdmin)
	if err != nil {
		h.writeServiceErr(w, r, err, "/member_id")
		return
	}
	writeJSON(w, http.StatusCreated, toGenMember(m))
}

// LeaveBoard implements DELETE /api/v1/boards/{boardId}/members/{memberKind}/{memberId}.
func (h *Handler) LeaveBoard(w http.ResponseWriter, r *http.Request, boardId string, memberKind gen.BoardMemberKind, memberId string, _ gen.LeaveBoardParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	if _, err := h.svc.LeaveBoard(r.Context(), accountID, principal.UserID, boardId, string(memberKind), memberId, isAdmin); err != nil {
		h.writeServiceErr(w, r, err, "/memberId")
		return
	}
	w.Header().Set("X-Hugo-Version", buildinfo.FullVersion())
	w.Header().Set("X-Hugo-Commit", buildinfo.ShortHash())
	w.WriteHeader(http.StatusNoContent)
}

// PutBoardSubscription implements PUT /api/v1/boards/{boardId}/members/{memberKind}/{memberId}/subscription.
func (h *Handler) PutBoardSubscription(w http.ResponseWriter, r *http.Request, boardId string, memberKind gen.BoardMemberKind, memberId string, _ gen.PutBoardSubscriptionParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "board", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BoardSubscriptionPutRequest](w, r)
	if !ok {
		return
	}
	notify := ""
	if body.Notify != nil {
		notify = string(*body.Notify)
	}
	var kinds, labels []string
	if body.TopicKinds != nil {
		for _, k := range *body.TopicKinds {
			kinds = append(kinds, string(k))
		}
	}
	if body.Labels != nil {
		labels = *body.Labels
	}
	isAdmin := h.isBoardAdmin(r.Context(), principal, accountID)
	m, err := h.svc.PutBoardSubscription(r.Context(), accountID, principal.UserID, boardId, string(memberKind), memberId, string(body.Mode), notify, kinds, labels, isAdmin)
	if err != nil {
		h.writeServiceErr(w, r, err, "/mode")
		return
	}
	writeJSON(w, http.StatusOK, toGenMember(m))
}

type serverWrapper struct {
	gen.ServerInterface
	h *Handler
}

// WrapServer wraps base with all 16 message board HTTP operations.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	return &serverWrapper{ServerInterface: base, h: h}
}

func (s *serverWrapper) ListBoards(w http.ResponseWriter, r *http.Request, params gen.ListBoardsParams) {
	s.h.ListBoards(w, r, params)
}
func (s *serverWrapper) CreateBoard(w http.ResponseWriter, r *http.Request, params gen.CreateBoardParams) {
	s.h.CreateBoard(w, r, params)
}
func (s *serverWrapper) GetBoard(w http.ResponseWriter, r *http.Request, boardId string) {
	s.h.GetBoard(w, r, boardId)
}
func (s *serverWrapper) UpdateBoard(w http.ResponseWriter, r *http.Request, boardId string, params gen.UpdateBoardParams) {
	s.h.UpdateBoard(w, r, boardId, params)
}
func (s *serverWrapper) ListBoardTopics(w http.ResponseWriter, r *http.Request, boardId string, params gen.ListBoardTopicsParams) {
	s.h.ListBoardTopics(w, r, boardId, params)
}
func (s *serverWrapper) CreateBoardTopic(w http.ResponseWriter, r *http.Request, boardId string, params gen.CreateBoardTopicParams) {
	s.h.CreateBoardTopic(w, r, boardId, params)
}
func (s *serverWrapper) GetBoardTopic(w http.ResponseWriter, r *http.Request, boardId string, topicId string) {
	s.h.GetBoardTopic(w, r, boardId, topicId)
}
func (s *serverWrapper) UpdateBoardTopic(w http.ResponseWriter, r *http.Request, boardId string, topicId string, params gen.UpdateBoardTopicParams) {
	s.h.UpdateBoardTopic(w, r, boardId, topicId, params)
}
func (s *serverWrapper) ModerateBoardTopic(w http.ResponseWriter, r *http.Request, boardId string, topicId string, params gen.ModerateBoardTopicParams) {
	s.h.ModerateBoardTopic(w, r, boardId, topicId, params)
}
func (s *serverWrapper) ListBoardPosts(w http.ResponseWriter, r *http.Request, boardId string, topicId string, params gen.ListBoardPostsParams) {
	s.h.ListBoardPosts(w, r, boardId, topicId, params)
}
func (s *serverWrapper) CreateBoardPost(w http.ResponseWriter, r *http.Request, boardId string, topicId string, params gen.CreateBoardPostParams) {
	s.h.CreateBoardPost(w, r, boardId, topicId, params)
}
func (s *serverWrapper) ModerateBoardPost(w http.ResponseWriter, r *http.Request, boardId string, postId string, params gen.ModerateBoardPostParams) {
	s.h.ModerateBoardPost(w, r, boardId, postId, params)
}
func (s *serverWrapper) ListBoardMembers(w http.ResponseWriter, r *http.Request, boardId string, params gen.ListBoardMembersParams) {
	s.h.ListBoardMembers(w, r, boardId, params)
}
func (s *serverWrapper) JoinBoard(w http.ResponseWriter, r *http.Request, boardId string, params gen.JoinBoardParams) {
	s.h.JoinBoard(w, r, boardId, params)
}
func (s *serverWrapper) LeaveBoard(w http.ResponseWriter, r *http.Request, boardId string, memberKind gen.BoardMemberKind, memberId string, params gen.LeaveBoardParams) {
	s.h.LeaveBoard(w, r, boardId, memberKind, memberId, params)
}
func (s *serverWrapper) PutBoardSubscription(w http.ResponseWriter, r *http.Request, boardId string, memberKind gen.BoardMemberKind, memberId string, params gen.PutBoardSubscriptionParams) {
	s.h.PutBoardSubscription(w, r, boardId, memberKind, memberId, params)
}

type dynamicAppAuthorizer struct {
	app *app.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil || d.app.Enforcer == nil {
		return false, errors.New("boards: enforcer unavailable")
	}
	return d.app.Enforcer.Enforce(ctx, sub, dom, obj, act)
}

// WireApp attaches CAP-BOT-ROOMS-04/05 message boards to hugo-cloud.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}
	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	cs, ok := rawCore.(*corestore.Store)
	if !ok || cs == nil || cs.DB() == nil {
		return
	}
	dialect := boardsstore.DialectPostgres
	if cs.Dialect() == corestore.DialectSQLite {
		dialect = boardsstore.DialectSQLite
	}
	bStore, err := boardsstore.New(cs.DB(), dialect)
	if err != nil {
		return
	}

	var resolver collab.AddressResolver
	if rawRes, ok := a.Repos.Lookup("collab.address_resolver"); ok {
		resolver, _ = rawRes.(collab.AddressResolver)
	}
	if resolver == nil {
		aDialect := addrstore.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			aDialect = addrstore.DialectSQLite
		}
		if aStore, err := addrstore.New(cs.DB(), aDialect); err == nil {
			resolver, _ = addressing.New(aStore, a.Logger)
		}
	}

	peerSvc, err := peerapi.SharedService(a)
	if err != nil {
		return
	}

	svc, err := boards.New(boards.Config{
		Store:    bStore,
		Resolver: resolver,
		PeerGate: peerSvc,
		PeerSvc:  peerSvc,
		Policy:   a.Policy,
		Clock:    a.Clock,
		Bus:      a.Bus,
	})
	if err != nil {
		return
	}
	h, err := New(Config{
		Service:  svc,
		Enforcer: &dynamicAppAuthorizer{app: a},
	})
	if err != nil {
		return
	}
	a.Repos.Register(RepoKeyService, svc)
	a.Server = WrapServer(a.Server, h)
}

type authzPair struct {
	obj string
	act string
}

func boardOpAuthz() map[gen.OperationKey]authzPair {
	return map[gen.OperationKey]authzPair{
		{Method: http.MethodGet, Path: "/api/v1/boards"}:                                                        {obj: "board", act: "read"},
		{Method: http.MethodPost, Path: "/api/v1/boards"}:                                                       {obj: "board", act: "admin"},
		{Method: http.MethodGet, Path: "/api/v1/boards/{boardId}"}:                                              {obj: "board", act: "read"},
		{Method: http.MethodPatch, Path: "/api/v1/boards/{boardId}"}:                                            {obj: "board", act: "admin"},
		{Method: http.MethodGet, Path: "/api/v1/boards/{boardId}/topics"}:                                       {obj: "board", act: "read"},
		{Method: http.MethodPost, Path: "/api/v1/boards/{boardId}/topics"}:                                      {obj: "board", act: "write"},
		{Method: http.MethodGet, Path: "/api/v1/boards/{boardId}/topics/{topicId}"}:                             {obj: "board", act: "read"},
		{Method: http.MethodPatch, Path: "/api/v1/boards/{boardId}/topics/{topicId}"}:                           {obj: "board", act: "write"},
		{Method: http.MethodPost, Path: "/api/v1/boards/{boardId}/topics/{topicId}/moderate"}:                   {obj: "board", act: "admin"},
		{Method: http.MethodGet, Path: "/api/v1/boards/{boardId}/topics/{topicId}/posts"}:                       {obj: "board", act: "read"},
		{Method: http.MethodPost, Path: "/api/v1/boards/{boardId}/topics/{topicId}/posts"}:                      {obj: "board", act: "write"},
		{Method: http.MethodPost, Path: "/api/v1/boards/{boardId}/posts/{postId}/moderate"}:                     {obj: "board", act: "admin"},
		{Method: http.MethodGet, Path: "/api/v1/boards/{boardId}/members"}:                                      {obj: "board", act: "read"},
		{Method: http.MethodPost, Path: "/api/v1/boards/{boardId}/members"}:                                     {obj: "board", act: "write"},
		{Method: http.MethodDelete, Path: "/api/v1/boards/{boardId}/members/{memberKind}/{memberId}"}:           {obj: "board", act: "write"},
		{Method: http.MethodPut, Path: "/api/v1/boards/{boardId}/members/{memberKind}/{memberId}/subscription"}: {obj: "board", act: "write"},
	}
}

// WireHugod attaches CAP-BOT-ROOMS-04/05 message board routes onto hugod's local SQLite-backed App.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	bs, err := botsstore.NewFromSQL(a.Store.DB(), botsstore.DialectSQLite, botsstore.WithClock(a.Clock), botsstore.WithLogger(a.Logger))
	if err != nil {
		return err
	}
	aStore, err := addrstore.New(bs.DB(), addrstore.DialectSQLite)
	if err != nil {
		return err
	}
	aSvc, err := addressing.New(aStore, a.Logger)
	if err != nil {
		return err
	}
	pSvc, err := peerapi.SharedHugodService(a)
	if err != nil {
		return err
	}
	bStore, err := boardsstore.New(bs.DB(), boardsstore.DialectSQLite)
	if err != nil {
		return err
	}
	svc, err := boards.New(boards.Config{
		Store:    bStore,
		Resolver: aSvc,
		PeerGate: pSvc,
		PeerSvc:  pSvc,
		Clock:    a.Clock,
		Bus:      a.Bus,
	})
	if err != nil {
		return err
	}
	h, err := New(Config{
		Service:  svc,
		Enforcer: addressesapi.HugodEnforcer{App: a},
	})
	if err != nil {
		return err
	}

	sub := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, h), sub)

	opAuthz := boardOpAuthz()
	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx != nil {
				key := gen.OperationKey{Method: strings.ToUpper(r.Method), Path: rctx.RoutePattern()}
				if pair, ok := opAuthz[key]; ok {
					req := addressesapi.AuthorizeHugod(a, w, r, pair.obj, pair.act)
					if req == nil {
						return
					}
					sub.ServeHTTP(w, req)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	return nil
}
