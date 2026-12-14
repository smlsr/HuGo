package devices

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var validSavepointRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

type sqliteConnector struct {
	drv     driver.Driver
	dsn     string
	pragmas []string
}

func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("devices: sqlite driver connection does not implement ExecerContext")
	}
	for _, stmt := range c.pragmas {
		if _, err := execer.ExecContext(ctx, stmt, nil); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("devices: sqlite %s: %w", stmt, err)
		}
	}
	return conn, nil
}

func (c *sqliteConnector) Driver() driver.Driver { return c.drv }

func isMemorySQLiteDSN(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	return lower == ":memory:" || strings.Contains(lower, "mode=memory")
}

// OpenSQLiteDB opens a pure-Go SQLite connection via modernc.org/sqlite (no CGO,
// no driver-name collision with internal/store/migrate) and applies per-connection
// PRAGMAs (foreign_keys=ON, busy_timeout=5000, and WAL for file-backed databases).
func OpenSQLiteDB(ctx context.Context, dsn string) (*sql.DB, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: sqlite dsn must not be empty", ports.ErrInvalidInput)
	}
	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	}
	if !isMemorySQLiteDSN(trimmed) {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL")
	}
	connector := &sqliteConnector{
		drv:     &sqlite.Driver{},
		dsn:     trimmed,
		pragmas: pragmas,
	}
	sqlDB := sql.OpenDB(connector)
	// Single open connection guarantees :memory: databases are never split across
	// pool connections and serializes writes cleanly on file-backed SQLite stores.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("devices: ping sqlite: %w", err)
	}
	return sqlDB, nil
}

// OpenGORM wraps an existing *sql.DB in a silent, error-translating *gorm.DB
// configured for the requested dialect (Postgres via pgx/stdlib or pure-Go
// SQLite via modernc.org/sqlite).
func OpenGORM(sqlDB *sql.DB, dialect Dialect) (*gorm.DB, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: sqlDB must not be nil", ports.ErrInvalidInput)
	}
	if err := dialect.Validate(); err != nil {
		return nil, err
	}

	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{Conn: sqlDB})
	case DialectSQLite:
		dialector = newSQLiteDialector(sqlDB)
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	cfg := &gorm.Config{
		Logger:                 gormlogger.Default.LogMode(gormlogger.Silent),
		TranslateError:         true,
		SkipDefaultTransaction: true,
		NowFunc: func() time.Time {
			return time.Now().UTC().Truncate(time.Microsecond)
		},
	}
	db, err := gorm.Open(dialector, cfg)
	if err != nil {
		return nil, fmt.Errorf("devices: open gorm (%s): %w", dialect, err)
	}
	return db, nil
}

// sqliteDialector is a pure-Go GORM dialector backed by modernc.org/sqlite so
// HUGO avoids CGO (mattn/go-sqlite3) and avoids glebarez/sqlite's duplicate
// sql.Register("sqlite") panic against internal/store/migrate.
type sqliteDialector struct {
	conn gorm.ConnPool
}

var (
	_ gorm.Dialector                     = (*sqliteDialector)(nil)
	_ gorm.ErrorTranslator               = (*sqliteDialector)(nil)
	_ gorm.SavePointerDialectorInterface = (*sqliteDialector)(nil)
)

func newSQLiteDialector(conn gorm.ConnPool) *sqliteDialector {
	return &sqliteDialector{conn: conn}
}

func (d *sqliteDialector) Name() string { return "sqlite" }

func (d *sqliteDialector) Initialize(db *gorm.DB) error {
	if d.conn == nil {
		return fmt.Errorf("%w: sqlite conn pool must not be nil", ports.ErrInvalidInput)
	}
	db.ConnPool = d.conn
	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{})

	// SQLite does not support SELECT ... FOR UPDATE; drop locking clauses cleanly.
	db.ClauseBuilders["FOR"] = func(_ clause.Clause, _ clause.Builder) {}

	// SQLite requires LIMIT -1 when OFFSET is present without a LIMIT.
	db.ClauseBuilders["LIMIT"] = func(c clause.Clause, builder clause.Builder) {
		limit, ok := c.Expression.(clause.Limit)
		if !ok {
			return
		}
		var lmt = -1
		if limit.Limit != nil && *limit.Limit >= 0 {
			lmt = *limit.Limit
		}
		if lmt >= 0 || limit.Offset > 0 {
			_, _ = builder.WriteString("LIMIT ")
			_, _ = builder.WriteString(strconv.Itoa(lmt))
		}
		if limit.Offset > 0 {
			_, _ = builder.WriteString(" OFFSET ")
			_, _ = builder.WriteString(strconv.Itoa(limit.Offset))
		}
	}

	return nil
}

type sqliteMigrator struct {
	migrator.Migrator
}

func (d *sqliteDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return sqliteMigrator{
		migrator.Migrator{
			Config: migrator.Config{
				DB:        db,
				Dialector: d,
			},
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

func (d *sqliteDialector) DefaultValueOf(_ *schema.Field) clause.Expression {
	return clause.Expr{SQL: "NULL"}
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
	return gormlogger.ExplainSQL(sqlStr, nil, `'`, vars...)
}

func (d *sqliteDialector) Translate(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return gorm.ErrDuplicatedKey
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return gorm.ErrForeignKeyViolated
		}
	}
	return err
}

func (d *sqliteDialector) SavePoint(tx *gorm.DB, name string) error {
	if !validSavepointRe.MatchString(name) {
		return fmt.Errorf("%w: invalid savepoint name", ports.ErrInvalidInput)
	}
	return tx.Exec(`SAVEPOINT "` + name + `"`).Error
}

func (d *sqliteDialector) RollbackTo(tx *gorm.DB, name string) error {
	if !validSavepointRe.MatchString(name) {
		return fmt.Errorf("%w: invalid savepoint name", ports.ErrInvalidInput)
	}
	return tx.Exec(`ROLLBACK TO SAVEPOINT "` + name + `"`).Error
}

// sqliteCloudOnlyTablesDDL mirrors the four cloud-only tables from
// db/migrations/0002_devices_sync.sql (device_links, device_events, bot_leases,
// blobs) for pure-Go SQLite dialect testing alongside db/migrations/bot/0001_bot.sql
// (which already creates devices and commands). Every statement is idempotent.
var sqliteCloudOnlyTablesDDL = []string{
	`CREATE TABLE IF NOT EXISTS device_links (
  device_code TEXT NOT NULL,
  user_code TEXT NOT NULL UNIQUE,
  public_key BLOB NOT NULL,
  account_id TEXT,
  approved_by TEXT,
  expires_at DATETIME NOT NULL,
  PRIMARY KEY (device_code)
)`,
	`CREATE TABLE IF NOT EXISTS device_events (
  device_id TEXT NOT NULL REFERENCES devices(id),
  seq INTEGER NOT NULL,
  account_id TEXT NOT NULL,
  fence INTEGER NOT NULL,
  type TEXT NOT NULL,
  payload TEXT NOT NULL,
  received_at DATETIME NOT NULL,
  PRIMARY KEY (device_id, seq)
)`,
	`CREATE INDEX IF NOT EXISTS idx_device_events_type ON device_events (type)`,
	`CREATE INDEX IF NOT EXISTS idx_device_events_account ON device_events (account_id)`,
	`CREATE TABLE IF NOT EXISTS bot_leases (
  bot_id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  device_id TEXT NOT NULL REFERENCES devices(id),
  fence INTEGER NOT NULL,
  expires_at DATETIME NOT NULL,
  PRIMARY KEY (bot_id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_bot_leases_account ON bot_leases (account_id)`,
	`CREATE TABLE IF NOT EXISTS blobs (
  sha256 TEXT NOT NULL,
  account_id TEXT NOT NULL,
  size INTEGER NOT NULL,
  content_type TEXT,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (sha256, account_id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_blobs_account ON blobs (account_id)`,
}

// MigrateSQLiteCloudTables idempotently creates the four cloud-only 0002 tables
// (device_links, device_events, bot_leases, blobs) and CR-035 device attribution
// columns in a SQLite database after db.BotMigrations() (0001_bot.sql) has
// created devices and commands.
func MigrateSQLiteCloudTables(ctx context.Context, sqlDB *sql.DB) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if sqlDB == nil {
		return fmt.Errorf("%w: sqlDB must not be nil", ports.ErrInvalidInput)
	}
	for _, stmt := range sqliteCloudOnlyTablesDDL {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("devices: sqlite cloud table ddl: %w", err)
		}
	}
	if err := ensureSQLiteDeviceAttributionColumns(ctx, sqlDB); err != nil {
		return err
	}
	return nil
}

func ensureSQLiteDeviceAttributionColumns(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return nil
	}
	rows, err := sqlDB.QueryContext(ctx, `PRAGMA table_info(devices)`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	have := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if scanErr := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); scanErr != nil {
			return nil
		}
		have[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if len(have) == 0 {
		return nil
	}
	if !have["created_by_user_id"] {
		if _, err := sqlDB.ExecContext(ctx, `ALTER TABLE devices ADD COLUMN created_by_user_id TEXT`); err != nil {
			return fmt.Errorf("devices: add sqlite created_by_user_id: %w", err)
		}
	}
	if !have["run_by_user_id"] {
		if _, err := sqlDB.ExecContext(ctx, `ALTER TABLE devices ADD COLUMN run_by_user_id TEXT`); err != nil {
			return fmt.Errorf("devices: add sqlite run_by_user_id: %w", err)
		}
	}
	_, _ = sqlDB.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_devices_created_by ON devices (account_id, created_by_user_id)`)
	_, _ = sqlDB.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_devices_run_by ON devices (account_id, run_by_user_id)`)
	return nil
}
