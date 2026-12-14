package approvals

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time port conformance checks.
var (
	_ ports.Tx                         = (*Store)(nil)
	_ ports.ApprovalRepo[Approval]     = (*ApprovalRepo)(nil)
	_ ports.PolicyRuleRepo[PolicyRule] = (*PolicyRuleRepo)(nil)
	_ ports.VersionedRepo[PolicyRule]  = (*PolicyRuleRepo)(nil)
	_ ports.AuditEventRepo[AuditEvent] = (*AuditEventRepo)(nil)
)

type txContextKey struct {
	store *Store
}

// Store owns the GORM DB handle, dialect metadata, ports.Tx coordinator, and
// repositories for `approvals`, `policy_rules`, and `audit_events`.
type Store struct {
	db          *gorm.DB
	dialect     Dialect
	clock       ports.Clock
	logger      *slog.Logger
	serviceName string
	sqliteMu    sync.Mutex
}

// Open wraps a caller-managed *sql.DB with GORM using the specified Dialect
// (DialectPostgres or DialectSQLite). Closing sqlDB remains the caller's responsibility.
func Open(dialect Dialect, sqlDB *sql.DB, opts ...Option) (*Store, error) {
	dialector, err := NewDialector(dialect, sqlDB)
	if err != nil {
		return nil, err
	}
	gdb, err := gorm.Open(dialector, &gorm.Config{
		Logger:                 gormlogger.Default.LogMode(gormlogger.Silent),
		SkipDefaultTransaction: true,
		NowFunc: func() time.Time {
			return time.Now().UTC().Truncate(time.Microsecond)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("approvals: open gorm (%s): %w", dialect, err)
	}
	return newStore(gdb, dialect, opts...)
}

// OpenGORM wraps an existing *gorm.DB whose dialector name is "postgres" or "sqlite".
func OpenGORM(gdb *gorm.DB, opts ...Option) (*Store, error) {
	if gdb == nil || gdb.Dialector == nil {
		return nil, fmt.Errorf("%w: gorm.DB must not be nil", ports.ErrInvalidInput)
	}
	var dialect Dialect
	switch strings.ToLower(gdb.Dialector.Name()) {
	case string(DialectPostgres):
		dialect = DialectPostgres
	case string(DialectSQLite), "sqlite3":
		dialect = DialectSQLite
	default:
		return nil, fmt.Errorf("%w: unsupported gorm dialector %q", ports.ErrInvalidInput, gdb.Dialector.Name())
	}
	return newStore(gdb, dialect, opts...)
}

func newStore(gdb *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	defaultSvc := "hugo-cloud"
	if dialect == DialectSQLite {
		defaultSvc = "hugod"
	}
	cfg := storeConfig{
		clock:       ports.RealClock{},
		logger:      slog.New(slog.DiscardHandler),
		serviceName: defaultSvc,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Store{
		db:          gdb,
		dialect:     dialect,
		clock:       cfg.clock,
		logger:      cfg.logger,
		serviceName: cfg.serviceName,
	}, nil
}

// Dialect returns the store's active SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// Approvals returns the tenant-scoped ports.ApprovalRepo implementation.
func (s *Store) Approvals() *ApprovalRepo { return &ApprovalRepo{store: s} }

// PolicyRules returns the tenant-scoped ports.PolicyRuleRepo & ports.VersionedRepo implementation.
func (s *Store) PolicyRules() *PolicyRuleRepo { return &PolicyRuleRepo{store: s} }

// AuditEvents returns the tenant-scoped ports.AuditEventRepo implementation.
func (s *Store) AuditEvents() *AuditEventRepo { return &AuditEventRepo{store: s} }

// AuditChain returns the transactional hash-chained audit writer and verifier.
func (s *Store) AuditChain() *AuditChain { return &AuditChain{store: s} }

// InTx executes fn inside an atomic database transaction bound to ctx.
// Nested calls reuse the enclosing transaction. Returning a non-nil error or
// panicking rolls back all writes performed inside fn.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) (retErr error) {
	if fn == nil {
		return ports.ErrInvalidInput
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if existing, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && existing != nil {
		return fn(ctx)
	}

	if s.dialect == DialectSQLite {
		s.sqliteMu.Lock()
		defer s.sqliteMu.Unlock()
	}

	tx := s.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return fmt.Errorf("approvals: begin tx: %w", tx.Error)
	}

	defer func() {
		if rec := recover(); rec != nil {
			_ = tx.Rollback().Error
			panic(rec)
		}
		if retErr != nil {
			_ = tx.Rollback().Error
		}
	}()

	if s.dialect == DialectPostgres {
		if acct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(acct) != "" {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", strings.TrimSpace(acct)).Error; err != nil {
				return fmt.Errorf("approvals: set postgres account context: %w", err)
			}
		}
	}

	txCtx := context.WithValue(ctx, txContextKey{store: s}, tx)
	if err := fn(txCtx); err != nil {
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return fmt.Errorf("approvals: commit tx: %w", err)
	}
	return nil
}

func (s *Store) dbFromContext(ctx context.Context) *gorm.DB {
	if ctx != nil {
		if tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && tx != nil {
			return tx.WithContext(ctx)
		}
	}
	return s.db.WithContext(ctx)
}

// withAccountDB executes fn with an RLS-scoped transaction on Postgres when ctx
// does not already carry an active transaction for this Store, ensuring
// `app.account_id` is stamped for tenant-scoped reads such as audit_events.
func (s *Store) withAccountDB(ctx context.Context, fn func(db *gorm.DB) error) error {
	if s.dialect == DialectPostgres {
		if ctx != nil {
			if tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && tx != nil {
				return fn(tx.WithContext(ctx))
			}
		}
		return s.InTx(ctx, func(txCtx context.Context) error {
			return fn(s.dbFromContext(txCtx))
		})
	}
	return fn(s.dbFromContext(ctx))
}

func (s *Store) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.LogAttrs(ctx, level, "db.db_approvals",
		slog.String("service", s.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func encodeCursor(id string) string {
	if id == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: malformed cursor", ports.ErrInvalidInput)
	}
	return string(b), nil
}

func validateFixedID(field, val string, required bool) (string, error) {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		if required {
			return "", fmt.Errorf("%w: %s is required", ports.ErrInvalidInput, field)
		}
		return "", nil
	}
	if len(trimmed) > 26 {
		return "", fmt.Errorf("%w: %s exceeds 26 characters", ports.ErrInvalidInput, field)
	}
	return trimmed, nil
}

// --- ApprovalRepo ---

// ApprovalRepo implements ports.ApprovalRepo[Approval] over Postgres and SQLite.
type ApprovalRepo struct {
	store *Store
}

// Get fetches a single approval card belonging to the context account.
func (r *ApprovalRepo) Get(ctx context.Context, id string) (Approval, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Approval{}, err
	}
	var item Approval
	err = r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", strings.TrimSpace(id), acct).
		Take(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Approval{}, ports.ErrNotFound
	}
	if err != nil {
		return Approval{}, fmt.Errorf("approvals: get approval: %w", err)
	}
	return item, nil
}

// List returns cursor-paginated approvals scoped to the context account.
// Supported Filter keys: status, kind, run_id, tool_call_id, answer, answered_by, summary.
func (r *ApprovalRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Approval], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[Approval]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Approval]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFromContext(ctx).Where("account_id = ?", acct)
	for k, v := range opts.Filter {
		switch k {
		case "status", "kind", "run_id", "tool_call_id", "answer", "answered_by", "summary":
			q = q.Where(k+" = ?", v)
		default:
			return ports.Page[Approval]{}, fmt.Errorf("%w: unsupported approvals filter %q", ports.ErrInvalidInput, k)
		}
	}
	if cursorID != "" {
		q = q.Where("id > ?", cursorID)
	}

	var items []Approval
	if err := q.Order("id ASC").Limit(limit + 1).Find(&items).Error; err != nil {
		return ports.Page[Approval]{}, fmt.Errorf("approvals: list approvals: %w", err)
	}

	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[Approval]{Items: items, NextCursor: next}, nil
}

// Put inserts or updates an approval card scoped to the context account.
// Attempting to overwrite an approval owned by another account returns ports.ErrConflict.
func (r *ApprovalRepo) Put(ctx context.Context, item Approval) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if item.AccountID != "" && trimFixedID(item.AccountID) != acct {
		return ports.ErrConflict
	}
	id, err := validateFixedID("id", item.ID, true)
	if err != nil {
		return err
	}
	runID, err := validateFixedID("run_id", item.RunID, true)
	if err != nil {
		return err
	}
	toolCallID, err := validateFixedID("tool_call_id", item.ToolCallID, true)
	if err != nil {
		return err
	}

	item.ID = id
	item.AccountID = acct
	item.RunID = runID
	item.ToolCallID = toolCallID
	item.AnsweredBy = trimFixedIDPtr(item.AnsweredBy)
	if item.Status == "" {
		item.Status = ApprovalStatusOpen
	}
	if len(item.Detail) == 0 {
		item.Detail = JSONBytes("{}")
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.clock.Now()
	}
	item.CreatedAt = item.CreatedAt.UTC().Truncate(time.Microsecond)
	if item.AnsweredAt != nil && !item.AnsweredAt.IsZero() {
		t := item.AnsweredAt.UTC().Truncate(time.Microsecond)
		item.AnsweredAt = &t
	}

	return r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFromContext(txCtx)
		var existingAcct string
		checkErr := tx.Table("approvals").Select("account_id").Where("id = ?", item.ID).Take(&existingAcct).Error
		if checkErr != nil && !errors.Is(checkErr, gorm.ErrRecordNotFound) {
			return fmt.Errorf("approvals: put ownership check: %w", checkErr)
		}
		if checkErr == nil && trimFixedID(existingAcct) != acct {
			return ports.ErrConflict
		}

		res := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"run_id", "tool_call_id", "kind", "summary", "detail",
				"status", "answer", "answered_by", "answered_at",
			}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Eq{
						Column: clause.Column{Table: "approvals", Name: "account_id"},
						Value:  acct,
					},
				},
			},
		}).Create(&item)
		if res.Error != nil {
			return fmt.Errorf("approvals: put approval: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
}

// Answer atomically transitions an open approval belonging to the context
// account into the `answered` state. Returns ports.ErrNotFound when missing or
// owned by another account, and ports.ErrConflict if already answered/closed.
func (r *ApprovalRepo) Answer(ctx context.Context, id, answer, answeredBy string, answeredAt time.Time) (Approval, error) {
	return r.AnswerWithDetail(ctx, id, answer, answeredBy, answeredAt, nil)
}

// AnswerWithDetail atomically transitions an open approval belonging to the
// context account into the `answered` state, optionally updating detail in the
// same UPDATE statement so readers never observe status='answered' before note
// or detail metadata is committed.
func (r *ApprovalRepo) AnswerWithDetail(ctx context.Context, id, answer, answeredBy string, answeredAt time.Time, detail JSONBytes) (Approval, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Approval{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" || strings.TrimSpace(answer) == "" {
		return Approval{}, fmt.Errorf("%w: approval id and answer are required", ports.ErrInvalidInput)
	}
	ansBy, err := validateFixedID("answered_by", answeredBy, false)
	if err != nil {
		return Approval{}, err
	}
	if answeredAt.IsZero() {
		answeredAt = r.store.clock.Now()
	}
	answeredAt = answeredAt.UTC().Truncate(time.Microsecond)

	var out Approval
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFromContext(txCtx)
		var existing Approval
		if err := tx.Where("id = ? AND account_id = ?", id, acct).Take(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return fmt.Errorf("approvals: answer lookup: %w", err)
		}
		if existing.Status != ApprovalStatusOpen {
			return ports.ErrConflict
		}

		updates := map[string]any{
			"status":      ApprovalStatusAnswered,
			"answer":      answer,
			"answered_at": answeredAt,
		}
		if ansBy != "" {
			updates["answered_by"] = ansBy
		} else {
			updates["answered_by"] = nil
		}
		if len(detail) > 0 {
			updates["detail"] = JSONBytes(append([]byte(nil), detail...))
		}

		res := tx.Model(&Approval{}).
			Where("id = ? AND account_id = ? AND status = ?", id, acct, ApprovalStatusOpen).
			Updates(updates)
		if res.Error != nil {
			return fmt.Errorf("approvals: answer update: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}

		if err := tx.Where("id = ? AND account_id = ?", id, acct).Take(&out).Error; err != nil {
			return fmt.Errorf("approvals: answer reload: %w", err)
		}
		return nil
	})
	if err != nil {
		return Approval{}, err
	}
	r.store.logEvent(ctx, slog.LevelInfo, acct, "", out.RunID, "approval_answered")
	return out, nil
}

// Delete removes an approval card owned by the context account.
func (r *ApprovalRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	res := r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", strings.TrimSpace(id), acct).
		Delete(&Approval{})
	if res.Error != nil {
		return fmt.Errorf("approvals: delete approval: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- PolicyRuleRepo ---

// PolicyRuleRepo implements ports.PolicyRuleRepo[PolicyRule] and
// ports.VersionedRepo[PolicyRule] over Postgres and SQLite.
type PolicyRuleRepo struct {
	store *Store
}

// Get fetches a policy rule belonging to the context account.
func (r *PolicyRuleRepo) Get(ctx context.Context, id string) (PolicyRule, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return PolicyRule{}, err
	}
	var item PolicyRule
	err = r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", strings.TrimSpace(id), acct).
		Take(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PolicyRule{}, ports.ErrNotFound
	}
	if err != nil {
		return PolicyRule{}, fmt.Errorf("approvals: get policy rule: %w", err)
	}
	return item, nil
}

// List returns cursor-paginated policy rules scoped to the context account.
// Supported Filter keys: scope, rule_id, then, granted_on_kind_card.
func (r *PolicyRuleRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[PolicyRule], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[PolicyRule]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[PolicyRule]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFromContext(ctx).Where("account_id = ?", acct)
	for k, v := range opts.Filter {
		switch k {
		case "scope", "rule_id":
			q = q.Where(k+" = ?", v)
		case "then":
			q = q.Where(`"then" = ?`, v)
		case "granted_on_kind_card":
			b, parseErr := strconv.ParseBool(strings.TrimSpace(v))
			if parseErr != nil {
				return ports.Page[PolicyRule]{}, fmt.Errorf("%w: invalid boolean filter %q", ports.ErrInvalidInput, v)
			}
			q = q.Where("granted_on_kind_card = ?", b)
		default:
			return ports.Page[PolicyRule]{}, fmt.Errorf("%w: unsupported policy_rules filter %q", ports.ErrInvalidInput, k)
		}
	}
	if cursorID != "" {
		q = q.Where("id > ?", cursorID)
	}

	var items []PolicyRule
	if err := q.Order("id ASC").Limit(limit + 1).Find(&items).Error; err != nil {
		return ports.Page[PolicyRule]{}, fmt.Errorf("approvals: list policy rules: %w", err)
	}

	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[PolicyRule]{Items: items, NextCursor: next}, nil
}

// Put inserts or updates a policy rule scoped to the context account.
// Attempting to overwrite a rule owned by another account returns ports.ErrConflict.
func (r *PolicyRuleRepo) Put(ctx context.Context, item PolicyRule) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if item.AccountID != "" && trimFixedID(item.AccountID) != acct {
		return ports.ErrConflict
	}
	id, err := validateFixedID("id", item.ID, true)
	if err != nil {
		return err
	}
	item.ID = id
	item.AccountID = acct
	if item.Version <= 0 {
		item.Version = 1
	}

	return r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFromContext(txCtx)
		var existingAcct string
		checkErr := tx.Table("policy_rules").Select("account_id").Where("id = ?", item.ID).Take(&existingAcct).Error
		if checkErr != nil && !errors.Is(checkErr, gorm.ErrRecordNotFound) {
			return fmt.Errorf("approvals: put policy rule check: %w", checkErr)
		}
		if checkErr == nil && trimFixedID(existingAcct) != acct {
			return ports.ErrConflict
		}

		res := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"scope", "rule_id", "when_cel", "then", "reason", "granted_on_kind_card", "version",
			}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Eq{
						Column: clause.Column{Table: "policy_rules", Name: "account_id"},
						Value:  acct,
					},
				},
			},
		}).Create(&item)
		if res.Error != nil {
			return fmt.Errorf("approvals: put policy rule: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
}

// PutIfVersion performs an optimistic compare-and-swap write on `policy_rules`.
// baseVersion == 0 requires a new row; baseVersion > 0 requires an existing
// row owned by the context account whose version equals baseVersion.
func (r *PolicyRuleRepo) PutIfVersion(ctx context.Context, item PolicyRule, baseVersion int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: baseVersion must be >= 0", ports.ErrInvalidInput)
	}
	if item.AccountID != "" && trimFixedID(item.AccountID) != acct {
		return ports.ErrConflict
	}
	id, err := validateFixedID("id", item.ID, true)
	if err != nil {
		return err
	}
	item.ID = id
	item.AccountID = acct

	if baseVersion == 0 {
		if item.Version <= 0 {
			item.Version = 1
		}
		res := r.store.dbFromContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoNothing: true,
		}).Create(&item)
		if res.Error != nil {
			return fmt.Errorf("approvals: put policy rule if version=0: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	}

	if item.Version <= baseVersion {
		item.Version = baseVersion + 1
	}

	res := r.store.dbFromContext(ctx).
		Model(&PolicyRule{}).
		Where("id = ? AND account_id = ? AND version = ?", item.ID, acct, baseVersion).
		Select("scope", "rule_id", "when_cel", "then", "reason", "granted_on_kind_card", "version").
		Updates(&item)
	if res.Error != nil {
		return fmt.Errorf("approvals: put policy rule if version=%d: %w", baseVersion, res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// Delete removes a policy rule owned by the context account.
func (r *PolicyRuleRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	res := r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", strings.TrimSpace(id), acct).
		Delete(&PolicyRule{})
	if res.Error != nil {
		return fmt.Errorf("approvals: delete policy rule: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- AuditEventRepo ---

// AuditEventRepo implements ports.AuditEventRepo[AuditEvent] over Postgres and SQLite.
// Normal runtime audit writes SHOULD go through AuditChain.Append so hash-chain
// links are computed atomically in one transaction.
type AuditEventRepo struct {
	store *Store
}

// Get fetches a single audit event belonging to the context account.
func (r *AuditEventRepo) Get(ctx context.Context, id string) (AuditEvent, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return AuditEvent{}, err
	}
	var item AuditEvent
	err = r.store.withAccountDB(ctx, func(db *gorm.DB) error {
		return db.Where("id = ? AND account_id = ?", strings.TrimSpace(id), acct).
			Take(&item).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AuditEvent{}, ports.ErrNotFound
	}
	if err != nil {
		return AuditEvent{}, fmt.Errorf("approvals: get audit event: %w", err)
	}
	return item, nil
}

// List returns cursor-paginated audit events scoped to the context account.
// Supported Filter keys: actor, bot_id, run_id, action, kind, target, rule_id, outcome, resource_type, q, order, since, until.
func (r *AuditEventRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[AuditEvent], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[AuditEvent]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[AuditEvent]{}, err
	}
	limit := opts.NormalizeLimit()

	orderDesc := false
	var sinceTS, untilTS *time.Time
	for k, v := range opts.Filter {
		switch k {
		case "actor", "bot_id", "run_id", "action", "kind", "target", "rule_id", "outcome", "resource_type", "q":
		case "order":
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "", "asc":
				orderDesc = false
			case "desc":
				orderDesc = true
			default:
				return ports.Page[AuditEvent]{}, fmt.Errorf("%w: invalid order %q", ports.ErrInvalidInput, v)
			}
		case "since":
			ts, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(v))
			if parseErr != nil {
				return ports.Page[AuditEvent]{}, fmt.Errorf("%w: invalid since timestamp", ports.ErrInvalidInput)
			}
			u := ts.UTC()
			sinceTS = &u
		case "until":
			ts, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(v))
			if parseErr != nil {
				return ports.Page[AuditEvent]{}, fmt.Errorf("%w: invalid until timestamp", ports.ErrInvalidInput)
			}
			u := ts.UTC()
			untilTS = &u
		default:
			return ports.Page[AuditEvent]{}, fmt.Errorf("%w: unsupported audit_events filter %q", ports.ErrInvalidInput, k)
		}
	}

	var items []AuditEvent
	err = r.store.withAccountDB(ctx, func(db *gorm.DB) error {
		q := db.Where("account_id = ?", acct)
		for k, v := range opts.Filter {
			switch k {
			case "actor", "bot_id", "run_id", "action", "kind", "target", "rule_id", "outcome":
				q = q.Where(k+" = ?", v)
			case "resource_type":
				rt := strings.ToLower(strings.TrimSpace(v))
				if rt != "" {
					q = q.Where("(LOWER(COALESCE(kind, '')) = ? OR LOWER(COALESCE(target, '')) LIKE ?)", rt, rt+":%")
				}
			case "q":
				term := strings.ToLower(strings.TrimSpace(v))
				if term != "" {
					pat := "%" + term + "%"
					q = q.Where(
						"(LOWER(actor) LIKE ? OR LOWER(action) LIKE ? OR LOWER(COALESCE(kind, '')) LIKE ? OR LOWER(COALESCE(target, '')) LIKE ? OR LOWER(COALESCE(rule_id, '')) LIKE ? OR LOWER(outcome) LIKE ?)",
						pat, pat, pat, pat, pat, pat,
					)
				}
			}
		}
		if sinceTS != nil {
			q = q.Where("at >= ?", *sinceTS)
		}
		if untilTS != nil {
			q = q.Where("at <= ?", *untilTS)
		}
		orderClause := "id ASC"
		if orderDesc {
			orderClause = "id DESC"
			if cursorID != "" {
				q = q.Where("id < ?", cursorID)
			}
		} else if cursorID != "" {
			q = q.Where("id > ?", cursorID)
		}
		return q.Order(orderClause).Limit(limit + 1).Find(&items).Error
	})
	if err != nil {
		return ports.Page[AuditEvent]{}, fmt.Errorf("approvals: list audit events: %w", err)
	}

	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[AuditEvent]{Items: items, NextCursor: next}, nil
}

// Put inserts or updates an audit event row scoped to the context account
// (satisfying ports.Repo[AuditEvent] for sync projection, seed reset/load, and
// conformance tests). Attempting to overwrite another account's row returns ports.ErrConflict.
func (r *AuditEventRepo) Put(ctx context.Context, item AuditEvent) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if item.AccountID != "" && trimFixedID(item.AccountID) != acct {
		return ports.ErrConflict
	}
	id, err := validateFixedID("id", item.ID, true)
	if err != nil {
		return err
	}
	item.ID = id
	item.AccountID = acct
	item.BotID = trimFixedIDPtr(item.BotID)
	item.RunID = trimFixedIDPtr(item.RunID)
	if item.At.IsZero() {
		item.At = r.store.clock.Now()
	}
	item.At = item.At.UTC().Truncate(time.Microsecond)

	return r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFromContext(txCtx)
		var existingAcct string
		checkErr := tx.Table("audit_events").Select("account_id").Where("id = ?", item.ID).Take(&existingAcct).Error
		if checkErr != nil && !errors.Is(checkErr, gorm.ErrRecordNotFound) {
			return fmt.Errorf("approvals: put audit event check: %w", checkErr)
		}
		if checkErr == nil && trimFixedID(existingAcct) != acct {
			return ports.ErrConflict
		}

		res := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"at", "actor", "bot_id", "run_id", "action", "kind",
				"target", "rule_id", "outcome", "hash_prev", "hash",
			}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Eq{
						Column: clause.Column{Table: "audit_events", Name: "account_id"},
						Value:  acct,
					},
				},
			},
		}).Create(&item)
		if res.Error != nil {
			return fmt.Errorf("approvals: put audit event: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
}

// Delete removes an audit event row owned by the context account (intended for
// seed `--reset` and test cleanup; production database roles are append-only).
func (r *AuditEventRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	res := r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", strings.TrimSpace(id), acct).
		Delete(&AuditEvent{})
	if res.Error != nil {
		return fmt.Errorf("approvals: delete audit event: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}
