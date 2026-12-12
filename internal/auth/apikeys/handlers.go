package apikeys

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// HandlerOption customizes a Handler constructed by NewHandler.
type HandlerOption func(*Handler)

// WithHandlerClock sets the clock used for idempotency TTL expiration.
func WithHandlerClock(clk ports.Clock) HandlerOption {
	return func(h *Handler) {
		if clk != nil {
			h.clock = clk
		}
	}
}

// WithHandlerLogger sets the structured logger for HTTP handler diagnostics.
func WithHandlerLogger(logger *slog.Logger) HandlerOption {
	return func(h *Handler) {
		if logger != nil {
			h.logger = logger
		}
	}
}

// WithIdempotencyTTL overrides the idempotency entry retention window.
func WithIdempotencyTTL(ttl time.Duration) HandlerOption {
	return func(h *Handler) {
		if ttl > 0 {
			h.idempotencyTTL = ttl
		}
	}
}

type idempotencyEntryKey struct {
	accountID string
	key       string
}

// idempotencyEntry records a completed mutation without storing any plaintext
// API key secret so retries remain safe and secrets never persist at rest.
type idempotencyEntry struct {
	method      string
	path        string
	requestHash string
	statusCode  int
	keyID       string
	expiresAt   time.Time
}

// Handler implements the OpenAPI `listApiKeys`, `createApiKey`, and
// `revokeApiKey` operations using generated `api/gen` types only.
type Handler struct {
	svc            *Service
	logger         *slog.Logger
	clock          ports.Clock
	idempotencyTTL time.Duration

	idemMu       sync.Mutex
	idempotency  map[idempotencyEntryKey]idempotencyEntry
	idemInflight map[idempotencyEntryKey]*idemCall
}

type idemCall struct {
	done chan struct{}
}

// NewHandler constructs an HTTP Handler backed by svc.
func NewHandler(svc *Service, opts ...HandlerOption) *Handler {
	h := &Handler{
		svc:            svc,
		logger:         slog.New(slog.DiscardHandler),
		clock:          ports.RealClock{},
		idempotencyTTL: httpx.DefaultIdempotencyTTL,
		idempotency:    make(map[idempotencyEntryKey]idempotencyEntry),
		idemInflight:   make(map[idempotencyEntryKey]*idemCall),
	}
	if svc != nil {
		if svc.logger != nil {
			h.logger = svc.logger
		}
		if svc.clock != nil {
			h.clock = svc.clock
		}
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

// ListApiKeys handles `GET /api/v1/api-keys`.
func (h *Handler) ListApiKeys(w http.ResponseWriter, r *http.Request, _ gen.ListApiKeysParams) {
	principal, ok := enforcer.PrincipalFromContext(r.Context())
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return
	}
	if h == nil || h.svc == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("api key service unavailable"))
		return
	}

	page, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	res, err := h.svc.List(r.Context(), principal, page.ListOpts(nil))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	if res.NextCursor != nil && *res.NextCursor != "" {
		httpx.WriteNextLink(w, r, *res.NextCursor)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, res)
}

// CreateApiKey handles `POST /api/v1/api-keys`.
func (h *Handler) CreateApiKey(w http.ResponseWriter, r *http.Request, params gen.CreateApiKeyParams) {
	principal, ok := enforcer.PrincipalFromContext(r.Context())
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return
	}
	if h == nil || h.svc == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("api key service unavailable"))
		return
	}

	idemKey, hasIdem, validIdem := extractIdempotencyKey(r, params.IdempotencyKey)
	if hasIdem && !validIdem {
		writeInvalidIdempotencyKey(w, r)
		return
	}

	body, err := readBoundedBody(w, r, httpx.DefaultMaxBodyBytes)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	reqPath := r.URL.Path
	reqHash := httpx.HashRequest(http.MethodPost, reqPath, body)
	var releaseIdem func()
	if hasIdem {
		existing, found, release, waitErr := h.acquireIdempotency(r.Context(), principal.AccountID, idemKey)
		if waitErr != nil {
			httpx.FromError(w, r, waitErr)
			return
		}
		if found {
			if existing.requestHash != reqHash || existing.method != http.MethodPost || existing.path != reqPath {
				writeIdempotencyConflict(w, r)
				return
			}
			// Safe idempotent replay: fetch key metadata without ever storing
			// or re-minting plaintext secret material.
			meta, mErr := h.svc.GetMetadata(r.Context(), principal.AccountID, existing.keyID)
			if mErr != nil {
				httpx.FromError(w, r, mErr)
				return
			}
			replay := gen.ApiKeyCreated{
				Id:         meta.Id,
				Name:       meta.Name,
				Scopes:     meta.Scopes,
				LastUsedAt: meta.LastUsedAt,
				RevokedAt:  meta.RevokedAt,
				CreatedAt:  meta.CreatedAt,
			}
			w.Header().Set("Cache-Control", "no-store")
			_ = httpx.WriteJSON(w, http.StatusOK, replay)
			return
		}
		releaseIdem = release
		defer releaseIdem()
	}

	var req gen.CreateApiKeyRequest
	if err := decodeJSONStrict(body, &req); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	var name string
	if req.Name != nil {
		name = *req.Name
	}
	var scopes []string
	if req.Scopes != nil {
		scopes = *req.Scopes
	}

	created, err := h.svc.Create(r.Context(), principal, name, scopes)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if hasIdem {
		h.storeIdempotency(principal.AccountID, idemKey, idempotencyEntry{
			method:      http.MethodPost,
			path:        reqPath,
			requestHash: reqHash,
			statusCode:  http.StatusOK,
			keyID:       created.Id,
			expiresAt:   h.clock.Now().UTC().Add(h.idempotencyTTL),
		})
	}

	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, created)
}

// RevokeApiKey handles `DELETE /api/v1/api-keys/{keyId}`.
func (h *Handler) RevokeApiKey(w http.ResponseWriter, r *http.Request, keyId string, params gen.RevokeApiKeyParams) {
	principal, ok := enforcer.PrincipalFromContext(r.Context())
	if !ok {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return
	}
	if h == nil || h.svc == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("api key service unavailable"))
		return
	}

	idemKey, hasIdem, validIdem := extractIdempotencyKey(r, params.IdempotencyKey)
	if hasIdem && !validIdem {
		writeInvalidIdempotencyKey(w, r)
		return
	}

	reqPath := r.URL.Path
	reqHash := httpx.HashRequest(http.MethodDelete, reqPath, nil)
	if hasIdem {
		existing, found, release, waitErr := h.acquireIdempotency(r.Context(), principal.AccountID, idemKey)
		if waitErr != nil {
			httpx.FromError(w, r, waitErr)
			return
		}
		if found {
			if existing.requestHash != reqHash || existing.method != http.MethodDelete || existing.path != reqPath {
				writeIdempotencyConflict(w, r)
				return
			}
			if existing.statusCode == http.StatusNoContent {
				buildinfo.WriteHealthHeader(w)
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		} else {
			defer release()
		}
	}

	if err := h.svc.Revoke(r.Context(), principal, keyId); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			enforcer.RejectCrossTenant(
				w,
				r,
				principal,
				"api_key",
				"admin",
				h.svc.Auditor(),
				h.svc.Enforcer(),
				h.logger,
			)
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	if hasIdem {
		h.storeIdempotency(principal.AccountID, idemKey, idempotencyEntry{
			method:      http.MethodDelete,
			path:        reqPath,
			requestHash: reqHash,
			statusCode:  http.StatusNoContent,
			keyID:       strings.TrimSpace(keyId),
			expiresAt:   h.clock.Now().UTC().Add(h.idempotencyTTL),
		})
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) acquireIdempotency(ctx context.Context, accountID, key string) (idempotencyEntry, bool, func(), error) {
	k := idempotencyEntryKey{accountID: accountID, key: key}
	for {
		now := h.clock.Now().UTC()
		h.idemMu.Lock()
		if entry, ok := h.idempotency[k]; ok {
			if entry.expiresAt.IsZero() || now.Before(entry.expiresAt) {
				h.idemMu.Unlock()
				return entry, true, nil, nil
			}
			delete(h.idempotency, k)
		}
		if active, ok := h.idemInflight[k]; ok {
			h.idemMu.Unlock()
			select {
			case <-active.done:
				continue
			case <-ctx.Done():
				return idempotencyEntry{}, false, nil, ctx.Err()
			}
		}
		call := &idemCall{done: make(chan struct{})}
		h.idemInflight[k] = call
		h.idemMu.Unlock()
		release := func() {
			h.idemMu.Lock()
			delete(h.idemInflight, k)
			h.idemMu.Unlock()
			close(call.done)
		}
		return idempotencyEntry{}, false, release, nil
	}
}

func (h *Handler) storeIdempotency(accountID, key string, entry idempotencyEntry) {
	now := h.clock.Now().UTC()
	h.idemMu.Lock()
	defer h.idemMu.Unlock()
	if len(h.idempotency) > 4096 {
		for k, v := range h.idempotency {
			if !v.expiresAt.IsZero() && !now.Before(v.expiresAt) {
				delete(h.idempotency, k)
			}
		}
	}
	h.idempotency[idempotencyEntryKey{accountID: accountID, key: key}] = entry
}

func extractIdempotencyKey(r *http.Request, paramKey *gen.IdempotencyKey) (string, bool, bool) {
	raw := ""
	if paramKey != nil && *paramKey != "" {
		raw = *paramKey
	} else if r != nil {
		raw = r.Header.Get(httpx.HeaderIdempotencyKey)
	}
	if raw == "" {
		return "", false, true
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > httpx.MaxIdempotencyKeyLength {
		return "", true, false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c < 0x21 || c > 0x7e {
			return "", true, false
		}
	}
	return trimmed, true, true
}

func writeInvalidIdempotencyKey(w http.ResponseWriter, r *http.Request) {
	httpx.ErrorContext(
		w,
		r.Context(),
		http.StatusBadRequest,
		httpx.CodeInvalidRequest,
		httpx.Problem{
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
			Pointer: "/header/Idempotency-Key",
		},
	)
}

func writeIdempotencyConflict(w http.ResponseWriter, r *http.Request) {
	httpx.ErrorContext(
		w,
		r.Context(),
		http.StatusConflict,
		httpx.CodeIdempotencyKeyReuse,
		httpx.Problem{
			Status: http.StatusConflict,
			Code:   httpx.CodeIdempotencyKeyReuse,
			Detail: "Idempotency-Key was previously used with a different request payload",
		},
	)
}

func readBoundedBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	if r.ContentLength > maxBytes {
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}
	limited := http.MaxBytesReader(w, r.Body, maxBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	return body, nil
}

func decodeJSONStrict(body []byte, dst any) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return errors.New("request body must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return errors.New("malformed JSON request body")
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing tokens in JSON request body")
	}
	return nil
}

type apiKeysServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer composes h onto base so ListApiKeys, CreateApiKey, and
// RevokeApiKey are served by h while every other operation delegates to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newAPIKeysServer(base, h, nil)
	s.resolve()
	return s
}

func newAPIKeysServer(base gen.ServerInterface, h *Handler, a *app.App) *apiKeysServer {
	if prev, ok := base.(*apiKeysServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &apiKeysServer{handler: h, base: base, app: a}
}

func (s *apiKeysServer) resolve() {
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

func (s *apiKeysServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *apiKeysServer) ListApiKeys(w http.ResponseWriter, r *http.Request, params gen.ListApiKeysParams) {
	s.handler.ListApiKeys(w, r, params)
}

func (s *apiKeysServer) CreateApiKey(w http.ResponseWriter, r *http.Request, params gen.CreateApiKeyParams) {
	s.handler.CreateApiKey(w, r, params)
}

func (s *apiKeysServer) RevokeApiKey(w http.ResponseWriter, r *http.Request, keyId string, params gen.RevokeApiKeyParams) {
	s.handler.RevokeApiKey(w, r, keyId, params)
}

type coreAccountLookup struct {
	accounts *corestore.AccountRepo
}

func (l coreAccountLookup) ResolveAccountID(ctx context.Context, idOrSlug string) (string, string, bool) {
	if l.accounts == nil {
		return "", "", false
	}
	trimmed := strings.TrimSpace(idOrSlug)
	if trimmed == "" {
		return "", "", false
	}
	if corestore.IsValidULID(trimmed) {
		if acct, err := l.accounts.Get(ctx, trimmed); err == nil {
			return acct.ID, acct.Slug, true
		}
	}
	if acct, err := l.accounts.GetBySlug(ctx, trimmed); err == nil {
		return acct.ID, acct.Slug, true
	}
	return "", "", false
}

// WireApp wires the account API keys service, `hugo_sk_…` bearer authenticator,
// and `listApiKeys`/`createApiKey`/`revokeApiKey` HTTP handlers into
// `hugo-cloud`'s API App from `cmd/hugo-cloud/wire.go`. It composes API key
// authentication alongside session JWT authentication on the shared Casbin
// enforcement middleware so both credentials work uniformly across every route.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return
	}

	rawEnf, ok := a.Repos.Lookup("authz.enforcer")
	if !ok {
		return
	}
	enf, ok := rawEnf.(*enforcer.Enforcer)
	if !ok || enf == nil {
		return
	}

	var (
		refusalAuditor  enforcer.AuditRecorder
		mutationAuditor MutationAuditor
	)
	if appStore, appErr := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		refusalAuditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
		mutationAuditor = NewAuditChainMutationAuditor(appStore.AuditChain())
	}

	svc, err := NewService(ServiceConfig{
		Repo:            store.APIKeys(),
		Enforcer:        enf,
		Auditor:         refusalAuditor,
		MutationAuditor: mutationAuditor,
		Logger:          a.Logger,
		Clock:           a.Clock,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_service_failed"),
			)
		}
		return
	}

	keyAuthn, err := NewBearerAuthenticator(AuthenticatorConfig{
		Service:  svc,
		Accounts: store.Accounts(),
		Clock:    a.Clock,
		Logger:   a.Logger,
	})
	if err != nil {
		return
	}

	a.Repos.Register("auth.apikeys.service", svc)
	a.Repos.Register("auth.apikeys.authenticator", keyAuthn)

	handler := NewHandler(svc, WithHandlerLogger(a.Logger), WithHandlerClock(a.Clock))
	srv := newAPIKeysServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv

	// Compose `hugo_sk_…` API key authentication with session JWT authentication
	// on the shared Casbin enforcer middleware.
	var jwtFallback enforcer.Authenticator
	signingKey := resolveAppSessionSigningKey(context.Background(), a)
	jwtAuthn, jwtErr := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey:     signingKey,
		Env:            a.Config.Env,
		ExpectedIssuer: a.Config.BaseURL,
		Store:          store,
		Clock:          a.Clock,
	})
	if jwtErr != nil {
		jwtFallback = enforcer.AuthenticatorFunc(func(context.Context, *http.Request) (enforcer.Principal, error) {
			return enforcer.Principal{}, enforcer.ErrUnauthenticated
		})
	} else {
		jwtFallback = jwtAuthn
	}

	compositeAuthn := NewCompositeAuthenticator(keyAuthn, jwtFallback)
	mw, mwErr := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: compositeAuthn,
		Spec:          a.PlannedSpec,
		AccountLookup: coreAccountLookup{accounts: store.Accounts()},
		Auditor:       refusalAuditor,
		Logger:        a.Logger,
		Clock:         a.Clock,
	})
	if mwErr != nil {
		return
	}

	// Replace the JWT-only enforcer middleware installed by enforcer.WireApp in
	// place so API key bearer tokens are not rejected before reaching the
	// composite authenticator.
	replaced := false
	for i, existing := range a.APIMiddlewares {
		if isEnforcerMiddlewareHandler(existing) {
			a.APIMiddlewares[i] = mw.Handler
			replaced = true
		}
	}
	if !replaced {
		a.APIMiddlewares = append(a.APIMiddlewares, mw.Handler)
	}
}

func isEnforcerMiddlewareHandler(fn gen.MiddlewareFunc) bool {
	if fn == nil {
		return false
	}
	pc := reflect.ValueOf(fn).Pointer()
	if pc == 0 {
		return false
	}
	rf := runtime.FuncForPC(pc)
	if rf == nil {
		return false
	}
	return strings.Contains(rf.Name(), "internal/authz/enforcer.(*Middleware).Handler")
}

func resolveAppSessionSigningKey(ctx context.Context, a *app.App) string {
	if a == nil || a.Secrets == nil {
		return ""
	}
	if val, err := a.Secrets.Get(ctx, "env:SESSION_SIGNING_KEY"); err == nil {
		trimmed := strings.TrimSpace(val)
		if trimmed != "" && trimmed != "__GENERATE_HEX32__" {
			if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
				if gsmVal, gsmErr := a.Secrets.Get(ctx, trimmed); gsmErr == nil && strings.TrimSpace(gsmVal) != "" {
					return strings.TrimSpace(gsmVal)
				}
			} else {
				return trimmed
			}
		}
	}
	for _, key := range []string{"SESSION_SIGNING_KEY", "hugo-session-signing-key"} {
		if id, ok := a.Config.SecretIDs[key]; ok && strings.TrimSpace(id) != "" {
			ref := strings.TrimSpace(id)
			if !strings.HasPrefix(strings.ToLower(ref), string(ports.SecretSchemeGSM)+":") {
				ref = string(ports.SecretSchemeGSM) + ":" + ref
			}
			if gsmVal, err := a.Secrets.Get(ctx, ref); err == nil && strings.TrimSpace(gsmVal) != "" {
				return strings.TrimSpace(gsmVal)
			}
		}
	}
	return ""
}
