// Package modelprofiles implements the dual-dialect (PostgreSQL 17 + pure-Go
// SQLite) GORM repositories for CR-010 (CAP-MDL-SCHEMA): model_profiles,
// account_model_policies, and model_selection_receipts.
package modelprofiles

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

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL 17 stdlib driver.
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// LogEvent is the structured log event name for CAP-MDL-SCHEMA operations.
	LogEvent = "db.cap_mdl_schema"

	serviceName = "modelprofiles-store"

	// Repo registry names registered by WireCloud on cloudapp.App.Repos.
	RepoNameModelProfiles        = "model_profiles"
	RepoNameAccountModelPolicies = "account_model_policies"
	RepoNameSelectionReceipts    = "model_selection_receipts"

	ulidCharLen = 26
)

// Option configures Store construction.
type Option func(*storeConfig)

type storeConfig struct {
	logger *slog.Logger
	clock  ports.Clock
}

// WithLogger attaches a structured logger to the store.
func WithLogger(l *slog.Logger) Option {
	return func(c *storeConfig) {
		if l != nil {
			c.logger = l
		}
	}
}

// WithClock overrides the store's UTC wall clock.
func WithClock(clk ports.Clock) Option {
	return func(c *storeConfig) {
		if clk != nil {
			c.clock = clk
		}
	}
}

// Store coordinates transactions and exposes the CR-010 model selection
// repositories across PostgreSQL 17 (0016_model_profiles_and_selection_policy.sql)
// and SQLite (bot/0006_local_model_profiles.sql).
type Store struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	ownConn bool
	dialect Dialect
	logger  *slog.Logger
	clock   ports.Clock

	profiles *ModelProfileRepo
	policies *AccountModelPolicyRepo
	receipts *SelectionReceiptRepo
}

var _ ports.Tx = (*Store)(nil)

type txCtxKey struct {
	store *Store
}

// Open opens a PostgreSQL 17 or pure-Go SQLite database and builds a Store.
func Open(ctx context.Context, dialect Dialect, dsn string, opts ...Option) (*Store, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("%w: database dsn is required", ports.ErrInvalidInput)
	}
	var driverName string
	switch dialect {
	case DialectPostgres:
		driverName = "pgx"
	case DialectSQLite:
		driverName = sqliteDriverName
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	sqlDB, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("modelprofiles: open %s: %s", dialect, classifyOpenError(err))
	}
	if dialect == DialectSQLite {
		sqlDB.SetMaxOpenConns(1)
		for _, pragma := range []string{"PRAGMA foreign_keys = ON", "PRAGMA busy_timeout = 5000"} {
			if _, err := sqlDB.ExecContext(ctx, pragma); err != nil {
				_ = sqlDB.Close()
				return nil, fmt.Errorf("modelprofiles: configure sqlite: %s", classifyOpenError(err))
			}
		}
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("modelprofiles: ping %s: %s", dialect, classifyOpenError(err))
	}

	store, err := New(sqlDB, dialect, opts...)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	store.ownConn = true
	return store, nil
}

// New constructs a Store around a caller-managed *sql.DB. Close on the
// resulting Store does not close sqlDB.
func New(sqlDB *sql.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", ports.ErrInvalidInput)
	}
	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{Conn: sqlDB})
	case DialectSQLite:
		dialector = sqliteDialector{Conn: sqlDB}
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:         gormlogger.Default.LogMode(gormlogger.Silent),
		TranslateError: true,
		NowFunc:        func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("modelprofiles: open gorm (%s): %s", dialect, classifyOpenError(err))
	}
	return NewFromGORM(db, dialect, opts...)
}

// NewFromGORM constructs a Store from an existing *gorm.DB.
func NewFromGORM(db *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *gorm.DB", ports.ErrInvalidInput)
	}
	switch dialect {
	case DialectPostgres, DialectSQLite:
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	cfg := storeConfig{
		clock: ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	sqlDB, _ := db.DB()
	s := &Store{
		db:      db,
		sqlDB:   sqlDB,
		dialect: dialect,
		logger:  cfg.logger,
		clock:   cfg.clock,
	}
	s.profiles = &ModelProfileRepo{store: s}
	s.policies = &AccountModelPolicyRepo{store: s}
	s.receipts = &SelectionReceiptRepo{store: s}
	return s, nil
}

// Close closes the underlying database pool if owned by Store.
func (s *Store) Close() error {
	if s == nil || !s.ownConn || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// Dialect returns the active SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// Profiles returns the tenant-scoped model profile repository.
func (s *Store) Profiles() *ModelProfileRepo { return s.profiles }

// Policies returns the tenant-scoped account model policy repository.
func (s *Store) Policies() *AccountModelPolicyRepo { return s.policies }

// Receipts returns the tenant-scoped non-content selection receipt repository.
func (s *Store) Receipts() *SelectionReceiptRepo { return s.receipts }

// InTx executes fn inside a SQL transaction (or nested savepoint when already
// inside an active transaction for this Store). Errors and panics roll back.
func (s *Store) InTx(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return fmt.Errorf("%w: nil transaction callback", ports.ErrInvalidInput)
	}
	parent := s.dbFor(ctx)
	return parent.Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, txCtxKey{store: s}, tx)
		return fn(txCtx)
	})
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if ctx != nil {
		if tx, ok := ctx.Value(txCtxKey{store: s}).(*gorm.DB); ok && tx != nil {
			return tx.WithContext(ctx)
		}
		return s.db.WithContext(ctx)
	}
	return s.db
}

func (s *Store) now() time.Time {
	return normalizeTime(s.clock.Now())
}

// logEvent emits structured slog telemetry under db.cap_mdl_schema with only
// non-content metadata (never profile instructions, descriptions, or rationales).
func (s *Store) logEvent(ctx context.Context, accountID, outcome string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("service", serviceName),
		slog.String("account_id", accountID),
		slog.String("outcome", outcome),
		slog.String("dialect", string(s.dialect)),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

// WireCloud registers the Postgres-backed CR-010 repositories onto
// hugo-cloud's App container when Postgres is configured for the active role.
func WireCloud(a *cloudapp.App) {
	if a == nil || !a.Config.Role.UsesPostgres() || strings.TrimSpace(a.Config.DatabaseURL) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	store, err := Open(ctx, DialectPostgres, a.Config.DatabaseURL, WithLogger(a.Logger), WithClock(a.Clock))
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(
				LogEvent,
				slog.String("service", serviceName),
				slog.String("account_id", ""),
				slog.String("outcome", "open_failed"),
				slog.String("dialect", string(DialectPostgres)),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		a.AddReadinessCheck("store_modelprofiles", func(context.Context) error {
			return err
		})
		return
	}

	a.AddCloser(func(context.Context) error { return store.Close() })
	if a.Tx == nil {
		a.Tx = store
	}
	if a.Repos != nil {
		a.Repos.Register(RepoNameModelProfiles, store.Profiles())
		a.Repos.Register(RepoNameAccountModelPolicies, store.Policies())
		a.Repos.Register(RepoNameSelectionReceipts, store.Receipts())
	}
}

var (
	botStoreMu       sync.RWMutex
	botStoreRegistry = map[*botapp.App]*Store{}
)

// WireBot binds a SQLite-backed Store onto hugod's local bot SQLite database.
func WireBot(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	store, err := New(a.Store.DB(), DialectSQLite, WithLogger(a.Logger), WithClock(a.Clock))
	if err != nil {
		return err
	}
	botStoreMu.Lock()
	botStoreRegistry[a] = store
	botStoreMu.Unlock()

	a.AddCloseHook(func(context.Context) error {
		botStoreMu.Lock()
		delete(botStoreRegistry, a)
		botStoreMu.Unlock()
		return nil
	})
	return nil
}

// LookupBotStore returns the Store registered for a running hugod App via WireBot.
func LookupBotStore(a *botapp.App) (*Store, bool) {
	if a == nil {
		return nil, false
	}
	botStoreMu.RLock()
	s, ok := botStoreRegistry[a]
	botStoreMu.RUnlock()
	return s, ok
}

// --- Shared Validation, Cursor, and Error Classification Helpers ---

func requireAccountID(ctx context.Context) (string, error) {
	return ports.RequireAccount(ctx)
}

func validateChar26(field, value string, required bool) error {
	if value == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ports.ErrInvalidInput, field)
		}
		return nil
	}
	if strings.TrimSpace(value) != value || len(value) > ulidCharLen {
		return fmt.Errorf("%w: %s must be at most %d chars without surrounding whitespace", ports.ErrInvalidInput, field, ulidCharLen)
	}
	return nil
}

func encodeCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("%w: invalid pagination cursor", ports.ErrInvalidInput)
	}
	return string(raw), nil
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, modelselect.ErrProfileInUse) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("%w: duplicate key", ports.ErrConflict)
	}
	if errors.Is(err, gorm.ErrForeignKeyViolated) {
		return fmt.Errorf("%w: foreign key violation", ports.ErrInvalidInput)
	}
	if errors.Is(err, gorm.ErrCheckConstraintViolated) {
		return fmt.Errorf("%w: check constraint violation", ports.ErrInvalidInput)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return fmt.Errorf("%w: duplicate key", ports.ErrConflict)
		case "23503":
			return fmt.Errorf("%w: foreign key violation", ports.ErrInvalidInput)
		case "23514", "22001", "22P02":
			return fmt.Errorf("%w: constraint violation", ports.ErrInvalidInput)
		}
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		switch coded.Code() {
		case sqliteErrPrimaryKey, sqliteErrUnique:
			return fmt.Errorf("%w: duplicate key", ports.ErrConflict)
		case sqliteErrForeignKey:
			return fmt.Errorf("%w: foreign key violation", ports.ErrInvalidInput)
		case sqliteErrCheck:
			return fmt.Errorf("%w: check constraint violation", ports.ErrInvalidInput)
		}
	}
	return err
}

// --- ModelProfileRepo ---

// ModelProfileRepo implements modelselect.ModelProfileRepo over model_profiles.
type ModelProfileRepo struct {
	store *Store
}

var _ modelselect.ModelProfileRepo = (*ModelProfileRepo)(nil)

// Get returns the active (non-deleted) model profile with id inside the caller's tenant.
func (r *ModelProfileRepo) Get(ctx context.Context, id string) (modelselect.ModelProfile, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return modelselect.ModelProfile{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return modelselect.ModelProfile{}, ports.ErrNotFound
	}
	var row ModelProfileRow
	err = r.store.dbFor(ctx).
		Where("id = ? AND account_id = ? AND deleted_at IS NULL", id, acct).
		First(&row).Error
	if err != nil {
		return modelselect.ModelProfile{}, mapDBError(err)
	}
	return row.toPort(), nil
}

// GetBySlug resolves an active model profile by its natural uniqueness key.
func (r *ModelProfileRepo) GetBySlug(ctx context.Context, scope modelselect.ProfileScope, botID, ownerUserID, slug string) (modelselect.ModelProfile, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return modelselect.ModelProfile{}, err
	}
	if !scope.Valid() || strings.TrimSpace(slug) == "" {
		return modelselect.ModelProfile{}, fmt.Errorf("%w: valid scope and non-empty slug are required", ports.ErrInvalidInput)
	}
	q := r.store.dbFor(ctx).
		Where("account_id = ? AND scope = ? AND slug = ? AND deleted_at IS NULL", acct, string(scope), strings.TrimSpace(slug))
	switch scope {
	case modelselect.ProfileScopeAccount:
		q = q.Where("bot_id IS NULL")
	case modelselect.ProfileScopeBot:
		normBot := strings.TrimSpace(botID)
		if normBot == "" {
			return modelselect.ModelProfile{}, ports.ErrNotFound
		}
		q = q.Where("bot_id = ?", normBot)
	case modelselect.ProfileScopeUser:
		normOwner := strings.TrimSpace(ownerUserID)
		if normOwner == "" {
			return modelselect.ModelProfile{}, ports.ErrNotFound
		}
		q = q.Where("bot_id IS NULL AND owner_user_id = ?", normOwner)
	}
	var row ModelProfileRow
	if err := q.First(&row).Error; err != nil {
		return modelselect.ModelProfile{}, mapDBError(err)
	}
	return row.toPort(), nil
}

// List returns cursor-paginated active model profiles inside the caller's tenant.
func (r *ModelProfileRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[modelselect.ModelProfile], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[modelselect.ModelProfile]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[modelselect.ModelProfile]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Where("account_id = ? AND deleted_at IS NULL", acct)
	for k, v := range opts.Filter {
		switch k {
		case "scope":
			q = q.Where("scope = ?", v)
		case "bot_id":
			if v == "" {
				q = q.Where("bot_id IS NULL")
			} else {
				q = q.Where("bot_id = ?", v)
			}
		case "owner_user_id":
			q = q.Where("owner_user_id = ?", v)
		case "slug":
			q = q.Where("slug = ?", v)
		case "name":
			q = q.Where("name = ?", v)
		case "is_default":
			b, parseErr := strconv.ParseBool(v)
			if parseErr != nil {
				return ports.Page[modelselect.ModelProfile]{}, nil
			}
			q = q.Where("is_default = ?", b)
		case "locked_by_org":
			b, parseErr := strconv.ParseBool(v)
			if parseErr != nil {
				return ports.Page[modelselect.ModelProfile]{}, nil
			}
			q = q.Where("locked_by_org = ?", b)
		default:
			return ports.Page[modelselect.ModelProfile]{}, nil
		}
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}

	var rows []ModelProfileRow
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[modelselect.ModelProfile]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	items := make([]modelselect.ModelProfile, len(rows))
	for i := range rows {
		items[i] = rows[i].toPort()
	}
	return ports.Page[modelselect.ModelProfile]{Items: items, NextCursor: nextCursor}, nil
}

// ListVisible returns all active profiles visible to actorUserID for botID:
// account-wide profiles, bot-scoped profiles for botID, and user-scoped profiles
// owned by actorUserID, sorted deterministically by ID ASC.
func (r *ModelProfileRepo) ListVisible(ctx context.Context, actorUserID, botID string) ([]modelselect.ModelProfile, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	actor := strings.TrimSpace(actorUserID)
	bot := strings.TrimSpace(botID)

	clauses := []string{"scope = 'account'"}
	args := []any{}
	if bot != "" {
		clauses = append(clauses, "(scope = 'bot' AND bot_id = ?)")
		args = append(args, bot)
	}
	if actor != "" {
		clauses = append(clauses, "(scope = 'user' AND owner_user_id = ?)")
		args = append(args, actor)
	}

	var rows []ModelProfileRow
	err = r.store.dbFor(ctx).
		Where("account_id = ? AND deleted_at IS NULL", acct).
		Where("("+strings.Join(clauses, " OR ")+")", args...).
		Order("id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]modelselect.ModelProfile, len(rows))
	for i := range rows {
		out[i] = rows[i].toPort()
	}
	return out, nil
}

func normalizeAndValidateProfile(item modelselect.ModelProfile, acct string, now time.Time) (modelselect.ModelProfile, error) {
	item.AccountID = acct
	item.ID = strings.TrimSpace(item.ID)
	item.OwnerUserID = strings.TrimSpace(item.OwnerUserID)
	item.BotID = strings.TrimSpace(item.BotID)
	item.Slug = strings.TrimSpace(item.Slug)
	item.Name = strings.TrimSpace(item.Name)
	item.FallbackModelRef = strings.TrimSpace(item.FallbackModelRef)

	if err := modelselect.ValidateModelProfile(item); err != nil {
		return modelselect.ModelProfile{}, err
	}
	if err := validateChar26("id", item.ID, true); err != nil {
		return modelselect.ModelProfile{}, err
	}
	if err := validateChar26("owner_user_id", item.OwnerUserID, true); err != nil {
		return modelselect.ModelProfile{}, err
	}
	if err := validateChar26("bot_id", item.BotID, false); err != nil {
		return modelselect.ModelProfile{}, err
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	} else {
		item.CreatedAt = normalizeTime(item.CreatedAt)
	}
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = now
	} else {
		item.UpdatedAt = normalizeTime(item.UpdatedAt)
	}
	item.DeletedAt = normalizeTimePtr(item.DeletedAt)
	return item, nil
}

func profileUpdateFields(row ModelProfileRow) map[string]any {
	return map[string]any{
		"scope":                    row.Scope,
		"owner_user_id":            row.OwnerUserID,
		"bot_id":                   row.BotID,
		"name":                     row.Name,
		"slug":                     row.Slug,
		"description":              row.Description,
		"instructions":             row.Instructions,
		"fallback_model_ref":       row.FallbackModelRef,
		"default_reasoning_effort": row.DefaultReasoningEffort,
		"is_default":               row.IsDefault,
		"locked_by_org":            row.LockedByOrg,
		"version":                  row.Version,
		"created_at":               row.CreatedAt,
		"updated_at":               row.UpdatedAt,
		"deleted_at":               row.DeletedAt,
	}
}

// Put creates or updates a model profile inside the caller's tenant.
func (r *ModelProfileRepo) Put(ctx context.Context, item modelselect.ModelProfile) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	now := r.store.now()
	norm, err := normalizeAndValidateProfile(item, acct, now)
	if err != nil {
		return err
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if norm.DeletedAt != nil {
			locked, lockErr := r.store.policies.isProfileLockedTx(tx, acct, norm.ID)
			if lockErr != nil {
				return lockErr
			}
			if locked {
				return modelselect.ErrProfileInUse
			}
		}

		var existing ModelProfileRow
		findErr := tx.Where("id = ?", norm.ID).First(&existing).Error
		switch {
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			if norm.Version <= 0 {
				norm.Version = 1
			}
			row := modelProfileRowFromPort(norm)
			return mapDBError(tx.Create(&row).Error)
		case findErr != nil:
			return mapDBError(findErr)
		}

		if existing.AccountID != acct {
			return fmt.Errorf("%w: model profile owned by another tenant", ports.ErrConflict)
		}
		if existing.DeletedAt == nil {
			if norm.Version > 0 && norm.Version < existing.Version {
				return fmt.Errorf("%w: model profile version regressed", ports.ErrConflict)
			}
			if norm.Version == 0 {
				norm.Version = existing.Version
			}
			if item.CreatedAt.IsZero() {
				norm.CreatedAt = existing.CreatedAt
			}
		} else if norm.Version <= 0 {
			norm.Version = 1
		}

		row := modelProfileRowFromPort(norm)
		res := tx.Model(&ModelProfileRow{}).
			Where("id = ? AND account_id = ?", norm.ID, acct).
			Updates(profileUpdateFields(row))
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	if err != nil {
		r.store.logEvent(ctx, acct, "profile_put_error")
		return err
	}
	r.store.logEvent(ctx, acct, "profile_put_ok")
	return nil
}

// PutIfVersion performs optimistic-concurrency create (baseVersion == 0) or
// update (baseVersion > 0), atomically bumping version to baseVersion + 1.
func (r *ModelProfileRepo) PutIfVersion(ctx context.Context, item modelselect.ModelProfile, baseVersion int64) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: baseVersion must be >= 0", ports.ErrInvalidInput)
	}
	now := r.store.now()
	norm, err := normalizeAndValidateProfile(item, acct, now)
	if err != nil {
		return err
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if norm.DeletedAt != nil {
			locked, lockErr := r.store.policies.isProfileLockedTx(tx, acct, norm.ID)
			if lockErr != nil {
				return lockErr
			}
			if locked {
				return modelselect.ErrProfileInUse
			}
		}

		if baseVersion == 0 {
			var existing ModelProfileRow
			findErr := tx.Where("id = ?", norm.ID).First(&existing).Error
			switch {
			case errors.Is(findErr, gorm.ErrRecordNotFound):
				norm.Version = 1
				row := modelProfileRowFromPort(norm)
				return mapDBError(tx.Create(&row).Error)
			case findErr != nil:
				return mapDBError(findErr)
			}
			if existing.AccountID != acct || existing.DeletedAt == nil {
				return fmt.Errorf("%w: model profile already exists", ports.ErrConflict)
			}
			// Revive a soft-deleted row in the same tenant at version 1.
			norm.Version = 1
			row := modelProfileRowFromPort(norm)
			res := tx.Model(&ModelProfileRow{}).
				Where("id = ? AND account_id = ? AND deleted_at IS NOT NULL", norm.ID, acct).
				Updates(profileUpdateFields(row))
			if res.Error != nil {
				return mapDBError(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
			return nil
		}

		var existing ModelProfileRow
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND account_id = ? AND deleted_at IS NULL", norm.ID, acct).
			First(&existing).Error; findErr != nil {
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: model profile not found at expected version", ports.ErrConflict)
			}
			return mapDBError(findErr)
		}
		if existing.Version != baseVersion {
			return fmt.Errorf("%w: model profile version mismatch", ports.ErrConflict)
		}
		if item.CreatedAt.IsZero() {
			norm.CreatedAt = existing.CreatedAt
		}
		norm.Version = baseVersion + 1
		norm.UpdatedAt = now
		row := modelProfileRowFromPort(norm)
		res := tx.Model(&ModelProfileRow{}).
			Where("id = ? AND account_id = ? AND version = ? AND deleted_at IS NULL", norm.ID, acct, baseVersion).
			Updates(profileUpdateFields(row))
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: model profile concurrent modification", ports.ErrConflict)
		}
		return nil
	})
	if err != nil {
		r.store.logEvent(ctx, acct, "profile_put_if_version_error")
		return err
	}
	r.store.logEvent(ctx, acct, "profile_put_if_version_ok")
	return nil
}

// Delete soft-deletes a model profile inside the caller's tenant. Deleting a
// profile currently referenced by any account_model_policies.locked_profile_id
// is rejected with modelselect.ErrProfileInUse.
func (r *ModelProfileRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	now := r.store.now()

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existing ModelProfileRow
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND account_id = ? AND deleted_at IS NULL", id, acct).
			First(&existing).Error; findErr != nil {
			return mapDBError(findErr)
		}
		locked, lockErr := r.store.policies.isProfileLockedTx(tx, acct, id)
		if lockErr != nil {
			return lockErr
		}
		if locked {
			return modelselect.ErrProfileInUse
		}
		res := tx.Model(&ModelProfileRow{}).
			Where("id = ? AND account_id = ? AND deleted_at IS NULL", id, acct).
			Updates(map[string]any{
				"deleted_at": now,
				"updated_at": now,
			})
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
	if err != nil {
		r.store.logEvent(ctx, acct, "profile_delete_error")
		return err
	}
	r.store.logEvent(ctx, acct, "profile_delete_ok")
	return nil
}

// --- AccountModelPolicyRepo ---

// AccountModelPolicyRepo implements modelselect.AccountModelPolicyRepo over
// account_model_policies.
type AccountModelPolicyRepo struct {
	store *Store
}

var _ modelselect.AccountModelPolicyRepo = (*AccountModelPolicyRepo)(nil)

// Get returns the account model policy with id inside the caller's tenant.
func (r *AccountModelPolicyRepo) Get(ctx context.Context, id string) (modelselect.AccountModelPolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return modelselect.AccountModelPolicy{}, ports.ErrNotFound
	}
	var row AccountModelPolicyRow
	err = r.store.dbFor(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		First(&row).Error
	if err != nil {
		return modelselect.AccountModelPolicy{}, mapDBError(err)
	}
	return row.toPort(), nil
}

// List returns cursor-paginated account model policies inside the caller's tenant.
func (r *AccountModelPolicyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[modelselect.AccountModelPolicy], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[modelselect.AccountModelPolicy]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[modelselect.AccountModelPolicy]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Where("account_id = ?", acct)
	for k, v := range opts.Filter {
		switch k {
		case "bot_id":
			if v == "" {
				q = q.Where("bot_id IS NULL")
			} else {
				q = q.Where("bot_id = ?", v)
			}
		case "role_name":
			normRole := strings.ToLower(strings.TrimSpace(v))
			if normRole == "" {
				q = q.Where("role_name IS NULL")
			} else {
				q = q.Where("role_name = ?", normRole)
			}
		case "lock_mode":
			q = q.Where("lock_mode = ?", v)
		case "locked_profile_id":
			if v == "" {
				q = q.Where("locked_profile_id IS NULL")
			} else {
				q = q.Where("locked_profile_id = ?", v)
			}
		default:
			return ports.Page[modelselect.AccountModelPolicy]{}, nil
		}
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}

	var rows []AccountModelPolicyRow
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[modelselect.AccountModelPolicy]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	items := make([]modelselect.AccountModelPolicy, len(rows))
	for i := range rows {
		items[i] = rows[i].toPort()
	}
	return ports.Page[modelselect.AccountModelPolicy]{Items: items, NextCursor: nextCursor}, nil
}

func normalizeAndValidatePolicy(item modelselect.AccountModelPolicy, acct string, now time.Time) (modelselect.AccountModelPolicy, error) {
	item.AccountID = acct
	item.ID = strings.TrimSpace(item.ID)
	item.BotID = strings.TrimSpace(item.BotID)
	item.RoleName = strings.ToLower(strings.TrimSpace(item.RoleName))
	item.LockedProfileID = strings.TrimSpace(item.LockedProfileID)
	item.DefaultCloudModel = strings.TrimSpace(item.DefaultCloudModel)
	item.UpdatedBy = strings.TrimSpace(item.UpdatedBy)

	if err := modelselect.ValidateAccountModelPolicy(item); err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	if err := validateChar26("id", item.ID, true); err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	if err := validateChar26("bot_id", item.BotID, false); err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	if err := validateChar26("locked_profile_id", item.LockedProfileID, false); err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	if err := validateChar26("updated_by", item.UpdatedBy, false); err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = now
	} else {
		item.UpdatedAt = normalizeTime(item.UpdatedAt)
	}
	return item, nil
}

func policyUpdateFields(row AccountModelPolicyRow) map[string]any {
	return map[string]any{
		"bot_id":                    row.BotID,
		"role_name":                 row.RoleName,
		"lock_mode":                 row.LockMode,
		"locked_profile_id":         row.LockedProfileID,
		"default_cloud_model":       row.DefaultCloudModel,
		"allowed_modes":             row.AllowedModes,
		"allow_custom_profile_text": row.AllowCustomProfileText,
		"allow_local_byok":          row.AllowLocalBYOK,
		"allowed_cloud_models":      row.AllowedCloudModels,
		"allowed_local_providers":   row.AllowedLocalProviders,
		"max_reasoning_effort":      row.MaxReasoningEffort,
		"max_cost_tier":             row.MaxCostTier,
		"version":                   row.Version,
		"updated_by":                row.UpdatedBy,
		"updated_at":                row.UpdatedAt,
	}
}

func (r *AccountModelPolicyRepo) ensureLockedProfileInTenantTx(tx *gorm.DB, acct, profileID string) error {
	if profileID == "" {
		return nil
	}
	var prof ModelProfileRow
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
		Where("id = ? AND account_id = ? AND deleted_at IS NULL", profileID, acct).
		First(&prof).Error
	if err != nil {
		return mapDBError(err)
	}
	return nil
}

// Put creates or updates an account model policy inside the caller's tenant.
func (r *AccountModelPolicyRepo) Put(ctx context.Context, item modelselect.AccountModelPolicy) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	now := r.store.now()
	norm, err := normalizeAndValidatePolicy(item, acct, now)
	if err != nil {
		return err
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := r.ensureLockedProfileInTenantTx(tx, acct, norm.LockedProfileID); err != nil {
			return err
		}

		var existing AccountModelPolicyRow
		findErr := tx.Where("id = ?", norm.ID).First(&existing).Error
		switch {
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			if norm.Version <= 0 {
				norm.Version = 1
			}
			row := accountModelPolicyRowFromPort(norm)
			return mapDBError(tx.Create(&row).Error)
		case findErr != nil:
			return mapDBError(findErr)
		}

		if existing.AccountID != acct {
			return fmt.Errorf("%w: account model policy owned by another tenant", ports.ErrConflict)
		}
		if norm.Version > 0 && norm.Version < existing.Version {
			return fmt.Errorf("%w: account model policy version regressed", ports.ErrConflict)
		}
		if norm.Version == 0 {
			norm.Version = existing.Version
		}

		row := accountModelPolicyRowFromPort(norm)
		res := tx.Model(&AccountModelPolicyRow{}).
			Where("id = ? AND account_id = ?", norm.ID, acct).
			Updates(policyUpdateFields(row))
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	if err != nil {
		r.store.logEvent(ctx, acct, "policy_put_error")
		return err
	}
	r.store.logEvent(ctx, acct, "policy_put_ok")
	return nil
}

// PutIfVersion performs optimistic-concurrency create (baseVersion == 0) or
// update (baseVersion > 0), atomically bumping version to baseVersion + 1.
func (r *AccountModelPolicyRepo) PutIfVersion(ctx context.Context, item modelselect.AccountModelPolicy, baseVersion int64) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: baseVersion must be >= 0", ports.ErrInvalidInput)
	}
	now := r.store.now()
	norm, err := normalizeAndValidatePolicy(item, acct, now)
	if err != nil {
		return err
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := r.ensureLockedProfileInTenantTx(tx, acct, norm.LockedProfileID); err != nil {
			return err
		}

		if baseVersion == 0 {
			norm.Version = 1
			row := accountModelPolicyRowFromPort(norm)
			return mapDBError(tx.Create(&row).Error)
		}

		norm.Version = baseVersion + 1
		norm.UpdatedAt = now
		row := accountModelPolicyRowFromPort(norm)
		res := tx.Model(&AccountModelPolicyRow{}).
			Where("id = ? AND account_id = ? AND version = ?", norm.ID, acct, baseVersion).
			Updates(policyUpdateFields(row))
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: account model policy version mismatch", ports.ErrConflict)
		}
		return nil
	})
	if err != nil {
		r.store.logEvent(ctx, acct, "policy_put_if_version_error")
		return err
	}
	r.store.logEvent(ctx, acct, "policy_put_if_version_ok")
	return nil
}

// Delete removes an account model policy inside the caller's tenant.
func (r *AccountModelPolicyRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		Delete(&AccountModelPolicyRow{})
	if res.Error != nil {
		r.store.logEvent(ctx, acct, "policy_delete_error")
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "policy_delete_ok")
	return nil
}

// GetAccountDefault returns the account-wide policy row (bot_id IS NULL, role_name IS NULL).
func (r *AccountModelPolicyRepo) GetAccountDefault(ctx context.Context) (modelselect.AccountModelPolicy, error) {
	return r.GetByScope(ctx, "", "")
}

// GetByScope returns the exact policy row matching (account_id, botID, roleName).
func (r *AccountModelPolicyRepo) GetByScope(ctx context.Context, botID, roleName string) (modelselect.AccountModelPolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return modelselect.AccountModelPolicy{}, err
	}
	normBot := strings.TrimSpace(botID)
	normRole := strings.ToLower(strings.TrimSpace(roleName))

	q := r.store.dbFor(ctx).Where("account_id = ?", acct)
	if normBot == "" {
		q = q.Where("bot_id IS NULL")
	} else {
		q = q.Where("bot_id = ?", normBot)
	}
	if normRole == "" {
		q = q.Where("role_name IS NULL")
	} else {
		q = q.Where("role_name = ?", normRole)
	}

	var row AccountModelPolicyRow
	if err := q.First(&row).Error; err != nil {
		return modelselect.AccountModelPolicy{}, mapDBError(err)
	}
	return row.toPort(), nil
}

// ResolveEffectivePolicy computes the monotonically restrictive intersection of
// matching policy layers (account default -> role -> bot -> bot+role) via
// modelselect.IntersectPolicies (D-067).
func (r *AccountModelPolicyRepo) ResolveEffectivePolicy(ctx context.Context, botID, roleName string) (modelselect.EffectiveModelPolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return modelselect.EffectiveModelPolicy{}, err
	}
	normBot := strings.TrimSpace(botID)
	normRole := strings.ToLower(strings.TrimSpace(roleName))

	clauses := []string{"(bot_id IS NULL AND role_name IS NULL)"}
	args := []any{}
	if normRole != "" {
		clauses = append(clauses, "(bot_id IS NULL AND role_name = ?)")
		args = append(args, normRole)
	}
	if normBot != "" {
		clauses = append(clauses, "(bot_id = ? AND role_name IS NULL)")
		args = append(args, normBot)
	}
	if normBot != "" && normRole != "" {
		clauses = append(clauses, "(bot_id = ? AND role_name = ?)")
		args = append(args, normBot, normRole)
	}

	var rows []AccountModelPolicyRow
	if err := r.store.dbFor(ctx).
		Where("account_id = ?", acct).
		Where("("+strings.Join(clauses, " OR ")+")", args...).
		Find(&rows).Error; err != nil {
		return modelselect.EffectiveModelPolicy{}, mapDBError(err)
	}

	var acctDef, roleOnly, botOnly, botRole *modelselect.AccountModelPolicy
	for i := range rows {
		p := rows[i].toPort()
		switch {
		case p.BotID == "" && p.RoleName == "":
			acctDef = &p
		case p.BotID == "" && p.RoleName == normRole:
			roleOnly = &p
		case p.BotID == normBot && p.RoleName == "":
			botOnly = &p
		case p.BotID == normBot && p.RoleName == normRole:
			botRole = &p
		}
	}

	layers := make([]modelselect.AccountModelPolicy, 0, 4)
	for _, layer := range []*modelselect.AccountModelPolicy{acctDef, roleOnly, botOnly, botRole} {
		if layer != nil {
			layers = append(layers, *layer)
		}
	}
	return modelselect.IntersectPolicies(acct, normBot, normRole, layers...), nil
}

// IsProfileLocked reports whether any policy row in the caller's tenant
// references profileID via locked_profile_id.
func (r *AccountModelPolicyRepo) IsProfileLocked(ctx context.Context, profileID string) (bool, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return false, err
	}
	return r.isProfileLockedTx(r.store.dbFor(ctx), acct, profileID)
}

func (r *AccountModelPolicyRepo) isProfileLockedTx(tx *gorm.DB, acct, profileID string) (bool, error) {
	target := strings.TrimSpace(profileID)
	if target == "" {
		return false, nil
	}
	var count int64
	if err := tx.Model(&AccountModelPolicyRow{}).
		Where("account_id = ? AND locked_profile_id = ?", acct, target).
		Count(&count).Error; err != nil {
		return false, mapDBError(err)
	}
	return count > 0, nil
}

// --- SelectionReceiptRepo ---

// SelectionReceiptRepo implements modelselect.SelectionReceiptRepo over
// model_selection_receipts.
type SelectionReceiptRepo struct {
	store *Store
}

var _ modelselect.SelectionReceiptRepo = (*SelectionReceiptRepo)(nil)

// Put records a non-content selection receipt. Duplicate selection_id returns
// ports.ErrConflict.
func (r *SelectionReceiptRepo) Put(ctx context.Context, receipt modelselect.SelectionReceipt) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	receipt.AccountID = acct
	receipt.SelectionID = strings.TrimSpace(receipt.SelectionID)
	receipt.BotID = strings.TrimSpace(receipt.BotID)
	receipt.ConversationID = strings.TrimSpace(receipt.ConversationID)
	receipt.RunID = strings.TrimSpace(receipt.RunID)
	receipt.ActorUserID = strings.TrimSpace(receipt.ActorUserID)
	receipt.ProfileID = strings.TrimSpace(receipt.ProfileID)
	receipt.ResolvedTarget = strings.TrimSpace(receipt.ResolvedTarget)

	if err := modelselect.ValidateSelectionReceipt(receipt); err != nil {
		return err
	}
	if err := validateChar26("selection_id", receipt.SelectionID, true); err != nil {
		return err
	}
	if err := validateChar26("bot_id", receipt.BotID, true); err != nil {
		return err
	}
	if err := validateChar26("conversation_id", receipt.ConversationID, true); err != nil {
		return err
	}
	if err := validateChar26("run_id", receipt.RunID, false); err != nil {
		return err
	}
	if err := validateChar26("actor_user_id", receipt.ActorUserID, true); err != nil {
		return err
	}
	if err := validateChar26("profile_id", receipt.ProfileID, false); err != nil {
		return err
	}

	parsed, err := modelselect.ParseModelRef(receipt.ResolvedTarget)
	if err != nil {
		return err
	}
	receipt.ProviderScope = parsed.Scope
	if receipt.CreatedAt.IsZero() {
		receipt.CreatedAt = r.store.now()
	} else {
		receipt.CreatedAt = normalizeTime(receipt.CreatedAt)
	}

	row := selectionReceiptRowFromPort(receipt)
	if err := r.store.dbFor(ctx).Create(&row).Error; err != nil {
		r.store.logEvent(ctx, acct, "receipt_put_error")
		return mapDBError(err)
	}
	r.store.logEvent(ctx, acct, "receipt_put_ok")
	return nil
}

// Get fetches a selection receipt by selection_id inside the caller's tenant.
func (r *SelectionReceiptRepo) Get(ctx context.Context, selectionID string) (modelselect.SelectionReceipt, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return modelselect.SelectionReceipt{}, err
	}
	selID := strings.TrimSpace(selectionID)
	if err := validateChar26("selection_id", selID, true); err != nil {
		return modelselect.SelectionReceipt{}, ports.ErrNotFound
	}
	var row SelectionReceiptRow
	if err := r.store.dbFor(ctx).
		Where("selection_id = ? AND account_id = ?", selID, acct).
		First(&row).Error; err != nil {
		return modelselect.SelectionReceipt{}, mapDBError(err)
	}
	return row.toPort(), nil
}

// AttachRun binds runID onto an existing selection receipt inside the caller's
// tenant. Re-attaching the identical runID is idempotent; attempting to attach a
// different runID returns ports.ErrConflict.
func (r *SelectionReceiptRepo) AttachRun(ctx context.Context, selectionID, runID string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	selID := strings.TrimSpace(selectionID)
	rID := strings.TrimSpace(runID)
	if selID == "" || rID == "" {
		return fmt.Errorf("%w: selection_id and run_id are required", ports.ErrInvalidInput)
	}
	if err := validateChar26("selection_id", selID, true); err != nil {
		return err
	}
	if err := validateChar26("run_id", rID, true); err != nil {
		return err
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		res := tx.Model(&SelectionReceiptRow{}).
			Where("selection_id = ? AND account_id = ? AND (run_id IS NULL OR run_id = ?)", selID, acct, rID).
			Update("run_id", rID)
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 1 {
			return nil
		}
		var count int64
		if countErr := tx.Model(&SelectionReceiptRow{}).
			Where("selection_id = ? AND account_id = ?", selID, acct).
			Count(&count).Error; countErr != nil {
			return mapDBError(countErr)
		}
		if count == 0 {
			return ports.ErrNotFound
		}
		return fmt.Errorf("%w: receipt already attached to a different run", ports.ErrConflict)
	})
	if err != nil {
		r.store.logEvent(ctx, acct, "receipt_attach_run_error")
		return err
	}
	r.store.logEvent(ctx, acct, "receipt_attach_run_ok")
	return nil
}
