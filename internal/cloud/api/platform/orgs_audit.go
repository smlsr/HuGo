package platform

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	authzObjPlatformOrg   = "platform_org"
	authzObjPlatformAudit = "platform_audit"
	authzActRead          = "read"
	authzActWrite         = "write"
	authzActAdmin         = "admin"
)

var (
	platformOrgSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}[a-z0-9]$`)
	validTenantRoles  = map[string]bool{
		"owner":    true,
		"admin":    true,
		"member":   true,
		"viewer":   true,
		"approver": true,
	}
	tenantCasbinRoles = []string{
		"role:owner",
		"role:admin",
		"role:member",
		"role:viewer",
		"role:approver",
	}
)

// PolicyReloader reloads and broadcasts Casbin policy updates after membership/grant changes.
type PolicyReloader interface {
	ReloadPolicy(ctx context.Context) error
	NotifyChange(ctx context.Context) error
}

// ListPlatformOrgs implements GET /api/v1/platform/orgs (`platform_org:read`).
func (h *Handler) ListPlatformOrgs(w http.ResponseWriter, r *http.Request, params gen.ListPlatformOrgsParams) {
	ctx := r.Context()
	if _, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActRead); !ok {
		return
	}
	if h.coreStore == nil || h.coreStore.DB() == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("core store unavailable"))
		return
	}

	kindFilter := "all"
	if params.Kind != nil && strings.TrimSpace(string(*params.Kind)) != "" {
		kindFilter = strings.ToLower(strings.TrimSpace(string(*params.Kind)))
	}
	search := ""
	if params.Q != nil {
		search = strings.ToLower(strings.TrimSpace(*params.Q))
	}

	orgs, err := h.loadPlatformOrgs(ctx, kindFilter, search)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to list organizations"))
		return
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.PlatformOrgList{
		Items: orgs,
		Total: len(orgs),
	})
}

// CreatePlatformOrg implements POST /api/v1/platform/orgs (`platform_org:write`).
func (h *Handler) CreatePlatformOrg(w http.ResponseWriter, r *http.Request, _ gen.CreatePlatformOrgParams) {
	principal, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActWrite)
	if !ok {
		return
	}
	if h.coreStore == nil || h.coreStore.DB() == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("core store unavailable"))
		return
	}
	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		var req gen.PlatformOrgCreateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		name := strings.TrimSpace(req.Name)
		if name == "" || len(name) > 128 {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field: "/name", Message: "name must be 1 to 128 characters",
			})
			return
		}
		slug := strings.ToLower(strings.TrimSpace(req.Slug))
		if !platformOrgSlugRe.MatchString(slug) {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field: "/slug", Message: "slug must be 2 to 64 lowercase alphanumeric or hyphen characters",
			})
			return
		}
		planID := "pro"
		if req.PlanId != nil && strings.TrimSpace(*req.PlanId) != "" {
			planID = strings.ToLower(strings.TrimSpace(*req.PlanId))
		}
		kind := corestore.AccountKindOrg
		if req.Kind != nil && strings.TrimSpace(string(*req.Kind)) != "" {
			norm, valid := corestore.NormalizeAccountKind(string(*req.Kind))
			if !valid {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/kind", Message: "kind must be org or personal",
				})
				return
			}
			kind = norm
		}

		// Check slug conflict.
		var existing int64
		if err := h.coreStore.DB().WithContext(ctx).Table("accounts").Where("LOWER(slug) = ?", slug).Count(&existing).Error; err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to check slug uniqueness"))
			return
		}
		if existing > 0 {
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("an organization with that slug already exists"))
			return
		}

		now := h.clock.Now().UTC().Truncate(time.Microsecond)
		acctID := corestore.NewULID()
		acct := corestore.Account{
			ID:        acctID,
			Name:      name,
			Slug:      slug,
			PlanID:    planID,
			CreatedAt: now,
		}

		var ownerUserID string
		if req.OwnerUserId != nil && strings.TrimSpace(*req.OwnerUserId) != "" {
			ownerUserID = strings.TrimSpace(*req.OwnerUserId)
		} else if req.OwnerEmail != nil && strings.TrimSpace(string(*req.OwnerEmail)) != "" {
			email := strings.ToLower(strings.TrimSpace(string(*req.OwnerEmail)))
			var u corestore.User
			if err := h.coreStore.DB().WithContext(ctx).Table("users").Where("LOWER(email) = ?", email).Take(&u).Error; err == nil {
				ownerUserID = strings.TrimSpace(u.ID)
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to look up owner"))
				return
			}
		}

		err := h.coreStore.InTx(ports.WithAccount(ctx, acctID), func(txCtx context.Context) error {
			if err := h.coreStore.Accounts().Put(txCtx, acct); err != nil {
				return err
			}
			if err := h.coreStore.SetAccountKind(txCtx, acctID, kind); err != nil {
				return err
			}
			if ownerUserID != "" {
				if err := h.assignUserGrantTx(txCtx, acctID, ownerUserID, "owner", principal.Subject, now); err != nil {
					return err
				}
			}
			if req.CloudInferenceEnabled != nil || req.AllowPersonalByok != nil {
				if err := h.upsertOrgInferenceGovernanceTx(txCtx, acctID, req.CloudInferenceEnabled, req.AllowPersonalByok, principal.Subject); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, ports.ErrConflict) {
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to create organization"))
			return
		}

		if ownerUserID != "" {
			h.reloadCasbin(ctx)
		}

		auditMeta := platformadmin.JSONMap{"name": name, "slug": slug, "kind": kind, "plan_id": planID}
		if req.CloudInferenceEnabled != nil {
			auditMeta["cloud_inference_enabled"] = *req.CloudInferenceEnabled
		}
		if req.AllowPersonalByok != nil {
			auditMeta["allow_personal_byok"] = *req.AllowPersonalByok
		}
		h.recordPlatformOrgAudit(ctx, principal, "platform.org.created", "account", acctID, "allow",
			fmt.Sprintf("Created %s %s (%s)", kind, name, slug), auditMeta)

		item, err := h.loadSinglePlatformOrg(ctx, acctID)
		if err != nil {
			defaultTrue := true
			cloudInf := defaultTrue
			if req.CloudInferenceEnabled != nil {
				cloudInf = *req.CloudInferenceEnabled
			}
			allowPersonal := defaultTrue
			if req.AllowPersonalByok != nil {
				allowPersonal = *req.AllowPersonalByok
			}
			item = gen.PlatformOrg{
				Id:                    acctID,
				Name:                  name,
				Slug:                  slug,
				Kind:                  gen.PlatformOrgKind(kind),
				PlanId:                planID,
				CloudInferenceEnabled: &cloudInf,
				AllowPersonalByok:     &allowPersonal,
				CreatedAt:             now,
			}
		}

		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusCreated, item)
	})
}

// UpdatePlatformOrg implements PATCH /api/v1/platform/orgs/{accountId} (`platform_org:write`).
func (h *Handler) UpdatePlatformOrg(w http.ResponseWriter, r *http.Request, accountId string, _ gen.UpdatePlatformOrgParams) {
	principal, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActWrite)
	if !ok {
		return
	}
	if h.coreStore == nil || h.coreStore.DB() == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("core store unavailable"))
		return
	}
	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		acctID := strings.TrimSpace(accountId)
		acct, err := h.coreStore.Accounts().Get(ctx, acctID)
		if errors.Is(err, ports.ErrNotFound) && acctID != "" {
			acct, err = h.coreStore.Accounts().GetBySlug(ctx, strings.ToLower(acctID))
		}
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("organization not found"))
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load organization"))
			return
		}

		var req gen.PlatformOrgUpdateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		if req.Name != nil {
			name := strings.TrimSpace(*req.Name)
			if name == "" || len(name) > 128 {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/name", Message: "name must be 1 to 128 characters",
				})
				return
			}
			acct.Name = name
		}
		if req.Slug != nil {
			slug := strings.ToLower(strings.TrimSpace(*req.Slug))
			if !platformOrgSlugRe.MatchString(slug) {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/slug", Message: "slug must be 2 to 64 lowercase alphanumeric or hyphen characters",
				})
				return
			}
			if slug != strings.ToLower(acct.Slug) {
				var conflict int64
				if err := h.coreStore.DB().WithContext(ctx).Table("accounts").
					Where("LOWER(slug) = ? AND id <> ?", slug, acct.ID).Count(&conflict).Error; err != nil {
					httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to check slug uniqueness"))
					return
				}
				if conflict > 0 {
					httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("slug is already in use"))
					return
				}
			}
			acct.Slug = slug
		}
		if req.PlanId != nil && strings.TrimSpace(*req.PlanId) != "" {
			acct.PlanID = strings.ToLower(strings.TrimSpace(*req.PlanId))
		}

		newKind := ""
		if req.Kind != nil && strings.TrimSpace(string(*req.Kind)) != "" {
			norm, valid := corestore.NormalizeAccountKind(string(*req.Kind))
			if !valid {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/kind", Message: "kind must be org or personal",
				})
				return
			}
			newKind = norm
		}

		err = h.coreStore.InTx(ctx, func(txCtx context.Context) error {
			if err := h.coreStore.Accounts().Put(txCtx, acct); err != nil {
				return err
			}
			if newKind != "" {
				if err := h.coreStore.SetAccountKind(txCtx, acct.ID, newKind); err != nil {
					return err
				}
			}
			if req.CloudInferenceEnabled != nil || req.AllowPersonalByok != nil {
				if err := h.upsertOrgInferenceGovernanceTx(txCtx, acct.ID, req.CloudInferenceEnabled, req.AllowPersonalByok, principal.Subject); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, ports.ErrConflict) {
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to update organization"))
			return
		}

		auditMeta := platformadmin.JSONMap{"name": acct.Name, "slug": acct.Slug, "plan_id": acct.PlanID, "kind": newKind}
		if req.CloudInferenceEnabled != nil {
			auditMeta["cloud_inference_enabled"] = *req.CloudInferenceEnabled
		}
		if req.AllowPersonalByok != nil {
			auditMeta["allow_personal_byok"] = *req.AllowPersonalByok
		}
		h.recordPlatformOrgAudit(ctx, principal, "platform.org.updated", "account", acct.ID, "allow",
			fmt.Sprintf("Updated organization %s (%s)", acct.Name, acct.Slug), auditMeta)

		item, err := h.loadSinglePlatformOrg(ctx, acct.ID)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load updated organization"))
			return
		}

		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, item)
	})
}

// ListPlatformUsers implements GET /api/v1/platform/users (`platform_org:read`).
func (h *Handler) ListPlatformUsers(w http.ResponseWriter, r *http.Request, params gen.ListPlatformUsersParams) {
	ctx := r.Context()
	if _, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActRead); !ok {
		return
	}
	if h.coreStore == nil || h.coreStore.DB() == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("core store unavailable"))
		return
	}

	mtFilter := "all"
	if params.MembershipType != nil && strings.TrimSpace(string(*params.MembershipType)) != "" {
		mtFilter = strings.ToLower(strings.TrimSpace(string(*params.MembershipType)))
	}
	if params.TenancyType != nil && strings.TrimSpace(string(*params.TenancyType)) != "" {
		mtFilter = strings.ToLower(strings.TrimSpace(string(*params.TenancyType)))
	}
	orgFilter := ""
	if params.OrgId != nil {
		orgFilter = strings.ToLower(strings.TrimSpace(*params.OrgId))
	}
	search := ""
	if params.Q != nil {
		search = strings.ToLower(strings.TrimSpace(*params.Q))
	}
	statusFilter := "all"
	if params.Status != nil && strings.TrimSpace(string(*params.Status)) != "" {
		statusFilter = strings.ToLower(strings.TrimSpace(string(*params.Status)))
	}

	users, err := h.loadPlatformUsers(ctx, mtFilter, orgFilter, search, statusFilter)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to list platform users"))
		return
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, gen.PlatformUserList{
		Items: users,
		Total: len(users),
	})
}

// CreatePlatformUser implements POST /api/v1/platform/users (`platform_org:write`).
func (h *Handler) CreatePlatformUser(w http.ResponseWriter, r *http.Request, _ gen.CreatePlatformUserParams) {
	principal, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActWrite)
	if !ok {
		return
	}
	if h.coreStore == nil || h.coreStore.DB() == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("core store unavailable"))
		return
	}
	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		var req gen.PlatformUserCreateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		email := strings.ToLower(strings.TrimSpace(string(req.Email)))
		if email == "" || len(email) > 254 || !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n") {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field: "/email", Message: "email must be a valid email address",
			})
			return
		}
		displayName := strings.TrimSpace(req.DisplayName)
		if displayName == "" || len(displayName) > 128 {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field: "/display_name", Message: "display_name must be 1 to 128 characters",
			})
			return
		}

		status := "active"

		mt := corestore.MembershipTypeIndividual
		if req.MembershipType != nil && strings.TrimSpace(string(*req.MembershipType)) != "" {
			mt = strings.ToLower(strings.TrimSpace(string(*req.MembershipType)))
			if mt != corestore.MembershipTypeIndividual && mt != corestore.MembershipTypeMember {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/membership_type", Message: "membership_type must be individual or member",
				})
				return
			}
		}

		var existing int64
		if err := h.coreStore.DB().WithContext(ctx).Table("users").Where("LOWER(email) = ?", email).Count(&existing).Error; err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to check email uniqueness"))
			return
		}
		if existing > 0 {
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("a user with that email already exists"))
			return
		}

		var targetOrg corestore.Account
		targetRole := "member"
		if mt == corestore.MembershipTypeMember {
			if req.AccountId == nil || strings.TrimSpace(*req.AccountId) == "" {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/account_id", Message: "account_id is required when membership_type is member",
				})
				return
			}
			targetAcctID := strings.TrimSpace(*req.AccountId)
			acct, err := h.coreStore.Accounts().Get(ctx, targetAcctID)
			if errors.Is(err, ports.ErrNotFound) && targetAcctID != "" {
				acct, err = h.coreStore.Accounts().GetBySlug(ctx, strings.ToLower(targetAcctID))
			}
			if err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("target organization not found"))
					return
				}
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load target organization"))
				return
			}
			targetKind, _ := h.coreStore.GetAccountKind(ctx, acct.ID)
			if targetKind != corestore.AccountKindOrg {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/account_id", Message: "target account must be an organization (kind=org)",
				})
				return
			}
			targetOrg = acct
			if requestedGrantRole := req.Role; requestedGrantRole != nil && strings.TrimSpace(string(*requestedGrantRole)) != "" {
				targetRole = strings.ToLower(strings.TrimSpace(string(*requestedGrantRole)))
			}
			if !validTenantRoles[targetRole] || !authzload.IsValidRole(targetRole) {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/role", Message: "role must be one of owner, admin, member, viewer, approver",
				})
				return
			}
		}

		personalPlanID := ""
		if mt == corestore.MembershipTypeIndividual {
			if req.PlanId != nil && strings.TrimSpace(*req.PlanId) != "" {
				pid, _, fe, pErr := h.validateActivePlanID(ctx, *req.PlanId, "/plan_id")
				if pErr != nil {
					httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to validate plan_id"))
					return
				}
				if fe != nil {
					httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
					return
				}
				personalPlanID = pid
			} else {
				personalPlanID = corestore.ResolveDefaultSignupPlanIDTx(h.coreStore.DB().WithContext(ctx))
			}
		}

		now := h.clock.Now().UTC().Truncate(time.Microsecond)
		userID := corestore.NewULID()
		dnCopy := displayName
		newUser := corestore.User{
			ID:          userID,
			Email:       email,
			DisplayName: &dnCopy,
			AuthType:    "sso",
			Status:      status,
			CreatedAt:   now,
		}

		err := h.coreStore.InTx(ctx, func(txCtx context.Context) error {
			if err := h.coreStore.Users().Put(txCtx, newUser); err != nil {
				return err
			}
			if mt == corestore.MembershipTypeMember {
				return h.assignUserGrantTx(txCtx, targetOrg.ID, userID, targetRole, principal.Subject, now)
			}
			personalID := corestore.NewULID()
			if err := h.coreStore.Accounts().Put(txCtx, corestore.Account{
				ID:        personalID,
				Name:      displayName + " Personal",
				Slug:      sanitizePersonalSlug(email, personalID),
				PlanID:    personalPlanID,
				CreatedAt: now,
			}); err != nil {
				return err
			}
			if err := h.coreStore.SetAccountKind(txCtx, personalID, corestore.AccountKindPersonal); err != nil {
				return err
			}
			return h.assignUserGrantTx(txCtx, personalID, userID, "owner", principal.Subject, now)
		})
		if err != nil {
			if errors.Is(err, ports.ErrConflict) {
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to create user"))
			return
		}

		h.reloadCasbin(ctx)
		auditMeta := platformadmin.JSONMap{
			"user_id":         userID,
			"membership_type": mt,
			"status":          status,
		}
		if mt == corestore.MembershipTypeMember {
			auditMeta["account_id"] = targetOrg.ID
			auditMeta["org_slug"] = targetOrg.Slug
			auditMeta["role"] = targetRole
		}
		h.recordPlatformOrgAudit(ctx, principal, "platform.user.created", "user", userID, "allow",
			fmt.Sprintf("Created platform user %s (%s)", userID, mt), auditMeta)

		created, err := h.loadSinglePlatformUser(ctx, userID)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load created user"))
			return
		}

		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusCreated, created)
	})
}

// UpdatePlatformUser implements PATCH /api/v1/platform/users/{userId} (`platform_org:write`).
func (h *Handler) UpdatePlatformUser(w http.ResponseWriter, r *http.Request, userId string, _ gen.UpdatePlatformUserParams) {
	principal, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActWrite)
	if !ok {
		return
	}
	if h.coreStore == nil || h.coreStore.DB() == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("core store unavailable"))
		return
	}
	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		uid := strings.TrimSpace(userId)
		user, err := h.coreStore.Users().Get(ctx, uid)
		if errors.Is(err, ports.ErrNotFound) && strings.Contains(uid, "@") {
			user, err = h.coreStore.Users().GetByEmail(ctx, strings.ToLower(uid))
		}
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("user not found"))
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load user"))
			return
		}

		var req gen.PlatformUserUpdateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		if req.DisplayName != nil {
			dn := strings.TrimSpace(*req.DisplayName)
			if dn == "" || len(dn) > 128 {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/display_name", Message: "display_name must be 1 to 128 characters",
				})
				return
			}
			user.DisplayName = &dn
		}
		if req.Status != nil && strings.TrimSpace(string(*req.Status)) != "" {
			st := strings.ToLower(strings.TrimSpace(string(*req.Status)))
			if st != "active" && st != "invited" && st != "blocked" && st != "suspended" && st != "disabled" {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
					Field: "/status", Message: "status must be active, invited, blocked, suspended, or disabled",
				})
				return
			}
			user.Status = st
		}

		var requestedPlanID string
		if req.PlanId != nil && strings.TrimSpace(*req.PlanId) != "" {
			pid, _, fe, pErr := h.validateActivePlanID(ctx, *req.PlanId, "/plan_id")
			if pErr != nil {
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to validate plan_id"))
				return
			}
			if fe != nil {
				httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
				return
			}
			requestedPlanID = pid
			// When restoring a user previously in "blocked", "suspended", or "disabled"
			// status onto a non-blocked plan (without an explicit status override),
			// return user.Status to "active". Never auto-unlock an "invited" user.
			if req.Status == nil && !corestore.IsBlockedPlanID(requestedPlanID) {
				curStatus := strings.ToLower(strings.TrimSpace(user.Status))
				if curStatus == corestore.UserStatusBlocked || curStatus == corestore.UserStatusSuspended || curStatus == corestore.UserStatusDisabled {
					user.Status = corestore.UserStatusActive
				}
			}
		}

		now := h.clock.Now().UTC().Truncate(time.Microsecond)
		var targetPlanAccountID string
		var provisionedPersonal bool
		var updatedInvitePlan bool
		if requestedPlanID != "" && strings.EqualFold(user.Status, corestore.UserStatusInvited) {
			updatedInvitePlan = true
		}

		if err := h.coreStore.InTx(ctx, func(txCtx context.Context) error {
			if err := h.coreStore.Users().Put(txCtx, user); err != nil {
				return err
			}
			txDB := h.coreStore.TxDB(txCtx)
			if updatedInvitePlan && corestore.HasTable(txDB, "user_invites") {
				if err := txDB.Table("user_invites").
					Where("user_id = ? AND status = ?", user.ID, corestore.InviteStatusPending).
					Updates(map[string]any{
						"plan_id":    requestedPlanID,
						"updated_at": now,
					}).Error; err != nil {
					return err
				}
			}
			if requestedPlanID != "" && !updatedInvitePlan {
				personalID, findErr := h.findUserPersonalAccountIDTx(txCtx, user.ID)
				if findErr != nil {
					return findErr
				}
				if personalID == "" {
					// Auto-provision a personal workspace for org-only users so placing them
					// on the `blocked` plan or assigning a personal plan works deterministically
					// without returning 409 Conflict or mutating shared organization plans.
					personalID = corestore.NewULID()
					baseSlug := sanitizePersonalSlug(user.Email, personalID)
					personalName := user.Email
					if user.DisplayName != nil && strings.TrimSpace(*user.DisplayName) != "" {
						personalName = strings.TrimSpace(*user.DisplayName) + " Personal"
					}
					if err := h.coreStore.Accounts().Put(txCtx, corestore.Account{
						ID:        personalID,
						Name:      personalName,
						Slug:      baseSlug,
						PlanID:    requestedPlanID,
						CreatedAt: now,
					}); err != nil {
						return err
					}
					if err := h.coreStore.SetAccountKind(txCtx, personalID, corestore.AccountKindPersonal); err != nil {
						return err
					}
					if err := h.assignUserGrantTx(txCtx, personalID, user.ID, "owner", principal.Subject, now); err != nil {
						return err
					}
					provisionedPersonal = true
				} else {
					if err := txDB.Table("accounts").
						Where("id = ?", personalID).
						Update("plan_id", requestedPlanID).Error; err != nil {
						return err
					}
				}
				targetPlanAccountID = personalID
			}
			return nil
		}); err != nil {
			if errors.Is(err, ports.ErrConflict) {
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to update user"))
			return
		}
		if provisionedPersonal {
			h.reloadCasbin(ctx)
		}

		auditMeta := platformadmin.JSONMap{"user_id": user.ID, "status": user.Status}
		if requestedPlanID != "" {
			auditMeta["plan_id"] = requestedPlanID
			if targetPlanAccountID != "" {
				auditMeta["account_id"] = targetPlanAccountID
			}
		}
		h.recordPlatformOrgAudit(ctx, principal, "platform.user.updated", "user", user.ID, "allow",
			fmt.Sprintf("Updated platform user %s", user.ID), auditMeta)

		updated, err := h.loadSinglePlatformUser(ctx, user.ID)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load updated user"))
			return
		}

		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")
		_ = httpx.WriteJSON(w, http.StatusOK, updated)
	})
}

// AssignPlatformUserMembership implements PUT /api/v1/platform/users/{userId}/membership (`platform_org:admin`).
// Assigns/moves a user into a Team/Org (`membership_type: member`) with a role, or
// reverts them to a standalone `individual` personal workspace while enforcing
// last-owner protection (`409 Conflict`) and syncing Casbin `g` policy.
func (h *Handler) AssignPlatformUserMembership(w http.ResponseWriter, r *http.Request, userId string, _ gen.AssignPlatformUserMembershipParams) {
	ctx := r.Context()
	principal, ok := h.authorizeProtected(w, r, authzObjPlatformOrg, authzActAdmin)
	if !ok {
		return
	}
	if h.coreStore == nil || h.coreStore.DB() == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("core store unavailable"))
		return
	}

	uid := strings.TrimSpace(userId)
	user, err := h.coreStore.Users().Get(ctx, uid)
	if errors.Is(err, ports.ErrNotFound) && strings.Contains(uid, "@") {
		user, err = h.coreStore.Users().GetByEmail(ctx, strings.ToLower(uid))
	}
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("user not found"))
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load user"))
		return
	}

	var req gen.PlatformUserMembershipAssignRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	mt := strings.ToLower(strings.TrimSpace(string(req.MembershipType)))
	if mt != corestore.MembershipTypeIndividual && mt != corestore.MembershipTypeMember {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field: "/membership_type", Message: "membership_type must be individual or member",
		})
		return
	}

	now := h.clock.Now().UTC().Truncate(time.Microsecond)

	if mt == corestore.MembershipTypeMember {
		if req.AccountId == nil || strings.TrimSpace(*req.AccountId) == "" {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field: "/account_id", Message: "account_id is required when membership_type is member",
			})
			return
		}
		targetAcctID := strings.TrimSpace(*req.AccountId)
		targetAcct, err := h.coreStore.Accounts().Get(ctx, targetAcctID)
		if errors.Is(err, ports.ErrNotFound) && targetAcctID != "" {
			targetAcct, err = h.coreStore.Accounts().GetBySlug(ctx, strings.ToLower(targetAcctID))
		}
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("target organization not found"))
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load target organization"))
			return
		}
		targetKind, _ := h.coreStore.GetAccountKind(ctx, targetAcct.ID)
		if targetKind != corestore.AccountKindOrg {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field: "/account_id", Message: "target account must be an organization (kind=org)",
			})
			return
		}

		targetGrantRole := "member"
		if requestedRolePtr := req.Role; requestedRolePtr != nil && strings.TrimSpace(string(*requestedRolePtr)) != "" {
			targetGrantRole = strings.ToLower(strings.TrimSpace(string(*requestedRolePtr)))
		}
		if !validTenantRoles[targetGrantRole] || !authzload.IsValidRole(targetGrantRole) {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field: "/role", Message: "role must be one of owner, admin, member, viewer, approver",
			})
			return
		}

		var errLastOwner = errors.New("cannot demote the last owner of an organization")
		err = h.coreStore.InTx(ports.WithAccount(ctx, targetAcct.ID), func(txCtx context.Context) error {
			// Guard against demoting the sole owner of targetAcct.
			if targetGrantRole != "owner" {
				if isLast, chkErr := h.isSoleOrgOwnerTx(txCtx, targetAcct.ID, user.ID); chkErr != nil {
					return chkErr
				} else if isLast {
					return errLastOwner
				}
			}
			return h.assignUserGrantTx(txCtx, targetAcct.ID, user.ID, targetGrantRole, principal.Subject, now)
		})
		if err != nil {
			if errors.Is(err, errLastOwner) {
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to assign org membership"))
			return
		}

		h.reloadCasbin(ctx)
		h.recordPlatformOrgAudit(ctx, principal, "platform.user.membership.assigned", "user", user.ID, "allow",
			fmt.Sprintf("Assigned user %s to org %s as %s", user.ID, targetAcct.Slug, targetGrantRole),
			platformadmin.JSONMap{"user_id": user.ID, "account_id": targetAcct.ID, "org_slug": targetAcct.Slug, "role": targetGrantRole, "membership_type": "member"})
		h.recordTenantMembershipAudit(ctx, targetAcct.ID, principal.Subject, "member.assigned_by_platform", "user:"+user.ID, "allow", now)
	} else {
		// Revert user to standalone `individual`: remove all `org` memberships/grants
		// (protecting last owner in every Org) and ensure a personal workspace exists.
		var errLastOwner = errors.New("cannot remove the last owner of an organization")
		var removedOrgIDs []string

		err = h.coreStore.InTx(ctx, func(txCtx context.Context) error {
			db := h.coreStore.TxDB(txCtx)
			var allAcctIDs []string
			if h.coreStore.Dialect() == corestore.DialectPostgres {
				var acctIDs []string
				if err := db.Table("accounts").Pluck("id", &acctIDs).Error; err != nil {
					return err
				}
				for _, aid := range acctIDs {
					aid = strings.TrimSpace(aid)
					if aid == "" {
						continue
					}
					if err := h.setPostgresAccountRLS(db, aid); err != nil {
						return err
					}
					var cnt int64
					if err := db.Table("memberships").Where("account_id = ? AND user_id = ?", aid, user.ID).Count(&cnt).Error; err != nil {
						return err
					}
					if cnt > 0 {
						allAcctIDs = append(allAcctIDs, aid)
					}
				}
			} else {
				var memRows []struct {
					AccountID string `gorm:"column:account_id"`
				}
				if err := db.Table("memberships").Select("account_id").Where("user_id = ?", user.ID).Find(&memRows).Error; err != nil {
					return err
				}
				allAcctIDs = make([]string, 0, len(memRows))
				for _, m := range memRows {
					allAcctIDs = append(allAcctIDs, strings.TrimSpace(m.AccountID))
				}
			}
			kinds, _ := h.coreStore.ListAccountKinds(txCtx, allAcctIDs)

			hasPersonal := false
			orgIDs := make([]string, 0)
			for _, aid := range allAcctIDs {
				if kinds[aid] == corestore.AccountKindOrg {
					orgIDs = append(orgIDs, aid)
				} else {
					hasPersonal = true
				}
			}

			for _, oid := range orgIDs {
				isLast, chkErr := h.isSoleOrgOwnerTx(txCtx, oid, user.ID)
				if chkErr != nil {
					return chkErr
				}
				if isLast {
					return errLastOwner
				}
			}

			for _, oid := range orgIDs {
				if err := h.removeUserFromAccountTx(txCtx, oid, user.ID); err != nil {
					return err
				}
				removedOrgIDs = append(removedOrgIDs, oid)
			}

			if !hasPersonal {
				personalID := corestore.NewULID()
				baseSlug := sanitizePersonalSlug(user.Email, personalID)
				personalName := user.Email
				if user.DisplayName != nil && strings.TrimSpace(*user.DisplayName) != "" {
					personalName = strings.TrimSpace(*user.DisplayName) + " Personal"
				}
				if err := h.coreStore.Accounts().Put(txCtx, corestore.Account{
					ID:        personalID,
					Name:      personalName,
					Slug:      baseSlug,
					PlanID:    "free",
					CreatedAt: now,
				}); err != nil {
					return err
				}
				if err := h.coreStore.SetAccountKind(txCtx, personalID, corestore.AccountKindPersonal); err != nil {
					return err
				}
				if err := h.assignUserGrantTx(txCtx, personalID, user.ID, "owner", principal.Subject, now); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, errLastOwner) {
				httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
				return
			}
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to revert user to individual"))
			return
		}

		h.reloadCasbin(ctx)
		h.recordPlatformOrgAudit(ctx, principal, "platform.user.membership.reverted_individual", "user", user.ID, "allow",
			fmt.Sprintf("Reverted user %s to standalone individual account", user.ID),
			platformadmin.JSONMap{"user_id": user.ID, "removed_org_ids": removedOrgIDs, "membership_type": "individual"})
		for _, oid := range removedOrgIDs {
			h.recordTenantMembershipAudit(ctx, oid, principal.Subject, "member.reverted_to_individual", "user:"+user.ID, "allow", now)
		}
	}

	updatedUser, err := h.loadSinglePlatformUser(ctx, user.ID)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to load updated user"))
		return
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, updatedUser)
}

// ListPlatformAuditEvents implements GET /api/v1/platform/audit/events (`platform_audit:read`).
func (h *Handler) ListPlatformAuditEvents(w http.ResponseWriter, r *http.Request, params gen.ListPlatformAuditEventsParams) {
	ctx := r.Context()
	if _, ok := h.authorizeProtected(w, r, authzObjPlatformAudit, authzActRead); !ok {
		return
	}

	q, prob := parsePlatformAuditQuery(platformAuditRawParams{
		Scope:        params.Scope,
		AccountId:    params.AccountId,
		Actor:        params.Actor,
		Action:       params.Action,
		ResourceType: params.ResourceType,
		Outcome:      params.Outcome,
		Q:            params.Q,
		Since:        params.Since,
		Until:        params.Until,
		Cursor:       params.Cursor,
		Limit:        params.Limit,
	})
	if prob != nil {
		httpx.ErrorContext(w, ctx, prob.Status, prob.Code, *prob)
		return
	}

	items, nextCursor, chainValid, err := h.queryPlatformAuditEvents(ctx, q)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to list platform audit events"))
		return
	}

	resp := gen.PlatformAuditEventList{
		Items:      items,
		ChainValid: &chainValid,
	}
	if nextCursor != "" {
		resp.NextCursor = &nextCursor
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// ExportPlatformAuditEvents implements GET /api/v1/platform/audit/export (`platform_audit:read`).
func (h *Handler) ExportPlatformAuditEvents(w http.ResponseWriter, r *http.Request, params gen.ExportPlatformAuditEventsParams) {
	ctx := r.Context()
	if _, ok := h.authorizeProtected(w, r, authzObjPlatformAudit, authzActRead); !ok {
		return
	}

	var scopeParam *gen.ListPlatformAuditEventsParamsScope
	if params.Scope != nil {
		s := gen.ListPlatformAuditEventsParamsScope(*params.Scope)
		scopeParam = &s
	}

	q, prob := parsePlatformAuditQuery(platformAuditRawParams{
		Scope:        scopeParam,
		AccountId:    params.AccountId,
		Actor:        params.Actor,
		Action:       params.Action,
		ResourceType: params.ResourceType,
		Outcome:      params.Outcome,
		Q:            params.Q,
		Since:        params.Since,
		Until:        params.Until,
		Cursor:       params.Cursor,
		Limit:        params.Limit,
	})
	if prob != nil {
		httpx.ErrorContext(w, ctx, prob.Status, prob.Code, *prob)
		return
	}

	format := "csv"
	if params.Format != nil && strings.TrimSpace(string(*params.Format)) != "" {
		format = strings.ToLower(strings.TrimSpace(string(*params.Format)))
	} else if accept := strings.ToLower(r.Header.Get("Accept")); strings.Contains(accept, "application/json") {
		format = "json"
	} else if strings.Contains(accept, "ndjson") {
		format = "ndjson"
	}
	if format != "csv" && format != "json" && format != "ndjson" {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field: "/query/format", Message: "format must be csv, json, or ndjson",
		})
		return
	}

	items, nextCursor, chainValid, err := h.queryPlatformAuditEvents(ctx, q)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to export platform audit events"))
		return
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	switch format {
	case "json":
		w.Header().Set("Content-Disposition", `attachment; filename="platform-audit-events.json"`)
		out := gen.PlatformAuditEventExport{
			Items:      items,
			Count:      len(items),
			ExportedAt: h.clock.Now().UTC(),
			ChainValid: chainValid,
		}
		if nextCursor != "" {
			out.NextCursor = &nextCursor
		}
		_ = httpx.WriteJSON(w, http.StatusOK, out)
	case "ndjson":
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", `attachment; filename="platform-audit-events.ndjson"`)
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		for _, ev := range items {
			_ = enc.Encode(ev)
		}
	default:
		var buf bytes.Buffer
		cw := csv.NewWriter(&buf)
		_ = cw.Write([]string{
			"id", "at", "scope", "account_id", "actor", "action",
			"resource_type", "resource_id", "outcome", "reason", "hash_prev", "hash",
		})
		for _, ev := range items {
			_ = cw.Write([]string{
				ev.Id,
				ev.At.UTC().Format(time.RFC3339Nano),
				string(ev.Scope),
				derefStr(ev.AccountId),
				ev.Actor,
				ev.Action,
				derefStr(ev.ResourceType),
				derefStr(ev.ResourceId),
				ev.Outcome,
				derefStr(ev.Reason),
				ev.HashPrev,
				ev.Hash,
			})
		}
		cw.Flush()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="platform-audit-events.csv"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	}
}

// --- Internal helpers for Platform Orgs, Users, and Audit Logs ---

func (h *Handler) setPostgresAccountRLS(db *gorm.DB, accountID string) error {
	if db == nil || strings.TrimSpace(accountID) == "" {
		return nil
	}
	if h.coreStore != nil && h.coreStore.Dialect() == corestore.DialectPostgres {
		return db.Exec("SELECT set_config('app.account_id', ?, true)", strings.TrimSpace(accountID)).Error
	}
	return nil
}

func (h *Handler) upsertOrgInferenceGovernanceTx(txCtx context.Context, accountID string, cloudInferenceEnabled, allowPersonalByok *bool, actor string) error {
	if h.coreStore == nil || h.coreStore.DB() == nil {
		return errors.New("core store unavailable")
	}
	dialect := tiersstore.DialectSQLite
	if h.coreStore.Dialect() == corestore.DialectPostgres {
		dialect = tiersstore.DialectPostgres
	}
	txDB := h.coreStore.TxDB(txCtx)
	st, err := tiersstore.New(dialect, txDB)
	if err != nil {
		return err
	}
	// Never run DDL on PostgreSQL inside HTTP request transactions; Goose
	// migrations own Postgres schema while SQLite unit tests may boot minimal DBs.
	if dialect == tiersstore.DialectSQLite {
		if err := st.EnsureSchema(txCtx); err != nil {
			return err
		}
	}
	_, err = st.UpsertOrgGovernancePolicyTx(txDB, accountID, cloudInferenceEnabled, allowPersonalByok, actor)
	return err
}

type orgInferenceGovRow struct {
	CloudInferenceEnabled bool
	AllowPersonalByok     bool
}

type planMetaRow struct {
	Name     string
	MaxSeats int
}

func (h *Handler) loadPlatformOrgs(ctx context.Context, kindFilter, search string) ([]gen.PlatformOrg, error) {
	db := h.coreStore.DB().WithContext(ctx)
	var accounts []corestore.Account
	if err := db.Table("accounts").Order("slug ASC").Find(&accounts).Error; err != nil {
		return nil, err
	}
	kinds, _ := h.coreStore.ListAccountKinds(ctx, nil)

	planMeta := make(map[string]planMetaRow)
	var planRows []struct {
		ID           string `gorm:"column:id"`
		Name         string `gorm:"column:name"`
		Entitlements string `gorm:"column:entitlements"`
	}
	if err := db.Table("plans").Select("id, name, entitlements").Find(&planRows).Error; err == nil {
		for _, pr := range planRows {
			pid := strings.ToLower(strings.TrimSpace(pr.ID))
			meta := planMetaRow{Name: strings.TrimSpace(pr.Name)}
			var ent map[string]any
			if pr.Entitlements != "" && json.Unmarshal([]byte(pr.Entitlements), &ent) == nil {
				if v, ok := ent["max_seats"].(float64); ok && v > 0 {
					meta.MaxSeats = int(v)
				}
			}
			planMeta[pid] = meta
		}
	}

	govByAcct := make(map[string]orgInferenceGovRow, len(accounts))
	var memberCounts, botCounts, ruleCounts map[string]int
	if h.coreStore.Dialect() == corestore.DialectPostgres {
		memberCounts = make(map[string]int, len(accounts))
		botCounts = make(map[string]int, len(accounts))
		ruleCounts = make(map[string]int, len(accounts))
		_ = h.coreStore.InTx(ctx, func(txCtx context.Context) error {
			txDB := h.coreStore.TxDB(txCtx)
			for _, a := range accounts {
				aid := strings.TrimSpace(a.ID)
				if aid == "" {
					continue
				}
				if err := h.setPostgresAccountRLS(txDB, aid); err != nil {
					return err
				}
				var mc, bc, rc int64
				if err := txDB.Table("memberships").Where("account_id = ?", aid).Count(&mc).Error; err == nil {
					memberCounts[aid] = int(mc)
				}
				if err := txDB.Table("bots").Where("account_id = ?", aid).Count(&bc).Error; err == nil {
					botCounts[aid] = int(bc)
				}
				if err := txDB.Table("policy_rules").Where("account_id = ?", aid).Count(&rc).Error; err == nil {
					ruleCounts[aid] = int(rc)
				}
				var govRow struct {
					CloudInferenceEnabled *bool `gorm:"column:cloud_inference_enabled"`
					AllowPersonalByok     *bool `gorm:"column:allow_personal_byok"`
				}
				if err := txDB.Table("team_inference_policies").
					Select("cloud_inference_enabled, allow_personal_byok").
					Where("account_id = ?", aid).
					Take(&govRow).Error; err == nil {
					g := orgInferenceGovRow{CloudInferenceEnabled: true, AllowPersonalByok: true}
					if govRow.CloudInferenceEnabled != nil {
						g.CloudInferenceEnabled = *govRow.CloudInferenceEnabled
					}
					if govRow.AllowPersonalByok != nil {
						g.AllowPersonalByok = *govRow.AllowPersonalByok
					}
					govByAcct[aid] = g
				}
			}
			return nil
		})
	} else {
		memberCounts = countByAccount(ctx, db, "memberships")
		botCounts = countByAccount(ctx, db, "bots")
		ruleCounts = countByAccount(ctx, db, "policy_rules")
		var govRows []struct {
			AccountID             string `gorm:"column:account_id"`
			CloudInferenceEnabled *bool  `gorm:"column:cloud_inference_enabled"`
			AllowPersonalByok     *bool  `gorm:"column:allow_personal_byok"`
		}
		if err := db.Table("team_inference_policies").
			Select("account_id, cloud_inference_enabled, allow_personal_byok").
			Find(&govRows).Error; err == nil {
			for _, r := range govRows {
				g := orgInferenceGovRow{CloudInferenceEnabled: true, AllowPersonalByok: true}
				if r.CloudInferenceEnabled != nil {
					g.CloudInferenceEnabled = *r.CloudInferenceEnabled
				}
				if r.AllowPersonalByok != nil {
					g.AllowPersonalByok = *r.AllowPersonalByok
				}
				govByAcct[strings.TrimSpace(r.AccountID)] = g
			}
		}
	}

	out := make([]gen.PlatformOrg, 0, len(accounts))
	for _, a := range accounts {
		id := strings.TrimSpace(a.ID)
		k := kinds[id]
		if k == "" {
			k = corestore.AccountKindPersonal
		}
		if kindFilter != "all" && k != kindFilter {
			continue
		}
		if search != "" &&
			!strings.Contains(strings.ToLower(a.Name), search) &&
			!strings.Contains(strings.ToLower(a.Slug), search) &&
			!strings.Contains(strings.ToLower(id), search) {
			continue
		}
		pid := strings.TrimSpace(a.PlanID)
		cloudInf := true
		allowPersonal := true
		if g, ok := govByAcct[id]; ok {
			cloudInf = g.CloudInferenceEnabled
			allowPersonal = g.AllowPersonalByok
		}
		row := gen.PlatformOrg{
			Id:                    id,
			Name:                  strings.TrimSpace(a.Name),
			Slug:                  strings.TrimSpace(a.Slug),
			Kind:                  gen.PlatformOrgKind(k),
			PlanId:                pid,
			MemberCount:           memberCounts[id],
			BotCount:              botCounts[id],
			RuleCount:             ruleCounts[id],
			CloudInferenceEnabled: &cloudInf,
			AllowPersonalByok:     &allowPersonal,
			CreatedAt:             a.CreatedAt.UTC(),
		}
		if pm, ok := planMeta[strings.ToLower(pid)]; ok {
			if pm.Name != "" {
				pn := pm.Name
				row.PlanName = &pn
			}
			if pm.MaxSeats > 0 {
				ms := pm.MaxSeats
				row.MaxSeats = &ms
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func (h *Handler) loadSinglePlatformOrg(ctx context.Context, accountID string) (gen.PlatformOrg, error) {
	orgs, err := h.loadPlatformOrgs(ctx, "all", "")
	if err != nil {
		return gen.PlatformOrg{}, err
	}
	target := strings.TrimSpace(accountID)
	for _, o := range orgs {
		if o.Id == target {
			return o, nil
		}
	}
	return gen.PlatformOrg{}, ports.ErrNotFound
}

func (h *Handler) loadPlatformUsers(ctx context.Context, mtFilter, orgFilter, search, statusFilter string) ([]gen.PlatformUser, error) {
	db := h.coreStore.DB().WithContext(ctx)
	var users []corestore.User
	if err := db.Table("users").Order("email ASC").Find(&users).Error; err != nil {
		return nil, err
	}
	var accounts []corestore.Account
	_ = db.Table("accounts").Find(&accounts).Error
	acctMap := make(map[string]corestore.Account, len(accounts))
	for _, a := range accounts {
		acctMap[strings.TrimSpace(a.ID)] = a
	}
	kinds, _ := h.coreStore.ListAccountKinds(ctx, nil)
	planNames := h.lookupPlanNameMap(ctx)

	inviteByUser := make(map[string]corestore.UserInvite)
	if corestore.HasTable(db, "user_invites") {
		var invites []corestore.UserInvite
		if err := db.Table("user_invites").Find(&invites).Error; err == nil {
			for _, inv := range invites {
				inviteByUser[strings.TrimSpace(inv.UserID)] = inv
			}
		}
	}

	memsByUser := make(map[string][]corestore.Membership)
	roleByUserAcct := make(map[string]string)

	if h.coreStore.Dialect() == corestore.DialectPostgres {
		_ = h.coreStore.InTx(ctx, func(txCtx context.Context) error {
			txDB := h.coreStore.TxDB(txCtx)
			for _, a := range accounts {
				aid := strings.TrimSpace(a.ID)
				if aid == "" {
					continue
				}
				if err := h.setPostgresAccountRLS(txDB, aid); err != nil {
					return err
				}
				var acctMems []corestore.Membership
				if err := txDB.Table("memberships").Where("account_id = ?", aid).Find(&acctMems).Error; err == nil {
					for _, m := range acctMems {
						uid := strings.TrimSpace(m.UserID)
						memsByUser[uid] = append(memsByUser[uid], m)
					}
				}
				var acctGrants []corestore.Grant
				if err := txDB.Table("grants").Where("account_id = ?", aid).Find(&acctGrants).Error; err == nil {
					for _, g := range acctGrants {
						key := strings.TrimSpace(g.UserID) + "|" + strings.TrimSpace(g.AccountID)
						r := strings.ToLower(strings.TrimSpace(g.Role))
						if prev, ok := roleByUserAcct[key]; !ok || tenantRoleRank(r) < tenantRoleRank(prev) {
							roleByUserAcct[key] = r
						}
					}
				}
			}
			return nil
		})
	} else {
		var mems []corestore.Membership
		_ = db.Table("memberships").Find(&mems).Error
		for _, m := range mems {
			uid := strings.TrimSpace(m.UserID)
			memsByUser[uid] = append(memsByUser[uid], m)
		}

		var grants []corestore.Grant
		_ = db.Table("grants").Find(&grants).Error
		// Map (userID, accountID) -> highest precedence role.
		for _, g := range grants {
			key := strings.TrimSpace(g.UserID) + "|" + strings.TrimSpace(g.AccountID)
			r := strings.ToLower(strings.TrimSpace(g.Role))
			if prev, ok := roleByUserAcct[key]; !ok || tenantRoleRank(r) < tenantRoleRank(prev) {
				roleByUserAcct[key] = r
			}
		}
	}

	out := make([]gen.PlatformUser, 0, len(users))
	for _, u := range users {
		uid := strings.TrimSpace(u.ID)
		displayName := strings.TrimSpace(u.Email)
		if u.DisplayName != nil && strings.TrimSpace(*u.DisplayName) != "" {
			displayName = strings.TrimSpace(*u.DisplayName)
		}
		if search != "" &&
			!strings.Contains(strings.ToLower(u.Email), search) &&
			!strings.Contains(strings.ToLower(displayName), search) &&
			!strings.Contains(strings.ToLower(uid), search) {
			continue
		}

		summaries := make([]gen.UserMembershipSummary, 0, len(memsByUser[uid]))
		for _, m := range memsByUser[uid] {
			aid := strings.TrimSpace(m.AccountID)
			acct, exists := acctMap[aid]
			if !exists {
				continue
			}
			k := kinds[aid]
			if k == "" {
				k = corestore.AccountKindPersonal
			}
			memberGrantRole := roleByUserAcct[uid+"|"+aid]
			if memberGrantRole == "" {
				memberGrantRole = "member"
			}
			summaries = append(summaries, gen.UserMembershipSummary{
				AccountId:      aid,
				AccountName:    strings.TrimSpace(acct.Name),
				AccountSlug:    strings.TrimSpace(acct.Slug),
				AccountKind:    gen.UserMembershipSummaryAccountKind(k),
				MembershipType: gen.UserMembershipSummaryMembershipType(corestore.MembershipTypeForAccountKind(k)),
				Role:           memberGrantRole,
			})
		}
		sort.Slice(summaries, func(i, j int) bool {
			if summaries[i].AccountKind != summaries[j].AccountKind {
				return summaries[i].AccountKind == gen.UserMembershipSummaryAccountKindOrg
			}
			return summaries[i].AccountSlug < summaries[j].AccountSlug
		})

		// A user is classified as `member` when they hold at least one Org membership,
		// otherwise `individual`.
		membershipType := corestore.MembershipTypeIndividual
		var primary *gen.UserMembershipSummary
		for i := range summaries {
			if summaries[i].AccountKind == gen.UserMembershipSummaryAccountKindOrg {
				membershipType = corestore.MembershipTypeMember
				if primary == nil {
					primary = &summaries[i]
				}
			}
		}
		if primary == nil && len(summaries) > 0 {
			primary = &summaries[0]
		}

		if mtFilter != "all" && membershipType != mtFilter {
			continue
		}
		userStatus := strings.ToLower(strings.TrimSpace(u.Status))
		if statusFilter != "" && statusFilter != "all" && userStatus != statusFilter {
			continue
		}
		if orgFilter != "" {
			matchedOrg := false
			for _, s := range summaries {
				if strings.EqualFold(s.AccountId, orgFilter) || strings.EqualFold(s.AccountSlug, orgFilter) {
					matchedOrg = true
					break
				}
			}
			if !matchedOrg {
				continue
			}
		}

		row := gen.PlatformUser{
			Id:             uid,
			Email:          openapi_types.Email(strings.TrimSpace(u.Email)),
			DisplayName:    displayName,
			Status:         strings.TrimSpace(u.Status),
			AuthType:       strings.TrimSpace(u.AuthType),
			MembershipType: gen.PlatformUserMembershipType(membershipType),
			Memberships:    summaries,
			CreatedAt:      u.CreatedAt.UTC(),
		}
		accountBlocked := userStatus == corestore.UserStatusBlocked
		personalPlanBlocked := false
		if primary != nil {
			aid := primary.AccountId
			aname := primary.AccountName
			aslug := primary.AccountSlug
			akind := gen.PlatformUserPrimaryAccountKind(primary.AccountKind)
			arole := primary.Role
			row.PrimaryAccountId = &aid
			row.PrimaryAccountName = &aname
			row.PrimaryAccountSlug = &aslug
			row.PrimaryAccountKind = &akind
			row.PrimaryRole = &arole
			if acct, ok := acctMap[aid]; ok {
				pid := strings.ToLower(strings.TrimSpace(acct.PlanID))
				if pid != "" {
					row.PrimaryPlanId = &pid
					if pname, ok := planNames[pid]; ok && pname != "" {
						pn := pname
						row.PrimaryPlanName = &pn
					}
					if corestore.IsBlockedPlanID(pid) {
						accountBlocked = true
					}
				}
			}
		}
		for _, s := range summaries {
			if s.AccountKind != gen.UserMembershipSummaryAccountKindPersonal {
				continue
			}
			if acct, ok := acctMap[s.AccountId]; ok && corestore.IsBlockedPlanID(acct.PlanID) {
				personalPlanBlocked = true
				accountBlocked = true
				break
			}
		}
		if inv, hasInv := inviteByUser[uid]; hasInv {
			invID := strings.TrimSpace(inv.ID)
			invPlan := strings.ToLower(strings.TrimSpace(inv.PlanID))
			invAt := inv.InvitedAt.UTC()
			row.InviteId = &invID
			if invPlan != "" {
				row.InvitedPlanId = &invPlan
				if pname, ok := planNames[invPlan]; ok && pname != "" {
					pn := pname
					row.InvitedPlanName = &pn
				}
			}
			row.InvitedAt = &invAt
		}
		row.AccountBlocked = &accountBlocked
		row.PersonalPlanBlocked = &personalPlanBlocked
		out = append(out, row)
	}
	return out, nil
}

func (h *Handler) loadSinglePlatformUser(ctx context.Context, userID string) (gen.PlatformUser, error) {
	users, err := h.loadPlatformUsers(ctx, "all", "", "", "all")
	if err != nil {
		return gen.PlatformUser{}, err
	}
	target := strings.TrimSpace(userID)
	for _, u := range users {
		if u.Id == target {
			return u, nil
		}
	}
	return gen.PlatformUser{}, ports.ErrNotFound
}

func (h *Handler) findUserPersonalAccountIDTx(txCtx context.Context, userID string) (string, error) {
	db := h.coreStore.TxDB(txCtx)
	var allAcctIDs []string
	if h.coreStore.Dialect() == corestore.DialectPostgres {
		var acctIDs []string
		if err := db.Table("accounts").Order("id ASC").Pluck("id", &acctIDs).Error; err != nil {
			return "", err
		}
		for _, rawID := range acctIDs {
			aid := strings.TrimSpace(rawID)
			if aid == "" {
				continue
			}
			if err := h.setPostgresAccountRLS(db, aid); err != nil {
				return "", err
			}
			var cnt int64
			if err := db.Table("memberships").Where("account_id = ? AND user_id = ?", aid, userID).Count(&cnt).Error; err != nil {
				return "", err
			}
			if cnt > 0 {
				allAcctIDs = append(allAcctIDs, aid)
			}
		}
	} else {
		var memRows []struct {
			AccountID string `gorm:"column:account_id"`
		}
		if err := db.Table("memberships").Select("account_id").Where("user_id = ?", userID).Order("account_id ASC").Find(&memRows).Error; err != nil {
			return "", err
		}
		allAcctIDs = make([]string, 0, len(memRows))
		for _, m := range memRows {
			if aid := strings.TrimSpace(m.AccountID); aid != "" {
				allAcctIDs = append(allAcctIDs, aid)
			}
		}
	}
	if len(allAcctIDs) == 0 {
		return "", nil
	}
	kinds, err := h.coreStore.ListAccountKinds(txCtx, allAcctIDs)
	if err != nil {
		return "", err
	}
	for _, aid := range allAcctIDs {
		if k := kinds[aid]; k == "" || k == corestore.AccountKindPersonal {
			return aid, nil
		}
	}
	return "", nil
}

func (h *Handler) assignUserGrantTx(txCtx context.Context, accountID, userID, role, grantedBy string, now time.Time) error {
	db := h.coreStore.TxDB(txCtx)
	if err := h.setPostgresAccountRLS(db, accountID); err != nil {
		return err
	}
	// Ensure membership row exists.
	var memCount int64
	if err := db.Table("memberships").Where("account_id = ? AND user_id = ?", accountID, userID).Count(&memCount).Error; err != nil {
		return err
	}
	if memCount == 0 {
		if err := db.Table("memberships").Create(&corestore.Membership{
			ID:        corestore.NewULID(),
			AccountID: accountID,
			UserID:    userID,
			CreatedAt: now,
		}).Error; err != nil {
			return err
		}
	}

	// Replace account-scoped tenant grants for this user in accountID.
	if err := db.Table("grants").
		Where("account_id = ? AND user_id = ? AND scope_type = ?", accountID, userID, authzgrants.ScopeTypeAccount).
		Delete(&corestore.Grant{}).Error; err != nil {
		return err
	}
	grant := corestore.Grant{
		ID:        corestore.NewULID(),
		AccountID: accountID,
		UserID:    userID,
		Role:      role,
		ScopeType: authzgrants.ScopeTypeAccount,
		ScopeID:   accountID,
		GrantedBy: grantedBy,
		CreatedAt: now,
	}
	if err := db.Table("grants").Create(&grant).Error; err != nil {
		return err
	}

	// Sync Casbin tenant `g` rule inside the same transaction while preserving any `role:operator` grant.
	dom := "acct:" + accountID
	sub := "user:" + userID
	if err := db.Table("casbin_rule").
		Where("ptype = ? AND v0 = ? AND v2 = ? AND v1 IN ?", "g", sub, dom, tenantCasbinRoles).
		Delete(map[string]any{}).Error; err != nil {
		return err
	}
	return db.Table("casbin_rule").Create(map[string]any{
		"ptype": "g",
		"v0":    sub,
		"v1":    "role:" + role,
		"v2":    dom,
	}).Error
}

func (h *Handler) removeUserFromAccountTx(txCtx context.Context, accountID, userID string) error {
	db := h.coreStore.TxDB(txCtx)
	if err := h.setPostgresAccountRLS(db, accountID); err != nil {
		return err
	}
	if err := db.Table("grants").
		Where("account_id = ? AND user_id = ?", accountID, userID).
		Delete(&corestore.Grant{}).Error; err != nil {
		return err
	}
	if err := db.Table("memberships").
		Where("account_id = ? AND user_id = ?", accountID, userID).
		Delete(&corestore.Membership{}).Error; err != nil {
		return err
	}
	return db.Table("casbin_rule").
		Where("ptype = ? AND v0 = ? AND v2 = ? AND v1 IN ?", "g", "user:"+userID, "acct:"+accountID, tenantCasbinRoles).
		Delete(map[string]any{}).Error
}

func (h *Handler) isSoleOrgOwnerTx(txCtx context.Context, accountID, userID string) (bool, error) {
	db := h.coreStore.TxDB(txCtx)
	if err := h.setPostgresAccountRLS(db, accountID); err != nil {
		return false, err
	}
	var ownerIDs []string
	err := db.Table("grants").
		Distinct("user_id").
		Where("account_id = ? AND role = ? AND scope_type = ?", accountID, "owner", authzgrants.ScopeTypeAccount).
		Pluck("user_id", &ownerIDs).Error
	if err != nil {
		return false, err
	}
	if len(ownerIDs) != 1 {
		return false, nil
	}
	return strings.TrimSpace(ownerIDs[0]) == strings.TrimSpace(userID), nil
}

func (h *Handler) reloadCasbin(ctx context.Context) {
	if h.policyReloader == nil {
		return
	}
	_ = h.policyReloader.ReloadPolicy(ctx)
	_ = h.policyReloader.NotifyChange(ctx)
}

func (h *Handler) recordPlatformOrgAudit(ctx context.Context, principal authzenforcer.Principal, action, resourceType, resourceID, outcome, reason string, metadata platformadmin.JSONMap) {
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
	if h.platformAdminStore != nil {
		ev := platformadmin.PlatformAdminAudit{
			At:           h.clock.Now().UTC(),
			Actor:        actor,
			Action:       action,
			ResourceType: resourceType,
			ResourceID:   resourceID,
			Outcome:      outcome,
			Reason:       reason,
			Metadata:     metadata,
		}
		_, _ = h.platformAdminStore.Audit().Append(ctx, ev)
	}
	if h.logger != nil {
		h.logger.LogAttrs(ctx, slog.LevelInfo, "api.platform_orgs",
			slog.String("op", action),
			slog.String("resource_type", resourceType),
			slog.String("outcome", outcome),
		)
	}
}

func (h *Handler) recordTenantMembershipAudit(ctx context.Context, accountID, actor, action, target, outcome string, at time.Time) {
	if h.auditor == nil || strings.TrimSpace(accountID) == "" {
		return
	}
	kind := "account_setting"
	t := target
	_, _ = h.auditor.Append(ports.WithAccount(ctx, accountID), approvals.AuditEvent{
		AccountID: accountID,
		At:        at,
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Target:    &t,
		Outcome:   outcome,
	})
}

type platformAuditRawParams struct {
	Scope        *gen.ListPlatformAuditEventsParamsScope
	AccountId    *string
	Actor        *string
	Action       *string
	ResourceType *string
	Outcome      *string
	Q            *string
	Since        *string
	Until        *string
	Cursor       *gen.Cursor
	Limit        *gen.Limit
}

type platformAuditQuery struct {
	scope        string
	accountID    string
	actor        string
	action       string
	resourceType string
	outcome      string
	search       string
	since        *time.Time
	until        *time.Time
	cursor       string
	limit        int
}

func parsePlatformAuditQuery(raw platformAuditRawParams) (platformAuditQuery, *httpx.Problem) {
	q := platformAuditQuery{
		scope: "all",
		limit: httpx.DefaultLimit,
	}
	if raw.Scope != nil && strings.TrimSpace(string(*raw.Scope)) != "" {
		s := strings.ToLower(strings.TrimSpace(string(*raw.Scope)))
		if s != "all" && s != "platform" && s != "org" {
			p := httpx.Problem{
				Type:    httpx.DefaultProblemType,
				Title:   http.StatusText(http.StatusUnprocessableEntity),
				Status:  http.StatusUnprocessableEntity,
				Code:    httpx.CodeValidationFailed,
				Detail:  "scope must be all, platform, or org",
				Pointer: "/query/scope",
			}
			return platformAuditQuery{}, &p
		}
		q.scope = s
	}
	if raw.AccountId != nil {
		q.accountID = strings.TrimSpace(*raw.AccountId)
	}
	if raw.Actor != nil {
		q.actor = strings.TrimSpace(*raw.Actor)
	}
	if raw.Action != nil {
		q.action = strings.TrimSpace(*raw.Action)
	}
	if raw.ResourceType != nil {
		q.resourceType = strings.TrimSpace(*raw.ResourceType)
	}
	if raw.Outcome != nil {
		q.outcome = strings.TrimSpace(*raw.Outcome)
	}
	if raw.Q != nil {
		q.search = strings.TrimSpace(*raw.Q)
	}
	if raw.Cursor != nil && strings.TrimSpace(*raw.Cursor) != "" {
		cur := strings.TrimSpace(*raw.Cursor)
		if err := httpx.ValidateCursor(cur); err != nil {
			p := httpx.Problem{
				Type:    httpx.DefaultProblemType,
				Title:   http.StatusText(http.StatusUnprocessableEntity),
				Status:  http.StatusUnprocessableEntity,
				Code:    httpx.CodeValidationFailed,
				Detail:  "cursor must be a valid opaque base64url pagination token",
				Pointer: "/query/cursor",
			}
			return platformAuditQuery{}, &p
		}
		q.cursor = cur
	}
	if raw.Limit != nil {
		lim := *raw.Limit
		if lim < 1 || lim > httpx.MaxLimit {
			p := httpx.Problem{
				Type:    httpx.DefaultProblemType,
				Title:   http.StatusText(http.StatusUnprocessableEntity),
				Status:  http.StatusUnprocessableEntity,
				Code:    httpx.CodeValidationFailed,
				Detail:  fmt.Sprintf("limit must be between 1 and %d", httpx.MaxLimit),
				Pointer: "/query/limit",
			}
			return platformAuditQuery{}, &p
		}
		q.limit = lim
	}
	if raw.Since != nil && strings.TrimSpace(*raw.Since) != "" {
		ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*raw.Since))
		if err != nil {
			p := httpx.Problem{
				Type:    httpx.DefaultProblemType,
				Title:   http.StatusText(http.StatusUnprocessableEntity),
				Status:  http.StatusUnprocessableEntity,
				Code:    httpx.CodeValidationFailed,
				Detail:  "since must be a valid RFC 3339 timestamp",
				Pointer: "/query/since",
			}
			return platformAuditQuery{}, &p
		}
		u := ts.UTC()
		q.since = &u
	}
	if raw.Until != nil && strings.TrimSpace(*raw.Until) != "" {
		ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*raw.Until))
		if err != nil {
			p := httpx.Problem{
				Type:    httpx.DefaultProblemType,
				Title:   http.StatusText(http.StatusUnprocessableEntity),
				Status:  http.StatusUnprocessableEntity,
				Code:    httpx.CodeValidationFailed,
				Detail:  "until must be a valid RFC 3339 timestamp",
				Pointer: "/query/until",
			}
			return platformAuditQuery{}, &p
		}
		u := ts.UTC()
		q.until = &u
	}
	if q.since != nil && q.until != nil && q.since.After(*q.until) {
		p := httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  "until must be greater than or equal to since",
			Pointer: "/query/until",
		}
		return platformAuditQuery{}, &p
	}
	return q, nil
}

func (h *Handler) queryPlatformAuditEvents(ctx context.Context, q platformAuditQuery) ([]gen.PlatformAuditEvent, string, bool, error) {
	chainValid := true
	if h.platformAdminStore != nil {
		if _, err := h.platformAdminStore.Audit().VerifyChain(ctx); err != nil {
			chainValid = false
		}
	}

	// Single-source fast path for scope=platform.
	if q.scope == "platform" {
		if h.platformAdminStore == nil {
			return []gen.PlatformAuditEvent{}, "", chainValid, nil
		}
		rows, next, err := h.platformAdminStore.Audit().ListFiltered(ctx, platformadmin.AuditListFilter{
			Actor:        q.actor,
			Action:       q.action,
			ResourceType: q.resourceType,
			Outcome:      q.outcome,
			Query:        q.search,
			Since:        q.since,
			Until:        q.until,
			Cursor:       q.cursor,
			Limit:        q.limit,
		})
		if err != nil {
			return nil, "", chainValid, err
		}
		items := make([]gen.PlatformAuditEvent, 0, len(rows))
		for _, r := range rows {
			items = append(items, mapPlatformAdminAuditRow(r))
		}
		return items, next, chainValid, nil
	}

	// Single-source fast path for scope=org.
	if q.scope == "org" {
		rows, next, err := h.listCrossOrgAuditRows(ctx, q, q.limit, q.cursor)
		if err != nil {
			return nil, "", chainValid, err
		}
		return rows, next, chainValid, nil
	}

	// Merged chronological view (scope=all): fetch up to fetchLim from both sources
	// using a keyset `(at, id)` cursor so deep pagination stays accurate across pages.
	var cutAt *time.Time
	var cutID string
	if q.cursor != "" {
		if decoded, err := base64.RawURLEncoding.DecodeString(q.cursor); err == nil {
			raw := string(decoded)
			if sep := strings.IndexByte(raw, '|'); sep > 0 {
				if ts, parseErr := time.Parse(time.RFC3339Nano, raw[:sep]); parseErr == nil {
					u := ts.UTC()
					cutAt = &u
					cutID = raw[sep+1:]
				}
			} else {
				cutID = raw
			}
		}
	}

	subUntil := q.until
	if cutAt != nil && (subUntil == nil || cutAt.Before(*subUntil)) {
		u := *cutAt
		subUntil = &u
	}

	fetchLim := q.limit + 16
	if fetchLim > httpx.MaxLimit {
		fetchLim = httpx.MaxLimit
	}
	merged := make([]gen.PlatformAuditEvent, 0, fetchLim*2)

	if h.platformAdminStore != nil && q.accountID == "" {
		if pRows, _, err := h.platformAdminStore.Audit().ListFiltered(ctx, platformadmin.AuditListFilter{
			Actor:        q.actor,
			Action:       q.action,
			ResourceType: q.resourceType,
			Outcome:      q.outcome,
			Query:        q.search,
			Since:        q.since,
			Until:        subUntil,
			Limit:        fetchLim,
		}); err == nil {
			for _, r := range pRows {
				merged = append(merged, mapPlatformAdminAuditRow(r))
			}
		}
	}

	subQ := q
	subQ.until = subUntil
	if oRows, _, err := h.listCrossOrgAuditRows(ctx, subQ, fetchLim, ""); err == nil {
		merged = append(merged, oRows...)
	}

	sort.Slice(merged, func(i, j int) bool {
		if !merged[i].At.Equal(merged[j].At) {
			return merged[i].At.After(merged[j].At)
		}
		return merged[i].Id > merged[j].Id
	})

	if cutAt != nil {
		filtered := merged[:0]
		for _, ev := range merged {
			if ev.At.Before(*cutAt) || (ev.At.Equal(*cutAt) && ev.Id < cutID) {
				filtered = append(filtered, ev)
			}
		}
		merged = filtered
	} else if cutID != "" {
		filtered := merged[:0]
		seen := false
		for _, ev := range merged {
			if seen {
				filtered = append(filtered, ev)
			} else if ev.Id == cutID {
				seen = true
			}
		}
		merged = filtered
	}

	nextCursor := ""
	if len(merged) > q.limit {
		merged = merged[:q.limit]
		last := merged[q.limit-1]
		nextCursor = base64.RawURLEncoding.EncodeToString([]byte(last.At.UTC().Format(time.RFC3339Nano) + "|" + last.Id))
	}
	return merged, nextCursor, chainValid, nil
}

func (h *Handler) listCrossOrgAuditRows(ctx context.Context, q platformAuditQuery, limit int, cursor string) ([]gen.PlatformAuditEvent, string, error) {
	if h.coreStore == nil || h.coreStore.DB() == nil {
		return []gen.PlatformAuditEvent{}, "", nil
	}

	resolvedAccountID := strings.TrimSpace(q.accountID)
	if resolvedAccountID != "" {
		if acct, err := h.coreStore.Accounts().Get(ctx, resolvedAccountID); err == nil {
			resolvedAccountID = strings.TrimSpace(acct.ID)
		} else if errors.Is(err, ports.ErrNotFound) {
			if acctBySlug, sErr := h.coreStore.Accounts().GetBySlug(ctx, strings.ToLower(resolvedAccountID)); sErr == nil {
				resolvedAccountID = strings.TrimSpace(acctBySlug.ID)
			}
		}
	}

	var decodedCursor string
	if cursor != "" {
		if decoded, err := base64.RawURLEncoding.DecodeString(cursor); err == nil && len(decoded) > 0 {
			decodedCursor = string(decoded)
		}
	}

	applyFilters := func(db *gorm.DB, acctID string) *gorm.DB {
		tbl := db.Table("audit_events")
		if acctID != "" {
			tbl = tbl.Where("account_id = ?", acctID)
		}
		if q.actor != "" {
			tbl = tbl.Where("actor = ?", q.actor)
		}
		if q.action != "" {
			tbl = tbl.Where("action = ?", q.action)
		}
		if q.resourceType != "" {
			rt := strings.ToLower(q.resourceType)
			tbl = tbl.Where("(LOWER(COALESCE(kind, '')) = ? OR LOWER(COALESCE(target, '')) LIKE ?)", rt, rt+":%")
		}
		if q.outcome != "" {
			tbl = tbl.Where("LOWER(outcome) = ?", strings.ToLower(q.outcome))
		}
		if q.since != nil {
			tbl = tbl.Where("at >= ?", q.since.UTC())
		}
		if q.until != nil {
			tbl = tbl.Where("at <= ?", q.until.UTC())
		}
		if q.search != "" {
			pat := "%" + strings.ToLower(q.search) + "%"
			tbl = tbl.Where(
				"(LOWER(actor) LIKE ? OR LOWER(action) LIKE ? OR LOWER(COALESCE(kind, '')) LIKE ? OR LOWER(COALESCE(target, '')) LIKE ? OR LOWER(COALESCE(rule_id, '')) LIKE ? OR LOWER(outcome) LIKE ?)",
				pat, pat, pat, pat, pat, pat,
			)
		}
		if decodedCursor != "" {
			tbl = tbl.Where("id < ?", decodedCursor)
		}
		return tbl
	}

	var rows []approvals.AuditEvent
	if h.coreStore.Dialect() == corestore.DialectPostgres {
		err := h.coreStore.InTx(ctx, func(txCtx context.Context) error {
			txDB := h.coreStore.TxDB(txCtx)
			var targetAccts []string
			if resolvedAccountID != "" {
				targetAccts = []string{resolvedAccountID}
			} else {
				if err := txDB.Table("accounts").Pluck("id", &targetAccts).Error; err != nil {
					return err
				}
			}
			for _, aid := range targetAccts {
				aid = strings.TrimSpace(aid)
				if aid == "" {
					continue
				}
				if err := h.setPostgresAccountRLS(txDB, aid); err != nil {
					return err
				}
				var acctRows []approvals.AuditEvent
				if err := applyFilters(txDB, aid).Order("id DESC").Limit(limit + 1).Find(&acctRows).Error; err != nil {
					if isSQLMissingTable(err) {
						return nil
					}
					return err
				}
				rows = append(rows, acctRows...)
			}
			return nil
		})
		if err != nil {
			return nil, "", err
		}
		sort.Slice(rows, func(i, j int) bool {
			return strings.TrimSpace(rows[i].ID) > strings.TrimSpace(rows[j].ID)
		})
	} else {
		if err := applyFilters(h.coreStore.DB().WithContext(ctx), resolvedAccountID).Order("id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
			if isSQLMissingTable(err) {
				return []gen.PlatformAuditEvent{}, "", nil
			}
			return nil, "", err
		}
	}
	nextCursor := ""
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = base64.RawURLEncoding.EncodeToString([]byte(strings.TrimSpace(rows[limit-1].ID)))
	}
	out := make([]gen.PlatformAuditEvent, 0, len(rows))
	for _, r := range rows {
		acctID := strings.TrimSpace(r.AccountID)
		item := gen.PlatformAuditEvent{
			Id:        strings.TrimSpace(r.ID),
			At:        r.At.UTC(),
			Scope:     gen.PlatformAuditEventScopeOrg,
			AccountId: &acctID,
			Actor:     r.Actor,
			Action:    r.Action,
			Outcome:   r.Outcome,
			HashPrev:  r.HashPrev,
			Hash:      r.Hash,
		}
		if r.Kind != nil && strings.TrimSpace(*r.Kind) != "" {
			rt := strings.TrimSpace(*r.Kind)
			item.ResourceType = &rt
		}
		if r.Target != nil && strings.TrimSpace(*r.Target) != "" {
			rid := strings.TrimSpace(*r.Target)
			item.ResourceId = &rid
		}
		if r.BotID != nil && strings.TrimSpace(*r.BotID) != "" {
			b := strings.TrimSpace(*r.BotID)
			item.BotId = &b
		}
		if r.RunID != nil && strings.TrimSpace(*r.RunID) != "" {
			run := strings.TrimSpace(*r.RunID)
			item.RunId = &run
		}
		if r.RuleID != nil && strings.TrimSpace(*r.RuleID) != "" {
			rl := strings.TrimSpace(*r.RuleID)
			item.RuleId = &rl
		}
		out = append(out, item)
	}
	return out, nextCursor, nil
}

func mapPlatformAdminAuditRow(r platformadmin.PlatformAdminAudit) gen.PlatformAuditEvent {
	rt := strings.TrimSpace(r.ResourceType)
	rid := strings.TrimSpace(r.ResourceID)
	ev := gen.PlatformAuditEvent{
		Id:       strings.TrimSpace(r.ID),
		At:       r.At.UTC(),
		Scope:    gen.PlatformAuditEventScopePlatform,
		Actor:    strings.TrimSpace(r.Actor),
		Action:   strings.TrimSpace(r.Action),
		Outcome:  strings.TrimSpace(r.Outcome),
		HashPrev: strings.TrimSpace(r.HashPrev),
		Hash:     strings.TrimSpace(r.Hash),
	}
	if rt != "" {
		ev.ResourceType = &rt
	}
	if rid != "" {
		ev.ResourceId = &rid
	}
	if s := strings.TrimSpace(r.Reason); s != "" {
		ev.Reason = &s
	}
	if len(r.Metadata) > 0 {
		meta := make(map[string]any, len(r.Metadata))
		for k, v := range r.Metadata {
			meta[k] = v
		}
		ev.Metadata = &meta
		if reqID, ok := r.Metadata["request_id"].(string); ok && strings.TrimSpace(reqID) != "" {
			s := strings.TrimSpace(reqID)
			ev.RequestId = &s
		}
		if ip, ok := r.Metadata["ip_address"].(string); ok && strings.TrimSpace(ip) != "" {
			s := strings.TrimSpace(ip)
			ev.IpAddress = &s
		}
	}
	return ev
}

func countByAccount(ctx context.Context, db *gorm.DB, table string) map[string]int {
	out := make(map[string]int)
	var rows []struct {
		AccountID string `gorm:"column:account_id"`
		Cnt       int    `gorm:"column:cnt"`
	}
	if err := db.WithContext(ctx).Table(table).
		Select("account_id, COUNT(*) AS cnt").
		Group("account_id").
		Scan(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		out[strings.TrimSpace(r.AccountID)] = r.Cnt
	}
	return out
}

func tenantRoleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner":
		return 0
	case "admin":
		return 1
	case "member":
		return 2
	case "approver":
		return 3
	case "viewer":
		return 4
	default:
		return 5
	}
}

func sanitizePersonalSlug(email, fallbackID string) string {
	local := strings.ToLower(strings.TrimSpace(email))
	if at := strings.IndexByte(local, '@'); at > 0 {
		local = local[:at]
	}
	var b strings.Builder
	for _, r := range local {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			b.WriteByte('-')
		}
		if b.Len() >= 24 {
			break
		}
	}
	prefix := strings.Trim(b.String(), "-")
	if prefix == "" {
		prefix = "user"
	}
	suffix := strings.ToLower(fallbackID)
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	return fmt.Sprintf("personal-%s-%s", prefix, suffix)
}

func isSQLMissingTable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		(strings.Contains(msg, "relation ") && strings.Contains(msg, " does not exist"))
}
