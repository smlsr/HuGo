package api

// The auth tag (C-22): POST /v1/core/auth/login, /select, /token and /logout, GET /auth/me and GET
// /auth/sessions/{jti}, plus GET /auth/sso/start and /auth/sso/callback (AD-68) over the C-20 issuer
// (internal/core/auth) and the C-21 SSO login (internal/core/auth/sso). Login, select, token and the
// two SSO routes are public operations: they run behind the anonymous stack (token with a Bearer
// goes through auth.Bearer for grant act and refresh). Login
// is limited to loginRatePerMinute per client address, slowed per identifier after
// softDelayAfter failures, and an unknown identifier costs one argon2id verify like a wrong
// password. Config keys: CORE_TOKEN_TTL, CORE_SVC_TOKEN_TTL, CORE_ACT_TOKEN_ENABLED,
// CORE_ACT_TOKEN_TTL_MAX, CORE_AUTH_MAX_FAILED, CORE_AUTH_LOCK_MINUTES, CORE_PASSWORD_MIN_LENGTH,
// CORE_PASSWORD_HISTORY, CORE_ARGON2_PARAMS, CORE_OIDC_ISSUERS (CORE CONFIG-KEYS.md), plus the
// signer's CORE_TOKEN_SIGNING_KEY and the revoker's DAPR_HTTP_PORT / REVOCATION_STATESTORE.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	coreauth "bitbucket.org/ttec/humanifyos/internal/core/auth"
	"bitbucket.org/ttec/humanifyos/internal/core/auth/sso"
	"bitbucket.org/ttec/humanifyos/internal/core/authz"
	"bitbucket.org/ttec/humanifyos/internal/core/store"
	"bitbucket.org/ttec/humanifyos/pkg/common"
	"bitbucket.org/ttec/humanifyos/pkg/common/models"
	contracts "bitbucket.org/ttec/humanifyos/pkg/contracts/core"
	"bitbucket.org/ttec/humanifyos/pkg/lib/auth"
	"bitbucket.org/ttec/humanifyos/pkg/lib/events/publisher"
	"bitbucket.org/ttec/humanifyos/pkg/lib/events/subscribe"
	"bitbucket.org/ttec/humanifyos/pkg/lib/httpserver"
	"bitbucket.org/ttec/humanifyos/pkg/lib/httpx"
	"bitbucket.org/ttec/humanifyos/pkg/lib/token"
)

// Config keys of the auth flows (HOSPACK/HOS/CORE/spec/CONFIG-KEYS.md).
//
//nolint:gosec // key names, not credentials
const (
	EnvTokenTTL          = "CORE_TOKEN_TTL"
	EnvSvcTokenTTL       = "CORE_SVC_TOKEN_TTL"
	EnvActTokenEnabled   = "CORE_ACT_TOKEN_ENABLED"
	EnvActTokenTTLMax    = "CORE_ACT_TOKEN_TTL_MAX"
	EnvAuthMaxFailed     = "CORE_AUTH_MAX_FAILED"
	EnvAuthLockMinutes   = "CORE_AUTH_LOCK_MINUTES"
	EnvPasswordMinLength = "CORE_PASSWORD_MIN_LENGTH"
	EnvPasswordHistory   = "CORE_PASSWORD_HISTORY"
	EnvArgon2Params      = "CORE_ARGON2_PARAMS"
	EnvOIDCIssuers       = "CORE_OIDC_ISSUERS"
)

// Routes of the auth tag, relative to /v1/core.
const (
	authLoginPath       = "/auth/login"
	authPasswordPath    = "/auth/password"
	authSelectPath      = "/auth/select"
	authTokenPath       = "/auth/token" //nolint:gosec // a route, not a credential
	authLogoutPath      = "/auth/logout"
	authMePath          = "/auth/me"
	authSessionPath     = "/auth/sessions/{jti}"
	authSsoStartPath    = "/auth/sso/start"
	authSsoCallbackPath = "/auth/sso/callback"
)

const (
	// loginRatePerMinute is the per-address login limit (burst = the rate).
	loginRatePerMinute = 10
	// softDelayAfter failures of one identifier, each further attempt waits softDelayStep more,
	// up to softDelayMax; the count is forgotten softDelayWindow after the last failure.
	softDelayAfter  = 3
	softDelayStep   = 250 * time.Millisecond
	softDelayMax    = 2 * time.Second
	softDelayWindow = 15 * time.Minute
	softDelayCap    = 10000
	// refreshReuse is how long a refresh of one token answers the token it issued first.
	refreshReuse = 60 * time.Second
	// minActTTLS and maxActTTLS bound ttl_s of grant act (openapi-core issueToken).
	minActTTLS = 60
	maxActTTLS = 900
)

// authDeps are the collaborators of the auth tag; SSORepo and Validator are nil without SSO.
type authDeps struct {
	Repo      coreauth.Repo
	Signer    coreauth.Signer
	Revoker   coreauth.Revoker
	Publisher publisher.Publisher
	SSORepo   sso.Repo
	Validator sso.TokenValidator
	// Parties, when set, is the provider source of the browser flow. Nil uses SSORepo when
	// that value implements sso.PartySource (the store).
	Parties sso.PartySource
	// OIDCClient is the HTTP client for discovery and the code exchange.
	OIDCClient *http.Client
	// Secrets resolves a provider secret_ref. Nil leaves a reference unresolved.
	Secrets func(context.Context, string) (string, error)
	// Nonce, when set, pins the browser nonce (tests with a recorded id_token).
	Nonce func() (string, error)
}

// browserFrom, when set, supplies the OIDC browser instead of the one built from the store.
// Tests set it; production leaves it nil.
var browserFrom func(*authAPI) *sso.Browser

// newAuthDeps builds the auth tag's collaborators from the store and the environment; ok false
// leaves the tag unmounted (no store). Tests swap it.
var newAuthDeps = func(s *Server) (authDeps, bool, error) {
	st := s.Store()
	if st == nil {
		return authDeps{}, false, nil
	}
	signer, err := coreauth.SignerFromEnv(os.Getenv)
	if err != nil {
		return authDeps{}, false, fmt.Errorf("signer: %w", err)
	}
	rev, err := coreauth.DaprRevokerFromEnv()
	if err != nil {
		return authDeps{}, false, fmt.Errorf("revoker: %w", err)
	}
	d := authDeps{Repo: coreauth.StoreRepo{S: st}, Signer: signer, Revoker: rev}
	if p, perr := publisher.FromEnv(context.Background()); perr == nil {
		d.Publisher = p
	} else {
		s.Log().Error().Err(perr).Msg("core-api: no event publisher: core.auth.session.revoked.v1 is not published")
	}
	issuers, err := sso.ParseIssuers(os.Getenv(EnvOIDCIssuers))
	if err != nil {
		return authDeps{}, false, err
	}
	repo := sso.StoreRepo{S: st}
	d.SSORepo = repo
	d.Validator = sso.NewOIDCValidator(issuers, sso.WithIssuerLookup(repo.EnabledIssuer))
	return d, true, nil
}

// loginSleep waits d or until ctx is done; tests swap it.
var loginSleep = func(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// authAPIs is the authAPI of each Server whose routes are mounted, for its event registrar.
var authAPIs sync.Map

func init() {
	Register("auth", mountAuth)
	RegisterEvents("auth", func(s *Server) []subscribe.Sub {
		a, ok := authAPIs.Load(s)
		if !ok {
			return nil
		}
		return []subscribe.Sub{a.(*authAPI).svc.RevokedSubscription()}
	})
}

// authAPI serves the auth tag of one Server.
type authAPI struct {
	s       *Server
	repo    coreauth.Repo
	svc     *coreauth.Service
	modules *rubricRoles
	sso     *sso.Service
	browser *sso.Browser
	grants  *authz.Grants
	delay   *softDelay
	fresh   *refreshCache

	// dummy is the credential an unknown identifier is verified against, and verifyCost what one
	// verify of it costs on this replica.
	dummy      models.CoreUserPasswd
	verifyCost time.Duration
}

// mountAuth mounts the auth tag. Without a store, or with a malformed CORE_* auth key, nothing is
// mounted and the operations stay 501.
func mountAuth(r chi.Router, s *Server) {
	a, err := newAuthAPI(s)
	if err != nil {
		s.Log().Error().Err(err).Msg("core-api: the auth routes are not mounted")
		return
	}
	if a == nil {
		return
	}
	authAPIs.Store(s, a)
	limit := perAddress(httpx.RateLimit(loginRatePerMinute/60.0, loginRatePerMinute))
	r.With(limit).Post(authLoginPath, a.login)
	r.With(limit).Post(authPasswordPath, a.changePassword)
	r.With(limit).Get(authSsoStartPath, a.ssoStart)
	r.With(limit).Get(authSsoCallbackPath, a.ssoCallback)
	r.Post(authSelectPath, a.selectAccount)
	r.Post(authTokenPath, a.issueToken)
	r.Post(authLogoutPath, a.logout)
	r.Get(authMePath, a.whoAmI)
	r.Get(authSessionPath, a.getSession)
}

func newAuthAPI(s *Server) (*authAPI, error) {
	opt, err := authOptionsFromEnv(os.Getenv)
	if err != nil {
		return nil, err
	}
	d, ok, err := newAuthDeps(s)
	if err != nil || !ok {
		return nil, err
	}
	key, err := ticketKey(d.Signer)
	if err != nil {
		return nil, err
	}
	grants := s.Authorizer().Grants()
	deps := coreauth.Deps{
		Repo: d.Repo, Signer: d.Signer, Revoker: d.Revoker, Publisher: d.Publisher, Grants: grants,
		Source: App, TicketKey: key,
	}
	modules := newRubricRoles(s, d.Signer, opt.Now)
	if modules != nil {
		deps.Modules = modules
	}
	svc, err := coreauth.New(deps, opt)
	if err != nil {
		return nil, err
	}
	a := &authAPI{s: s, repo: d.Repo, svc: svc, modules: modules, grants: grants, delay: newSoftDelay(), fresh: newRefreshCache()}
	if d.SSORepo != nil && d.Validator != nil {
		if a.sso, err = sso.New(sso.Deps{Repo: d.SSORepo, Validator: d.Validator, Issuer: svc, TicketKey: key, Now: opt.Now}); err != nil {
			return nil, err
		}
	}
	if browserFrom != nil {
		a.browser = browserFrom(a)
	} else if a.sso != nil {
		src := d.Parties
		if src == nil {
			src, _ = d.SSORepo.(sso.PartySource)
		}
		if src != nil {
			a.browser = sso.NewBrowser(sso.BrowserDeps{
				Parties: src, Login: a.sso, Client: d.OIDCClient, Secrets: d.Secrets, Now: opt.Now, Nonce: d.Nonce,
			})
		}
	}
	params := opt.Argon2
	if params == (coreauth.Argon2Params{}) {
		params = coreauth.DefaultArgon2
	}
	if a.dummy, err = coreauth.HashPassword("dummy", "dummy-credential-of-no-account", params); err != nil {
		return nil, err
	}
	a.verifyCost = measureVerify(a.dummy)
	return a, nil
}

// ticketKey is the login-ticket key both the issuer and the SSO login seal with.
func ticketKey(sg coreauth.Signer) ([]byte, error) {
	hs, ok := sg.(*coreauth.HMACSigner)
	if !ok {
		return nil, errors.New("the auth routes need the HMAC signer (its derived login-ticket key)")
	}
	return hs.TicketKey(), nil
}

// measureVerify is the fastest of three verifies of row: what an argon2id check costs here.
func measureVerify(row models.CoreUserPasswd) time.Duration {
	best := time.Duration(0)
	for range 3 {
		start := time.Now()
		_ = coreauth.VerifyPassword(row, "not-the-dummy-credential")
		if d := time.Since(start); best == 0 || d < best {
			best = d
		}
	}
	return best
}

// authOptionsFromEnv reads the CORE_* auth keys; an empty key takes its CONFIG-KEYS default, a
// malformed one is an error naming it.
func authOptionsFromEnv(getenv func(string) string) (coreauth.Options, error) {
	opt := coreauth.Options{Env: getenv(coreauth.EnvDDEnv)}
	durations := []struct {
		key  string
		dst  *time.Duration
		unit time.Duration
	}{
		{EnvTokenTTL, &opt.TokenTTL, 0},
		{EnvSvcTokenTTL, &opt.SvcTokenTTL, 0},
		{EnvActTokenTTLMax, &opt.ActTTLMax, 0},
		{EnvAuthLockMinutes, &opt.LockFor, time.Minute},
	}
	for _, d := range durations {
		v := strings.TrimSpace(getenv(d.key))
		if v == "" {
			continue
		}
		var (
			dur time.Duration
			err error
		)
		if d.unit != 0 {
			var n int
			n, err = strconv.Atoi(v)
			dur = time.Duration(n) * d.unit
		} else {
			dur, err = time.ParseDuration(v)
		}
		if err != nil || dur <= 0 {
			return coreauth.Options{}, fmt.Errorf("%s=%q is not a positive duration", d.key, v)
		}
		*d.dst = dur
	}
	if opt.ActTTLMax > coreauth.MaxActTTL {
		return coreauth.Options{}, fmt.Errorf("%s=%s exceeds %s", EnvActTokenTTLMax, opt.ActTTLMax, coreauth.MaxActTTL)
	}
	for key, dst := range map[string]*int{
		EnvAuthMaxFailed: &opt.MaxFailed, EnvPasswordMinLength: &opt.PasswordMinLength, EnvPasswordHistory: &opt.PasswordHistory,
	} {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return coreauth.Options{}, fmt.Errorf("%s=%q is not a positive integer", key, v)
		}
		*dst = n
	}
	if v := strings.TrimSpace(getenv(EnvArgon2Params)); v != "" {
		p, err := coreauth.ParseArgon2Params(v)
		if err != nil {
			return coreauth.Options{}, fmt.Errorf("%s: %w", EnvArgon2Params, err)
		}
		opt.Argon2 = p
	}
	if v := strings.TrimSpace(getenv(EnvActTokenEnabled)); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return coreauth.Options{}, fmt.Errorf("%s=%q is not a flag", EnvActTokenEnabled, v)
		}
		opt.ActEnabled = &on
	}
	return opt, nil
}

// perAddress runs lim (which buckets by Claims.Tenant) keyed by the client address alone, and
// hands next the request as it came.
func perAddress(lim func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		inner := lim(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			orig, _ := r.Context().Value(origRequestKey{}).(*http.Request)
			next.ServeHTTP(w, orig)
		}))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bucket := auth.Claims{Tenant: "login\x00" + remoteHost(r.RemoteAddr)}
			ctx := context.WithValue(auth.With(r.Context(), bucket), origRequestKey{}, r)
			inner.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// tokenBody is the token answer of login, select, token and me (openapi-core id017); me has no
// access_token.
type tokenBody struct {
	AccessToken string                `json:"access_token,omitempty"`
	ExpiresAt   time.Time             `json:"expires_at"`
	Tid         string                `json:"tid"`
	Pid         string                `json:"pid"`
	Sid         string                `json:"sid"`
	UserID      string                `json:"user_id"`
	Scopes      []string              `json:"scopes"`
	Roles       []contracts.RoleGrant `json:"roles"`
	JTI         string                `json:"jti"`
	Act         *contracts.ActClaim   `json:"act,omitempty"`
}

// chooseBody is login's 202 answer.
type chooseBody struct {
	LoginTicket string        `json:"login_ticket"`
	Choose      []chooseEntry `json:"choose"`
}

type chooseEntry struct {
	UserID     string  `json:"user_id"`
	Enterprise string  `json:"enterprise"`
	Client     *string `json:"client"`
	Domain     *string `json:"domain"`
}

func (a *authAPI) tokenView(ctx context.Context, tok string, c token.Claims) (tokenBody, error) {
	roles, err := a.roles(ctx, c.User)
	if err != nil {
		return tokenBody{}, err
	}
	b := tokenBody{
		AccessToken: tok, ExpiresAt: c.Exp.UTC(), Tid: c.Tenant, Pid: c.Program, Sid: c.SubTenant,
		UserID: c.User, Scopes: slices.Clone(c.Scopes), Roles: roles, JTI: c.JTI,
	}
	if b.Scopes == nil {
		b.Scopes = []string{}
	}
	if c.Act != nil {
		b.Act = &contracts.ActClaim{Sub: c.Act.Sub, Role: c.Act.Role, Jti: c.Act.JTI}
	}
	return b, nil
}

// roles are userID's CORE grants (is_admin expanded) as RoleGrant rows.
func (a *authAPI) roles(ctx context.Context, userID string) ([]contracts.RoleGrant, error) {
	grants, err := a.grants.For(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.RoleGrant, 0, len(grants))
	for _, g := range grants {
		out = append(out, contracts.RoleGrant{
			Role: contracts.Role(g.Role), ScopeType: contracts.RoleGrantScopeType(g.ScopeType), ScopeId: g.ScopeID,
		})
	}
	return out, nil
}

func (a *authAPI) writeIssued(w http.ResponseWriter, r *http.Request, iss coreauth.Issued) {
	b, err := a.tokenView(r.Context(), iss.Token, iss.Claims)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, b)
}

func (a *authAPI) writeLogin(w http.ResponseWriter, r *http.Request, res coreauth.LoginResult) {
	if res.Issued != nil {
		a.writeIssued(w, r, *res.Issued)
		return
	}
	body := chooseBody{LoginTicket: res.Ticket, Choose: make([]chooseEntry, 0, len(res.Choose))}
	for _, c := range res.Choose {
		body.Choose = append(body.Choose, chooseEntry{
			UserID: c.UserID, Enterprise: c.EnterpriseID, Client: nonEmpty(c.ClientID), Domain: nonEmpty(c.Domain),
		})
	}
	httpserver.WriteJSON(w, http.StatusAccepted, body)
}

// fail answers err: a *common.Error as itself, anything else 500 internal with an error line.
func (a *authAPI) fail(w http.ResponseWriter, r *http.Request, err error) {
	var pe *common.Error
	if errors.As(err, &pe) {
		common.WriteHTTP(w, pe)
		return
	}
	a.s.Log().Req(r.Context()).Error().Err(err).Str("route", r.URL.Path).Msg("core-api: auth")
	common.WriteHTTP(w, common.ErrInternal())
}

// ssoStart is GET /v1/core/auth/sso/start. It stores state, a nonce and a PKCE verifier and
// redirects to the provider authorize URL from discovery.
//
// Errors: 422 validation_failed (return_to is not on the allowlist), 503 upstream_unavailable
// (unknown or disabled provider, or discovery failed).
func (a *authAPI) ssoStart(w http.ResponseWriter, r *http.Request) {
	if a.browser == nil {
		writeUpstream(w)
		return
	}
	loc, err := a.browser.Start(r.Context(), r.URL.Query().Get("idp"), r.URL.Query().Get("return_to"))
	if err != nil {
		a.ssoFail(w, r, err)
		return
	}
	http.Redirect(w, r, loc, http.StatusFound)
}

// ssoCallback is GET /v1/core/auth/sso/callback. It checks state, exchanges the code and calls
// LoginSSO. The body matches password login: 200 with a token, or 202 with a choose ticket.
//
// Errors: 401 invalid_state (bad or reused state), 401 invalid_credentials (unknown subject),
// 503 upstream_unavailable (the code exchange failed).
func (a *authAPI) ssoCallback(w http.ResponseWriter, r *http.Request) {
	if a.browser == nil {
		writeUpstream(w)
		return
	}
	res, err := a.browser.Complete(r.Context(), r.URL.Query().Get("code"), r.URL.Query().Get("state"))
	if err != nil {
		a.ssoFail(w, r, err)
		return
	}
	a.writeLogin(w, r, res)
}

func (a *authAPI) ssoFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, sso.ErrProviderUnavailable):
		writeUpstream(w)
	case errors.Is(err, sso.ErrReturnTo):
		a.fail(w, r, common.ErrValidationFailed().WithMessage("return_to is not on this provider's allowlist").WithPointer("/return_to"))
	case errors.Is(err, sso.ErrBrowserState):
		httpserver.WriteJSON(w, http.StatusUnauthorized, common.Error{
			Class: common.ClassUnauthorized, Code: common.CodeInvalidState,
			Message: "the SSO state is unknown or already used",
		})
	default:
		a.fail(w, r, err)
	}
}

func writeUpstream(w http.ResponseWriter) {
	httpserver.WriteJSON(w, http.StatusServiceUnavailable, common.Error{
		Class: common.ClassUnavailable, Code: common.CodeUpstreamUnavailable,
		Message: "the identity provider is unknown, disabled or did not complete discovery",
	})
}

// login is POST /v1/core/auth/login: identifier + password (domain from the body or ?domain=), or
// idp + id_token. Every refusal of a credential, an unknown identifier included, is the same 401
// invalid_credentials body.
func (a *authAPI) login(w http.ResponseWriter, r *http.Request) {
	var body contracts.LoginJSONBody
	if err := httpserver.ReadJSON(r, 0, &body); err != nil {
		common.WriteHTTP(w, err)
		return
	}
	ctx := r.Context()
	if idp, idToken := deref(body.Idp), deref(body.IdToken); idp != "" || idToken != "" {
		if a.sso == nil || idp == "" || idToken == "" {
			common.WriteHTTP(w, common.ErrInvalidCredentials())
			return
		}
		res, err := a.sso.LoginSSO(ctx, sso.Request{IDP: idp, IDToken: idToken})
		if err != nil {
			a.fail(w, r, err)
			return
		}
		a.writeLogin(w, r, res)
		return
	}
	identifier, password := strings.TrimSpace(deref(body.Identifier)), deref(body.Password)
	domain := deref(body.Domain)
	if domain == "" {
		domain = r.URL.Query().Get("domain")
	}
	key := identifierKey(identifier)
	if d := a.delay.wait(key, time.Now()); d > 0 {
		loginSleep(ctx, d)
	}
	start := time.Now()
	var (
		res coreauth.LoginResult
		err error
	)
	if identifier == "" || password == "" {
		err = common.ErrInvalidCredentials()
	} else {
		res, err = a.svc.Login(ctx, coreauth.LoginRequest{Identifier: identifier, Password: password, Domain: domain})
	}
	if errors.Is(err, common.ErrInvalidCredentials()) {
		a.equalize(start, password)
		a.delay.fail(key, time.Now())
	} else if err == nil {
		a.delay.reset(key)
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.writeLogin(w, r, res)
}

// changePassword is POST /v1/core/auth/password. The temporary password is verified, replaced
// with must_change false, and the same token shape as login is issued.
//
// Errors: 400 invalid_payload, 401 invalid_credentials, 403 forbidden, 422 password_reused,
// 422 validation_failed.
func (a *authAPI) changePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Identifier      string `json:"identifier"`
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := httpserver.ReadJSON(r, 0, &body); err != nil {
		common.WriteHTTP(w, err)
		return
	}
	identifier := strings.TrimSpace(body.Identifier)
	if identifier == "" || body.CurrentPassword == "" || body.NewPassword == "" {
		common.WriteHTTP(w, common.ErrInvalidCredentials())
		return
	}
	ctx := r.Context()
	key := identifierKey(identifier)
	if d := a.delay.wait(key, time.Now()); d > 0 {
		loginSleep(ctx, d)
	}
	res, err := a.svc.ChangePassword(ctx, identifier, body.CurrentPassword, body.NewPassword)
	if errors.Is(err, common.ErrInvalidCredentials()) {
		a.delay.fail(key, time.Now())
	} else if err == nil {
		a.delay.reset(key)
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.writeLogin(w, r, res)
}

// equalize verifies password against the dummy credential when the refused login returned faster
// than one verify: no account was checked (unknown identifier, no standard account), so the
// answer costs what a wrong password costs.
func (a *authAPI) equalize(start time.Time, password string) {
	if time.Since(start) < a.verifyCost*3/4 {
		_ = coreauth.VerifyPassword(a.dummy, password)
	}
}

// selectAccount is POST /v1/core/auth/select: redeem the login ticket for one of its accounts,
// narrowed to tid / pid / sid (narrow only; sid without pid is 422 invalid_claims).
func (a *authAPI) selectAccount(w http.ResponseWriter, r *http.Request) {
	var body contracts.SelectAccountJSONBody
	if err := httpserver.ReadJSON(r, 0, &body); err != nil {
		common.WriteHTTP(w, err)
		return
	}
	iss, err := a.svc.SelectAccount(r.Context(), body.LoginTicket, body.UserId, deref(body.Tid), deref(body.Pid), deref(body.Sid))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.writeIssued(w, r, iss)
}

// issueToken is POST /v1/core/auth/token: client_credentials (svc_engine accounts), refresh (the
// caller's own Bearer, renewed; one token per old token within refreshReuse) and act (an
// impersonation token minted with the caller's own Bearer, Q-395).
//
// Errors: 422 validation_failed (grant_type, user_id or ttl_s), 401 invalid_credentials, 403
// locked, 403 forbidden (a role that is not a service role, or a refresh of an impersonation or
// service token), 401 missing_token, 403 act_disabled, 403 act_nested, 403 act_not_allowed, 403
// act_target_admin, 404 not_found.
func (a *authAPI) issueToken(w http.ResponseWriter, r *http.Request) {
	var body contracts.IssueTokenJSONBody
	if err := httpserver.ReadJSON(r, 0, &body); err != nil {
		common.WriteHTTP(w, err)
		return
	}
	if body.GrantType == nil {
		common.WriteHTTP(w, errGrantType())
		return
	}
	var (
		iss coreauth.Issued
		err error
	)
	switch *body.GrantType {
	case contracts.ClientCredentials:
		iss, err = a.svc.ClientCredentials(r.Context(), deref(body.ClientId), deref(body.ClientSecret), deref(body.Tid))
	case contracts.Refresh:
		iss, err = a.refresh(r.Context())
	case contracts.Act:
		iss, err = a.act(r.Context(), body)
	default:
		err = errGrantType()
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.writeIssued(w, r, iss)
}

func errGrantType() *common.Error {
	return common.ErrValidationFailed().
		WithMessage("grant_type must be client_credentials, refresh or act").WithPointer("/grant_type")
}

// act mints the impersonation token: user_id is the target, ttl_s its lifetime in [60, 900]
// (capped by CORE_ACT_TOKEN_TTL_MAX; absent means that cap).
func (a *authAPI) act(ctx context.Context, body contracts.IssueTokenJSONBody) (coreauth.Issued, error) {
	c, ok := auth.From(ctx)
	if !ok {
		return coreauth.Issued{}, common.ErrMissingToken()
	}
	target := strings.TrimSpace(deref(body.UserId))
	if target == "" {
		return coreauth.Issued{}, common.ErrValidationFailed().WithMessage("grant_type act needs user_id").WithPointer("/user_id")
	}
	var ttl time.Duration
	if body.TtlS != nil {
		if *body.TtlS < minActTTLS || *body.TtlS > maxActTTLS {
			return coreauth.Issued{}, common.ErrValidationFailed().
				WithMessage(fmt.Sprintf("ttl_s must be between %d and %d", minActTTLS, maxActTTLS)).WithPointer("/ttl_s")
		}
		ttl = time.Duration(*body.TtlS) * time.Second
	}
	return a.svc.IssueAct(ctx, tokenClaims(c), target, deref(body.Pid), deref(body.Sid), ttl)
}

// refresh issues a new token at the caller's own level. An impersonation token is never renewed
// (a new one is minted), nor a service token (client_credentials again).
func (a *authAPI) refresh(ctx context.Context) (coreauth.Issued, error) {
	c, ok := auth.From(ctx)
	if !ok {
		return coreauth.Issued{}, common.ErrMissingToken()
	}
	if c.Act != nil {
		return coreauth.Issued{}, common.ErrForbidden().WithMessage("an impersonation token is not refreshed: mint a new one")
	}
	if c.Client != "" && c.Client == c.User {
		return coreauth.Issued{}, common.ErrForbidden().WithMessage("a service token renews through grant_type client_credentials")
	}
	if c.Typ == token.TypM2M {
		return coreauth.Issued{}, common.ErrForbidden().WithMessage("an m2m token is static and is not refreshed")
	}
	if c.JTI == "" {
		return coreauth.Issued{}, common.ErrUnauthorized()
	}
	return a.fresh.do(ctx, c.JTI, time.Now(), func() (coreauth.Issued, error) {
		return a.svc.Issue(ctx, c.User, c.Tenant, c.Program, c.SubTenant, c.Client)
	})
}

// logout is POST /v1/core/auth/logout: revoke the caller's own session (hos-revocations, then
// core_session.revoked_at, then core.auth.session.revoked.v1).
//
// Errors: 401 unauthorized, 404 not_found (the session is already gone), 503
// revocation_unavailable.
func (a *authAPI) logout(w http.ResponseWriter, r *http.Request) {
	c, _ := auth.From(r.Context())
	if err := a.svc.Logout(r.Context(), c.JTI); err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// whoAmI is GET /v1/core/auth/me: the caller's token claims in the token shape, without the token.
//
// Errors: 401 unauthorized, 500 internal.
func (a *authAPI) whoAmI(w http.ResponseWriter, r *http.Request) {
	c, _ := auth.From(r.Context())
	b, err := a.tokenView(r.Context(), "", tokenClaims(c))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, b)
}

// getSession is GET /v1/core/auth/sessions/{jti}: the session row (audit), visible at the caller's
// level, to its own user or a platform, enterprise or client admin; any other is 404.
//
// Errors: 401 unauthorized, 404 not_found.
func (a *authAPI) getSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, _ := auth.From(ctx)
	sess, err := a.repo.Session(ctx, store.ScopeOf(c), chi.URLParam(r, "jti"))
	if errors.Is(err, store.ErrNotFound) {
		common.WriteHTTP(w, common.ErrNotFound())
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if sess.UserID != c.User {
		sc, _ := authz.ScopeFrom(ctx)
		if !sc.HasRole(common.RolePlatformAdmin, common.RoleEnterpriseAdmin, common.RoleClientAdmin) {
			common.WriteHTTP(w, common.ErrNotFound())
			return
		}
	}
	httpserver.WriteJSON(w, http.StatusOK, sessionView(sess))
}

func sessionView(s models.CoreSession) contracts.Session {
	issued, expires := s.IssuedAt.UTC(), s.ExpiresAt.UTC()
	out := contracts.Session{
		SessionId: &s.SessionID, TenantId: &s.TenantID, ProgramId: unwildPtr(s.ProgramID), SubtenantId: unwildPtr(s.SubtenantID),
		IssuedAt: &issued, ExpiresAt: &expires,
	}
	if s.RevokedAt != nil {
		at := s.RevokedAt.UTC()
		out.RevokedAt = &at
	}
	return out
}

func unwildPtr(v string) *string {
	if v == auth.Wildcard {
		v = ""
	}
	return &v
}

// tokenClaims is the gateway's Claims as the issuer reads them.
func tokenClaims(c auth.Claims) token.Claims {
	out := token.Claims{
		Tenant: c.Tenant, Program: c.Program, SubTenant: c.SubTenant, User: c.User, Client: c.Client,
		Scopes: slices.Clone(c.Scopes), JTI: c.JTI, Exp: c.Exp, Raw: c.Raw,
	}
	if c.Act != nil {
		act := *c.Act
		out.Act = &act
	}
	return out
}

func nonEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// identifierKey is the soft-delay key of a login identifier: a digest, so no e-mail is held.
func identifierKey(identifier string) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(identifier))))
}

// softDelay counts recent login failures per identifier on this replica.
type softDelay struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]delayEntry
}

type delayEntry struct {
	failures int
	last     time.Time
}

func newSoftDelay() *softDelay { return &softDelay{entries: map[[sha256.Size]byte]delayEntry{}} }

// wait is how long the next attempt for key waits: softDelayStep per failure past softDelayAfter,
// at most softDelayMax.
func (d *softDelay) wait(key [sha256.Size]byte, now time.Time) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.entries[key]
	if !ok || now.Sub(e.last) > softDelayWindow || e.failures < softDelayAfter {
		return 0
	}
	return min(time.Duration(e.failures-softDelayAfter+1)*softDelayStep, softDelayMax)
}

func (d *softDelay) fail(key [sha256.Size]byte, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.entries[key]
	if ok && now.Sub(e.last) > softDelayWindow {
		e = delayEntry{}
	}
	if !ok && len(d.entries) >= softDelayCap {
		d.evict(now)
	}
	d.entries[key] = delayEntry{failures: e.failures + 1, last: now}
}

// evict drops the expired entries, else the oldest one.
func (d *softDelay) evict(now time.Time) {
	var oldest [sha256.Size]byte
	var at time.Time
	for k, e := range d.entries {
		if now.Sub(e.last) > softDelayWindow {
			delete(d.entries, k)
			continue
		}
		if at.IsZero() || e.last.Before(at) {
			oldest, at = k, e.last
		}
	}
	if len(d.entries) >= softDelayCap {
		delete(d.entries, oldest)
	}
}

func (d *softDelay) reset(key [sha256.Size]byte) {
	d.mu.Lock()
	delete(d.entries, key)
	d.mu.Unlock()
}

// refreshCache makes refresh idempotent per old jti: within refreshReuse the first issue's token is
// answered again, and concurrent refreshes of one token wait for the first.
type refreshCache struct {
	mu      sync.Mutex
	entries map[string]*refreshEntry
}

type refreshEntry struct {
	ready chan struct{}
	at    time.Time
	iss   coreauth.Issued
	err   error
}

func newRefreshCache() *refreshCache { return &refreshCache{entries: map[string]*refreshEntry{}} }

func (c *refreshCache) do(ctx context.Context, jti string, now time.Time, issue func() (coreauth.Issued, error)) (coreauth.Issued, error) {
	c.mu.Lock()
	for k, e := range c.entries {
		if now.Sub(e.at) > refreshReuse {
			select {
			case <-e.ready:
				delete(c.entries, k)
			default:
			}
		}
	}
	e, ok := c.entries[jti]
	if !ok {
		e = &refreshEntry{ready: make(chan struct{}), at: now}
		c.entries[jti] = e
	}
	c.mu.Unlock()
	if ok {
		select {
		case <-e.ready:
			return e.iss, e.err
		case <-ctx.Done():
			return coreauth.Issued{}, ctx.Err()
		}
	}
	e.iss, e.err = issue()
	if e.err != nil {
		c.mu.Lock()
		delete(c.entries, jti)
		c.mu.Unlock()
	}
	close(e.ready)
	return e.iss, e.err
}
