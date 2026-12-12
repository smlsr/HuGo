package routines

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time assertions verifying every repository satisfies its port contract.
var (
	_ ports.Tx                                   = (*Store)(nil)
	_ ports.RoutineRepo[Routine]                 = (*RoutineRepo)(nil)
	_ ports.VersionedRepo[Routine]               = (*RoutineRepo)(nil)
	_ ports.Repo[RoutineTrigger]                 = (*RoutineTriggerRepo)(nil)
	_ ports.RoutineRunRepo[RoutineRun]           = (*RoutineRunRepo)(nil)
	_ ports.FireClaimer[RoutineRun]              = (*RoutineRunRepo)(nil)
	_ ports.Repo[RoutineItem]                    = (*RoutineItemRepo)(nil)
	_ ports.WebhookEndpointRepo[WebhookEndpoint] = (*WebhookEndpointRepo)(nil)
	_ ports.InboundEmailRepo[InboundEmail]       = (*InboundEmailRepo)(nil)
)

type txContextKey struct {
	store *Store
}

// Option configures a Store.
type Option func(*Store)

// WithLogger attaches a structured slog.Logger for db.db_routines events.
func WithLogger(l *slog.Logger) Option {
	return func(s *Store) {
		if l != nil {
			s.logger = l
		}
	}
}

// Store owns the GORM handle, dialect metadata, and ports.Tx coordinator for
// all routines repositories.
type Store struct {
	db      *gorm.DB
	dialect Dialect
	logger  *slog.Logger
}

// New constructs a Store over a caller-managed *sql.DB for the given dialect.
func New(dialect Dialect, sqlDB *sql.DB, opts ...Option) (*Store, error) {
	dialector, err := NewDialector(dialect, sqlDB)
	if err != nil {
		return nil, err
	}
	gdb, err := gorm.Open(dialector, &gorm.Config{
		Logger:                 gormlogger.Discard,
		SkipDefaultTransaction: true,
		TranslateError:         true,
	})
	if err != nil {
		return nil, fmt.Errorf("routines: open gorm (%s): %w", dialect, err)
	}
	return NewFromGORM(dialect, gdb, opts...)
}

// NewFromGORM wraps an existing *gorm.DB as a routines Store.
func NewFromGORM(dialect Dialect, gdb *gorm.DB, opts ...Option) (*Store, error) {
	if gdb == nil {
		return nil, fmt.Errorf("%w: gorm.DB must not be nil", ports.ErrInvalidInput)
	}
	switch dialect {
	case DialectPostgres, DialectSQLite:
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedDialect, dialect)
	}
	s := &Store{
		db:      gdb,
		dialect: dialect,
		logger:  slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Dialect returns the store's configured SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// InTx executes fn inside an atomic database transaction, binding the active
// *gorm.DB transaction to the context passed to fn so all repositories and
// ClaimFire participate atomically. Returning an error or panicking rolls back.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn == nil {
		return ports.ErrInvalidInput
	}
	base := s.dbFromContext(ctx)
	return base.Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, txContextKey{store: s}, tx)
		return fn(txCtx)
	})
}

func (s *Store) dbFromContext(ctx context.Context) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.db.WithContext(ctx)
}

// Routines returns the tenant-scoped Routine repository.
func (s *Store) Routines() *RoutineRepo { return &RoutineRepo{store: s} }

// Triggers returns the tenant-scoped RoutineTrigger repository.
func (s *Store) Triggers() *RoutineTriggerRepo { return &RoutineTriggerRepo{store: s} }

// Runs returns the tenant-scoped RoutineRun repository and FireClaimer.
func (s *Store) Runs() *RoutineRunRepo { return &RoutineRunRepo{store: s} }

// Items returns the tenant-scoped RoutineItem deduplication repository.
func (s *Store) Items() *RoutineItemRepo { return &RoutineItemRepo{store: s} }

// Webhooks returns the tenant-scoped WebhookEndpoint repository (cloud Postgres).
func (s *Store) Webhooks() *WebhookEndpointRepo { return &WebhookEndpointRepo{store: s} }

// InboundEmails returns the tenant-scoped InboundEmail repository (cloud Postgres).
func (s *Store) InboundEmails() *InboundEmailRepo { return &InboundEmailRepo{store: s} }

func requireContextAccount(ctx context.Context) (context.Context, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ctx, "", err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ctx, "", err
	}
	return ctx, acct, nil
}

func encodeCursor(key string) string {
	if key == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}

func decodeCursor(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(b) == 0 {
		return "", fmt.Errorf("%w: malformed cursor", ports.ErrInvalidInput)
	}
	return string(b), nil
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	if errors.Is(err, gorm.ErrForeignKeyViolated) {
		return ports.ErrInvalidInput
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ports.ErrConflict
		case "23503", "23502", "23514", "22P02", "22001":
			return ports.ErrInvalidInput
		}
	}

	var sqlErr *sqlite.Error
	if errors.As(err, &sqlErr) {
		switch sqlErr.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return ports.ErrConflict
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY, sqlite3.SQLITE_CONSTRAINT_NOTNULL, sqlite3.SQLITE_CONSTRAINT_CHECK:
			return ports.ErrInvalidInput
		}
	}

	return err
}

func validateAccountMatch(ctxAcct, itemAcct string) error {
	if itemAcct != "" && itemAcct != ctxAcct {
		return ports.ErrConflict
	}
	return nil
}

func validateOptionalJSON(raw JSONB) error {
	if len(raw) == 0 {
		return nil
	}
	if !json.Valid(raw) {
		return fmt.Errorf("%w: invalid json", ports.ErrInvalidInput)
	}
	return nil
}

func normalizeTimeUTC(t time.Time, defaultNow bool) time.Time {
	if t.IsZero() {
		if defaultNow {
			return time.Now().UTC()
		}
		return t
	}
	return t.UTC()
}

// --- RoutineRepo ---

// RoutineRepo implements ports.RoutineRepo[Routine] and ports.VersionedRepo[Routine].
type RoutineRepo struct {
	store *Store
}

// Get retrieves a routine by id scoped to the caller's account.
func (r *RoutineRepo) Get(ctx context.Context, id string) (Routine, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return Routine{}, err
	}
	if id == "" {
		return Routine{}, ports.ErrNotFound
	}
	var out Routine
	err = r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		First(&out).Error
	if err != nil {
		return Routine{}, mapDBError(err)
	}
	return out, nil
}

// List returns cursor-paginated routines for the caller's account ordered by id.
// Supported Filter keys: bot_id, name, enabled ("true"/"false"), retry.
func (r *RoutineRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Routine], error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return ports.Page[Routine]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Routine]{}, err
	}

	q := r.store.dbFromContext(ctx).Model(&Routine{}).Where("account_id = ?", acct)
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	for k, v := range opts.Filter {
		switch k {
		case "bot_id":
			q = q.Where("bot_id = ?", v)
		case "name":
			q = q.Where("name = ?", v)
		case "retry":
			q = q.Where("retry = ?", v)
		case "enabled":
			b, parseErr := strconv.ParseBool(v)
			if parseErr != nil {
				return ports.Page[Routine]{}, fmt.Errorf("%w: invalid enabled filter", ports.ErrInvalidInput)
			}
			q = q.Where("enabled = ?", b)
		default:
			return ports.Page[Routine]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
		}
	}

	limit := opts.NormalizeLimit()
	var rows []Routine
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Routine]{}, mapDBError(err)
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[Routine]{Items: rows, NextCursor: nextCursor}, nil
}

// ListEnabled returns all enabled routines for the caller's account ordered by id.
func (r *RoutineRepo) ListEnabled(ctx context.Context) ([]Routine, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return nil, err
	}
	var rows []Routine
	if err := r.store.dbFromContext(ctx).
		Where("account_id = ? AND enabled = ?", acct, true).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

// Put inserts or replaces a routine scoped to the caller's account. Attempting
// to upsert an ID owned by another account returns ports.ErrConflict without
// mutating that tenant's row.
func (r *RoutineRepo) Put(ctx context.Context, item Routine) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.BotID) == "" {
		return fmt.Errorf("%w: routine id and bot_id are required", ports.ErrInvalidInput)
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		return err
	}
	if err := validateOptionalJSON(item.Model); err != nil {
		return err
	}
	item.AccountID = acct
	if item.Retry == "" {
		item.Retry = "none"
	}

	tx := r.store.dbFromContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"bot_id", "name", "instruction", "model", "enabled", "remember_items", "retry", "version",
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "routines.account_id = excluded.account_id"},
			},
		},
	}).Create(&item)
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// PutIfVersion performs an optimistic compare-and-swap write checked against
// baseVersion (0 for initial insert). Returns ports.ErrConflict when the row
// does not match baseVersion or belongs to another account.
func (r *RoutineRepo) PutIfVersion(ctx context.Context, item Routine, baseVersion int64) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 || strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.BotID) == "" {
		return fmt.Errorf("%w: routine id, bot_id, and non-negative baseVersion are required", ports.ErrInvalidInput)
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		return err
	}
	if err := validateOptionalJSON(item.Model); err != nil {
		return err
	}
	item.AccountID = acct
	if item.Retry == "" {
		item.Retry = "none"
	}

	db := r.store.dbFromContext(ctx)
	if baseVersion == 0 {
		tx := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoNothing: true,
		}).Create(&item)
		if tx.Error != nil {
			return mapDBError(tx.Error)
		}
		if tx.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	}

	tx := db.Model(&Routine{}).
		Where("id = ? AND account_id = ? AND version = ?", item.ID, acct, baseVersion).
		Updates(map[string]any{
			"bot_id":         item.BotID,
			"name":           item.Name,
			"instruction":    item.Instruction,
			"model":          item.Model,
			"enabled":        item.Enabled,
			"remember_items": item.RememberItems,
			"retry":          item.Retry,
			"version":        item.Version,
		})
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// Delete removes a routine owned by the caller's account.
func (r *RoutineRepo) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return ports.ErrNotFound
	}
	tx := r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		Delete(&Routine{})
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- RoutineTriggerRepo ---

// RoutineTriggerRepo implements ports.Repo[RoutineTrigger].
type RoutineTriggerRepo struct {
	store *Store
}

// Get retrieves a routine trigger by id scoped to the caller's account.
func (r *RoutineTriggerRepo) Get(ctx context.Context, id string) (RoutineTrigger, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return RoutineTrigger{}, err
	}
	if id == "" {
		return RoutineTrigger{}, ports.ErrNotFound
	}
	var out RoutineTrigger
	err = r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		First(&out).Error
	if err != nil {
		return RoutineTrigger{}, mapDBError(err)
	}
	return out, nil
}

// List returns cursor-paginated triggers for the caller's account ordered by id.
// Supported Filter keys: routine_id, kind.
func (r *RoutineTriggerRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RoutineTrigger], error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return ports.Page[RoutineTrigger]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[RoutineTrigger]{}, err
	}

	q := r.store.dbFromContext(ctx).Model(&RoutineTrigger{}).Where("account_id = ?", acct)
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	for k, v := range opts.Filter {
		switch k {
		case "routine_id":
			q = q.Where("routine_id = ?", v)
		case "kind":
			q = q.Where("kind = ?", v)
		default:
			return ports.Page[RoutineTrigger]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
		}
	}

	limit := opts.NormalizeLimit()
	var rows []RoutineTrigger
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[RoutineTrigger]{}, mapDBError(err)
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[RoutineTrigger]{Items: rows, NextCursor: nextCursor}, nil
}

// ListByRoutine returns all triggers for routineID owned by the caller's account.
func (r *RoutineTriggerRepo) ListByRoutine(ctx context.Context, routineID string) ([]RoutineTrigger, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return nil, err
	}
	var rows []RoutineTrigger
	if err := r.store.dbFromContext(ctx).
		Where("account_id = ? AND routine_id = ?", acct, routineID).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

// Put inserts or replaces a routine trigger scoped to the caller's account.
func (r *RoutineTriggerRepo) Put(ctx context.Context, item RoutineTrigger) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.RoutineID) == "" || strings.TrimSpace(item.Kind) == "" {
		return fmt.Errorf("%w: trigger id, routine_id, and kind are required", ports.ErrInvalidInput)
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		return err
	}
	if len(item.Spec) == 0 {
		item.Spec = JSONB(`{}`)
	} else if !json.Valid(item.Spec) {
		return fmt.Errorf("%w: invalid trigger spec json", ports.ErrInvalidInput)
	}
	item.AccountID = acct

	tx := r.store.dbFromContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"routine_id", "kind", "spec"}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "routine_triggers.account_id = excluded.account_id"},
			},
		},
	}).Create(&item)
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// Delete removes a trigger owned by the caller's account.
func (r *RoutineTriggerRepo) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return ports.ErrNotFound
	}
	tx := r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		Delete(&RoutineTrigger{})
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- RoutineRunRepo ---

// RoutineRunRepo implements ports.RoutineRunRepo[RoutineRun] and
// ports.FireClaimer[RoutineRun] (ClaimFire in claim.go).
type RoutineRunRepo struct {
	store *Store
}

// Get retrieves a routine run by fire_id scoped to the caller's account.
func (r *RoutineRunRepo) Get(ctx context.Context, fireID string) (RoutineRun, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return RoutineRun{}, err
	}
	if fireID == "" {
		return RoutineRun{}, ports.ErrNotFound
	}
	var out RoutineRun
	err = r.store.dbFromContext(ctx).
		Where("fire_id = ? AND account_id = ?", fireID, acct).
		First(&out).Error
	if err != nil {
		return RoutineRun{}, mapDBError(err)
	}
	return out, nil
}

// List returns cursor-paginated routine runs for the caller's account ordered
// by fire_id. Supported Filter keys: routine_id, trigger_id, status, run_id,
// device_id.
func (r *RoutineRunRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RoutineRun], error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return ports.Page[RoutineRun]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[RoutineRun]{}, err
	}

	q := r.store.dbFromContext(ctx).Model(&RoutineRun{}).Where("account_id = ?", acct)
	if afterID != "" {
		q = q.Where("fire_id > ?", afterID)
	}
	for k, v := range opts.Filter {
		switch k {
		case "routine_id":
			q = q.Where("routine_id = ?", v)
		case "trigger_id":
			q = q.Where("trigger_id = ?", v)
		case "status":
			q = q.Where("status = ?", v)
		case "run_id":
			q = q.Where("run_id = ?", v)
		case "device_id":
			q = q.Where("device_id = ?", v)
		default:
			return ports.Page[RoutineRun]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
		}
	}

	limit := opts.NormalizeLimit()
	var rows []RoutineRun
	if err := q.Order("fire_id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[RoutineRun]{}, mapDBError(err)
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[limit-1].FireID)
	}
	return ports.Page[RoutineRun]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a routine run keyed by fire_id scoped to the caller's
// account. Attempting to overwrite another account's fire_id returns
// ports.ErrConflict.
func (r *RoutineRunRepo) Put(ctx context.Context, item RoutineRun) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.FireID) == "" || strings.TrimSpace(item.RoutineID) == "" || strings.TrimSpace(item.TriggerID) == "" {
		return fmt.Errorf("%w: fire_id, routine_id, and trigger_id are required", ports.ErrInvalidInput)
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		return err
	}
	item.AccountID = acct
	if item.Status == "" {
		item.Status = "pending"
	}
	item.ScheduledAt = normalizeTimeUTC(item.ScheduledAt, true)
	item.CreatedAt = normalizeTimeUTC(item.CreatedAt, true)

	tx := r.store.dbFromContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "fire_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"routine_id", "trigger_id", "scheduled_at", "status", "run_id", "device_id",
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "routine_runs.account_id = excluded.account_id"},
			},
		},
	}).Create(&item)
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// Delete removes a routine run owned by the caller's account.
func (r *RoutineRunRepo) Delete(ctx context.Context, fireID string) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if fireID == "" {
		return ports.ErrNotFound
	}
	tx := r.store.dbFromContext(ctx).
		Where("fire_id = ? AND account_id = ?", fireID, acct).
		Delete(&RoutineRun{})
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- RoutineItemRepo ---

// RoutineItemRepo implements ports.Repo[RoutineItem] and 30-day item
// deduplication helpers over routine_items.
type RoutineItemRepo struct {
	store *Store
}

// Get retrieves a routine_items row by composite ID "<routine_id>:<item_key>".
func (r *RoutineItemRepo) Get(ctx context.Context, id string) (RoutineItem, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return RoutineItem{}, err
	}
	routineID, itemKey, ok := ParseRoutineItemID(id)
	if !ok {
		return RoutineItem{}, ports.ErrNotFound
	}
	return r.getScoped(ctx, acct, routineID, itemKey)
}

// GetItem retrieves a routine_items row by (routineID, itemKey) scoped to the
// caller's account.
func (r *RoutineItemRepo) GetItem(ctx context.Context, routineID, itemKey string) (RoutineItem, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return RoutineItem{}, err
	}
	if routineID == "" || itemKey == "" {
		return RoutineItem{}, ports.ErrNotFound
	}
	return r.getScoped(ctx, acct, routineID, itemKey)
}

func (r *RoutineItemRepo) getScoped(ctx context.Context, acct, routineID, itemKey string) (RoutineItem, error) {
	var out RoutineItem
	err := r.store.dbFromContext(ctx).
		Where("routine_id = ? AND item_key = ? AND account_id = ?", routineID, itemKey, acct).
		First(&out).Error
	if err != nil {
		return RoutineItem{}, mapDBError(err)
	}
	return out, nil
}

// List returns cursor-paginated routine_items ordered by (routine_id, item_key).
// Supported Filter keys: routine_id, item_key.
func (r *RoutineItemRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RoutineItem], error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return ports.Page[RoutineItem]{}, err
	}

	q := r.store.dbFromContext(ctx).Model(&RoutineItem{}).Where("account_id = ?", acct)
	if opts.Cursor != "" {
		decoded, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[RoutineItem]{}, decErr
		}
		afterRoutineID, afterItemKey, ok := ParseRoutineItemID(decoded)
		if !ok {
			return ports.Page[RoutineItem]{}, fmt.Errorf("%w: malformed cursor", ports.ErrInvalidInput)
		}
		q = q.Where("(routine_id > ? OR (routine_id = ? AND item_key > ?))", afterRoutineID, afterRoutineID, afterItemKey)
	}

	for k, v := range opts.Filter {
		switch k {
		case "routine_id":
			q = q.Where("routine_id = ?", v)
		case "item_key":
			q = q.Where("item_key = ?", v)
		default:
			return ports.Page[RoutineItem]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
		}
	}

	limit := opts.NormalizeLimit()
	var rows []RoutineItem
	if err := q.Order("routine_id ASC, item_key ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[RoutineItem]{}, mapDBError(err)
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[limit-1].CompositeID())
	}
	return ports.Page[RoutineItem]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a routine_items row scoped to the caller's account.
func (r *RoutineItemRepo) Put(ctx context.Context, item RoutineItem) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.RoutineID) == "" || item.ItemKey == "" {
		return fmt.Errorf("%w: routine_id and item_key are required", ports.ErrInvalidInput)
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		return err
	}
	item.AccountID = acct
	item.SeenAt = normalizeTimeUTC(item.SeenAt, true)

	tx := r.store.dbFromContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "routine_id"}, {Name: "item_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"seen_at"}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "routine_items.account_id = excluded.account_id"},
			},
		},
	}).Create(&item)
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// MarkSeen records (routineID, itemKey) as seen at seenAt for the caller's account.
func (r *RoutineItemRepo) MarkSeen(ctx context.Context, routineID, itemKey string, seenAt time.Time) error {
	return r.Put(ctx, RoutineItem{
		RoutineID: routineID,
		ItemKey:   itemKey,
		SeenAt:    seenAt,
	})
}

// HasSeen reports whether (routineID, itemKey) has been seen within the caller's account.
func (r *RoutineItemRepo) HasSeen(ctx context.Context, routineID, itemKey string) (bool, error) {
	_, err := r.GetItem(ctx, routineID, itemKey)
	if errors.Is(err, ports.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// PruneBefore deletes routine_items older than cutoff for the caller's account
// (used for the 30-day remember_items retention window).
func (r *RoutineItemRepo) PruneBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return 0, err
	}
	tx := r.store.dbFromContext(ctx).
		Where("account_id = ? AND seen_at < ?", acct, cutoff.UTC()).
		Delete(&RoutineItem{})
	if tx.Error != nil {
		return 0, mapDBError(tx.Error)
	}
	return tx.RowsAffected, nil
}

// Delete removes a routine_items row by composite ID "<routine_id>:<item_key>".
func (r *RoutineItemRepo) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	routineID, itemKey, ok := ParseRoutineItemID(id)
	if !ok {
		return ports.ErrNotFound
	}
	return r.deleteScoped(ctx, acct, routineID, itemKey)
}

// DeleteItem removes a routine_items row by (routineID, itemKey).
func (r *RoutineItemRepo) DeleteItem(ctx context.Context, routineID, itemKey string) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if routineID == "" || itemKey == "" {
		return ports.ErrNotFound
	}
	return r.deleteScoped(ctx, acct, routineID, itemKey)
}

func (r *RoutineItemRepo) deleteScoped(ctx context.Context, acct, routineID, itemKey string) error {
	tx := r.store.dbFromContext(ctx).
		Where("routine_id = ? AND item_key = ? AND account_id = ?", routineID, itemKey, acct).
		Delete(&RoutineItem{})
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- WebhookEndpointRepo ---

// WebhookEndpointRepo implements ports.WebhookEndpointRepo[WebhookEndpoint]
// over the cloud Postgres webhook_endpoints table.
type WebhookEndpointRepo struct {
	store *Store
}

// Get retrieves a webhook endpoint by id scoped to the caller's account.
func (r *WebhookEndpointRepo) Get(ctx context.Context, id string) (WebhookEndpoint, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return WebhookEndpoint{}, err
	}
	if id == "" {
		return WebhookEndpoint{}, ports.ErrNotFound
	}
	var out WebhookEndpoint
	err = r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		First(&out).Error
	if err != nil {
		return WebhookEndpoint{}, mapDBError(err)
	}
	return out, nil
}

// GetByRoutine retrieves the webhook endpoint for routineID scoped to the
// caller's account.
func (r *WebhookEndpointRepo) GetByRoutine(ctx context.Context, routineID string) (WebhookEndpoint, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return WebhookEndpoint{}, err
	}
	if routineID == "" {
		return WebhookEndpoint{}, ports.ErrNotFound
	}
	var out WebhookEndpoint
	err = r.store.dbFromContext(ctx).
		Where("routine_id = ? AND account_id = ?", routineID, acct).
		Order("id ASC").
		First(&out).Error
	if err != nil {
		return WebhookEndpoint{}, mapDBError(err)
	}
	return out, nil
}

// List returns cursor-paginated webhook endpoints for the caller's account.
// Supported Filter keys: routine_id.
func (r *WebhookEndpointRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[WebhookEndpoint], error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return ports.Page[WebhookEndpoint]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[WebhookEndpoint]{}, err
	}

	q := r.store.dbFromContext(ctx).Model(&WebhookEndpoint{}).Where("account_id = ?", acct)
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	for k, v := range opts.Filter {
		switch k {
		case "routine_id":
			q = q.Where("routine_id = ?", v)
		default:
			return ports.Page[WebhookEndpoint]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
		}
	}

	limit := opts.NormalizeLimit()
	var rows []WebhookEndpoint
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[WebhookEndpoint]{}, mapDBError(err)
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[WebhookEndpoint]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or replaces a webhook endpoint scoped to the caller's account.
func (r *WebhookEndpointRepo) Put(ctx context.Context, item WebhookEndpoint) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.RoutineID) == "" || strings.TrimSpace(item.SecretHash) == "" {
		return fmt.Errorf("%w: webhook endpoint id, routine_id, and secret_hash are required", ports.ErrInvalidInput)
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		return err
	}
	item.AccountID = acct
	item.CreatedAt = normalizeTimeUTC(item.CreatedAt, true)

	tx := r.store.dbFromContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"routine_id", "secret_hash"}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "webhook_endpoints.account_id = excluded.account_id"},
			},
		},
	}).Create(&item)
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// Delete removes a webhook endpoint owned by the caller's account.
func (r *WebhookEndpointRepo) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return ports.ErrNotFound
	}
	tx := r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		Delete(&WebhookEndpoint{})
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- InboundEmailRepo ---

// InboundEmailRepo implements ports.InboundEmailRepo[InboundEmail] over the
// cloud Postgres inbound_emails table.
type InboundEmailRepo struct {
	store *Store
}

// Get retrieves an inbound email record by id scoped to the caller's account.
func (r *InboundEmailRepo) Get(ctx context.Context, id string) (InboundEmail, error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return InboundEmail{}, err
	}
	if id == "" {
		return InboundEmail{}, ports.ErrNotFound
	}
	var out InboundEmail
	err = r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		First(&out).Error
	if err != nil {
		return InboundEmail{}, mapDBError(err)
	}
	return out, nil
}

// List returns cursor-paginated inbound email records for the caller's account.
// Supported Filter keys: bot_id, from_addr, blob_sha.
func (r *InboundEmailRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[InboundEmail], error) {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return ports.Page[InboundEmail]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[InboundEmail]{}, err
	}

	q := r.store.dbFromContext(ctx).Model(&InboundEmail{}).Where("account_id = ?", acct)
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	for k, v := range opts.Filter {
		switch k {
		case "bot_id":
			q = q.Where("bot_id = ?", v)
		case "from_addr":
			q = q.Where("from_addr = ?", v)
		case "blob_sha":
			q = q.Where("blob_sha = ?", v)
		default:
			return ports.Page[InboundEmail]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
		}
	}

	limit := opts.NormalizeLimit()
	var rows []InboundEmail
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[InboundEmail]{}, mapDBError(err)
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[InboundEmail]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or replaces an inbound email record scoped to the caller's account.
func (r *InboundEmailRepo) Put(ctx context.Context, item InboundEmail) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" ||
		strings.TrimSpace(item.BotID) == "" ||
		strings.TrimSpace(item.FromAddr) == "" ||
		strings.TrimSpace(item.BlobSHA) == "" {
		return fmt.Errorf("%w: inbound email id, bot_id, from_addr, and blob_sha are required", ports.ErrInvalidInput)
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		return err
	}
	item.AccountID = acct
	item.ReceivedAt = normalizeTimeUTC(item.ReceivedAt, true)

	tx := r.store.dbFromContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"bot_id", "from_addr", "subject", "blob_sha", "received_at"}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "inbound_emails.account_id = excluded.account_id"},
			},
		},
	}).Create(&item)
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// Delete removes an inbound email record owned by the caller's account.
func (r *InboundEmailRepo) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireContextAccount(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return ports.ErrNotFound
	}
	tx := r.store.dbFromContext(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		Delete(&InboundEmail{})
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}
	if tx.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}
