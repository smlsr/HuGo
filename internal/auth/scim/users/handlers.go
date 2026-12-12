// Package users implements SCIM 2.0 Users provisioning (RFC 7643 / RFC 7644)
// over HUGO's `users`, `memberships`, `grants`, `sessions`, and `casbin_rule`
// tables using `ssokit/scim` parsing/patching helpers and Casbin `(scim, admin)`
// enforcement (ticket AUTH-SCIM-USERS).
package users

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/ttec-digital-humanify/ssokit/scim"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for AUTH-SCIM-USERS.
	LogEvent = "auth.auth_scim_users"

	scimAuthzObj       = "scim"
	scimAuthzAct       = "admin"
	scimTypeMutability = "mutability"

	authTypeSSO    = "sso"
	statusActive   = "active"
	statusDisabled = "disabled"
	roleOwner      = "owner"
	casbinOwnerSub = "role:owner"

	defaultPageCount = 50
	maxPageCount     = 200
	maxSCIMBodyBytes = 64 << 10
	maxEmailLen      = 320
	maxDisplayLen    = 256

	idempotencyTTL = 24 * time.Hour

	auditKindSCIM           = "scim"
	auditActionUserCreated  = "scim.user.created"
	auditActionUserUpdated  = "scim.user.updated"
	auditActionUserDisabled = "scim.user.deactivated"
	auditActionUserDeleted  = "scim.user.deleted"
)

// Config configures a SCIM 2.0 Users Handler.
type Config struct {
	// Store provides the dual-dialect (PostgreSQL 17 / SQLite) GORM handle for
	// `users`, `memberships`, `grants`, `sessions`, `push_tokens`, and `casbin_rule`.
	Store *corestore.Store

	// Enforcer evaluates Casbin `(scim, admin)` when SkipHandlerEnforce is false
	// and reloads Casbin policy after deactivation/deletion revokes `g` rows.
	Enforcer *enforcer.Enforcer

	// SkipHandlerEnforce disables duplicate handler-level Casbin evaluation when
	// `enforcer.Middleware` already enforces `(scim, admin)` on the router.
	// Fail-closed principal and tenant-isolation checks always remain active.
	SkipHandlerEnforce bool

	// Auditor persists refusal audit events (e.g. cross-tenant 404 or 403 deny)
	// with e-mail and foreign tenant details redacted.
	Auditor enforcer.AuditRecorder

	// Clock controls timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger emits structured `auth.auth_scim_users` events without tokens,
	// secrets, passwords, message content, or e-mail addresses.
	Logger *slog.Logger
}

type idempotencyKey struct {
	accountID string
	method    string
	target    string
	key       string
}

type idempotencyEntry struct {
	requestHash string
	statusCode  int
	location    string
	body        []byte
	expiresAt   time.Time
}

type idemCall struct {
	done chan struct{}
}

// Handler serves the five SCIM 2.0 User operations:
// `scimListUsers`, `scimCreateUser`, `scimGetUser`, `scimPatchUser`, `scimDeleteUser`.
type Handler struct {
	store              *corestore.Store
	db                 *gorm.DB
	isPostgres         bool
	hasAuditTable      bool
	enforcer           *enforcer.Enforcer
	skipHandlerEnforce bool
	auditor            enforcer.AuditRecorder
	clock              ports.Clock
	logger             *slog.Logger

	idemMu       sync.Mutex
	idempotency  map[idempotencyKey]idempotencyEntry
	idemInflight map[idempotencyKey]*idemCall
}

// NewHandler validates cfg and returns a SCIM 2.0 Users Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Store == nil || cfg.Store.DB() == nil {
		return nil, errors.New("scim/users: core store must not be nil")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	db := cfg.Store.DB()
	isPG := cfg.Store.Dialect() == corestore.DialectPostgres || strings.EqualFold(db.Dialector.Name(), "postgres")
	hasAudit := db.Migrator().HasTable("audit_events")

	return &Handler{
		store:              cfg.Store,
		db:                 db,
		isPostgres:         isPG,
		hasAuditTable:      hasAudit,
		enforcer:           cfg.Enforcer,
		skipHandlerEnforce: cfg.SkipHandlerEnforce,
		auditor:            cfg.Auditor,
		clock:              clk,
		logger:             logger,
		idempotency:        make(map[idempotencyKey]idempotencyEntry),
		idemInflight:       make(map[idempotencyKey]*idemCall),
	}, nil
}

// ScimListUsers implements GET /scim/v2/Users with RFC 7644 §3.4.2.2 `eq`
// filtering (via `ssokit/scim.ParseEq`) and `startIndex`/`count` pagination.
func (h *Handler) ScimListUsers(w http.ResponseWriter, r *http.Request, params gen.ScimListUsersParams) {
	p, ok := h.authorize(w, r, "scimListUsers")
	if !ok {
		return
	}

	var filterAttr, filterVal string
	if params.Filter != nil && strings.TrimSpace(*params.Filter) != "" {
		attr, val, err := scim.ParseEq(*params.Filter)
		if err != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_filter")
			writeSCIMError(w, r, err)
			return
		}
		filterAttr = attr
		filterVal = val
	}

	startIndex := 1
	if params.StartIndex != nil {
		if *params.StartIndex < 1 {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_pagination")
			writeSCIMError(w, r, scim.Bad(scim.InvalidValue, "startIndex must be at least 1"))
			return
		}
		startIndex = *params.StartIndex
	}

	count := defaultPageCount
	if params.Count != nil {
		if *params.Count < 0 {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_pagination")
			writeSCIMError(w, r, scim.Bad(scim.InvalidValue, "count must be non-negative"))
			return
		}
		count = *params.Count
		if count > maxPageCount {
			count = maxPageCount
		}
	}

	filterClause, filterArgs, err := buildFilterSQL(filterAttr, filterVal)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_filter")
		writeSCIMError(w, r, err)
		return
	}

	var total int64
	var rows []corestore.User
	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		newBase := func() *gorm.DB {
			q := tx.Table("users AS u").
				Where("EXISTS (SELECT 1 FROM memberships AS m WHERE m.user_id = u.id AND m.account_id = ?)", p.AccountID)
			if filterClause != "" {
				q = q.Where(filterClause, filterArgs...)
			}
			return q
		}

		if err := newBase().Count(&total).Error; err != nil {
			return fmt.Errorf("scim/users: count users: %w", err)
		}
		if count == 0 || total == 0 {
			return nil
		}

		offset := startIndex - 1
		if int64(offset) >= total {
			return nil
		}

		if err := newBase().
			Select("u.id, u.email, u.display_name, u.auth_type, u.idp, u.idp_subject, u.status, u.created_at").
			Order("u.id ASC").
			Limit(count).
			Offset(offset).
			Scan(&rows).Error; err != nil {
			return fmt.Errorf("scim/users: list users: %w", err)
		}
		return nil
	})
	if txErr != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "list_error")
		writeInternalSCIMError(w, r)
		return
	}

	resources := make([]gen.ScimUser, 0, len(rows))
	for _, row := range rows {
		resources = append(resources, toSCIMUser(row))
	}

	resp := gen.ScimUserListResponse{
		Schemas:      []string{scim.SchemaList},
		TotalResults: int(total),
		StartIndex:   startIndex,
		ItemsPerPage: len(resources),
		Resources:    resources,
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "list_ok")
	writeSCIMJSON(w, r, http.StatusOK, "", resp)
}

// ScimCreateUser implements POST /scim/v2/Users using `ssokit/scim.Flatten`,
// `ssokit/scim.ActiveOf`, transactional `users` + `memberships` creation,
// `auth_type: "sso"`, 409 SCIM `uniqueness` on duplicate `userName`, and
// `Idempotency-Key` support.
func (h *Handler) ScimCreateUser(w http.ResponseWriter, r *http.Request, params gen.ScimCreateUserParams) {
	p, ok := h.authorize(w, r, "scimCreateUser")
	if !ok {
		return
	}

	idemKey, hasIdem, validIdem := extractIdempotencyKey(r, params.IdempotencyKey)
	if !validIdem {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_idempotency_key")
		writeSCIMError(w, r, scim.Bad(scim.InvalidValue, "Idempotency-Key must be 1 to 128 printable ASCII characters"))
		return
	}

	rawBody, err := readBoundedBody(w, r, maxSCIMBodyBytes)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_body")
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeSCIMError(w, r, scim.Err(http.StatusRequestEntityTooLarge, scim.InvalidSyntax, "request body exceeds maximum allowed size"))
			return
		}
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "unable to read request body"))
		return
	}

	var payload map[string]any
	if err := decodeJSONObject(rawBody, &payload); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_syntax")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "request body must be a valid JSON object"))
		return
	}

	if err := validateOptionalSchemas(payload, scim.SchemaUser); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_schemas")
		writeSCIMError(w, r, err)
		return
	}

	flat := scim.Flatten(payload)
	email, err := extractCreateEmail(flat)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_username")
		writeSCIMError(w, r, err)
		return
	}

	active, hasActive, err := scim.ActiveOf(payload)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_active")
		writeSCIMError(w, r, err)
		return
	}
	if !hasActive {
		active = true
	}

	displayName := extractDisplayName(payload, flat)
	if len(displayName) > maxDisplayLen {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_display_name")
		writeSCIMError(w, r, scim.Bad(scim.InvalidValue, "displayName exceeds maximum length"))
		return
	}

	reqHash := hashCanonicalRequest(http.MethodPost, "/scim/v2/Users", rawBody)
	var releaseIdem func()
	if hasIdem {
		entry, hit, release, conflict := h.beginIdempotency(r.Context(), p.AccountID, http.MethodPost, "/scim/v2/Users", idemKey, reqHash)
		if conflict {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "idempotency_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, "", "Idempotency-Key was previously used with a different request payload"))
			return
		}
		if hit {
			h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "create_idempotent_replay")
			writeRawSCIMResponse(w, entry.statusCode, entry.location, entry.body)
			return
		}
		if release == nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "request_canceled")
			writeSCIMError(w, r, scim.Err(http.StatusRequestTimeout, "", "request canceled"))
			return
		}
		releaseIdem = release
		defer releaseIdem()
	}

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	status := statusActive
	if !active {
		status = statusDisabled
	}
	var dispPtr *string
	if displayName != "" {
		d := displayName
		dispPtr = &d
	}

	createdUser := corestore.User{
		ID:          corestore.NewULID(),
		Email:       email,
		DisplayName: dispPtr,
		AuthType:    authTypeSSO,
		Status:      status,
		CreatedAt:   now,
	}

	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		var existingCount int64
		if err := tx.Table("users").Where("LOWER(email) = ?", email).Count(&existingCount).Error; err != nil {
			return fmt.Errorf("scim/users: check duplicate userName: %w", err)
		}
		if existingCount > 0 {
			return scim.Err(http.StatusConflict, scim.Uniqueness, "a user with that userName already exists")
		}

		if err := tx.Create(&createdUser).Error; err != nil {
			if isUniqueConstraintError(err) {
				return scim.Err(http.StatusConflict, scim.Uniqueness, "a user with that userName already exists")
			}
			return fmt.Errorf("scim/users: insert user: %w", err)
		}

		membership := corestore.Membership{
			ID:        corestore.NewULID(),
			AccountID: p.AccountID,
			UserID:    createdUser.ID,
			CreatedAt: now,
		}
		if err := tx.Create(&membership).Error; err != nil {
			return fmt.Errorf("scim/users: insert membership: %w", err)
		}

		if err := h.appendAuditTx(tx, p.AccountID, p.Subject, auditActionUserCreated, "user:"+createdUser.ID, "allow", now); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		var scimErr *scim.Error
		if errors.As(txErr, &scimErr) {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "create_conflict")
			writeSCIMError(w, r, scimErr)
			return
		}
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "create_error")
		writeInternalSCIMError(w, r)
		return
	}

	scimResp := toSCIMUser(createdUser)
	location := "/scim/v2/Users/" + trimFixedID(createdUser.ID)
	encoded, err := json.Marshal(scimResp)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "encode_error")
		writeInternalSCIMError(w, r)
		return
	}

	if hasIdem {
		h.storeIdempotency(p.AccountID, http.MethodPost, "/scim/v2/Users", idemKey, idempotencyEntry{
			requestHash: reqHash,
			statusCode:  http.StatusCreated,
			location:    location,
			body:        encoded,
			expiresAt:   now.Add(idempotencyTTL),
		})
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "create_ok")
	writeRawSCIMResponse(w, http.StatusCreated, location, encoded)
}

// ScimGetUser implements GET /scim/v2/Users/{id} scoped to the caller's tenant.
func (h *Handler) ScimGetUser(w http.ResponseWriter, r *http.Request, id string) {
	p, ok := h.authorize(w, r, "scimGetUser")
	if !ok {
		return
	}

	userID := trimFixedID(id)
	if userID == "" {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "not_found")
		writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
		return
	}

	var row corestore.User
	found := false
	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		var rows []corestore.User
		err := tx.Table("users AS u").
			Select("u.id, u.email, u.display_name, u.auth_type, u.idp, u.idp_subject, u.status, u.created_at").
			Joins("INNER JOIN memberships AS m ON m.user_id = u.id").
			Where("m.account_id = ? AND u.id = ?", p.AccountID, userID).
			Limit(1).
			Scan(&rows).Error
		if err != nil {
			return fmt.Errorf("scim/users: get user: %w", err)
		}
		if len(rows) > 0 {
			row = rows[0]
			found = true
		}
		return nil
	})
	if txErr != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "get_error")
		writeInternalSCIMError(w, r)
		return
	}
	if !found {
		h.handleMissingOrCrossTenant(w, r, p, "scimGetUser", userID)
		return
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "get_ok")
	writeSCIMJSON(w, r, http.StatusOK, "", toSCIMUser(row))
}

// ScimPatchUser implements PATCH /scim/v2/Users/{id} using `ssokit/scim.ApplyPatch`,
// `ssokit/scim.Flatten`, and `ssokit/scim.ActiveOf`. Setting `active: false`
// atomically disables the user, revokes active sessions, deletes tenant grants
// and Casbin `g` rows, and records a hash-chained audit row before reloading
// Casbin policy post-commit.
func (h *Handler) ScimPatchUser(w http.ResponseWriter, r *http.Request, id string, params gen.ScimPatchUserParams) {
	p, ok := h.authorize(w, r, "scimPatchUser")
	if !ok {
		return
	}

	userID := trimFixedID(id)
	if userID == "" {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "not_found")
		writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
		return
	}

	idemKey, hasIdem, validIdem := extractIdempotencyKey(r, params.IdempotencyKey)
	if !validIdem {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_idempotency_key")
		writeSCIMError(w, r, scim.Bad(scim.InvalidValue, "Idempotency-Key must be 1 to 128 printable ASCII characters"))
		return
	}

	rawBody, err := readBoundedBody(w, r, maxSCIMBodyBytes)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_body")
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeSCIMError(w, r, scim.Err(http.StatusRequestEntityTooLarge, scim.InvalidSyntax, "request body exceeds maximum allowed size"))
			return
		}
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "unable to read request body"))
		return
	}

	var rawObj map[string]any
	if err := decodeJSONObject(rawBody, &rawObj); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_syntax")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "request body must be a valid JSON object"))
		return
	}
	if err := validateOptionalSchemas(rawObj, scim.SchemaPatchOp); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_schemas")
		writeSCIMError(w, r, err)
		return
	}

	var patchOp scim.PatchOp
	if err := json.Unmarshal(rawBody, &patchOp); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_syntax")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "request body is not a valid SCIM PatchOp"))
		return
	}
	if len(patchOp.Operations) == 0 {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_syntax")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "a PATCH names at least one operation"))
		return
	}
	if err := validatePatchUserNameOps(patchOp.Operations); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_username")
		writeSCIMError(w, r, err)
		return
	}

	targetPath := "/scim/v2/Users/" + userID
	reqHash := hashCanonicalRequest(http.MethodPatch, targetPath, rawBody)
	var releaseIdem func()
	if hasIdem {
		entry, hit, release, conflict := h.beginIdempotency(r.Context(), p.AccountID, http.MethodPatch, targetPath, idemKey, reqHash)
		if conflict {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "idempotency_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, "", "Idempotency-Key was previously used with a different request payload"))
			return
		}
		if hit {
			h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "patch_idempotent_replay")
			writeRawSCIMResponse(w, entry.statusCode, entry.location, entry.body)
			return
		}
		if release == nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "request_canceled")
			writeSCIMError(w, r, scim.Err(http.StatusRequestTimeout, "", "request canceled"))
			return
		}
		releaseIdem = release
		defer releaseIdem()
	}

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	var updatedUser corestore.User
	found := false
	casbinChanged := false

	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		var rows []corestore.User
		err := tx.Table("users AS u").
			Select("u.id, u.email, u.display_name, u.auth_type, u.idp, u.idp_subject, u.status, u.created_at").
			Joins("INNER JOIN memberships AS m ON m.user_id = u.id").
			Where("m.account_id = ? AND u.id = ?", p.AccountID, userID).
			Limit(1).
			Scan(&rows).Error
		if err != nil {
			return fmt.Errorf("scim/users: load user for patch: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		found = true
		current := rows[0]

		oldEmail := normalizeEmail(current.Email)
		oldDisplay := derefTrim(current.DisplayName)
		oldActive := isStatusActive(current.Status)

		resMap := userToPatchMap(current)
		if err := scim.ApplyPatch(resMap, patchOp.Operations); err != nil {
			return err
		}

		flat := scim.Flatten(resMap)
		newEmail, err := extractPatchedEmail(resMap, flat, oldEmail)
		if err != nil {
			return err
		}

		newActive, hasActive, err := scim.ActiveOf(resMap)
		if err != nil {
			return err
		}
		if !hasActive {
			newActive = oldActive
		}

		newDisplay := extractPatchedDisplayName(resMap, flat, oldDisplay)
		if len(newDisplay) > maxDisplayLen {
			return scim.Bad(scim.InvalidValue, "displayName exceeds maximum length")
		}

		emailChanged := newEmail != oldEmail
		displayChanged := newDisplay != oldDisplay
		explicitActive := patchExplicitlySetsActive(patchOp.Operations)
		explicitDeactivate := explicitActive && hasActive && !newActive
		deactivating := (oldActive && !newActive) || explicitDeactivate
		reactivating := newActive && !oldActive

		var otherTenantCount int64
		if err := tx.Table("memberships").
			Where("user_id = ? AND account_id <> ?", userID, p.AccountID).
			Count(&otherTenantCount).Error; err != nil {
			return fmt.Errorf("scim/users: count sibling tenant memberships: %w", err)
		}

		if otherTenantCount > 0 {
			if emailChanged {
				return scim.Err(http.StatusConflict, scimTypeMutability, "cannot modify userName on a multi-tenant user from a single-tenant SCIM endpoint")
			}
			if displayChanged {
				return scim.Err(http.StatusConflict, scimTypeMutability, "cannot modify displayName on a multi-tenant user from a single-tenant SCIM endpoint")
			}
			if reactivating {
				return scim.Err(http.StatusConflict, scimTypeMutability, "cannot modify global status on a multi-tenant user from a single-tenant SCIM endpoint")
			}

			auditAction := auditActionUserUpdated
			if deactivating {
				if err := h.ensureNotLastOwnerTx(tx, p.AccountID, userID); err != nil {
					return err
				}
				if err := tx.Table("sessions").
					Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", p.AccountID, userID).
					Update("revoked_at", now).Error; err != nil {
					return fmt.Errorf("scim/users: revoke sessions on tenant deactivate: %w", err)
				}
				if err := tx.Table("push_tokens").
					Where("account_id = ? AND user_id = ?", p.AccountID, userID).
					Delete(&corestore.PushToken{}).Error; err != nil {
					return fmt.Errorf("scim/users: delete push tokens on tenant deactivate: %w", err)
				}
				if err := tx.Table("grants").
					Where("account_id = ? AND user_id = ?", p.AccountID, userID).
					Delete(&corestore.Grant{}).Error; err != nil {
					return fmt.Errorf("scim/users: revoke grants on tenant deactivate: %w", err)
				}
				casbinRes := tx.Table((corestore.CasbinRule{}).TableName()).
					Where("ptype = ? AND v0 = ? AND v2 = ?", "g", enforcer.SubjectForUser(userID), enforcer.DomainForAccount(p.AccountID)).
					Delete(&corestore.CasbinRule{})
				if casbinRes.Error != nil {
					return fmt.Errorf("scim/users: revoke casbin groupings on tenant deactivate: %w", casbinRes.Error)
				}
				if casbinRes.RowsAffected > 0 {
					casbinChanged = true
				}
				if err := tx.Table("memberships").
					Where("account_id = ? AND user_id = ?", p.AccountID, userID).
					Delete(&corestore.Membership{}).Error; err != nil {
					return fmt.Errorf("scim/users: delete membership on tenant deactivate: %w", err)
				}
				auditAction = auditActionUserDisabled
			}

			if err := h.appendAuditTx(tx, p.AccountID, p.Subject, auditAction, "user:"+userID, "allow", now); err != nil {
				return err
			}

			updatedUser = current
			if deactivating {
				updatedUser.Status = statusDisabled
			}
			return nil
		}

		if deactivating {
			if err := h.ensureNotLastOwnerTx(tx, p.AccountID, userID); err != nil {
				return err
			}
		}

		if emailChanged {
			var dupCount int64
			if err := tx.Table("users").Where("LOWER(email) = ? AND id <> ?", newEmail, userID).Count(&dupCount).Error; err != nil {
				return fmt.Errorf("scim/users: check duplicate email on patch: %w", err)
			}
			if dupCount > 0 {
				return scim.Err(http.StatusConflict, scim.Uniqueness, "a user with that userName already exists")
			}
		}

		newStatus := current.Status
		switch {
		case reactivating:
			newStatus = statusActive
		case deactivating:
			newStatus = statusDisabled
		}
		var dispVal any
		if newDisplay != "" {
			dispVal = newDisplay
		} else {
			dispVal = nil
		}

		if err := tx.Table("users").
			Where("id = ?", userID).
			Updates(map[string]any{
				"email":        newEmail,
				"display_name": dispVal,
				"status":       newStatus,
			}).Error; err != nil {
			if isUniqueConstraintError(err) {
				return scim.Err(http.StatusConflict, scim.Uniqueness, "a user with that userName already exists")
			}
			return fmt.Errorf("scim/users: update user: %w", err)
		}

		auditAction := auditActionUserUpdated
		if deactivating {
			if err := tx.Table("sessions").
				Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", p.AccountID, userID).
				Update("revoked_at", now).Error; err != nil {
				return fmt.Errorf("scim/users: revoke sessions on deactivate: %w", err)
			}
			if err := tx.Table("grants").
				Where("account_id = ? AND user_id = ?", p.AccountID, userID).
				Delete(&corestore.Grant{}).Error; err != nil {
				return fmt.Errorf("scim/users: revoke grants on deactivate: %w", err)
			}
			casbinRes := tx.Table((corestore.CasbinRule{}).TableName()).
				Where("ptype = ? AND v0 = ? AND v2 = ?", "g", enforcer.SubjectForUser(userID), enforcer.DomainForAccount(p.AccountID)).
				Delete(&corestore.CasbinRule{})
			if casbinRes.Error != nil {
				return fmt.Errorf("scim/users: revoke casbin groupings on deactivate: %w", casbinRes.Error)
			}
			if casbinRes.RowsAffected > 0 {
				casbinChanged = true
			}
			if oldActive || explicitDeactivate {
				auditAction = auditActionUserDisabled
			}
		}

		if err := h.appendAuditTx(tx, p.AccountID, p.Subject, auditAction, "user:"+userID, "allow", now); err != nil {
			return err
		}

		updatedUser = current
		updatedUser.Email = newEmail
		if newDisplay != "" {
			d := newDisplay
			updatedUser.DisplayName = &d
		} else {
			updatedUser.DisplayName = nil
		}
		updatedUser.Status = newStatus
		return nil
	})
	if txErr != nil {
		var scimErr *scim.Error
		if errors.As(txErr, &scimErr) {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "patch_rejected")
			writeSCIMError(w, r, scimErr)
			return
		}
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "patch_error")
		writeInternalSCIMError(w, r)
		return
	}
	if !found {
		h.handleMissingOrCrossTenant(w, r, p, "scimPatchUser", userID)
		return
	}

	// Reload Casbin policy and notify peer replicas strictly after transaction
	// commit to avoid single-conn SQLite pool deadlocks.
	if casbinChanged && h.enforcer != nil {
		_ = h.enforcer.ReloadPolicy(r.Context())
		_ = h.enforcer.NotifyChange(r.Context())
	}

	scimResp := toSCIMUser(updatedUser)
	encoded, err := json.Marshal(scimResp)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "encode_error")
		writeInternalSCIMError(w, r)
		return
	}

	if hasIdem {
		h.storeIdempotency(p.AccountID, http.MethodPatch, targetPath, idemKey, idempotencyEntry{
			requestHash: reqHash,
			statusCode:  http.StatusOK,
			body:        encoded,
			expiresAt:   now.Add(idempotencyTTL),
		})
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "patch_ok")
	writeRawSCIMResponse(w, http.StatusOK, "", encoded)
}

// ScimDeleteUser implements DELETE /scim/v2/Users/{id} atomically removing the
// tenant membership, grants, sessions, push tokens, and Casbin `g` rows, and
// removing (or disabling if referenced elsewhere) the `users` row when no sibling
// tenant memberships remain.
func (h *Handler) ScimDeleteUser(w http.ResponseWriter, r *http.Request, id string, params gen.ScimDeleteUserParams) {
	p, ok := h.authorize(w, r, "scimDeleteUser")
	if !ok {
		return
	}

	userID := trimFixedID(id)
	if userID == "" {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "not_found")
		writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
		return
	}

	idemKey, hasIdem, validIdem := extractIdempotencyKey(r, params.IdempotencyKey)
	if !validIdem {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_idempotency_key")
		writeSCIMError(w, r, scim.Bad(scim.InvalidValue, "Idempotency-Key must be 1 to 128 printable ASCII characters"))
		return
	}

	targetPath := "/scim/v2/Users/" + userID
	reqHash := hashCanonicalRequest(http.MethodDelete, targetPath, nil)
	var releaseIdem func()
	if hasIdem {
		_, hit, release, conflict := h.beginIdempotency(r.Context(), p.AccountID, http.MethodDelete, targetPath, idemKey, reqHash)
		if conflict {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "idempotency_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, "", "Idempotency-Key was previously used with a different request payload"))
			return
		}
		if hit {
			h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "delete_idempotent_replay")
			writeNoContent(w)
			return
		}
		if release == nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "request_canceled")
			writeSCIMError(w, r, scim.Err(http.StatusRequestTimeout, "", "request canceled"))
			return
		}
		releaseIdem = release
		defer releaseIdem()
	}

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	found := false
	casbinChanged := false

	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		var memberCount int64
		if err := tx.Table("memberships").
			Where("account_id = ? AND user_id = ?", p.AccountID, userID).
			Count(&memberCount).Error; err != nil {
			return fmt.Errorf("scim/users: check membership for delete: %w", err)
		}
		if memberCount == 0 {
			return nil
		}
		found = true

		if err := h.ensureNotLastOwnerTx(tx, p.AccountID, userID); err != nil {
			return err
		}

		if err := tx.Table("grants").
			Where("account_id = ? AND user_id = ?", p.AccountID, userID).
			Delete(&corestore.Grant{}).Error; err != nil {
			return fmt.Errorf("scim/users: delete grants: %w", err)
		}
		casbinRes := tx.Table((corestore.CasbinRule{}).TableName()).
			Where("ptype = ? AND v0 = ? AND v2 = ?", "g", enforcer.SubjectForUser(userID), enforcer.DomainForAccount(p.AccountID)).
			Delete(&corestore.CasbinRule{})
		if casbinRes.Error != nil {
			return fmt.Errorf("scim/users: delete casbin groupings: %w", casbinRes.Error)
		}
		if casbinRes.RowsAffected > 0 {
			casbinChanged = true
		}

		if err := tx.Table("push_tokens").
			Where("account_id = ? AND user_id = ?", p.AccountID, userID).
			Delete(&corestore.PushToken{}).Error; err != nil {
			return fmt.Errorf("scim/users: delete push tokens: %w", err)
		}
		if err := tx.Table("sessions").
			Where("account_id = ? AND user_id = ?", p.AccountID, userID).
			Delete(&corestore.Session{}).Error; err != nil {
			return fmt.Errorf("scim/users: delete sessions: %w", err)
		}
		if err := tx.Table("memberships").
			Where("account_id = ? AND user_id = ?", p.AccountID, userID).
			Delete(&corestore.Membership{}).Error; err != nil {
			return fmt.Errorf("scim/users: delete membership: %w", err)
		}

		var remaining int64
		if err := tx.Table("memberships").
			Where("user_id = ?", userID).
			Count(&remaining).Error; err != nil {
			return fmt.Errorf("scim/users: count remaining memberships: %w", err)
		}
		if remaining == 0 {
			if err := tx.Exec("SAVEPOINT sp_scim_delete_user").Error; err != nil {
				return fmt.Errorf("scim/users: savepoint delete user: %w", err)
			}
			delErr := tx.Table("users").Where("id = ?", userID).Delete(&corestore.User{}).Error
			if delErr != nil {
				_ = tx.Exec("ROLLBACK TO SAVEPOINT sp_scim_delete_user").Error
				_ = tx.Exec("RELEASE SAVEPOINT sp_scim_delete_user").Error
				if !isMembershipFKError(delErr) {
					if err := tx.Table("users").Where("id = ?", userID).Update("status", statusDisabled).Error; err != nil {
						return fmt.Errorf("scim/users: fallback disable user: %w", err)
					}
				}
			} else {
				if err := tx.Exec("RELEASE SAVEPOINT sp_scim_delete_user").Error; err != nil {
					return fmt.Errorf("scim/users: release savepoint delete user: %w", err)
				}
			}
		}

		if err := h.appendAuditTx(tx, p.AccountID, p.Subject, auditActionUserDeleted, "user:"+userID, "allow", now); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		var scimErr *scim.Error
		if errors.As(txErr, &scimErr) {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "delete_rejected")
			writeSCIMError(w, r, scimErr)
			return
		}
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "delete_error")
		writeInternalSCIMError(w, r)
		return
	}
	if !found {
		h.handleMissingOrCrossTenant(w, r, p, "scimDeleteUser", userID)
		return
	}

	if casbinChanged && h.enforcer != nil {
		_ = h.enforcer.ReloadPolicy(r.Context())
		_ = h.enforcer.NotifyChange(r.Context())
	}

	if hasIdem {
		h.storeIdempotency(p.AccountID, http.MethodDelete, targetPath, idemKey, idempotencyEntry{
			requestHash: reqHash,
			statusCode:  http.StatusNoContent,
			expiresAt:   now.Add(idempotencyTTL),
		})
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "delete_ok")
	writeNoContent(w)
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, opName string) (enforcer.Principal, bool) {
	ctx := r.Context()
	p, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(p.Subject) == "" || strings.TrimSpace(p.AccountID) == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return enforcer.Principal{}, false
	}

	// Enforce explicit target account header/query selector isolation even when
	// Handler is mounted without enforcer.Middleware.
	if targetAcct := requestedTargetAccount(r); targetAcct != "" {
		if !matchesPrincipalAccount(p, targetAcct) {
			h.recordRefusalAudit(ctx, p, opName, "cross_tenant", http.StatusNotFound)
			h.logEvent(ctx, slog.LevelWarn, p.AccountID, "cross_tenant_denied")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
			return enforcer.Principal{}, false
		}
	}

	if !h.skipHandlerEnforce {
		if h.enforcer == nil {
			h.logEvent(ctx, slog.LevelError, p.AccountID, "enforcer_unavailable")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, errors.New("authorization service unavailable"))
			return enforcer.Principal{}, false
		}
		allowed, err := h.enforcer.Enforce(ctx, p.Subject, p.Domain(), scimAuthzObj, scimAuthzAct)
		if err != nil {
			h.logEvent(ctx, slog.LevelError, p.AccountID, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, errors.New("authorization evaluation failed"))
			return enforcer.Principal{}, false
		}
		if !allowed {
			h.recordRefusalAudit(ctx, p, opName, "forbidden", http.StatusForbidden)
			h.logEvent(ctx, slog.LevelWarn, p.AccountID, "forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("insufficient permissions"))
			return enforcer.Principal{}, false
		}
	}

	return p, true
}

func (h *Handler) handleMissingOrCrossTenant(w http.ResponseWriter, r *http.Request, p enforcer.Principal, opName, userID string) {
	ctx := r.Context()
	if h.userExistsGlobally(ctx, userID) {
		h.recordRefusalAudit(ctx, p, opName, "cross_tenant", http.StatusNotFound)
		h.logEvent(ctx, slog.LevelWarn, p.AccountID, "cross_tenant_not_found")
	} else {
		h.logEvent(ctx, slog.LevelWarn, p.AccountID, "not_found")
	}
	// Identical 404 body for both missing and foreign-tenant IDs (no existence leak).
	writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
}

func (h *Handler) userExistsGlobally(ctx context.Context, userID string) bool {
	var count int64
	if err := h.db.WithContext(ctx).Table("users").Where("id = ?", userID).Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

func (h *Handler) recordRefusalAudit(ctx context.Context, p enforcer.Principal, opName, reason string, status int) {
	if h.auditor == nil {
		return
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: p.AccountID,
		Actor:     sanitizeAuditActor(p.Subject),
		Obj:       scimAuthzObj,
		Act:       scimAuthzAct,
		Operation: opName,
		Target:    scimAuthzObj,
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	})
}

func (h *Handler) runTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if h.isPostgres && accountID != "" {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return fmt.Errorf("scim/users: set account context: %w", err)
			}
		}
		return fn(tx)
	})
}

// AccountAdvisoryLockKey returns the transaction-scoped PostgreSQL advisory
// lock key (`pg_advisory_xact_lock`) for account-level owner/member mutations.
// It uses the exact same FNV-1a `"hugo:accounts:acct:" + accountID` key as
// `internal/cloud/api/accounts` (`RemoveMember` / `UpdateMemberRole`) so
// concurrent SCIM and Accounts API owner removals serialize on one lock.
func AccountAdvisoryLockKey(accountID string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("hugo:accounts:acct:"))
	_, _ = h.Write([]byte(trimFixedID(accountID)))
	return int64(h.Sum64())
}

func (h *Handler) ensureNotLastOwnerTx(tx *gorm.DB, accountID, userID string) error {
	if h.isPostgres {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", AccountAdvisoryLockKey(accountID)).Error; err != nil {
			return fmt.Errorf("scim/users: lock account owners: %w", err)
		}
	}

	casbinTable := (corestore.CasbinRule{}).TableName()
	domain := enforcer.DomainForAccount(accountID)

	var targetOwnerCount int64
	if err := tx.Table("grants").
		Where("account_id = ? AND user_id = ? AND LOWER(role) = ?", accountID, userID, roleOwner).
		Count(&targetOwnerCount).Error; err != nil {
		return fmt.Errorf("scim/users: check target owner grant: %w", err)
	}
	if targetOwnerCount == 0 {
		var casbinOwnerCount int64
		if err := tx.Table(casbinTable).
			Where("ptype = ? AND v0 = ? AND LOWER(v1) = ? AND v2 = ?",
				"g", enforcer.SubjectForUser(userID), casbinOwnerSub, domain).
			Count(&casbinOwnerCount).Error; err != nil {
			return fmt.Errorf("scim/users: check target owner casbin grouping: %w", err)
		}
		if casbinOwnerCount == 0 {
			return nil
		}
	}

	var otherActiveOwners int64
	if err := tx.Table("memberships AS m").
		Joins("INNER JOIN users AS u ON u.id = m.user_id").
		Where("m.account_id = ? AND m.user_id <> ? AND LOWER(u.status) = ?", accountID, userID, statusActive).
		Where(
			"(EXISTS (SELECT 1 FROM grants AS g WHERE g.account_id = m.account_id AND g.user_id = m.user_id AND LOWER(g.role) = ?) "+
				"OR EXISTS (SELECT 1 FROM "+casbinTable+" AS cr WHERE cr.ptype = ? AND cr.v0 = (CAST(? AS TEXT) || TRIM(m.user_id)) AND LOWER(cr.v1) = ? AND cr.v2 = ?))",
			roleOwner, "g", enforcer.UserSubjectPrefix, casbinOwnerSub, domain,
		).
		Distinct("m.user_id").
		Count(&otherActiveOwners).Error; err != nil {
		return fmt.Errorf("scim/users: count other active owners: %w", err)
	}
	if otherActiveOwners == 0 {
		return scim.Err(http.StatusConflict, scimTypeMutability, "cannot delete or deactivate the last active account owner")
	}
	return nil
}

func (h *Handler) appendAuditTx(tx *gorm.DB, accountID, actor, action, target, outcome string, at time.Time) error {
	if !h.hasAuditTable {
		return nil
	}
	acct := trimFixedID(accountID)
	if acct == "" {
		return nil
	}
	if h.isPostgres {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+acct).Error; err != nil {
			return fmt.Errorf("scim/users: lock audit chain: %w", err)
		}
	}

	var tip struct {
		ID   string `gorm:"column:id"`
		Hash string `gorm:"column:hash"`
	}
	prevID := ""
	hashPrev := approvals.GenesisHash
	tipErr := tx.Table("audit_events").
		Select("id, hash").
		Where("account_id = ?", acct).
		Order("id DESC").
		Limit(1).
		Take(&tip).Error
	switch {
	case errors.Is(tipErr, gorm.ErrRecordNotFound):
	case tipErr != nil:
		return fmt.Errorf("scim/users: read audit chain tip: %w", tipErr)
	default:
		prevID = trimFixedID(tip.ID)
		hashPrev = tip.Hash
	}

	if at.IsZero() {
		at = h.clock.Now()
	}
	at = at.UTC().Truncate(time.Microsecond)

	id, err := approvals.NextMonotonicULID(at, prevID)
	if err != nil {
		return fmt.Errorf("scim/users: next audit ulid: %w", err)
	}

	kind := auditKindSCIM
	t := target
	row := approvals.AuditEvent{
		ID:        id,
		AccountID: acct,
		At:        at,
		Actor:     sanitizeAuditActor(actor),
		Action:    action,
		Kind:      &kind,
		Target:    &t,
		Outcome:   outcome,
		HashPrev:  hashPrev,
	}
	row.Hash = approvals.ComputeAuditHash(hashPrev, row)
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("scim/users: insert audit event: %w", err)
	}
	return nil
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", trimFixedID(accountID)),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func (h *Handler) beginIdempotency(ctx context.Context, accountID, method, target, key, reqHash string) (idempotencyEntry, bool, func(), bool) {
	k := idempotencyKey{
		accountID: accountID,
		method:    method,
		target:    target,
		key:       key,
	}
	for {
		now := h.clock.Now().UTC()
		h.idemMu.Lock()
		if entry, exists := h.idempotency[k]; exists {
			if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
				delete(h.idempotency, k)
			} else {
				h.idemMu.Unlock()
				if entry.requestHash != reqHash {
					return idempotencyEntry{}, false, nil, true
				}
				return entry, true, nil, false
			}
		}
		if inflight, waiting := h.idemInflight[k]; waiting {
			done := inflight.done
			h.idemMu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return idempotencyEntry{}, false, nil, false
			}
		}
		call := &idemCall{done: make(chan struct{})}
		h.idemInflight[k] = call
		h.idemMu.Unlock()
		release := func() {
			h.idemMu.Lock()
			delete(h.idemInflight, k)
			h.idemMu.Unlock()
			close(call.done)
		}
		return idempotencyEntry{}, false, release, false
	}
}

func (h *Handler) storeIdempotency(accountID, method, target, key string, entry idempotencyEntry) {
	now := h.clock.Now().UTC()
	h.idemMu.Lock()
	defer h.idemMu.Unlock()
	if len(h.idempotency) > 4096 {
		for k, v := range h.idempotency {
			if !v.expiresAt.IsZero() && !now.Before(v.expiresAt) {
				delete(h.idempotency, k)
			}
		}
	}
	h.idempotency[idempotencyKey{
		accountID: accountID,
		method:    method,
		target:    target,
		key:       key,
	}] = entry
}

func buildFilterSQL(attr, val string) (string, []any, error) {
	if strings.TrimSpace(attr) == "" {
		return "", nil, nil
	}
	// Strip optional core user URN prefix before matching attribute name.
	lowerAttr := strings.ToLower(strings.TrimSpace(attr))
	lowerAttr = strings.TrimPrefix(lowerAttr, strings.ToLower(scim.SchemaUser)+":")

	switch lowerAttr {
	case "username", "mail", "email", "emails", "emails.value":
		target := strings.ToLower(strings.TrimSpace(val))
		if target == "" {
			return "1 = 0", nil, nil
		}
		return "LOWER(u.email) = ?", []any{target}, nil
	case "displayname":
		target := strings.ToLower(strings.TrimSpace(val))
		if target == "" {
			return "1 = 0", nil, nil
		}
		return "u.display_name IS NOT NULL AND LOWER(u.display_name) = ?", []any{target}, nil
	case "externalid":
		target := strings.TrimSpace(val)
		if target == "" {
			return "1 = 0", nil, nil
		}
		return "u.idp_subject IS NOT NULL AND u.idp_subject = ?", []any{target}, nil
	case "id":
		target := trimFixedID(val)
		if target == "" {
			return "1 = 0", nil, nil
		}
		return "u.id = ?", []any{target}, nil
	case "active":
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "true":
			return "LOWER(u.status) = ?", []any{statusActive}, nil
		case "false":
			return "LOWER(u.status) <> ?", []any{statusActive}, nil
		default:
			return "", nil, scim.Bad(scim.InvalidFilter, "active filter value must be \"true\" or \"false\"")
		}
	default:
		return "", nil, scim.Bad(scim.InvalidFilter, "unsupported filter attribute %q", attr)
	}
}

func toSCIMUser(u corestore.User) gen.ScimUser {
	id := trimFixedID(u.ID)
	email := normalizeEmail(u.Email)
	created := u.CreatedAt.UTC()
	location := "/scim/v2/Users/" + id

	workType := "work"
	primary := true
	emails := []gen.ScimEmail{
		{
			Value:   email,
			Type:    &workType,
			Primary: &primary,
		},
	}

	out := gen.ScimUser{
		Schemas:  []string{scim.SchemaUser},
		Id:       id,
		UserName: email,
		Emails:   &emails,
		Active:   isStatusActive(u.Status),
		Meta: &gen.ScimMeta{
			ResourceType: "User",
			Created:      &created,
			LastModified: &created,
			Location:     &location,
		},
	}

	if disp := derefTrim(u.DisplayName); disp != "" {
		out.DisplayName = &disp
		formatted := disp
		out.Name = &gen.ScimName{Formatted: &formatted}
	}
	if sub := derefTrim(u.IDPSubject); sub != "" {
		out.ExternalId = &sub
	}
	return out
}

func userToPatchMap(u corestore.User) map[string]any {
	email := normalizeEmail(u.Email)
	m := map[string]any{
		"schemas":  []any{scim.SchemaUser},
		"id":       trimFixedID(u.ID),
		"userName": email,
		"emails": []any{
			map[string]any{
				"value":   email,
				"type":    "work",
				"primary": true,
			},
		},
		"active": isStatusActive(u.Status),
	}
	if disp := derefTrim(u.DisplayName); disp != "" {
		m["displayName"] = disp
		m["name"] = map[string]any{"formatted": disp}
	}
	return m
}

func extractCreateEmail(flat map[string]string) (string, error) {
	for _, key := range []string{"username", "mail", "email", "emails"} {
		if raw := strings.TrimSpace(flat[key]); raw != "" {
			return validateEmail(raw)
		}
	}
	return "", scim.Bad(scim.InvalidValue, "userName is required and must be a valid email address")
}

func stripCoreUserURN(attr string) string {
	trimmed := strings.TrimSpace(attr)
	prefix := scim.SchemaUser + ":"
	if len(trimmed) >= len(prefix) && strings.EqualFold(trimmed[:len(prefix)], prefix) {
		return strings.TrimSpace(trimmed[len(prefix):])
	}
	return trimmed
}

func validateUserNameValue(v any) error {
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return scim.Bad(scim.InvalidValue, "userName is required and must be a non-empty string")
	}
	return nil
}

func validatePatchUserNameOps(ops []scim.PatchOperation) error {
	for _, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		path := stripCoreUserURN(op.Path)
		if strings.EqualFold(path, "username") {
			if kind == "remove" {
				return scim.Bad(scim.InvalidValue, "userName is required and cannot be removed")
			}
			if kind == "add" || kind == "replace" {
				if err := validateUserNameValue(op.Value); err != nil {
					return err
				}
			}
			continue
		}
		if path == "" && (kind == "add" || kind == "replace") {
			obj, ok := op.Value.(map[string]any)
			if !ok {
				continue
			}
			for k, v := range obj {
				if strings.EqualFold(stripCoreUserURN(k), "username") {
					if err := validateUserNameValue(v); err != nil {
						return err
					}
				}
				if strings.EqualFold(strings.TrimSpace(k), scim.SchemaUser) {
					if nested, ok := v.(map[string]any); ok {
						for nk, nv := range nested {
							if strings.EqualFold(stripCoreUserURN(nk), "username") {
								if err := validateUserNameValue(nv); err != nil {
									return err
								}
							}
						}
					}
				}
			}
		}
	}
	return nil
}

func lookupRawAttr(m map[string]any, name string) (any, bool) {
	for k, v := range m {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return nil, false
}

func patchExplicitlySetsActive(ops []scim.PatchOperation) bool {
	for _, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		if kind != "add" && kind != "replace" {
			continue
		}
		path := stripCoreUserURN(op.Path)
		if strings.EqualFold(path, "active") {
			return true
		}
		if path == "" {
			obj, ok := op.Value.(map[string]any)
			if !ok {
				continue
			}
			for k, v := range obj {
				if strings.EqualFold(stripCoreUserURN(k), "active") {
					return true
				}
				if strings.EqualFold(strings.TrimSpace(k), scim.SchemaUser) {
					if nested, ok := v.(map[string]any); ok {
						for nk := range nested {
							if strings.EqualFold(stripCoreUserURN(nk), "active") {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

func extractPatchedEmail(resMap map[string]any, flat map[string]string, oldEmail string) (string, error) {
	rawUserName, hasUserName := lookupRawAttr(resMap, "userName")
	if !hasUserName {
		return "", scim.Bad(scim.InvalidValue, "userName is required and cannot be removed")
	}
	if err := validateUserNameValue(rawUserName); err != nil {
		return "", err
	}
	userName, err := validateEmail(rawUserName.(string))
	if err != nil {
		return "", err
	}

	primaryEmail := normalizeEmail(flat["emails"])
	if primaryEmail == "" {
		primaryEmail = normalizeEmail(flat["email"])
	}
	if primaryEmail == "" {
		primaryEmail = normalizeEmail(flat["mail"])
	}

	if userName != oldEmail {
		return userName, nil
	}
	if primaryEmail != "" && primaryEmail != oldEmail {
		return validateEmail(primaryEmail)
	}
	return userName, nil
}

func validateEmail(raw string) (string, error) {
	email := normalizeEmail(raw)
	if email == "" || len(email) > maxEmailLen {
		return "", scim.Bad(scim.InvalidValue, "userName must be a valid email address")
	}
	if strings.ContainsAny(email, " \t\r\n") {
		return "", scim.Bad(scim.InvalidValue, "userName must be a valid email address")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || !strings.EqualFold(addr.Address, email) {
		return "", scim.Bad(scim.InvalidValue, "userName must be a valid email address")
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") {
		return "", scim.Bad(scim.InvalidValue, "userName must be a valid email address")
	}
	return email, nil
}

func extractDisplayName(raw map[string]any, flat map[string]string) string {
	if disp := strings.TrimSpace(flat["displayname"]); disp != "" {
		return disp
	}
	if formatted := strings.TrimSpace(scim.Scalar(scim.Lookup(raw, "name.formatted"))); formatted != "" {
		return formatted
	}
	given := strings.TrimSpace(flat["givenname"])
	family := strings.TrimSpace(flat["familyname"])
	return strings.TrimSpace(strings.TrimSpace(given + " " + family))
}

func extractPatchedDisplayName(resMap map[string]any, flat map[string]string, oldDisplay string) string {
	disp := strings.TrimSpace(flat["displayname"])
	formatted := strings.TrimSpace(scim.Scalar(scim.Lookup(resMap, "name.formatted")))
	composed := strings.TrimSpace(strings.TrimSpace(flat["givenname"] + " " + flat["familyname"]))

	if disp != oldDisplay {
		if disp != "" {
			return disp
		}
		if formatted != "" && formatted != oldDisplay {
			return formatted
		}
		if composed != "" {
			return composed
		}
		return ""
	}
	if formatted != "" && formatted != oldDisplay {
		return formatted
	}
	if composed != "" && composed != oldDisplay {
		return composed
	}
	return disp
}

func validateOptionalSchemas(payload map[string]any, requiredURN string) error {
	raw, exists := payload["schemas"]
	if !exists || raw == nil {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return scim.Bad(scim.InvalidSyntax, "schemas must be an array of schema URIs")
	}
	foundRequired := requiredURN == "" || len(list) == 0
	for _, item := range list {
		s, ok := item.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return scim.Bad(scim.InvalidSyntax, "schemas must contain non-empty URI strings")
		}
		if requiredURN != "" && strings.EqualFold(strings.TrimSpace(s), requiredURN) {
			foundRequired = true
		}
	}
	if !foundRequired {
		return scim.Bad(scim.InvalidValue, "schemas must include %s", requiredURN)
	}
	return nil
}

func decodeJSONObject(body []byte, dst any) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("body must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

func readBoundedBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	if r.ContentLength > maxBytes {
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}
	limited := http.MaxBytesReader(w, r.Body, maxBytes)
	return io.ReadAll(limited)
}

func extractIdempotencyKey(r *http.Request, paramKey *gen.IdempotencyKey) (string, bool, bool) {
	raw := ""
	if paramKey != nil && *paramKey != "" {
		raw = *paramKey
	} else if r != nil {
		raw = r.Header.Get(httpx.HeaderIdempotencyKey)
	}
	if raw == "" {
		return "", false, true
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > httpx.MaxIdempotencyKeyLength {
		return "", true, false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c < 0x21 || c > 0x7e {
			return "", true, false
		}
	}
	return trimmed, true, true
}

func hashCanonicalRequest(method, target string, body []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(method))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(target))
	_, _ = h.Write([]byte{0})
	var canonical any
	if len(bytes.TrimSpace(body)) > 0 && json.Unmarshal(body, &canonical) == nil {
		if norm, err := json.Marshal(canonical); err == nil {
			_, _ = h.Write(norm)
			return hex.EncodeToString(h.Sum(nil))
		}
	}
	_, _ = h.Write(bytes.TrimSpace(body))
	return hex.EncodeToString(h.Sum(nil))
}

func requestedTargetAccount(r *http.Request) string {
	if r == nil {
		return ""
	}
	if v := strings.TrimSpace(r.Header.Get(enforcer.HeaderTargetAccount)); v != "" {
		return v
	}
	if r.URL != nil {
		q := r.URL.Query()
		if v := strings.TrimSpace(q.Get("account_id")); v != "" {
			return v
		}
		if v := strings.TrimSpace(q.Get("account")); v != "" {
			return v
		}
	}
	return ""
}

func matchesPrincipalAccount(p enforcer.Principal, target string) bool {
	t := strings.TrimSpace(target)
	if t == "" {
		return true
	}
	if strings.EqualFold(t, trimFixedID(p.AccountID)) {
		return true
	}
	if p.AccountSlug != "" && strings.EqualFold(t, strings.TrimSpace(p.AccountSlug)) {
		return true
	}
	return false
}

func sanitizeAuditActor(actor string) string {
	a := strings.TrimSpace(actor)
	if a == "" || strings.Contains(a, "@") {
		return "redacted"
	}
	return a
}

func writeSCIMError(w http.ResponseWriter, r *http.Request, err error) {
	kit.WriteError(w, r, err)
}

func writeInternalSCIMError(w http.ResponseWriter, r *http.Request) {
	traceID := ""
	if r != nil {
		traceID = httpx.TraceIDFromContext(r.Context())
	}
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusInternalServerError),
		Status:  http.StatusInternalServerError,
		Code:    httpx.CodeInternal,
		Detail:  "internal server error",
		TraceID: traceID,
	})
}

func writeSCIMJSON(w http.ResponseWriter, r *http.Request, status int, location string, body any) {
	encoded, err := json.Marshal(body)
	if err != nil {
		writeInternalSCIMError(w, r)
		return
	}
	writeRawSCIMResponse(w, status, location, encoded)
}

func writeRawSCIMResponse(w http.ResponseWriter, status int, location string, body []byte) {
	if w.Header().Get(buildinfo.HeaderVersion) == "" {
		w.Header().Set(buildinfo.HeaderVersion, buildinfo.FullVersion())
	}
	if w.Header().Get(buildinfo.HeaderCommit) == "" {
		w.Header().Set(buildinfo.HeaderCommit, buildinfo.ShortHash())
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", kit.ContentTypeSCIMJSON)
	if location != "" {
		w.Header().Set("Location", location)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeNoContent(w http.ResponseWriter) {
	if w.Header().Get(buildinfo.HeaderVersion) == "" {
		w.Header().Set(buildinfo.HeaderVersion, buildinfo.FullVersion())
	}
	if w.Header().Get(buildinfo.HeaderCommit) == "" {
		w.Header().Set(buildinfo.HeaderCommit, buildinfo.ShortHash())
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNoContent)
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "sqlstate 23505")
}

func isMembershipFKError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "memberships") &&
		(strings.Contains(msg, "foreign key") || strings.Contains(msg, "sqlstate 23503"))
}

func normalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func isStatusActive(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), statusActive)
}

func trimFixedID(s string) string {
	return strings.TrimSpace(s)
}

func derefTrim(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// scimUsersServer wraps a base gen.ServerInterface to serve the 5 SCIM 2.0
// Users operations while delegating every other operation to base.
type scimUsersServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all five SCIM 2.0 Users operations are
// served by h while every other operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newSCIMUsersServer(base, h, nil)
	s.resolve()
	return s
}

func newSCIMUsersServer(base gen.ServerInterface, h *Handler, a *app.App) *scimUsersServer {
	if prev, ok := base.(*scimUsersServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &scimUsersServer{handler: h, base: base, app: a}
}

func (s *scimUsersServer) resolve() {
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

func (s *scimUsersServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *scimUsersServer) ScimListUsers(w http.ResponseWriter, r *http.Request, params gen.ScimListUsersParams) {
	s.handler.ScimListUsers(w, r, params)
}

func (s *scimUsersServer) ScimCreateUser(w http.ResponseWriter, r *http.Request, params gen.ScimCreateUserParams) {
	s.handler.ScimCreateUser(w, r, params)
}

func (s *scimUsersServer) ScimGetUser(w http.ResponseWriter, r *http.Request, id string) {
	s.handler.ScimGetUser(w, r, id)
}

func (s *scimUsersServer) ScimPatchUser(w http.ResponseWriter, r *http.Request, id string, params gen.ScimPatchUserParams) {
	s.handler.ScimPatchUser(w, r, id, params)
}

func (s *scimUsersServer) ScimDeleteUser(w http.ResponseWriter, r *http.Request, id string, params gen.ScimDeleteUserParams) {
	s.handler.ScimDeleteUser(w, r, id, params)
}

// WireApp wires SCIM 2.0 Users provisioning (`scimListUsers`, `scimCreateUser`,
// `scimGetUser`, `scimPatchUser`, `scimDeleteUser`) into hugo-cloud's API App
// from `cmd/hugo-cloud/wire.go` whenever `core.store` is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return
	}

	var enf *enforcer.Enforcer
	if typed, ok := a.Enforcer.(*enforcer.Enforcer); ok && typed != nil {
		enf = typed
	}
	if enf == nil {
		if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if typed, ok := rawEnf.(*enforcer.Enforcer); ok {
				enf = typed
			}
		}
	}

	var auditChain *approvals.AuditChain
	if rawChain, ok := a.Repos.Lookup("audit.chain"); ok {
		if typed, ok := rawChain.(*approvals.AuditChain); ok && typed != nil {
			auditChain = typed
		}
	}
	if auditChain == nil {
		if appStore, err := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
			auditChain = appStore.AuditChain()
		}
	}

	var auditor enforcer.AuditRecorder
	if auditChain != nil {
		auditor = enforcer.NewAuditChainAdapter(auditChain)
	}

	handler, err := NewHandler(Config{
		Store:              store,
		Enforcer:           enf,
		SkipHandlerEnforce: enf != nil,
		Auditor:            auditor,
		Clock:              a.Clock,
		Logger:             a.Logger,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_handler_failed"),
			)
		}
		return
	}

	a.Repos.Register("auth.scim.users.handler", handler)

	srv := newSCIMUsersServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}
