package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	sso "github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/httpx"
)

// SsoCallback implements `GET /api/v1/auth/sso/callback` (gen.ServerInterface).
//
// It delegates state consumption and authorization code exchange to `ssokit`'s
// `Browser.Complete`, verifies the ID token and nonce via `Validator.Validate`,
// links accounts and synchronizes group grants via `Linker.Link`, and then:
//   - returns `401 invalid_state` for missing, expired, or reused state;
//   - returns the single uniform `401 invalid_credentials` body for every link
//     or token refusal without logging tokens, secrets, or e-mail addresses;
//   - issues a 15-minute EdDSA access JWT and rotating SHA-256-hashed refresh
//     token when one active account matches (responding `200` JSON or `302`
//     to the validated post-login `return_to` for browser navigations);
//   - issues a 5-minute signed EdDSA chooser ticket (`202` JSON or `302` to
//     `/login?choose_account=1` with an HttpOnly chooser cookie) when multiple
//     active accounts match.
func (h *Handler) SsoCallback(w http.ResponseWriter, r *http.Request, params gen.SsoCallbackParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)
	clearReturnCookie(w, r)

	if h == nil || h.kit == nil || h.sessions == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	oauthErr := strings.TrimSpace(derefParam(params.Error, r.URL.Query().Get("error")))
	code := strings.TrimSpace(derefParam(params.Code, r.URL.Query().Get("code")))
	state := strings.TrimSpace(derefParam(params.State, r.URL.Query().Get("state")))

	if oauthErr != "" {
		if state != "" {
			_ = h.consumeReturnTarget(r, state)
		}
		h.logEvent(ctx, slog.LevelInfo, "", "callback_idp_error")
		writeUniformAuthRefusal(w, r)
		return
	}

	if code == "" || state == "" {
		h.logEvent(ctx, slog.LevelInfo, "", "callback_invalid_state")
		kit.WriteError(w, r, ssooidc.ErrBrowserState)
		return
	}

	postLoginReturnTo := h.consumeReturnTarget(r, state)

	cb, err := h.kit.Complete(ctx, code, state)
	if err != nil {
		outcome := "callback_complete_error"
		level := slog.LevelWarn
		switch {
		case errors.Is(err, ssooidc.ErrBrowserState):
			outcome = "callback_invalid_state"
			level = slog.LevelInfo
		case errors.Is(err, ssooidc.ErrProviderUnavailable):
			outcome = "callback_provider_unavailable"
		}
		h.logEvent(ctx, level, "", outcome)
		kit.WriteError(w, r, err)
		return
	}

	var (
		ident          sso.Identity
		accounts       []link.Account
		provisioned    bool
		hasProvisioned bool
	)
	if resolver := h.getCallbackResolver(); resolver != nil {
		res, resolveErr := resolver.ResolveCallback(ctx, cb)
		if resolveErr != nil {
			// Never log ident.Email, cb.IDToken, or any token/secret on auth refusal.
			h.logEvent(ctx, slog.LevelInfo, "", "callback_link_refused")
			kit.WriteError(w, r, resolveErr)
			return
		}
		ident = res.Identity
		accounts = res.Accounts
		provisioned = res.Provisioned
		hasProvisioned = res.HasProvisioned
	} else {
		var linkErr error
		ident, accounts, linkErr = h.kit.ValidateAndLink(ctx, cb.IDP, cb.IDToken, cb.Nonce)
		if linkErr != nil {
			// Never log ident.Email, cb.IDToken, or any token/secret on auth refusal.
			h.logEvent(ctx, slog.LevelInfo, "", "callback_link_refused")
			kit.WriteError(w, r, linkErr)
			return
		}
	}

	if len(accounts) == 0 {
		h.logEvent(ctx, slog.LevelInfo, "", "callback_link_refused")
		kit.WriteError(w, r, link.ErrUnknownUser)
		return
	}

	if len(accounts) > 1 {
		challenge, err := h.sessions.IssueChooser(ctx, ident, accounts)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, "", "callback_chooser_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: "failed to issue account chooser ticket",
			})
			return
		}

		h.logEvent(ctx, slog.LevelInfo, "", "callback_chooser_required")
		if postLoginReturnTo != "" && wantsHTMLRedirect(r) {
			if chooserURL, ok := buildChooserRedirectURL(postLoginReturnTo); ok {
				setChooserCookie(w, r, challenge.ChooserTicket, h.sessions.chooserTTL)
				http.Redirect(w, r, chooserURL, http.StatusFound)
				return
			}
		}
		httpx.WriteJSON(w, http.StatusAccepted, challenge)
		return
	}

	acctIdent := extractAccountIdentity(accounts[0], ident.Email)
	sess, err := h.sessions.IssueSession(ctx, acctIdent)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acctIdent.AccountID, "callback_session_issue_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to issue session",
		})
		return
	}
	if hasProvisioned {
		p := provisioned
		sess.Provisioned = &p
	}

	setRefreshCookie(w, r, derefString(sess.RefreshToken), h.sessions.refreshTTL)
	h.logEvent(ctx, slog.LevelInfo, derefString(sess.AccountId), "callback_session_issued")

	if postLoginReturnTo != "" && !isCallbackURI(postLoginReturnTo) && wantsHTMLRedirect(r) && h.isAllowedReturnTo(ctx, cb.IDP, postLoginReturnTo) {
		http.Redirect(w, r, postLoginReturnTo, http.StatusFound)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, sess)
}

func wantsHTMLRedirect(r *http.Request) bool {
	if r == nil {
		return false
	}
	accept := strings.ToLower(strings.TrimSpace(r.Header.Get("Accept")))
	if accept == "" {
		return false
	}
	htmlIdx := strings.Index(accept, "text/html")
	if htmlIdx < 0 {
		return false
	}
	jsonIdx := strings.Index(accept, "application/json")
	if jsonIdx >= 0 && jsonIdx < htmlIdx {
		return false
	}
	return true
}

func buildChooserRedirectURL(returnTo string) (string, bool) {
	u, err := url.Parse(returnTo)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	dest := url.URL{
		Scheme:   u.Scheme,
		Host:     u.Host,
		Path:     "/login",
		RawQuery: "choose_account=1",
	}
	return dest.String(), true
}

func setChooserCookie(w http.ResponseWriter, r *http.Request, ticket string, ttl time.Duration) {
	maxAge := int(ttl.Seconds())
	if maxAge <= 0 {
		maxAge = int(DefaultChooserTTL.Seconds())
	}
	http.SetCookie(w, &http.Cookie{
		Name:     ChooserCookieName,
		Value:    ticket,
		Path:     "/api/v1/auth",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}
