// Package token implements HUGO's native token login (`login`), multi-account
// chooser consumption (`chooseAccount`), and session logout with revocation
// and `session.revoked` event publication (`logout`) over `ssokit`,
// `internal/auth/web.SessionService`, and Casbin (`docs/spec/AUTH-TENANCY.md`,
// ticket AUTH-LOGIN-CHOOSER).
package token

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ttec-digital-humanify/ssokit/link"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEventName is the structured slog event name for AUTH-LOGIN-CHOOSER.
	LogEventName = "auth.auth_login_chooser"

	maxAuthBodySize         = 64 * 1024
	maxConsumedChooserCount = 10_000
)

// Authorizer evaluates tenant-scoped Casbin authorization decisions.
// Satisfied by both *enforcer.Enforcer and app.Enforcer.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// EnforcerResolver lazily resolves the active Casbin enforcer at request time.
type EnforcerResolver func() (Authorizer, *enforcer.Enforcer)

// HandlerConfig configures the token login, account chooser, and logout HTTP handlers.
type HandlerConfig struct {
	// DB is the GORM handle containing `users`, `accounts`, `memberships`, and `sessions`.
	DB *gorm.DB

	// Kit is the ssokit wrapper configured with Validator and Linker.
	Kit *kit.Kit

	// Sessions issues 15-minute EdDSA access JWTs, rotating SHA-256 refresh tokens,
	// and 5-minute signed EdDSA chooser tickets.
	Sessions *authweb.SessionService

	// Enforcer is the concrete Casbin enforcer (optional if Authorizer or EnforcerResolver is set).
	Enforcer *enforcer.Enforcer

	// Authorizer evaluates Casbin decisions (defaults to Enforcer when nil).
	Authorizer Authorizer

	// EnforcerResolver lazily resolves the active enforcer at request time (used by WireApp).
	EnforcerResolver EnforcerResolver

	// Auditor persists hash-chained authorization refusal audit rows.
	Auditor enforcer.AuditRecorder

	// Bus publishes `session.revoked` events on logout.
	Bus ports.Bus

	// ChooserStore optionally coordinates single-use chooser ticket consumption
	// across API replicas (for example via Redis SET NX EX). When nil, Handler
	// still enforces cross-replica single-use consumption in the shared DB's
	// `sso_states` table whenever DB is configured.
	ChooserStore ChooserStore

	// IdempotencyRepo persists Idempotency-Key responses for Login,
	// ChooseAccount, and Logout. When nil, NewHandler uses an AES-256-GCM
	// envelope-encrypted SQLIdempotencyRepo over `sso_states` if
	// IdempotencyKeyWrapper is configured, or a bounded LRU + TTL-evicting
	// in-memory fallback otherwise.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// IdempotencyKeyWrapper optionally supplies the KMS `tokens` key wrapper so
	// fallback SQLIdempotencyRepo rows in `sso_states` are envelope-encrypted at
	// rest without ever persisting plaintext session tokens.
	IdempotencyKeyWrapper vault.KeyWrapper

	// Env is the runtime environment (`local`, `ci`, `dev`, `staging`, `prod`).
	// `{auth_type: "test", token}` is accepted ONLY when dev.IsAllowedEnv(Env).
	Env string

	// Clock supplies wall time for token verification, chooser expiry, and revocation.
	Clock ports.Clock

	// Logger emits structured `auth.auth_login_chooser` records without tokens,
	// secrets, passwords, message content, or e-mail on auth refusal.
	Logger *slog.Logger
}

// Handler serves `login`, `chooseAccount`, and `logout`.
type Handler struct {
	db               *gorm.DB
	kit              *kit.Kit
	sessions         *authweb.SessionService
	enforcer         *enforcer.Enforcer
	authorizer       Authorizer
	enforcerResolver EnforcerResolver
	auditor          enforcer.AuditRecorder
	bus              ports.Bus
	chooserStore     ChooserStore
	idemRepo         ports.Repo[httpx.IdempotencyRecord]
	logoutIdem       *httpx.IdempotencyMiddleware
	env              string
	clock            ports.Clock
	logger           *slog.Logger

	eventSeq atomic.Int64

	chooserMu       sync.Mutex
	consumedChooser map[string]time.Time

	pubIdemMu   sync.Mutex
	pubInflight map[string]*publicInflightCall
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg HandlerConfig) (*Handler, error) {
	if cfg.DB == nil {
		return nil, errors.New("auth/token: DB is required")
	}
	if cfg.Sessions == nil {
		return nil, errors.New("auth/token: sessions service is required")
	}

	env := strings.ToLower(strings.TrimSpace(cfg.Env))
	if env == "" {
		env = dev.DefaultEnv
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	authz := cfg.Authorizer
	if authz == nil && cfg.Enforcer != nil {
		authz = cfg.Enforcer
	}

	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		if cfg.IdempotencyKeyWrapper != nil {
			sqlRepo, err := NewSQLIdempotencyRepo(cfg.DB, cfg.IdempotencyKeyWrapper, clk, defaultMaxIdemEntries)
			if err != nil {
				return nil, err
			}
			idemRepo = sqlRepo
		} else {
			idemRepo = NewBoundedMemoryIdempotencyRepo(clk, defaultMaxIdemEntries)
		}
	}
	logoutIdem := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         idemRepo,
		Clock:        clk,
		MaxBodyBytes: maxAuthBodySize,
	})

	return &Handler{
		db:               cfg.DB,
		kit:              cfg.Kit,
		sessions:         cfg.Sessions,
		enforcer:         cfg.Enforcer,
		authorizer:       authz,
		enforcerResolver: cfg.EnforcerResolver,
		auditor:          cfg.Auditor,
		bus:              cfg.Bus,
		chooserStore:     cfg.ChooserStore,
		idemRepo:         idemRepo,
		logoutIdem:       logoutIdem,
		env:              env,
		clock:            clk,
		logger:           cfg.Logger,
		consumedChooser:  make(map[string]time.Time),
		pubInflight:      make(map[string]*publicInflightCall),
	}, nil
}

// Login implements `POST /api/v1/auth/login` (gen.ServerInterface).
//
// It accepts:
//   - `{auth_type: "sso", idp, id_token, nonce}` validated and linked through `ssokit`
//   - `{auth_type: "test", token}` strictly in `local`, `ci`, and `dev` environments
//
// Matching one active account issues a 15-minute EdDSA access JWT and rotating
// SHA-256-hashed refresh token (`200 OK`). Matching multiple active accounts
// returns `202 Accepted` with a signed 5-minute chooser ticket (`ChooserChallenge`).
// Every token or link refusal answers with the single uniform `401 invalid_credentials`
// body without logging tokens, secrets, or e-mail addresses.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request, params gen.LoginParams) {
	writeNoStoreHeaders(w)

	if h == nil || h.sessions == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	h.servePublicIdempotent(
		w,
		r,
		"login",
		params.IdempotencyKey,
		loginIdempotencyTTL,
		nil,
		h.validateCachedLoginResponse,
		func(w http.ResponseWriter, r *http.Request) {
			h.loginOnce(w, r)
		},
	)
}

func loginIdempotencyTTL(status int, body []byte, now time.Time) time.Duration {
	if status == http.StatusAccepted {
		ttl := authweb.DefaultChooserTTL
		var challenge gen.ChooserChallenge
		if err := json.Unmarshal(body, &challenge); err == nil {
			if !challenge.ExpiresAt.IsZero() {
				rem := challenge.ExpiresAt.UTC().Sub(now)
				if rem <= 0 {
					return 0
				}
				if rem < ttl {
					ttl = rem
				}
			}
			if challenge.ExpiresIn > 0 {
				expDur := time.Duration(challenge.ExpiresIn) * time.Second
				if expDur < ttl {
					ttl = expDur
				}
			}
		}
		return ttl
	}
	ttl := authweb.DefaultAccessTTL
	var sess gen.Session
	if err := json.Unmarshal(body, &sess); err == nil && sess.ExpiresIn != nil && *sess.ExpiresIn > 0 {
		expDur := time.Duration(*sess.ExpiresIn) * time.Second
		if expDur < ttl {
			ttl = expDur
		}
	}
	return ttl
}

func (h *Handler) validateCachedLoginResponse(ctx context.Context, rec httpx.IdempotencyRecord, now time.Time) bool {
	if rec.StatusCode != http.StatusAccepted {
		return true
	}
	var challenge gen.ChooserChallenge
	if err := json.Unmarshal(rec.Body, &challenge); err != nil {
		return false
	}
	ticket := strings.TrimSpace(challenge.ChooserTicket)
	if ticket == "" {
		return false
	}
	if !challenge.ExpiresAt.IsZero() && !challenge.ExpiresAt.After(now) {
		return false
	}
	if h == nil || h.sessions == nil {
		return false
	}
	if _, err := authweb.VerifyChooserTicket(ticket, h.sessions.PublicKey(), now); err != nil {
		return false
	}
	return !h.isChooserTicketConsumed(ctx, ticket, now)
}

func (h *Handler) loginOnce(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	var req gen.LoginRequest
	if !decodeJSONBody(w, r, &req, false) {
		return
	}

	var authType string
	if req.AuthType != nil {
		authType = strings.ToLower(strings.TrimSpace(string(*req.AuthType)))
	}
	switch authType {
	case string(gen.Sso):
		h.handleSSOLogin(w, r, req)
	case string(gen.Test):
		h.handleTestLogin(w, r, req)
	default:
		h.logEvent(ctx, slog.LevelWarn, "", "login_invalid_auth_type")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "auth_type must be \"sso\" or \"test\"",
			Pointer: "/auth_type",
		})
	}
}

func (h *Handler) handleSSOLogin(w http.ResponseWriter, r *http.Request, req gen.LoginRequest) {
	ctx := r.Context()

	if h.kit == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	idp := strings.TrimSpace(derefString(req.Idp))
	if idp == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "login_missing_idp")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "idp is required when auth_type is sso",
			Pointer: "/idp",
		})
		return
	}

	idToken := strings.TrimSpace(derefString(req.IdToken))
	if idToken == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "login_missing_id_token")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "id_token is required when auth_type is sso",
			Pointer: "/id_token",
		})
		return
	}

	nonce := strings.TrimSpace(derefString(req.Nonce))

	ident, accounts, err := h.kit.ValidateAndLink(ctx, idp, idToken, nonce)
	if err != nil {
		// Never log tokens, nonces, secrets, or e-mail addresses on auth refusal.
		h.logEvent(ctx, slog.LevelWarn, "", "login_sso_refused")
		kit.WriteError(w, r, err)
		return
	}

	if len(accounts) == 0 {
		h.logEvent(ctx, slog.LevelWarn, "", "login_sso_refused")
		kit.WriteError(w, r, link.ErrUnknownUser)
		return
	}

	if len(accounts) > 1 {
		challenge, err := h.sessions.IssueChooser(ctx, ident, accounts)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, "", "login_chooser_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: "failed to issue account chooser ticket",
			})
			return
		}
		h.logEvent(ctx, slog.LevelInfo, "", "login_chooser_required")
		httpx.WriteJSON(w, http.StatusAccepted, challenge)
		return
	}

	acctIdent := extractAccountIdentity(accounts[0], ident.Email)
	sess, err := h.sessions.IssueSession(ctx, acctIdent)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acctIdent.AccountID, "login_session_issue_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to issue session",
		})
		return
	}

	setRefreshCookie(w, r, derefString(sess.RefreshToken), authweb.DefaultRefreshTTL)
	h.logEvent(ctx, slog.LevelInfo, derefString(sess.AccountId), "login_sso_ok")
	httpx.WriteJSON(w, http.StatusOK, sess)
}

func (h *Handler) handleTestLogin(w http.ResponseWriter, r *http.Request, req gen.LoginRequest) {
	ctx := r.Context()

	// `{auth_type: "test", token}` is strictly confined to local, ci, and dev.
	if !dev.IsAllowedEnv(h.env) {
		h.logEvent(ctx, slog.LevelWarn, "", "login_test_env_refused")
		writeUniformAuthRefusal(w, r)
		return
	}

	rawToken := strings.TrimSpace(derefString(req.Token))
	if rawToken == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "login_missing_test_token")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "token is required when auth_type is test",
			Pointer: "/token",
		})
		return
	}

	_, claims, err := dev.VerifyToken(rawToken, h.sessions.PublicKey(), h.clock.Now().UTC())
	if err != nil || claims == nil || claims.TokenUse != dev.TokenUseTestSession {
		h.logEvent(ctx, slog.LevelWarn, "", "login_test_invalid_token")
		writeUniformAuthRefusal(w, r)
		return
	}

	acctIdent, ok, err := h.resolveTestTokenAccount(ctx, claims)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, "", "login_test_lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to resolve account",
		})
		return
	}
	if !ok {
		h.logEvent(ctx, slog.LevelWarn, "", "login_test_account_not_found")
		writeUniformAuthRefusal(w, r)
		return
	}

	sess, err := h.sessions.IssueSession(ctx, acctIdent)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acctIdent.AccountID, "login_session_issue_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to issue session",
		})
		return
	}

	setRefreshCookie(w, r, derefString(sess.RefreshToken), authweb.DefaultRefreshTTL)
	h.logEvent(ctx, slog.LevelInfo, derefString(sess.AccountId), "login_test_ok")
	httpx.WriteJSON(w, http.StatusOK, sess)
}

func (h *Handler) resolveTestTokenAccount(ctx context.Context, claims *dev.Claims) (authweb.AccountIdentity, bool, error) {
	if h == nil || h.db == nil || claims == nil {
		return authweb.AccountIdentity{}, false, nil
	}

	acctSelector := strings.TrimSpace(claims.Acct)
	if acctSelector == "" {
		acctSelector = strings.TrimSpace(claims.Account)
	}
	if acctSelector == "" {
		acctSelector = dev.DefaultAccount
	}

	var (
		ident authweb.AccountIdentity
		found bool
	)

	err := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var account corestore.Account
		if err := tx.Table("accounts").
			Where("id = ? OR LOWER(slug) = LOWER(?)", acctSelector, acctSelector).
			First(&account).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		var user corestore.User
		userEmail := strings.TrimSpace(claims.Email)
		userSub := strings.TrimPrefix(strings.TrimSpace(claims.Subject), "user:")
		var userErr error
		if userEmail != "" {
			userErr = tx.Table("users").Where("LOWER(email) = LOWER(?)", userEmail).First(&user).Error
		} else if userSub != "" {
			userErr = tx.Table("users").Where("id = ? OR LOWER(email) = LOWER(?)", userSub, userSub).First(&user).Error
		} else {
			return nil
		}
		if userErr != nil {
			if errors.Is(userErr, gorm.ErrRecordNotFound) {
				return nil
			}
			return userErr
		}
		if !strings.EqualFold(strings.TrimSpace(user.Status), "active") {
			return nil
		}

		if tx.Dialector != nil && strings.EqualFold(tx.Dialector.Name(), string(corestore.DialectPostgres)) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", account.ID).Error; err != nil {
				return err
			}
		}

		var membership corestore.Membership
		if err := tx.Table("memberships").
			Where("account_id = ? AND user_id = ?", account.ID, user.ID).
			First(&membership).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		displayName := ""
		if user.DisplayName != nil {
			displayName = strings.TrimSpace(*user.DisplayName)
		}
		ident = authweb.AccountIdentity{
			MembershipID: strings.TrimSpace(membership.ID),
			AccountID:    strings.TrimSpace(account.ID),
			AccountSlug:  strings.TrimSpace(account.Slug),
			UserID:       strings.TrimSpace(user.ID),
			Email:        strings.TrimSpace(user.Email),
			DisplayName:  displayName,
		}
		found = true
		return nil
	})
	if err != nil {
		return authweb.AccountIdentity{}, false, err
	}
	return ident, found, nil
}

func (h *Handler) loadActiveAccountIdentity(ctx context.Context, userID, accountID string) (authweb.AccountIdentity, bool, error) {
	if h == nil || h.db == nil {
		return authweb.AccountIdentity{}, false, nil
	}

	var (
		ident authweb.AccountIdentity
		found bool
	)

	err := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user corestore.User
		if err := tx.Table("users").Where("id = ?", userID).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(user.Status), "active") {
			return nil
		}

		if tx.Dialector != nil && strings.EqualFold(tx.Dialector.Name(), string(corestore.DialectPostgres)) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return err
			}
		}

		var membership corestore.Membership
		if err := tx.Table("memberships").
			Where("account_id = ? AND user_id = ?", accountID, userID).
			First(&membership).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		var account corestore.Account
		if err := tx.Table("accounts").Where("id = ?", accountID).First(&account).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		displayName := ""
		if user.DisplayName != nil {
			displayName = strings.TrimSpace(*user.DisplayName)
		}
		ident = authweb.AccountIdentity{
			MembershipID: strings.TrimSpace(membership.ID),
			AccountID:    strings.TrimSpace(account.ID),
			AccountSlug:  strings.TrimSpace(account.Slug),
			UserID:       strings.TrimSpace(user.ID),
			Email:        strings.TrimSpace(user.Email),
			DisplayName:  displayName,
		}
		found = true
		return nil
	})
	if err != nil {
		return authweb.AccountIdentity{}, false, err
	}
	return ident, found, nil
}

func (h *Handler) resolveAuthorizer() (Authorizer, *enforcer.Enforcer) {
	if h == nil {
		return nil, nil
	}
	if h.enforcerResolver != nil {
		authz, enf := h.enforcerResolver()
		if authz != nil || enf != nil {
			if authz == nil && enf != nil {
				authz = enf
			}
			return authz, enf
		}
	}
	return h.authorizer, h.enforcer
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

func extractAccountIdentity(acct link.Account, fallbackEmail string) authweb.AccountIdentity {
	if host, ok := acct.Host.(directory.AccountHost); ok {
		return authweb.AccountIdentity{
			MembershipID: strings.TrimSpace(host.MembershipID),
			AccountID:    strings.TrimSpace(host.AccountID),
			AccountSlug:  strings.TrimSpace(host.AccountSlug),
			UserID:       strings.TrimSpace(host.UserID),
			Email:        strings.TrimSpace(host.Email),
			DisplayName:  strings.TrimSpace(host.DisplayName),
		}
	}
	if host, ok := acct.Host.(*directory.AccountHost); ok && host != nil {
		return authweb.AccountIdentity{
			MembershipID: strings.TrimSpace(host.MembershipID),
			AccountID:    strings.TrimSpace(host.AccountID),
			AccountSlug:  strings.TrimSpace(host.AccountSlug),
			UserID:       strings.TrimSpace(host.UserID),
			Email:        strings.TrimSpace(host.Email),
			DisplayName:  strings.TrimSpace(host.DisplayName),
		}
	}
	return authweb.AccountIdentity{
		MembershipID: strings.TrimSpace(acct.ID),
		AccountID:    strings.TrimSpace(acct.Org),
		AccountSlug:  strings.TrimSpace(acct.Tenant),
		UserID:       strings.TrimSpace(acct.ID),
		Email:        strings.TrimSpace(fallbackEmail),
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	if r.Body == nil {
		if allowEmpty {
			return true
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body is required",
		})
		return false
	}

	limited := http.MaxBytesReader(w, r.Body, maxAuthBodySize)
	rawBytes, err := io.ReadAll(limited)
	if err != nil {
		httpx.FromError(w, r, err)
		return false
	}

	trimmed := bytes.TrimSpace(rawBytes)
	if len(trimmed) == 0 {
		if allowEmpty {
			return true
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body is required",
		})
		return false
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body must be a valid JSON object",
		})
		return false
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body must contain a single JSON object",
		})
		return false
	}
	return true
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

func clearRefreshCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authweb.RefreshCookieName,
		Value:    "",
		Path:     "/api/v1/auth",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearChooserCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authweb.ChooserCookieName,
		Value:    "",
		Path:     "/api/v1/auth",
		MaxAge:   -1,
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

// WrapServer wraps base so Login, ChooseAccount, and Logout are served by
// handler while all other generated operations delegate to base.
func WrapServer(base gen.ServerInterface, handler *Handler) gen.ServerInterface {
	s := newTokenServer(base, handler, nil)
	s.resolve()
	return s
}

type tokenServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

func newTokenServer(base gen.ServerInterface, handler *Handler, a *app.App) *tokenServer {
	if prev, ok := base.(*tokenServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &tokenServer{
		handler: handler,
		base:    base,
		app:     a,
	}
}

func (s *tokenServer) resolve() {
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

func (s *tokenServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *tokenServer) Login(w http.ResponseWriter, r *http.Request, params gen.LoginParams) {
	s.handler.Login(w, r, params)
}

func (s *tokenServer) ChooseAccount(w http.ResponseWriter, r *http.Request, params gen.ChooseAccountParams) {
	s.handler.ChooseAccount(w, r, params)
}

func (s *tokenServer) Logout(w http.ResponseWriter, r *http.Request, params gen.LogoutParams) {
	s.handler.Logout(w, r, params)
}

// WireApp wires the token login (`login`), account chooser (`chooseAccount`),
// and session logout (`logout`) handlers into hugo-cloud's API App from
// `cmd/hugo-cloud/wire.go` after `authweb.WireApp` and `authzenforcer.WireApp`.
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

	var authKit *kit.Kit
	if raw, ok := a.Repos.Lookup("auth.kit"); ok {
		authKit, _ = raw.(*kit.Kit)
	}

	var sessions *authweb.SessionService
	if raw, ok := a.Repos.Lookup("auth.web.sessions"); ok {
		sessions, _ = raw.(*authweb.SessionService)
	}
	if sessions == nil {
		logWireFailure(a.Logger, "wire_missing_session_service")
		return
	}

	var auditor enforcer.AuditRecorder
	if appStore, err := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil && appStore != nil {
		auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	var chooserStore ChooserStore
	if raw, ok := a.Repos.Lookup("auth.chooser_store"); ok && raw != nil {
		chooserStore, _ = raw.(ChooserStore)
	}
	if chooserStore == nil && strings.TrimSpace(a.Config.RedisURL) != "" {
		if rs, rsErr := NewRedisChooserStore(
			a.Config.RedisURL,
			WithRedisChooserClock(a.Clock),
			WithRedisChooserCA(a.Config.RedisTLSCAFile, a.Config.RedisTLSCAPEM),
		); rsErr == nil {
			chooserStore = rs
		}
	}

	resolver := func() (Authorizer, *enforcer.Enforcer) {
		var enf *enforcer.Enforcer
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok && raw != nil {
			if concrete, ok := raw.(*enforcer.Enforcer); ok && concrete != nil {
				enf = concrete
			}
		}
		if a.Enforcer != nil {
			if concrete, ok := a.Enforcer.(*enforcer.Enforcer); ok {
				if concrete != nil {
					return concrete, concrete
				}
			} else {
				return a.Enforcer, enf
			}
		}
		if enf != nil {
			return enf, enf
		}
		return nil, nil
	}

	var idemKeyWrapper vault.KeyWrapper
	if a.Repos.Idempotency == nil && a.Secrets != nil {
		if wrapper, wrapErr := authproviders.NewTokensKeyWrapperFromSecrets(
			context.Background(),
			a.Secrets,
			authproviders.DefaultTokensKMSKeyRef,
		); wrapErr == nil {
			idemKeyWrapper = wrapper
		}
	}

	handler, err := NewHandler(HandlerConfig{
		DB:                    coreStore.DB(),
		Kit:                   authKit,
		Sessions:              sessions,
		EnforcerResolver:      resolver,
		Auditor:               auditor,
		Bus:                   a.Bus,
		ChooserStore:          chooserStore,
		IdempotencyRepo:       a.Repos.Idempotency,
		IdempotencyKeyWrapper: idemKeyWrapper,
		Env:                   a.Config.Env,
		Clock:                 a.Clock,
		Logger:                a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_handler_failed")
		return
	}

	a.Repos.Register("auth.token.handler", handler)

	srv := newTokenServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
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
