package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
)

const authzObjPlatformPlan = "platform_plan"

func (h *Handler) onboardingDB() *gorm.DB {
	if h == nil {
		return nil
	}
	if h.coreStore != nil && h.coreStore.DB() != nil {
		return h.coreStore.DB()
	}
	return h.db
}

func (h *Handler) lookupPlanNameMap(ctx context.Context) map[string]string {
	out := map[string]string{
		corestore.BlockedPlanID: corestore.BlockedPlanName,
	}
	if h == nil {
		return out
	}
	if h.plans != nil {
		if rows, err := listAllPlans(ctx, h.plans); err == nil {
			for _, p := range rows {
				id := strings.ToLower(strings.TrimSpace(p.ID))
				if id == "" {
					continue
				}
				name := strings.TrimSpace(p.Name)
				if name == "" {
					name = titleCaseSlug(id)
				}
				out[id] = name
			}
			return out
		}
	}
	if db := h.onboardingDB(); db != nil && corestore.HasTable(db, "plans") {
		var rows []computers.Plan
		if err := db.WithContext(ctx).Table("plans").Find(&rows).Error; err == nil {
			for _, p := range rows {
				id := strings.ToLower(strings.TrimSpace(p.ID))
				if id == "" {
					continue
				}
				name := strings.TrimSpace(p.Name)
				if name == "" {
					name = titleCaseSlug(id)
				}
				out[id] = name
			}
		}
	}
	return out
}

func (h *Handler) validateActivePlanID(ctx context.Context, rawPlanID, pointer string) (string, string, *httpx.FieldError, error) {
	planID := strings.ToLower(strings.TrimSpace(rawPlanID))
	if planID == "" {
		return "", "", &httpx.FieldError{
			Field:   pointer,
			Message: "plan_id is required",
		}, nil
	}

	var (
		row   computers.Plan
		found bool
	)
	if h.plans != nil {
		p, err := h.plans.Get(ctx, planID)
		if err == nil {
			row = p
			found = true
		}
	}
	if !found {
		if db := h.onboardingDB(); db != nil && corestore.HasTable(db, "plans") {
			var p computers.Plan
			if err := db.WithContext(ctx).Table("plans").Where("id = ?", planID).Take(&p).Error; err == nil {
				row = p
				found = true
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return "", "", nil, err
			}
		}
	}
	if !found {
		return "", "", &httpx.FieldError{
			Field:   pointer,
			Message: fmt.Sprintf("plan %q does not exist", planID),
		}, nil
	}

	ent := decodeEntitlementsMap(row.Entitlements)
	if strings.EqualFold(strings.TrimSpace(entString(ent, "status", "active")), "archived") {
		return "", "", &httpx.FieldError{
			Field:   pointer,
			Message: fmt.Sprintf("plan %q is archived and cannot be assigned", planID),
		}, nil
	}
	name := strings.TrimSpace(row.Name)
	if name == "" {
		name = titleCaseSlug(planID)
	}
	return planID, name, nil, nil
}

func normalizeInviteEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > 320 || strings.ContainsAny(email, " \t\r\n<>") {
		return "", errors.New("email must be a valid email address")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || !strings.EqualFold(addr.Address, email) {
		return "", errors.New("email must be a valid email address")
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", errors.New("email must be a valid email address")
	}
	return email, nil
}

// GetPlatformOnboardingSettings implements GET /api/v1/platform/settings/onboarding (`platform_plan:read`).
func (h *Handler) GetPlatformOnboardingSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, authzObjPlatformPlan, authzActRead); !ok {
		return
	}

	db := h.onboardingDB()
	if db == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("onboarding store unavailable"))
		return
	}

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	row := corestore.PlatformOnboardingSettings{
		ID:                  corestore.OnboardingSettingsSingletonID,
		DefaultSignupPlanID: corestore.DefaultOnboardingPlanID,
		DefaultJITPlanID:    corestore.DefaultOnboardingPlanID,
		UpdatedBy:           "seed",
		UpdatedAt:           now,
		Version:             1,
	}
	if corestore.HasTable(db, "platform_onboarding_settings") {
		var loaded corestore.PlatformOnboardingSettings
		err := db.WithContext(ctx).Table("platform_onboarding_settings").
			Where("id = ?", corestore.OnboardingSettingsSingletonID).
			Take(&loaded).Error
		if err == nil {
			row = loaded
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load onboarding settings"))
			return
		}
	}

	planNames := h.lookupPlanNameMap(ctx)
	_ = httpx.WriteJSON(w, http.StatusOK, toPlatformOnboardingSettings(row, planNames, ""))
}

// PutPlatformOnboardingSettings implements PUT /api/v1/platform/settings/onboarding (`platform_plan:write`).
func (h *Handler) PutPlatformOnboardingSettings(w http.ResponseWriter, r *http.Request, _ gen.PutPlatformOnboardingSettingsParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, authzObjPlatformPlan, authzActWrite)
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		db := h.onboardingDB()
		if db == nil {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("onboarding store unavailable"))
			return
		}

		var req gen.PlatformOnboardingSettingsUpdateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		signupPlanID, _, fe, err := h.validateActivePlanID(ctx, req.DefaultSignupPlanId, "/default_signup_plan_id")
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to validate default_signup_plan_id"))
			return
		}
		if fe != nil {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
			return
		}

		jitPlanID, _, fe, err := h.validateActivePlanID(ctx, req.DefaultJitPlanId, "/default_jit_plan_id")
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to validate default_jit_plan_id"))
			return
		}
		if fe != nil {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
			return
		}

		reason := ""
		if req.Reason != nil {
			reason = strings.TrimSpace(*req.Reason)
			if len(reason) > 500 {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/reason", Message: "reason must be at most 500 characters",
				})
				return
			}
		}

		if err := corestore.EnsureOnboardingSchema(ctx, db); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to initialize onboarding schema"))
			return
		}

		now := h.clock.Now().UTC().Truncate(time.Microsecond)
		actor := strings.TrimSpace(principal.Subject)
		if actor == "" {
			actor = "platform-admin"
		}

		var saved corestore.PlatformOnboardingSettings
		txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var current corestore.PlatformOnboardingSettings
			findErr := tx.Table("platform_onboarding_settings").
				Where("id = ?", corestore.OnboardingSettingsSingletonID).
				Take(&current).Error
			nextVersion := int64(1)
			if findErr == nil {
				nextVersion = current.Version + 1
			} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}

			saved = corestore.PlatformOnboardingSettings{
				ID:                  corestore.OnboardingSettingsSingletonID,
				DefaultSignupPlanID: signupPlanID,
				DefaultJITPlanID:    jitPlanID,
				UpdatedBy:           actor,
				UpdatedAt:           now,
				Version:             nextVersion,
			}
			return tx.Table("platform_onboarding_settings").
				Clauses(clause.OnConflict{
					Columns: []clause.Column{{Name: "id"}},
					DoUpdates: clause.Assignments(map[string]any{
						"default_signup_plan_id": signupPlanID,
						"default_jit_plan_id":    jitPlanID,
						"updated_by":             actor,
						"updated_at":             now,
						"version":                nextVersion,
					}),
				}).
				Create(&saved).Error
		})
		if txErr != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to save onboarding settings"))
			return
		}

		auditReason := reason
		if auditReason == "" {
			auditReason = fmt.Sprintf("Updated onboarding default plans (signup=%s, jit=%s)", signupPlanID, jitPlanID)
		}
		auditID := h.recordPlatformInviteAudit(ctx, principal, "platform.onboarding_settings.updated", "platform_onboarding_settings", corestore.OnboardingSettingsSingletonID, "allow", auditReason, platformadmin.JSONMap{
			"default_signup_plan_id": signupPlanID,
			"default_jit_plan_id":    jitPlanID,
			"version":                saved.Version,
		})

		planNames := h.lookupPlanNameMap(ctx)
		_ = httpx.WriteJSON(w, http.StatusOK, toPlatformOnboardingSettings(saved, planNames, auditID))
	})
}

// ListPlatformUserInvites implements GET /api/v1/platform/invites (`platform_org:read`).
func (h *Handler) ListPlatformUserInvites(w http.ResponseWriter, r *http.Request, params gen.ListPlatformUserInvitesParams) {
	ctx := r.Context()
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActRead); !ok {
		return
	}
	db := h.onboardingDB()
	if db == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("invite store unavailable"))
		return
	}

	statusFilter := "all"
	if params.Status != nil && strings.TrimSpace(string(*params.Status)) != "" {
		statusFilter = strings.ToLower(strings.TrimSpace(string(*params.Status)))
	}
	search := ""
	if params.Q != nil {
		search = strings.ToLower(strings.TrimSpace(*params.Q))
	}

	items := make([]gen.PlatformUserInvite, 0)
	if corestore.HasTable(db, "user_invites") {
		var rows []corestore.UserInvite
		q := db.WithContext(ctx).Table("user_invites").Order("invited_at DESC, id DESC")
		if statusFilter != "all" {
			q = q.Where("LOWER(status) = ?", statusFilter)
		}
		if err := q.Find(&rows).Error; err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to list user invites"))
			return
		}
		planNames := h.lookupPlanNameMap(ctx)
		for _, inv := range rows {
			dn := ""
			if inv.DisplayName != nil {
				dn = strings.TrimSpace(*inv.DisplayName)
			}
			if search != "" &&
				!strings.Contains(strings.ToLower(inv.Email), search) &&
				!strings.Contains(strings.ToLower(dn), search) &&
				!strings.Contains(strings.ToLower(inv.PlanID), search) {
				continue
			}
			items = append(items, toPlatformUserInvite(inv, planNames, ""))
		}
	}

	_ = httpx.WriteJSON(w, http.StatusOK, gen.PlatformUserInviteList{
		Items: items,
		Total: len(items),
	})
}

// CreatePlatformUserInvite implements POST /api/v1/platform/invites (`platform_org:write`).
func (h *Handler) CreatePlatformUserInvite(w http.ResponseWriter, r *http.Request, _ gen.CreatePlatformUserInviteParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActWrite)
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		db := h.onboardingDB()
		if db == nil {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("invite store unavailable"))
			return
		}

		var req gen.PlatformUserInviteCreateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		email, emailErr := normalizeInviteEmail(string(req.Email))
		if emailErr != nil {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field: "/email", Message: emailErr.Error(),
			})
			return
		}

		planID, _, fe, planErr := h.validateActivePlanID(ctx, req.PlanId, "/plan_id")
		if planErr != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to validate plan_id"))
			return
		}
		if fe != nil {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
			return
		}

		var displayNamePtr *string
		if req.DisplayName != nil {
			dn := strings.TrimSpace(*req.DisplayName)
			if len(dn) > 128 {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/display_name", Message: "display_name must be at most 128 characters",
				})
				return
			}
			if dn != "" {
				displayNamePtr = &dn
			}
		}
		if displayNamePtr == nil {
			local, _, _ := strings.Cut(email, "@")
			if local == "" {
				local = email
			}
			displayNamePtr = &local
		}

		note := ""
		if req.Note != nil {
			note = strings.TrimSpace(*req.Note)
			if len(note) > 500 {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/note", Message: "note must be at most 500 characters",
				})
				return
			}
		}

		if err := corestore.EnsureOnboardingSchema(ctx, db); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to initialize invite schema"))
			return
		}

		now := h.clock.Now().UTC().Truncate(time.Microsecond)
		actor := strings.TrimSpace(principal.Subject)
		if actor == "" {
			actor = "platform-admin"
		}

		var (
			created     corestore.UserInvite
			conflictMsg string
		)
		txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var existingInvite corestore.UserInvite
			invErr := tx.Table("user_invites").Where("LOWER(email) = ?", email).Take(&existingInvite).Error
			switch {
			case invErr == nil:
				if strings.EqualFold(existingInvite.Status, corestore.InviteStatusPending) {
					conflictMsg = "a pending invite already exists for that email"
					return errInviteConflict
				}
				if strings.EqualFold(existingInvite.Status, corestore.InviteStatusClaimed) {
					conflictMsg = "a user with that email has already claimed an invite"
					return errInviteConflict
				}
				// Re-activate a previously revoked invite ONLY when the user has never
				// become an active/suspended/real-disabled account (no memberships,
				// password credentials, external identities, or prior claimed invite).
				var otherUserCount int64
				if err := tx.Table("users").
					Where("LOWER(email) = ? AND id <> ?", email, existingInvite.UserID).
					Count(&otherUserCount).Error; err != nil {
					return err
				}
				if otherUserCount > 0 {
					conflictMsg = "a user with that email already exists"
					return errInviteConflict
				}
				var existingUser struct {
					ID         string `gorm:"column:id"`
					Status     string `gorm:"column:status"`
					AuthType   string `gorm:"column:auth_type"`
					IDP        string `gorm:"column:idp"`
					IDPSubject string `gorm:"column:idp_subject"`
				}
				if err := tx.Table("users").
					Select("id, status, COALESCE(auth_type, '') AS auth_type, COALESCE(idp, '') AS idp, COALESCE(idp_subject, '') AS idp_subject").
					Where("id = ?", existingInvite.UserID).
					Take(&existingUser).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						conflictMsg = "existing invite references a missing user record"
						return errInviteConflict
					}
					return err
				}
				existingStatus := strings.ToLower(strings.TrimSpace(existingUser.Status))
				if existingStatus != corestore.UserStatusInvited {
					// A never-claimed revoked invite stub transitions invited -> disabled on revoke.
					// Fail closed against any active/suspended user, any enterprise SSO/SCIM user
					// (non-empty idp/idp_subject or non-stub auth_type), or any user with sessions,
					// memberships (checked RLS-safely across accounts on Postgres), password
					// credentials, or external identities.
					canReactivateRevokedStub := existingStatus == corestore.UserStatusDisabled &&
						strings.EqualFold(existingInvite.Status, corestore.InviteStatusRevoked) &&
						existingInvite.ClaimedAt == nil &&
						strings.EqualFold(strings.TrimSpace(existingUser.AuthType), "sso") &&
						strings.TrimSpace(existingUser.IDP) == "" &&
						strings.TrimSpace(existingUser.IDPSubject) == ""
					if canReactivateRevokedStub && corestore.HasTable(tx, "sessions") {
						var sCnt int64
						if err := tx.Table("sessions").Where("user_id = ?", existingInvite.UserID).Count(&sCnt).Error; err != nil {
							return err
						}
						if sCnt > 0 {
							canReactivateRevokedStub = false
						}
					}
					if canReactivateRevokedStub && corestore.HasTable(tx, "memberships") {
						if h.coreStore != nil && h.coreStore.Dialect() == corestore.DialectPostgres {
							hasMembership, err := func() (bool, error) {
								var prevAcct string
								_ = tx.Raw("SELECT COALESCE(current_setting('app.account_id', true), '')").Scan(&prevAcct).Error
								defer func() {
									_ = tx.Exec("SELECT set_config('app.account_id', ?, true)", prevAcct).Error
								}()
								var acctIDs []string
								if err := tx.Table("accounts").Pluck("id", &acctIDs).Error; err != nil {
									return false, err
								}
								for _, rawID := range acctIDs {
									aid := strings.TrimSpace(rawID)
									if aid == "" {
										continue
									}
									if err := h.setPostgresAccountRLS(tx, aid); err != nil {
										return false, err
									}
									var mCnt int64
									if err := tx.Table("memberships").Where("account_id = ? AND user_id = ?", aid, existingInvite.UserID).Count(&mCnt).Error; err != nil {
										return false, err
									}
									if mCnt > 0 {
										return true, nil
									}
								}
								return false, nil
							}()
							if err != nil {
								return err
							}
							if hasMembership {
								canReactivateRevokedStub = false
							}
						} else {
							var mCnt int64
							if err := tx.Table("memberships").Where("user_id = ?", existingInvite.UserID).Count(&mCnt).Error; err != nil {
								return err
							}
							if mCnt > 0 {
								canReactivateRevokedStub = false
							}
						}
					}
					if canReactivateRevokedStub && corestore.HasTable(tx, "user_password_credentials") {
						var pCnt int64
						if err := tx.Table("user_password_credentials").Where("user_id = ?", existingInvite.UserID).Count(&pCnt).Error; err != nil {
							return err
						}
						if pCnt > 0 {
							canReactivateRevokedStub = false
						}
					}
					if canReactivateRevokedStub && corestore.HasTable(tx, "identities") {
						var iCnt int64
						if err := tx.Table("identities").Where("user_id = ?", existingInvite.UserID).Count(&iCnt).Error; err != nil {
							return err
						}
						if iCnt > 0 {
							canReactivateRevokedStub = false
						}
					}
					if !canReactivateRevokedStub {
						conflictMsg = "a user with that email already exists and cannot be re-invited"
						return errInviteConflict
					}
				}
				res := tx.Table("users").
					Where("id = ? AND LOWER(status) IN ?", existingInvite.UserID, []string{corestore.UserStatusInvited, corestore.UserStatusDisabled}).
					Updates(map[string]any{
						"status":       corestore.UserStatusInvited,
						"display_name": *displayNamePtr,
					})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					conflictMsg = "a user with that email already exists and cannot be re-invited"
					return errInviteConflict
				}
				if err := tx.Table("user_invites").
					Where("id = ?", existingInvite.ID).
					Updates(map[string]any{
						"display_name": *displayNamePtr,
						"plan_id":      planID,
						"status":       corestore.InviteStatusPending,
						"note":         note,
						"invited_by":   actor,
						"invited_at":   now,
						"updated_at":   now,
						"revoked_at":   nil,
					}).Error; err != nil {
					return err
				}
				return tx.Table("user_invites").Where("id = ?", existingInvite.ID).Take(&created).Error
			case !errors.Is(invErr, gorm.ErrRecordNotFound):
				return invErr
			}

			var userCount int64
			if err := tx.Table("users").Where("LOWER(email) = ?", email).Count(&userCount).Error; err != nil {
				return err
			}
			if userCount > 0 {
				conflictMsg = "a user with that email already exists"
				return errInviteConflict
			}

			userID := corestore.NewULID()
			inviteID := corestore.NewULID()
			userRow := map[string]any{
				"id":           userID,
				"email":        email,
				"display_name": *displayNamePtr,
				"auth_type":    "sso",
				"status":       corestore.UserStatusInvited,
				"created_at":   now,
			}
			if corestore.HasColumn(tx, "users", "updated_at") {
				userRow["updated_at"] = now
			}
			if err := tx.Table("users").Create(userRow).Error; err != nil {
				return err
			}

			created = corestore.UserInvite{
				ID:          inviteID,
				UserID:      userID,
				Email:       email,
				DisplayName: displayNamePtr,
				PlanID:      planID,
				Status:      corestore.InviteStatusPending,
				Note:        note,
				InvitedBy:   actor,
				InvitedAt:   now,
				UpdatedAt:   now,
			}
			return tx.Table("user_invites").Create(&created).Error
		})
		if txErr != nil {
			if errors.Is(txErr, errInviteConflict) {
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New(conflictMsg))
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to create user invite"))
			return
		}

		auditID := h.recordPlatformInviteAudit(ctx, principal, "platform.user.invited", "user_invite", created.ID, "allow",
			fmt.Sprintf("Invited user %s on plan %s", created.UserID, created.PlanID),
			platformadmin.JSONMap{
				"invite_id": created.ID,
				"user_id":   created.UserID,
				"plan_id":   created.PlanID,
				"status":    created.Status,
			})

		planNames := h.lookupPlanNameMap(ctx)
		_ = httpx.WriteJSON(w, http.StatusCreated, toPlatformUserInvite(created, planNames, auditID))
	})
}

// UpdatePlatformUserInvite implements PATCH /api/v1/platform/invites/{inviteId} (`platform_org:write`).
func (h *Handler) UpdatePlatformUserInvite(w http.ResponseWriter, r *http.Request, inviteId string, _ gen.UpdatePlatformUserInviteParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActWrite)
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		db := h.onboardingDB()
		if db == nil {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("invite store unavailable"))
			return
		}

		var req gen.PlatformUserInviteUpdateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		targetID := strings.TrimSpace(inviteId)
		if targetID == "" || !corestore.HasTable(db, "user_invites") {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("invite not found"))
			return
		}

		var newPlanID string
		if req.PlanId != nil {
			pid, _, fe, planErr := h.validateActivePlanID(ctx, *req.PlanId, "/plan_id")
			if planErr != nil {
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to validate plan_id"))
				return
			}
			if fe != nil {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
				return
			}
			newPlanID = pid
		}

		var newDisplayName *string
		if req.DisplayName != nil {
			dn := strings.TrimSpace(*req.DisplayName)
			if len(dn) > 128 {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/display_name", Message: "display_name must be at most 128 characters",
				})
				return
			}
			newDisplayName = &dn
		}

		var newNote *string
		if req.Note != nil {
			n := strings.TrimSpace(*req.Note)
			if len(n) > 500 {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/note", Message: "note must be at most 500 characters",
				})
				return
			}
			newNote = &n
		}

		now := h.clock.Now().UTC().Truncate(time.Microsecond)
		resend := req.Resend != nil && *req.Resend
		var updated corestore.UserInvite
		txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var inv corestore.UserInvite
			if err := tx.Table("user_invites").Where("id = ?", targetID).Take(&inv).Error; err != nil {
				return err
			}
			if !strings.EqualFold(inv.Status, corestore.InviteStatusPending) {
				return errInviteConflict
			}

			updates := map[string]any{
				"updated_at": now,
			}
			if newPlanID != "" {
				updates["plan_id"] = newPlanID
			}
			if newDisplayName != nil {
				updates["display_name"] = *newDisplayName
				if err := tx.Table("users").
					Where("id = ?", inv.UserID).
					Update("display_name", *newDisplayName).Error; err != nil {
					return err
				}
			}
			if newNote != nil {
				updates["note"] = *newNote
			}
			if resend {
				updates["invited_at"] = now
			}
			if err := tx.Table("user_invites").Where("id = ?", inv.ID).Updates(updates).Error; err != nil {
				return err
			}
			return tx.Table("user_invites").Where("id = ?", inv.ID).Take(&updated).Error
		})
		if txErr != nil {
			switch {
			case errors.Is(txErr, gorm.ErrRecordNotFound):
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("invite not found"))
			case errors.Is(txErr, errInviteConflict):
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("only pending invites can be updated or resent"))
			default:
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to update invite"))
			}
			return
		}

		action := "platform.user.invite_updated"
		reason := fmt.Sprintf("Updated pending invite %s (plan=%s)", updated.ID, updated.PlanID)
		if resend {
			action = "platform.user.invite_resent"
			reason = fmt.Sprintf("Resent pending invite %s (plan=%s)", updated.ID, updated.PlanID)
		}
		auditID := h.recordPlatformInviteAudit(ctx, principal, action, "user_invite", updated.ID, "allow", reason, platformadmin.JSONMap{
			"invite_id": updated.ID,
			"user_id":   updated.UserID,
			"plan_id":   updated.PlanID,
			"resend":    resend,
		})

		planNames := h.lookupPlanNameMap(ctx)
		_ = httpx.WriteJSON(w, http.StatusOK, toPlatformUserInvite(updated, planNames, auditID))
	})
}

// RevokePlatformUserInvite implements DELETE /api/v1/platform/invites/{inviteId} (`platform_org:write`).
func (h *Handler) RevokePlatformUserInvite(w http.ResponseWriter, r *http.Request, inviteId string, _ gen.RevokePlatformUserInviteParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActWrite)
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		db := h.onboardingDB()
		if db == nil {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("invite store unavailable"))
			return
		}

		targetID := strings.TrimSpace(inviteId)
		if targetID == "" || !corestore.HasTable(db, "user_invites") {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("invite not found"))
			return
		}

		now := h.clock.Now().UTC().Truncate(time.Microsecond)
		var revoked corestore.UserInvite
		txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var inv corestore.UserInvite
			if err := tx.Table("user_invites").Where("id = ?", targetID).Take(&inv).Error; err != nil {
				return err
			}
			if strings.EqualFold(inv.Status, corestore.InviteStatusClaimed) {
				return errInviteConflict
			}
			if err := tx.Table("user_invites").
				Where("id = ?", inv.ID).
				Updates(map[string]any{
					"status":     corestore.InviteStatusRevoked,
					"revoked_at": now,
					"updated_at": now,
				}).Error; err != nil {
				return err
			}
			if err := tx.Table("users").
				Where("id = ? AND LOWER(status) = ?", inv.UserID, corestore.UserStatusInvited).
				Update("status", corestore.UserStatusDisabled).Error; err != nil {
				return err
			}
			return tx.Table("user_invites").Where("id = ?", inv.ID).Take(&revoked).Error
		})
		if txErr != nil {
			switch {
			case errors.Is(txErr, gorm.ErrRecordNotFound):
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("invite not found"))
			case errors.Is(txErr, errInviteConflict):
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("claimed invites cannot be revoked; manage the active user instead"))
			default:
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to revoke invite"))
			}
			return
		}

		auditID := h.recordPlatformInviteAudit(ctx, principal, "platform.user.invite_revoked", "user_invite", revoked.ID, "allow",
			fmt.Sprintf("Revoked invite %s", revoked.ID),
			platformadmin.JSONMap{
				"invite_id": revoked.ID,
				"user_id":   revoked.UserID,
				"plan_id":   revoked.PlanID,
			})

		planNames := h.lookupPlanNameMap(ctx)
		_ = httpx.WriteJSON(w, http.StatusOK, toPlatformUserInvite(revoked, planNames, auditID))
	})
}

var errInviteConflict = errors.New("platform: invite conflict")

func (h *Handler) recordPlatformInviteAudit(
	ctx context.Context,
	principal authzenforcer.Principal,
	action, resourceType, resourceID, outcome, reason string,
	metadata platformadmin.JSONMap,
) string {
	actor := strings.TrimSpace(principal.Email)
	if actor == "" {
		actor = strings.TrimSpace(principal.Subject)
	}
	if actor == "" {
		actor = "platform-admin"
	}
	if metadata == nil {
		metadata = platformadmin.JSONMap{}
	}
	if traceID := strings.TrimSpace(httpx.TraceIDFromContext(ctx)); traceID != "" {
		metadata["request_id"] = traceID
	}
	if h == nil || h.platformAdminStore == nil {
		return ""
	}
	ev, err := h.platformAdminStore.Audit().Append(ctx, platformadmin.PlatformAdminAudit{
		At:           h.clock.Now().UTC(),
		Actor:        actor,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Outcome:      outcome,
		Reason:       reason,
		Metadata:     metadata,
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(ev.ID)
}

func toPlatformOnboardingSettings(row corestore.PlatformOnboardingSettings, planNames map[string]string, auditID string) gen.PlatformOnboardingSettings {
	signupID := strings.ToLower(strings.TrimSpace(row.DefaultSignupPlanID))
	if signupID == "" {
		signupID = corestore.DefaultOnboardingPlanID
	}
	jitID := strings.ToLower(strings.TrimSpace(row.DefaultJITPlanID))
	if jitID == "" {
		jitID = corestore.DefaultOnboardingPlanID
	}
	out := gen.PlatformOnboardingSettings{
		DefaultSignupPlanId: signupID,
		DefaultJitPlanId:    jitID,
		UpdatedBy:           strings.TrimSpace(row.UpdatedBy),
		UpdatedAt:           row.UpdatedAt.UTC(),
		Version:             row.Version,
	}
	if name, ok := planNames[signupID]; ok && name != "" {
		n := name
		out.DefaultSignupPlanName = &n
	}
	if name, ok := planNames[jitID]; ok && name != "" {
		n := name
		out.DefaultJitPlanName = &n
	}
	if strings.TrimSpace(auditID) != "" {
		a := strings.TrimSpace(auditID)
		out.AuditId = &a
	}
	return out
}

func toPlatformUserInvite(inv corestore.UserInvite, planNames map[string]string, auditID string) gen.PlatformUserInvite {
	out := gen.PlatformUserInvite{
		Id:        strings.TrimSpace(inv.ID),
		UserId:    strings.TrimSpace(inv.UserID),
		Email:     openapi_types.Email(strings.ToLower(strings.TrimSpace(inv.Email))),
		PlanId:    strings.ToLower(strings.TrimSpace(inv.PlanID)),
		Status:    gen.PlatformUserInviteStatus(strings.ToLower(strings.TrimSpace(inv.Status))),
		InvitedBy: strings.TrimSpace(inv.InvitedBy),
		InvitedAt: inv.InvitedAt.UTC(),
		UpdatedAt: inv.UpdatedAt.UTC(),
		ClaimedAt: inv.ClaimedAt,
		RevokedAt: inv.RevokedAt,
	}
	if inv.DisplayName != nil && strings.TrimSpace(*inv.DisplayName) != "" {
		dn := strings.TrimSpace(*inv.DisplayName)
		out.DisplayName = &dn
	}
	if name, ok := planNames[out.PlanId]; ok && name != "" {
		n := name
		out.PlanName = &n
	}
	if strings.TrimSpace(inv.Note) != "" {
		n := strings.TrimSpace(inv.Note)
		out.Note = &n
	}
	if strings.TrimSpace(auditID) != "" {
		a := strings.TrimSpace(auditID)
		out.AuditId = &a
	}
	return out
}
