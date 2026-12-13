// Package peer implements the HTTP handlers and wiring for CAP-BOT-ROOMS-02:
//   - GET    /api/v1/bots/{botId}/peer-policy           (getBotPeerPolicy)
//   - PUT    /api/v1/bots/{botId}/peer-policy           (putBotPeerPolicy)
//   - DELETE /api/v1/bots/{botId}/peer-grants/{grantId} (revokePeerGrant)
//   - GET    /api/v1/bots/{botId}/peer-requests         (listPeerRequests)
//   - POST   /api/v1/peer-requests/{requestId}/decision (decidePeerRequest)
package peer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	addressesapi "github.com/hugo-ai/hugo/internal/cloud/api/addresses"
	approvalsapi "github.com/hugo-ai/hugo/internal/cloud/api/approvals"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/peer"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// RepoKeyService registers *peer.Service on cloud/hugod repos.
	RepoKeyService = "peer.service"

	// RepoKeyPeerGate registers collab.PeerGate on cloud/hugod repos.
	RepoKeyPeerGate = "collab.peer_gate"

	// CodePeerRefused is the uniform RFC-9457 error code for refused peer deliveries.
	CodePeerRefused = "peer_refused"
)

// Authorizer evaluates Casbin authorization tuples.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Config configures the CAP-BOT-ROOMS-02 HTTP handler.
type Config struct {
	Service  *peer.Service
	Enforcer Authorizer
}

// Handler serves CAP-BOT-ROOMS-02 peer governance endpoints.
type Handler struct {
	svc      *peer.Service
	enforcer Authorizer
}

// New constructs a peer governance Handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		return nil, errors.New("peer api: service is required")
	}
	return &Handler{svc: cfg.Service, enforcer: cfg.Enforcer}, nil
}

// Service returns the underlying peer governance service.
func (h *Handler) Service() *peer.Service { return h.svc }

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

func (h *Handler) isBotAdmin(ctx context.Context, principal authzenforcer.Principal, accountID string) bool {
	if h.enforcer == nil {
		return false
	}
	ok, err := h.enforcer.Enforce(ctx, principal.Subject, authzenforcer.DomainForAccount(accountID), "bot", "admin")
	return err == nil && ok
}

func isUntrustedPrincipal(p authzenforcer.Principal) bool {
	sub := strings.ToLower(strings.TrimSpace(p.Subject))
	method := strings.ToLower(strings.TrimSpace(p.AuthMethod))
	if strings.HasPrefix(sub, "bot:") || strings.HasPrefix(sub, "agent:") || strings.HasPrefix(sub, "untrusted:") {
		return true
	}
	if method == "bot" || method == "agent" || method == "untrusted" {
		return true
	}
	return false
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
	case errors.Is(err, peer.ErrNotOwnerOrAdmin), errors.Is(err, peer.ErrUntrustedActor):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    httpx.CodeForbidden,
			Detail:  err.Error(),
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, collab.ErrPeerRefused):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    CodePeerRefused,
			Detail:  "peer communication refused",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, peer.ErrVersionConflict), errors.Is(err, peer.ErrRequestNotPending), errors.Is(err, peer.ErrReopenCooldown):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  err.Error(),
			Pointer: pointer,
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

func toGenPolicy(bot peerstore.BotPeerRow, grants []peerstore.PeerGrantRow) gen.BotPeerPolicy {
	maxHr := bot.PeerMaxPerHour
	ver := bot.PeerPolicyVersion
	now := time.Now().UTC()
	outGrants := make([]gen.PeerGrant, 0, len(grants))
	for _, g := range grants {
		outGrants = append(outGrants, toGenGrant(g))
	}
	return gen.BotPeerPolicy{
		BotId:             bot.ID,
		InboundMode:       gen.PeerInboundMode(bot.PeerInboundMode),
		MaxInboundPerHour: &maxHr,
		Grants:            &outGrants,
		Version:           &ver,
		UpdatedAt:         &now,
	}
}

func toGenGrant(g peerstore.PeerGrantRow) gen.PeerGrant {
	pk := gen.PeerGrantPeerKind(g.PeerKind)
	decBy := g.DecidedBy
	decAt := g.DecidedAt
	creAt := g.CreatedAt
	peerID := g.PeerID
	peerAcct := g.PeerAccountID
	out := gen.PeerGrant{
		Id:            g.ID,
		TargetBotId:   g.TargetBotID,
		PeerAddress:   g.PeerAddress,
		PeerKind:      &pk,
		PeerId:        &peerID,
		PeerAccountId: &peerAcct,
		Status:        gen.PeerGrantStatus(g.Status),
		Scope:         gen.PeerGrantScope(g.Scope),
		DecidedBy:     &decBy,
		DecidedAt:     &decAt,
		CreatedAt:     &creAt,
	}
	if g.DMID != "" {
		dmID := g.DMID
		out.DmId = &dmID
	}
	return out
}

func toGenRequest(r peerstore.PeerRequestRow) gen.PeerRequest {
	acct := r.AccountID
	fromAcct := r.FromAccountID
	fromBot := r.FromBotID
	toAddr := r.ToAddress
	preview := r.Preview
	rv := r.RequestVersion
	creAt := r.CreatedAt
	expAt := r.ExpiresAt
	out := gen.PeerRequest{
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
	if r.BoardPostID != "" {
		v := r.BoardPostID
		out.BoardPostId = &v
	}
	if r.AssignmentID != "" {
		v := r.AssignmentID
		out.AssignmentId = &v
	}
	if r.ApprovalID != "" {
		v := r.ApprovalID
		out.ApprovalId = &v
	}
	if r.Intent != "" {
		v := gen.DirectMessageIntent(r.Intent)
		out.Intent = &v
	}
	if r.Decision != "" {
		v := gen.PeerRequestDecision(r.Decision)
		out.Decision = &v
	}
	if r.DecidedBy != "" {
		v := r.DecidedBy
		out.DecidedBy = &v
	}
	if r.DecidedAt != nil {
		t := *r.DecidedAt
		out.DecidedAt = &t
	}
	return out
}

// GetBotPeerPolicy implements GET /api/v1/bots/{botId}/peer-policy.
func (h *Handler) GetBotPeerPolicy(w http.ResponseWriter, r *http.Request, botId string) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "bot", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	bot, grants, err := h.svc.GetBotPeerPolicy(r.Context(), accountID, botId)
	if err != nil {
		h.writeServiceErr(w, r, err, "/botId")
		return
	}
	writeJSON(w, http.StatusOK, toGenPolicy(bot, grants))
}

// PutBotPeerPolicy implements PUT /api/v1/bots/{botId}/peer-policy.
func (h *Handler) PutBotPeerPolicy(w http.ResponseWriter, r *http.Request, botId string, _ gen.PutBotPeerPolicyParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "bot", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	if isUntrustedPrincipal(principal) {
		h.writeAuthProblem(w, r, http.StatusForbidden, httpx.CodeForbidden, "bot or untrusted caller cannot modify peer policy")
		return
	}
	body, ok := decodeJSON[gen.BotPeerPolicyPutRequest](w, r)
	if !ok {
		return
	}
	isAdmin := h.isBotAdmin(r.Context(), principal, accountID)
	bot, grants, err := h.svc.PutBotPeerPolicy(
		r.Context(),
		accountID,
		botId,
		principal.UserID,
		isAdmin,
		string(body.InboundMode),
		body.MaxInboundPerHour,
		body.ExpectedVersion,
	)
	if err != nil {
		h.writeServiceErr(w, r, err, "/inbound_mode")
		return
	}
	writeJSON(w, http.StatusOK, toGenPolicy(bot, grants))
}

// RevokePeerGrant implements DELETE /api/v1/bots/{botId}/peer-grants/{grantId}.
func (h *Handler) RevokePeerGrant(w http.ResponseWriter, r *http.Request, botId string, grantId string, _ gen.RevokePeerGrantParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "bot", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	if isUntrustedPrincipal(principal) {
		h.writeAuthProblem(w, r, http.StatusForbidden, httpx.CodeForbidden, "bot or untrusted caller cannot revoke peer grants")
		return
	}
	isAdmin := h.isBotAdmin(r.Context(), principal, accountID)
	if err := h.svc.RevokePeerGrant(r.Context(), accountID, botId, grantId, principal.UserID, isAdmin); err != nil {
		h.writeServiceErr(w, r, err, "/grantId")
		return
	}
	w.Header().Set("X-Hugo-Version", buildinfo.FullVersion())
	w.Header().Set("X-Hugo-Commit", buildinfo.ShortHash())
	w.WriteHeader(http.StatusNoContent)
}

// ListPeerRequests implements GET /api/v1/bots/{botId}/peer-requests.
func (h *Handler) ListPeerRequests(w http.ResponseWriter, r *http.Request, botId string, params gen.ListPeerRequestsParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "dm", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	statusFilter := ""
	if params.Status != nil {
		statusFilter = string(*params.Status)
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
	}
	rows, err := h.svc.ListPeerRequests(r.Context(), accountID, botId, statusFilter, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "/botId")
		return
	}
	items := make([]gen.PeerRequest, 0, len(rows))
	for _, row := range rows {
		items = append(items, toGenRequest(row))
	}
	emptyCursor := ""
	writeJSON(w, http.StatusOK, gen.PeerRequestList{
		Items:      items,
		NextCursor: &emptyCursor,
	})
}

// DecidePeerRequest implements POST /api/v1/peer-requests/{requestId}/decision.
func (h *Handler) DecidePeerRequest(w http.ResponseWriter, r *http.Request, requestId string, _ gen.DecidePeerRequestParams) {
	principal, accountID, status, code, detail := h.authorize(r.Context(), "approval", "answer")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.PeerRequestDecisionRequest](w, r)
	if !ok {
		return
	}
	isAdmin := h.isBotAdmin(r.Context(), principal, accountID)
	untrusted := isUntrustedPrincipal(principal)
	updated, err := h.svc.DecidePeerRequest(
		r.Context(),
		accountID,
		requestId,
		string(body.Decision),
		principal.UserID,
		isAdmin,
		untrusted,
	)
	if err != nil {
		h.writeServiceErr(w, r, err, "/decision")
		return
	}
	writeJSON(w, http.StatusOK, toGenRequest(updated))
}

// serverWrapper composes CAP-BOT-ROOMS-02 handlers onto an existing gen.ServerInterface.
type serverWrapper struct {
	gen.ServerInterface
	h *Handler
}

// WrapServer wraps base with the 5 CAP-BOT-ROOMS-02 peer governance operations.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	return &serverWrapper{ServerInterface: base, h: h}
}

func (s *serverWrapper) GetBotPeerPolicy(w http.ResponseWriter, r *http.Request, botId string) {
	s.h.GetBotPeerPolicy(w, r, botId)
}

func (s *serverWrapper) PutBotPeerPolicy(w http.ResponseWriter, r *http.Request, botId string, params gen.PutBotPeerPolicyParams) {
	s.h.PutBotPeerPolicy(w, r, botId, params)
}

func (s *serverWrapper) RevokePeerGrant(w http.ResponseWriter, r *http.Request, botId string, grantId string, params gen.RevokePeerGrantParams) {
	s.h.RevokePeerGrant(w, r, botId, grantId, params)
}

func (s *serverWrapper) ListPeerRequests(w http.ResponseWriter, r *http.Request, botId string, params gen.ListPeerRequestsParams) {
	s.h.ListPeerRequests(w, r, botId, params)
}

func (s *serverWrapper) DecidePeerRequest(w http.ResponseWriter, r *http.Request, requestId string, params gen.DecidePeerRequestParams) {
	s.h.DecidePeerRequest(w, r, requestId, params)
}

type dynamicAppAuthorizer struct {
	app *app.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil || d.app.Enforcer == nil {
		return false, errors.New("peer: enforcer unavailable")
	}
	return d.app.Enforcer.Enforce(ctx, sub, dom, obj, act)
}

var (
	cloudPeerMu       sync.Mutex
	hugodPeerMu       sync.Mutex
	hugodPeerServices sync.Map // map[*botapp.App]*peer.Service
)

// SharedService returns the singleton *peer.Service registered on a.Repos, creating and
// registering RepoKeyService, RepoKeyPeerGate, and approvalsapi.SetPeerApprovalHook once
// regardless of init()/registration order across wire_boards, wire_dms, and wire_peer.
func SharedService(a *app.App) (*peer.Service, error) {
	if a == nil || a.Repos == nil {
		return nil, errors.New("peer api: app and repos are required")
	}
	if rawPeer, ok := a.Repos.Lookup(RepoKeyService); ok {
		if svc, ok := rawPeer.(*peer.Service); ok && svc != nil {
			return svc, nil
		}
	}
	cloudPeerMu.Lock()
	defer cloudPeerMu.Unlock()
	if rawPeer, ok := a.Repos.Lookup(RepoKeyService); ok {
		if svc, ok := rawPeer.(*peer.Service); ok && svc != nil {
			return svc, nil
		}
	}
	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return nil, errors.New("peer api: core.store not registered")
	}
	cs, ok := rawCore.(*corestore.Store)
	if !ok || cs == nil || cs.DB() == nil {
		return nil, errors.New("peer api: core.store DB unavailable")
	}
	dialect := peerstore.DialectPostgres
	if cs.Dialect() == corestore.DialectSQLite {
		dialect = peerstore.DialectSQLite
	}
	st, err := peerstore.New(cs.DB(), dialect)
	if err != nil {
		return nil, err
	}
	svc, err := peer.New(peer.Config{
		Store: st,
		Bus:   a.Bus,
		Clock: a.Clock,
	})
	if err != nil {
		return nil, err
	}
	a.Repos.Register(RepoKeyPeerGate, collab.PeerGate(svc))
	approvalsapi.SetPeerApprovalHook(svc)
	a.Repos.Register(RepoKeyService, svc)
	return svc, nil
}

// SharedHugodService returns the memoized singleton *peer.Service for a hugod *botapp.App,
// registering a close hook to clean up the entry when the app shuts down.
func SharedHugodService(a *botapp.App) (*peer.Service, error) {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil, errors.New("peer api: hugod app and store are required")
	}
	if existing, ok := hugodPeerServices.Load(a); ok {
		if svc, ok := existing.(*peer.Service); ok && svc != nil {
			return svc, nil
		}
	}
	hugodPeerMu.Lock()
	defer hugodPeerMu.Unlock()
	if existing, ok := hugodPeerServices.Load(a); ok {
		if svc, ok := existing.(*peer.Service); ok && svc != nil {
			return svc, nil
		}
	}
	bs, err := botsstore.NewFromSQL(a.Store.DB(), botsstore.DialectSQLite, botsstore.WithClock(a.Clock), botsstore.WithLogger(a.Logger))
	if err != nil {
		return nil, err
	}
	st, err := peerstore.New(bs.DB(), peerstore.DialectSQLite)
	if err != nil {
		return nil, err
	}
	svc, err := peer.New(peer.Config{
		Store: st,
		Bus:   a.Bus,
		Clock: a.Clock,
	})
	if err != nil {
		return nil, err
	}
	approvalsapi.SetPeerApprovalHook(svc)
	a.AddCloseHook(func(context.Context) error {
		hugodPeerMu.Lock()
		defer hugodPeerMu.Unlock()
		hugodPeerServices.Delete(a)
		return nil
	})
	hugodPeerServices.Store(a, svc)
	return svc, nil
}

// WireApp attaches CAP-BOT-ROOMS-02 peer governance to the cloud app.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}
	svc, err := SharedService(a)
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
	a.Server = WrapServer(a.Server, h)
}

type authzPair struct {
	obj string
	act string
}

func peerOpAuthz() map[gen.OperationKey]authzPair {
	return map[gen.OperationKey]authzPair{
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/peer-policy"}:              {obj: "bot", act: "read"},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/peer-policy"}:              {obj: "bot", act: "write"},
		{Method: http.MethodDelete, Path: "/api/v1/bots/{botId}/peer-grants/{grantId}"}: {obj: "bot", act: "write"},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/peer-requests"}:            {obj: "dm", act: "read"},
		{Method: http.MethodPost, Path: "/api/v1/peer-requests/{requestId}/decision"}:   {obj: "approval", act: "answer"},
	}
}

// WireHugod attaches CAP-BOT-ROOMS-02 peer governance to hugod's local SQLite-backed App.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	svc, err := SharedHugodService(a)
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

	opAuthz := peerOpAuthz()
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
