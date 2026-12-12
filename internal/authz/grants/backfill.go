package grants

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"gorm.io/gorm"
)

// BackfillReport summarizes the result of rebuilding Casbin `g` rows from
// `grants`.
type BackfillReport struct {
	TotalGrants  int
	DesiredRules int
	Inserted     int
	Deleted      int
	Unchanged    int
	Changed      int
	NotifiedInTx bool
	Notified     bool
}

// BackfillOption customizes Backfill, BackfillTx, BackfillStore, or
// BackfillSQL.
type BackfillOption func(*backfillConfig)

type backfillConfig struct {
	enforcer      PolicyReloader
	notifyChannel string
	notifyTimeout time.Duration
	onNotify      func(ctx context.Context) error
	logger        *slog.Logger
}

// WithBackfillEnforcer attaches a local PolicyReloader (such as
// `*enforcer.Enforcer`) to reload and notify after a non-zero backfill commit.
func WithBackfillEnforcer(reloader PolicyReloader) BackfillOption {
	return func(cfg *backfillConfig) {
		cfg.enforcer = reloader
	}
}

// WithBackfillNotifyChannel overrides the PostgreSQL NOTIFY channel emitted
// inside the backfill transaction (defaults to DefaultNotifyChannel).
func WithBackfillNotifyChannel(channel string) BackfillOption {
	return func(cfg *backfillConfig) {
		cfg.notifyChannel = channel
	}
}

// WithBackfillNotifyTimeout overrides the bounded timeout used for post-commit
// enforcer reload and notification.
func WithBackfillNotifyTimeout(timeout time.Duration) BackfillOption {
	return func(cfg *backfillConfig) {
		cfg.notifyTimeout = timeout
	}
}

// WithBackfillOnNotify registers an optional post-commit notification callback.
func WithBackfillOnNotify(fn func(ctx context.Context) error) BackfillOption {
	return func(cfg *backfillConfig) {
		cfg.onNotify = fn
	}
}

// WithBackfillLogger sets the structured logger used for `auth.auth_grant_sync`
// backfill events.
func WithBackfillLogger(logger *slog.Logger) BackfillOption {
	return func(cfg *backfillConfig) {
		cfg.logger = logger
	}
}

// Backfill idempotently rebuilds every `ptype = 'g'` row in `casbin_rule` from
// `grants` inside a single database transaction using s's configured DB,
// enforcer, channel, and logger.
func (s *Syncer) Backfill(ctx context.Context) (BackfillReport, error) {
	if s == nil || s.db == nil {
		return BackfillReport{}, ErrNilDB
	}
	return Backfill(ctx, s.db,
		WithBackfillEnforcer(s.enforcer),
		WithBackfillNotifyChannel(s.notifyChannel),
		WithBackfillNotifyTimeout(s.notifyTimeout),
		WithBackfillOnNotify(s.onNotify),
		WithBackfillLogger(s.logger),
	)
}

// Backfill idempotently rebuilds every Casbin `g` row in `casbin_rule` from
// `grants` inside a single database transaction without modifying `p` rows.
// After commit, if any `g` row changed, Backfill reloads and notifies any
// configured PolicyReloader on a detached bounded context.
//
// Backfill is intended for seed (`make seed`) and repair commands running with
// a database role permitted to read every row in `grants`.
func Backfill(ctx context.Context, db *gorm.DB, opts ...BackfillOption) (BackfillReport, error) {
	if db == nil {
		return BackfillReport{}, ErrNilDB
	}
	if ctx == nil {
		ctx = context.Background()
	}

	syncer, err := buildBackfillSyncer(opts)
	if err != nil {
		return BackfillReport{}, err
	}

	var report BackfillReport
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var txErr error
		report, txErr = backfillInTx(ctx, tx, syncer)
		return txErr
	})
	if err != nil {
		return BackfillReport{}, err
	}

	if report.Changed > 0 && (syncer.enforcer != nil || syncer.onNotify != nil) {
		if notifyErr := syncer.Notify(ctx); notifyErr != nil {
			return report, fmt.Errorf("authz/grants: post-commit backfill notify: %w", notifyErr)
		}
		report.Notified = true
	}

	return report, nil
}

// BackfillTx idempotently rebuilds every Casbin `g` row in `casbin_rule` from
// `grants` inside a caller-managed transaction tx. Callers that configure an
// enforcer should invoke `Syncer.Notify(ctx)` after `tx.Commit()` succeeds.
func BackfillTx(ctx context.Context, tx *gorm.DB, opts ...BackfillOption) (BackfillReport, error) {
	if tx == nil {
		return BackfillReport{}, ErrNilTx
	}
	if ctx == nil {
		ctx = txContext(tx)
	}
	syncer, err := buildBackfillSyncer(opts)
	if err != nil {
		return BackfillReport{}, err
	}
	return backfillInTx(ctx, tx, syncer)
}

// BackfillStore wraps Backfill for callers holding a `*corestore.Store`.
func BackfillStore(ctx context.Context, store *corestore.Store, opts ...BackfillOption) (BackfillReport, error) {
	if store == nil || store.DB() == nil {
		return BackfillReport{}, ErrNilDB
	}
	return Backfill(ctx, store.DB(), opts...)
}

// BackfillSQL wraps Backfill for seed and CLI repair callers holding a raw
// `*sql.DB` pool and dialect without closing sqlDB.
func BackfillSQL(ctx context.Context, sqlDB *sql.DB, dialect corestore.Dialect, opts ...BackfillOption) (BackfillReport, error) {
	if sqlDB == nil {
		return BackfillReport{}, ErrNilDB
	}
	store, err := corestore.NewFromSQLDB(sqlDB, dialect, nil, nil)
	if err != nil {
		return BackfillReport{}, fmt.Errorf("authz/grants: wrap sql.DB for backfill: %w", err)
	}
	return Backfill(ctx, store.DB(), opts...)
}

func buildBackfillSyncer(opts []BackfillOption) (*Syncer, error) {
	cfg := backfillConfig{
		notifyChannel: DefaultNotifyChannel,
		notifyTimeout: DefaultNotifyTimeout,
		logger:        slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return New(Config{
		Enforcer:      cfg.enforcer,
		NotifyChannel: cfg.notifyChannel,
		NotifyTimeout: cfg.notifyTimeout,
		OnNotify:      cfg.onNotify,
		Logger:        cfg.logger,
	})
}

func backfillInTx(ctx context.Context, tx *gorm.DB, syncer *Syncer) (BackfillReport, error) {
	if err := acquireBackfillLockTx(ctx, tx); err != nil {
		syncer.logEvent(ctx, slog.LevelError, "", "backfill_failed")
		return BackfillReport{}, err
	}

	var grantRows []corestore.Grant
	if err := tx.WithContext(ctx).
		Table((corestore.Grant{}).TableName()).
		Order("account_id ASC, user_id ASC, role ASC, scope_type ASC, scope_id ASC, id ASC").
		Find(&grantRows).Error; err != nil {
		syncer.logEvent(ctx, slog.LevelError, "", "backfill_failed")
		return BackfillReport{}, fmt.Errorf("authz/grants: backfill read grants: %w", err)
	}

	desired := make(map[Rule]struct{}, len(grantRows))
	for i := range grantRows {
		g := normalizeGrant(grantRows[i])
		rule, err := RuleForGrant(g)
		if err != nil {
			syncer.logEvent(ctx, slog.LevelError, g.AccountID, "backfill_invalid_grant")
			return BackfillReport{}, fmt.Errorf("authz/grants: backfill invalid grant id=%q: %w", g.ID, err)
		}
		desired[rule] = struct{}{}
	}

	var existingRows []corestore.CasbinRule
	if err := tx.WithContext(ctx).
		Table((corestore.CasbinRule{}).TableName()).
		Order("id ASC").
		Find(&existingRows).Error; err != nil {
		syncer.logEvent(ctx, slog.LevelError, "", "backfill_failed")
		return BackfillReport{}, fmt.Errorf("authz/grants: backfill read casbin_rule g rows: %w", err)
	}

	kept := make(map[Rule]struct{}, len(desired))
	var deleteIDs []int64
	for i := range existingRows {
		row := existingRows[i]
		if strings.TrimSpace(row.PType) != casbinGroupingPType {
			continue
		}
		rule, ok := casbinRowToGroupingRule(row)
		if !ok {
			deleteIDs = append(deleteIDs, row.ID)
			continue
		}
		if _, want := desired[rule]; !want {
			deleteIDs = append(deleteIDs, row.ID)
			continue
		}
		if _, alreadyKept := kept[rule]; alreadyKept {
			deleteIDs = append(deleteIDs, row.ID)
			continue
		}
		kept[rule] = struct{}{}
	}

	toInsert := make([]Rule, 0, len(desired))
	for rule := range desired {
		if _, ok := kept[rule]; !ok {
			toInsert = append(toInsert, rule)
		}
	}
	slices.SortFunc(toInsert, compareRules)

	var deletedCount int64
	if len(deleteIDs) > 0 {
		var delErr error
		deletedCount, delErr = deleteCasbinRuleIDsTx(ctx, tx, deleteIDs)
		if delErr != nil {
			syncer.logEvent(ctx, slog.LevelError, "", "backfill_failed")
			return BackfillReport{}, delErr
		}
	}

	table := (corestore.CasbinRule{}).TableName()
	for _, rule := range toInsert {
		v0, v1, v2 := rule.Subject, rule.Role, rule.Domain
		row := corestore.CasbinRule{
			PType: casbinGroupingPType,
			V0:    &v0,
			V1:    &v1,
			V2:    &v2,
		}
		if err := tx.WithContext(ctx).Table(table).Create(&row).Error; err != nil {
			syncer.logEvent(ctx, slog.LevelError, "", "backfill_failed")
			return BackfillReport{}, fmt.Errorf("authz/grants: backfill insert casbin_rule g row: %w", err)
		}
	}

	report := BackfillReport{
		TotalGrants:  len(grantRows),
		DesiredRules: len(desired),
		Inserted:     len(toInsert),
		Deleted:      int(deletedCount),
		Unchanged:    len(kept),
		Changed:      len(toInsert) + int(deletedCount),
	}

	if report.Changed > 0 && isPostgresDB(tx) {
		if err := emitPGNotifyTx(ctx, tx, syncer.notifyChannel, "grant_backfill:"+corestore.NewULID()); err != nil {
			syncer.logEvent(ctx, slog.LevelError, "", "backfill_notify_failed")
			return BackfillReport{}, err
		}
		report.NotifiedInTx = true
	}

	outcome := "backfill_noop"
	if report.Changed > 0 {
		outcome = "backfilled"
	}
	syncer.logEvent(ctx, slog.LevelInfo, "", outcome,
		slog.Int("grants", report.TotalGrants),
		slog.Int("desired_rules", report.DesiredRules),
		slog.Int("inserted", report.Inserted),
		slog.Int("deleted", report.Deleted),
		slog.Int("unchanged", report.Unchanged),
	)
	return report, nil
}

func casbinRowToGroupingRule(row corestore.CasbinRule) (Rule, bool) {
	if row.PType != casbinGroupingPType {
		return Rule{}, false
	}
	v0 := rawStringPtr(row.V0)
	v1 := rawStringPtr(row.V1)
	v2 := rawStringPtr(row.V2)
	if v0 == "" || v1 == "" || v2 == "" {
		return Rule{}, false
	}
	if strings.TrimSpace(v0) != v0 || strings.TrimSpace(v1) != v1 || strings.TrimSpace(v2) != v2 {
		return Rule{}, false
	}
	if rawStringPtr(row.V3) != "" || rawStringPtr(row.V4) != "" || rawStringPtr(row.V5) != "" {
		return Rule{}, false
	}
	return Rule{Subject: v0, Role: v1, Domain: v2}, true
}

func rawStringPtr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func compareRules(a, b Rule) int {
	if c := cmp.Compare(a.Subject, b.Subject); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Role, b.Role); c != 0 {
		return c
	}
	return cmp.Compare(a.Domain, b.Domain)
}
