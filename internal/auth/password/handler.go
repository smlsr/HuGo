package password

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	sso "github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"go.opentelemetry.io/otel/attribute"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEventName is the structured slog event name for first-party password auth.
	LogEventName = "auth.password"

	// RepoKeyHandler is the app.Repos registration key for *Handler.
	RepoKeyHandler = "auth.password.handler"

	// AuthzObjProfile and AuthzActWrite match `x-authz: {obj: profile, act: write}` on changeMyPassword.
	AuthzObjProfile = "profile"
	AuthzActWrite   = "write"

	maxBodyBytes      = 16 * 1024
	maxIdentifierLen  = 320
	passwordIDPMarker = "password"
)

var (
	errUnauthenticated = errors.New("authentication required")
	errForbidden       = errors.New("insufficient permissions")
)

// Authorizer evaluates tenant-scoped Casbin authorization decisions.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// EnforcerResolver lazily resolves the active Casbin enforcer at request time.
type EnforcerResolver func() Authorizer

// HandlerConfig configures the password login, secret-gated signup, and self-service password rotation handlers.
type HandlerConfig struct {
	DB                *gorm.DB
	Sessions          *authweb.SessionService
	Authorizer        Authorizer
	EnforcerResolver  EnforcerResolver
	GrantSyncer       *authzgrants.Syncer
	Secrets           ports.Secrets
	GCPProject        string
	Env               string
	LookupEnv         func(string) (string, bool)
	Clock             ports.Clock
	Logger            *slog.Logger
	IPRateLimiter     *RateLimiter
	IdentRateLimiter  *RateLimiter
	TrustedProxyCIDRs []*net.IPNet
	Instruments       *telemetry.Instruments
}

// Handler serves `POST /api/v1/auth/password/login` (`passwordLogin`),
// `POST /api/v1/auth/signup` (`signUp`), and `PUT /api/v1/me/password`
// (`changeMyPassword`).
type Handler struct {
	store             *Store
	sessions          *authweb.SessionService
	authorizer        Authorizer
	enforcerFn        EnforcerResolver
	grantSyncer       *authzgrants.Syncer
	secrets           ports.Secrets
	gcpProject        string
	env               string
	lookupEnv         func(string) (string, bool)
	clock             ports.Clock
	logger            *slog.Logger
	ipLimiter         *RateLimiter
	idLimiter         *RateLimiter
	trustedProxyCIDRs []*net.IPNet
	instruments       *telemetry.Instruments
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg HandlerConfig) (*Handler, error) {
	if cfg.DB == nil {
		return nil, errors.New("password: DB is required")
	}
	if cfg.Sessions == nil {
		return nil, errors.New("password: Sessions is required")
	}
	store, err := NewStore(cfg.DB)
	if err != nil {
		return nil, err
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	ipLim := cfg.IPRateLimiter
	if ipLim == nil {
		ipLim = NewRateLimiter(defaultIPRateLimit, defaultRateWindow, clk)
	}
	trusted := append([]*net.IPNet(nil), cfg.TrustedProxyCIDRs...)
	if len(trusted) > 0 {
		ipLim.TrustedProxyCIDRs = trusted
	} else if len(ipLim.TrustedProxyCIDRs) > 0 {
		trusted = append([]*net.IPNet(nil), ipLim.TrustedProxyCIDRs...)
	}
	idLim := cfg.IdentRateLimiter
	if idLim == nil {
		idLim = NewRateLimiter(defaultIdentifierRateLimit, defaultRateWindow, clk)
	}
	grantSyncer := cfg.GrantSyncer
	if grantSyncer == nil {
		if gs, gsErr := authzgrants.New(authzgrants.Config{
			DB:     cfg.DB,
			Logger: logger,
			Clock:  clk,
		}); gsErr == nil {
			grantSyncer = gs
		}
	}
	return &Handler{
		store:             store,
		sessions:          cfg.Sessions,
		authorizer:        cfg.Authorizer,
		enforcerFn:        cfg.EnforcerResolver,
		grantSyncer:       grantSyncer,
		secrets:           cfg.Secrets,
		gcpProject:        strings.TrimSpace(cfg.GCPProject),
		env:               strings.TrimSpace(cfg.Env),
		lookupEnv:         cfg.LookupEnv,
		clock:             clk,
		logger:            logger,
		ipLimiter:         ipLim,
		idLimiter:         idLim,
		trustedProxyCIDRs: trusted,
		instruments:       cfg.Instruments,
	}, nil
}

// PasswordLogin implements `POST /api/v1/auth/password/login` (`gen.ServerInterface`).
func (h *Handler) PasswordLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if h == nil || h.store == nil || h.sessions == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	clientIP := extractClientIP(r, h.trustedProxyCIDRs)
	ipKey := hashRateKey("ip", clientIP)
	ipOK, ipRem := h.ipLimiter.Allow(ipKey)
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(ipRem))
	if !ipOK {
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "rate_limited")
		httpx.ErrorContext(w, ctx, http.StatusTooManyRequests, httpx.CodeRateLimited, httpx.Problem{
			Status: http.StatusTooManyRequests,
			Code:   httpx.CodeRateLimited,
			Detail: "too many sign-in attempts; please try again later",
		})
		return
	}

	var req gen.PasswordLoginRequest
	if err := decodeJSONBody(r.Body, &req); err != nil {
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "invalid_request")
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	identifier := strings.TrimSpace(req.Identifier)
	if identifier == "" || len(identifier) > maxIdentifierLen || !utf8.ValidString(identifier) {
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "validation_failed")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/identifier",
			Message: "identifier is required",
		})
		return
	}
	if req.Password == "" || utf8.RuneCountInString(req.Password) > MaxPasswordLength || !utf8.ValidString(req.Password) {
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "validation_failed")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/password",
			Message: "password is required",
		})
		return
	}

	idKey := hashRateKey("ident", identifier)
	idOK, idRem := h.idLimiter.Allow(idKey)
	if idRem < ipRem {
		w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(idRem))
	}
	if !idOK {
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "rate_limited")
		httpx.ErrorContext(w, ctx, http.StatusTooManyRequests, httpx.CodeRateLimited, httpx.Problem{
			Status: http.StatusTooManyRequests,
			Code:   httpx.CodeRateLimited,
			Detail: "too many sign-in attempts; please try again later",
		})
		return
	}

	user, found, err := h.store.LookupByIdentifier(ctx, identifier)
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, "", "password_login", "lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "authentication temporarily unavailable",
		})
		return
	}

	if !found || !user.HasCredential || user.Status != "active" {
		// Always execute Argon2id against the startup dummy hash so unknown
		// identifiers and inactive users never leak existence via response timing.
		DummyVerify(req.Password)
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "invalid_credentials")
		writeUniformAuthRefusal(w, r)
		return
	}

	matched, verifyErr := VerifyPassword(req.Password, user.PasswordHash)
	if verifyErr != nil || !matched {
		if len(user.Accounts) > 0 {
			_ = h.store.RecordLoginAudit(ctx, user.Accounts[0].AccountID, "user:redacted", "auth:password", "deny", h.clock.Now())
		}
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "invalid_credentials")
		writeUniformAuthRefusal(w, r)
		return
	}

	if len(user.Accounts) == 0 {
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "no_active_account")
		writeUniformAuthRefusal(w, r)
		return
	}

	if len(user.Accounts) > 1 {
		ident := sso.Identity{
			IDP:          passwordIDPMarker,
			Subject:      user.UserID,
			Email:        user.Email,
			EmailTrusted: true,
		}
		linkAccounts := make([]link.Account, 0, len(user.Accounts))
		for _, a := range user.Accounts {
			linkAccounts = append(linkAccounts, link.Account{
				ID:      a.MembershipID,
				Org:     a.AccountID,
				Active:  true,
				SSO:     false,
				IDP:     passwordIDPMarker,
				Subject: user.UserID,
				Host: directory.AccountHost{
					UserID:       user.UserID,
					MembershipID: a.MembershipID,
					AccountID:    a.AccountID,
					AccountSlug:  a.AccountSlug,
					Email:        user.Email,
					DisplayName:  user.DisplayName,
					Status:       user.Status,
				},
			})
		}
		challenge, err := h.sessions.IssueChooser(ctx, ident, linkAccounts)
		if err != nil {
			h.logOutcome(ctx, slog.LevelError, "", "password_login", "chooser_issue_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: "failed to issue account chooser ticket",
			})
			return
		}
		h.logOutcome(ctx, slog.LevelInfo, "", "password_login", "chooser_issued")
		_ = httpx.WriteJSON(w, http.StatusAccepted, challenge)
		return
	}

	acct := user.Accounts[0]
	sess, err := h.sessions.IssueSession(ctx, authweb.AccountIdentity{
		MembershipID: acct.MembershipID,
		AccountID:    acct.AccountID,
		AccountSlug:  acct.AccountSlug,
		UserID:       user.UserID,
		Email:        user.Email,
		DisplayName:  user.DisplayName,
	})
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, acct.AccountID, "password_login", "session_issue_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to issue session",
		})
		return
	}

	setRefreshCookie(w, r, derefString(sess.RefreshToken), authweb.DefaultRefreshTTL)
	sessionTarget := "user:" + user.UserID
	if sess.SessionId != nil && strings.TrimSpace(*sess.SessionId) != "" {
		sessionTarget = "session:" + strings.TrimSpace(*sess.SessionId)
	}
	_ = h.store.RecordLoginAudit(ctx, acct.AccountID, "user:"+user.UserID, sessionTarget, "allow", h.clock.Now())
	h.logOutcome(ctx, slog.LevelInfo, acct.AccountID, "password_login", "session_issued")
	_ = httpx.WriteJSON(w, http.StatusOK, sess)
}

// ChangeMyPassword implements `PUT /api/v1/me/password` (`gen.ServerInterface`).
func (h *Handler) ChangeMyPassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if h == nil || h.store == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	principal, userID, ok := h.authorize(w, r)
	if !ok {
		return
	}

	var req gen.ChangeMyPasswordRequest
	if err := decodeJSONBody(r.Body, &req); err != nil {
		h.logOutcome(ctx, slog.LevelInfo, principal.AccountID, "change_my_password", "invalid_request")
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	if err := ValidateNewPassword(req.NewPassword); err != nil {
		h.logOutcome(ctx, slog.LevelInfo, principal.AccountID, "change_my_password", "validation_failed")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/new_password",
			Message: err.Error(),
		})
		return
	}

	existing, hasCred, err := h.store.GetCredentialByUserID(ctx, userID)
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, principal.AccountID, "change_my_password", "lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to read password credential",
		})
		return
	}

	if hasCred {
		cur := ""
		if req.CurrentPassword != nil {
			cur = *req.CurrentPassword
		}
		if cur == "" {
			DummyVerify("missing-current-password")
			h.logOutcome(ctx, slog.LevelInfo, principal.AccountID, "change_my_password", "invalid_credentials")
			writeUniformAuthRefusal(w, r)
			return
		}
		matched, verifyErr := VerifyPassword(cur, existing.PasswordHash)
		if verifyErr != nil || !matched {
			h.logOutcome(ctx, slog.LevelInfo, principal.AccountID, "change_my_password", "invalid_credentials")
			writeUniformAuthRefusal(w, r)
			return
		}
	}

	newHash, err := HashPassword(req.NewPassword)
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, principal.AccountID, "change_my_password", "hash_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to hash password",
		})
		return
	}

	saved, err := h.store.UpsertPasswordWithAudit(ctx, userID, principal.AccountID, principal.Subject, newHash, h.clock.Now())
	if err != nil {
		h.logOutcome(ctx, slog.LevelError, principal.AccountID, "change_my_password", "save_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to update password",
		})
		return
	}

	h.logOutcome(ctx, slog.LevelInfo, principal.AccountID, "change_my_password", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.PasswordUpdated{
		Updated:            true,
		MustChangePassword: saved.MustChangePassword,
		UpdatedAt:          saved.UpdatedAt.UTC(),
	})
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request) (authzenforcer.Principal, string, bool) {
	ctx := r.Context()
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok {
		h.logOutcome(ctx, slog.LevelInfo, "", "change_my_password", "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errUnauthenticated)
		return authzenforcer.Principal{}, "", false
	}

	accountID := strings.TrimSpace(principal.AccountID)
	if accountID == "" {
		if ctxAcct, hasAcct := ports.AccountFromContext(ctx); hasAcct {
			accountID = strings.TrimSpace(ctxAcct)
			principal.AccountID = accountID
		}
	}
	userID := resolveUserID(principal)
	if accountID == "" || userID == "" {
		h.logOutcome(ctx, slog.LevelInfo, accountID, "change_my_password", "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errUnauthenticated)
		return authzenforcer.Principal{}, "", false
	}

	authz := h.resolveAuthorizer()
	if authz != nil {
		allowed, err := authz.Enforce(ctx, principal.Subject, principal.Domain(), AuthzObjProfile, AuthzActWrite)
		if err != nil {
			h.logOutcome(ctx, slog.LevelInfo, accountID, "change_my_password", "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errForbidden)
			return authzenforcer.Principal{}, "", false
		}
		if !allowed {
			h.logOutcome(ctx, slog.LevelInfo, accountID, "change_my_password", "forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errForbidden)
			return authzenforcer.Principal{}, "", false
		}
	}

	return principal, userID, true
}

func (h *Handler) resolveAuthorizer() Authorizer {
	if h.authorizer != nil {
		return h.authorizer
	}
	if h.enforcerFn != nil {
		return h.enforcerFn()
	}
	return nil
}

func (h *Handler) logOutcome(ctx context.Context, level slog.Level, accountID, operation, outcome string) {
	if h == nil {
		return
	}
	if h.instruments != nil && operation == "password_login" {
		switch outcome {
		case "session_issued", "chooser_issued", "ok", "choose_account":
			h.instruments.AuthDecisions.Add(ctx, 1,
				attribute.String("flow", "password"),
				attribute.String("outcome", "allow"),
			)
		case "rate_limited":
			h.instruments.AuthDecisions.Add(ctx, 1,
				attribute.String("flow", "password"),
				attribute.String("outcome", "deny"),
			)
			h.instruments.QuotaChecks.Add(ctx, 1,
				attribute.String("limit_kind", "rate_limit"),
				attribute.String("action", "hard_stop"),
			)
		case "invalid_credentials", "no_active_account", "invalid_request", "validation_failed":
			h.instruments.AuthDecisions.Add(ctx, 1,
				attribute.String("flow", "password"),
				attribute.String("outcome", "deny"),
			)
		default:
			h.instruments.AuthDecisions.Add(ctx, 1,
				attribute.String("flow", "password"),
				attribute.String("outcome", "error"),
			)
		}
	}
	if h.logger == nil {
		return
	}
	// Never log passwords, password hashes, identifiers, usernames, emails, or tokens.
	h.logger.LogAttrs(ctx, level, LogEventName,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("operation", operation),
		slog.String("outcome", outcome),
	)
}

func resolveUserID(p authzenforcer.Principal) string {
	if uid := strings.TrimSpace(p.UserID); uid != "" {
		return uid
	}
	sub := strings.TrimSpace(p.Subject)
	if strings.HasPrefix(sub, "user:") {
		return strings.TrimSpace(strings.TrimPrefix(sub, "user:"))
	}
	return ""
}

func decodeJSONBody(body io.Reader, dst any) error {
	if body == nil {
		return errors.New("request body is required")
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxBodyBytes+1))
	if err != nil {
		return errors.New("failed to read request body")
	}
	if len(raw) > maxBodyBytes {
		return errors.New("request body exceeds maximum size")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("request body must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("request body must be a valid JSON object")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func writeNoStoreHeaders(w http.ResponseWriter) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}

func writeUniformAuthRefusal(w http.ResponseWriter, r *http.Request) {
	kit.WriteError(w, r, ssooidc.ErrInvalidToken)
}

func setRefreshCookie(w http.ResponseWriter, r *http.Request, refreshToken string, ttl time.Duration) {
	if refreshToken == "" {
		return
	}
	maxAge := int(ttl.Seconds())
	if maxAge <= 0 {
		maxAge = int(authweb.DefaultRefreshTTL.Seconds())
	}
	http.SetCookie(w, &http.Cookie{
		Name:     authweb.RefreshCookieName,
		Value:    refreshToken,
		Path:     "/api/v1/auth",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func isSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	return strings.EqualFold(proto, "https")
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// --- ServerInterface composition + hugo-cloud WireApp ---

type passwordServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h's `passwordLogin` and `changeMyPassword` operations onto base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newPasswordServer(base, h, nil)
	s.resolve()
	return s
}

func newPasswordServer(base gen.ServerInterface, h *Handler, a *app.App) *passwordServer {
	if prev, ok := base.(*passwordServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &passwordServer{
		handler: h,
		base:    base,
		app:     a,
	}
}

func (s *passwordServer) resolve() {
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

func (s *passwordServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *passwordServer) PasswordLogin(w http.ResponseWriter, r *http.Request) {
	s.handler.PasswordLogin(w, r)
}

func (s *passwordServer) SignUp(w http.ResponseWriter, r *http.Request, params gen.SignUpParams) {
	s.handler.SignUp(w, r, params)
}

func (s *passwordServer) ChangeMyPassword(w http.ResponseWriter, r *http.Request) {
	s.handler.ChangeMyPassword(w, r)
}

// WireApp wires first-party password sign-in (`passwordLogin`), GCP-secret-gated
// sign-up (`signUp`), and self-service password updates (`changeMyPassword`) into
// hugo-cloud's API composition root.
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

	rawSess, ok := a.Repos.Lookup("auth.web.sessions")
	if !ok {
		return
	}
	sessions, ok := rawSess.(*authweb.SessionService)
	if !ok || sessions == nil {
		return
	}

	var concreteEnf *authzenforcer.Enforcer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if enf, ok := rawEnf.(*authzenforcer.Enforcer); ok && enf != nil {
			concreteEnf = enf
		}
	}
	if concreteEnf == nil && a.Enforcer != nil {
		if enf, ok := a.Enforcer.(*authzenforcer.Enforcer); ok && enf != nil {
			concreteEnf = enf
		}
	}

	enforcerFn := func() Authorizer {
		if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if enf, ok := rawEnf.(Authorizer); ok && enf != nil {
				return enf
			}
		}
		if a.Enforcer != nil {
			return a.Enforcer
		}
		return nil
	}

	var grantSyncer *authzgrants.Syncer
	if gs, gsErr := authzgrants.New(authzgrants.Config{
		DB:       cs.DB(),
		Enforcer: concreteEnf,
		Logger:   a.Logger,
		Clock:    a.Clock,
	}); gsErr == nil {
		grantSyncer = gs
	}

	var inst *telemetry.Instruments
	if a.Telemetry != nil && a.Telemetry.Instruments != nil {
		inst = a.Telemetry.Instruments
	}
	h, err := NewHandler(HandlerConfig{
		DB:                cs.DB(),
		Sessions:          sessions,
		EnforcerResolver:  enforcerFn,
		GrantSyncer:       grantSyncer,
		Secrets:           a.Secrets,
		GCPProject:        a.Config.GCPProject,
		Env:               a.Config.Env,
		LookupEnv:         os.LookupEnv,
		Clock:             a.Clock,
		Logger:            a.Logger,
		TrustedProxyCIDRs: ResolveTrustedProxyCIDRs(a.Config.Env, os.LookupEnv),
		Instruments:       inst,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEventName,
				slog.String("account_id", ""),
				slog.String("operation", "wire_app"),
				slog.String("outcome", "wire_failed"),
			)
		}
		return
	}

	a.Repos.Register(RepoKeyHandler, h)
	srv := newPasswordServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}
