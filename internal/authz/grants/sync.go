// Package grants synchronizes HUGO `grants` table mutations into Casbin `g`
// rows in `casbin_rule` inside the same database transaction, emits
// post-commit policy change notifications (PostgreSQL NOTIFY and in-process
// enforcer reload) over a bounded non-canceled context, and provides an
// idempotent full-table backfill for seed and repair workflows.
//
// Invariants (docs/spec/AUTH-TENANCY.md §1–§5):
//   - Every grant insert or delete updates `casbin_rule` inside the caller's
//     transaction so a rolled-back grant leaves zero orphan `g` rows and emits
//     zero notifications.
//   - SSO group sync (`granted_by = "sso:<idp>"`) only removes its own grants;
//     deleting a grant only deletes the Casbin `g` row when no remaining row in
//     `grants` backs the same `(user, role, domain)` tuple, preserving manual
//     and other-source grants even when roles overlap.
//   - Role vocabulary validation delegates to `internal/authz/load` with no
//     hard-coded role checks in Go code.
package grants

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"gorm.io/gorm"
)

const (
	// DefaultNotifyChannel is the PostgreSQL LISTEN/NOTIFY channel shared with
	// `internal/authz/enforcer.PostgresWatcher`.
	DefaultNotifyChannel = enforcer.DefaultNotifyChannel

	// DefaultNotifyTimeout bounds post-commit enforcer reload and watcher
	// broadcast calls on a detached non-canceled context.
	DefaultNotifyTimeout = 5 * time.Second

	// ScopeTypeAccount identifies a tenant-scoped account grant (`acct:<id>`).
	ScopeTypeAccount = "acct"

	// ScopeTypePlatform identifies a platform-scoped grant mapped to Casbin's
	// wildcard domain `*`.
	ScopeTypePlatform = "platform"

	// PlatformDomain is Casbin's platform domain (`*`).
	PlatformDomain = enforcer.PlatformDomain

	// GrantedByManual is the canonical `granted_by` value for manual grants.
	GrantedByManual = "manual"

	// GrantedBySSOPrefix prefixes `granted_by` values owned by SSO/SCIM sync
	// (`sso:<idp>`).
	GrantedBySSOPrefix = "sso:"

	casbinGroupingPType = "g"
	rolePrefix          = "role:"

	pgBackfillLockKey = "hugo:casbin_g_backfill"
	pgRuleLockPrefix  = "hugo:casbin_g:"
)

// Action identifies whether a Change adds or revokes a grant and its Casbin `g`
// row.
type Action string

const (
	// ActionGrant writes (or ensures) the grant row and its Casbin `g` row.
	ActionGrant Action = "grant"
	// ActionRevoke deletes the grant row and deletes its Casbin `g` row when no
	// remaining `grants` row backs the same `(user, role, domain)` tuple.
	ActionRevoke Action = "revoke"
)

var (
	// ErrNilDB is returned when a DB-owning Syncer helper or Backfill is called
	// with a nil database handle.
	ErrNilDB = errors.New("authz/grants: database handle must not be nil")

	// ErrNilTx is returned when Apply, ApplyBatch, OnGrantsChanged, or
	// BackfillTx is called with a nil transaction handle.
	ErrNilTx = errors.New("authz/grants: transaction must not be nil")

	// ErrInvalidGrant is returned (wrapped with ports.ErrInvalidInput) when a
	// grant has an invalid user, role, scope, or tenant boundary.
	ErrInvalidGrant = errors.New("authz/grants: invalid grant")

	safePGChannelRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)
)

// Rule is the canonical Casbin grouping tuple `(g, v0, v1, v2)` derived from a
// `grants` row.
type Rule struct {
	Subject string
	Role    string
	Domain  string
}

// String returns the Casbin CSV representation of r (`g, v0, v1, v2`).
func (r Rule) String() string {
	return fmt.Sprintf("%s, %s, %s, %s", casbinGroupingPType, r.Subject, r.Role, r.Domain)
}

// Change describes one transactional grant mutation executed by Apply.
type Change struct {
	// Grant is the target `grants` row.
	Grant corestore.Grant
	// Action selects ActionGrant or ActionRevoke. If empty, Delete == true
	// selects ActionRevoke and Delete == false selects ActionGrant.
	Action Action
	// Delete is a convenience flag equivalent to Action: ActionRevoke when
	// Action is empty.
	Delete bool
	// MirrorOnly skips writing/deleting the `grants` table and only reconciles
	// the corresponding `casbin_rule` `g` row inside tx. Directory.ApplySync
	// uses MirrorOnly because it already mutated `grants` earlier in the same
	// transaction.
	MirrorOnly bool
}

// ApplyResult summarizes the database changes performed by Apply inside tx.
type ApplyResult struct {
	Action       Action
	Grant        corestore.Grant
	Rule         Rule
	GrantWritten bool
	GrantDeleted int64
	RuleInserted int64
	RuleDeleted  int64
	NotifiedInTx bool
}

// BatchResult summarizes the database changes performed by ApplyBatch inside tx.
type BatchResult struct {
	Results      []ApplyResult
	GrantsAdded  int64
	GrantsDel    int64
	RulesAdded   int64
	RulesDeleted int64
	NotifiedInTx bool
}

// PolicyReloader is the minimal interface satisfied by `*enforcer.Enforcer` for
// post-commit local reload and multi-replica watcher notification.
type PolicyReloader interface {
	ReloadPolicy(ctx context.Context) error
	NotifyChange(ctx context.Context) error
}

// Config configures a Syncer instance.
type Config struct {
	// DB is used by high-level transactional helpers (`Grant`, `Revoke`,
	// `Backfill`). Optional when the caller manages transactions and calls
	// `Apply`, `ApplyBatch`, or `OnGrantsChanged` directly.
	DB *gorm.DB
	// Enforcer is reloaded and notified after commit by `Notify`, `Grant`,
	// `Revoke`, and `Backfill`. `*enforcer.Enforcer` implements PolicyReloader.
	Enforcer PolicyReloader
	// NotifyChannel is the PostgreSQL LISTEN/NOTIFY channel name. Defaults to
	// DefaultNotifyChannel (`hugo_casbin_policy`).
	NotifyChannel string
	// NotifyTimeout bounds post-commit ReloadPolicy and NotifyChange calls on a
	// detached non-canceled context. Defaults to DefaultNotifyTimeout (5s).
	NotifyTimeout time.Duration
	// OnNotify is an optional post-commit callback invoked by `Notify` after
	// Enforcer reload/notify, useful for custom notifiers or tests.
	OnNotify func(ctx context.Context) error
	// Logger receives structured `auth.auth_grant_sync` log events.
	Logger *slog.Logger
	// Clock overrides wall-clock time for deterministic tests.
	Clock ports.Clock
}

// Syncer synchronizes `grants` mutations to Casbin `g` rows inside the same
// database transaction and triggers post-commit NOTIFY / enforcer reload.
type Syncer struct {
	db            *gorm.DB
	enforcer      PolicyReloader
	notifyChannel string
	notifyTimeout time.Duration
	onNotify      func(ctx context.Context) error
	logger        *slog.Logger
	clock         ports.Clock
}

var defaultSyncer = &Syncer{
	notifyChannel: DefaultNotifyChannel,
	notifyTimeout: DefaultNotifyTimeout,
	logger:        slog.New(slog.DiscardHandler),
	clock:         ports.RealClock{},
}

// New validates cfg and constructs a Syncer.
func New(cfg Config) (*Syncer, error) {
	channel := strings.TrimSpace(cfg.NotifyChannel)
	if channel == "" {
		channel = DefaultNotifyChannel
	}
	if !safePGChannelRe.MatchString(channel) {
		return nil, fmt.Errorf("%w: invalid notify channel %q", ports.ErrInvalidInput, channel)
	}
	timeout := cfg.NotifyTimeout
	if timeout <= 0 {
		timeout = DefaultNotifyTimeout
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &Syncer{
		db:            cfg.DB,
		enforcer:      cfg.Enforcer,
		notifyChannel: channel,
		notifyTimeout: timeout,
		onNotify:      cfg.OnNotify,
		logger:        logger,
		clock:         clock,
	}, nil
}

// RuleForGrant validates g and computes its canonical Casbin `g` tuple:
// `g, user:<user_id>, role:<role>, <scope_type>:<scope_id>` (or `*` for
// platform wildcard grants `scope_type IN ("platform", "*")` with
// `scope_id == "*"`).
func RuleForGrant(g corestore.Grant) (Rule, error) {
	userID := strings.TrimSpace(g.UserID)
	if !isSafeIdentifier(userID) {
		return Rule{}, invalidGrantError("user_id must be a non-empty identifier without whitespace, commas, or colons")
	}

	role := strings.TrimSpace(g.Role)
	if !authzload.IsValidRole(role) {
		return Rule{}, invalidGrantError("role %q is not in the canonical policy role vocabulary", role)
	}

	scopeType := strings.TrimSpace(g.ScopeType)
	scopeID := strings.TrimSpace(g.ScopeID)
	accountID := strings.TrimSpace(g.AccountID)
	grantedBy := strings.TrimSpace(g.GrantedBy)

	domain, err := formatDomain(scopeType, scopeID, accountID, grantedBy)
	if err != nil {
		return Rule{}, err
	}

	return Rule{
		Subject: enforcer.SubjectForUser(userID),
		Role:    rolePrefix + role,
		Domain:  domain,
	}, nil
}

// Apply writes or deletes a grant and its Casbin `g` row inside tx using the
// default Syncer configuration. Callers managing their own transaction should
// call `Syncer.Notify(ctx)` after `tx.Commit()` succeeds so local and peer
// enforcers reload immediately; on PostgreSQL, `Apply` also emits a
// transaction-scoped `pg_notify` that PostgreSQL delivers atomically upon
// commit and discards on rollback.
func Apply(tx *gorm.DB, grant Change) (ApplyResult, error) {
	return defaultSyncer.Apply(tx, grant)
}

// Apply executes one transactional grant mutation inside tx.
func (s *Syncer) Apply(tx *gorm.DB, change Change) (ApplyResult, error) {
	if s == nil {
		s = defaultSyncer
	}
	if tx == nil {
		return ApplyResult{}, ErrNilTx
	}

	batchRes, err := s.ApplyBatch(tx, []Change{change})
	if err != nil {
		return ApplyResult{}, err
	}
	if len(batchRes.Results) == 0 {
		return ApplyResult{}, nil
	}
	res := batchRes.Results[0]
	res.NotifiedInTx = batchRes.NotifiedInTx
	return res, nil
}

type preparedChange struct {
	action     Action
	mirrorOnly bool
	grant      corestore.Grant
	rule       Rule
	skipNoOp   bool
}

// ApplyBatch validates and applies a slice of grant mutations inside tx,
// acquiring PostgreSQL advisory locks in deterministic sorted order to avoid
// deadlocks and emitting at most one transaction-scoped `pg_notify` if any
// `casbin_rule` `g` row changed.
func (s *Syncer) ApplyBatch(tx *gorm.DB, changes []Change) (BatchResult, error) {
	if s == nil {
		s = defaultSyncer
	}
	if tx == nil {
		return BatchResult{}, ErrNilTx
	}
	if len(changes) == 0 {
		return BatchResult{}, nil
	}

	ctx := txContext(tx)
	prepared := make([]preparedChange, 0, len(changes))
	lockKeySet := make(map[string]struct{}, len(changes))
	pendingByID := make(map[string]corestore.Grant)

	for i, ch := range changes {
		pc, err := s.prepareChange(ctx, tx, ch, pendingByID)
		if err != nil {
			s.logEvent(ctx, slog.LevelWarn, strings.TrimSpace(ch.Grant.AccountID), "apply_invalid")
			return BatchResult{}, fmt.Errorf("authz/grants: change[%d]: %w", i, err)
		}
		if pc.action == ActionGrant && !pc.skipNoOp && pc.grant.ID != "" {
			pendingByID[pc.grant.ID] = pc.grant
		}
		prepared = append(prepared, pc)
		if !pc.skipNoOp {
			lockKeySet[ruleLockKey(pc.rule)] = struct{}{}
		}
	}

	if len(lockKeySet) > 0 {
		lockKeys := make([]string, 0, len(lockKeySet))
		for k := range lockKeySet {
			lockKeys = append(lockKeys, k)
		}
		slices.Sort(lockKeys)
		if err := acquireRuleLocksTx(ctx, tx, lockKeys); err != nil {
			return BatchResult{}, err
		}
	}

	out := BatchResult{
		Results: make([]ApplyResult, 0, len(prepared)),
	}
	var logAccountID string
	for _, pc := range prepared {
		if logAccountID == "" && pc.grant.AccountID != "" {
			logAccountID = pc.grant.AccountID
		}
		var (
			res ApplyResult
			err error
		)
		if pc.skipNoOp {
			res = ApplyResult{
				Action: pc.action,
				Grant:  pc.grant,
			}
		} else {
			switch pc.action {
			case ActionGrant:
				res, err = s.applyGrantTx(ctx, tx, pc)
			case ActionRevoke:
				res, err = s.applyRevokeTx(ctx, tx, pc)
			default:
				return BatchResult{}, invalidGrantError("unsupported action %q", pc.action)
			}
		}
		if err != nil {
			s.logEvent(ctx, slog.LevelError, logAccountID, "apply_failed")
			return BatchResult{}, err
		}
		out.Results = append(out.Results, res)
		if res.GrantWritten {
			out.GrantsAdded++
		}
		out.GrantsDel += res.GrantDeleted
		out.RulesAdded += res.RuleInserted
		out.RulesDeleted += res.RuleDeleted
	}

	if (out.RulesAdded > 0 || out.RulesDeleted > 0) && isPostgresDB(tx) {
		if err := emitPGNotifyTx(ctx, tx, s.notifyChannel, "grant_sync:"+corestore.NewULID()); err != nil {
			s.logEvent(ctx, slog.LevelError, logAccountID, "pg_notify_failed")
			return BatchResult{}, err
		}
		out.NotifiedInTx = true
	}

	outcome := "noop"
	if out.GrantsAdded > 0 || out.GrantsDel > 0 || out.RulesAdded > 0 || out.RulesDeleted > 0 {
		outcome = "applied"
	}
	s.logEvent(ctx, slog.LevelInfo, logAccountID, outcome,
		slog.Int64("grants_added", out.GrantsAdded),
		slog.Int64("grants_deleted", out.GrantsDel),
		slog.Int64("rules_inserted", out.RulesAdded),
		slog.Int64("rules_deleted", out.RulesDeleted),
	)
	return out, nil
}

// OnGrantsChanged implements `directory.GrantSyncHook` so `Directory.ApplySync`
// mirrors every SSO grant add/remove into `casbin_rule` inside the same
// database transaction. Manual and other-source grants (and their `g` rows)
// remain untouched even when an SSO group removal overlaps an existing manual
// role.
func (s *Syncer) OnGrantsChanged(ctx context.Context, tx *gorm.DB, accountID, userID string, added, removed []corestore.Grant) error {
	if s == nil {
		s = defaultSyncer
	}
	if tx == nil {
		return ErrNilTx
	}
	if ctx == nil {
		ctx = txContext(tx)
	}

	accountID = strings.TrimSpace(accountID)
	userID = strings.TrimSpace(userID)
	if len(added) == 0 && len(removed) == 0 {
		return nil
	}

	changes := make([]Change, 0, len(added)+len(removed))
	for _, g := range removed {
		norm, err := bindHookGrant(g, accountID, userID)
		if err != nil {
			return err
		}
		changes = append(changes, Change{
			Grant:      norm,
			Action:     ActionRevoke,
			MirrorOnly: true,
		})
	}
	for _, g := range added {
		norm, err := bindHookGrant(g, accountID, userID)
		if err != nil {
			return err
		}
		changes = append(changes, Change{
			Grant:      norm,
			Action:     ActionGrant,
			MirrorOnly: true,
		})
	}

	if _, err := s.ApplyBatch(tx.WithContext(ctx), changes); err != nil {
		return err
	}
	return nil
}

// Notify reloads the local Casbin enforcer and broadcasts a watcher change
// notification using a detached, bounded non-canceled context. Call Notify
// strictly after the enclosing database transaction has committed.
func (s *Syncer) Notify(ctx context.Context) error {
	if s == nil {
		s = defaultSyncer
	}
	if s.enforcer == nil && s.onNotify == nil {
		return nil
	}

	base := ctx
	if base == nil {
		base = context.Background()
	}
	notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(base), s.notifyTimeout)
	defer cancel()

	var errs []error
	if s.enforcer != nil {
		if err := s.enforcer.ReloadPolicy(notifyCtx); err != nil {
			errs = append(errs, fmt.Errorf("authz/grants: reload enforcer policy: %w", err))
		}
		if err := s.enforcer.NotifyChange(notifyCtx); err != nil {
			errs = append(errs, fmt.Errorf("authz/grants: notify peer enforcers: %w", err))
		}
	}
	if s.onNotify != nil {
		if err := s.onNotify(notifyCtx); err != nil {
			errs = append(errs, fmt.Errorf("authz/grants: notify callback: %w", err))
		}
	}

	acct, _ := ports.AccountFromContext(base)
	if len(errs) > 0 {
		s.logEvent(notifyCtx, slog.LevelWarn, acct, "notify_failed")
		return errors.Join(errs...)
	}
	s.logEvent(notifyCtx, slog.LevelInfo, acct, "notified")
	return nil
}

// Grant inserts grant and its Casbin `g` row inside a single database
// transaction and triggers post-commit Notify only if the transaction commits
// and `casbin_rule` changed.
func (s *Syncer) Grant(ctx context.Context, grant corestore.Grant) (ApplyResult, error) {
	if s == nil || s.db == nil {
		return ApplyResult{}, ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var res ApplyResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if acct := strings.TrimSpace(grant.AccountID); acct != "" && isPostgresDB(tx) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return fmt.Errorf("authz/grants: set account context: %w", err)
			}
		}
		var applyErr error
		res, applyErr = s.Apply(tx, Change{
			Grant:  grant,
			Action: ActionGrant,
		})
		return applyErr
	})
	if err != nil {
		return ApplyResult{}, err
	}

	if res.RuleInserted > 0 || res.RuleDeleted > 0 {
		if notifyErr := s.Notify(ctx); notifyErr != nil {
			return res, fmt.Errorf("authz/grants: post-commit notify: %w", notifyErr)
		}
	}
	return res, nil
}

// Revoke deletes grant (and its Casbin `g` row when no other grant backs the
// same `(user, role, domain)` tuple) inside a single database transaction and
// triggers post-commit Notify only after commit when `casbin_rule` changed.
func (s *Syncer) Revoke(ctx context.Context, grant corestore.Grant) (ApplyResult, error) {
	if s == nil || s.db == nil {
		return ApplyResult{}, ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var res ApplyResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if acct := strings.TrimSpace(grant.AccountID); acct != "" && isPostgresDB(tx) {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return fmt.Errorf("authz/grants: set account context: %w", err)
			}
		}
		var applyErr error
		res, applyErr = s.Apply(tx, Change{
			Grant:  grant,
			Action: ActionRevoke,
		})
		return applyErr
	})
	if err != nil {
		return ApplyResult{}, err
	}

	if res.RuleInserted > 0 || res.RuleDeleted > 0 {
		if notifyErr := s.Notify(ctx); notifyErr != nil {
			return res, fmt.Errorf("authz/grants: post-commit notify: %w", notifyErr)
		}
	}
	return res, nil
}

func (s *Syncer) prepareChange(ctx context.Context, tx *gorm.DB, ch Change, pendingByID map[string]corestore.Grant) (preparedChange, error) {
	action, err := resolveAction(ch.Action, ch.Delete)
	if err != nil {
		return preparedChange{}, err
	}

	g := normalizeGrant(ch.Grant)

	if !ch.MirrorOnly && g.AccountID == "" {
		return preparedChange{}, invalidGrantError("account_id is required")
	}

	// When revoking by ID, always resolve against the exact scoped database row
	// (matching any additional tuple/granted_by filters the caller supplied) so a
	// mismatched ID+tuple can never delete one grant and reconcile another's g row.
	if action == ActionRevoke && !ch.MirrorOnly && g.ID != "" {
		var existing corestore.Grant
		found := false
		if pending, ok := pendingByID[g.ID]; ok && matchesRevokeFilter(pending, g) {
			existing = pending
			found = true
		}
		if !found {
			q := tx.WithContext(ctx).Table((corestore.Grant{}).TableName()).
				Where("id = ? AND account_id = ?", g.ID, g.AccountID)
			if g.UserID != "" {
				q = q.Where("user_id = ?", g.UserID)
			}
			if g.Role != "" {
				q = q.Where("role = ?", g.Role)
			}
			if g.ScopeType != "" {
				q = q.Where("scope_type = ?", g.ScopeType)
			}
			if g.ScopeID != "" {
				q = q.Where("scope_id = ?", g.ScopeID)
			}
			if g.GrantedBy != "" {
				q = q.Where("granted_by = ?", g.GrantedBy)
			}
			if lookupErr := q.Take(&existing).Error; lookupErr != nil {
				if errors.Is(lookupErr, gorm.ErrRecordNotFound) {
					return preparedChange{
						action:     action,
						mirrorOnly: ch.MirrorOnly,
						grant:      g,
						skipNoOp:   true,
					}, nil
				}
				return preparedChange{}, fmt.Errorf("authz/grants: lookup grant by id: %w", lookupErr)
			}
		}
		g = normalizeGrant(existing)
	}

	rule, err := RuleForGrant(g)
	if err != nil {
		return preparedChange{}, err
	}

	if !ch.MirrorOnly && action == ActionGrant {
		if g.GrantedBy == "" || hasControlChar(g.GrantedBy) {
			return preparedChange{}, invalidGrantError("granted_by must be a non-empty printable string")
		}
	}

	return preparedChange{
		action:     action,
		mirrorOnly: ch.MirrorOnly,
		grant:      g,
		rule:       rule,
	}, nil
}

func (s *Syncer) applyGrantTx(ctx context.Context, tx *gorm.DB, pc preparedChange) (ApplyResult, error) {
	res := ApplyResult{
		Action: ActionGrant,
		Grant:  pc.grant,
		Rule:   pc.rule,
	}

	if !pc.mirrorOnly {
		table := (corestore.Grant{}).TableName()
		g := pc.grant

		if g.ID != "" {
			var byID corestore.Grant
			err := tx.WithContext(ctx).Table(table).Where("id = ?", g.ID).Take(&byID).Error
			if err == nil {
				byID = normalizeGrant(byID)
				if !sameGrantAttributes(byID, g) {
					return ApplyResult{}, fmt.Errorf("%w: grant id %q already exists with different attributes", ports.ErrConflict, g.ID)
				}
				res.Grant = byID
				inserted, deleted, syncErr := ensureGroupingRuleTx(ctx, tx, pc.rule)
				if syncErr != nil {
					return ApplyResult{}, syncErr
				}
				res.RuleInserted = inserted
				res.RuleDeleted = deleted
				return res, nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return ApplyResult{}, fmt.Errorf("authz/grants: check existing grant id: %w", err)
			}
		}

		var existing corestore.Grant
		err := tx.WithContext(ctx).Table(table).
			Where("account_id = ? AND user_id = ? AND role = ? AND scope_type = ? AND scope_id = ? AND granted_by = ?",
				g.AccountID, g.UserID, g.Role, g.ScopeType, g.ScopeID, g.GrantedBy).
			Take(&existing).Error
		switch {
		case err == nil:
			res.Grant = normalizeGrant(existing)
		case errors.Is(err, gorm.ErrRecordNotFound):
			if g.ID == "" {
				g.ID = corestore.NewULID()
			}
			if g.CreatedAt.IsZero() {
				g.CreatedAt = s.clock.Now()
			}
			g.CreatedAt = g.CreatedAt.UTC().Truncate(time.Microsecond)
			if createErr := tx.WithContext(ctx).Table(table).Create(&g).Error; createErr != nil {
				return ApplyResult{}, fmt.Errorf("authz/grants: insert grant: %w", createErr)
			}
			res.Grant = g
			res.GrantWritten = true
		default:
			return ApplyResult{}, fmt.Errorf("authz/grants: check duplicate grant: %w", err)
		}
	}

	inserted, deleted, err := ensureGroupingRuleTx(ctx, tx, pc.rule)
	if err != nil {
		return ApplyResult{}, err
	}
	res.RuleInserted = inserted
	res.RuleDeleted = deleted
	return res, nil
}

func (s *Syncer) applyRevokeTx(ctx context.Context, tx *gorm.DB, pc preparedChange) (ApplyResult, error) {
	res := ApplyResult{
		Action: ActionRevoke,
		Grant:  pc.grant,
		Rule:   pc.rule,
	}

	if !pc.mirrorOnly {
		g := pc.grant
		q := tx.WithContext(ctx).Table((corestore.Grant{}).TableName()).
			Where("account_id = ? AND user_id = ? AND role = ? AND scope_type = ? AND scope_id = ?",
				g.AccountID, g.UserID, g.Role, g.ScopeType, g.ScopeID)
		if g.ID != "" {
			q = q.Where("id = ?", g.ID)
		}
		if g.GrantedBy != "" {
			q = q.Where("granted_by = ?", g.GrantedBy)
		}
		del := q.Delete(&corestore.Grant{})
		if del.Error != nil {
			return ApplyResult{}, fmt.Errorf("authz/grants: delete grant: %w", del.Error)
		}
		res.GrantDeleted = del.RowsAffected
	}

	remaining, err := countBackingGrantsTx(ctx, tx, pc.grant, pc.rule)
	if err != nil {
		return ApplyResult{}, err
	}

	if remaining == 0 {
		deleted, delErr := deleteGroupingRuleTx(ctx, tx, pc.rule)
		if delErr != nil {
			return ApplyResult{}, delErr
		}
		res.RuleDeleted = deleted
		return res, nil
	}

	// At least one other grant (such as a manual grant overlapping an SSO role)
	// still backs this exact Casbin tuple; ensure the `g` row remains present.
	inserted, deleted, ensureErr := ensureGroupingRuleTx(ctx, tx, pc.rule)
	if ensureErr != nil {
		return ApplyResult{}, ensureErr
	}
	res.RuleInserted = inserted
	res.RuleDeleted = deleted
	return res, nil
}

func countBackingGrantsTx(ctx context.Context, tx *gorm.DB, g corestore.Grant, rule Rule) (int64, error) {
	q := tx.WithContext(ctx).
		Table((corestore.Grant{}).TableName()).
		Where("user_id = ? AND role = ?", g.UserID, g.Role)

	if rule.Domain == PlatformDomain {
		q = q.Where("scope_id = ? AND scope_type IN ?", PlatformDomain, []string{ScopeTypePlatform, PlatformDomain})
	} else {
		q = q.Where("scope_type = ? AND scope_id = ?", g.ScopeType, g.ScopeID)
		if g.ScopeType == ScopeTypeAccount && g.AccountID != "" {
			q = q.Where("account_id = ?", g.AccountID)
		}
	}

	var count int64
	if err := q.Count(&count).Error; err != nil {
		return 0, fmt.Errorf("authz/grants: count backing grants: %w", err)
	}
	return count, nil
}

func ensureGroupingRuleTx(ctx context.Context, tx *gorm.DB, rule Rule) (inserted int64, deleted int64, err error) {
	table := (corestore.CasbinRule{}).TableName()
	var existingIDs []int64
	err = tx.WithContext(ctx).
		Table(table).
		Select("id").
		Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 = ? AND (v3 IS NULL OR v3 = '') AND (v4 IS NULL OR v4 = '') AND (v5 IS NULL OR v5 = '')",
			casbinGroupingPType, rule.Subject, rule.Role, rule.Domain).
		Order("id ASC").
		Pluck("id", &existingIDs).Error
	if err != nil {
		return 0, 0, fmt.Errorf("authz/grants: query casbin_rule g row: %w", err)
	}

	if len(existingIDs) == 0 {
		v0, v1, v2 := rule.Subject, rule.Role, rule.Domain
		row := corestore.CasbinRule{
			PType: casbinGroupingPType,
			V0:    &v0,
			V1:    &v1,
			V2:    &v2,
		}
		if createErr := tx.WithContext(ctx).Table(table).Create(&row).Error; createErr != nil {
			return 0, 0, fmt.Errorf("authz/grants: insert casbin_rule g row: %w", createErr)
		}
		return 1, 0, nil
	}

	if len(existingIDs) > 1 {
		dups := existingIDs[1:]
		del, delErr := deleteCasbinRuleIDsTx(ctx, tx, dups)
		if delErr != nil {
			return 0, 0, delErr
		}
		return 0, del, nil
	}

	return 0, 0, nil
}

func deleteGroupingRuleTx(ctx context.Context, tx *gorm.DB, rule Rule) (int64, error) {
	table := (corestore.CasbinRule{}).TableName()
	del := tx.WithContext(ctx).
		Table(table).
		Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 = ? AND (v3 IS NULL OR v3 = '') AND (v4 IS NULL OR v4 = '') AND (v5 IS NULL OR v5 = '')",
			casbinGroupingPType, rule.Subject, rule.Role, rule.Domain).
		Delete(&corestore.CasbinRule{})
	if del.Error != nil {
		return 0, fmt.Errorf("authz/grants: delete casbin_rule g row: %w", del.Error)
	}
	return del.RowsAffected, nil
}

func deleteCasbinRuleIDsTx(ctx context.Context, tx *gorm.DB, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	const chunkSize = 500
	table := (corestore.CasbinRule{}).TableName()
	var total int64
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		del := tx.WithContext(ctx).
			Table(table).
			Where("TRIM(ptype) = ? AND id IN ?", casbinGroupingPType, ids[start:end]).
			Delete(&corestore.CasbinRule{})
		if del.Error != nil {
			return total, fmt.Errorf("authz/grants: delete casbin_rule rows: %w", del.Error)
		}
		total += del.RowsAffected
	}
	return total, nil
}

func acquireRuleLocksTx(ctx context.Context, tx *gorm.DB, sortedRuleKeys []string) error {
	if !isPostgresDB(tx) {
		return nil
	}
	if err := tx.WithContext(ctx).
		Exec("SELECT pg_advisory_xact_lock_shared(hashtextextended(?, 0))", pgBackfillLockKey).Error; err != nil {
		return fmt.Errorf("authz/grants: acquire shared backfill lock: %w", err)
	}
	for _, key := range sortedRuleKeys {
		if err := tx.WithContext(ctx).
			Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", key).Error; err != nil {
			return fmt.Errorf("authz/grants: acquire grant rule lock: %w", err)
		}
	}
	return nil
}

func acquireBackfillLockTx(ctx context.Context, tx *gorm.DB) error {
	if !isPostgresDB(tx) {
		return nil
	}
	if err := tx.WithContext(ctx).
		Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", pgBackfillLockKey).Error; err != nil {
		return fmt.Errorf("authz/grants: acquire exclusive backfill lock: %w", err)
	}
	return nil
}

func emitPGNotifyTx(ctx context.Context, tx *gorm.DB, channel, payload string) error {
	if !isPostgresDB(tx) {
		return nil
	}
	if err := tx.WithContext(ctx).Exec("SELECT pg_notify(?, ?)", channel, payload).Error; err != nil {
		return fmt.Errorf("authz/grants: pg_notify failed: %w", err)
	}
	return nil
}

func bindHookGrant(g corestore.Grant, accountID, userID string) (corestore.Grant, error) {
	norm := normalizeGrant(g)
	if norm.AccountID == "" {
		norm.AccountID = accountID
	} else if accountID != "" && norm.AccountID != accountID {
		return corestore.Grant{}, invalidGrantError("hook grant account_id mismatch")
	}
	if norm.UserID == "" {
		norm.UserID = userID
	} else if userID != "" && norm.UserID != userID {
		return corestore.Grant{}, invalidGrantError("hook grant user_id mismatch")
	}
	return norm, nil
}

func resolveAction(action Action, del bool) (Action, error) {
	switch action {
	case "":
		if del {
			return ActionRevoke, nil
		}
		return ActionGrant, nil
	case ActionGrant:
		if del {
			return "", invalidGrantError("conflicting ActionGrant and Delete=true")
		}
		return ActionGrant, nil
	case ActionRevoke:
		return ActionRevoke, nil
	default:
		return "", invalidGrantError("unknown action %q", action)
	}
}

func formatDomain(scopeType, scopeID, accountID, grantedBy string) (string, error) {
	if scopeType == "" || scopeID == "" {
		return "", invalidGrantError("scope_type and scope_id are required")
	}

	if (scopeType == PlatformDomain || scopeType == ScopeTypePlatform) && scopeID == PlatformDomain {
		if strings.HasPrefix(grantedBy, GrantedBySSOPrefix) {
			return "", invalidGrantError("sso grants cannot target platform wildcard domain")
		}
		return PlatformDomain, nil
	}

	if strings.Contains(scopeType, "*") || strings.Contains(scopeID, "*") {
		return "", invalidGrantError("wildcard scope is only permitted for platform grants")
	}
	if !isSafeIdentifier(scopeType) || !isSafeIdentifier(scopeID) {
		return "", invalidGrantError("scope_type and scope_id must not contain whitespace, commas, or colons")
	}
	if scopeType == ScopeTypeAccount && accountID != "" && accountID != scopeID {
		return "", invalidGrantError("account-scoped grant scope_id must match account_id")
	}

	return scopeType + ":" + scopeID, nil
}

func normalizeGrant(g corestore.Grant) corestore.Grant {
	g.ID = strings.TrimSpace(g.ID)
	g.AccountID = strings.TrimSpace(g.AccountID)
	g.UserID = strings.TrimSpace(g.UserID)
	g.Role = strings.TrimSpace(g.Role)
	g.ScopeType = strings.TrimSpace(g.ScopeType)
	g.ScopeID = strings.TrimSpace(g.ScopeID)
	g.GrantedBy = strings.TrimSpace(g.GrantedBy)
	return g
}

func sameGrantAttributes(a, b corestore.Grant) bool {
	return a.AccountID == b.AccountID &&
		a.UserID == b.UserID &&
		a.Role == b.Role &&
		a.ScopeType == b.ScopeType &&
		a.ScopeID == b.ScopeID &&
		a.GrantedBy == b.GrantedBy
}

func matchesRevokeFilter(candidate, filter corestore.Grant) bool {
	if filter.AccountID != "" && candidate.AccountID != filter.AccountID {
		return false
	}
	if filter.UserID != "" && candidate.UserID != filter.UserID {
		return false
	}
	if filter.Role != "" && candidate.Role != filter.Role {
		return false
	}
	if filter.ScopeType != "" && candidate.ScopeType != filter.ScopeType {
		return false
	}
	if filter.ScopeID != "" && candidate.ScopeID != filter.ScopeID {
		return false
	}
	if filter.GrantedBy != "" && candidate.GrantedBy != filter.GrantedBy {
		return false
	}
	return true
}

func ruleLockKey(r Rule) string {
	return pgRuleLockPrefix + r.Subject + ":" + r.Domain
}

func isSafeIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f || c == ',' || c == ':' || c == '*' {
			return false
		}
	}
	return true
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func invalidGrantError(format string, args ...any) error {
	return fmt.Errorf("%w: %w: "+format, append([]any{ports.ErrInvalidInput, ErrInvalidGrant}, args...)...)
}

func isPostgresDB(db *gorm.DB) bool {
	if db == nil || db.Dialector == nil {
		return false
	}
	return strings.EqualFold(db.Dialector.Name(), "postgres")
}

func txContext(tx *gorm.DB) context.Context {
	if tx != nil && tx.Statement != nil && tx.Statement.Context != nil {
		return tx.Statement.Context
	}
	return context.Background()
}

func (s *Syncer) logEvent(ctx context.Context, level slog.Level, accountID, outcome string, extra ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if accountID == "" {
		accountID, _ = ports.AccountFromContext(ctx)
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	s.logger.LogAttrs(ctx, level, "auth.auth_grant_sync", attrs...)
}
