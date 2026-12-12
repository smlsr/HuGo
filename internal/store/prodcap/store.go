package prodcap

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL 17 stdlib driver.
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the structured log event name for CAP-PROD-DB-SCHEMA operations.
	LogEvent = "cap.cap_prod_db_schema"

	serviceName = "prodcap-store"

	// Repo registry names registered by WireCloud on app.App.Repos.
	RepoNameClientVersionPolicies     = "client_version_policies"
	RepoNameRoutineWorkflows          = "routine_workflows"
	RepoNameRoutineSteps              = "routine_steps"
	RepoNameRoutineStepRuns           = "routine_step_runs"
	RepoNameResearchBundles           = "research_bundles"
	RepoNameGathererSources           = "gatherer_sources"
	RepoNameGathererNotes             = "gatherer_notes"
	RepoNameMFASitePolicies           = "mfa_site_policies"
	RepoNameStoragePolicies           = "storage_policies"
	RepoNameStorageObjectTiers        = "storage_object_tiers"
	RepoNameKnownConnectorDirectory   = "known_connector_directory"
	RepoNameIntegrationDomainPolicies = "integration_domain_policies"
	RepoNameDiscoveredIntegrations    = "discovered_integrations"

	defaultPageLimit = ports.DefaultPageLimit
	maxPageLimit     = ports.MaxPageLimit
	ulidCharLen      = 26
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

// Store coordinates transactions and exposes all 13 repositories for CR-009
// product capabilities (0013_product_capabilities.sql and bot/0005_product_capabilities.sql).
type Store struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	ownConn bool
	dialect Dialect
	logger  *slog.Logger
	clock   ports.Clock

	clientVersionPolicies     *ClientVersionPolicyRepo
	knownConnectorDirectory   *KnownConnectorDirectoryRepo
	routineWorkflows          *RoutineWorkflowRepo
	routineSteps              *RoutineStepRepo
	routineStepRuns           *RoutineStepRunRepo
	researchBundles           *ResearchBundleRepo
	gathererSources           *GathererSourceRepo
	gathererNotes             *GathererNoteRepo
	mfaSitePolicies           *MFASitePolicyRepo
	storagePolicies           *StoragePolicyRepo
	storageObjectTiers        *StorageObjectTierRepo
	integrationDomainPolicies *IntegrationDomainPolicyRepo
	discoveredIntegrations    *DiscoveredIntegrationRepo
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
		return nil, fmt.Errorf("prodcap: open %s: %s", dialect, classifyOpenError(err))
	}
	if dialect == DialectSQLite {
		sqlDB.SetMaxOpenConns(1)
		if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("prodcap: enable sqlite foreign_keys: %s", classifyOpenError(err))
		}
		if _, err := sqlDB.ExecContext(ctx, "PRAGMA busy_timeout = 5000;"); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("prodcap: set sqlite busy_timeout: %s", classifyOpenError(err))
		}
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("prodcap: ping %s: %s", dialect, classifyOpenError(err))
	}

	store, err := New(sqlDB, dialect, opts...)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	store.ownConn = true
	return store, nil
}

// New wraps an existing *sql.DB with GORM and constructs a Store.
func New(sqlDB *sql.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", ports.ErrInvalidInput)
	}
	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{
			Conn:                 sqlDB,
			PreferSimpleProtocol: false,
		})
	case DialectSQLite:
		dialector = sqliteDialector{Conn: sqlDB}
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:         gormlogger.Discard,
		TranslateError: true,
		NowFunc:        func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("prodcap: open gorm (%s): %s", dialect, classifyOpenError(err))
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
	s.clientVersionPolicies = &ClientVersionPolicyRepo{store: s}
	s.knownConnectorDirectory = &KnownConnectorDirectoryRepo{store: s}
	s.routineWorkflows = &RoutineWorkflowRepo{store: s}
	s.routineSteps = &RoutineStepRepo{store: s}
	s.routineStepRuns = &RoutineStepRunRepo{store: s}
	s.researchBundles = &ResearchBundleRepo{store: s}
	s.gathererSources = &GathererSourceRepo{store: s}
	s.gathererNotes = &GathererNoteRepo{store: s}
	s.mfaSitePolicies = &MFASitePolicyRepo{store: s}
	s.storagePolicies = &StoragePolicyRepo{store: s}
	s.storageObjectTiers = &StorageObjectTierRepo{store: s}
	s.integrationDomainPolicies = &IntegrationDomainPolicyRepo{store: s}
	s.discoveredIntegrations = &DiscoveredIntegrationRepo{store: s}
	return s, nil
}

// Close releases the underlying SQL connection pool if owned by Store.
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

// Global repository accessors.
func (s *Store) ClientVersionPolicies() *ClientVersionPolicyRepo { return s.clientVersionPolicies }
func (s *Store) KnownConnectorDirectory() *KnownConnectorDirectoryRepo {
	return s.knownConnectorDirectory
}

// Tenant-scoped repository accessors (11 tenant tables).
func (s *Store) RoutineWorkflows() *RoutineWorkflowRepo     { return s.routineWorkflows }
func (s *Store) RoutineSteps() *RoutineStepRepo             { return s.routineSteps }
func (s *Store) RoutineStepRuns() *RoutineStepRunRepo       { return s.routineStepRuns }
func (s *Store) ResearchBundles() *ResearchBundleRepo       { return s.researchBundles }
func (s *Store) GathererSources() *GathererSourceRepo       { return s.gathererSources }
func (s *Store) GathererNotes() *GathererNoteRepo           { return s.gathererNotes }
func (s *Store) MFASitePolicies() *MFASitePolicyRepo        { return s.mfaSitePolicies }
func (s *Store) StoragePolicies() *StoragePolicyRepo        { return s.storagePolicies }
func (s *Store) StorageObjectTiers() *StorageObjectTierRepo { return s.storageObjectTiers }
func (s *Store) IntegrationDomainPolicies() *IntegrationDomainPolicyRepo {
	return s.integrationDomainPolicies
}
func (s *Store) DiscoveredIntegrations() *DiscoveredIntegrationRepo { return s.discoveredIntegrations }

// InTx executes fn inside a SQL transaction (or nested savepoint when already
// inside an active transaction for this Store). On PostgreSQL, when ctx carries
// a tenant account ID, InTx sets transaction-local app.account_id for RLS.
func (s *Store) InTx(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return fmt.Errorf("%w: nil transaction callback", ports.ErrInvalidInput)
	}
	parent := s.dbFor(ctx)
	return parent.Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if acct, err := ports.RequireAccount(ctx); err == nil {
				if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
					return mapDBError(err)
				}
			}
		}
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

func (s *Store) logEvent(ctx context.Context, accountID, botID, runID, outcome, table, op string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("service", serviceName),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("table", table),
		slog.String("op", op),
		slog.String("dialect", string(s.dialect)),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

// WireCloud registers the Postgres-backed 0013_product_capabilities repositories
// onto hugo-cloud's App container when Postgres is configured for the active role.
func WireCloud(a *app.App) {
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
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "open_failed"),
				slog.String("dialect", string(DialectPostgres)),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		a.AddReadinessCheck("store_prodcap", func(context.Context) error {
			return err
		})
		return
	}

	a.AddCloser(func(context.Context) error { return store.Close() })
	if a.Tx == nil {
		a.Tx = store
	}
	if a.Repos != nil {
		a.Repos.Register(RepoNameClientVersionPolicies, store.ClientVersionPolicies())
		a.Repos.Register(RepoNameRoutineWorkflows, store.RoutineWorkflows())
		a.Repos.Register(RepoNameRoutineSteps, store.RoutineSteps())
		a.Repos.Register(RepoNameRoutineStepRuns, store.RoutineStepRuns())
		a.Repos.Register(RepoNameResearchBundles, store.ResearchBundles())
		a.Repos.Register(RepoNameGathererSources, store.GathererSources())
		a.Repos.Register(RepoNameGathererNotes, store.GathererNotes())
		a.Repos.Register(RepoNameMFASitePolicies, store.MFASitePolicies())
		a.Repos.Register(RepoNameStoragePolicies, store.StoragePolicies())
		a.Repos.Register(RepoNameStorageObjectTiers, store.StorageObjectTiers())
		a.Repos.Register(RepoNameKnownConnectorDirectory, store.KnownConnectorDirectory())
		a.Repos.Register(RepoNameIntegrationDomainPolicies, store.IntegrationDomainPolicies())
		a.Repos.Register(RepoNameDiscoveredIntegrations, store.DiscoveredIntegrations())
	}
}

// --- Shared Validation, Pagination, and Error Mapping Helpers ---

func requireAccountID(ctx context.Context) (string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if len(acct) > ulidCharLen {
		return "", fmt.Errorf("%w: account_id exceeds %d chars", ports.ErrInvalidInput, ulidCharLen)
	}
	return acct, nil
}

func validateChar26(field, value string, required bool) error {
	if value == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ports.ErrInvalidInput, field)
		}
		return nil
	}
	if len(value) > ulidCharLen || strings.TrimSpace(value) != value {
		return fmt.Errorf("%w: %s must be a 1..%d char identifier", ports.ErrInvalidInput, field, ulidCharLen)
	}
	return nil
}

func validateChar26Ptr(field string, value *string) error {
	if value == nil {
		return nil
	}
	return validateChar26(field, *value, true)
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return defaultPageLimit
	}
	if limit > maxPageLimit {
		return maxPageLimit
	}
	return limit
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

func normalizeDomain(d string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
}

// classifyOpenError maps database driver errors to static text so raw DSNs,
// credentials, or passwords never leak into error strings or readiness messages.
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
		case 275: // SQLITE_CONSTRAINT_CHECK
			return fmt.Errorf("%w: check constraint violation", ports.ErrInvalidInput)
		}
	}
	return err
}

func ptrStr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := strings.TrimSpace(s)
	return &v
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
