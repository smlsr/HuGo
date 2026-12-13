package token

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

const (
	authzObjSelf   = "self"
	authzActWrite  = "write"
	logoutReason   = "logout"
	auditDenyEvent = "deny"
)

var (
	errLogoutCrossTenant = errors.New("auth/token: cross-tenant session logout")
	errLogoutForbidden   = errors.New("auth/token: forbidden session logout")
)

type revokedSession struct {
	ID     string
	UserID string
}

// Logout implements `POST /api/v1/auth/logout` (gen.ServerInterface).
//
// It enforces Casbin (`self`, `write`) failing closed when no authorizer is
// configured, rejects cross-tenant `X-Hugo-Account` headers or explicit
// foreign-tenant session/refresh references with `404 not_found` and an
// email-free, target-name-free refusal audit row, ignores stale ambient
// `hugo_refresh` browser cookies from another account/user, revokes the
// caller's session row(s) atomically in `sessions`, clears the `hugo_refresh`
// HttpOnly cookie, enforces principal-scoped `Idempotency-Key` deduplication,
// and publishes `session.revoked` on `ports.Bus`.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request, params gen.LogoutParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if _, _, ok := resolveIdempotencyKey(w, r, params.IdempotencyKey); !ok {
		return
	}

	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		h.logEvent(ctx, slog.LevelWarn, "", "logout_unauthenticated")
		writeUniformAuthRefusal(w, r)
		return
	}

	authz, concreteEnf := h.resolveAuthorizer()

	// Cross-tenant header check (defense-in-depth alongside enforcer.Middleware).
	if targetAcct := strings.TrimSpace(r.Header.Get(enforcer.HeaderTargetAccount)); targetAcct != "" {
		if !h.sameTenantPrincipal(ctx, principal, targetAcct) {
			enforcer.RejectCrossTenant(w, r, principal, authzObjSelf, authzActWrite, h.auditor, concreteEnf, h.logger)
			return
		}
	}

	// Fail closed when no Casbin authorizer is configured — never skip (self, write).
	if authz == nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "logout_authz_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "authorization enforcer unavailable",
		})
		return
	}

	// Enforce Casbin `(sub, acct:<account_id>, self, write)` — zero role checks in code.
	allowed, err := authz.Enforce(ctx, principal.Subject, principal.Domain(), authzObjSelf, authzActWrite)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "logout_authz_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "authorization error",
		})
		return
	}
	if !allowed {
		h.recordForbiddenAudit(ctx, principal)
		h.logEvent(ctx, slog.LevelWarn, principal.AccountID, "logout_forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return
	}

	h.servePrincipalIdempotent(w, r, principal, params.IdempotencyKey, func(w http.ResponseWriter, r *http.Request) {
		h.logoutOnce(w, r, principal, concreteEnf)
	})
}

func (h *Handler) logoutOnce(
	w http.ResponseWriter,
	r *http.Request,
	principal enforcer.Principal,
	concreteEnf *enforcer.Enforcer,
) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	var req gen.LogoutRequest
	if !decodeJSONBody(w, r, &req, true) {
		return
	}

	reqSessionID := strings.TrimSpace(derefString(req.SessionId))
	explicitRefresh := strings.TrimSpace(derefString(req.RefreshToken))
	var cookieRefresh string
	if explicitRefresh == "" {
		if c, err := r.Cookie(authweb.RefreshCookieName); err == nil {
			cookieRefresh = strings.TrimSpace(c.Value)
		}
	}
	allSessions := req.AllSessions != nil && *req.AllSessions

	now := h.clock.Now().UTC()
	revoked, crossTenant, forbiddenSameTenant, err := h.revokeSessions(
		ctx,
		principal,
		reqSessionID,
		explicitRefresh,
		cookieRefresh,
		allSessions,
		now,
	)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "logout_revoke_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to revoke session",
		})
		return
	}
	if crossTenant {
		enforcer.RejectCrossTenant(w, r, principal, authzObjSelf, authzActWrite, h.auditor, concreteEnf, h.logger)
		return
	}
	if forbiddenSameTenant {
		h.recordForbiddenAudit(ctx, principal)
		h.logEvent(ctx, slog.LevelWarn, principal.AccountID, "logout_foreign_user_forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return
	}

	if len(revoked) == 0 && strings.TrimSpace(principal.SessionID) != "" {
		revoked = append(revoked, revokedSession{
			ID:     strings.TrimSpace(principal.SessionID),
			UserID: strings.TrimSpace(principal.UserID),
		})
	}

	if h.bus != nil {
		for _, rev := range revoked {
			uid := strings.TrimSpace(rev.UserID)
			if uid == "" {
				uid = strings.TrimSpace(principal.UserID)
			}
			if pubErr := h.publishSessionRevoked(ctx, principal.AccountID, rev.ID, uid, logoutReason, now); pubErr != nil {
				h.logEvent(ctx, slog.LevelError, principal.AccountID, "logout_publish_error")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
					Status: http.StatusInternalServerError,
					Code:   httpx.CodeInternal,
					Detail: "failed to publish session revocation",
				})
				return
			}
		}
	}

	clearRefreshCookie(w, r)

	respSID := strings.TrimSpace(principal.SessionID)
	if len(revoked) > 0 {
		respSID = revoked[0].ID
	}
	acctID := strings.TrimSpace(principal.AccountID)
	resp := gen.Session{
		AccountId: &acctID,
	}
	if respSID != "" {
		resp.SessionId = &respSID
	}
	if slug := strings.TrimSpace(principal.AccountSlug); slug != "" {
		resp.AccountSlug = &slug
	}
	if uid := strings.TrimSpace(principal.UserID); uid != "" {
		resp.UserId = &uid
	}

	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "logout_ok")
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func authorizeSessionTarget(principal enforcer.Principal, row corestore.Session) error {
	if row.AccountID != principal.AccountID {
		return errLogoutCrossTenant
	}
	if strings.TrimSpace(principal.UserID) == "" {
		// Non-user callers (for example account API keys holding only self:write)
		// never own another user's session. Allow only if the target matches the
		// caller's own bound SessionID.
		if sid := strings.TrimSpace(principal.SessionID); sid != "" && row.ID == sid {
			return nil
		}
		return errLogoutForbidden
	}
	if row.UserID != principal.UserID {
		return errLogoutForbidden
	}
	return nil
}

func (h *Handler) revokeSessions(
	ctx context.Context,
	principal enforcer.Principal,
	reqSessionID string,
	explicitRefresh string,
	cookieRefresh string,
	allSessions bool,
	now time.Time,
) (revoked []revokedSession, crossTenant bool, forbiddenSameTenant bool, err error) {
	if h == nil || h.db == nil {
		return nil, false, false, errors.New("auth/token: DB is required")
	}

	seen := make(map[string]struct{})
	addRevoked := func(id, userID string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		revoked = append(revoked, revokedSession{
			ID:     id,
			UserID: strings.TrimSpace(userID),
		})
	}

	txErr := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector != nil && strings.EqualFold(tx.Dialector.Name(), string(corestore.DialectPostgres)) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", principal.AccountID).Error; err != nil {
				return err
			}
		}

		// 1. Validate and revoke explicit session_id; return sentinel error on
		// foreign tenant/user so GORM rolls back the transaction cleanly.
		if reqSessionID != "" {
			var row corestore.Session
			if err := tx.Table("sessions").Where("id = ?", reqSessionID).First(&row).Error; err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			} else {
				if authErr := authorizeSessionTarget(principal, row); authErr != nil {
					return authErr
				}
				if row.RevokedAt == nil {
					if err := tx.Table("sessions").
						Where("id = ? AND account_id = ? AND revoked_at IS NULL", row.ID, principal.AccountID).
						Update("revoked_at", now).Error; err != nil {
						return err
					}
				}
				addRevoked(row.ID, row.UserID)
			}
		}

		// 2. Validate and revoke explicit refresh_token; returning sentinel
		// error here also rolls back any update performed in step 1.
		if explicitRefresh != "" {
			refreshHash := authweb.HashRefreshToken(explicitRefresh)
			var row corestore.Session
			if err := tx.Table("sessions").Where("refresh_hash = ?", refreshHash).First(&row).Error; err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			} else {
				if authErr := authorizeSessionTarget(principal, row); authErr != nil {
					return authErr
				}
				if row.RevokedAt == nil {
					if err := tx.Table("sessions").
						Where("id = ? AND account_id = ? AND revoked_at IS NULL", row.ID, principal.AccountID).
						Update("revoked_at", now).Error; err != nil {
						return err
					}
				}
				addRevoked(row.ID, row.UserID)
			}
		} else if cookieRefresh != "" {
			// Ambient browser cookie from a multi-account session: revoke only
			// when it belongs to this caller; silently ignore stale cookies from
			// another tenant or user so principal.SessionID still revokes cleanly.
			refreshHash := authweb.HashRefreshToken(cookieRefresh)
			var row corestore.Session
			if err := tx.Table("sessions").Where("refresh_hash = ?", refreshHash).First(&row).Error; err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			} else if authorizeSessionTarget(principal, row) == nil {
				if row.RevokedAt == nil {
					if err := tx.Table("sessions").
						Where("id = ? AND account_id = ? AND revoked_at IS NULL", row.ID, principal.AccountID).
						Update("revoked_at", now).Error; err != nil {
						return err
					}
				}
				addRevoked(row.ID, row.UserID)
			}
		}

		// 3. Revoke all active sessions for this user in this account if requested.
		if allSessions {
			if strings.TrimSpace(principal.UserID) == "" {
				return errLogoutForbidden
			}
			var rows []corestore.Session
			if err := tx.Table("sessions").
				Where("user_id = ? AND account_id = ? AND revoked_at IS NULL", principal.UserID, principal.AccountID).
				Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) > 0 {
				if err := tx.Table("sessions").
					Where("user_id = ? AND account_id = ? AND revoked_at IS NULL", principal.UserID, principal.AccountID).
					Update("revoked_at", now).Error; err != nil {
					return err
				}
				for _, row := range rows {
					addRevoked(row.ID, row.UserID)
				}
			}
			return nil
		}

		// 4. Revoke the caller's own active session (by JWT sid) if present.
		if callerSID := strings.TrimSpace(principal.SessionID); callerSID != "" {
			var row corestore.Session
			if err := tx.Table("sessions").
				Where("id = ? AND account_id = ?", callerSID, principal.AccountID).
				First(&row).Error; err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			} else {
				if authErr := authorizeSessionTarget(principal, row); authErr != nil {
					return authErr
				}
				if row.RevokedAt == nil {
					if err := tx.Table("sessions").
						Where("id = ? AND account_id = ? AND revoked_at IS NULL", row.ID, principal.AccountID).
						Update("revoked_at", now).Error; err != nil {
						return err
					}
				}
				addRevoked(row.ID, row.UserID)
			}
		}

		return nil
	})
	if errors.Is(txErr, errLogoutCrossTenant) {
		return nil, true, false, nil
	}
	if errors.Is(txErr, errLogoutForbidden) {
		return nil, false, true, nil
	}
	if txErr != nil {
		return nil, false, false, txErr
	}
	return revoked, false, false, nil
}

func (h *Handler) publishSessionRevoked(ctx context.Context, accountID, sessionID, userID, reason string, at time.Time) error {
	env := gen.EventEnvelope{
		Type:      string(gen.EventTypeSessionRevoked),
		AccountID: accountID,
		Seq:       h.eventSeq.Add(1),
		At:        at.UTC(),
	}
	evt := gen.SessionRevokedEvent{
		SessionID: sessionID,
		UserID:    userID,
		Reason:    reason,
	}
	payload, err := gen.EncodeEventEnvelope(env, evt)
	if err != nil {
		return err
	}
	return h.bus.Publish(ctx, string(gen.EventTypeSessionRevoked), payload)
}

func (h *Handler) recordForbiddenAudit(ctx context.Context, principal enforcer.Principal) {
	if h == nil || h.auditor == nil {
		return
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     principal.Subject,
		Obj:       authzObjSelf,
		Act:       authzActWrite,
		Operation: "logout",
		Target:    authzObjSelf,
		Outcome:   auditDenyEvent,
		Reason:    "forbidden",
		Status:    http.StatusForbidden,
	})
}

func (h *Handler) sameTenantPrincipal(ctx context.Context, principal enforcer.Principal, targetRaw string) bool {
	target := strings.TrimSpace(targetRaw)
	if target == "" {
		return true
	}
	if len(target) >= len(enforcer.AccountDomainPrefix) &&
		strings.EqualFold(target[:len(enforcer.AccountDomainPrefix)], enforcer.AccountDomainPrefix) {
		target = strings.TrimSpace(target[len(enforcer.AccountDomainPrefix):])
		if target == "" {
			return false
		}
	}
	principalAcctID := strings.TrimSpace(principal.AccountID)
	if principalAcctID != "" && strings.EqualFold(target, principalAcctID) {
		return true
	}
	if slug := strings.TrimSpace(principal.AccountSlug); slug != "" && strings.EqualFold(target, slug) {
		return true
	}
	if h != nil && h.db != nil && principalAcctID != "" {
		var acct corestore.Account
		if err := h.db.WithContext(ctx).Table("accounts").
			Select("id, slug").
			Where("id = ?", principalAcctID).
			First(&acct).Error; err == nil {
			if slug := strings.TrimSpace(acct.Slug); slug != "" && strings.EqualFold(target, slug) {
				return true
			}
		}
	}
	return false
}
