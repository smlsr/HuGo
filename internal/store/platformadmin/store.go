package platformadmin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL 17 stdlib driver.
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the structured log event name for platform admin store operations.
	LogEvent = "cap.cap_plat_admin_store"

	serviceName = "platformadmin-store"

	// Repo registry keys registered by WireCloud on app.App.Repos.
	RepoNameStore           = "platformadmin.store"
	RepoNameAdmins          = "platform_admins"
	RepoNameMaintenance     = "platform_maintenance"
	RepoNameSecrets         = "platform_secrets"
	RepoNameSecretVersions  = "platform_secret_versions"
	RepoNameConfigRevisions = "platform_config_revisions"
	RepoNameAdminAudit      = "platform_admin_audit"

	// Advisory lock keys for Postgres transaction serialization.
	advisoryLockAdmins = "hugo:platform_admin:admins"
	advisoryLockAudit  = "hugo:platform_admin:audit"
	advisoryLockConfig = "hugo:platform_admin:config:"
)

// Option configures Store construction.
type Option func(*storeConfig)

type storeConfig struct {
	logger *slog.Logger
	clock  ports.Clock
}

// WithLogger attaches a structured logger to Store.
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

// Store coordinates transactions and exposes all six repositories for CR-014
// platform admin persistence (`0018_platform_admin.sql`).
type Store struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	ownConn bool
	dialect Dialect
	logger  *slog.Logger
	clock   ports.Clock

	sqliteWriteMu sync.Mutex

	admins          *PlatformAdminRepo
	maintenance     *PlatformMaintenanceRepo
	secrets         *PlatformSecretRepo
	configRevisions *PlatformConfigRevisionRepo
	audit           *PlatformAdminAuditRepo
}

var _ ports.Tx = (*Store)(nil)

type txCtxKey struct {
	store *Store
}

// Open opens a PostgreSQL 17 or pure-Go SQLite database and constructs a Store.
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
		return nil, fmt.Errorf("platformadmin: open %s: %s", dialect, classifyOpenError(err))
	}
	if dialect == DialectSQLite {
		sqlDB.SetMaxOpenConns(1)
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("platformadmin: ping %s: %s", dialect, classifyOpenError(err))
	}

	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{Conn: sqlDB})
	case DialectSQLite:
		dialector = sqliteDialector{Conn: sqlDB}
	}

	gdb, err := gorm.Open(dialector, &gorm.Config{
		Logger:         gormlogger.Default.LogMode(gormlogger.Silent),
		TranslateError: true,
		NowFunc:        func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("platformadmin: open gorm %s: %s", dialect, classifyOpenError(err))
	}

	s, err := NewFromGORM(gdb, dialect, opts...)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	s.sqlDB = sqlDB
	s.ownConn = true
	return s, nil
}

// NewFromGORM attaches a Store to an existing *gorm.DB (e.g. shared corestore.Store DB).
func NewFromGORM(gdb *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if gdb == nil {
		return nil, fmt.Errorf("%w: nil gorm db", ports.ErrInvalidInput)
	}
	if dialect != DialectPostgres && dialect != DialectSQLite {
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
	cfg := storeConfig{
		logger: slog.New(slog.DiscardHandler),
		clock:  ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	sqlDB, _ := gdb.DB()
	s := &Store{
		db:      gdb,
		sqlDB:   sqlDB,
		dialect: dialect,
		logger:  cfg.logger,
		clock:   cfg.clock,
	}
	s.admins = &PlatformAdminRepo{store: s}
	s.maintenance = &PlatformMaintenanceRepo{store: s}
	s.secrets = &PlatformSecretRepo{store: s}
	s.configRevisions = &PlatformConfigRevisionRepo{store: s}
	s.audit = &PlatformAdminAuditRepo{store: s}
	return s, nil
}

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// SQLDB returns the underlying *sql.DB handle.
func (s *Store) SQLDB() *sql.DB { return s.sqlDB }

// Dialect returns DialectPostgres or DialectSQLite.
func (s *Store) Dialect() Dialect { return s.dialect }

// Close releases the underlying SQL pool if owned by Store.
func (s *Store) Close() error {
	if s == nil || !s.ownConn || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// Admins returns the PlatformAdmin repository.
func (s *Store) Admins() *PlatformAdminRepo { return s.admins }

// Maintenance returns the PlatformMaintenance repository.
func (s *Store) Maintenance() *PlatformMaintenanceRepo { return s.maintenance }

// Secrets returns the PlatformSecret repository.
func (s *Store) Secrets() *PlatformSecretRepo { return s.secrets }

// ConfigRevisions returns the PlatformConfigRevision repository.
func (s *Store) ConfigRevisions() *PlatformConfigRevisionRepo { return s.configRevisions }

// Audit returns the append-only hash-chained PlatformAdminAudit repository.
func (s *Store) Audit() *PlatformAdminAuditRepo { return s.audit }

// TxDB returns the active transactional *gorm.DB from ctx if inside InTx, else s.db.
func (s *Store) TxDB(ctx context.Context) *gorm.DB {
	if ctx != nil {
		if tx, ok := ctx.Value(txCtxKey{store: s}).(*gorm.DB); ok && tx != nil {
			return tx.WithContext(ctx)
		}
	}
	return s.db.WithContext(ctx)
}

func (s *Store) inExistingTx(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	tx, ok := ctx.Value(txCtxKey{store: s}).(*gorm.DB)
	return ok && tx != nil
}

// InActiveTx reports whether ctx currently carries an active transaction for s.
func (s *Store) InActiveTx(ctx context.Context) bool {
	return s.inExistingTx(ctx)
}

// HasTable reports whether tableName exists in the active transaction's schema
// across both PostgreSQL 17 and pure-Go SQLite without relying on GORM's
// generic INFORMATION_SCHEMA migrator (which does not exist in SQLite).
func (s *Store) HasTable(ctx context.Context, tableName string) bool {
	if s == nil || strings.TrimSpace(tableName) == "" {
		return false
	}
	tx := s.TxDB(ctx)
	if s.dialect == DialectSQLite {
		var count int64
		if err := tx.Raw(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tableName).Scan(&count).Error; err != nil {
			return false
		}
		return count > 0
	}
	return tx.Migrator().HasTable(tableName)
}

// InTx executes fn inside a SQL transaction (supporting nested savepoints).
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s == nil || s.db == nil {
		return errors.New("platformadmin: store not initialized")
	}
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	parent := s.TxDB(ctx)
	return parent.Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, txCtxKey{store: s}, tx)
		return fn(txCtx)
	})
}

// InSerializedTx executes fn inside a serialized SQL transaction guarded by a
// Postgres transaction-scoped advisory lock (`pg_advisory_xact_lock`) or a
// process-level write mutex on SQLite. Used for atomic last-active-admin
// protection, hash-chain appends, and sequential config revisions.
func (s *Store) InSerializedTx(ctx context.Context, lockKey string, fn func(ctx context.Context) error) error {
	if s == nil || s.db == nil {
		return errors.New("platformadmin: store not initialized")
	}
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	alreadyInTx := s.inExistingTx(ctx)
	if s.dialect == DialectSQLite && !alreadyInTx {
		s.sqliteWriteMu.Lock()
		defer s.sqliteWriteMu.Unlock()
	}

	return s.InTx(ctx, func(txCtx context.Context) error {
		if s.dialect == DialectPostgres && strings.TrimSpace(lockKey) != "" {
			tx := s.TxDB(txCtx)
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, lockKey).Error; err != nil {
				return fmt.Errorf("platformadmin: acquire advisory lock: %w", mapDBError(err))
			}
		}
		return fn(txCtx)
	})
}

func (s *Store) nowUTC() time.Time {
	if s != nil && s.clock != nil {
		return normalizeUTC(s.clock.Now())
	}
	return normalizeUTC(time.Now())
}

func (s *Store) logOutcome(ctx context.Context, level slog.Level, outcome string, extra ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 7+len(extra))
	attrs = append(attrs,
		slog.String("service", serviceName),
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
	attrs = append(attrs, extra...)
	s.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

// WireCloud attaches a PlatformAdmin Store backed by hugo-cloud's shared
// corestore DB onto a.Repos for platform API handlers and seed wiring.
func WireCloud(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	cs, ok := rawCore.(*corestore.Store)
	if !ok || cs == nil || cs.DB() == nil {
		return
	}
	dialect := DialectPostgres
	if cs.Dialect() == corestore.DialectSQLite {
		dialect = DialectSQLite
	}
	st, err := NewFromGORM(cs.DB(), dialect, WithLogger(a.Logger), WithClock(a.Clock))
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(
				LogEvent,
				slog.String("service", serviceName),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_failed"),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		return
	}
	a.Repos.Register(RepoNameStore, st)
	a.Repos.Register(RepoNameAdmins, st.Admins())
	a.Repos.Register(RepoNameMaintenance, st.Maintenance())
	a.Repos.Register(RepoNameSecrets, st.Secrets())
	a.Repos.Register(RepoNameConfigRevisions, st.ConfigRevisions())
	a.Repos.Register(RepoNameAdminAudit, st.Audit())
}

func classifyOpenError(err error) string {
	if err == nil {
		return "ok"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "connection deadline exceeded"
	}
	if errors.Is(err, context.Canceled) {
		return "connection canceled"
	}
	return "database connection failed"
}

func mapDBError(err error) error {
	if err == nil {
		return nil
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
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if strings.Contains(pgErr.Message, "platform_admin_audit rows are immutable") {
			return ErrImmutableAudit
		}
		switch pgErr.Code {
		case "23505":
			return fmt.Errorf("%w: unique constraint %s", ports.ErrConflict, pgErr.ConstraintName)
		case "23503":
			return fmt.Errorf("%w: foreign key %s", ports.ErrInvalidInput, pgErr.ConstraintName)
		case "23514", "22P02":
			return fmt.Errorf("%w: constraint %s", ports.ErrInvalidInput, pgErr.ConstraintName)
		}
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		switch coded.Code() {
		case sqliteErrPrimaryKey, sqliteErrUnique:
			return fmt.Errorf("%w: unique constraint", ports.ErrConflict)
		case sqliteErrForeignKey:
			return fmt.Errorf("%w: foreign key violation", ports.ErrInvalidInput)
		case sqliteErrCheck:
			return fmt.Errorf("%w: check constraint violation", ports.ErrInvalidInput)
		case sqliteErrTrigger:
			if strings.Contains(err.Error(), "platform_admin_audit rows are immutable") {
				return ErrImmutableAudit
			}
		}
	}
	if strings.Contains(err.Error(), "platform_admin_audit rows are immutable") {
		return ErrImmutableAudit
	}
	return err
}
