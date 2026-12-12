package directory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ttec-digital-humanify/ssokit/link"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	authTypeSSO     = "sso"
	statusActive    = "active"
	auditKindSSO    = "auth.sso"
	logEventName    = "auth.auth_directory"
	maxFixedIDLen   = 26
	unknownOrgValue = "*"
)

// Compile-time check that *Directory satisfies ssokit's link.Directory.
var _ link.Directory = (*Directory)(nil)

// AccountHost is attached to link.Account.Host so callers (such as SSO login
// completion and multi-account chooser handlers) receive HUGO's resolved user,
// account, and membership metadata without extra database round-trips.
type AccountHost struct {
	MembershipID string
	AccountID    string
	AccountSlug  string
	UserID       string
	Email        string
	DisplayName  string
	AuthType     string
	Status       string
}

// GrantSyncHook is an optional transactional callback invoked inside ApplySync
// whenever grants are inserted or removed, allowing AUTH-GRANT-SYNC to mirror
// Casbin `g` rows atomically in the same database transaction.
type GrantSyncHook func(ctx context.Context, tx *gorm.DB, accountID, userID string, added, removed []corestore.Grant) error

// Config configures a SQL-backed Directory over HUGO's core and audit tables.
type Config struct {
	// DB is the GORM handle backing `accounts`, `users`, `memberships`,
	// `grants`, `sso_group_mappings`, and `audit_events`. If nil, Store.DB()
	// is used.
	DB *gorm.DB
	// Store is an optional corestore.Store; used when DB is nil.
	Store *corestore.Store
	// Clock supplies timestamps when events or grants omit them. Defaults to
	// ports.RealClock{}.
	Clock ports.Clock
	// Logger receives structured `auth.auth_directory` events (never logging
	// e-mail addresses, tokens, or secrets). Defaults to slog.DiscardHandler.
	Logger *slog.Logger
	// OnGrantsChanged is an optional hook called inside ApplySync's transaction
	// when grants are added or removed.
	OnGrantsChanged GrantSyncHook
}

// Directory implements ssokit's link.Directory over HUGO's `users`,
// `memberships`, `grants`, `sso_group_mappings`, and `audit_events` tables.
//
// Each link.Account corresponds to one `(membership, user)` pair (`Account.ID`
// is `memberships.id`, `Account.Org` is `memberships.account_id`), allowing a
// user who belongs to multiple HUGO accounts to link all active accounts and
// pass them to the multi-account chooser.
type Directory struct {
	db              *gorm.DB
	isPostgres      bool
	clock           ports.Clock
	logger          *slog.Logger
	onGrantsChanged GrantSyncHook

	lastLoginMu sync.RWMutex
	lastLogin   map[string]time.Time
}

// New constructs a Directory backed by cfg.DB (or cfg.Store.DB()).
func New(cfg Config) (*Directory, error) {
	db := cfg.DB
	if db == nil && cfg.Store != nil {
		db = cfg.Store.DB()
	}
	if db == nil || db.Dialector == nil {
		return nil, fmt.Errorf("%w: directory requires a non-nil gorm DB", ports.ErrInvalidInput)
	}

	var isPostgres bool
	switch strings.ToLower(db.Dialector.Name()) {
	case string(corestore.DialectPostgres):
		isPostgres = true
	case string(corestore.DialectSQLite), "sqlite3":
		isPostgres = false
	default:
		return nil, fmt.Errorf("%w: unsupported dialector %q", ports.ErrInvalidInput, db.Dialector.Name())
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Directory{
		db:              db,
		isPostgres:      isPostgres,
		clock:           clk,
		logger:          logger,
		onGrantsChanged: cfg.OnGrantsChanged,
		lastLogin:       make(map[string]time.Time),
	}, nil
}

// NewID mints a 26-character Crockford ULID suitable for link.Config.NewID so
// grant and audit IDs fit HUGO's char(26) primary keys without truncation.
func NewID(_ time.Time) string {
	return corestore.NewULID()
}

// LastLogin returns the most recent TouchLogin timestamp recorded for
// membershipID in this process.
func (d *Directory) LastLogin(membershipID string) (time.Time, bool) {
	d.lastLoginMu.RLock()
	defer d.lastLoginMu.RUnlock()
	at, ok := d.lastLogin[trimFixedID(membershipID)]
	return at, ok
}

type membershipUserRow struct {
	MembershipID string  `gorm:"column:membership_id"`
	AccountID    string  `gorm:"column:account_id"`
	AccountSlug  string  `gorm:"column:account_slug"`
	UserID       string  `gorm:"column:user_id"`
	Email        string  `gorm:"column:email"`
	DisplayName  *string `gorm:"column:display_name"`
	AuthType     string  `gorm:"column:auth_type"`
	IDP          *string `gorm:"column:idp"`
	IDPSubject   *string `gorm:"column:idp_subject"`
	Status       string  `gorm:"column:status"`
}

const membershipUserSelect = `
	m.id AS membership_id,
	m.account_id AS account_id,
	a.slug AS account_slug,
	u.id AS user_id,
	u.email AS email,
	u.display_name AS display_name,
	u.auth_type AS auth_type,
	u.idp AS idp,
	u.idp_subject AS idp_subject,
	u.status AS status
`

// AccountBySubject reads the first SSO membership bound to (idp, subject), or
// returns link.ErrNotFound when none exists.
func (d *Directory) AccountBySubject(ctx context.Context, idp, subject string) (link.Account, error) {
	ctx = normalizeCtx(ctx)
	if err := ctx.Err(); err != nil {
		return link.Account{}, err
	}
	idp = strings.TrimSpace(idp)
	subject = strings.TrimSpace(subject)
	if idp == "" || subject == "" {
		return link.Account{}, link.ErrNotFound
	}

	var row membershipUserRow
	err := d.db.WithContext(ctx).
		Table("memberships AS m").
		Select(membershipUserSelect).
		Joins("JOIN users AS u ON u.id = m.user_id").
		Joins("JOIN accounts AS a ON a.id = m.account_id").
		Where("LOWER(u.auth_type) = ? AND u.idp = ? AND u.idp_subject = ?", authTypeSSO, idp, subject).
		Order("m.created_at ASC, m.id ASC").
		Limit(1).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return link.Account{}, link.ErrNotFound
	}
	if err != nil {
		d.logEvent(ctx, slog.LevelError, "", "account_by_subject_error")
		return link.Account{}, fmt.Errorf("directory: account by subject: %w", err)
	}

	return d.hydrateAccount(ctx, d.db.WithContext(ctx), row)
}

// AccountsByLogin lists every SSO membership whose user's e-mail matches login
// case-insensitively and whose bound IdP is empty or equals idp. Active and
// inactive, bound and unbound memberships are all returned so ssokit's Linker
// can enforce status and subject-binding invariants.
func (d *Directory) AccountsByLogin(ctx context.Context, idp, login string) ([]link.Account, error) {
	ctx = normalizeCtx(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	idp = strings.TrimSpace(idp)
	normLogin := strings.ToLower(strings.TrimSpace(login))
	if idp == "" || normLogin == "" {
		return nil, nil
	}

	var rows []membershipUserRow
	err := d.db.WithContext(ctx).
		Table("memberships AS m").
		Select(membershipUserSelect).
		Joins("JOIN users AS u ON u.id = m.user_id").
		Joins("JOIN accounts AS a ON a.id = m.account_id").
		Where("LOWER(u.auth_type) = ? AND LOWER(u.email) = ? AND (u.idp IS NULL OR u.idp = '' OR u.idp = ?)",
			authTypeSSO, normLogin, idp).
		Order("m.created_at ASC, m.id ASC").
		Find(&rows).Error
	if err != nil {
		// Never log the login/e-mail value on lookup failure.
		d.logEvent(ctx, slog.LevelError, "", "accounts_by_login_error")
		return nil, fmt.Errorf("directory: accounts by login: %w", err)
	}

	out := make([]link.Account, 0, len(rows))
	for _, row := range rows {
		acct, err := d.hydrateAccount(ctx, d.db.WithContext(ctx), row)
		if err != nil {
			return nil, err
		}
		out = append(out, acct)
	}
	return out, nil
}

// Account reads one membership with its current grants, or returns
// link.ErrNotFound when absent.
func (d *Directory) Account(ctx context.Context, id string) (link.Account, error) {
	ctx = normalizeCtx(ctx)
	if err := ctx.Err(); err != nil {
		return link.Account{}, err
	}
	id = trimFixedID(id)
	if id == "" {
		return link.Account{}, link.ErrNotFound
	}

	var row membershipUserRow
	err := d.db.WithContext(ctx).
		Table("memberships AS m").
		Select(membershipUserSelect).
		Joins("JOIN users AS u ON u.id = m.user_id").
		Joins("JOIN accounts AS a ON a.id = m.account_id").
		Where("m.id = ?", id).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return link.Account{}, link.ErrNotFound
	}
	if err != nil {
		d.logEvent(ctx, slog.LevelError, "", "account_get_error")
		return link.Account{}, fmt.Errorf("directory: get account: %w", err)
	}

	return d.hydrateAccount(ctx, d.db.WithContext(ctx), row)
}

// BindSubject atomically compare-and-sets `(idp, idp_subject)` on the SSO user
// backing membership id (only when `idp_subject` is currently NULL or empty and
// `idp` is NULL, empty, or already idp) and appends ev to `audit_events` in the
// same transaction.
//
// When another login already bound a different subject (or already bound this
// membership's account), BindSubject returns (false, nil) and writes nothing.
// For a multi-account user whose first membership just bound the shared `users`
// row to the exact same `(idp, subject)` during the same login flow, sibling
// memberships that have not yet recorded `sso_bound` in their own account also
// record `ev` atomically and return (true, nil).
func (d *Directory) BindSubject(ctx context.Context, id, idp, subject string, ev link.Event) (bool, error) {
	ctx = normalizeCtx(ctx)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	id = trimFixedID(id)
	idp = strings.TrimSpace(idp)
	subject = strings.TrimSpace(subject)
	if id == "" || idp == "" || subject == "" {
		return false, nil
	}

	bound := false
	accountID := ""

	err := d.runTx(ctx, "", func(tx *gorm.DB) error {
		var m corestore.Membership
		if err := tx.Where("id = ?", id).Take(&m).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return fmt.Errorf("directory: bind lookup membership: %w", err)
		}
		accountID = trimFixedID(m.AccountID)
		userID := trimFixedID(m.UserID)

		if d.isPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return fmt.Errorf("directory: set account context: %w", err)
			}
		}

		res := tx.Exec(
			`UPDATE users
			    SET idp = ?, idp_subject = ?
			  WHERE id = ?
			    AND LOWER(auth_type) = ?
			    AND (idp_subject IS NULL OR idp_subject = '')
			    AND (idp IS NULL OR idp = '' OR idp = ?)`,
			idp, subject, userID, authTypeSSO, idp,
		)
		if res.Error != nil {
			return fmt.Errorf("directory: bind subject update: %w", res.Error)
		}

		if res.RowsAffected == 0 {
			ok, checkErr := d.isMultiAccountSiblingBind(tx, accountID, userID, id, idp, subject)
			if checkErr != nil {
				return checkErr
			}
			if !ok {
				return nil
			}
		}

		if ev.Org == "" {
			ev.Org = accountID
		}
		if err := d.appendAuditTx(tx, ev, accountID, userID); err != nil {
			return err
		}
		bound = true
		return nil
	})
	if err != nil {
		d.logEvent(ctx, slog.LevelError, accountID, "bind_subject_error")
		return false, err
	}

	if bound {
		d.logEvent(ctx, slog.LevelInfo, accountID, "bind_subject_ok")
	} else {
		d.logEvent(ctx, slog.LevelWarn, accountID, "bind_subject_race")
	}
	return bound, nil
}

// isMultiAccountSiblingBind handles the second (and subsequent) memberships of
// a multi-account user whose shared `users` row was just bound to the exact
// same `(idp, subject)` by another membership of the same user. It returns true
// ONLY when:
//  1. the user is an SSO user already bound to the exact `(idp, subject)`,
//  2. the user holds at least one other membership, and
//  3. this account has not yet recorded an `sso_bound` audit event for this user.
//
// Any race with a different subject or a repeated bind on the same account
// returns (false, nil).
func (d *Directory) isMultiAccountSiblingBind(tx *gorm.DB, accountID, userID, membershipID, idp, subject string) (bool, error) {
	var u corestore.User
	if err := tx.Where("id = ?", userID).Take(&u).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("directory: bind check user: %w", err)
	}
	if !strings.EqualFold(u.AuthType, authTypeSSO) {
		return false, nil
	}
	if derefTrim(u.IDP) != idp || derefTrim(u.IDPSubject) != subject {
		return false, nil
	}

	var siblingCount int64
	if err := tx.Model(&corestore.Membership{}).
		Where("user_id = ? AND id <> ?", userID, membershipID).
		Count(&siblingCount).Error; err != nil {
		return false, fmt.Errorf("directory: bind check sibling memberships: %w", err)
	}
	if siblingCount == 0 {
		return false, nil
	}

	if d.isPostgres {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+accountID).Error; err != nil {
			return false, fmt.Errorf("directory: lock audit chain for sibling bind: %w", err)
		}
	}

	target := userAuditTarget(userID)
	var existingBound int64
	if err := tx.Table("audit_events").
		Where("account_id = ? AND action = ? AND target = ?", accountID, link.ActionBound, target).
		Count(&existingBound).Error; err != nil {
		return false, fmt.Errorf("directory: bind check existing audit: %w", err)
	}
	if existingBound > 0 {
		return false, nil
	}
	return true, nil
}

// GroupRoles returns all sso_group_mappings rows for (org, idp) whose idp_group
// is in groups. Rows belonging to any other account are never returned.
func (d *Directory) GroupRoles(ctx context.Context, org, idp string, groups []string) ([]link.GroupRole, error) {
	ctx = normalizeCtx(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	org = trimFixedID(org)
	idp = strings.TrimSpace(idp)
	if org == "" || idp == "" || len(groups) == 0 {
		return nil, nil
	}

	uniqueGroups := dedupeNonEmpty(groups)
	if len(uniqueGroups) == 0 {
		return nil, nil
	}

	var rows []corestore.SSOGroupMapping
	err := d.db.WithContext(ctx).
		Where("account_id = ? AND idp = ? AND idp_group IN ?", org, idp, uniqueGroups).
		Order("id ASC").
		Find(&rows).Error
	if err != nil {
		d.logEvent(ctx, slog.LevelError, org, "group_roles_error")
		return nil, fmt.Errorf("directory: list group roles: %w", err)
	}

	out := make([]link.GroupRole, 0, len(rows))
	for _, r := range rows {
		out = append(out, link.GroupRole{
			Org:       trimFixedID(r.AccountID),
			IDP:       r.IDP,
			Group:     r.IDPGroup,
			Role:      r.Role,
			ScopeType: r.ScopeType,
			ScopeID:   r.ScopeID,
		})
	}
	return out, nil
}

type grantTupleKey struct {
	role      string
	scopeType string
	scopeID   string
}

// ApplySync atomically reconciles a membership's SSO-managed grants (`granted_by
// = sso:<idp>`) and writes the corresponding hash-chained `audit_events` rows in
// one database transaction. Grants with any other `granted_by` value are never
// deleted or overwritten. Duplicate grant inserts from concurrent syncs are
// ignored idempotently.
func (d *Directory) ApplySync(ctx context.Context, plan link.SyncPlan) error {
	ctx = normalizeCtx(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	membershipID := trimFixedID(plan.UserID)
	idp := strings.TrimSpace(plan.IDP)
	if membershipID == "" {
		return link.ErrNotFound
	}
	if idp == "" {
		return fmt.Errorf("%w: sync plan requires idp", ports.ErrInvalidInput)
	}

	owner := link.GrantedBy(idp)
	accountID := ""
	var addedCount, removedCount int

	err := d.runTx(ctx, "", func(tx *gorm.DB) error {
		var m corestore.Membership
		if err := tx.Where("id = ?", membershipID).Take(&m).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return link.ErrNotFound
			}
			return fmt.Errorf("directory: sync lookup membership: %w", err)
		}
		accountID = trimFixedID(m.AccountID)
		userID := trimFixedID(m.UserID)

		if d.isPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return fmt.Errorf("directory: set account context: %w", err)
			}
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:grant_sync:"+accountID+":"+userID).Error; err != nil {
				return fmt.Errorf("directory: lock grant sync: %w", err)
			}
		}

		removedCounts := make(map[grantTupleKey]int, len(plan.Remove))
		removedGrants := make([]corestore.Grant, 0, len(plan.Remove))
		for _, g := range plan.Remove {
			grantID := trimFixedID(g.ID)
			if grantID == "" {
				continue
			}
			var existing corestore.Grant
			lookupErr := tx.Where("id = ? AND account_id = ? AND user_id = ? AND granted_by = ?",
				grantID, accountID, userID, owner).Take(&existing).Error
			if errors.Is(lookupErr, gorm.ErrRecordNotFound) {
				continue
			}
			if lookupErr != nil {
				return fmt.Errorf("directory: sync lookup grant %s: %w", grantID, lookupErr)
			}
			res := tx.Where("id = ? AND account_id = ? AND user_id = ? AND granted_by = ?",
				grantID, accountID, userID, owner).Delete(&corestore.Grant{})
			if res.Error != nil {
				return fmt.Errorf("directory: sync delete grant %s: %w", grantID, res.Error)
			}
			if res.RowsAffected > 0 {
				removedGrants = append(removedGrants, existing)
				removedCounts[grantTupleKey{role: existing.Role, scopeType: existing.ScopeType, scopeID: existing.ScopeID}]++
			}
		}

		addedCounts := make(map[grantTupleKey]int, len(plan.Add))
		addedGrants := make([]corestore.Grant, 0, len(plan.Add))
		for _, g := range plan.Add {
			if g.GrantedBy != "" && g.GrantedBy != owner {
				continue
			}
			if g.Role == "" || g.ScopeType == "" || g.ScopeID == "" {
				continue
			}

			var dupCount int64
			if err := tx.Model(&corestore.Grant{}).
				Where("account_id = ? AND user_id = ? AND role = ? AND scope_type = ? AND scope_id = ?",
					accountID, userID, g.Role, g.ScopeType, g.ScopeID).
				Count(&dupCount).Error; err != nil {
				return fmt.Errorf("directory: sync check duplicate grant: %w", err)
			}
			if dupCount > 0 {
				continue
			}

			grantID := trimFixedID(g.ID)
			if grantID == "" || len(grantID) > maxFixedIDLen {
				grantID = corestore.NewULID()
			}
			createdAt := g.GrantedAt
			if createdAt.IsZero() {
				createdAt = d.clock.Now()
			}
			createdAt = createdAt.UTC().Truncate(time.Microsecond)

			row := corestore.Grant{
				ID:        grantID,
				AccountID: accountID,
				UserID:    userID,
				Role:      g.Role,
				ScopeType: g.ScopeType,
				ScopeID:   g.ScopeID,
				GrantedBy: owner,
				CreatedAt: createdAt,
			}
			if err := tx.Create(&row).Error; err != nil {
				return fmt.Errorf("directory: sync insert grant: %w", err)
			}
			addedGrants = append(addedGrants, row)
			addedCounts[grantTupleKey{role: row.Role, scopeType: row.ScopeType, scopeID: row.ScopeID}]++
		}

		addedCount = len(addedGrants)
		removedCount = len(removedGrants)

		if d.onGrantsChanged != nil && (addedCount > 0 || removedCount > 0) {
			txCtx := ports.WithAccount(ctx, accountID)
			if err := d.onGrantsChanged(txCtx, tx, accountID, userID, addedGrants, removedGrants); err != nil {
				return fmt.Errorf("directory: grant sync hook: %w", err)
			}
		}

		for _, ev := range plan.Events {
			if !consumeAppliedSyncEvent(ev, plan, addedCounts, removedCounts) {
				continue
			}
			if ev.Org == "" {
				ev.Org = accountID
			}
			if err := d.appendAuditTx(tx, ev, accountID, userID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		d.logEvent(ctx, slog.LevelError, accountID, "apply_sync_error")
		return err
	}

	d.logEvent(ctx, slog.LevelInfo, accountID, "apply_sync_ok",
		slog.Int("grants_added", addedCount),
		slog.Int("grants_removed", removedCount),
	)
	return nil
}

func consumeAppliedSyncEvent(ev link.Event, plan link.SyncPlan, added, removed map[grantTupleKey]int) bool {
	if len(plan.Add) == 0 && len(plan.Remove) == 0 {
		return true
	}
	switch ev.Action {
	case link.ActionGranted:
		k := grantTupleKey{role: ev.After["role"], scopeType: ev.After["scope_type"], scopeID: ev.After["scope_id"]}
		if added[k] > 0 {
			added[k]--
			return true
		}
		return false
	case link.ActionRevoked:
		k := grantTupleKey{role: ev.Before["role"], scopeType: ev.Before["scope_type"], scopeID: ev.Before["scope_id"]}
		if removed[k] > 0 {
			removed[k]--
			return true
		}
		return false
	default:
		return true
	}
}

// TouchLogin verifies membership id exists and records its last-login timestamp.
// HUGO's 0001_core.sql `users` table does not define a `last_login_at` column,
// so the stamp is kept in-process after confirming the membership row exists.
func (d *Directory) TouchLogin(ctx context.Context, id string, at time.Time) error {
	ctx = normalizeCtx(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	id = trimFixedID(id)
	if id == "" {
		return link.ErrNotFound
	}

	var m corestore.Membership
	if err := d.db.WithContext(ctx).Select("id, account_id").Where("id = ?", id).Take(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return link.ErrNotFound
		}
		d.logEvent(ctx, slog.LevelError, "", "touch_login_error")
		return fmt.Errorf("directory: touch login: %w", err)
	}

	if at.IsZero() {
		at = d.clock.Now()
	}
	at = at.UTC().Truncate(time.Microsecond)

	d.lastLoginMu.Lock()
	d.lastLogin[id] = at
	d.lastLoginMu.Unlock()

	d.logEvent(ctx, slog.LevelInfo, trimFixedID(m.AccountID), "touch_login_ok")
	return nil
}

// AppendEvent inserts one hash-chained audit row into `audit_events`. Used by
// ssokit for `sso_unknown_user` (where `ev.Org` may be `"*"` and `ev.UserID` is
// `"unknown"`). E-mail addresses are never written to `audit_events` or logs.
func (d *Directory) AppendEvent(ctx context.Context, ev link.Event) error {
	ctx = normalizeCtx(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}

	acctID := normalizeAuditAccountID(ev.Org)
	err := d.runTx(ctx, acctID, func(tx *gorm.DB) error {
		return d.appendAuditTx(tx, ev, acctID, "")
	})
	if err != nil {
		d.logEvent(ctx, slog.LevelError, acctID, "append_event_error")
		return err
	}

	d.logEvent(ctx, slog.LevelInfo, acctID, "append_event_ok", slog.String("action", ev.Action))
	return nil
}

func (d *Directory) hydrateAccount(ctx context.Context, db *gorm.DB, row membershipUserRow) (link.Account, error) {
	membershipID := trimFixedID(row.MembershipID)
	accountID := trimFixedID(row.AccountID)
	userID := trimFixedID(row.UserID)

	var grantRows []corestore.Grant
	if err := db.WithContext(ctx).
		Where("account_id = ? AND user_id = ?", accountID, userID).
		Order("created_at ASC, id ASC").
		Find(&grantRows).Error; err != nil {
		return link.Account{}, fmt.Errorf("directory: list grants for user: %w", err)
	}

	grants := make([]link.Grant, 0, len(grantRows))
	for _, g := range grantRows {
		grants = append(grants, link.Grant{
			ID:        trimFixedID(g.ID),
			Role:      g.Role,
			ScopeType: g.ScopeType,
			ScopeID:   g.ScopeID,
			GrantedBy: g.GrantedBy,
			GrantedAt: g.CreatedAt.UTC().Truncate(time.Microsecond),
		})
	}

	return link.Account{
		ID:      membershipID,
		Org:     accountID,
		Tenant:  "",
		Active:  strings.EqualFold(strings.TrimSpace(row.Status), statusActive),
		SSO:     strings.EqualFold(strings.TrimSpace(row.AuthType), authTypeSSO),
		IDP:     derefTrim(row.IDP),
		Subject: derefTrim(row.IDPSubject),
		Grants:  grants,
		Host: AccountHost{
			MembershipID: membershipID,
			AccountID:    accountID,
			AccountSlug:  strings.TrimSpace(row.AccountSlug),
			UserID:       userID,
			Email:        row.Email,
			DisplayName:  derefTrim(row.DisplayName),
			AuthType:     row.AuthType,
			Status:       row.Status,
		},
	}, nil
}

// appendAuditTx writes ev into `audit_events` inside tx using the exact linear
// SHA-256 hash chain protocol of internal/store/approvals.AuditChain so
// AuditChain.Verify succeeds across all accounts.
func (d *Directory) appendAuditTx(tx *gorm.DB, ev link.Event, accountID, userID string) error {
	acct := normalizeAuditAccountID(accountID)

	if d.isPostgres {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+acct).Error; err != nil {
			return fmt.Errorf("directory: lock audit chain: %w", err)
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
		// Genesis row for this account.
	case tipErr != nil:
		return fmt.Errorf("directory: read audit chain tip: %w", tipErr)
	default:
		prevID = trimFixedID(tip.ID)
		hashPrev = tip.Hash
	}

	at := ev.At
	if at.IsZero() {
		at = d.clock.Now()
	}
	at = at.UTC().Truncate(time.Microsecond)

	id, err := approvals.NextMonotonicULID(at, prevID)
	if err != nil {
		return fmt.Errorf("directory: next audit ulid: %w", err)
	}

	row := buildAuditRow(id, acct, at, ev, userID)
	row.HashPrev = hashPrev
	row.Hash = approvals.ComputeAuditHash(hashPrev, row)

	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("directory: insert audit event: %w", err)
	}
	return nil
}

func buildAuditRow(id, accountID string, at time.Time, ev link.Event, userID string) approvals.AuditEvent {
	action := strings.TrimSpace(ev.Action)
	if action == "" {
		action = "sso_event"
	}

	actor := "anonymous"
	if userID != "" {
		actor = "user:" + userID
	} else if a := sanitizeAuditToken(ev.Actor); a != "" {
		actor = a
	}

	kind := auditKindSSO
	outcome := "allow"
	var target, ruleID string

	switch action {
	case link.ActionUnknownUser:
		actor = "anonymous"
		outcome = "deny"
		idp := sanitizeAuditToken(ev.After["idp"])
		sub := sanitizeAuditToken(ev.After["idp_subject"])
		if idp != "" && sub != "" {
			target = "idp:" + idp + ":sub:" + sub
		} else if idp != "" {
			target = "idp:" + idp + ":unknown"
		} else {
			target = "unknown"
		}
		if idp != "" {
			ruleID = "idp:" + idp
		}
	case link.ActionBound:
		if userID != "" {
			target = userAuditTarget(userID)
		} else if uid := sanitizeAuditToken(ev.UserID); uid != "" {
			target = "membership:" + uid
		}
		if idp := sanitizeAuditToken(ev.After["idp"]); idp != "" {
			ruleID = "idp:" + idp
		}
	case link.ActionGranted:
		target = grantAuditTarget(userID, ev.UserID, ev.After)
		ruleID = sanitizeAuditToken(ev.After["granted_by"])
	case link.ActionRevoked:
		target = grantAuditTarget(userID, ev.UserID, ev.Before)
		ruleID = sanitizeAuditToken(ev.Before["granted_by"])
	default:
		if userID != "" {
			target = userAuditTarget(userID)
		} else {
			target = sanitizeAuditToken(ev.UserID)
		}
	}

	row := approvals.AuditEvent{
		ID:        id,
		AccountID: accountID,
		At:        at,
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Outcome:   outcome,
	}
	if target != "" {
		row.Target = &target
	}
	if ruleID != "" {
		row.RuleID = &ruleID
	}
	return row
}

func userAuditTarget(userID string) string {
	return "user:" + trimFixedID(userID)
}

func grantAuditTarget(userID, fallbackID string, fields map[string]string) string {
	subject := trimFixedID(userID)
	if subject == "" {
		subject = sanitizeAuditToken(fallbackID)
	}
	role := sanitizeAuditToken(fields["role"])
	scopeType := sanitizeAuditToken(fields["scope_type"])
	scopeID := sanitizeAuditToken(fields["scope_id"])
	return fmt.Sprintf("grant:%s:%s:%s:%s", subject, role, scopeType, scopeID)
}

// sanitizeAuditToken trims whitespace and redacts any value shaped like an
// e-mail address so auth audit rows can never persist an e-mail.
func sanitizeAuditToken(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "@") {
		return "[redacted]"
	}
	return trimmed
}

func (d *Directory) runTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) (retErr error) {
	tx := d.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return fmt.Errorf("directory: begin tx: %w", tx.Error)
	}

	committed := false
	defer func() {
		if p := recover(); p != nil {
			if !committed {
				_ = tx.Rollback().Error
			}
			panic(p)
		}
		if retErr != nil && !committed {
			_ = tx.Rollback().Error
		}
	}()

	if d.isPostgres && accountID != "" && accountID != unknownOrgValue {
		if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
			return fmt.Errorf("directory: set account context: %w", err)
		}
	}

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return fmt.Errorf("directory: commit tx: %w", err)
	}
	committed = true
	return nil
}

func (d *Directory) logEvent(ctx context.Context, level slog.Level, accountID, outcome string, extra ...slog.Attr) {
	if d == nil || d.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	d.logger.LogAttrs(ctx, level, logEventName, attrs...)
}

func normalizeCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func normalizeAuditAccountID(org string) string {
	acct := trimFixedID(org)
	if acct == "" || len(acct) > maxFixedIDLen {
		return unknownOrgValue
	}
	return acct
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

func dedupeNonEmpty(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// WireApp constructs and registers the SQL-backed Directory (`auth.directory`)
// and default ScopePolicyChecker (`auth.scope_policy`) on hugo-cloud's API App
// whenever `core.store` is available.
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

	dir, err := New(Config{
		Store:  store,
		Clock:  a.Clock,
		Logger: a.Logger,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, logEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_directory_failed"),
			)
		}
		return
	}

	policy, err := DefaultScopePolicy()
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, logEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_scope_policy_failed"),
			)
		}
		return
	}

	a.Repos.Register("auth.directory", dir)
	a.Repos.Register("auth.scope_policy", policy)
}
