// Package dms implements the HTTP handlers and wiring for CAP-BOT-ROOMS-03:
//   - GET  /api/v1/bots/{botId}/dms     (listBotDirectMessages)
//   - POST /api/v1/dms                  (openDirectMessage)
//   - GET  /api/v1/dms/{dmId}           (getDirectMessage)
//   - GET  /api/v1/dms/{dmId}/messages  (listDirectMessageMessages)
//   - POST /api/v1/dms/{dmId}/messages  (sendDirectMessage)
//   - POST /api/v1/dms/{dmId}/close     (closeDirectMessage)
package dms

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
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	peerapi "github.com/hugo-ai/hugo/internal/cloud/api/peer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/dms"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/peer"
	"github.com/hugo-ai/hugo/internal/peer/guards"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	dmsstore "github.com/hugo-ai/hugo/internal/store/dms"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// RepoKeyService registers *dms.Service on cloud repos.
	RepoKeyService = "dms.service"

	// CodePeerRefused is the uniform RFC-9457 error code for refused peer deliveries.
	CodePeerRefused = "peer_refused"
)

// Authorizer evaluates Casbin authorization tuples.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Config configures the CAP-BOT-ROOMS-03 DM HTTP handler.
type Config struct {
	Service  *dms.Service
	Enforcer Authorizer
}

// Handler serves CAP-BOT-ROOMS-03 direct message HTTP operations.
type Handler struct {
	svc      *dms.Service
	enforcer Authorizer
}

// New constructs a DM Handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		return nil, errors.New("dms api: service is required")
	}
	return &Handler{svc: cfg.Service, enforcer: cfg.Enforcer}, nil
}

// Service returns the underlying DM service.
func (h *Handler) Service() *dms.Service { return h.svc }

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

func (h *Handler) enforceBotDelegate(ctx context.Context, principal authzenforcer.Principal, accountID string) (int, string, string) {
	if h.enforcer == nil {
		return 0, "", ""
	}
	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.DomainForAccount(accountID), "bot", "delegate")
	if err != nil {
		return http.StatusServiceUnavailable, httpx.CodeUnavailable, "authorization service unavailable"
	}
	if !allowed {
		return http.StatusForbidden, httpx.CodeForbidden, "bot:delegate permission required when sending as a bot"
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
	var tripErr *guards.TripError
	switch {
	case errors.Is(err, collab.ErrPeerRefused):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    CodePeerRefused,
			Detail:  "peer communication refused",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.As(err, &tripErr):
		status := http.StatusTooManyRequests
		code := httpx.CodeRateLimited
		if tripErr.Guard == guards.GuardMaxTextChars {
			status = http.StatusUnprocessableEntity
			code = httpx.CodeValidationFailed
		}
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(status),
			Status:  status,
			Code:    code,
			Detail:  tripErr.Detail,
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, dms.ErrDMClosed):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  "direct message conversation is closed",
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
	case errors.Is(err, ports.ErrInvalidInput):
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

func toGenEndpoint(p dmsstore.ParticipantRow) gen.AgentEndpoint {
	acct := p.ParticipantAccountID
	out := gen.AgentEndpoint{
		Address:   p.Address,
		BotId:     p.ParticipantBotID,
		AccountId: &acct,
	}
	if p.TaskSlug != "" {
		ts := p.TaskSlug
		out.TaskSlug = &ts
	}
	return out
}

func toGenDM(d dmsstore.DMRow) gen.DirectMessage {
	acct := d.AccountID
	cross := d.CrossAccount
	hop := d.Hop
	cnt := d.MessageCount
	creAt := d.CreatedAt
	return gen.DirectMessage{
		Id:            d.ID,
		AccountId:     &acct,
		Initiator:     toGenEndpoint(d.Initiator),
		Recipient:     toGenEndpoint(d.Recipient),
		Status:        gen.DirectMessageStatus(d.Status),
		CrossAccount:  &cross,
		Hop:           &hop,
		MessageCount:  &cnt,
		LastMessageAt: d.LastMessageAt,
		CreatedAt:     &creAt,
		ClosedAt:      d.ClosedAt,
	}
}

func toGenArtifactRefs(refs []dmsstore.ArtifactRefRow) *[]gen.ArtifactRef {
	out := make([]gen.ArtifactRef, 0, len(refs))
	for _, r := range refs {
		ar := gen.ArtifactRef{
			BlobId: r.BlobID,
			Sha256: r.SHA256,
		}
		if r.Filename != "" {
			v := r.Filename
			ar.Filename = &v
		}
		if r.MimeType != "" {
			v := r.MimeType
			ar.MimeType = &v
		}
		if r.SizeBytes > 0 {
			v := r.SizeBytes
			ar.SizeBytes = &v
		}
		out = append(out, ar)
	}
	return &out
}

func fromGenArtifactRefs(refs *[]gen.ArtifactRef) []dmsstore.ArtifactRefRow {
	if refs == nil || len(*refs) == 0 {
		return nil
	}
	out := make([]dmsstore.ArtifactRefRow, 0, len(*refs))
	for _, r := range *refs {
		row := dmsstore.ArtifactRefRow{BlobID: r.BlobId, SHA256: r.Sha256}
		if r.Filename != nil {
			row.Filename = *r.Filename
		}
		if r.MimeType != nil {
			row.MimeType = *r.MimeType
		}
		if r.SizeBytes != nil {
			row.SizeBytes = *r.SizeBytes
		}
		out = append(out, row)
	}
	return out
}

func toGenMessage(m dmsstore.MessageRow) gen.DirectMessageEntry {
	hop := m.Hop
	tainted := m.Tainted
	txt := m.Text
	creAt := m.CreatedAt
	out := gen.DirectMessageEntry{
		Id:           m.ID,
		DmId:         m.DMID,
		FromAddress:  m.FromAddress,
		Text:         &txt,
		Hop:          &hop,
		Tainted:      &tainted,
		Delivery:     gen.PeerDelivery(m.Delivery),
		ArtifactRefs: toGenArtifactRefs(m.ArtifactRefs),
		CreatedAt:    &creAt,
	}
	if m.Intent != "" {
		v := gen.DirectMessageIntent(m.Intent)
		out.Intent = &v
	}
	if m.Reply != "" {
		v := gen.DirectMessageReply(m.Reply)
		out.Reply = &v
	}
	if len(m.Data) > 0 {
		cp := m.Data
		out.Data = &cp
	}
	return out
}

func toGenPeerRequest(r *peerstore.PeerRequestRow) *gen.PeerRequest {
	if r == nil {
		return nil
	}
	acct := r.AccountID
	fromAcct := r.FromAccountID
	fromBot := r.FromBotID
	toAddr := r.ToAddress
	preview := r.Preview
	rv := r.RequestVersion
	creAt := r.CreatedAt
	expAt := r.ExpiresAt
	out := &gen.PeerRequest{
		Id:             r.ID,
		AccountId:      &acct,
		FromAddress:    r.FromAddress,
		FromBotId:      &fromBot,
		FromAccountId:  &fromAcct,
		ToAddress:      &toAddr,
		ToBotId:        r.ToBotID,
		Channel:        gen.PeerRequestChannel(r.Channel),
		Preview:        &preview,
		Status:         gen.PeerRequestStatus(r.Status),
		RequestVersion: &rv,
		CreatedAt:      &creAt,
		ExpiresAt:      &expAt,
	}
	if r.DMID != "" {
		v := r.DMID
		out.DmId = &v
	}
	if r.ApprovalID != "" {
		v := r.ApprovalID
		out.ApprovalId = &v
	}
	if r.Intent != "" {
		v := gen.DirectMessageIntent(r.Intent)
		out.Intent = &v
	}
	return out
}

// ListBotDirectMessages implements GET /api/v1/bots/{botId}/dms.
func (h *Handler) ListBotDirectMessages(w http.ResponseWriter, r *http.Request, botId string, params gen.ListBotDirectMessagesParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "dm", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	taskSlug := ""
	if params.TaskSlug != nil {
		taskSlug = *params.TaskSlug
	}
	stFilter := ""
	if params.Status != nil {
		stFilter = string(*params.Status)
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
	}
	rows, err := h.svc.ListBotDirectMessages(r.Context(), accountID, botId, taskSlug, stFilter, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "/botId")
		return
	}
	items := make([]gen.DirectMessage, 0, len(rows))
	for _, row := range rows {
		items = append(items, toGenDM(row))
	}
	emptyCursor := ""
	writeJSON(w, http.StatusOK, gen.DirectMessageList{
		Items:      items,
		NextCursor: &emptyCursor,
	})
}

// OpenDirectMessage implements POST /api/v1/dms.
func (h *Handler) OpenDirectMessage(w http.ResponseWriter, r *http.Request, _ gen.OpenDirectMessageParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "dm", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.DirectMessageOpenRequest](w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(body.FromAddress) != "" {
		if st, c, d := h.enforceBotDelegate(r.Context(), principal, accountID); st != 0 {
			h.writeAuthProblem(w, r, st, c, d)
			return
		}
	}
	var intent, reply string
	if body.Intent != nil {
		intent = string(*body.Intent)
	}
	if body.Reply != nil {
		reply = string(*body.Reply)
	}
	var data map[string]any
	if body.Data != nil {
		data = *body.Data
	}
	res, err := h.svc.OpenDirectMessage(r.Context(), dms.OpenInput{
		AccountID:    accountID,
		FromAddress:  body.FromAddress,
		ToAddress:    body.ToAddress,
		Intent:       intent,
		Text:         body.Text,
		Data:         data,
		ArtifactRefs: fromGenArtifactRefs(body.ArtifactRefs),
		Reply:        reply,
	})
	if err != nil {
		h.writeServiceErr(w, r, err, "/to_address")
		return
	}
	msg := toGenMessage(res.Message)
	resp := gen.DirectMessageOpenResponse{
		Dm:          toGenDM(res.DM),
		Delivery:    gen.PeerDelivery(res.Delivery),
		Message:     &msg,
		PeerRequest: toGenPeerRequest(res.PeerRequest),
	}
	httpStatus := http.StatusCreated
	if res.Delivery == string(gen.PeerDeliveryPendingApproval) {
		httpStatus = http.StatusAccepted
	}
	writeJSON(w, httpStatus, resp)
}

// GetDirectMessage implements GET /api/v1/dms/{dmId}.
func (h *Handler) GetDirectMessage(w http.ResponseWriter, r *http.Request, dmId string) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "dm", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	row, err := h.svc.GetDirectMessage(r.Context(), accountID, dmId)
	if err != nil {
		h.writeServiceErr(w, r, err, "/dmId")
		return
	}
	writeJSON(w, http.StatusOK, toGenDM(row))
}

// ListDirectMessageMessages implements GET /api/v1/dms/{dmId}/messages.
func (h *Handler) ListDirectMessageMessages(w http.ResponseWriter, r *http.Request, dmId string, params gen.ListDirectMessageMessagesParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "dm", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
	}
	rows, err := h.svc.ListDirectMessageMessages(r.Context(), accountID, dmId, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "/dmId")
		return
	}
	items := make([]gen.DirectMessageEntry, 0, len(rows))
	for _, row := range rows {
		items = append(items, toGenMessage(row))
	}
	emptyCursor := ""
	writeJSON(w, http.StatusOK, gen.DirectMessageEntryList{
		Items:      items,
		NextCursor: &emptyCursor,
	})
}

// SendDirectMessage implements POST /api/v1/dms/{dmId}/messages.
func (h *Handler) SendDirectMessage(w http.ResponseWriter, r *http.Request, dmId string, _ gen.SendDirectMessageParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "dm", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.DirectMessageSendRequest](w, r)
	if !ok {
		return
	}
	fromAddr := ""
	if body.FromAddress != nil {
		fromAddr = strings.TrimSpace(*body.FromAddress)
	}
	if fromAddr != "" {
		if st, c, d := h.enforceBotDelegate(r.Context(), principal, accountID); st != 0 {
			h.writeAuthProblem(w, r, st, c, d)
			return
		}
	}
	var intent, reply string
	if body.Intent != nil {
		intent = string(*body.Intent)
	}
	if body.Reply != nil {
		reply = string(*body.Reply)
	}
	var data map[string]any
	if body.Data != nil {
		data = *body.Data
	}
	res, err := h.svc.SendDirectMessage(r.Context(), dms.SendInput{
		AccountID:    accountID,
		DMID:         dmId,
		FromAddress:  fromAddr,
		ActorUserID:  principal.UserID,
		Intent:       intent,
		Text:         body.Text,
		Data:         data,
		ArtifactRefs: fromGenArtifactRefs(body.ArtifactRefs),
		Reply:        reply,
	})
	if err != nil {
		h.writeServiceErr(w, r, err, "/dmId")
		return
	}
	resp := gen.DirectMessageSendResponse{
		Delivery:    gen.PeerDelivery(res.Delivery),
		Message:     toGenMessage(res.Message),
		PeerRequest: toGenPeerRequest(res.PeerRequest),
	}
	httpStatus := http.StatusCreated
	if res.Delivery == string(gen.PeerDeliveryPendingApproval) {
		httpStatus = http.StatusAccepted
	}
	writeJSON(w, httpStatus, resp)
}

// CloseDirectMessage implements POST /api/v1/dms/{dmId}/close.
func (h *Handler) CloseDirectMessage(w http.ResponseWriter, r *http.Request, dmId string, _ gen.CloseDirectMessageParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "dm", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	reason := ""
	if r.Body != nil {
		var body gen.DirectMessageCloseRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err == nil && body.Reason != nil {
			reason = *body.Reason
		}
	}
	row, err := h.svc.CloseDirectMessage(r.Context(), accountID, dmId, reason)
	if err != nil {
		h.writeServiceErr(w, r, err, "/dmId")
		return
	}
	writeJSON(w, http.StatusOK, toGenDM(row))
}

type serverWrapper struct {
	gen.ServerInterface
	h *Handler
}

// WrapServer wraps base with the 6 CAP-BOT-ROOMS-03 DM HTTP operations.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	return &serverWrapper{ServerInterface: base, h: h}
}

func (s *serverWrapper) ListBotDirectMessages(w http.ResponseWriter, r *http.Request, botId string, params gen.ListBotDirectMessagesParams) {
	s.h.ListBotDirectMessages(w, r, botId, params)
}

func (s *serverWrapper) OpenDirectMessage(w http.ResponseWriter, r *http.Request, params gen.OpenDirectMessageParams) {
	s.h.OpenDirectMessage(w, r, params)
}

func (s *serverWrapper) GetDirectMessage(w http.ResponseWriter, r *http.Request, dmId string) {
	s.h.GetDirectMessage(w, r, dmId)
}

func (s *serverWrapper) ListDirectMessageMessages(w http.ResponseWriter, r *http.Request, dmId string, params gen.ListDirectMessageMessagesParams) {
	s.h.ListDirectMessageMessages(w, r, dmId, params)
}

func (s *serverWrapper) SendDirectMessage(w http.ResponseWriter, r *http.Request, dmId string, params gen.SendDirectMessageParams) {
	s.h.SendDirectMessage(w, r, dmId, params)
}

func (s *serverWrapper) CloseDirectMessage(w http.ResponseWriter, r *http.Request, dmId string, params gen.CloseDirectMessageParams) {
	s.h.CloseDirectMessage(w, r, dmId, params)
}

type dynamicAppAuthorizer struct {
	app *app.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil || d.app.Enforcer == nil {
		return false, errors.New("dms: enforcer unavailable")
	}
	return d.app.Enforcer.Enforce(ctx, sub, dom, obj, act)
}

// WireApp attaches CAP-BOT-ROOMS-03 direct message handlers to hugo-cloud.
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
	dialect := dmsstore.DialectPostgres
	if cs.Dialect() == corestore.DialectSQLite {
		dialect = dmsstore.DialectSQLite
	}
	dStore, err := dmsstore.New(cs.DB(), dialect)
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

	var peerSvc *peer.Service
	var peerGate collab.PeerGate
	if rawPeer, ok := a.Repos.Lookup(peerapi.RepoKeyService); ok {
		peerSvc, _ = rawPeer.(*peer.Service)
	}
	if rawGate, ok := a.Repos.Lookup(peerapi.RepoKeyPeerGate); ok {
		peerGate, _ = rawGate.(collab.PeerGate)
	}
	if peerSvc == nil && peerGate == nil {
		pDialect := peerstore.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			pDialect = peerstore.DialectSQLite
		}
		if pStore, err := peerstore.New(cs.DB(), pDialect); err == nil {
			peerSvc, _ = peer.New(peer.Config{Store: pStore, Clock: a.Clock})
			peerGate = peerSvc
		}
	}
	if resolver == nil || (peerGate == nil && peerSvc == nil) {
		return
	}

	var bus ports.Bus
	if rawBus, ok := a.Repos.Lookup("bus"); ok {
		bus, _ = rawBus.(ports.Bus)
	}

	svc, err := dms.New(dms.Config{
		Store:    dStore,
		Resolver: resolver,
		PeerGate: peerGate,
		PeerSvc:  peerSvc,
		Clock:    a.Clock,
		Bus:      bus,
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

func dmOpAuthz() map[gen.OperationKey]authzPair {
	return map[gen.OperationKey]authzPair{
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/dms"}:     {obj: "dm", act: "read"},
		{Method: http.MethodPost, Path: "/api/v1/dms"}:                 {obj: "dm", act: "write"},
		{Method: http.MethodGet, Path: "/api/v1/dms/{dmId}"}:           {obj: "dm", act: "read"},
		{Method: http.MethodGet, Path: "/api/v1/dms/{dmId}/messages"}:  {obj: "dm", act: "read"},
		{Method: http.MethodPost, Path: "/api/v1/dms/{dmId}/messages"}: {obj: "dm", act: "write"},
		{Method: http.MethodPost, Path: "/api/v1/dms/{dmId}/close"}:    {obj: "dm", act: "write"},
	}
}

// WireHugod attaches CAP-BOT-ROOMS-03 DM routes onto hugod's local SQLite-backed App.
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
	pStore, err := peerstore.New(bs.DB(), peerstore.DialectSQLite)
	if err != nil {
		return err
	}
	pSvc, err := peer.New(peer.Config{Store: pStore, Clock: a.Clock})
	if err != nil {
		return err
	}
	dStore, err := dmsstore.New(bs.DB(), dmsstore.DialectSQLite)
	if err != nil {
		return err
	}
	svc, err := dms.New(dms.Config{
		Store:    dStore,
		Resolver: aSvc,
		PeerSvc:  pSvc,
		Clock:    a.Clock,
	})
	if err != nil {
		return err
	}
	h, err := New(Config{Service: svc})
	if err != nil {
		return err
	}

	sub := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, h), sub)

	opAuthz := dmOpAuthz()
	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx != nil {
				key := gen.OperationKey{Method: strings.ToUpper(r.Method), Path: rctx.RoutePattern()}
				if pair, ok := opAuthz[key]; ok {
					localSrv := localapi.FromApp(a)
					if localSrv != nil {
						ident, authErr := localSrv.Authorize(r.Context(), pair.obj, pair.act)
						if authErr != nil {
							httpx.WriteProblem(w, httpx.Problem{
								Type:   httpx.DefaultProblemType,
								Title:  http.StatusText(http.StatusUnauthorized),
								Status: http.StatusUnauthorized,
								Code:   httpx.CodeInvalidCredentials,
								Detail: "authentication required",
							})
							return
						}
						if _, acctErr := ports.RequireAccount(r.Context()); acctErr != nil && strings.TrimSpace(ident.AccountID) != "" {
							r = r.WithContext(ports.WithAccount(r.Context(), strings.TrimSpace(ident.AccountID)))
						}
					} else if _, acctErr := ports.RequireAccount(r.Context()); acctErr != nil {
						r = r.WithContext(ports.WithAccount(r.Context(), localapi.DefaultAccountID))
					}
					sub.ServeHTTP(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	return nil
}
