// Package groups implements SCIM 2.0 Groups provisioning (RFC 7643 / RFC 7644)
// mapped to HUGO `grants` and Casbin `g` rows through `internal/authz/grants`
// (`grants.Apply` with `granted_by = sso:<idp>`) and `sso_group_mappings`
// validated by `directory.ScopePolicyChecker`, persisted across replicas in
// `scim_groups` / `scim_group_members`, under Casbin `(scim, admin)`
// enforcement (ticket AUTH-SCIM-GROUPS).
package groups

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
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ttec-digital-humanify/ssokit/link"
	"github.com/ttec-digital-humanify/ssokit/scim"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/grants"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for AUTH-SCIM-GROUPS.
	LogEvent = "auth.auth_scim_groups"

	scimAuthzObj       = "scim"
	scimAuthzAct       = "admin"
	scimTypeMutability = "mutability"

	statusActive   = "active"
	ownerRoleName  = "owner"
	casbinOwnerSub = "role:owner"

	defaultPageCount   = 50
	maxPageCount       = 200
	maxSCIMBodyBytes   = 64 << 10
	maxDisplayNameLen  = 256
	maxExternalIDLen   = 256
	idempotencyTTL     = 24 * time.Hour
	auditKindSCIM      = "scim"
	auditActionCreated = "scim.group.created"
	auditActionUpdated = "scim.group.updated"
	auditActionDeleted = "scim.group.deleted"
)

// Config configures a SCIM 2.0 Groups Handler.
type Config struct {
	// Store provides the dual-dialect (PostgreSQL 17 / SQLite) GORM handle for
	// `users`, `memberships`, `grants`, `sso_group_mappings`, `casbin_rule`,
	// `scim_groups`, and `scim_group_members`.
	Store *corestore.Store

	// Enforcer evaluates Casbin `(scim, admin)` when SkipHandlerEnforce is false
	// and is reloaded/notified after commit when membership changes update `g`
	// rows.
	Enforcer *enforcer.Enforcer

	// Syncer applies transactional `grants` + `casbin_rule` mutations via
	// `grants.Apply` and triggers post-commit reload/notify. When nil, a default
	// Syncer backed by Store and Enforcer is created.
	Syncer *grants.Syncer

	// ScopePolicy validates `sso_group_mappings` rows before turning them into
	// grants. When nil, `directory.DefaultScopePolicy()` is used.
	ScopePolicy *directory.ScopePolicyChecker

	// SkipHandlerEnforce disables duplicate handler-level Casbin evaluation when
	// `enforcer.Middleware` already enforces `(scim, admin)` on the router.
	// Fail-closed principal and tenant-isolation checks always remain active.
	SkipHandlerEnforce bool

	// Auditor persists refusal audit events (e.g. cross-tenant 404 or 403 deny)
	// with e-mail and foreign tenant details redacted.
	Auditor enforcer.AuditRecorder

	// Clock controls timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger emits structured `auth.auth_scim_groups` events without tokens,
	// secrets, passwords, message content, or e-mail addresses.
	Logger *slog.Logger
}

type scimGroupRow struct {
	ID               string    `gorm:"column:id;primaryKey;type:char(26)"`
	AccountID        string    `gorm:"column:account_id;not null;type:char(26)"`
	DisplayName      string    `gorm:"column:display_name;not null"`
	DisplayNameLower string    `gorm:"column:display_name_lower;not null"`
	ExternalID       string    `gorm:"column:external_id;not null"`
	FromMapping      bool      `gorm:"column:from_mapping;not null"`
	Deleted          bool      `gorm:"column:deleted;not null"`
	CreatedAt        time.Time `gorm:"column:created_at;not null"`
	LastModified     time.Time `gorm:"column:last_modified;not null"`
}

func (scimGroupRow) TableName() string { return "scim_groups" }

type scimGroupMemberRow struct {
	GroupID   string `gorm:"column:group_id;primaryKey;type:char(26)"`
	AccountID string `gorm:"column:account_id;not null;type:char(26)"`
	UserID    string `gorm:"column:user_id;primaryKey;type:char(26)"`
}

func (scimGroupMemberRow) TableName() string { return "scim_group_members" }

type scimGroupRecord struct {
	ID           string
	AccountID    string
	DisplayName  string
	ExternalID   string
	Members      map[string]struct{}
	CreatedAt    time.Time
	LastModified time.Time
	FromMapping  bool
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

type grantTuple struct {
	idp       string
	role      string
	scopeType string
	scopeID   string
}

type memberGrantPair struct {
	userID string
	tuple  grantTuple
}

// Handler serves the four SCIM 2.0 Group operations:
// `scimListGroups`, `scimCreateGroup`, `scimPatchGroup`, `scimDeleteGroup`.
// All group records, memberships, and deleted-mapping tombstones are persisted
// in the database (`scim_groups` / `scim_group_members`) so multiple API
// replicas and restarts share consistent state.
type Handler struct {
	store              *corestore.Store
	db                 *gorm.DB
	isPostgres         bool
	enforcer           *enforcer.Enforcer
	grantSyncer        *grants.Syncer
	scopePolicy        *directory.ScopePolicyChecker
	skipHandlerEnforce bool
	auditor            enforcer.AuditRecorder
	clock              ports.Clock
	logger             *slog.Logger

	// Lazy schema & audit-table readiness guarded by schemaMu so NewHandler and
	// WireApp never perform eager network/DB I/O during OpenLazy startup, and
	// transient DB errors retry cleanly on subsequent requests.
	schemaMu      sync.Mutex
	schemaReady   atomic.Bool
	hasAuditTable atomic.Bool

	acctMuLock sync.Mutex
	acctLocks  map[string]*sync.Mutex

	idemMu       sync.Mutex
	idempotency  map[idempotencyKey]idempotencyEntry
	idemInflight map[idempotencyKey]*idemCall
}

// NewHandler validates cfg and returns a SCIM 2.0 Groups Handler. Persistent
// schema setup (`scim_groups` / `scim_group_members`) and audit-table
// detection are deferred lazily until the first DB access so composition-root
// wiring (`WireApp` + `corestore.OpenLazy`) succeeds without eager DB I/O.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Store == nil || cfg.Store.DB() == nil {
		return nil, errors.New("scim/groups: core store must not be nil")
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

	syncer := cfg.Syncer
	if syncer == nil {
		var reloader grants.PolicyReloader
		if cfg.Enforcer != nil {
			reloader = cfg.Enforcer
		}
		var err error
		syncer, err = grants.New(grants.Config{
			DB:       db,
			Enforcer: reloader,
			Logger:   logger,
			Clock:    clk,
		})
		if err != nil {
			return nil, fmt.Errorf("scim/groups: init grant syncer: %w", err)
		}
	}

	sp := cfg.ScopePolicy
	if sp == nil {
		var err error
		sp, err = directory.DefaultScopePolicy()
		if err != nil {
			return nil, fmt.Errorf("scim/groups: init scope policy: %w", err)
		}
	}

	return &Handler{
		store:              cfg.Store,
		db:                 db,
		isPostgres:         isPG,
		enforcer:           cfg.Enforcer,
		grantSyncer:        syncer,
		scopePolicy:        sp,
		skipHandlerEnforce: cfg.SkipHandlerEnforce,
		auditor:            cfg.Auditor,
		clock:              clk,
		logger:             logger,
		acctLocks:          make(map[string]*sync.Mutex),
		idempotency:        make(map[idempotencyKey]idempotencyEntry),
		idemInflight:       make(map[idempotencyKey]*idemCall),
	}, nil
}

// ensureReady lazily initializes `scim_groups`, `scim_group_members`, and
// `hasAuditTable` on first DB access. On any DB/context failure, `schemaReady`
// stays false so subsequent requests retry once the database becomes reachable.
func (h *Handler) ensureReady(ctx context.Context) error {
	if h.schemaReady.Load() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.schemaMu.Lock()
	defer h.schemaMu.Unlock()
	if h.schemaReady.Load() {
		return nil
	}
	if err := ensureSCIMGroupSchema(ctx, h.db, h.isPostgres); err != nil {
		return fmt.Errorf("scim/groups: ensure schema: %w", err)
	}
	hasAudit, err := detectAuditTable(ctx, h.db, h.isPostgres)
	if err != nil {
		return fmt.Errorf("scim/groups: detect audit_events table: %w", err)
	}
	h.hasAuditTable.Store(hasAudit)
	h.schemaReady.Store(true)
	return nil
}

func detectAuditTable(ctx context.Context, db *gorm.DB, isPostgres bool) (bool, error) {
	var exists bool
	if isPostgres {
		if err := db.WithContext(ctx).Raw(
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'audit_events')`,
		).Scan(&exists).Error; err != nil {
			return false, err
		}
		return exists, nil
	}
	var cnt int64
	if err := db.WithContext(ctx).Raw(
		`SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = 'audit_events'`,
	).Scan(&cnt).Error; err != nil {
		return false, err
	}
	return cnt > 0, nil
}

func ensureSCIMGroupSchema(ctx context.Context, db *gorm.DB, isPostgres bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	tsType := "timestamp"
	if isPostgres {
		tsType = "timestamptz"
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS scim_groups (
			id char(26) PRIMARY KEY,
			account_id char(26) NOT NULL,
			display_name text NOT NULL,
			display_name_lower text NOT NULL,
			external_id text NOT NULL DEFAULT '',
			from_mapping boolean NOT NULL DEFAULT false,
			deleted boolean NOT NULL DEFAULT false,
			created_at %s NOT NULL,
			last_modified %s NOT NULL
		)`, tsType, tsType),
		`CREATE INDEX IF NOT EXISTS idx_scim_groups_account ON scim_groups (account_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_scim_groups_active_name ON scim_groups (account_id, display_name_lower) WHERE deleted = false`,
		`CREATE TABLE IF NOT EXISTS scim_group_members (
			group_id char(26) NOT NULL,
			account_id char(26) NOT NULL,
			user_id char(26) NOT NULL,
			PRIMARY KEY (group_id, user_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_scim_group_members_account ON scim_group_members (account_id, group_id)`,
	}
	runStmts := func(execDB *gorm.DB) error {
		for _, stmt := range stmts {
			if err := execDB.Exec(stmt).Error; err != nil {
				return err
			}
		}
		return nil
	}
	ctxDB := db.WithContext(ctx)
	if isPostgres {
		return ctxDB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:scim_groups:schema").Error; err != nil {
				return err
			}
			return runStmts(tx)
		})
	}
	return runStmts(ctxDB)
}

// AccountAdvisoryLockKey returns the transaction-scoped PostgreSQL advisory
// lock key (`pg_advisory_xact_lock`) shared with `internal/cloud/api/accounts`
// and `internal/auth/scim/users` so concurrent owner/group mutations serialize
// on one lock without deadlock cycles.
func AccountAdvisoryLockKey(accountID string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("hugo:accounts:acct:"))
	_, _ = h.Write([]byte(trimFixedID(accountID)))
	return int64(h.Sum64())
}

func (h *Handler) lockAccount(accountID string) func() {
	h.acctMuLock.Lock()
	mu, ok := h.acctLocks[accountID]
	if !ok {
		mu = &sync.Mutex{}
		h.acctLocks[accountID] = mu
	}
	h.acctMuLock.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (h *Handler) lockAccountTx(tx *gorm.DB, accountID string) error {
	if !h.isPostgres {
		return nil
	}
	if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", AccountAdvisoryLockKey(accountID)).Error; err != nil {
		return fmt.Errorf("scim/groups: lock account: %w", err)
	}
	return nil
}

var (
	errMemberNotFound = errors.New("scim/groups: member not found in tenant")
	errMemberDisabled = errors.New("scim/groups: member is disabled")
	errGroupNotFound  = errors.New("scim/groups: group not found")
	errGroupConflict  = errors.New("scim/groups: duplicate displayName")
	errLastOwner      = errors.New("scim/groups: cannot revoke last active owner")
)

// ScimListGroups implements GET /scim/v2/Groups with RFC 7644 §3.4.2.2 `eq`
// filtering (via `ssokit/scim.ParseEq`) and `startIndex`/`count` pagination.
func (h *Handler) ScimListGroups(w http.ResponseWriter, r *http.Request, params gen.ScimListGroupsParams) {
	p, ok := h.authorize(w, r, "scimListGroups")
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
		if err := validateGroupFilterAttr(attr); err != nil {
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

	unlock := h.lockAccount(p.AccountID)
	defer unlock()

	var (
		allGroups      []*scimGroupRecord
		memberDisplays map[string]string
	)
	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		if err := h.lockAccountTx(tx, p.AccountID); err != nil {
			return err
		}
		if err := h.hydrateMappedGroupsTx(r.Context(), tx, p.AccountID); err != nil {
			return err
		}
		var err error
		allGroups, err = loadAccountGroupsTx(tx, p.AccountID, true)
		if err != nil {
			return err
		}
		memberDisplays, err = loadMemberDisplaysTx(tx, p.AccountID, allGroups)
		return err
	})
	if txErr != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "list_error")
		writeInternalSCIMError(w, r)
		return
	}

	matched := make([]*scimGroupRecord, 0, len(allGroups))
	for _, g := range allGroups {
		if matchesGroupFilter(g, filterAttr, filterVal) {
			matched = append(matched, g)
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].ID < matched[j].ID
	})

	total := len(matched)
	offset := startIndex - 1
	var page []*scimGroupRecord
	if count > 0 && offset < total {
		end := offset + count
		if end > total {
			end = total
		}
		page = matched[offset:end]
	}

	resources := make([]gen.ScimGroup, 0, len(page))
	for _, g := range page {
		resources = append(resources, toSCIMGroup(g, memberDisplays))
	}

	resp := gen.ScimGroupListResponse{
		Schemas:      []string{scim.SchemaList},
		TotalResults: total,
		StartIndex:   startIndex,
		ItemsPerPage: len(resources),
		Resources:    resources,
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "list_ok")
	writeSCIMJSON(w, r, http.StatusOK, "", resp)
}

// ScimCreateGroup implements POST /scim/v2/Groups, creating a tenant-scoped
// SCIM Group and applying any mapped roles for initial active members via
// `grants.Apply` with `granted_by = sso:<idp>`.
func (h *Handler) ScimCreateGroup(w http.ResponseWriter, r *http.Request, params gen.ScimCreateGroupParams) {
	p, ok := h.authorize(w, r, "scimCreateGroup")
	if !ok {
		return
	}

	idemKey, hasIdem, idemValid := extractIdempotencyKey(r, params.IdempotencyKey)
	if !idemValid {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_idempotency_key")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "invalid Idempotency-Key header"))
		return
	}

	bodyBytes, err := readBoundedBody(w, r, maxSCIMBodyBytes)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_body")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "invalid request body"))
		return
	}

	reqHash := hashCanonicalRequest(r.Method, "/scim/v2/Groups", bodyBytes)
	if hasIdem {
		entry, replayed, release, conflict, idemErr := h.beginIdempotency(r.Context(), p.AccountID, r.Method, "/scim/v2/Groups", idemKey, reqHash)
		if idemErr != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "request_canceled")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, errors.New("request canceled"))
			return
		}
		if conflict {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "idempotency_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, scim.Uniqueness, "idempotency key already used with a different request payload"))
			return
		}
		if replayed {
			h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "create_replayed")
			writeRawSCIMResponse(w, entry.statusCode, entry.location, entry.body)
			return
		}
		defer release()
	}

	var payload map[string]any
	if err := decodeJSONObject(bodyBytes, &payload); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_syntax")
		writeSCIMError(w, r, err)
		return
	}
	if err := validateOptionalSchemas(payload, scim.SchemaGroup); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_schema")
		writeSCIMError(w, r, err)
		return
	}

	displayName, err := validateDisplayName(scim.Scalar(scim.Lookup(payload, "displayName")))
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_display_name")
		writeSCIMError(w, r, err)
		return
	}
	externalID, err := validateExternalID(scim.Scalar(scim.Lookup(payload, "externalId")))
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_external_id")
		writeSCIMError(w, r, err)
		return
	}

	memberIDs, err := extractMemberIDs(scim.Lookup(payload, "members"))
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_members")
		writeSCIMError(w, r, err)
		return
	}

	unlock := h.lockAccount(p.AccountID)
	defer unlock()

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	groupID := corestore.NewULID()
	lowerName := strings.ToLower(displayName)

	var (
		rulesChanged    int64
		missingMemberID string
		createdRec      *scimGroupRecord
		memberDisplays  map[string]string
	)
	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		if err := h.lockAccountTx(tx, p.AccountID); err != nil {
			return err
		}
		if err := h.hydrateMappedGroupsTx(r.Context(), tx, p.AccountID); err != nil {
			return err
		}

		// Check name collision against persisted groups (including newly hydrated mappings).
		var (
			supersededID      string
			supersededMembers map[string]struct{}
		)
		var existing scimGroupRow
		lookupErr := tx.Table((scimGroupRow{}).TableName()).
			Where("account_id = ? AND display_name_lower = ? AND deleted = ?", p.AccountID, lowerName, false).
			Take(&existing).Error
		switch {
		case lookupErr == nil:
			if !existing.FromMapping {
				return errGroupConflict
			}
			supersededID = trimFixedID(existing.ID)
		case errors.Is(lookupErr, gorm.ErrRecordNotFound):
		default:
			return fmt.Errorf("scim/groups: check duplicate displayName: %w", lookupErr)
		}

		if len(memberIDs) > 0 {
			missing, disabled, err := validateActiveTenantMembersTx(tx, p.AccountID, memberIDs)
			if err != nil {
				return err
			}
			if missing != "" {
				missingMemberID = missing
				return errMemberNotFound
			}
			if disabled != "" {
				return errMemberDisabled
			}
		}

		if supersededID != "" {
			// Load hydrated members of the superseded FromMapping placeholder BEFORE
			// tombstoning/clearing it so any hydrated members omitted from the POST
			// have their superseded SSO grants reconciled (honoring sibling groups
			// and last-owner protection).
			var priorMemberIDs []string
			if err := tx.Table((scimGroupMemberRow{}).TableName()).
				Select("user_id").
				Where("group_id = ? AND account_id = ?", supersededID, p.AccountID).
				Pluck("user_id", &priorMemberIDs).Error; err != nil {
				return fmt.Errorf("scim/groups: load superseded mapping members: %w", err)
			}
			if len(priorMemberIDs) > 0 {
				supersededMembers = make(map[string]struct{}, len(priorMemberIDs))
				for _, uid := range priorMemberIDs {
					if trimmed := trimFixedID(uid); trimmed != "" {
						supersededMembers[trimmed] = struct{}{}
					}
				}
			}

			// Supersede and tombstone the mapping-backed placeholder so it never
			// resurrects on another replica or collides with the explicit SCIM group.
			if err := tx.Table((scimGroupRow{}).TableName()).
				Where("id = ? AND account_id = ?", supersededID, p.AccountID).
				Updates(map[string]any{"deleted": true, "last_modified": now}).Error; err != nil {
				return fmt.Errorf("scim/groups: tombstone superseded mapping group: %w", err)
			}
			if err := tx.Table((scimGroupMemberRow{}).TableName()).
				Where("group_id = ? AND account_id = ?", supersededID, p.AccountID).
				Delete(&scimGroupMemberRow{}).Error; err != nil {
				return fmt.Errorf("scim/groups: clear superseded mapping members: %w", err)
			}
		}

		row := scimGroupRow{
			ID:               groupID,
			AccountID:        p.AccountID,
			DisplayName:      displayName,
			DisplayNameLower: lowerName,
			ExternalID:       externalID,
			FromMapping:      false,
			Deleted:          false,
			CreatedAt:        now,
			LastModified:     now,
		}
		if err := tx.Table((scimGroupRow{}).TableName()).Create(&row).Error; err != nil {
			if isUniqueConstraintError(err) {
				return errGroupConflict
			}
			return fmt.Errorf("scim/groups: insert group: %w", err)
		}
		newMemberSet := make(map[string]struct{}, len(memberIDs))
		for _, uid := range memberIDs {
			newMemberSet[uid] = struct{}{}
			mRow := scimGroupMemberRow{
				GroupID:   groupID,
				AccountID: p.AccountID,
				UserID:    uid,
			}
			if err := tx.Table((scimGroupMemberRow{}).TableName()).Create(&mRow).Error; err != nil {
				return fmt.Errorf("scim/groups: insert group member: %w", err)
			}
		}

		mappings, err := h.validMappingsTx(r.Context(), tx, p.AccountID, displayName)
		if err != nil {
			return err
		}

		var effectiveRevoke []memberGrantPair
		if len(supersededMembers) > 0 && len(mappings) > 0 {
			_, toRevoke := computeGrantDelta(supersededMembers, newMemberSet, mappings, mappings)
			if len(toRevoke) > 0 {
				otherGroups, err := loadOtherAccountGroupsTx(tx, p.AccountID, groupID)
				if err != nil {
					return err
				}
				var retainedBySibling map[memberGrantPair]struct{}
				if len(otherGroups) > 0 {
					retainedBySibling, err = h.siblingBackedGrantsTx(r.Context(), tx, p.AccountID, otherGroups)
					if err != nil {
						return err
					}
				}
				effectiveRevoke = make([]memberGrantPair, 0, len(toRevoke))
				for _, pair := range toRevoke {
					if _, kept := retainedBySibling[pair]; kept {
						continue
					}
					effectiveRevoke = append(effectiveRevoke, pair)
				}
			}
		}

		checkLastOwner := hasOwnerGrantRevocation(effectiveRevoke)
		var ownersBefore int64
		if checkLastOwner {
			ownersBefore, err = countActiveOwnersTx(tx, p.AccountID)
			if err != nil {
				return err
			}
		}

		for _, uid := range memberIDs {
			for _, m := range mappings {
				res, err := h.grantSyncer.Apply(tx, grants.Change{
					Action: grants.ActionGrant,
					Grant: corestore.Grant{
						AccountID: p.AccountID,
						UserID:    uid,
						Role:      m.role,
						ScopeType: m.scopeType,
						ScopeID:   m.scopeID,
						GrantedBy: grants.GrantedBySSOPrefix + m.idp,
						CreatedAt: now,
					},
				})
				if err != nil {
					return fmt.Errorf("scim/groups: apply member grant: %w", err)
				}
				rulesChanged += res.RuleInserted + res.RuleDeleted
			}
		}

		for _, pair := range effectiveRevoke {
			res, err := h.grantSyncer.Apply(tx, grants.Change{
				Action: grants.ActionRevoke,
				Grant: corestore.Grant{
					AccountID: p.AccountID,
					UserID:    pair.userID,
					Role:      pair.tuple.role,
					ScopeType: pair.tuple.scopeType,
					ScopeID:   pair.tuple.scopeID,
					GrantedBy: grants.GrantedBySSOPrefix + pair.tuple.idp,
				},
			})
			if err != nil {
				return fmt.Errorf("scim/groups: revoke superseded mapping grant: %w", err)
			}
			rulesChanged += res.RuleInserted + res.RuleDeleted
		}

		if checkLastOwner && ownersBefore > 0 {
			ownersAfter, err := countActiveOwnersTx(tx, p.AccountID)
			if err != nil {
				return err
			}
			if ownersAfter == 0 {
				return errLastOwner
			}
		}

		if err := h.appendAuditTx(tx, p.AccountID, sanitizeAuditActor(p.Subject), auditActionCreated, groupID, "allow", now); err != nil {
			return err
		}

		createdRec = &scimGroupRecord{
			ID:           groupID,
			AccountID:    p.AccountID,
			DisplayName:  displayName,
			ExternalID:   externalID,
			Members:      newMemberSet,
			CreatedAt:    now,
			LastModified: now,
			FromMapping:  false,
		}
		memberDisplays, err = loadMemberDisplaysTx(tx, p.AccountID, []*scimGroupRecord{createdRec})
		return err
	})
	if txErr != nil {
		switch {
		case errors.Is(txErr, errGroupConflict):
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "group_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, scim.Uniqueness, "a group with that displayName already exists"))
		case errors.Is(txErr, errMemberNotFound):
			h.handleMissingOrCrossTenantUser(w, r, p, "scimCreateGroup", missingMemberID)
		case errors.Is(txErr, errMemberDisabled):
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "disabled_member")
			writeSCIMError(w, r, scim.Bad(scim.InvalidValue, "cannot add inactive user to group"))
		case errors.Is(txErr, errLastOwner):
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "last_owner_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, scimTypeMutability, "cannot revoke the last active account owner"))
		default:
			h.logEvent(r.Context(), slog.LevelError, p.AccountID, "create_error")
			writeInternalSCIMError(w, r)
		}
		return
	}

	if rulesChanged > 0 {
		if err := h.grantSyncer.Notify(r.Context()); err != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "notify_failed")
		}
	}

	scimGroup := toSCIMGroup(createdRec, memberDisplays)
	loc := "/scim/v2/Groups/" + createdRec.ID
	raw, marshalErr := json.Marshal(scimGroup)
	if marshalErr != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "marshal_error")
		writeInternalSCIMError(w, r)
		return
	}
	if hasIdem {
		h.storeIdempotency(p.AccountID, r.Method, "/scim/v2/Groups", idemKey, idempotencyEntry{
			requestHash: reqHash,
			statusCode:  http.StatusCreated,
			location:    loc,
			body:        raw,
			expiresAt:   h.clock.Now().UTC().Add(idempotencyTTL),
		})
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "create_ok")
	writeRawSCIMResponse(w, http.StatusCreated, loc, raw)
}

// ScimPatchGroup implements PATCH /scim/v2/Groups/{id}, applying RFC 7644
// PatchOp operations via `ssokit/scim.ApplyPatch` and synchronizing added and
// removed members through `grants.Apply` with `granted_by = sso:<idp>`.
func (h *Handler) ScimPatchGroup(w http.ResponseWriter, r *http.Request, id string, params gen.ScimPatchGroupParams) {
	p, ok := h.authorize(w, r, "scimPatchGroup")
	if !ok {
		return
	}

	groupID := strings.TrimSpace(id)
	if groupID == "" {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "not_found")
		writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
		return
	}

	idemKey, hasIdem, idemValid := extractIdempotencyKey(r, params.IdempotencyKey)
	if !idemValid {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_idempotency_key")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "invalid Idempotency-Key header"))
		return
	}

	bodyBytes, err := readBoundedBody(w, r, maxSCIMBodyBytes)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_body")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "invalid request body"))
		return
	}

	target := "/scim/v2/Groups/" + groupID
	reqHash := hashCanonicalRequest(r.Method, target, bodyBytes)
	if hasIdem {
		entry, replayed, release, conflict, idemErr := h.beginIdempotency(r.Context(), p.AccountID, r.Method, target, idemKey, reqHash)
		if idemErr != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "request_canceled")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, errors.New("request canceled"))
			return
		}
		if conflict {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "idempotency_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, scim.Uniqueness, "idempotency key already used with a different request payload"))
			return
		}
		if replayed {
			h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "patch_replayed")
			writeRawSCIMResponse(w, entry.statusCode, entry.location, entry.body)
			return
		}
		defer release()
	}

	var rawMap map[string]any
	if err := decodeJSONObject(bodyBytes, &rawMap); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_syntax")
		writeSCIMError(w, r, err)
		return
	}
	if err := validateOptionalSchemas(rawMap, scim.SchemaPatchOp); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_schema")
		writeSCIMError(w, r, err)
		return
	}

	var patchReq scim.PatchOp
	if err := json.Unmarshal(bodyBytes, &patchReq); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_syntax")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "malformed SCIM PatchOp payload"))
		return
	}
	if len(patchReq.Operations) == 0 {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "empty_patch")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "a PATCH names at least one operation"))
		return
	}
	if err := validateGroupPatchOps(patchReq.Operations); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_patch")
		writeSCIMError(w, r, err)
		return
	}
	normOps, err := normalizeGroupPatchOps(patchReq.Operations)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_patch")
		writeSCIMError(w, r, err)
		return
	}

	unlock := h.lockAccount(p.AccountID)
	defer unlock()

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	var (
		rulesChanged    int64
		missingMemberID string
		patchSCIMErr    error
		updatedRec      *scimGroupRecord
		memberDisplays  map[string]string
	)

	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		if err := h.lockAccountTx(tx, p.AccountID); err != nil {
			return err
		}
		if err := h.hydrateMappedGroupsTx(r.Context(), tx, p.AccountID); err != nil {
			return err
		}

		existing, err := loadGroupByIDTx(tx, p.AccountID, groupID)
		if err != nil {
			return err
		}
		if existing == nil {
			return errGroupNotFound
		}

		resMap := groupToPatchMap(existing)
		if len(normOps) > 0 {
			if err := scim.ApplyPatch(resMap, normOps); err != nil {
				patchSCIMErr = err
				return err
			}
		}

		newDisplayName, err := validateDisplayName(scim.Scalar(scim.Lookup(resMap, "displayName")))
		if err != nil {
			patchSCIMErr = err
			return err
		}
		newExternalID, err := validateExternalID(scim.Scalar(scim.Lookup(resMap, "externalId")))
		if err != nil {
			patchSCIMErr = err
			return err
		}
		newMembersList, err := extractMemberIDs(scim.Lookup(resMap, "members"))
		if err != nil {
			patchSCIMErr = err
			return err
		}

		oldLower := strings.ToLower(existing.DisplayName)
		newLower := strings.ToLower(newDisplayName)
		if oldLower != newLower {
			var conflictRow scimGroupRow
			cErr := tx.Table((scimGroupRow{}).TableName()).
				Where("account_id = ? AND display_name_lower = ? AND deleted = ? AND id <> ?",
					p.AccountID, newLower, false, existing.ID).
				Take(&conflictRow).Error
			switch {
			case cErr == nil:
				if !conflictRow.FromMapping {
					return errGroupConflict
				}
				conflictID := trimFixedID(conflictRow.ID)
				var cnt int64
				if err := tx.Table((scimGroupMemberRow{}).TableName()).
					Where("group_id = ? AND account_id = ?", conflictID, p.AccountID).
					Count(&cnt).Error; err != nil {
					return fmt.Errorf("scim/groups: count conflict group members: %w", err)
				}
				if cnt > 0 {
					return errGroupConflict
				}
				if err := tx.Table((scimGroupRow{}).TableName()).
					Where("id = ? AND account_id = ?", conflictID, p.AccountID).
					Updates(map[string]any{"deleted": true, "last_modified": now}).Error; err != nil {
					return fmt.Errorf("scim/groups: tombstone superseded rename target: %w", err)
				}
			case errors.Is(cErr, gorm.ErrRecordNotFound):
			default:
				return fmt.Errorf("scim/groups: check rename conflict: %w", cErr)
			}
		}

		var addedMembers []string
		for _, uid := range newMembersList {
			if _, had := existing.Members[uid]; !had {
				addedMembers = append(addedMembers, uid)
			}
		}
		sort.Strings(addedMembers)

		// Explicitly added members must exist in tenant memberships AND be active.
		if len(addedMembers) > 0 {
			missing, disabled, err := validateActiveTenantMembersTx(tx, p.AccountID, addedMembers)
			if err != nil {
				return err
			}
			if missing != "" {
				missingMemberID = missing
				return errMemberNotFound
			}
			if disabled != "" {
				return errMemberDisabled
			}
		}

		// Filter the full target membership list against active tenant users so
		// any previously-stored member who has since been disabled or removed
		// from the tenant is pruned and never receives grants on patch/rename.
		activeNewMemberSet, err := filterActiveTenantMembersTx(tx, p.AccountID, newMembersList)
		if err != nil {
			return err
		}

		oldMappings, err := h.validMappingsTx(r.Context(), tx, p.AccountID, existing.DisplayName)
		if err != nil {
			return err
		}
		newMappings := oldMappings
		if oldLower != newLower {
			newMappings, err = h.validMappingsTx(r.Context(), tx, p.AccountID, newDisplayName)
			if err != nil {
				return err
			}
		}

		toGrant, toRevoke := computeGrantDelta(existing.Members, activeNewMemberSet, oldMappings, newMappings)

		// Load all other active groups in this tenant (after hydration) so sibling
		// groups backed by identical mappings retain their shared SSO grants.
		otherGroups, err := loadOtherAccountGroupsTx(tx, p.AccountID, existing.ID)
		if err != nil {
			return err
		}

		var retainedBySibling map[memberGrantPair]struct{}
		if len(toRevoke) > 0 && len(otherGroups) > 0 {
			retainedBySibling, err = h.siblingBackedGrantsTx(r.Context(), tx, p.AccountID, otherGroups)
			if err != nil {
				return err
			}
		}

		effectiveRevoke := make([]memberGrantPair, 0, len(toRevoke))
		for _, pair := range toRevoke {
			if _, kept := retainedBySibling[pair]; kept {
				continue
			}
			effectiveRevoke = append(effectiveRevoke, pair)
		}

		checkLastOwner := hasOwnerGrantRevocation(effectiveRevoke)
		var ownersBefore int64
		if checkLastOwner {
			ownersBefore, err = countActiveOwnersTx(tx, p.AccountID)
			if err != nil {
				return err
			}
		}

		for _, pair := range toGrant {
			res, err := h.grantSyncer.Apply(tx, grants.Change{
				Action: grants.ActionGrant,
				Grant: corestore.Grant{
					AccountID: p.AccountID,
					UserID:    pair.userID,
					Role:      pair.tuple.role,
					ScopeType: pair.tuple.scopeType,
					ScopeID:   pair.tuple.scopeID,
					GrantedBy: grants.GrantedBySSOPrefix + pair.tuple.idp,
					CreatedAt: now,
				},
			})
			if err != nil {
				return fmt.Errorf("scim/groups: apply member grant: %w", err)
			}
			rulesChanged += res.RuleInserted + res.RuleDeleted
		}

		for _, pair := range effectiveRevoke {
			res, err := h.grantSyncer.Apply(tx, grants.Change{
				Action: grants.ActionRevoke,
				Grant: corestore.Grant{
					AccountID: p.AccountID,
					UserID:    pair.userID,
					Role:      pair.tuple.role,
					ScopeType: pair.tuple.scopeType,
					ScopeID:   pair.tuple.scopeID,
					GrantedBy: grants.GrantedBySSOPrefix + pair.tuple.idp,
				},
			})
			if err != nil {
				return fmt.Errorf("scim/groups: revoke member grant: %w", err)
			}
			rulesChanged += res.RuleInserted + res.RuleDeleted
		}

		if checkLastOwner && ownersBefore > 0 {
			ownersAfter, err := countActiveOwnersTx(tx, p.AccountID)
			if err != nil {
				return err
			}
			if ownersAfter == 0 {
				return errLastOwner
			}
		}

		if err := tx.Table((scimGroupRow{}).TableName()).
			Where("id = ? AND account_id = ?", existing.ID, p.AccountID).
			Updates(map[string]any{
				"display_name":       newDisplayName,
				"display_name_lower": newLower,
				"external_id":        newExternalID,
				"from_mapping":       false,
				"last_modified":      now,
			}).Error; err != nil {
			if isUniqueConstraintError(err) {
				return errGroupConflict
			}
			return fmt.Errorf("scim/groups: update group row: %w", err)
		}

		if err := replaceGroupMembersTx(tx, p.AccountID, existing.ID, activeNewMemberSet); err != nil {
			return err
		}

		if err := h.appendAuditTx(tx, p.AccountID, sanitizeAuditActor(p.Subject), auditActionUpdated, existing.ID, "allow", now); err != nil {
			return err
		}

		updatedRec = &scimGroupRecord{
			ID:           existing.ID,
			AccountID:    p.AccountID,
			DisplayName:  newDisplayName,
			ExternalID:   newExternalID,
			Members:      activeNewMemberSet,
			CreatedAt:    existing.CreatedAt,
			LastModified: now,
			FromMapping:  false,
		}
		memberDisplays, err = loadMemberDisplaysTx(tx, p.AccountID, []*scimGroupRecord{updatedRec})
		return err
	})
	if txErr != nil {
		switch {
		case patchSCIMErr != nil:
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "patch_invalid")
			writeSCIMError(w, r, patchSCIMErr)
		case errors.Is(txErr, errGroupNotFound):
			h.handleMissingOrCrossTenantGroup(w, r, p, "scimPatchGroup", groupID)
		case errors.Is(txErr, errGroupConflict):
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "group_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, scim.Uniqueness, "a group with that displayName already exists"))
		case errors.Is(txErr, errMemberNotFound):
			h.handleMissingOrCrossTenantUser(w, r, p, "scimPatchGroup", missingMemberID)
		case errors.Is(txErr, errMemberDisabled):
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "disabled_member")
			writeSCIMError(w, r, scim.Bad(scim.InvalidValue, "cannot add inactive user to group"))
		case errors.Is(txErr, errLastOwner):
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "last_owner_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, scimTypeMutability, "cannot revoke the last active account owner"))
		default:
			h.logEvent(r.Context(), slog.LevelError, p.AccountID, "patch_error")
			writeInternalSCIMError(w, r)
		}
		return
	}

	if rulesChanged > 0 {
		if err := h.grantSyncer.Notify(r.Context()); err != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "notify_failed")
		}
	}

	scimGroup := toSCIMGroup(updatedRec, memberDisplays)
	raw, marshalErr := json.Marshal(scimGroup)
	if marshalErr != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "marshal_error")
		writeInternalSCIMError(w, r)
		return
	}
	if hasIdem {
		h.storeIdempotency(p.AccountID, r.Method, target, idemKey, idempotencyEntry{
			requestHash: reqHash,
			statusCode:  http.StatusOK,
			body:        raw,
			expiresAt:   h.clock.Now().UTC().Add(idempotencyTTL),
		})
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "patch_ok")
	writeRawSCIMResponse(w, http.StatusOK, "", raw)
}

// ScimDeleteGroup implements DELETE /scim/v2/Groups/{id}, revoking only
// SSO-owned grants (`granted_by = sso:<idp>`) for the group's members via
// `grants.Apply` (while enforcing last-owner protection) and removing or
// tombstoning the persistent SCIM Group resource.
func (h *Handler) ScimDeleteGroup(w http.ResponseWriter, r *http.Request, id string, params gen.ScimDeleteGroupParams) {
	p, ok := h.authorize(w, r, "scimDeleteGroup")
	if !ok {
		return
	}

	groupID := strings.TrimSpace(id)
	if groupID == "" {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "not_found")
		writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
		return
	}

	idemKey, hasIdem, idemValid := extractIdempotencyKey(r, params.IdempotencyKey)
	if !idemValid {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_idempotency_key")
		writeSCIMError(w, r, scim.Bad(scim.InvalidSyntax, "invalid Idempotency-Key header"))
		return
	}

	target := "/scim/v2/Groups/" + groupID
	reqHash := hashCanonicalRequest(r.Method, target, nil)
	if hasIdem {
		_, replayed, release, conflict, idemErr := h.beginIdempotency(r.Context(), p.AccountID, r.Method, target, idemKey, reqHash)
		if idemErr != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "request_canceled")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, errors.New("request canceled"))
			return
		}
		if conflict {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "idempotency_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, scim.Uniqueness, "idempotency key already used with a different request payload"))
			return
		}
		if replayed {
			h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "delete_replayed")
			writeNoContent(w)
			return
		}
		defer release()
	}

	unlock := h.lockAccount(p.AccountID)
	defer unlock()

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	var rulesChanged int64

	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		if err := h.lockAccountTx(tx, p.AccountID); err != nil {
			return err
		}
		if err := h.hydrateMappedGroupsTx(r.Context(), tx, p.AccountID); err != nil {
			return err
		}

		existing, err := loadGroupByIDTx(tx, p.AccountID, groupID)
		if err != nil {
			return err
		}
		if existing == nil {
			return errGroupNotFound
		}

		mappings, err := h.validMappingsTx(r.Context(), tx, p.AccountID, existing.DisplayName)
		if err != nil {
			return err
		}

		otherGroups, err := loadOtherAccountGroupsTx(tx, p.AccountID, existing.ID)
		if err != nil {
			return err
		}

		var retainedBySibling map[memberGrantPair]struct{}
		if len(existing.Members) > 0 && len(mappings) > 0 && len(otherGroups) > 0 {
			retainedBySibling, err = h.siblingBackedGrantsTx(r.Context(), tx, p.AccountID, otherGroups)
			if err != nil {
				return err
			}
		}

		effectiveRevoke := make([]memberGrantPair, 0, len(existing.Members)*len(mappings))
		for _, uid := range sortedKeys(existing.Members) {
			for _, m := range mappings {
				pair := memberGrantPair{userID: uid, tuple: m}
				if _, kept := retainedBySibling[pair]; kept {
					continue
				}
				effectiveRevoke = append(effectiveRevoke, pair)
			}
		}

		checkLastOwner := hasOwnerGrantRevocation(effectiveRevoke)
		var ownersBefore int64
		if checkLastOwner {
			ownersBefore, err = countActiveOwnersTx(tx, p.AccountID)
			if err != nil {
				return err
			}
		}

		for _, pair := range effectiveRevoke {
			res, err := h.grantSyncer.Apply(tx, grants.Change{
				Action: grants.ActionRevoke,
				Grant: corestore.Grant{
					AccountID: p.AccountID,
					UserID:    pair.userID,
					Role:      pair.tuple.role,
					ScopeType: pair.tuple.scopeType,
					ScopeID:   pair.tuple.scopeID,
					GrantedBy: grants.GrantedBySSOPrefix + pair.tuple.idp,
				},
			})
			if err != nil {
				return fmt.Errorf("scim/groups: revoke member grant on delete: %w", err)
			}
			rulesChanged += res.RuleInserted + res.RuleDeleted
		}

		if checkLastOwner && ownersBefore > 0 {
			ownersAfter, err := countActiveOwnersTx(tx, p.AccountID)
			if err != nil {
				return err
			}
			if ownersAfter == 0 {
				return errLastOwner
			}
		}

		if err := tx.Table((scimGroupMemberRow{}).TableName()).
			Where("group_id = ? AND account_id = ?", existing.ID, p.AccountID).
			Delete(&scimGroupMemberRow{}).Error; err != nil {
			return fmt.Errorf("scim/groups: delete group members: %w", err)
		}

		mustTombstone := existing.FromMapping
		if !mustTombstone {
			var mapCnt int64
			if err := tx.Table((corestore.SSOGroupMapping{}).TableName()).
				Where("id = ? AND account_id = ?", existing.ID, p.AccountID).
				Count(&mapCnt).Error; err != nil {
				return fmt.Errorf("scim/groups: check mapping backing on delete: %w", err)
			}
			mustTombstone = mapCnt > 0
		}

		if mustTombstone {
			// Persist tombstone so this mapping-backed group does not resurrect
			// on another replica or after a restart.
			if err := tx.Table((scimGroupRow{}).TableName()).
				Where("id = ? AND account_id = ?", existing.ID, p.AccountID).
				Updates(map[string]any{"deleted": true, "last_modified": now}).Error; err != nil {
				return fmt.Errorf("scim/groups: tombstone mapping group: %w", err)
			}
		} else {
			if err := tx.Table((scimGroupRow{}).TableName()).
				Where("id = ? AND account_id = ?", existing.ID, p.AccountID).
				Delete(&scimGroupRow{}).Error; err != nil {
				return fmt.Errorf("scim/groups: delete group row: %w", err)
			}
		}

		if err := h.appendAuditTx(tx, p.AccountID, sanitizeAuditActor(p.Subject), auditActionDeleted, existing.ID, "allow", now); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		switch {
		case errors.Is(txErr, errGroupNotFound):
			h.handleMissingOrCrossTenantGroup(w, r, p, "scimDeleteGroup", groupID)
		case errors.Is(txErr, errLastOwner):
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "last_owner_conflict")
			writeSCIMError(w, r, scim.Err(http.StatusConflict, scimTypeMutability, "cannot revoke the last active account owner"))
		default:
			h.logEvent(r.Context(), slog.LevelError, p.AccountID, "delete_error")
			writeInternalSCIMError(w, r)
		}
		return
	}

	if rulesChanged > 0 {
		if err := h.grantSyncer.Notify(r.Context()); err != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "notify_failed")
		}
	}

	if hasIdem {
		h.storeIdempotency(p.AccountID, r.Method, target, idemKey, idempotencyEntry{
			requestHash: reqHash,
			statusCode:  http.StatusNoContent,
			expiresAt:   h.clock.Now().UTC().Add(idempotencyTTL),
		})
	}

	h.logEvent(r.Context(), slog.LevelInfo, p.AccountID, "delete_ok")
	writeNoContent(w)
}

func (h *Handler) hydrateMappedGroupsTx(ctx context.Context, tx *gorm.DB, accountID string) error {
	var mappingRows []corestore.SSOGroupMapping
	if err := tx.WithContext(ctx).
		Table((corestore.SSOGroupMapping{}).TableName()).
		Where("account_id = ?", accountID).
		Order("id ASC").
		Find(&mappingRows).Error; err != nil {
		return fmt.Errorf("scim/groups: query sso_group_mappings for hydration: %w", err)
	}
	if len(mappingRows) == 0 {
		return nil
	}

	var existingRows []scimGroupRow
	if err := tx.WithContext(ctx).
		Table((scimGroupRow{}).TableName()).
		Where("account_id = ?", accountID).
		Find(&existingRows).Error; err != nil {
		return fmt.Errorf("scim/groups: load existing scim_groups: %w", err)
	}

	activeByLower := make(map[string]struct{}, len(existingRows))
	existingByID := make(map[string]struct{}, len(existingRows))
	for _, r := range existingRows {
		existingByID[trimFixedID(r.ID)] = struct{}{}
		if !r.Deleted {
			activeByLower[strings.ToLower(strings.TrimSpace(r.DisplayNameLower))] = struct{}{}
		}
	}

	type groupSeed struct {
		id          string
		displayName string
		rows        []corestore.SSOGroupMapping
	}
	byLower := make(map[string]*groupSeed)
	order := make([]string, 0)
	for _, r := range mappingRows {
		name := strings.TrimSpace(r.IDPGroup)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		seed, ok := byLower[lower]
		if !ok {
			seed = &groupSeed{id: trimFixedID(r.ID), displayName: name}
			byLower[lower] = seed
			order = append(order, lower)
		}
		seed.rows = append(seed.rows, r)
	}

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	for _, lower := range order {
		seed := byLower[lower]
		if _, exists := activeByLower[lower]; exists {
			continue
		}
		if _, seen := existingByID[seed.id]; seen {
			continue
		}

		members, err := h.hydrateMembersFromGrantsTx(ctx, tx, accountID, seed.rows)
		if err != nil {
			return err
		}

		row := scimGroupRow{
			ID:               seed.id,
			AccountID:        accountID,
			DisplayName:      seed.displayName,
			DisplayNameLower: lower,
			ExternalID:       "",
			FromMapping:      true,
			Deleted:          false,
			CreatedAt:        now,
			LastModified:     now,
		}
		if err := tx.WithContext(ctx).Table((scimGroupRow{}).TableName()).Create(&row).Error; err != nil {
			if isUniqueConstraintError(err) {
				continue
			}
			return fmt.Errorf("scim/groups: insert hydrated group: %w", err)
		}
		for _, uid := range sortedKeys(members) {
			mRow := scimGroupMemberRow{
				GroupID:   seed.id,
				AccountID: accountID,
				UserID:    uid,
			}
			if err := tx.WithContext(ctx).Table((scimGroupMemberRow{}).TableName()).Create(&mRow).Error; err != nil {
				if isUniqueConstraintError(err) {
					continue
				}
				return fmt.Errorf("scim/groups: insert hydrated group member: %w", err)
			}
		}
		activeByLower[lower] = struct{}{}
	}
	return nil
}

func (h *Handler) hydrateMembersFromGrantsTx(ctx context.Context, tx *gorm.DB, accountID string, mappings []corestore.SSOGroupMapping) (map[string]struct{}, error) {
	members := make(map[string]struct{})
	for _, m := range mappings {
		allowed, err := h.scopePolicy.Allow(ctx, accountID, link.GroupRole{
			Org:       trimFixedID(m.AccountID),
			IDP:       strings.TrimSpace(m.IDP),
			Group:     strings.TrimSpace(m.IDPGroup),
			Role:      strings.TrimSpace(m.Role),
			ScopeType: strings.TrimSpace(m.ScopeType),
			ScopeID:   strings.TrimSpace(m.ScopeID),
		})
		if err != nil {
			return nil, err
		}
		if !allowed {
			continue
		}
		var userIDs []string
		if err := tx.WithContext(ctx).Table("grants AS g").
			Select("DISTINCT g.user_id").
			Joins("INNER JOIN memberships AS mem ON mem.account_id = g.account_id AND mem.user_id = g.user_id").
			Joins("INNER JOIN users AS u ON u.id = g.user_id").
			Where("g.account_id = ? AND g.role = ? AND g.scope_type = ? AND g.scope_id = ? AND g.granted_by = ? AND LOWER(u.status) = ?",
				accountID, strings.TrimSpace(m.Role), strings.TrimSpace(m.ScopeType), strings.TrimSpace(m.ScopeID),
				grants.GrantedBySSOPrefix+strings.TrimSpace(m.IDP), statusActive).
			Pluck("g.user_id", &userIDs).Error; err != nil {
			return nil, err
		}
		for _, uid := range userIDs {
			uid = trimFixedID(uid)
			if uid != "" {
				members[uid] = struct{}{}
			}
		}
	}
	return members, nil
}

func loadAccountGroupsTx(tx *gorm.DB, accountID string, activeMembersOnly bool) ([]*scimGroupRecord, error) {
	var rows []scimGroupRow
	if err := tx.Table((scimGroupRow{}).TableName()).
		Where("account_id = ? AND deleted = ?", accountID, false).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("scim/groups: list account groups: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}

	byID := make(map[string]*scimGroupRecord, len(rows))
	out := make([]*scimGroupRecord, 0, len(rows))
	groupIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		gid := trimFixedID(r.ID)
		rec := &scimGroupRecord{
			ID:           gid,
			AccountID:    trimFixedID(r.AccountID),
			DisplayName:  r.DisplayName,
			ExternalID:   r.ExternalID,
			Members:      make(map[string]struct{}),
			CreatedAt:    r.CreatedAt.UTC(),
			LastModified: r.LastModified.UTC(),
			FromMapping:  r.FromMapping,
		}
		byID[gid] = rec
		out = append(out, rec)
		groupIDs = append(groupIDs, gid)
	}

	var memberRows []scimGroupMemberRow
	q := tx.Table("scim_group_members AS gm").
		Select("gm.group_id, gm.account_id, gm.user_id").
		Where("gm.account_id = ? AND gm.group_id IN ?", accountID, groupIDs)
	if activeMembersOnly {
		q = q.Joins("INNER JOIN memberships AS m ON m.account_id = gm.account_id AND m.user_id = gm.user_id").
			Joins("INNER JOIN users AS u ON u.id = gm.user_id").
			Where("LOWER(u.status) = ?", statusActive)
	}
	if err := q.Scan(&memberRows).Error; err != nil {
		return nil, fmt.Errorf("scim/groups: load group members: %w", err)
	}
	for _, mr := range memberRows {
		if rec, ok := byID[trimFixedID(mr.GroupID)]; ok {
			if uid := trimFixedID(mr.UserID); uid != "" {
				rec.Members[uid] = struct{}{}
			}
		}
	}
	return out, nil
}

func loadOtherAccountGroupsTx(tx *gorm.DB, accountID, excludeID string) ([]*scimGroupRecord, error) {
	all, err := loadAccountGroupsTx(tx, accountID, true)
	if err != nil {
		return nil, err
	}
	out := make([]*scimGroupRecord, 0, len(all))
	for _, g := range all {
		if g.ID != excludeID {
			out = append(out, g)
		}
	}
	return out, nil
}

func loadGroupByIDTx(tx *gorm.DB, accountID, groupID string) (*scimGroupRecord, error) {
	var row scimGroupRow
	err := tx.Table((scimGroupRow{}).TableName()).
		Where("id = ? AND account_id = ? AND deleted = ?", groupID, accountID, false).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scim/groups: load group by id: %w", err)
	}

	var memberIDs []string
	if err := tx.Table((scimGroupMemberRow{}).TableName()).
		Select("user_id").
		Where("group_id = ? AND account_id = ?", groupID, accountID).
		Pluck("user_id", &memberIDs).Error; err != nil {
		return nil, fmt.Errorf("scim/groups: load group members by id: %w", err)
	}

	rec := &scimGroupRecord{
		ID:           trimFixedID(row.ID),
		AccountID:    trimFixedID(row.AccountID),
		DisplayName:  row.DisplayName,
		ExternalID:   row.ExternalID,
		Members:      make(map[string]struct{}, len(memberIDs)),
		CreatedAt:    row.CreatedAt.UTC(),
		LastModified: row.LastModified.UTC(),
		FromMapping:  row.FromMapping,
	}
	for _, uid := range memberIDs {
		if trimmed := trimFixedID(uid); trimmed != "" {
			rec.Members[trimmed] = struct{}{}
		}
	}
	return rec, nil
}

func replaceGroupMembersTx(tx *gorm.DB, accountID, groupID string, members map[string]struct{}) error {
	if err := tx.Table((scimGroupMemberRow{}).TableName()).
		Where("group_id = ? AND account_id = ?", groupID, accountID).
		Delete(&scimGroupMemberRow{}).Error; err != nil {
		return fmt.Errorf("scim/groups: clear group members: %w", err)
	}
	for _, uid := range sortedKeys(members) {
		mRow := scimGroupMemberRow{
			GroupID:   groupID,
			AccountID: accountID,
			UserID:    uid,
		}
		if err := tx.Table((scimGroupMemberRow{}).TableName()).Create(&mRow).Error; err != nil {
			return fmt.Errorf("scim/groups: insert updated group member: %w", err)
		}
	}
	return nil
}

func (h *Handler) handleMissingOrCrossTenantGroup(w http.ResponseWriter, r *http.Request, p enforcer.Principal, opName, groupID string) {
	ctx := r.Context()
	if h.groupExistsInOtherTenant(ctx, p.AccountID, groupID) {
		h.recordRefusalAudit(ctx, p, opName, "cross_tenant", http.StatusNotFound)
		h.logEvent(ctx, slog.LevelWarn, p.AccountID, "cross_tenant_not_found")
	} else {
		h.logEvent(ctx, slog.LevelWarn, p.AccountID, "not_found")
	}
	writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
}

func (h *Handler) groupExistsInOtherTenant(ctx context.Context, callerAccountID, groupID string) bool {
	if err := h.ensureReady(ctx); err != nil {
		return false
	}
	var cnt int64
	if err := h.db.WithContext(ctx).
		Table((scimGroupRow{}).TableName()).
		Where("id = ? AND account_id <> ? AND deleted = ?", groupID, callerAccountID, false).
		Count(&cnt).Error; err == nil && cnt > 0 {
		return true
	}
	if err := h.db.WithContext(ctx).
		Table((corestore.SSOGroupMapping{}).TableName()).
		Where("id = ? AND account_id <> ?", groupID, callerAccountID).
		Count(&cnt).Error; err == nil && cnt > 0 {
		return true
	}
	return false
}

func (h *Handler) validMappingsTx(ctx context.Context, tx *gorm.DB, accountID, groupName string) ([]grantTuple, error) {
	var rows []corestore.SSOGroupMapping
	if err := tx.WithContext(ctx).
		Table((corestore.SSOGroupMapping{}).TableName()).
		Where("account_id = ? AND LOWER(TRIM(idp_group)) = LOWER(?)", accountID, strings.TrimSpace(groupName)).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("scim/groups: query sso_group_mappings: %w", err)
	}

	seen := make(map[grantTuple]struct{}, len(rows))
	out := make([]grantTuple, 0, len(rows))
	for _, r := range rows {
		idp := strings.TrimSpace(r.IDP)
		if idp == "" {
			continue
		}
		allowed, err := h.scopePolicy.Allow(ctx, accountID, link.GroupRole{
			Org:       trimFixedID(r.AccountID),
			IDP:       idp,
			Group:     strings.TrimSpace(r.IDPGroup),
			Role:      strings.TrimSpace(r.Role),
			ScopeType: strings.TrimSpace(r.ScopeType),
			ScopeID:   strings.TrimSpace(r.ScopeID),
		})
		if err != nil {
			return nil, fmt.Errorf("scim/groups: evaluate scope policy: %w", err)
		}
		if !allowed {
			continue
		}
		t := grantTuple{
			idp:       idp,
			role:      strings.TrimSpace(r.Role),
			scopeType: strings.TrimSpace(r.ScopeType),
			scopeID:   strings.TrimSpace(r.ScopeID),
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out, nil
}

func (h *Handler) siblingBackedGrantsTx(ctx context.Context, tx *gorm.DB, accountID string, others []*scimGroupRecord) (map[memberGrantPair]struct{}, error) {
	retained := make(map[memberGrantPair]struct{})
	byLowerName := make(map[string][]grantTuple)
	for _, g := range others {
		if len(g.Members) == 0 {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(g.DisplayName))
		mappings, ok := byLowerName[lower]
		if !ok {
			var err error
			mappings, err = h.validMappingsTx(ctx, tx, accountID, g.DisplayName)
			if err != nil {
				return nil, err
			}
			byLowerName[lower] = mappings
		}
		for uid := range g.Members {
			for _, m := range mappings {
				retained[memberGrantPair{userID: uid, tuple: m}] = struct{}{}
			}
		}
	}
	return retained, nil
}

func computeGrantDelta(oldMembers, newMembers map[string]struct{}, oldMappings, newMappings []grantTuple) (toGrant, toRevoke []memberGrantPair) {
	oldSet := make(map[memberGrantPair]struct{}, len(oldMembers)*len(oldMappings))
	for uid := range oldMembers {
		for _, m := range oldMappings {
			oldSet[memberGrantPair{userID: uid, tuple: m}] = struct{}{}
		}
	}
	newSet := make(map[memberGrantPair]struct{}, len(newMembers)*len(newMappings))
	for uid := range newMembers {
		for _, m := range newMappings {
			newSet[memberGrantPair{userID: uid, tuple: m}] = struct{}{}
		}
	}

	for pair := range newSet {
		if _, existed := oldSet[pair]; !existed {
			toGrant = append(toGrant, pair)
		}
	}
	for pair := range oldSet {
		if _, stillHas := newSet[pair]; !stillHas {
			toRevoke = append(toRevoke, pair)
		}
	}

	sortPairs := func(s []memberGrantPair) {
		sort.Slice(s, func(i, j int) bool {
			if s[i].userID != s[j].userID {
				return s[i].userID < s[j].userID
			}
			if s[i].tuple.idp != s[j].tuple.idp {
				return s[i].tuple.idp < s[j].tuple.idp
			}
			return s[i].tuple.role < s[j].tuple.role
		})
	}
	sortPairs(toGrant)
	sortPairs(toRevoke)
	return toGrant, toRevoke
}

func hasOwnerGrantRevocation(pairs []memberGrantPair) bool {
	for _, p := range pairs {
		if strings.EqualFold(strings.TrimSpace(p.tuple.role), ownerRoleName) {
			return true
		}
	}
	return false
}

func countActiveOwnersTx(tx *gorm.DB, accountID string) (int64, error) {
	casbinTable := (corestore.CasbinRule{}).TableName()
	domain := enforcer.DomainForAccount(accountID)
	var activeOwners int64
	if err := tx.Table("memberships AS m").
		Joins("INNER JOIN users AS u ON u.id = m.user_id").
		Where("m.account_id = ? AND LOWER(u.status) = ?", accountID, statusActive).
		Where(
			"(EXISTS (SELECT 1 FROM grants AS g WHERE g.account_id = m.account_id AND g.user_id = m.user_id AND LOWER(g.role) = ?) "+
				"OR EXISTS (SELECT 1 FROM "+casbinTable+" AS cr WHERE cr.ptype = ? AND cr.v0 = (CAST(? AS TEXT) || TRIM(m.user_id)) AND LOWER(cr.v1) = ? AND cr.v2 = ?))",
			ownerRoleName, "g", enforcer.UserSubjectPrefix, casbinOwnerSub, domain,
		).
		Distinct("m.user_id").
		Count(&activeOwners).Error; err != nil {
		return 0, fmt.Errorf("scim/groups: count active account owners: %w", err)
	}
	return activeOwners, nil
}

// validateActiveTenantMembersTx verifies every candidate memberID belongs to
// accountID's `memberships` and has `users.status = 'active'`. It returns the
// first missing/non-member ID or the first disabled member ID.
func validateActiveTenantMembersTx(tx *gorm.DB, accountID string, memberIDs []string) (missingID, disabledID string, err error) {
	type memberStatusRow struct {
		UserID string `gorm:"column:user_id"`
		Status string `gorm:"column:status"`
	}
	var rows []memberStatusRow
	if err := tx.Table("memberships AS m").
		Select("m.user_id, u.status").
		Joins("INNER JOIN users AS u ON u.id = m.user_id").
		Where("m.account_id = ? AND m.user_id IN ?", accountID, memberIDs).
		Scan(&rows).Error; err != nil {
		return "", "", fmt.Errorf("scim/groups: verify active member memberships: %w", err)
	}
	statusByID := make(map[string]string, len(rows))
	for _, r := range rows {
		statusByID[trimFixedID(r.UserID)] = strings.ToLower(strings.TrimSpace(r.Status))
	}
	for _, id := range memberIDs {
		st, ok := statusByID[id]
		if !ok {
			return id, "", nil
		}
		if st != statusActive {
			return "", id, nil
		}
	}
	return "", "", nil
}

// filterActiveTenantMembersTx returns the subset of memberIDs that currently
// have a membership in accountID AND an active `users` row (`status = active`).
func filterActiveTenantMembersTx(tx *gorm.DB, accountID string, memberIDs []string) (map[string]struct{}, error) {
	active := make(map[string]struct{}, len(memberIDs))
	if len(memberIDs) == 0 {
		return active, nil
	}
	var foundIDs []string
	if err := tx.Table("memberships AS m").
		Select("m.user_id").
		Joins("INNER JOIN users AS u ON u.id = m.user_id").
		Where("m.account_id = ? AND m.user_id IN ? AND LOWER(u.status) = ?", accountID, memberIDs, statusActive).
		Pluck("m.user_id", &foundIDs).Error; err != nil {
		return nil, fmt.Errorf("scim/groups: filter active tenant members: %w", err)
	}
	for _, id := range foundIDs {
		if trimmed := trimFixedID(id); trimmed != "" {
			active[trimmed] = struct{}{}
		}
	}
	return active, nil
}

func loadMemberDisplaysTx(tx *gorm.DB, accountID string, groups []*scimGroupRecord) (map[string]string, error) {
	idSet := make(map[string]struct{})
	for _, g := range groups {
		for uid := range g.Members {
			idSet[uid] = struct{}{}
		}
	}
	if len(idSet) == 0 {
		return nil, nil
	}
	ids := sortedKeys(idSet)
	var rows []corestore.User
	if err := tx.Table("users AS u").
		Select("u.id, u.email, u.display_name").
		Where("u.id IN ?", ids).
		Where("EXISTS (SELECT 1 FROM memberships AS m WHERE m.user_id = u.id AND m.account_id = ?)", accountID).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, u := range rows {
		uid := trimFixedID(u.ID)
		disp := derefTrim(u.DisplayName)
		if disp == "" {
			disp = strings.TrimSpace(u.Email)
		}
		if disp != "" {
			out[uid] = disp
		}
	}
	return out, nil
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, opName string) (enforcer.Principal, bool) {
	ctx := r.Context()
	p, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(p.Subject) == "" || strings.TrimSpace(p.AccountID) == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return enforcer.Principal{}, false
	}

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

func (h *Handler) handleMissingOrCrossTenantUser(w http.ResponseWriter, r *http.Request, p enforcer.Principal, opName, userID string) {
	ctx := r.Context()
	if h.userExistsGlobally(ctx, userID) {
		h.recordRefusalAudit(ctx, p, opName, "cross_tenant", http.StatusNotFound)
		h.logEvent(ctx, slog.LevelWarn, p.AccountID, "cross_tenant_member_not_found")
	} else {
		h.logEvent(ctx, slog.LevelWarn, p.AccountID, "member_not_found")
	}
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
	if err := h.ensureReady(ctx); err != nil {
		return err
	}
	return h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if h.isPostgres && accountID != "" {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return fmt.Errorf("scim/groups: set account context: %w", err)
			}
		}
		return fn(tx)
	})
}

func (h *Handler) appendAuditTx(tx *gorm.DB, accountID, actor, action, target, outcome string, at time.Time) error {
	if !h.hasAuditTable.Load() {
		return nil
	}
	acct := trimFixedID(accountID)
	if acct == "" {
		return nil
	}
	if h.isPostgres {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+acct).Error; err != nil {
			return fmt.Errorf("scim/groups: lock audit chain: %w", err)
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
		return fmt.Errorf("scim/groups: read audit chain tip: %w", tipErr)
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
		return fmt.Errorf("scim/groups: next audit ulid: %w", err)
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
		return fmt.Errorf("scim/groups: insert audit event: %w", err)
	}
	return nil
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, outcome string) {
	if h.logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func (h *Handler) beginIdempotency(ctx context.Context, accountID, method, target, key, reqHash string) (idempotencyEntry, bool, func(), bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	k := idempotencyKey{
		accountID: accountID,
		method:    method,
		target:    target,
		key:       key,
	}
	for {
		if err := ctx.Err(); err != nil {
			return idempotencyEntry{}, false, func() {}, false, err
		}
		now := h.clock.Now().UTC()
		h.idemMu.Lock()
		if entry, ok := h.idempotency[k]; ok {
			if now.Before(entry.expiresAt) {
				h.idemMu.Unlock()
				if entry.requestHash != reqHash {
					return idempotencyEntry{}, false, func() {}, true, nil
				}
				return entry, true, func() {}, false, nil
			}
			delete(h.idempotency, k)
		}
		if call, inflight := h.idemInflight[k]; inflight {
			h.idemMu.Unlock()
			select {
			case <-call.done:
				continue
			case <-ctx.Done():
				return idempotencyEntry{}, false, func() {}, false, ctx.Err()
			}
		}
		if err := ctx.Err(); err != nil {
			h.idemMu.Unlock()
			return idempotencyEntry{}, false, func() {}, false, err
		}
		call := &idemCall{done: make(chan struct{})}
		h.idemInflight[k] = call
		h.idemMu.Unlock()

		var once sync.Once
		release := func() {
			once.Do(func() {
				h.idemMu.Lock()
				delete(h.idemInflight, k)
				h.idemMu.Unlock()
				close(call.done)
			})
		}
		return idempotencyEntry{}, false, release, false, nil
	}
}

func (h *Handler) storeIdempotency(accountID, method, target, key string, entry idempotencyEntry) {
	k := idempotencyKey{
		accountID: accountID,
		method:    method,
		target:    target,
		key:       key,
	}
	now := h.clock.Now().UTC()
	h.idemMu.Lock()
	if len(h.idempotency) > 4096 {
		for ek, ev := range h.idempotency {
			if !now.Before(ev.expiresAt) {
				delete(h.idempotency, ek)
			}
		}
	}
	h.idempotency[k] = entry
	h.idemMu.Unlock()
}

func validateGroupFilterAttr(attr string) error {
	if attr == "" {
		return nil
	}
	norm := strings.ToLower(stripCoreGroupURN(strings.TrimSpace(attr)))
	switch norm {
	case "displayname", "externalid", "id", "members.value":
		return nil
	default:
		return scim.Bad(scim.InvalidFilter, "unsupported filter attribute")
	}
}

func matchesGroupFilter(g *scimGroupRecord, attr, val string) bool {
	if attr == "" {
		return true
	}
	norm := strings.ToLower(stripCoreGroupURN(strings.TrimSpace(attr)))
	switch norm {
	case "displayname":
		return strings.EqualFold(g.DisplayName, strings.TrimSpace(val))
	case "externalid":
		return g.ExternalID != "" && g.ExternalID == strings.TrimSpace(val)
	case "id":
		return g.ID == strings.TrimSpace(val)
	case "members.value":
		_, ok := g.Members[strings.TrimSpace(val)]
		return ok
	default:
		return false
	}
}

func stripCoreGroupURN(attr string) string {
	lower := strings.ToLower(attr)
	prefix := strings.ToLower(scim.SchemaGroup) + ":"
	if strings.HasPrefix(lower, prefix) {
		return attr[len(prefix):]
	}
	return attr
}

func toSCIMGroup(g *scimGroupRecord, memberDisplays map[string]string) gen.ScimGroup {
	created := g.CreatedAt.UTC()
	if created.IsZero() {
		created = time.Now().UTC()
	}
	lastMod := g.LastModified.UTC()
	if lastMod.IsZero() {
		lastMod = created
	}
	loc := "/scim/v2/Groups/" + g.ID
	memberType := "User"

	memberIDs := sortedKeys(g.Members)
	members := make([]gen.ScimGroupMember, 0, len(memberIDs))
	for _, uid := range memberIDs {
		ref := "/scim/v2/Users/" + uid
		m := gen.ScimGroupMember{
			Value: uid,
			Ref:   &ref,
			Type:  &memberType,
		}
		if disp := strings.TrimSpace(memberDisplays[uid]); disp != "" {
			d := disp
			m.Display = &d
		}
		members = append(members, m)
	}

	out := gen.ScimGroup{
		Schemas:     []string{scim.SchemaGroup},
		Id:          g.ID,
		DisplayName: g.DisplayName,
		Members:     &members,
		Meta: &gen.ScimMeta{
			ResourceType: "Group",
			Created:      &created,
			LastModified: &lastMod,
			Location:     &loc,
		},
	}
	if g.ExternalID != "" {
		ext := g.ExternalID
		out.ExternalId = &ext
	}
	return out
}

func groupToPatchMap(g *scimGroupRecord) map[string]any {
	memberIDs := sortedKeys(g.Members)
	members := make([]any, 0, len(memberIDs))
	for _, uid := range memberIDs {
		members = append(members, map[string]any{
			"value": uid,
			"$ref":  "/scim/v2/Users/" + uid,
			"type":  "User",
		})
	}
	m := map[string]any{
		"schemas":     []any{scim.SchemaGroup},
		"id":          g.ID,
		"displayName": g.DisplayName,
		"members":     members,
	}
	if g.ExternalID != "" {
		m["externalId"] = g.ExternalID
	}
	return m
}

func validateGroupPatchOps(ops []scim.PatchOperation) error {
	for i, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		if kind != "add" && kind != "replace" && kind != "remove" {
			return scim.Bad(scim.InvalidSyntax, "Operations[%d]: op must be add, replace, or remove", i)
		}
		normPath := strings.ToLower(stripCoreGroupURN(strings.TrimSpace(op.Path)))
		if kind == "remove" && normPath == "displayname" {
			return scim.Bad(scim.InvalidValue, "displayName is required and cannot be removed")
		}
		if (kind == "add" || kind == "replace") && normPath == "displayname" {
			if _, err := validateDisplayName(scim.Scalar(op.Value)); err != nil {
				return err
			}
		}
		if kind == "remove" && normPath == "members" && op.Value != nil {
			if _, err := canonicalizeMemberList(op.Value); err != nil {
				return err
			}
		}
		if (kind == "add" || kind == "replace") && normPath == "members" {
			if op.Value == nil {
				return scim.Bad(scim.InvalidValue, "members value must be a member object or list")
			}
			if _, err := canonicalizeMemberList(op.Value); err != nil {
				return err
			}
		}
		if (kind == "add" || kind == "replace") && normPath == "" {
			if obj, ok := op.Value.(map[string]any); ok {
				if err := validateNoPathMembersMap(obj); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateNoPathMembersMap(obj map[string]any) error {
	for k, v := range obj {
		if strings.EqualFold(k, scim.SchemaGroup) {
			if inner, ok := v.(map[string]any); ok {
				if err := validateNoPathMembersMap(inner); err != nil {
					return err
				}
			}
			continue
		}
		if strings.EqualFold(stripCoreGroupURN(k), "members") && v != nil {
			if _, err := canonicalizeMemberList(v); err != nil {
				return err
			}
		}
	}
	return nil
}

// normalizeGroupPatchOps canonicalizes member object keys case-insensitively
// (`"Value"` -> `"value"`, trimmed) so `ssokit/scim.ApplyPatch` (whose
// `removeAttr` looks up `"value"` case-sensitively) matches accurately, and
// treats a `remove` op on `path: "members"` with an empty list `[]` as a no-op
// rather than letting `ssokit/scim.removeAttr` wipe all members.
func normalizeGroupPatchOps(ops []scim.PatchOperation) ([]scim.PatchOperation, error) {
	out := make([]scim.PatchOperation, 0, len(ops))
	for _, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		normPath := strings.ToLower(stripCoreGroupURN(strings.TrimSpace(op.Path)))

		switch {
		case kind == "remove" && normPath == "members":
			if op.Value == nil {
				out = append(out, op)
				continue
			}
			canonical, err := canonicalizeMemberList(op.Value)
			if err != nil {
				return nil, err
			}
			if len(canonical) == 0 {
				// Empty removal list is a no-op; never pass [] to ssokit/scim.removeAttr
				// which interprets empty slices as deleting the entire attribute.
				continue
			}
			op.Value = canonical
			out = append(out, op)

		case (kind == "add" || kind == "replace") && normPath == "members":
			canonical, err := canonicalizeMemberList(op.Value)
			if err != nil {
				return nil, err
			}
			op.Value = canonical
			out = append(out, op)

		case (kind == "add" || kind == "replace") && normPath == "":
			if obj, ok := op.Value.(map[string]any); ok {
				normObj, err := canonicalizeNoPathMembersMap(obj)
				if err != nil {
					return nil, err
				}
				op.Value = normObj
			}
			out = append(out, op)

		default:
			out = append(out, op)
		}
	}
	return out, nil
}

func canonicalizeNoPathMembersMap(obj map[string]any) (map[string]any, error) {
	cp := make(map[string]any, len(obj))
	for k, v := range obj {
		if strings.EqualFold(k, scim.SchemaGroup) {
			if inner, ok := v.(map[string]any); ok {
				normInner, err := canonicalizeNoPathMembersMap(inner)
				if err != nil {
					return nil, err
				}
				cp[k] = normInner
				continue
			}
		}
		if strings.EqualFold(stripCoreGroupURN(k), "members") && v != nil {
			canonical, err := canonicalizeMemberList(v)
			if err != nil {
				return nil, err
			}
			cp[k] = canonical
			continue
		}
		cp[k] = v
	}
	return cp, nil
}

func canonicalizeMemberList(v any) ([]any, error) {
	if v == nil {
		return nil, nil
	}
	var items []any
	switch raw := v.(type) {
	case []any:
		items = raw
	case map[string]any:
		items = []any{raw}
	default:
		return nil, scim.Bad(scim.InvalidValue, "members must be an array of member objects")
	}

	out := make([]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			return nil, scim.Bad(scim.InvalidValue, "each member entry must be an object with a non-empty value")
		}
		uid := strings.TrimSpace(scim.Scalar(scim.Lookup(m, "value")))
		if uid == "" || hasControlChar(uid) {
			return nil, scim.Bad(scim.InvalidValue, "each member entry requires a non-empty value")
		}
		canon := make(map[string]any, len(m))
		for k, val := range m {
			if strings.EqualFold(k, "value") {
				continue
			}
			canon[k] = val
		}
		canon["value"] = uid
		out = append(out, canon)
	}
	return out, nil
}

func extractMemberIDs(v any) ([]string, error) {
	canonical, err := canonicalizeMemberList(v)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(canonical))
	out := make([]string, 0, len(canonical))
	for _, item := range canonical {
		m := item.(map[string]any)
		uid := m["value"].(string)
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		out = append(out, uid)
	}
	sort.Strings(out)
	return out, nil
}

func validateDisplayName(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", scim.Bad(scim.InvalidValue, "displayName is required")
	}
	if len(v) > maxDisplayNameLen || hasControlChar(v) {
		return "", scim.Bad(scim.InvalidValue, "displayName is invalid")
	}
	return v, nil
}

func validateExternalID(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if len(v) > maxExternalIDLen || hasControlChar(v) {
		return "", scim.Bad(scim.InvalidValue, "externalId is invalid")
	}
	return v, nil
}

func validateOptionalSchemas(payload map[string]any, requiredURN string) error {
	raw, ok := payload[scim.KeyOf(payload, "schemas")]
	if !ok || raw == nil {
		return nil
	}
	list, isList := raw.([]any)
	if !isList || len(list) == 0 {
		return scim.Bad(scim.InvalidSyntax, "schemas must be a non-empty array of strings")
	}
	found := false
	for _, item := range list {
		s, ok := item.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return scim.Bad(scim.InvalidSyntax, "schemas entries must be non-empty strings")
		}
		if strings.EqualFold(strings.TrimSpace(s), requiredURN) {
			found = true
		}
	}
	if !found {
		return scim.Bad(scim.InvalidSyntax, "schemas must include %s", requiredURN)
	}
	return nil
}

func decodeJSONObject(body []byte, dst any) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return scim.Bad(scim.InvalidSyntax, "request body must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return scim.Bad(scim.InvalidSyntax, "malformed JSON request body")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return scim.Bad(scim.InvalidSyntax, "request body must contain a single JSON object")
	}
	return nil
}

func readBoundedBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	reader := http.MaxBytesReader(w, r.Body, maxBytes)
	defer func() { _ = reader.Close() }()
	return io.ReadAll(reader)
}

func extractIdempotencyKey(r *http.Request, paramKey *gen.IdempotencyKey) (string, bool, bool) {
	if r != nil {
		vals := r.Header.Values("Idempotency-Key")
		if len(vals) > 1 {
			return "", false, false
		}
		if len(vals) == 1 {
			k := strings.TrimSpace(vals[0])
			if k == "" {
				return "", false, false
			}
			return k, true, true
		}
	}
	if paramKey != nil {
		k := strings.TrimSpace(*paramKey)
		if k == "" {
			return "", false, false
		}
		return k, true, true
	}
	return "", false, true
}

func hashCanonicalRequest(method, target string, body []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(target))
	_, _ = h.Write([]byte{'\n'})
	trimmed := bytes.TrimSpace(body)
	var canonical any
	if len(trimmed) > 0 && json.Unmarshal(trimmed, &canonical) == nil {
		if norm, err := json.Marshal(canonical); err == nil {
			_, _ = h.Write(norm)
			return hex.EncodeToString(h.Sum(nil))
		}
	}
	_, _ = h.Write(trimmed)
	return hex.EncodeToString(h.Sum(nil))
}

func requestedTargetAccount(r *http.Request) string {
	if r == nil {
		return ""
	}
	for _, hdr := range []string{"X-Hugo-Account", "X-Account-Id"} {
		if v := strings.TrimSpace(r.Header.Get(hdr)); v != "" {
			return v
		}
	}
	for _, key := range []string{"account_id", "account"} {
		if v := strings.TrimSpace(r.URL.Query().Get(key)); v != "" {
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
	if p.AccountID != "" && strings.EqualFold(t, p.AccountID) {
		return true
	}
	if p.AccountSlug != "" && strings.EqualFold(t, p.AccountSlug) {
		return true
	}
	return false
}

func sanitizeAuditActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" || strings.Contains(trimmed, "@") {
		return "scim"
	}
	return trimmed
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
	raw, err := json.Marshal(body)
	if err != nil {
		writeInternalSCIMError(w, r)
		return
	}
	writeRawSCIMResponse(w, status, location, raw)
}

func writeRawSCIMResponse(w http.ResponseWriter, status int, location string, body []byte) {
	if w.Header().Get(buildinfo.HeaderVersion) == "" {
		w.Header().Set(buildinfo.HeaderVersion, buildinfo.FullVersion())
	}
	if w.Header().Get(buildinfo.HeaderCommit) == "" {
		w.Header().Set(buildinfo.HeaderCommit, buildinfo.ShortHash())
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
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
	w.Header().Set("Cache-Control", "no-store")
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

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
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

// scimGroupsServer wraps a base gen.ServerInterface to serve the 4 SCIM 2.0
// Groups operations while delegating every other operation to base.
type scimGroupsServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all four SCIM 2.0 Groups operations are
// served by h while every other operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newSCIMGroupsServer(base, h, nil)
	s.resolve()
	return s
}

func newSCIMGroupsServer(base gen.ServerInterface, h *Handler, a *app.App) *scimGroupsServer {
	if prev, ok := base.(*scimGroupsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &scimGroupsServer{handler: h, base: base, app: a}
}

func (s *scimGroupsServer) resolve() {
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

func (s *scimGroupsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *scimGroupsServer) ScimListGroups(w http.ResponseWriter, r *http.Request, params gen.ScimListGroupsParams) {
	s.handler.ScimListGroups(w, r, params)
}

func (s *scimGroupsServer) ScimCreateGroup(w http.ResponseWriter, r *http.Request, params gen.ScimCreateGroupParams) {
	s.handler.ScimCreateGroup(w, r, params)
}

func (s *scimGroupsServer) ScimPatchGroup(w http.ResponseWriter, r *http.Request, id string, params gen.ScimPatchGroupParams) {
	s.handler.ScimPatchGroup(w, r, id, params)
}

func (s *scimGroupsServer) ScimDeleteGroup(w http.ResponseWriter, r *http.Request, id string, params gen.ScimDeleteGroupParams) {
	s.handler.ScimDeleteGroup(w, r, id, params)
}

// WireApp wires SCIM 2.0 Groups provisioning (`scimListGroups`,
// `scimCreateGroup`, `scimPatchGroup`, `scimDeleteGroup`) into hugo-cloud's
// API App from `cmd/hugo-cloud/wire.go` whenever `core.store` is registered.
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

	a.Repos.Register("auth.scim.groups.handler", handler)

	srv := newSCIMGroupsServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}
