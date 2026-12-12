// Package browserbackends implements GORM-backed tenant-isolated repositories
// for the 0010_browser_backends schema group (CR-007 / CAP-BRW-SCHEMA):
// browser_backends, browser_routing_policies, browser_routing_rules,
// browser_sessions, and additive sign_in_requests Live View columns.
//
// It supports both PostgreSQL 17 (hugo-cloud) and pure-Go SQLite (hugod via
// modernc.org/sqlite, avoiding CGO and third-party SQLite driver collisions).
package browserbackends

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	sqlite "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect selects the SQL database backend used by Store.
type Dialect string

const (
	// DialectPostgres targets PostgreSQL 17 via gorm.io/driver/postgres (pgx/v5).
	DialectPostgres Dialect = "postgres"

	// DialectSQLite targets pure-Go SQLite via modernc.org/sqlite (no CGO).
	DialectSQLite Dialect = "sqlite"
)

// Valid reports whether d is a supported storage dialect.
func (d Dialect) Valid() bool {
	return d == DialectPostgres || d == DialectSQLite
}

// ParseDialect normalizes and validates a database dialect name.
func ParseDialect(raw string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(DialectPostgres), "postgresql", "pg":
		return DialectPostgres, nil
	case string(DialectSQLite), "sqlite3":
		return DialectSQLite, nil
	default:
		return "", fmt.Errorf("browserbackends: unsupported dialect (valid: postgres, sqlite): %w", ports.ErrInvalidInput)
	}
}

// Open connects to a Postgres or SQLite database using dsn, configures GORM
// with silent SQL logging (so secrets and ciphertexts never reach logs), and
// returns an owning *Store whose Close method closes the underlying *sql.DB.
func Open(ctx context.Context, dialect Dialect, dsn string, opts ...StoreOption) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !dialect.Valid() {
		return nil, fmt.Errorf("browserbackends: unsupported dialect %q: %w", dialect, ports.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, fmt.Errorf("browserbackends: dsn must not be empty: %w", ports.ErrInvalidInput)
	}

	var sqlDB *sql.DB
	switch dialect {
	case DialectPostgres:
		connCfg, err := pgx.ParseConfig(trimmed)
		if err != nil {
			return nil, fmt.Errorf("browserbackends: invalid postgres dsn (%s): %w", migrate.RedactDSN(trimmed), ports.ErrInvalidInput)
		}
		sqlDB = stdlib.OpenDB(*connCfg)
		if err := sqlDB.PingContext(ctx); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("browserbackends: connect postgres (%s): connection failed", migrate.RedactDSN(trimmed))
		}
	case DialectSQLite:
		db, err := sql.Open("sqlite", trimmed)
		if err != nil {
			return nil, fmt.Errorf("browserbackends: open sqlite (%s): open failed", migrate.RedactDSN(trimmed))
		}
		// Keep SQLite on a single pooled connection so :memory: databases share
		// one schema and file-backed databases avoid writer lock contention.
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		db.SetConnMaxLifetime(0)
		if err := db.PingContext(ctx); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("browserbackends: connect sqlite (%s): connection failed", migrate.RedactDSN(trimmed))
		}
		if err := configureSQLitePragmas(ctx, db, isInMemorySQLiteDSN(trimmed)); err != nil {
			_ = db.Close()
			return nil, err
		}
		sqlDB = db
	}

	store, err := OpenSQLDB(sqlDB, dialect, opts...)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	store.ownsDB = true
	return store, nil
}

// OpenSQLDB wraps an existing *sql.DB in a GORM-backed *Store. Calling Close
// on a store returned by OpenSQLDB does not close sqlDB.
func OpenSQLDB(sqlDB *sql.DB, dialect Dialect, opts ...StoreOption) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("browserbackends: sql.DB must not be nil: %w", ports.ErrInvalidInput)
	}
	if !dialect.Valid() {
		return nil, fmt.Errorf("browserbackends: unsupported dialect %q: %w", dialect, ports.ErrInvalidInput)
	}
	if dialect == DialectSQLite {
		if err := configureSQLitePragmas(context.Background(), sqlDB, true); err != nil {
			return nil, err
		}
	}
	gormDB, err := OpenGORM(sqlDB, dialect)
	if err != nil {
		return nil, err
	}
	store, err := NewStore(gormDB, dialect, opts...)
	if err != nil {
		return nil, err
	}
	store.sqlDB = sqlDB
	return store, nil
}

// OpenGORM constructs a *gorm.DB bound to sqlDB using the requested Dialect.
// GORM's internal SQL logger is silenced so query parameters (such as
// secret_enc and live_view_url_enc) never reach stdout or structured logs.
func OpenGORM(sqlDB *sql.DB, dialect Dialect) (*gorm.DB, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("browserbackends: sql.DB must not be nil: %w", ports.ErrInvalidInput)
	}

	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{
			Conn: sqlDB,
		})
	case DialectSQLite:
		dialector = &sqliteDialector{conn: sqlDB}
	default:
		return nil, fmt.Errorf("browserbackends: unsupported dialect %q: %w", dialect, ports.ErrInvalidInput)
	}

	cfg := &gorm.Config{
		Logger:                 logger.Default.LogMode(logger.Silent),
		TranslateError:         true,
		SkipDefaultTransaction: true,
	}
	db, err := gorm.Open(dialector, cfg)
	if err != nil {
		return nil, fmt.Errorf("browserbackends: initialize gorm (%s): %w", dialect, err)
	}
	return db, nil
}

func isInMemorySQLiteDSN(dsn string) bool {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == ":memory:" {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "file::memory:") || strings.Contains(lower, "mode=memory")
}

func configureSQLitePragmas(ctx context.Context, sqlDB *sql.DB, isMemory bool) error {
	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	}
	if !isMemory {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL")
	}
	for _, stmt := range pragmas {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("browserbackends: sqlite pragma %q: %w", stmt, err)
		}
	}
	return nil
}

// sqliteDialector is a pure-Go GORM dialector backed directly by
// modernc.org/sqlite (driver name "sqlite") to avoid CGO and init() driver
// registration panics.
type sqliteDialector struct {
	dsn  string
	conn gorm.ConnPool
}

var (
	_ gorm.Dialector                     = (*sqliteDialector)(nil)
	_ gorm.SavePointerDialectorInterface = (*sqliteDialector)(nil)
	_ gorm.ErrorTranslator               = (*sqliteDialector)(nil)
)

func (d *sqliteDialector) Name() string {
	return string(DialectSQLite)
}

func (d *sqliteDialector) Initialize(db *gorm.DB) error {
	if d.conn != nil {
		db.ConnPool = d.conn
	} else {
		conn, err := sql.Open("sqlite", d.dsn)
		if err != nil {
			return err
		}
		db.ConnPool = conn
	}

	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
		LastInsertIDReversed: true,
	})

	for k, v := range sqliteClauseBuilders() {
		db.ClauseBuilders[k] = v
	}
	return nil
}

func sqliteClauseBuilders() map[string]clause.ClauseBuilder {
	return map[string]clause.ClauseBuilder{
		"INSERT": func(c clause.Clause, builder clause.Builder) {
			if insert, ok := c.Expression.(clause.Insert); ok {
				if stmt, ok := builder.(*gorm.Statement); ok {
					stmt.WriteString("INSERT ")
					if insert.Modifier != "" {
						stmt.WriteString(insert.Modifier)
						stmt.WriteByte(' ')
					}
					stmt.WriteString("INTO ")
					if insert.Table.Name == "" {
						stmt.WriteQuoted(stmt.Table)
					} else {
						stmt.WriteQuoted(insert.Table)
					}
					return
				}
			}
			c.Build(builder)
		},
		"LIMIT": func(c clause.Clause, builder clause.Builder) {
			if limit, ok := c.Expression.(clause.Limit); ok {
				lmt := -1
				if limit.Limit != nil && *limit.Limit >= 0 {
					lmt = *limit.Limit
				}
				if lmt >= 0 || limit.Offset > 0 {
					_, _ = builder.WriteString("LIMIT ")
					_, _ = builder.WriteString(fmt.Sprintf("%d", lmt))
				}
				if limit.Offset > 0 {
					_, _ = builder.WriteString(" OFFSET ")
					_, _ = builder.WriteString(fmt.Sprintf("%d", limit.Offset))
				}
			}
		},
	}
}

func (d *sqliteDialector) DefaultValueOf(_ *schema.Field) clause.Expression {
	return clause.Expr{SQL: "DEFAULT"}
}

func (d *sqliteDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return migrator.Migrator{
		Config: migrator.Config{
			DB:        db,
			Dialector: d,
		},
	}
}

func (d *sqliteDialector) DataTypeOf(field *schema.Field) string {
	switch field.DataType {
	case schema.Bool:
		return "boolean"
	case schema.Int, schema.Uint:
		return "integer"
	case schema.Float:
		return "real"
	case schema.String:
		return "text"
	case schema.Time:
		return "datetime"
	case schema.Bytes:
		return "blob"
	default:
		return string(field.DataType)
	}
}

func (d *sqliteDialector) BindVarTo(writer clause.Writer, _ *gorm.Statement, _ any) {
	_ = writer.WriteByte('?')
}

func (d *sqliteDialector) QuoteTo(writer clause.Writer, str string) {
	var (
		underQuoted, selfQuoted bool
		continuousBacktick      int8
		shiftDelimiter          int8
	)

	for _, v := range []byte(str) {
		switch v {
		case '"':
			continuousBacktick++
			if continuousBacktick == 2 {
				_, _ = writer.WriteString(`""`)
				continuousBacktick = 0
			}
		case '.':
			if continuousBacktick > 0 || !selfQuoted {
				shiftDelimiter = 0
				underQuoted = false
				continuousBacktick = 0
				_, _ = writer.WriteString(`"`)
			}
			_ = writer.WriteByte(v)
			continue
		default:
			if shiftDelimiter-continuousBacktick <= 0 && !underQuoted {
				_ = writer.WriteByte('"')
				underQuoted = true
				if selfQuoted = continuousBacktick > 0; selfQuoted {
					continuousBacktick--
				}
			}
			for ; continuousBacktick > 0; continuousBacktick-- {
				_, _ = writer.WriteString(`""`)
			}
			_ = writer.WriteByte(v)
		}
		shiftDelimiter++
	}

	if continuousBacktick > 0 && !selfQuoted {
		_, _ = writer.WriteString(`""`)
	}
	_ = writer.WriteByte('"')
}

func (d *sqliteDialector) Explain(sqlStr string, vars ...any) string {
	return logger.ExplainSQL(sqlStr, nil, `"`, vars...)
}

func (d *sqliteDialector) SavePoint(tx *gorm.DB, name string) error {
	return tx.Exec("SAVEPOINT " + quoteSQLiteIdent(name)).Error
}

func (d *sqliteDialector) RollbackTo(tx *gorm.DB, name string) error {
	return tx.Exec("ROLLBACK TO SAVEPOINT " + quoteSQLiteIdent(name)).Error
}

func quoteSQLiteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// SQLite extended constraint result codes (https://www.sqlite.org/rescode.html).
const (
	sqliteConstraintPrimaryKey = 1555
	sqliteConstraintUnique     = 2067
	sqliteConstraintForeignKey = 787
	sqliteConstraintCheck      = 275
	sqliteConstraintNotNull    = 1299
)

func (d *sqliteDialector) Translate(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqliteConstraintPrimaryKey, sqliteConstraintUnique:
			return gorm.ErrDuplicatedKey
		case sqliteConstraintForeignKey:
			return gorm.ErrForeignKeyViolated
		case sqliteConstraintCheck, sqliteConstraintNotNull:
			return gorm.ErrCheckConstraintViolated
		}
	}
	return err
}

// mapError translates GORM and SQL driver errors into canonical pkg/ports
// sentinel errors without leaking sensitive parameter values.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	if errors.Is(err, gorm.ErrForeignKeyViolated) || errors.Is(err, gorm.ErrCheckConstraintViolated) {
		return ports.ErrInvalidInput
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return ports.ErrConflict
		case "23503", "23502", "23514", "22P02", "22001": // FK, NOT NULL, CHECK, invalid text, string truncation
			return ports.ErrInvalidInput
		}
	}

	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqliteConstraintPrimaryKey, sqliteConstraintUnique:
			return ports.ErrConflict
		case sqliteConstraintForeignKey, sqliteConstraintCheck, sqliteConstraintNotNull:
			return ports.ErrInvalidInput
		}
	}

	return err
}
