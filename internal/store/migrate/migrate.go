// Package migrate provides the shared Goose-backed database migration runner
// for HUGO's cloud Postgres store (embedded db/migrations/*.sql) and bot SQLite
// store (embedded db/migrations/bot/*.sql).
//
// Both stores enforce forward-only compatibility: if the target database is
// already at a migration version higher than the highest version embedded in
// this build, Check, Up, and Status fail with ErrSchemaNewer
// ("schema is newer than this build").
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/buildinfo"
)

// Dialect identifies the target database engine and default embedded migration
// set.
type Dialect string

const (
	// DialectPostgres targets the cloud PostgreSQL database (db/migrations/*.sql).
	DialectPostgres Dialect = "postgres"
	// DialectSQLite targets the local bot SQLite store (db/migrations/bot/*.sql).
	DialectSQLite Dialect = "sqlite"
)

var (
	// ErrSchemaNewer is returned when the database schema version is higher than
	// the maximum migration version embedded in this build. Services MUST refuse
	// to start (exit 1) when encountering this error.
	ErrSchemaNewer = errors.New("schema is newer than this build")

	// ErrUnsupportedDialect is returned when an unknown Dialect is provided.
	ErrUnsupportedDialect = errors.New("migrate: unsupported dialect")

	// ErrInvalidTableName is returned when a custom version table name is not a
	// safe SQL identifier.
	ErrInvalidTableName = errors.New("migrate: invalid version table name")
)

// MigrationState describes whether an embedded migration has been applied.
type MigrationState string

const (
	StateApplied MigrationState = "applied"
	StatePending MigrationState = "pending"
)

// MigrationInfo describes a single migration version.
type MigrationInfo struct {
	Version   int64          `json:"version"`
	Name      string         `json:"name"`
	State     MigrationState `json:"state"`
	AppliedAt *time.Time     `json:"appliedAt,omitempty"`
}

// UpResult summarizes a completed Up migration run.
type UpResult struct {
	Dialect        Dialect         `json:"dialect"`
	Applied        []MigrationInfo `json:"applied"`
	CurrentVersion int64           `json:"currentVersion"`
	TargetVersion  int64           `json:"targetVersion"`
	Pending        int             `json:"pending"`
}

// StatusReport summarizes the schema state of a database relative to the
// migrations embedded in this build.
type StatusReport struct {
	Dialect        Dialect         `json:"dialect"`
	CurrentVersion int64           `json:"currentVersion"`
	TargetVersion  int64           `json:"targetVersion"`
	AppliedCount   int             `json:"appliedCount"`
	PendingCount   int             `json:"pendingCount"`
	Migrations     []MigrationInfo `json:"migrations"`
}

// Option configures a Runner.
type Option func(*runnerConfig)

type runnerConfig struct {
	fsys           fs.FS
	tableName      string
	logger         *slog.Logger
	serviceName    string
	disableLocking bool
}

// WithFS overrides the embedded migration filesystem. Intended for tests or
// specialized callers supplying a custom SQL migration set.
func WithFS(fsys fs.FS) Option {
	return func(c *runnerConfig) {
		c.fsys = fsys
	}
}

// WithTableName overrides Goose's schema version table name (default
// "goose_db_version"). The name must be a lowercase, unquoted, unqualified SQL
// identifier of at most 63 bytes (^[a-z_][a-z0-9_]*$): Goose looks the table
// up case-sensitively in current_schema(), so any other form would make this
// runner and Goose disagree about whether the table exists.
func WithTableName(name string) Option {
	return func(c *runnerConfig) {
		c.tableName = strings.TrimSpace(name)
	}
}

// WithLogger attaches a structured slog.Logger for migration outcome events.
// When omitted, migration events are discarded.
func WithLogger(logger *slog.Logger) Option {
	return func(c *runnerConfig) {
		c.logger = logger
	}
}

// WithServiceName overrides the service label emitted in structured logs
// (defaults to "hugo-cloud" for Postgres and "hugod" for SQLite).
func WithServiceName(service string) Option {
	return func(c *runnerConfig) {
		c.serviceName = strings.TrimSpace(service)
	}
}

// WithDisableLocking disables Postgres session advisory locking when true.
// By default Postgres runners acquire a Goose session advisory lock.
func WithDisableLocking(disable bool) Option {
	return func(c *runnerConfig) {
		c.disableLocking = disable
	}
}

// Runner executes and inspects schema migrations against a single database.
type Runner struct {
	dialect       Dialect
	sqlDB         *sql.DB
	ownsDB        bool
	tableName     string
	provider      *goose.Provider
	targetVersion int64
	logger        *slog.Logger
	serviceName   string
}

var validTableNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// ParseDialect parses a CLI or config dialect name ("postgres", "postgresql",
// "pg", "sqlite", "sqlite3").
func ParseDialect(raw string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "postgres", "postgresql", "pg":
		return DialectPostgres, nil
	case "sqlite", "sqlite3":
		return DialectSQLite, nil
	default:
		return "", fmt.Errorf("%w (valid: postgres, sqlite)", ErrUnsupportedDialect)
	}
}

// New constructs a Runner backed by a caller-managed *sql.DB. Calling Close on
// a Runner created with New does not close sqlDB.
func New(dialect Dialect, sqlDB *sql.DB, opts ...Option) (*Runner, error) {
	if sqlDB == nil {
		return nil, errors.New("migrate: sql.DB must not be nil")
	}

	cfg := runnerConfig{
		tableName: goose.DefaultTablename,
		logger:    slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if cfg.tableName == "" {
		cfg.tableName = goose.DefaultTablename
	}
	if !validTableNameRe.MatchString(cfg.tableName) {
		return nil, fmt.Errorf("%w: want a lowercase unqualified identifier matching ^[a-z_][a-z0-9_]*$ (max 63 bytes)", ErrInvalidTableName)
	}
	if cfg.logger == nil {
		cfg.logger = slog.New(slog.DiscardHandler)
	}

	var (
		gooseDialect goose.Dialect
		defaultFS    fs.FS
		defaultSvc   string
		providerOpts = []goose.ProviderOption{
			goose.WithDisableGlobalRegistry(true),
			goose.WithTableName(cfg.tableName),
			goose.WithAllowOutofOrder(true),
		}
	)

	switch dialect {
	case DialectPostgres:
		gooseDialect = goose.DialectPostgres
		defaultFS = db.CloudMigrations()
		defaultSvc = "hugo-cloud"
		if !cfg.disableLocking {
			locker, err := lock.NewPostgresSessionLocker()
			if err != nil {
				return nil, fmt.Errorf("migrate: create postgres session locker: %w", err)
			}
			providerOpts = append(providerOpts, goose.WithSessionLocker(locker))
		}
	case DialectSQLite:
		gooseDialect = goose.DialectSQLite3
		defaultFS = db.BotMigrations()
		defaultSvc = "hugod"
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedDialect, dialect)
	}

	fsys := cfg.fsys
	if fsys == nil {
		fsys = defaultFS
	}
	serviceName := cfg.serviceName
	if serviceName == "" {
		serviceName = defaultSvc
	}

	provider, err := goose.NewProvider(gooseDialect, sqlDB, fsys, providerOpts...)
	if err != nil {
		return nil, fmt.Errorf("migrate: init goose provider (%s): %w", dialect, err)
	}

	sources := provider.ListSources()
	var maxVersion int64
	for _, s := range sources {
		if s.Version > maxVersion {
			maxVersion = s.Version
		}
	}

	return &Runner{
		dialect:       dialect,
		sqlDB:         sqlDB,
		ownsDB:        false,
		tableName:     cfg.tableName,
		provider:      provider,
		targetVersion: maxVersion,
		logger:        cfg.logger,
		serviceName:   serviceName,
	}, nil
}

// NewCloud constructs a Postgres migration runner over a caller-managed *sql.DB
// using the embedded db/migrations/*.sql set.
func NewCloud(sqlDB *sql.DB, opts ...Option) (*Runner, error) {
	return New(DialectPostgres, sqlDB, opts...)
}

// NewBot constructs a SQLite migration runner over a caller-managed *sql.DB
// using the embedded db/migrations/bot/*.sql set.
func NewBot(sqlDB *sql.DB, opts ...Option) (*Runner, error) {
	return New(DialectSQLite, sqlDB, opts...)
}

// Open opens a database connection for dialect and dsn, verifies connectivity,
// and returns a Runner that owns the connection (released by Close). Errors
// name the DSN only by its dialect's redacted form and describe driver
// failures with fixed text (see sanitizeConnError).
func Open(ctx context.Context, dialect Dialect, dsn string, opts ...Option) (*Runner, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, errors.New("migrate: dsn must not be empty")
	}

	var (
		sqlDB *sql.DB
		label string
		err   error
	)

	switch dialect {
	case DialectPostgres:
		label = redactPostgresDSN(trimmed)
		connCfg, parseErr := pgx.ParseConfig(trimmed)
		if parseErr != nil {
			return nil, fmt.Errorf("migrate: invalid postgres dsn (%s): invalid configuration", label)
		}
		sqlDB = stdlib.OpenDB(*connCfg)
	case DialectSQLite:
		label = redactSQLiteDSN(trimmed)
		if _, ok := validSQLiteDSN(trimmed); !ok {
			return nil, fmt.Errorf("migrate: invalid sqlite dsn (%s): invalid configuration", label)
		}
		sqlDB, err = openSQLite(ctx, trimmed)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedDialect, dialect)
	}
	if err != nil {
		return nil, fmt.Errorf("migrate: open %s (%s): %w", dialect, label, sanitizeConnError(err))
	}

	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("migrate: connect %s (%s): %w", dialect, label, sanitizeConnError(err))
	}

	runner, err := New(dialect, sqlDB, opts...)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	runner.ownsDB = true
	return runner, nil
}

// OpenCloud opens a Postgres connection and returns an owning cloud Runner.
func OpenCloud(ctx context.Context, dsn string, opts ...Option) (*Runner, error) {
	return Open(ctx, DialectPostgres, dsn, opts...)
}

// OpenBot opens a pure-Go SQLite connection and returns an owning bot Runner.
func OpenBot(ctx context.Context, dsn string, opts ...Option) (*Runner, error) {
	return Open(ctx, DialectSQLite, dsn, opts...)
}

func openSQLite(ctx context.Context, dsn string) (*sql.DB, error) {
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single open connection guarantees :memory: databases are never split across
	// pooled connections and serializes local SQLite writes cleanly.
	sqlDB.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	}
	if !isInMemorySQLiteDSN(dsn) {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL")
	}
	for _, stmt := range pragmas {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("apply %q: %w", stmt, err)
		}
	}
	return sqlDB, nil
}

func isInMemorySQLiteDSN(dsn string) bool {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == ":memory:" {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "mode=memory")
}

// Close releases the underlying database connection when the Runner was created
// with Open, OpenCloud, or OpenBot. Runners created with New, NewCloud, or
// NewBot do not close the caller's *sql.DB.
func (r *Runner) Close() error {
	if r == nil || !r.ownsDB || r.sqlDB == nil {
		return nil
	}
	return r.sqlDB.Close()
}

// Dialect returns the runner's database dialect.
func (r *Runner) Dialect() Dialect { return r.dialect }

// TargetVersion returns the highest migration version embedded in this runner.
func (r *Runner) TargetVersion() int64 { return r.targetVersion }

// CurrentVersion returns the highest applied migration version recorded in the
// database without creating or mutating any tables. If the version table does
// not exist yet or contains no applied rows, it returns 0.
func (r *Runner) CurrentVersion(ctx context.Context) (int64, error) {
	exists, err := r.versionTableExists(ctx)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	applied, err := r.listAppliedVersions(ctx)
	if err != nil {
		return 0, err
	}
	return maxAppliedVersion(applied), nil
}

func maxAppliedVersion(applied map[int64]time.Time) int64 {
	var current int64
	for v := range applied {
		current = max(current, v)
	}
	return current
}

// Check verifies that the database schema version is not newer than the
// migrations embedded in this build. If current > target, Check returns an
// error wrapping ErrSchemaNewer ("schema is newer than this build").
func (r *Runner) Check(ctx context.Context) (current, target int64, err error) {
	target = r.targetVersion
	current, err = r.CurrentVersion(ctx)
	if err != nil {
		return 0, target, err
	}
	if current > target {
		schemaErr := fmt.Errorf("%w: database version %d exceeds build version %d", ErrSchemaNewer, current, target)
		r.logEvent(ctx, slog.LevelError, "refused_schema_newer",
			slog.Int64("current_version", current),
			slog.Int64("target_version", target),
		)
		return current, target, schemaErr
	}
	return current, target, nil
}

// Up checks forward compatibility and applies all pending embedded migrations.
// Running Up on an already up-to-date database is a safe no-op returning 0
// applied and 0 pending migrations. If the database is already at a version
// higher than this build knows, Up refuses without mutating the database and
// returns an error wrapping ErrSchemaNewer.
func (r *Runner) Up(ctx context.Context) (UpResult, error) {
	if _, _, err := r.Check(ctx); err != nil {
		return UpResult{}, err
	}

	results, err := r.provider.Up(ctx)
	if err != nil {
		r.logEvent(ctx, slog.LevelError, "up_failed", slog.String("error", err.Error()))
		return UpResult{}, fmt.Errorf("migrate: up (%s): %w", r.dialect, err)
	}

	current, target, err := r.Check(ctx)
	if err != nil {
		return UpResult{}, err
	}

	applied := make([]MigrationInfo, 0, len(results))
	now := time.Now().UTC()
	for _, res := range results {
		t := now
		applied = append(applied, MigrationInfo{
			Version:   res.Source.Version,
			Name:      path.Base(res.Source.Path),
			State:     StateApplied,
			AppliedAt: &t,
		})
	}

	status, err := r.Status(ctx)
	if err != nil {
		return UpResult{}, err
	}

	out := UpResult{
		Dialect:        r.dialect,
		Applied:        applied,
		CurrentVersion: current,
		TargetVersion:  target,
		Pending:        status.PendingCount,
	}

	outcome := "up_to_date"
	if len(applied) > 0 {
		outcome = "applied"
	}
	r.logEvent(ctx, slog.LevelInfo, outcome,
		slog.Int("applied_count", len(applied)),
		slog.Int("pending_count", out.Pending),
		slog.Int64("current_version", out.CurrentVersion),
		slog.Int64("target_version", out.TargetVersion),
	)
	return out, nil
}

// Status reports every embedded migration's state (applied or pending) along
// with current and target schema versions. It is strictly read-only: it reads
// the version table directly and never goes through goose's Provider.Status,
// which creates the table in current_schema() when it is missing there. If
// the database schema is newer than this build, Status returns the populated
// StatusReport together with an error wrapping ErrSchemaNewer.
func (r *Runner) Status(ctx context.Context) (StatusReport, error) {
	sources := r.provider.ListSources()
	report := StatusReport{
		Dialect:       r.dialect,
		TargetVersion: r.targetVersion,
		Migrations:    make([]MigrationInfo, 0, len(sources)),
	}

	exists, err := r.versionTableExists(ctx)
	if err != nil {
		return StatusReport{}, err
	}
	appliedMap := map[int64]time.Time{}
	if exists {
		if appliedMap, err = r.listAppliedVersions(ctx); err != nil {
			return StatusReport{}, err
		}
	}
	current := maxAppliedVersion(appliedMap)
	report.CurrentVersion = current

	for _, s := range sources {
		info := MigrationInfo{
			Version: s.Version,
			Name:    path.Base(s.Path),
			State:   StatePending,
		}
		if ts, ok := appliedMap[s.Version]; ok {
			info.State = StateApplied
			if !ts.IsZero() {
				utc := ts.UTC()
				info.AppliedAt = &utc
			}
			report.AppliedCount++
		} else {
			report.PendingCount++
		}
		report.Migrations = append(report.Migrations, info)
	}

	if current > r.targetVersion {
		schemaErr := fmt.Errorf("%w: database version %d exceeds build version %d", ErrSchemaNewer, current, r.targetVersion)
		r.logEvent(ctx, slog.LevelError, "refused_schema_newer",
			slog.Int64("current_version", current),
			slog.Int64("target_version", r.targetVersion),
		)
		return report, schemaErr
	}

	return report, nil
}

// versionTableExists answers the question goose asks before it creates the
// table, so Check, Status and Up agree with goose: Postgres looks in
// current_schema() only, matching tablename case-sensitively; SQLite resolves
// the unqualified name in main or temp.
func (r *Runner) versionTableExists(ctx context.Context) (bool, error) {
	var q string
	switch r.dialect {
	case DialectPostgres:
		q = "SELECT EXISTS (SELECT 1 FROM pg_tables WHERE (current_schema() IS NULL OR schemaname = current_schema()) AND tablename = $1)"
	case DialectSQLite:
		q = "SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?1 UNION ALL SELECT 1 FROM sqlite_temp_master WHERE type = 'table' AND name = ?1)"
	default:
		return false, fmt.Errorf("%w: %q", ErrUnsupportedDialect, r.dialect)
	}
	var exists bool
	if err := r.sqlDB.QueryRowContext(ctx, q, r.tableName).Scan(&exists); err != nil {
		return false, fmt.Errorf("migrate: check version table: %w", err)
	}
	return exists, nil
}

// listAppliedVersions reads the version table directly. The newest row for a
// version (highest id) decides whether it is applied.
func (r *Runner) listAppliedVersions(ctx context.Context) (map[int64]time.Time, error) {
	q := fmt.Sprintf("SELECT version_id, is_applied, tstamp FROM %s ORDER BY id DESC", r.tableName)
	rows, err := r.sqlDB.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("migrate: list applied versions: %w", err)
	}
	defer rows.Close()

	applied := make(map[int64]time.Time)
	seen := make(map[int64]bool)
	for rows.Next() {
		var (
			version   int64
			isApplied bool
			rawTS     any
		)
		if err := rows.Scan(&version, &isApplied, &rawTS); err != nil {
			return nil, fmt.Errorf("migrate: scan applied version: %w", err)
		}
		if seen[version] {
			continue
		}
		seen[version] = true
		if isApplied {
			applied[version] = parseTimestamp(rawTS)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: iterate applied versions: %w", err)
	}
	return applied, nil
}

func parseTimestamp(v any) time.Time {
	switch tv := v.(type) {
	case time.Time:
		return tv.UTC()
	case string:
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999999-07:00",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
		} {
			if parsed, err := time.Parse(layout, tv); err == nil {
				return parsed.UTC()
			}
		}
	case []byte:
		return parseTimestamp(string(tv))
	}
	return time.Time{}
}

func (r *Runner) logEvent(ctx context.Context, level slog.Level, outcome string, attrs ...slog.Attr) {
	if r.logger == nil {
		return
	}
	base := []slog.Attr{
		slog.String("service", r.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("dialect", string(r.dialect)),
		slog.String("outcome", outcome),
	}
	base = append(base, attrs...)
	r.logger.LogAttrs(ctx, level, "inf.inf_migrate", base...)
}
