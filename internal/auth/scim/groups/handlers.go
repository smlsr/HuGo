// Package groups implements SCIM 2.0 Groups provisioning (RFC 7643 / RFC 7644)
// mapped to HUGO `grants` and Casbin `g` rows through `internal/authz/grants`
// (`grants.Apply` with `granted_by = sso:<idp>`) and `sso_group_mappings`
// validated by `directory.ScopePolicyChecker`, under Casbin `(scim, admin)`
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
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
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

	scimAuthzObj = "scim"
	scimAuthzAct = "admin"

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
	// `users`, `memberships`, `grants`, `sso_group_mappings`, and `casbin_rule`.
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

type accountGroupName struct {
	accountID string
	lowerName string
}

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

func (r *scimGroupRecord) clone() *scimGroupRecord {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Members = make(map[string]struct{}, len(r.Members))
	for id := range r.Members {
		cp.Members[id] = struct{}{}
	}
	return &cp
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
type Handler struct {
	store              *corestore.Store
	db                 *gorm.DB
	isPostgres         bool
	hasAuditTable      bool
	enforcer           *enforcer.Enforcer
	grantSyncer        *grants.Syncer
	scopePolicy        *directory.ScopePolicyChecker
	skipHandlerEnforce bool
	auditor            enforcer.AuditRecorder
	clock              ports.Clock
	logger             *slog.Logger

	acctMuLock sync.Mutex
	acctLocks  map[string]*sync.Mutex

	groupsMu          sync.Mutex
	groupsByID        map[string]*scimGroupRecord
	groupsByName      map[accountGroupName]string
	deletedMappingIDs map[string]struct{}

	idemMu       sync.Mutex
	idempotency  map[idempotencyKey]idempotencyEntry
	idemInflight map[idempotencyKey]*idemCall
}

// NewHandler validates cfg and returns a SCIM 2.0 Groups Handler.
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
	hasAudit := db.Migrator().HasTable("audit_events")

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
		hasAuditTable:      hasAudit,
		enforcer:           cfg.Enforcer,
		grantSyncer:        syncer,
		scopePolicy:        sp,
		skipHandlerEnforce: cfg.SkipHandlerEnforce,
		auditor:            cfg.Auditor,
		clock:              clk,
		logger:             logger,
		acctLocks:          make(map[string]*sync.Mutex),
		groupsByID:         make(map[string]*scimGroupRecord),
		groupsByName:       make(map[accountGroupName]string),
		deletedMappingIDs:  make(map[string]struct{}),
		idempotency:        make(map[idempotencyKey]idempotencyEntry),
		idemInflight:       make(map[idempotencyKey]*idemCall),
	}, nil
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

	if err := h.hydrateMappedGroups(r.Context(), p.AccountID); err != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "list_error")
		writeInternalSCIMError(w, r)
		return
	}

	allGroups := h.snapshotAccountGroups(p.AccountID)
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

	memberDisplays, err := h.loadMemberDisplays(r.Context(), p.AccountID, page)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "list_error")
		writeInternalSCIMError(w, r)
		return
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
// SCIM Group and applying any mapped roles for initial members via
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
		entry, replayed, release, conflict := h.beginIdempotency(r.Context(), p.AccountID, r.Method, "/scim/v2/Groups", idemKey, reqHash)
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

	lowerName := strings.ToLower(displayName)
	var supersededMappingID string
	h.groupsMu.Lock()
	if existingID, exists := h.groupsByName[accountGroupName{accountID: p.AccountID, lowerName: lowerName}]; exists {
		if existing := h.groupsByID[existingID]; existing != nil {
			if !existing.FromMapping {
				h.groupsMu.Unlock()
				h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "group_conflict")
				writeSCIMError(w, r, scim.Err(http.StatusConflict, scim.Uniqueness, "a group with that displayName already exists"))
				return
			}
			supersededMappingID = existing.ID
		}
	}
	h.groupsMu.Unlock()

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	groupID := corestore.NewULID()

	var (
		rulesChanged    int64
		missingMemberID string
	)
	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		if len(memberIDs) > 0 {
			missing, err := findMissingTenantMemberTx(tx, p.AccountID, memberIDs)
			if err != nil {
				return err
			}
			if missing != "" {
				missingMemberID = missing
				return errMemberNotFound
			}
		}

		mappings, err := h.validMappingsTx(r.Context(), tx, p.AccountID, displayName)
		if err != nil {
			return err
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

		if err := h.appendAuditTx(tx, p.AccountID, sanitizeAuditActor(p.Subject), auditActionCreated, groupID, "allow", now); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		if errors.Is(txErr, errMemberNotFound) {
			h.handleMissingOrCrossTenantUser(w, r, p, "scimCreateGroup", missingMemberID)
			return
		}
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "create_error")
		writeInternalSCIMError(w, r)
		return
	}

	rec := &scimGroupRecord{
		ID:           groupID,
		AccountID:    p.AccountID,
		DisplayName:  displayName,
		ExternalID:   externalID,
		Members:      make(map[string]struct{}, len(memberIDs)),
		CreatedAt:    now,
		LastModified: now,
		FromMapping:  false,
	}
	for _, uid := range memberIDs {
		rec.Members[uid] = struct{}{}
	}

	h.groupsMu.Lock()
	if supersededMappingID != "" {
		delete(h.groupsByID, supersededMappingID)
		h.deletedMappingIDs[supersededMappingID] = struct{}{}
	}
	h.groupsByID[rec.ID] = rec
	h.groupsByName[accountGroupName{accountID: p.AccountID, lowerName: lowerName}] = rec.ID
	h.groupsMu.Unlock()

	if rulesChanged > 0 {
		if err := h.grantSyncer.Notify(r.Context()); err != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "notify_failed")
		}
	}

	memberDisplays, err := h.loadMemberDisplays(r.Context(), p.AccountID, []*scimGroupRecord{rec})
	if err != nil {
		memberDisplays = nil
	}

	scimGroup := toSCIMGroup(rec, memberDisplays)
	loc := "/scim/v2/Groups/" + rec.ID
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
		entry, replayed, release, conflict := h.beginIdempotency(r.Context(), p.AccountID, r.Method, target, idemKey, reqHash)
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

	unlock := h.lockAccount(p.AccountID)
	defer unlock()

	existing, crossTenant, err := h.lookupGroupForAccount(r.Context(), p.AccountID, groupID)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "lookup_error")
		writeInternalSCIMError(w, r)
		return
	}
	if existing == nil {
		if crossTenant {
			h.recordRefusalAudit(r.Context(), p, "scimPatchGroup", "cross_tenant", http.StatusNotFound)
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "cross_tenant_not_found")
		} else {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "not_found")
		}
		writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
		return
	}

	resMap := groupToPatchMap(existing)
	normOps := normalizeGroupPatchOps(patchReq.Operations)
	if err := scim.ApplyPatch(resMap, normOps); err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "patch_invalid")
		writeSCIMError(w, r, err)
		return
	}

	newDisplayName, err := validateDisplayName(scim.Scalar(scim.Lookup(resMap, "displayName")))
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_display_name")
		writeSCIMError(w, r, err)
		return
	}
	newExternalID, err := validateExternalID(scim.Scalar(scim.Lookup(resMap, "externalId")))
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_external_id")
		writeSCIMError(w, r, err)
		return
	}
	newMembersList, err := extractMemberIDs(scim.Lookup(resMap, "members"))
	if err != nil {
		h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "invalid_members")
		writeSCIMError(w, r, err)
		return
	}

	oldLower := strings.ToLower(existing.DisplayName)
	newLower := strings.ToLower(newDisplayName)
	if oldLower != newLower {
		h.groupsMu.Lock()
		conflictID, exists := h.groupsByName[accountGroupName{accountID: p.AccountID, lowerName: newLower}]
		if exists && conflictID != existing.ID {
			if other := h.groupsByID[conflictID]; other != nil && !other.FromMapping {
				h.groupsMu.Unlock()
				h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "group_conflict")
				writeSCIMError(w, r, scim.Err(http.StatusConflict, scim.Uniqueness, "a group with that displayName already exists"))
				return
			}
		}
		h.groupsMu.Unlock()
	}

	newMemberSet := make(map[string]struct{}, len(newMembersList))
	for _, uid := range newMembersList {
		newMemberSet[uid] = struct{}{}
	}

	var addedMembers []string
	for _, uid := range newMembersList {
		if _, had := existing.Members[uid]; !had {
			addedMembers = append(addedMembers, uid)
		}
	}
	var removedMembers []string
	for uid := range existing.Members {
		if _, has := newMemberSet[uid]; !has {
			removedMembers = append(removedMembers, uid)
		}
	}
	sort.Strings(addedMembers)
	sort.Strings(removedMembers)

	// Snapshot other groups in the same account to avoid revoking an SSO grant
	// still backed by a sibling group mapped to the same (idp, role, scope).
	otherGroups := h.snapshotOtherAccountGroups(p.AccountID, existing.ID)

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	var (
		rulesChanged    int64
		missingMemberID string
	)

	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		if len(addedMembers) > 0 {
			missing, err := findMissingTenantMemberTx(tx, p.AccountID, addedMembers)
			if err != nil {
				return err
			}
			if missing != "" {
				missingMemberID = missing
				return errMemberNotFound
			}
		}

		oldMappings, err := h.validMappingsTx(r.Context(), tx, p.AccountID, existing.DisplayName)
		if err != nil {
			return err
		}
		newMappings := oldMappings
		if newDisplayName != existing.DisplayName {
			newMappings, err = h.validMappingsTx(r.Context(), tx, p.AccountID, newDisplayName)
			if err != nil {
				return err
			}
		}

		toGrant, toRevoke := computeGrantDelta(existing.Members, newMemberSet, oldMappings, newMappings)

		// Filter out revocations still backed by another SCIM group in this account.
		var retainedBySibling map[memberGrantPair]struct{}
		if len(toRevoke) > 0 && len(otherGroups) > 0 {
			retainedBySibling, err = h.siblingBackedGrantsTx(r.Context(), tx, p.AccountID, otherGroups)
			if err != nil {
				return err
			}
		}

		for _, pair := range toRevoke {
			if _, kept := retainedBySibling[pair]; kept {
				continue
			}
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

		if err := h.appendAuditTx(tx, p.AccountID, sanitizeAuditActor(p.Subject), auditActionUpdated, existing.ID, "allow", now); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		if errors.Is(txErr, errMemberNotFound) {
			h.handleMissingOrCrossTenantUser(w, r, p, "scimPatchGroup", missingMemberID)
			return
		}
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "patch_error")
		writeInternalSCIMError(w, r)
		return
	}

	updated := &scimGroupRecord{
		ID:           existing.ID,
		AccountID:    p.AccountID,
		DisplayName:  newDisplayName,
		ExternalID:   newExternalID,
		Members:      newMemberSet,
		CreatedAt:    existing.CreatedAt,
		LastModified: now,
		FromMapping:  false,
	}

	h.groupsMu.Lock()
	if oldLower != newLower {
		if curID, ok := h.groupsByName[accountGroupName{accountID: p.AccountID, lowerName: oldLower}]; ok && curID == existing.ID {
			delete(h.groupsByName, accountGroupName{accountID: p.AccountID, lowerName: oldLower})
		}
		if prevID, ok := h.groupsByName[accountGroupName{accountID: p.AccountID, lowerName: newLower}]; ok && prevID != existing.ID {
			if prev := h.groupsByID[prevID]; prev != nil && prev.FromMapping {
				delete(h.groupsByID, prevID)
				h.deletedMappingIDs[prevID] = struct{}{}
			}
		}
	}
	h.groupsByID[updated.ID] = updated
	h.groupsByName[accountGroupName{accountID: p.AccountID, lowerName: newLower}] = updated.ID
	h.groupsMu.Unlock()

	if rulesChanged > 0 {
		if err := h.grantSyncer.Notify(r.Context()); err != nil {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "notify_failed")
		}
	}

	memberDisplays, err := h.loadMemberDisplays(r.Context(), p.AccountID, []*scimGroupRecord{updated})
	if err != nil {
		memberDisplays = nil
	}

	scimGroup := toSCIMGroup(updated, memberDisplays)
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
// `grants.Apply` and removing the SCIM Group resource.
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
		_, replayed, release, conflict := h.beginIdempotency(r.Context(), p.AccountID, r.Method, target, idemKey, reqHash)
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

	existing, crossTenant, err := h.lookupGroupForAccount(r.Context(), p.AccountID, groupID)
	if err != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "lookup_error")
		writeInternalSCIMError(w, r)
		return
	}
	if existing == nil {
		if crossTenant {
			h.recordRefusalAudit(r.Context(), p, "scimDeleteGroup", "cross_tenant", http.StatusNotFound)
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "cross_tenant_not_found")
		} else {
			h.logEvent(r.Context(), slog.LevelWarn, p.AccountID, "not_found")
		}
		writeSCIMError(w, r, scim.Err(http.StatusNotFound, "", "resource not found"))
		return
	}

	otherGroups := h.snapshotOtherAccountGroups(p.AccountID, existing.ID)
	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	var rulesChanged int64

	txErr := h.runTx(r.Context(), p.AccountID, func(tx *gorm.DB) error {
		mappings, err := h.validMappingsTx(r.Context(), tx, p.AccountID, existing.DisplayName)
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

		memberIDs := sortedKeys(existing.Members)
		for _, uid := range memberIDs {
			for _, m := range mappings {
				pair := memberGrantPair{userID: uid, tuple: m}
				if _, kept := retainedBySibling[pair]; kept {
					continue
				}
				res, err := h.grantSyncer.Apply(tx, grants.Change{
					Action: grants.ActionRevoke,
					Grant: corestore.Grant{
						AccountID: p.AccountID,
						UserID:    uid,
						Role:      m.role,
						ScopeType: m.scopeType,
						ScopeID:   m.scopeID,
						GrantedBy: grants.GrantedBySSOPrefix + m.idp,
					},
				})
				if err != nil {
					return fmt.Errorf("scim/groups: revoke member grant on delete: %w", err)
				}
				rulesChanged += res.RuleInserted + res.RuleDeleted
			}
		}

		if err := h.appendAuditTx(tx, p.AccountID, sanitizeAuditActor(p.Subject), auditActionDeleted, existing.ID, "allow", now); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		h.logEvent(r.Context(), slog.LevelError, p.AccountID, "delete_error")
		writeInternalSCIMError(w, r)
		return
	}

	h.groupsMu.Lock()
	delete(h.groupsByID, existing.ID)
	lowerName := strings.ToLower(existing.DisplayName)
	if curID, ok := h.groupsByName[accountGroupName{accountID: p.AccountID, lowerName: lowerName}]; ok && curID == existing.ID {
		delete(h.groupsByName, accountGroupName{accountID: p.AccountID, lowerName: lowerName})
	}
	if existing.FromMapping {
		h.deletedMappingIDs[existing.ID] = struct{}{}
	}
	h.groupsMu.Unlock()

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

var errMemberNotFound = errors.New("scim/groups: member not found in tenant")

func (h *Handler) hydrateMappedGroups(ctx context.Context, accountID string) error {
	var rows []corestore.SSOGroupMapping
	err := h.runTx(ctx, accountID, func(tx *gorm.DB) error {
		return tx.Table((corestore.SSOGroupMapping{}).TableName()).
			Where("account_id = ?", accountID).
			Order("id ASC").
			Find(&rows).Error
	})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	type groupSeed struct {
		id          string
		displayName string
		rows        []corestore.SSOGroupMapping
	}
	byName := make(map[string]*groupSeed)
	order := make([]string, 0)
	for _, r := range rows {
		name := strings.TrimSpace(r.IDPGroup)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		seed, ok := byName[lower]
		if !ok {
			seed = &groupSeed{id: trimFixedID(r.ID), displayName: name}
			byName[lower] = seed
			order = append(order, lower)
		}
		seed.rows = append(seed.rows, r)
	}

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	for _, lower := range order {
		seed := byName[lower]
		h.groupsMu.Lock()
		_, existsByName := h.groupsByName[accountGroupName{accountID: accountID, lowerName: lower}]
		_, wasDeleted := h.deletedMappingIDs[seed.id]
		h.groupsMu.Unlock()
		if existsByName || wasDeleted {
			continue
		}

		members, err := h.hydrateMembersFromGrants(ctx, accountID, seed.rows)
		if err != nil {
			return err
		}

		rec := &scimGroupRecord{
			ID:           seed.id,
			AccountID:    accountID,
			DisplayName:  seed.displayName,
			Members:      members,
			CreatedAt:    now,
			LastModified: now,
			FromMapping:  true,
		}
		h.groupsMu.Lock()
		if _, exists := h.groupsByName[accountGroupName{accountID: accountID, lowerName: lower}]; !exists {
			if _, deleted := h.deletedMappingIDs[rec.ID]; !deleted {
				h.groupsByID[rec.ID] = rec
				h.groupsByName[accountGroupName{accountID: accountID, lowerName: lower}] = rec.ID
			}
		}
		h.groupsMu.Unlock()
	}
	return nil
}

func (h *Handler) hydrateMembersFromGrants(ctx context.Context, accountID string, mappings []corestore.SSOGroupMapping) (map[string]struct{}, error) {
	members := make(map[string]struct{})
	err := h.runTx(ctx, accountID, func(tx *gorm.DB) error {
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
				return err
			}
			if !allowed {
				continue
			}
			var userIDs []string
			if err := tx.Table("grants AS g").
				Select("DISTINCT g.user_id").
				Where("g.account_id = ? AND g.role = ? AND g.scope_type = ? AND g.scope_id = ? AND g.granted_by = ?",
					accountID, strings.TrimSpace(m.Role), strings.TrimSpace(m.ScopeType), strings.TrimSpace(m.ScopeID),
					grants.GrantedBySSOPrefix+strings.TrimSpace(m.IDP)).
				Where("EXISTS (SELECT 1 FROM memberships AS mem WHERE mem.account_id = g.account_id AND mem.user_id = g.user_id)").
				Pluck("g.user_id", &userIDs).Error; err != nil {
				return err
			}
			for _, uid := range userIDs {
				uid = trimFixedID(uid)
				if uid != "" {
					members[uid] = struct{}{}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return members, nil
}

func (h *Handler) lookupGroupForAccount(ctx context.Context, accountID, groupID string) (*scimGroupRecord, bool, error) {
	h.groupsMu.Lock()
	if rec, ok := h.groupsByID[groupID]; ok {
		cp := rec.clone()
		h.groupsMu.Unlock()
		if cp.AccountID != accountID {
			return nil, true, nil
		}
		return cp, false, nil
	}
	_, wasDeleted := h.deletedMappingIDs[groupID]
	h.groupsMu.Unlock()
	if wasDeleted {
		return nil, false, nil
	}

	// Fall back to `sso_group_mappings` for pre-seeded mapped groups addressable
	// directly by mapping ID before a list or create call.
	var row corestore.SSOGroupMapping
	err := h.runTx(ctx, accountID, func(tx *gorm.DB) error {
		return tx.Table((corestore.SSOGroupMapping{}).TableName()).
			Where("id = ? AND account_id = ?", groupID, accountID).
			Take(&row).Error
	})
	if err == nil {
		if hydErr := h.hydrateMappedGroups(ctx, accountID); hydErr != nil {
			return nil, false, hydErr
		}
		h.groupsMu.Lock()
		rec := h.groupsByID[groupID].clone()
		h.groupsMu.Unlock()
		if rec != nil && rec.AccountID == accountID {
			return rec, false, nil
		}
		return nil, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	// Check globally whether the ID belongs to another tenant so we can emit a
	// cross-tenant refusal audit while still returning an identical 404 body.
	var foreignCount int64
	if countErr := h.db.WithContext(ctx).
		Table((corestore.SSOGroupMapping{}).TableName()).
		Where("id = ?", groupID).
		Count(&foreignCount).Error; countErr == nil && foreignCount > 0 {
		return nil, true, nil
	}

	return nil, false, nil
}

func (h *Handler) snapshotAccountGroups(accountID string) []*scimGroupRecord {
	h.groupsMu.Lock()
	defer h.groupsMu.Unlock()
	out := make([]*scimGroupRecord, 0)
	for _, g := range h.groupsByID {
		if g.AccountID == accountID {
			out = append(out, g.clone())
		}
	}
	return out
}

func (h *Handler) snapshotOtherAccountGroups(accountID, excludeID string) []*scimGroupRecord {
	h.groupsMu.Lock()
	defer h.groupsMu.Unlock()
	out := make([]*scimGroupRecord, 0)
	for _, g := range h.groupsByID {
		if g.AccountID == accountID && g.ID != excludeID {
			out = append(out, g.clone())
		}
	}
	return out
}

func (h *Handler) validMappingsTx(ctx context.Context, tx *gorm.DB, accountID, groupName string) ([]grantTuple, error) {
	var rows []corestore.SSOGroupMapping
	if err := tx.WithContext(ctx).
		Table((corestore.SSOGroupMapping{}).TableName()).
		Where("account_id = ? AND idp_group = ?", accountID, groupName).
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
	byGroupName := make(map[string][]grantTuple)
	for _, g := range others {
		if len(g.Members) == 0 {
			continue
		}
		mappings, ok := byGroupName[g.DisplayName]
		if !ok {
			var err error
			mappings, err = h.validMappingsTx(ctx, tx, accountID, g.DisplayName)
			if err != nil {
				return nil, err
			}
			byGroupName[g.DisplayName] = mappings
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

func findMissingTenantMemberTx(tx *gorm.DB, accountID string, memberIDs []string) (string, error) {
	var foundIDs []string
	if err := tx.Table("memberships").
		Select("user_id").
		Where("account_id = ? AND user_id IN ?", accountID, memberIDs).
		Pluck("user_id", &foundIDs).Error; err != nil {
		return "", fmt.Errorf("scim/groups: verify member memberships: %w", err)
	}
	found := make(map[string]struct{}, len(foundIDs))
	for _, id := range foundIDs {
		found[trimFixedID(id)] = struct{}{}
	}
	for _, id := range memberIDs {
		if _, ok := found[id]; !ok {
			return id, nil
		}
	}
	return "", nil
}

func (h *Handler) loadMemberDisplays(ctx context.Context, accountID string, groups []*scimGroupRecord) (map[string]string, error) {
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
	err := h.runTx(ctx, accountID, func(tx *gorm.DB) error {
		return tx.Table("users AS u").
			Select("u.id, u.email, u.display_name").
			Where("u.id IN ?", ids).
			Where("EXISTS (SELECT 1 FROM memberships AS m WHERE m.user_id = u.id AND m.account_id = ?)", accountID).
			Scan(&rows).Error
	})
	if err != nil {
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
	if !h.hasAuditTable {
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
		if entry, ok := h.idempotency[k]; ok {
			if now.Before(entry.expiresAt) {
				h.idemMu.Unlock()
				if entry.requestHash != reqHash {
					return idempotencyEntry{}, false, func() {}, true
				}
				return entry, true, func() {}, false
			}
			delete(h.idempotency, k)
		}
		if call, inflight := h.idemInflight[k]; inflight {
			h.idemMu.Unlock()
			select {
			case <-call.done:
				continue
			case <-ctx.Done():
				return idempotencyEntry{}, false, func() {}, false
			}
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
		return idempotencyEntry{}, false, release, false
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
			if _, err := extractMemberIDs(op.Value); err != nil {
				return err
			}
		}
		if (kind == "add" || kind == "replace") && normPath == "members" {
			if op.Value == nil {
				return scim.Bad(scim.InvalidValue, "members value must be a member object or list")
			}
			if _, err := extractMemberIDs(op.Value); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeGroupPatchOps(ops []scim.PatchOperation) []scim.PatchOperation {
	out := make([]scim.PatchOperation, len(ops))
	for i, op := range ops {
		out[i] = op
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		normPath := strings.ToLower(stripCoreGroupURN(strings.TrimSpace(op.Path)))
		if kind == "remove" && normPath == "members" {
			if m, ok := op.Value.(map[string]any); ok {
				out[i].Value = []any{m}
			}
		}
	}
	return out
}

func extractMemberIDs(v any) ([]string, error) {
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

	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			return nil, scim.Bad(scim.InvalidValue, "each member entry must be an object with a non-empty value")
		}
		uid := strings.TrimSpace(scim.Scalar(scim.Lookup(m, "value")))
		if uid == "" || hasControlChar(uid) {
			return nil, scim.Bad(scim.InvalidValue, "each member entry requires a non-empty value")
		}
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
