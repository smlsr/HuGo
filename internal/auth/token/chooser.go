package token

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/httpx"
)

// ChooseAccount implements `POST /api/v1/auth/choose-account` (gen.ServerInterface).
//
// It consumes a signed 5-minute EdDSA chooser ticket (from `chooser_ticket` in
// the JSON body or fallback `hugo_chooser` HttpOnly cookie), verifies its
// signature, expiry, single-use status, and membership in the requested
// `account_id` (matching by ULID or account slug), and issues a 15-minute EdDSA
// access JWT and rotating SHA-256-hashed refresh token for that account.
func (h *Handler) ChooseAccount(w http.ResponseWriter, r *http.Request, params gen.ChooseAccountParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if !validateIdempotencyHeader(w, r, params.IdempotencyKey) {
		return
	}

	if h == nil || h.sessions == nil {
		kit.WriteError(w, r, ssooidc.ErrProviderUnavailable)
		return
	}

	var req gen.ChooseAccountRequest
	if !decodeJSONBody(w, r, &req, false) {
		return
	}

	targetAccount := strings.TrimSpace(derefString(req.AccountId))
	if targetAccount == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_missing_account_id")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, httpx.Problem{
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "account_id is required",
			Pointer: "/account_id",
		})
		return
	}

	rawTicket := strings.TrimSpace(derefString(req.ChooserTicket))
	if rawTicket == "" {
		if c, err := r.Cookie(authweb.ChooserCookieName); err == nil {
			rawTicket = strings.TrimSpace(c.Value)
		}
	}
	if rawTicket == "" {
		clearChooserCookie(w, r)
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_missing_ticket")
		writeUniformAuthRefusal(w, r)
		return
	}

	now := h.clock.Now().UTC()
	claims, err := authweb.VerifyChooserTicket(rawTicket, h.sessions.PublicKey(), now)
	if err != nil {
		clearChooserCookie(w, r)
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_invalid_ticket")
		writeUniformAuthRefusal(w, r)
		return
	}

	var chosen *authweb.ChooserAccountClaim
	for i := range claims.Accounts {
		cand := &claims.Accounts[i]
		if strings.EqualFold(strings.TrimSpace(cand.AccountID), targetAccount) ||
			(strings.TrimSpace(cand.AccountSlug) != "" && strings.EqualFold(strings.TrimSpace(cand.AccountSlug), targetAccount)) {
			chosen = cand
			break
		}
	}
	if chosen == nil {
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_account_not_listed")
		writeUniformAuthRefusal(w, r)
		return
	}

	// Consume the chooser ticket atomically (single-use) before issuing the session.
	ticketExp := time.Unix(claims.Expires, 0).UTC()
	if !h.consumeChooserTicket(rawTicket, now, ticketExp) {
		clearChooserCookie(w, r)
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_ticket_replayed")
		writeUniformAuthRefusal(w, r)
		return
	}

	acctIdent, ok, err := h.loadActiveAccountIdentity(ctx, chosen.UserID, chosen.AccountID)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, chosen.AccountID, "chooser_lookup_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to verify selected account",
		})
		return
	}
	if !ok {
		clearChooserCookie(w, r)
		h.logEvent(ctx, slog.LevelWarn, "", "chooser_account_inactive")
		writeUniformAuthRefusal(w, r)
		return
	}

	sess, err := h.sessions.IssueSession(ctx, acctIdent)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acctIdent.AccountID, "chooser_session_issue_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to issue session",
		})
		return
	}

	clearChooserCookie(w, r)
	setRefreshCookie(w, r, derefString(sess.RefreshToken), authweb.DefaultRefreshTTL)
	h.logEvent(ctx, slog.LevelInfo, derefString(sess.AccountId), "chooser_session_issued")
	httpx.WriteJSON(w, http.StatusOK, sess)
}

func (h *Handler) consumeChooserTicket(rawTicket string, now, expiresAt time.Time) bool {
	digest := authweb.HashRefreshToken(rawTicket)

	h.chooserMu.Lock()
	defer h.chooserMu.Unlock()

	for k, exp := range h.consumedChooser {
		if !exp.After(now) {
			delete(h.consumedChooser, k)
		}
	}
	if _, alreadyUsed := h.consumedChooser[digest]; alreadyUsed {
		return false
	}
	if len(h.consumedChooser) >= maxConsumedChooserCount {
		var oldestKey string
		var oldestExp time.Time
		for k, exp := range h.consumedChooser {
			if oldestKey == "" || exp.Before(oldestExp) {
				oldestKey = k
				oldestExp = exp
			}
		}
		if oldestKey != "" {
			delete(h.consumedChooser, oldestKey)
		}
	}
	h.consumedChooser[digest] = expiresAt
	return true
}
