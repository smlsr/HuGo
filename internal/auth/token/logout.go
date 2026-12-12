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

// Logout implements `POST /api/v1/auth/logout` (gen.ServerInterface).
//
// It enforces Casbin (`self`, `write`), rejects cross-tenant `X-Hugo-Account`
// headers or foreign-tenant session/refresh references with `404 not_found`
// and an email-free, target-name-free refusal audit row, revokes the caller's
// session row(s) in `sessions`, clears the `hugo_refresh` HttpOnly cookie, and
// publishes `session.revoked` on `ports.Bus`.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request, params gen.LogoutParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if !validateIdempotencyHeader(w, r, params.IdempotencyKey) {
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
		if !sameTenantPrincipal(principal, targetAcct) {
			enforcer.RejectCrossTenant(w, r, principal, authzObjSelf, authzActWrite, h.auditor, concreteEnf, h.logger)
			return
		}
	}

	// Enforce Casbin `(sub, acct:<account_id>, self, write)` — zero role checks in code.
	if authz != nil {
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
	}

	var req gen.LogoutRequest
	if !decodeJSONBody(w, r, &req, true) {
		return
	}

	reqSessionID := strings.TrimSpace(derefString(req.SessionId))
	reqRefresh := strings.TrimSpace(derefString(req.RefreshToken))
	if reqRefresh == "" {
		if c, err := r.Cookie(authweb.RefreshCookieName); err == nil {
			reqRefresh = strings.TrimSpace(c.Value)
		}
	}
	allSessions := req.AllSessions != nil && *req.AllSessions

	now := h.clock.Now().UTC()
	revokedIDs, crossTenant, forbiddenSameTenant, err := h.revokeSessions(ctx, principal, reqSessionID, reqRefresh, allSessions, now)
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

	if len(revokedIDs) == 0 && strings.TrimSpace(principal.SessionID) != "" {
		revokedIDs = append(revokedIDs, strings.TrimSpace(principal.SessionID))
	}

	if h.bus != nil {
		for _, sid := range revokedIDs {
			if pubErr := h.publishSessionRevoked(ctx, principal.AccountID, sid, principal.UserID, logoutReason, now); pubErr != nil {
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
	if len(revokedIDs) > 0 {
		respSID = revokedIDs[0]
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

func (h *Handler) revokeSessions(
	ctx context.Context,
	principal enforcer.Principal,
	reqSessionID string,
	reqRefresh string,
	allSessions bool,
	now time.Time,
) (revokedIDs []string, crossTenant bool, forbiddenSameTenant bool, err error) {
	if h == nil || h.db == nil {
		return nil, false, false, errors.New("auth/token: DB is required")
	}

	seen := make(map[string]struct{})
	addID := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		revokedIDs = append(revokedIDs, id)
	}

	txErr := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector != nil && strings.EqualFold(tx.Dialector.Name(), string(corestore.DialectPostgres)) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", principal.AccountID).Error; err != nil {
				return err
			}
		}

		// 1. Validate explicit session_id ownership before mutating anything.
		if reqSessionID != "" {
			var row corestore.Session
			if err := tx.Table("sessions").Where("id = ?", reqSessionID).First(&row).Error; err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			} else {
				if row.AccountID != principal.AccountID {
					crossTenant = true
					return nil
				}
				if principal.UserID != "" && row.UserID != principal.UserID {
					forbiddenSameTenant = true
					return nil
				}
				if row.RevokedAt == nil {
					if err := tx.Table("sessions").
						Where("id = ? AND account_id = ? AND revoked_at IS NULL", row.ID, principal.AccountID).
						Update("revoked_at", now).Error; err != nil {
						return err
					}
				}
				addID(row.ID)
			}
		}

		// 2. Validate explicit or cookie refresh_token ownership.
		if reqRefresh != "" {
			refreshHash := authweb.HashRefreshToken(reqRefresh)
			var row corestore.Session
			if err := tx.Table("sessions").Where("refresh_hash = ?", refreshHash).First(&row).Error; err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			} else {
				if row.AccountID != principal.AccountID {
					crossTenant = true
					return nil
				}
				if principal.UserID != "" && row.UserID != principal.UserID {
					forbiddenSameTenant = true
					return nil
				}
				if row.RevokedAt == nil {
					if err := tx.Table("sessions").
						Where("id = ? AND account_id = ? AND revoked_at IS NULL", row.ID, principal.AccountID).
						Update("revoked_at", now).Error; err != nil {
						return err
					}
				}
				addID(row.ID)
			}
		}

		// 3. Revoke all active sessions for this user in this account if requested.
		if allSessions && principal.UserID != "" {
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
					addID(row.ID)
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
				if row.RevokedAt == nil {
					if err := tx.Table("sessions").
						Where("id = ? AND account_id = ? AND revoked_at IS NULL", row.ID, principal.AccountID).
						Update("revoked_at", now).Error; err != nil {
						return err
					}
				}
				addID(row.ID)
			}
		}

		return nil
	})
	if txErr != nil {
		return nil, false, false, txErr
	}
	return revokedIDs, crossTenant, forbiddenSameTenant, nil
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

func sameTenantPrincipal(principal enforcer.Principal, targetRaw string) bool {
	target := strings.TrimSpace(targetRaw)
	if target == "" {
		return true
	}
	if strings.EqualFold(target, strings.TrimSpace(principal.AccountID)) {
		return true
	}
	if slug := strings.TrimSpace(principal.AccountSlug); slug != "" && strings.EqualFold(target, slug) {
		return true
	}
	return false
}
