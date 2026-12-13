package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// LocalStore stores push token records on the bot side (`hugod`) scoped by
// tenant account (`ports.RequireAccount(ctx)`).
type LocalStore interface {
	Get(ctx context.Context, id string) (corestore.PushToken, error)
	List(ctx context.Context, opts ports.ListOpts) (ports.Page[corestore.PushToken], error)
	Put(ctx context.Context, item corestore.PushToken) error
	Delete(ctx context.Context, id string) error
}

// LocalMemoryStore is a concurrency-safe, tenant-scoped in-memory LocalStore
// for `hugod` push token registrations and command appliers.
type LocalMemoryStore struct {
	mu      sync.RWMutex
	byAcct  map[string]map[string]corestore.PushToken
	byToken map[string]tokenOwner
}

type tokenOwner struct {
	accountID string
	id        string
}

// NewLocalMemoryStore returns an initialized LocalMemoryStore.
func NewLocalMemoryStore() *LocalMemoryStore {
	return &LocalMemoryStore{
		byAcct:  make(map[string]map[string]corestore.PushToken),
		byToken: make(map[string]tokenOwner),
	}
}

// Get returns the push token with id within the caller's tenant account, or
// ports.ErrNotFound.
func (s *LocalMemoryStore) Get(ctx context.Context, id string) (corestore.PushToken, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return corestore.PushToken{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.byAcct[acct][id]
	if !ok {
		return corestore.PushToken{}, ports.ErrNotFound
	}
	return rec, nil
}

// List lists push tokens within the caller's tenant account, supporting
// optional `user_id` and `platform` filters.
func (s *LocalMemoryStore) List(ctx context.Context, opts ports.ListOpts) (ports.Page[corestore.PushToken], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[corestore.PushToken]{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.byAcct[acct]
	items := make([]corestore.PushToken, 0, len(bucket))
	for _, rec := range bucket {
		if uid := opts.Filter["user_id"]; uid != "" && rec.UserID != uid {
			continue
		}
		if plat := opts.Filter["platform"]; plat != "" && rec.Platform != plat {
			continue
		}
		items = append(items, rec)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return ports.Page[corestore.PushToken]{Items: items}, nil
}

// Put upserts item within the caller's tenant account, rejecting cross-tenant
// token or ID clashes with ports.ErrConflict.
func (s *LocalMemoryStore) Put(ctx context.Context, item corestore.PushToken) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.UserID) == "" || strings.TrimSpace(item.Platform) == "" {
		return ports.ErrInvalidInput
	}
	item.AccountID = acct

	s.mu.Lock()
	defer s.mu.Unlock()

	for otherAcct, rows := range s.byAcct {
		if otherAcct != acct {
			if _, clash := rows[item.ID]; clash {
				return ports.ErrConflict
			}
		}
	}

	if item.Token != "" {
		if owner, exists := s.byToken[item.Token]; exists {
			if owner.accountID != acct || owner.id != item.ID {
				return ports.ErrConflict
			}
		}
	}

	if s.byAcct[acct] == nil {
		s.byAcct[acct] = make(map[string]corestore.PushToken)
	}
	if prev, had := s.byAcct[acct][item.ID]; had && prev.Token != "" && prev.Token != item.Token {
		delete(s.byToken, prev.Token)
	}
	s.byAcct[acct][item.ID] = item
	if item.Token != "" {
		s.byToken[item.Token] = tokenOwner{accountID: acct, id: item.ID}
	}
	return nil
}

// Delete removes id from the caller's tenant account, returning
// ports.ErrNotFound if it does not exist in that account.
func (s *LocalMemoryStore) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.byAcct[acct][id]
	if !ok {
		return ports.ErrNotFound
	}
	delete(s.byAcct[acct], id)
	if rec.Token != "" {
		delete(s.byToken, rec.Token)
	}
	return nil
}

// OwnerAccountOf reports which account owns id (if any) so cross-tenant probes
// can be distinguished internally without leaking existence in responses.
func (s *LocalMemoryStore) OwnerAccountOf(id string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for acct, rows := range s.byAcct {
		if _, ok := rows[id]; ok {
			return acct, true
		}
	}
	return "", false
}

// RegisterAppliers registers bot-side command appliers for
// `push.token.register` and `push.token.delete` on reg.
func RegisterAppliers(reg ports.Appliers, store LocalStore, logger *slog.Logger) error {
	if reg == nil {
		return ports.ErrInvalidInput
	}
	if store == nil {
		store = NewLocalMemoryStore()
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	if err := reg.Register(CommandRegisterPushToken, newRegisterApplier(store, logger)); err != nil {
		return err
	}
	if err := reg.Register(CommandDeletePushToken, newDeleteApplier(store, logger)); err != nil {
		return err
	}
	return nil
}

func newRegisterApplier(store LocalStore, logger *slog.Logger) ports.CommandApplier {
	return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		if strings.TrimSpace(cmd.AccountID) == "" {
			return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
		}
		var payload RegisterPushTokenCommandPayload
		if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
			return ports.CommandResult{Rejected: true, Reason: "invalid payload"}, nil
		}
		payload.ID = strings.TrimSpace(payload.ID)
		payload.UserID = strings.TrimSpace(payload.UserID)
		payload.Platform = strings.ToLower(strings.TrimSpace(payload.Platform))
		if payload.ID == "" || payload.UserID == "" || !gen.PushTokenPlatform(payload.Platform).Valid() {
			return ports.CommandResult{Rejected: true, Reason: "invalid push token command fields"}, nil
		}
		createdAt := payload.CreatedAt.UTC()
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
		}

		tenantCtx := ports.WithAccount(ctx, cmd.AccountID)
		rec := corestore.PushToken{
			ID:        payload.ID,
			AccountID: cmd.AccountID,
			UserID:    payload.UserID,
			Platform:  payload.Platform,
			CreatedAt: createdAt,
		}
		if err := store.Put(tenantCtx, rec); err != nil {
			if errors.Is(err, ports.ErrConflict) || errors.Is(err, ports.ErrInvalidInput) {
				return ports.CommandResult{Rejected: true, Reason: err.Error()}, nil
			}
			return ports.CommandResult{}, err
		}

		logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
			slog.String("account_id", cmd.AccountID),
			slog.String("bot_id", cmd.DeviceID),
			slog.String("run_id", ""),
			slog.String("outcome", "applier_registered"),
		)
		data, _ := json.Marshal(map[string]any{"id": rec.ID, "platform": rec.Platform})
		return ports.CommandResult{Data: data}, nil
	}
}

func newDeleteApplier(store LocalStore, logger *slog.Logger) ports.CommandApplier {
	return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		if strings.TrimSpace(cmd.AccountID) == "" {
			return ports.CommandResult{Rejected: true, Reason: "missing account_id"}, nil
		}
		var payload DeletePushTokenCommandPayload
		if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
			return ports.CommandResult{Rejected: true, Reason: "invalid payload"}, nil
		}
		payload.TokenID = strings.TrimSpace(payload.TokenID)
		if payload.TokenID == "" {
			return ports.CommandResult{Rejected: true, Reason: "missing token_id"}, nil
		}

		tenantCtx := ports.WithAccount(ctx, cmd.AccountID)
		if err := store.Delete(tenantCtx, payload.TokenID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return ports.CommandResult{}, err
		}

		logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
			slog.String("account_id", cmd.AccountID),
			slog.String("bot_id", cmd.DeviceID),
			slog.String("run_id", ""),
			slog.String("outcome", "applier_deleted"),
		)
		data, _ := json.Marshal(map[string]any{"token_id": payload.TokenID, "deleted": true})
		return ports.CommandResult{Data: data}, nil
	}
}

// LocalHandler serves `POST /api/v1/push/tokens` and
// `DELETE /api/v1/push/tokens/{tokenId}` on `hugod` using the local store and
// localapi identity/scope enforcement so `hugod` serves the exact same OpenAPI
// contract as `hugo-cloud`.
type LocalHandler struct {
	store         LocalStore
	idempotencyMW *httpx.IdempotencyMiddleware
	clock         ports.Clock
	newID         func() string
	logger        *slog.Logger
}

// LocalConfig configures a bot-side LocalHandler.
type LocalConfig struct {
	Store           LocalStore
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	Clock           ports.Clock
	NewID           func() string
	Logger          *slog.Logger
}

// NewLocalHandler constructs a bot-side LocalHandler.
func NewLocalHandler(cfg LocalConfig) *LocalHandler {
	store := cfg.Store
	if store == nil {
		store = NewLocalMemoryStore()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	newID := cfg.NewID
	if newID == nil {
		newID = corestore.NewULID
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	idempRepo := cfg.IdempotencyRepo
	if idempRepo == nil {
		idempRepo = fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	}
	idempMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  idempRepo,
		Clock: clk,
	})
	return &LocalHandler{
		store:         store,
		idempotencyMW: idempMW,
		clock:         clk,
		newID:         newID,
		logger:        logger,
	}
}

// RegisterPushToken handles `POST /api/v1/push/tokens` on `hugod`.
func (h *LocalHandler) RegisterPushToken(w http.ResponseWriter, r *http.Request, _ gen.RegisterPushTokenParams) {
	coreHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ident, ok := h.authorizeLocal(w, r)
		if !ok {
			return
		}

		var body gen.RegisterPushTokenJSONRequestBody
		if err := decodeStrictJSON(r.Body, &body); err != nil {
			h.logLocal(r.Context(), ident.AccountID, "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		platform, token, _, fieldErr := validateRegisterRequest(&body)
		if fieldErr != nil {
			h.logLocal(r.Context(), ident.AccountID, "validation_failed")
			httpx.FromError(w, r, fieldErr)
			return
		}

		tenantCtx := ports.WithAccount(r.Context(), ident.AccountID)
		userID := localUserID(ident)

		// Idempotent re-registration for same (account, user, token).
		page, err := h.store.List(tenantCtx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"user_id": userID},
		})
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		for _, item := range page.Items {
			if item.Token == token {
				if item.Platform != platform {
					item.Platform = platform
					if putErr := h.store.Put(tenantCtx, item); putErr != nil {
						httpx.FromError(w, r, putErr)
						return
					}
				}
				h.logLocal(r.Context(), ident.AccountID, "registered")
				resp := gen.RegisterPushToken200JSONResponse{
					Body:    toGenPushToken(item),
					Headers: registerSuccessHeaders(),
				}
				_ = resp.VisitRegisterPushTokenResponse(w)
				return
			}
		}

		rec := corestore.PushToken{
			ID:        h.newID(),
			AccountID: ident.AccountID,
			UserID:    userID,
			Platform:  platform,
			Token:     token,
			CreatedAt: h.clock.Now().UTC(),
		}
		if err := h.store.Put(tenantCtx, rec); err != nil {
			if errors.Is(err, ports.ErrConflict) {
				httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, errors.New("push token already registered"))
				return
			}
			httpx.FromError(w, r, err)
			return
		}

		h.logLocal(r.Context(), ident.AccountID, "registered")
		resp := gen.RegisterPushToken200JSONResponse{
			Body:    toGenPushToken(rec),
			Headers: registerSuccessHeaders(),
		}
		_ = resp.VisitRegisterPushTokenResponse(w)
	})

	if h.idempotencyMW != nil {
		h.idempotencyMW.Middleware(coreHandler).ServeHTTP(w, r)
		return
	}
	coreHandler.ServeHTTP(w, r)
}

// DeletePushToken handles `DELETE /api/v1/push/tokens/{tokenId}` on `hugod`.
func (h *LocalHandler) DeletePushToken(w http.ResponseWriter, r *http.Request, tokenId string, _ gen.DeletePushTokenParams) {
	coreHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ident, ok := h.authorizeLocal(w, r)
		if !ok {
			return
		}

		id, fieldErr := validateTokenID(tokenId)
		if fieldErr != nil {
			h.logLocal(r.Context(), ident.AccountID, "validation_failed")
			httpx.FromError(w, r, fieldErr)
			return
		}

		tenantCtx := ports.WithAccount(r.Context(), ident.AccountID)
		existing, err := h.store.Get(tenantCtx, id)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.logLocal(r.Context(), ident.AccountID, "not_found")
				httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
				return
			}
			httpx.FromError(w, r, err)
			return
		}
		if existing.UserID != localUserID(ident) {
			h.logLocal(r.Context(), ident.AccountID, "owner_mismatch_not_found")
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
			return
		}

		if err := h.store.Delete(tenantCtx, id); err != nil {
			httpx.FromError(w, r, err)
			return
		}

		h.logLocal(r.Context(), ident.AccountID, "deleted")
		resp := gen.DeletePushToken204Response{
			Headers: deleteSuccessHeaders(),
		}
		_ = resp.VisitDeletePushTokenResponse(w)
	})

	if h.idempotencyMW != nil {
		h.idempotencyMW.Middleware(coreHandler).ServeHTTP(w, r)
		return
	}
	coreHandler.ServeHTTP(w, r)
}

// LocalOperationKeys returns the OpenAPI operation keys implemented by
// LocalHandler on `hugod`.
func LocalOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodPost, Path: "/api/v1/push/tokens"}:             {},
		{Method: http.MethodDelete, Path: "/api/v1/push/tokens/{tokenId}"}: {},
	}
}

// Router returns a Chi router mounting `registerPushToken` and
// `deletePushToken` directly on LocalHandler.
func (h *LocalHandler) Router() http.Handler {
	r := chi.NewRouter()
	r.Post("/api/v1/push/tokens", func(w http.ResponseWriter, req *http.Request) {
		var params gen.RegisterPushTokenParams
		if k := req.Header.Get(httpx.HeaderIdempotencyKey); k != "" {
			params.IdempotencyKey = &k
		}
		h.RegisterPushToken(w, req, params)
	})
	r.Delete("/api/v1/push/tokens/{tokenId}", func(w http.ResponseWriter, req *http.Request) {
		var params gen.DeletePushTokenParams
		if k := req.Header.Get(httpx.HeaderIdempotencyKey); k != "" {
			params.IdempotencyKey = &k
		}
		h.DeletePushToken(w, req, chi.URLParam(req, "tokenId"), params)
	})
	return r
}

// WireBot registers the push command appliers on `a.Appliers` and installs
// LocalHandler as an API middleware on `hugod`'s bot App so `hugod` serves both
// push operations locally and over authenticated tunnel streams.
func WireBot(a *botapp.App) error {
	if a == nil {
		return errors.New("push: bot app is required")
	}
	store := NewLocalMemoryStore()
	if a.Appliers != nil {
		if err := RegisterAppliers(a.Appliers, store, a.Logger); err != nil {
			return fmt.Errorf("push: register appliers: %w", err)
		}
	}

	localHandler := NewLocalHandler(LocalConfig{
		Store:  store,
		Clock:  a.Clock,
		Logger: a.Logger,
	})
	sub := localHandler.Router()
	ops := LocalOperationKeys()

	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if rctx := chi.RouteContext(r.Context()); rctx != nil {
				key := gen.OperationKey{
					Method: strings.ToUpper(r.Method),
					Path:   rctx.RoutePattern(),
				}
				if _, matched := ops[key]; matched {
					sub.ServeHTTP(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	return nil
}

func (h *LocalHandler) authorizeLocal(w http.ResponseWriter, r *http.Request) (localapi.Identity, bool) {
	ident, ok := localapi.IdentityFromContext(r.Context())
	if !ok {
		h.logLocal(r.Context(), "", "unauthenticated")
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return localapi.Identity{}, false
	}
	if ident.AccountID == "" {
		ident.AccountID = localapi.DefaultAccountID
	}
	if !ident.IsOwner {
		allowed := false
		for _, s := range ident.Scopes {
			s = strings.TrimSpace(s)
			if s == "*" || s == "self:write" || s == "self:*" {
				allowed = true
				break
			}
		}
		if !allowed {
			h.logLocal(r.Context(), ident.AccountID, "forbidden")
			httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return localapi.Identity{}, false
		}
	}
	return ident, true
}

func localUserID(ident localapi.Identity) string {
	actor := strings.TrimSpace(ident.Actor)
	if corestore.IsValidULID(actor) {
		return actor
	}
	// Deterministic local owner ULID when running unlinked on hugod.
	return "01J00000000000000000000001"
}

func (h *LocalHandler) logLocal(ctx context.Context, accountID, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
