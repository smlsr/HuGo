// Package addresses implements the HUGO Cloud API and hugod local HTTP handlers
// for the 6 CAP-BOT-ROOMS-01 addressing operations in api/openapi/paths/addresses.yaml:
//   - PUT /api/v1/bots/{botId}/identity (putBotIdentity)
//   - PUT /api/v1/bots/{botId}/owner    (setBotOwner)
//   - GET /api/v1/bots/{botId}/tasks    (listBotTasks)
//   - PUT /api/v1/runs/{runId}/task-name (setRunTaskName)
//   - GET /api/v1/addresses/resolve     (resolveAddress)
//   - GET /api/v1/addresses             (listAddressDirectory)
package addresses

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/addressing"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-BOT-ROOMS-01.
	LogEvent = "api.cap_bot_rooms_01"

	// CodeHandleTaken is returned with HTTP 409 when a bot handle is already taken in the account.
	CodeHandleTaken = "handle_taken"

	// CodeTaskSlugTaken is returned with HTTP 409 when a task_slug conflicts with an open task on the bot.
	CodeTaskSlugTaken = "task_slug_taken"

	maxBodyBytes int64 = 1 << 20
)

// Authorizer evaluates a Casbin (sub, dom, obj, act) decision.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Config configures the cloud/local addresses API Handler.
type Config struct {
	Service     *addressing.Service
	Enforcer    Authorizer
	Idempotency ports.Repo[httpx.IdempotencyRecord]
	Clock       ports.Clock
	Logger      *slog.Logger
}

// Handler serves the 6 addressing HTTP endpoints.
type Handler struct {
	svc         *addressing.Service
	enforcer    Authorizer
	idempotency *httpx.IdempotencyMiddleware
	clock       ports.Clock
	logger      *slog.Logger
}

// New constructs an addresses Handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		return nil, errors.New("addresses: service must not be nil")
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	h := &Handler{
		svc:      cfg.Service,
		enforcer: cfg.Enforcer,
		clock:    cfg.Clock,
		logger:   cfg.Logger,
	}
	if cfg.Idempotency != nil {
		h.idempotency = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.Idempotency,
			Clock: cfg.Clock,
		})
	}
	return h, nil
}

// Service returns the underlying addressing service.
func (h *Handler) Service() *addressing.Service { return h.svc }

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
	case errors.Is(err, addressing.ErrHandleTaken):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeHandleTaken,
			Detail:  "bot handle is already in use in this account",
			Pointer: "/handle",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, addressing.ErrTaskSlugTaken):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    CodeTaskSlugTaken,
			Detail:  "task_slug is already in use by an open task on this bot",
			Pointer: "/task_slug",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, addressing.ErrVersionConflict):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusConflict),
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  "expected_version does not match current version",
			Pointer: "/expected_version",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
	case errors.Is(err, addressing.ErrOwnerNotMember):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "owner_user_id must be a member of the bot's account",
			Pointer: "/owner_user_id",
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
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "failed to read request body",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return zero, false
	}
	if int64(len(raw)) > maxBodyBytes {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusRequestEntityTooLarge),
			Status:  http.StatusRequestEntityTooLarge,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "request body too large",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return zero, false
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "invalid JSON body",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return zero, false
	}
	return out, true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Hugo-Version", buildinfo.Version)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func toGenIdentity(in addressing.IdentityResult) gen.BotIdentity {
	mode := gen.PeerInboundMode(in.PeerInboundMode)
	ver := in.Version
	out := gen.BotIdentity{
		Address:         in.Address,
		BotId:           in.BotID,
		Handle:          in.Handle,
		PeerInboundMode: &mode,
		Version:         &ver,
	}
	if in.Canonical != "" {
		c := in.Canonical
		out.Canonical = &c
	}
	if in.OwnerUserID != "" {
		o := in.OwnerUserID
		out.OwnerUserId = &o
	}
	if in.PeerCard != "" {
		pc := in.PeerCard
		out.PeerCard = &pc
	}
	if in.Timezone != "" {
		tz := in.Timezone
		out.Timezone = &tz
	}
	return out
}

// PutBotIdentity handles PUT /api/v1/bots/{botId}/identity.
func (h *Handler) PutBotIdentity(w http.ResponseWriter, r *http.Request, botId string, _ gen.PutBotIdentityParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "bot", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BotIdentityPutRequest](w, r)
	if !ok {
		return
	}
	res, err := h.svc.PutBotIdentity(r.Context(), accountID, botId, body.Handle, body.PeerCard, body.Timezone, body.ExpectedVersion)
	if err != nil {
		h.writeServiceErr(w, r, err, "/handle")
		return
	}
	writeJSON(w, http.StatusOK, toGenIdentity(res))
}

// SetBotOwner handles PUT /api/v1/bots/{botId}/owner.
func (h *Handler) SetBotOwner(w http.ResponseWriter, r *http.Request, botId string, _ gen.SetBotOwnerParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "bot", "admin")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.BotOwnerPutRequest](w, r)
	if !ok {
		return
	}
	res, err := h.svc.SetBotOwner(r.Context(), accountID, botId, body.OwnerUserId)
	if err != nil {
		h.writeServiceErr(w, r, err, "/owner_user_id")
		return
	}
	writeJSON(w, http.StatusOK, toGenIdentity(res))
}

// ListBotTasks handles GET /api/v1/bots/{botId}/tasks.
func (h *Handler) ListBotTasks(w http.ResponseWriter, r *http.Request, botId string, params gen.ListBotTasksParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "run", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	var cursor string
	if params.Cursor != nil {
		cursor = string(*params.Cursor)
	}
	var limit int
	if params.Limit != nil {
		limit = int(*params.Limit)
	}
	page, err := h.svc.ListBotTasks(r.Context(), accountID, botId, cursor, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "")
		return
	}
	items := make([]gen.BotTask, 0, len(page.Items))
	for _, t := range page.Items {
		items = append(items, toGenBotTask(page.Handle, t))
	}
	resp := gen.BotTaskList{Items: items}
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.NextCursor = &nc
		if link := httpx.FormatNextLink(r.URL, nc); link != "" {
			w.Header().Set("Link", link)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func toGenBotTask(handle string, t addrstore.BotTaskRow) gen.BotTask {
	addr := "@" + handle + "/" + t.TaskSlug
	item := gen.BotTask{
		Address:  addr,
		BotId:    t.BotID,
		Kind:     gen.BotTaskKind(t.Kind),
		TaskSlug: t.TaskSlug,
	}
	if t.TaskName != "" {
		tn := t.TaskName
		item.TaskName = &tn
	}
	if t.Status != "" {
		st := t.Status
		item.Status = &st
	}
	if t.LatestRunID != "" {
		id := t.LatestRunID
		item.LatestRunId = &id
	}
	if t.RoutineID != "" {
		id := t.RoutineID
		item.RoutineId = &id
	}
	if t.AssignmentID != "" {
		id := t.AssignmentID
		item.AssignmentId = &id
	}
	if !t.UpdatedAt.IsZero() {
		ts := t.UpdatedAt
		item.UpdatedAt = &ts
	}
	return item
}

// SetRunTaskName handles PUT /api/v1/runs/{runId}/task-name.
func (h *Handler) SetRunTaskName(w http.ResponseWriter, r *http.Request, runId string, _ gen.SetRunTaskNameParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "run", "write")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	body, ok := decodeJSON[gen.RunTaskNamePutRequest](w, r)
	if !ok {
		return
	}
	row, handle, err := h.svc.SetRunTaskName(r.Context(), accountID, runId, body.TaskName, body.TaskSlug)
	if err != nil {
		h.writeServiceErr(w, r, err, "/task_name")
		return
	}
	writeJSON(w, http.StatusOK, toGenBotTask(handle, row))
}

// ResolveAddress handles GET /api/v1/addresses/resolve.
func (h *Handler) ResolveAddress(w http.ResponseWriter, r *http.Request, params gen.ResolveAddressParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "bot", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	rawAddr := params.Address
	if strings.TrimSpace(rawAddr) == "" {
		rawAddr = r.URL.Query().Get("address")
	}
	res, err := h.svc.ResolveAddress(r.Context(), accountID, rawAddr)
	if err != nil {
		h.writeServiceErr(w, r, err, "/address")
		return
	}
	cross := res.CrossAccount
	out := gen.AddressResolution{
		Address:      res.Address,
		BotId:        res.BotID,
		CrossAccount: &cross,
		Handle:       res.Handle,
		Kind:         gen.AddressKind(res.Kind),
	}
	if res.AccountID != "" {
		a := res.AccountID
		out.AccountId = &a
	}
	if res.Canonical != "" {
		c := res.Canonical
		out.Canonical = &c
	}
	if res.TaskSlug != "" {
		ts := res.TaskSlug
		out.TaskSlug = &ts
	}
	if res.LatestRunID != "" {
		lr := res.LatestRunID
		out.LatestRunId = &lr
	}
	if res.RoutineID != "" {
		rt := res.RoutineID
		out.RoutineId = &rt
	}
	if res.PeerInboundMode != "" {
		pm := gen.PeerInboundMode(res.PeerInboundMode)
		out.PeerInboundMode = &pm
	}
	writeJSON(w, http.StatusOK, out)
}

// ListAddressDirectory handles GET /api/v1/addresses.
func (h *Handler) ListAddressDirectory(w http.ResponseWriter, r *http.Request, params gen.ListAddressDirectoryParams) {
	_, accountID, status, code, detail := h.authorize(r.Context(), "bot", "read")
	if status != 0 {
		h.writeAuthProblem(w, r, status, code, detail)
		return
	}
	var q, cursor string
	var limit int
	if params.Q != nil {
		q = *params.Q
	}
	if params.Cursor != nil {
		cursor = string(*params.Cursor)
	}
	if params.Limit != nil {
		limit = int(*params.Limit)
	}
	page, err := h.svc.ListAddressDirectory(r.Context(), accountID, q, cursor, limit)
	if err != nil {
		h.writeServiceErr(w, r, err, "")
		return
	}
	items := make([]gen.AddressDirectoryEntry, 0, len(page.Items))
	for _, e := range page.Items {
		row := gen.AddressDirectoryEntry{
			Address: e.Address,
			BotId:   e.BotID,
			Handle:  e.Handle,
			Kind:    gen.AddressKind(e.Kind),
		}
		if e.DisplayName != "" {
			dn := e.DisplayName
			row.DisplayName = &dn
		}
		if e.PeerCard != "" {
			pc := e.PeerCard
			row.PeerCard = &pc
		}
		if e.TaskSlug != "" {
			ts := e.TaskSlug
			row.TaskSlug = &ts
		}
		if e.PeerInboundMode != "" {
			pm := gen.PeerInboundMode(e.PeerInboundMode)
			row.PeerInboundMode = &pm
		}
		items = append(items, row)
	}
	resp := gen.AddressDirectory{Items: items}
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.NextCursor = &nc
		if link := httpx.FormatNextLink(r.URL, nc); link != "" {
			w.Header().Set("Link", link)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- ServerInterface wrapper & Cloud / hugod App wiring ---

type addressesServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *cloudapp.App
	once    sync.Once
}

// WrapServer composes h onto base so all 6 addressing operations are served by h.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newAddressesServer(base, h, nil)
	s.resolve()
	return s
}

func newAddressesServer(base gen.ServerInterface, h *Handler, a *cloudapp.App) *addressesServer {
	if prev, ok := base.(*addressesServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &addressesServer{handler: h, base: base, app: a}
}

func (s *addressesServer) resolve() {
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

func (s *addressesServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *addressesServer) withAuthorizedIdempotency(w http.ResponseWriter, r *http.Request, obj, act string, fn http.HandlerFunc) {
	// Always authorize BEFORE idempotency middleware so 401/403 responses are never cached
	// and so valid Idempotency-Key values are scoped to (accountID, principal.Subject).
	principal, accountID, status, code, detail := s.handler.authorize(r.Context(), obj, act)
	if status != 0 {
		s.handler.writeAuthProblem(w, r, status, code, detail)
		return
	}
	if s.handler == nil || s.handler.idempotency == nil {
		fn(w, r)
		return
	}
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		fn(w, r)
		return
	}
	trimmed, valid := validIdempotencyKey(rawKey)
	if !valid {
		// Delegate invalid/blank/oversized keys unmodified to httpx for canonical 400 Problem.
		s.handler.idempotency.Middleware(fn).ServeHTTP(w, r)
		return
	}
	sum := sha256.Sum256([]byte(accountID + "\x00" + principal.Subject + "\x00" + trimmed))
	r2 := r.Clone(r.Context())
	r2.Header.Set(httpx.HeaderIdempotencyKey, hex.EncodeToString(sum[:]))
	s.handler.idempotency.Middleware(fn).ServeHTTP(w, r2)
}

func validIdempotencyKey(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x21 || c > 0x7e {
			return "", false
		}
	}
	return key, true
}

func (s *addressesServer) PutBotIdentity(w http.ResponseWriter, r *http.Request, botId string, params gen.PutBotIdentityParams) {
	s.withAuthorizedIdempotency(w, r, "bot", "write", func(w http.ResponseWriter, r *http.Request) {
		s.handler.PutBotIdentity(w, r, botId, params)
	})
}

func (s *addressesServer) SetBotOwner(w http.ResponseWriter, r *http.Request, botId string, params gen.SetBotOwnerParams) {
	s.withAuthorizedIdempotency(w, r, "bot", "admin", func(w http.ResponseWriter, r *http.Request) {
		s.handler.SetBotOwner(w, r, botId, params)
	})
}

func (s *addressesServer) ListBotTasks(w http.ResponseWriter, r *http.Request, botId string, params gen.ListBotTasksParams) {
	s.handler.ListBotTasks(w, r, botId, params)
}

func (s *addressesServer) SetRunTaskName(w http.ResponseWriter, r *http.Request, runId string, params gen.SetRunTaskNameParams) {
	s.withAuthorizedIdempotency(w, r, "run", "write", func(w http.ResponseWriter, r *http.Request) {
		s.handler.SetRunTaskName(w, r, runId, params)
	})
}

func (s *addressesServer) ResolveAddress(w http.ResponseWriter, r *http.Request, params gen.ResolveAddressParams) {
	s.handler.ResolveAddress(w, r, params)
}

func (s *addressesServer) ListAddressDirectory(w http.ResponseWriter, r *http.Request, params gen.ListAddressDirectoryParams) {
	s.handler.ListAddressDirectory(w, r, params)
}

type dynamicAppAuthorizer struct {
	app *cloudapp.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil || d.app.Enforcer == nil {
		return false, errors.New("addresses: enforcer unavailable")
	}
	return d.app.Enforcer.Enforce(ctx, sub, dom, obj, act)
}

// WireApp attaches the CAP-BOT-ROOMS-01 addressing service and HTTP handlers to hugo-cloud.
func WireApp(a *cloudapp.App) {
	if a == nil || a.Config.Role != cloudapp.RoleAPI || a.Repos == nil {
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

	dialect := addrstore.DialectPostgres
	if cs.Dialect() == corestore.DialectSQLite {
		dialect = addrstore.DialectSQLite
	}
	st, err := addrstore.New(cs.DB(), dialect, addrstore.WithClock(a.Clock), addrstore.WithLogger(a.Logger))
	if err != nil {
		return
	}
	svc, err := addressing.New(st, a.Logger)
	if err != nil {
		return
	}
	a.Repos.Register("addressing.service", svc)
	a.Repos.Register("collab.address_resolver", svc)

	h, err := New(Config{
		Service:     svc,
		Enforcer:    &dynamicAppAuthorizer{app: a},
		Idempotency: a.Repos.Idempotency,
		Clock:       a.Clock,
		Logger:      a.Logger,
	})
	if err != nil {
		return
	}
	srv := newAddressesServer(a.Server, h, a)
	if a.Server != nil || a.StrictServer != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

type authzPair struct {
	obj string
	act string
}

func addressingOpAuthz() map[gen.OperationKey]authzPair {
	return map[gen.OperationKey]authzPair{
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/identity"}:  {obj: "bot", act: "write"},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/owner"}:     {obj: "bot", act: "admin"},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/tasks"}:     {obj: "run", act: "read"},
		{Method: http.MethodPut, Path: "/api/v1/runs/{runId}/task-name"}: {obj: "run", act: "write"},
		{Method: http.MethodGet, Path: "/api/v1/addresses/resolve"}:      {obj: "bot", act: "read"},
		{Method: http.MethodGet, Path: "/api/v1/addresses"}:              {obj: "bot", act: "read"},
	}
}

// WireHugod mounts the 6 addressing API routes onto hugod's local SQLite-backed App.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	bs, err := botsstore.NewFromSQL(a.Store.DB(), botsstore.DialectSQLite, botsstore.WithClock(a.Clock), botsstore.WithLogger(a.Logger))
	if err != nil {
		return err
	}
	st, err := addrstore.New(bs.DB(), addrstore.DialectSQLite, addrstore.WithClock(a.Clock), addrstore.WithLogger(a.Logger))
	if err != nil {
		return err
	}
	svc, err := addressing.New(st, a.Logger)
	if err != nil {
		return err
	}
	h, err := New(Config{
		Service:  svc,
		Enforcer: HugodEnforcer{App: a},
		Clock:    a.Clock,
		Logger:   a.Logger,
	})
	if err != nil {
		return err
	}

	sub := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, h), sub)

	opAuthz := addressingOpAuthz()
	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx != nil {
				key := gen.OperationKey{Method: strings.ToUpper(r.Method), Path: rctx.RoutePattern()}
				if pair, ok := opAuthz[key]; ok {
					req := AuthorizeHugod(a, w, r, pair.obj, pair.act)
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

// HugodEnforcer delegates second-level handler authorization checks (`bot:delegate`,
// `board:admin`, `bot:admin`, etc.) to the localapi.Server attached to App (D-091).
type HugodEnforcer struct {
	App *botapp.App
}

// Enforce evaluates (obj, act) against hugod's localapi.Server (failing closed when absent
// on tunnel or without an attached local owner identity).
func (e HugodEnforcer) Enforce(ctx context.Context, _ string, _ string, obj, act string) (bool, error) {
	localSrv := localapi.FromApp(e.App)
	if localSrv != nil {
		_, err := localSrv.Authorize(ctx, obj, act)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, localapi.ErrForbidden) || errors.Is(err, localapi.ErrUnauthenticated) {
			return false, nil
		}
		return false, err
	}
	if botapp.TransportFromContext(ctx) == botapp.TransportTunnel {
		return false, nil
	}
	if caller, ok := botapp.CallerFromContext(ctx); ok && caller.IsOwner && strings.TrimSpace(caller.Actor) != "" {
		return true, nil
	}
	return false, nil
}

// AuthorizeHugod authorizes an incoming hugod request per-request via localapi.FromApp(a),
// attaching both ports.WithAccount and authzenforcer.WithPrincipal. Tunnel requests with
// localSrv == nil fail closed with 401; loopback requests with localSrv == nil require an
// attached owner CallerIdentity (never synthesizing an owner).
func AuthorizeHugod(a *botapp.App, w http.ResponseWriter, r *http.Request, obj, act string) *http.Request {
	localSrv := localapi.FromApp(a)
	if localSrv != nil {
		ident, err := localSrv.Authorize(r.Context(), obj, act)
		if err != nil {
			WriteHugodAuthError(w, r, err)
			return nil
		}
		ctx := r.Context()
		acctID := strings.TrimSpace(ident.AccountID)
		if acctID == "" {
			if existing, acctErr := ports.RequireAccount(ctx); acctErr == nil && strings.TrimSpace(existing) != "" {
				acctID = strings.TrimSpace(existing)
			} else {
				acctID = localapi.DefaultAccountID
			}
		}
		ctx = ports.WithAccount(ctx, acctID)
		sub := ident.Actor
		if ident.IsOwner {
			sub = "role:owner"
		}
		ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
			Subject:   sub,
			UserID:    hugodUserID(ident.Actor),
			AccountID: acctID,
		})
		return r.WithContext(ctx)
	}
	if botapp.TransportFromContext(r.Context()) == botapp.TransportTunnel {
		WriteHugodAuthError(w, r, localapi.ErrUnauthenticated)
		return nil
	}
	caller, ok := botapp.CallerFromContext(r.Context())
	if !ok || !caller.IsOwner || strings.TrimSpace(caller.Actor) == "" {
		WriteHugodAuthError(w, r, localapi.ErrUnauthenticated)
		return nil
	}
	ctx := r.Context()
	acctID := localapi.DefaultAccountID
	if existing, acctErr := ports.RequireAccount(ctx); acctErr == nil && strings.TrimSpace(existing) != "" {
		acctID = strings.TrimSpace(existing)
	}
	ctx = ports.WithAccount(ctx, acctID)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
		Subject:   "role:owner",
		UserID:    hugodUserID(caller.Actor),
		AccountID: acctID,
	})
	return r.WithContext(ctx)
}

// hugodUserID maps a hugod actor ("user:<ULID>", "local-owner", "bot:<id>") to Principal.UserID.
func hugodUserID(actor string) string {
	a := strings.TrimSpace(actor)
	if strings.HasPrefix(a, authzenforcer.UserSubjectPrefix) {
		return strings.TrimPrefix(a, authzenforcer.UserSubjectPrefix)
	}
	if strings.Contains(a, ":") {
		return ""
	}
	return a
}

// WriteHugodAuthError maps localapi auth errors to RFC-9457 401 (with WWW-Authenticate) or 403.
func WriteHugodAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, localapi.ErrUnauthenticated):
		w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnauthorized),
			Status:  http.StatusUnauthorized,
			Code:    httpx.CodeInvalidCredentials,
			Detail:  "authentication required",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	case errors.Is(err, localapi.ErrForbidden):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    httpx.CodeForbidden,
			Detail:  "insufficient permissions",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	default:
		httpx.FromError(w, r, err)
	}
}
