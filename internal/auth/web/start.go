package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	sso "github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CallbackPath is the canonical HUGO browser OIDC callback route.
	CallbackPath = "/api/v1/auth/sso/callback"

	defaultReturnTrackerTTL = 10 * time.Minute
	maxReturnTrackerEntries = 10_000
	maxLoginHintLength      = 320
)

// HandlerConfig configures the browser SSO and session refresh HTTP handlers.
type HandlerConfig struct {
	// Kit is the ssokit wrapper configured with Browser, Validator, and Linker.
	Kit *kit.Kit

	// Parties resolves enabled provider configurations (including RedirectURIs)
	// for strict `return_to` allowlist validation.
	Parties ssooidc.PartySource

	// Sessions issues EdDSA access JWTs, rotating refresh tokens, and chooser tickets.
	Sessions *SessionService

	// BaseURL is the canonical public base URL (e.g. `https://hugo.localtest.me`).
	BaseURL string

	// Clock supplies wall time for return-target TTL tracking.
	Clock ports.Clock

	// Logger receives structured `auth.auth_start_cb` events without tokens,
	// secrets, passwords, message content, or e-mail on auth refusal.
	Logger *slog.Logger

	// CallbackResolver optionally handles the post-Complete token validation
	// and account resolution step (e.g. Google/Gmail verified-email JIT
	// provisioning via internal/auth/googlejit while still delegating OIDC
	// validation to ssokit).
	CallbackResolver CallbackResolver
}

// CallbackResolution holds the resolved identity and accounts from an OIDC
// callback. When HasProvisioned is true, SsoCallback stamps Session.Provisioned.
type CallbackResolution struct {
	Identity       sso.Identity
	Accounts       []link.Account
	Provisioned    bool
	HasProvisioned bool
}

// CallbackResolver resolves a completed ssokit OIDC callback into linked
// accounts. Implementations MUST still validate the ID token via ssokit.
type CallbackResolver interface {
	ResolveCallback(ctx context.Context, cb ssooidc.Callback) (CallbackResolution, error)
}

// Handler serves `ssoStart`, `ssoCallback`, and `refreshSession`.
type Handler struct {
	kit      *kit.Kit
	parties  ssooidc.PartySource
	sessions *SessionService
	baseURL  string
	clock    ports.Clock
	logger   *slog.Logger

	resolverMu       sync.RWMutex
	callbackResolver CallbackResolver

	returnMu  sync.Mutex
	returnMap map[string]returnTarget
}

type returnTarget struct {
	url       string
	expiresAt time.Time
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg HandlerConfig) (*Handler, error) {
	if cfg.Kit == nil {
		return nil, errors.New("auth/web: kit is required")
	}
	if cfg.Sessions == nil {
		return nil, errors.New("auth/web: sessions service is required")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &Handler{
		kit:              cfg.Kit,
		parties:          cfg.Parties,
		sessions:         cfg.Sessions,
		baseURL:          strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		clock:            clk,
		logger:           cfg.Logger,
		callbackResolver: cfg.CallbackResolver,
		returnMap:        make(map[string]returnTarget),
	}, nil
}

// SetCallbackResolver installs or replaces the optional post-Complete callback
// resolver (used by CAP-AUTH-GMAIL-JIT wiring in cmd/hugo-cloud/wire.go).
func (h *Handler) SetCallbackResolver(resolver CallbackResolver) {
	if h == nil {
		return
	}
	h.resolverMu.Lock()
	h.callbackResolver = resolver
	h.resolverMu.Unlock()
}

func (h *Handler) getCallbackResolver() CallbackResolver {
	if h == nil {
		return nil
	}
	h.resolverMu.RLock()
	r := h.callbackResolver
	h.resolverMu.RUnlock()
	return r
}

// SsoStart implements `GET /api/v1/auth/sso/start` (gen.ServerInterface).
//
// It validates `return_to` strictly against the configured provider's
// `redirect_uris` allowlist (answering `422 validation_failed` with
// `pointer: "/return_to"` on any disallowed or malformed URI), delegates PKCE,
// state, nonce, and OIDC authorization URL generation to `ssokit`'s
// `Browser.Start`, forwards an optional `login_hint`, and redirects with `302`.
func (h *Handler) SsoStart(w http.ResponseWriter, r *http.Request, params gen.SsoStartParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if h == nil || h.kit == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	idp := strings.TrimSpace(derefParam(params.Idp, r.URL.Query().Get("idp")))
	returnTo := derefParam(params.ReturnTo, r.URL.Query().Get("return_to"))
	loginHint := strings.TrimSpace(derefParam(params.LoginHint, r.URL.Query().Get("login_hint")))

	if err := validateReturnToSyntax(returnTo); err != nil {
		h.logEvent(ctx, slog.LevelInfo, "", "start_invalid_return_to")
		kit.WriteError(w, r, ssooidc.ErrReturnTo)
		return
	}
	if idp == "" {
		h.logEvent(ctx, slog.LevelInfo, "", "start_missing_idp")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "idp is required",
			Pointer: "/idp",
		})
		return
	}
	if loginHint != "" && (len(loginHint) > maxLoginHintLength || strings.ContainsAny(loginHint, "\r\n")) {
		h.logEvent(ctx, slog.LevelInfo, "", "start_invalid_login_hint")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "login_hint is invalid",
			Pointer: "/login_hint",
		})
		return
	}

	redirectURI := returnTo
	postLoginReturnTo := ""

	if h.parties != nil {
		party, err := h.parties.Party(ctx, idp)
		if err != nil {
			h.logEvent(ctx, slog.LevelInfo, "", "start_provider_unavailable")
			kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
			return
		}
		if !slices.Contains(party.RedirectURIs, returnTo) {
			h.logEvent(ctx, slog.LevelInfo, "", "start_return_to_not_allowlisted")
			kit.WriteError(w, r, ssooidc.ErrReturnTo)
			return
		}

		// When return_to is an allowlisted app landing URL (such as
		// `https://hugo.localtest.me/`) and the provider also allowlists the
		// server's callback URI, route the IdP redirect through `/sso/callback`
		// so the backend can exchange the code, set the HttpOnly refresh cookie,
		// and redirect the browser cleanly to `return_to`.
		if !isCallbackURI(returnTo) {
			if cbURI, ok := selectCallbackRedirectURI(party.RedirectURIs, returnTo, h.baseURL); ok {
				redirectURI = cbURI
				postLoginReturnTo = returnTo
			}
		}
	}

	authorizeURL, err := h.kit.Start(ctx, idp, redirectURI)
	if err != nil {
		outcome := "start_error"
		level := slog.LevelWarn
		if errors.Is(err, ssooidc.ErrReturnTo) {
			outcome = "start_return_to_not_allowlisted"
			level = slog.LevelInfo
		} else if errors.Is(err, ssooidc.ErrProviderUnavailable) {
			outcome = "start_provider_unavailable"
			level = slog.LevelInfo
		}
		h.logEvent(ctx, level, "", outcome)
		kit.WriteError(w, r, err)
		return
	}

	if postLoginReturnTo != "" && postLoginReturnTo != redirectURI {
		if state := extractQueryParam(authorizeURL, "state"); state != "" {
			exp := h.clock.Now().UTC().Add(defaultReturnTrackerTTL)
			h.rememberReturnTarget(state, postLoginReturnTo, exp)
			if h.sessions != nil {
				if signedCookie, signErr := h.sessions.signReturnCookie(state, postLoginReturnTo, exp); signErr == nil {
					setReturnCookie(w, r, signedCookie, defaultReturnTrackerTTL)
				}
			}
		}
	}

	if loginHint != "" {
		if updated, ok := appendQueryParam(authorizeURL, "login_hint", loginHint); ok {
			authorizeURL = updated
		}
	}

	h.logEvent(ctx, slog.LevelInfo, "", "start_redirect")
	http.Redirect(w, r, authorizeURL, http.StatusFound)
}

func (h *Handler) rememberReturnTarget(state, returnTo string, exp time.Time) {
	key := HashRefreshToken(state)
	now := h.clock.Now().UTC()

	h.returnMu.Lock()
	defer h.returnMu.Unlock()

	for k, v := range h.returnMap {
		if !v.expiresAt.After(now) {
			delete(h.returnMap, k)
		}
	}
	if len(h.returnMap) >= maxReturnTrackerEntries {
		// Evict expired entries already removed; if still full, drop oldest key.
		var oldestKey string
		var oldestTime time.Time
		for k, v := range h.returnMap {
			if oldestKey == "" || v.expiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(h.returnMap, oldestKey)
		}
	}
	h.returnMap[key] = returnTarget{url: returnTo, expiresAt: exp}
}

func (h *Handler) consumeReturnTarget(r *http.Request, state string) string {
	now := h.clock.Now().UTC()
	var fromCookie string
	if h.sessions != nil && r != nil {
		if c, err := r.Cookie(ReturnCookieName); err == nil {
			if rt, ok := h.sessions.verifyReturnCookie(c.Value, state, now); ok {
				fromCookie = rt
			}
		}
	}

	key := HashRefreshToken(state)
	var fromMemory string
	h.returnMu.Lock()
	if entry, ok := h.returnMap[key]; ok {
		delete(h.returnMap, key)
		if entry.expiresAt.After(now) {
			fromMemory = entry.url
		}
	}
	h.returnMu.Unlock()

	if fromCookie != "" {
		return fromCookie
	}
	return fromMemory
}

func (h *Handler) isAllowedReturnTo(ctx context.Context, idp, returnTo string) bool {
	if validateReturnToSyntax(returnTo) != nil {
		return false
	}
	if h.parties == nil {
		return true
	}
	party, err := h.parties.Party(ctx, idp)
	if err != nil {
		return false
	}
	return slices.Contains(party.RedirectURIs, returnTo)
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, outcome string, extra ...slog.Attr) {
	if h == nil || h.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	h.logger.LogAttrs(ctx, level, LogEventName, attrs...)
}

func derefParam(p *string, fallback string) string {
	if p != nil {
		return *p
	}
	return fallback
}

func validateReturnToSyntax(raw string) error {
	if raw == "" || strings.ContainsAny(raw, "\r\n\t ") {
		return ssooidc.ErrReturnTo
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ssooidc.ErrReturnTo
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Fragment != "" || u.User != nil {
		return ssooidc.ErrReturnTo
	}
	return nil
}

func isCallbackURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.TrimRight(u.Path, "/") == CallbackPath
}

func selectCallbackRedirectURI(allowlist []string, returnTo, baseURL string) (string, bool) {
	if u, err := url.Parse(returnTo); err == nil && u.Scheme != "" && u.Host != "" {
		candidate := u.Scheme + "://" + u.Host + CallbackPath
		if slices.Contains(allowlist, candidate) {
			return candidate, true
		}
	}
	if baseURL != "" {
		candidate := strings.TrimRight(baseURL, "/") + CallbackPath
		if slices.Contains(allowlist, candidate) {
			return candidate, true
		}
	}
	return "", false
}

func extractQueryParam(rawURL, key string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u.Query().Get(key))
}

func appendQueryParam(rawURL, key, value string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String(), true
}

func setReturnCookie(w http.ResponseWriter, r *http.Request, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     ReturnCookieName,
		Value:    value,
		Path:     CallbackPath,
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearReturnCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     ReturnCookieName,
		Value:    "",
		Path:     CallbackPath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// WrapServer wraps base so SsoStart, SsoCallback, and RefreshSession are served
// by handler while all other generated operations delegate to base.
func WrapServer(base gen.ServerInterface, handler *Handler) gen.ServerInterface {
	s := newWebServer(base, handler, nil)
	s.resolve()
	return s
}

// webServer wraps the next gen.ServerInterface in hugo-cloud's composition root,
// handling `SsoStart`, `SsoCallback`, and `RefreshSession`.
type webServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

func newWebServer(base gen.ServerInterface, handler *Handler, a *app.App) *webServer {
	if prev, ok := base.(*webServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &webServer{
		handler: handler,
		base:    base,
		app:     a,
	}
}

func (s *webServer) resolve() {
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

func (s *webServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *webServer) SsoStart(w http.ResponseWriter, r *http.Request, params gen.SsoStartParams) {
	s.handler.SsoStart(w, r, params)
}

func (s *webServer) SsoCallback(w http.ResponseWriter, r *http.Request, params gen.SsoCallbackParams) {
	s.handler.SsoCallback(w, r, params)
}

func (s *webServer) RefreshSession(w http.ResponseWriter, r *http.Request, params gen.RefreshSessionParams) {
	s.handler.RefreshSession(w, r, params)
}

// WireApp wires `ssokit` (`kit.Kit`), `SessionService`, and the browser SSO
// (`ssoStart`, `ssoCallback`, `refreshSession`) handlers into hugo-cloud's API
// App from `cmd/hugo-cloud/wire.go` right after `authproviders.WireApp`.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	coreStore, ok := rawCore.(*corestore.Store)
	if !ok || coreStore == nil || coreStore.DB() == nil {
		return
	}

	var providerStore *authproviders.Store
	if raw, ok := a.Repos.Lookup(authproviders.RepoKeyProviderStore); ok {
		providerStore, _ = raw.(*authproviders.Store)
	}
	if providerStore == nil {
		var err error
		providerStore, err = authproviders.NewStore(
			coreStore.DB(),
			a.Secrets,
			authproviders.WithLogger(a.Logger),
		)
		if err != nil {
			logWireFailure(a.Logger, "wire_provider_store_failed")
			return
		}
		a.Repos.Register(authproviders.RepoKeyProviderStore, providerStore)
	}

	var stateStore ssooidc.StateStore
	if raw, ok := a.Repos.Lookup(authproviders.RepoKeyStateStore); ok {
		stateStore, _ = raw.(ssooidc.StateStore)
	}

	var dir link.Directory
	if raw, ok := a.Repos.Lookup("auth.directory"); ok {
		dir, _ = raw.(link.Directory)
	}
	if dir == nil {
		d, err := directory.New(directory.Config{
			DB:     coreStore.DB(),
			Clock:  a.Clock,
			Logger: a.Logger,
		})
		if err != nil {
			logWireFailure(a.Logger, "wire_directory_failed")
			return
		}
		dir = d
		a.Repos.Register("auth.directory", d)
	}

	var scopePolicy link.ScopePolicy
	if raw, ok := a.Repos.Lookup("auth.scope_policy"); ok {
		if sp, ok := raw.(link.ScopePolicy); ok {
			scopePolicy = sp
		} else if checker, ok := raw.(*directory.ScopePolicyChecker); ok && checker != nil {
			scopePolicy = checker.PolicyFunc()
		}
	}
	if scopePolicy == nil {
		checker, err := directory.DefaultScopePolicy()
		if err != nil {
			logWireFailure(a.Logger, "wire_scope_policy_failed")
			return
		}
		scopePolicy = checker.PolicyFunc()
		a.Repos.Register("auth.scope_policy", checker)
	}

	var staticIssuersRaw string
	if a.Secrets != nil {
		if val, err := a.Secrets.Get(context.Background(), "env:HUGO_OIDC_ISSUERS"); err == nil {
			staticIssuersRaw = strings.TrimSpace(val)
		}
	}

	var (
		loginsPtr    *telemetry.Int64Counter
		decisionsPtr *telemetry.Int64Counter
	)
	if a.Telemetry != nil && a.Telemetry.Instruments != nil {
		c := a.Telemetry.Instruments.AuthLogins
		loginsPtr = &c
		d := a.Telemetry.Instruments.AuthDecisions
		decisionsPtr = &d
	}

	var nowFn func() time.Time
	if a.Clock != nil {
		nowFn = a.Clock.Now
	}

	authKit, err := kit.New(kit.Config{
		StaticIssuersJSON: staticIssuersRaw,
		Providers:         providerStore,
		States:            stateStore,
		Secrets:           providerStore.SecretResolver(),
		Directory:         dir,
		Policy:            scopePolicy,
		Now:               nowFn,
		NewID:             directory.NewID,
		AuthLogins:        loginsPtr,
		AuthDecisions:     decisionsPtr,
		Logger:            a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_kit_failed")
		return
	}

	signingKey := resolveAppSessionSigningKey(context.Background(), a)
	sessions, err := NewSessionService(SessionConfig{
		DB:         coreStore.DB(),
		SigningKey: signingKey,
		Env:        a.Config.Env,
		Issuer:     a.Config.BaseURL,
		Clock:      a.Clock,
		Logger:     a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_session_service_failed")
		return
	}

	handler, err := NewHandler(HandlerConfig{
		Kit:      authKit,
		Parties:  provider.Parties(providerStore),
		Sessions: sessions,
		BaseURL:  a.Config.BaseURL,
		Clock:    a.Clock,
		Logger:   a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_handler_failed")
		return
	}

	a.Repos.Register("auth.kit", authKit)
	a.Repos.Register("auth.web.sessions", sessions)
	a.Repos.Register("auth.web.handler", handler)

	srv := newWebServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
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

func logWireFailure(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, LogEventName,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
