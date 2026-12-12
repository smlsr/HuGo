package capabilities

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	_ "modernc.org/sqlite" // Pure-Go SQLite driver (no CGO, avoids duplicate "sqlite" driver registration; D-040).

	"github.com/hugo-ai/hugo/internal/store/migrate"
)

// Dialect identifies the backing SQL engine for Store.
type Dialect string

const (
	// DialectPostgres targets PostgreSQL 17 via pgx/v5/stdlib (cloud store).
	DialectPostgres Dialect = "postgres"
	// DialectSQLite targets pure-Go SQLite via modernc.org/sqlite (bot store & tests).
	DialectSQLite Dialect = "sqlite"
)

const sqliteDriverName = "sqlite"

const (
	sqliteErrForeignKey = 787  // SQLITE_CONSTRAINT_FOREIGNKEY
	sqliteErrPrimaryKey = 1555 // SQLITE_CONSTRAINT_PRIMARYKEY
	sqliteErrUnique     = 2067 // SQLITE_CONSTRAINT_UNIQUE
)

// sqliteDialector is a pure-Go GORM Dialector + ErrorTranslator +
// SavePointerDialectorInterface over modernc.org/sqlite (D-040).
type sqliteDialector struct {
	DSN  string
	Conn gorm.ConnPool
}

var (
	_ gorm.Dialector                     = (*sqliteDialector)(nil)
	_ gorm.ErrorTranslator               = (*sqliteDialector)(nil)
	_ gorm.SavePointerDialectorInterface = (*sqliteDialector)(nil)
)

func (d sqliteDialector) Name() string {
	return string(DialectSQLite)
}

func (d sqliteDialector) Initialize(db *gorm.DB) error {
	var ownedConn *sql.DB
	if d.Conn != nil {
		db.ConnPool = d.Conn
	} else {
		conn, err := sql.Open(sqliteDriverName, d.DSN)
		if err != nil {
			return fmt.Errorf("capabilities: open sqlite: %w", err)
		}
		ownedConn = conn
		db.ConnPool = conn
	}

	var version string
	if err := db.ConnPool.QueryRowContext(context.Background(), "SELECT sqlite_version()").Scan(&version); err != nil {
		if ownedConn != nil {
			_ = ownedConn.Close()
		}
		return fmt.Errorf("capabilities: probe sqlite version: %w", err)
	}

	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
		CreateClauses:        []string{"INSERT", "VALUES", "ON CONFLICT", "RETURNING"},
		UpdateClauses:        []string{"UPDATE", "SET", "FROM", "WHERE", "RETURNING"},
		DeleteClauses:        []string{"DELETE", "FROM", "WHERE", "RETURNING"},
		LastInsertIDReversed: true,
	})

	for k, v := range d.ClauseBuilders() {
		if _, ok := db.ClauseBuilders[k]; !ok {
			db.ClauseBuilders[k] = v
		}
	}
	return nil
}

func (d sqliteDialector) ClauseBuilders() map[string]clause.ClauseBuilder {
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
					builder.WriteString("LIMIT ")
					builder.WriteString(strconv.Itoa(lmt))
				}
				if limit.Offset > 0 {
					builder.WriteString(" OFFSET ")
					builder.WriteString(strconv.Itoa(limit.Offset))
				}
			}
		},
		"FOR": func(c clause.Clause, builder clause.Builder) {
			if _, ok := c.Expression.(clause.Locking); ok {
				return
			}
			c.Build(builder)
		},
	}
}

func (d sqliteDialector) DefaultValueOf(field *schema.Field) clause.Expression {
	if field.AutoIncrement {
		return clause.Expr{SQL: "NULL"}
	}
	return clause.Expr{SQL: "DEFAULT"}
}

func (d sqliteDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return migrator.Migrator{Config: migrator.Config{
		DB:                          db,
		Dialector:                   d,
		CreateIndexAfterCreateTable: true,
	}}
}

func (d sqliteDialector) BindVarTo(writer clause.Writer, _ *gorm.Statement, _ any) {
	writer.WriteByte('?')
}

func (d sqliteDialector) QuoteTo(writer clause.Writer, str string) {
	parts := strings.Split(str, ".")
	for i, part := range parts {
		if i > 0 {
			writer.WriteByte('.')
		}
		if part == "*" {
			writer.WriteByte('*')
			continue
		}
		writer.WriteByte('"')
		writer.WriteString(strings.ReplaceAll(part, `"`, `""`))
		writer.WriteByte('"')
	}
}

func (d sqliteDialector) Explain(sqlStr string, vars ...any) string {
	return logger.ExplainSQL(sqlStr, nil, `"`, vars...)
}

func (d sqliteDialector) DataTypeOf(field *schema.Field) string {
	switch field.DataType {
	case schema.Bool:
		return "boolean"
	case schema.Int, schema.Uint:
		if field.AutoIncrement {
			return "integer PRIMARY KEY AUTOINCREMENT"
		}
		return "integer"
	case schema.Float:
		return "real"
	case schema.String:
		return "text"
	case schema.Time:
		if val, ok := field.TagSettings["TYPE"]; ok {
			return val
		}
		return "datetime"
	case schema.Bytes:
		return "blob"
	default:
		return string(field.DataType)
	}
}

func (d sqliteDialector) SavePoint(tx *gorm.DB, name string) error {
	return tx.Exec(`SAVEPOINT "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Error
}

func (d sqliteDialector) RollbackTo(tx *gorm.DB, name string) error {
	return tx.Exec(`ROLLBACK TO SAVEPOINT "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Error
}

func (d sqliteDialector) Translate(err error) error {
	if err == nil {
		return nil
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		switch coded.Code() {
		case sqliteErrPrimaryKey, sqliteErrUnique:
			return fmt.Errorf("%w: %w", gorm.ErrDuplicatedKey, err)
		case sqliteErrForeignKey:
			return fmt.Errorf("%w: %w", gorm.ErrForeignKeyViolated, err)
		}
	}
	return err
}

// sqliteCloudTablesDDL mirrors the cloud-only tenant tables from
// db/migrations/0009_capabilities.sql (`credentials`, `credential_grants`) so
// SQLite conformance suites and local/unit tests run identically to Postgres 17.
const sqliteCloudTablesDDL = `
CREATE TABLE IF NOT EXISTS credentials (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  scope TEXT NOT NULL,
  owner_user_id TEXT,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  site_patterns TEXT NOT NULL,
  username_hint TEXT,
  ciphertext BLOB NOT NULL,
  dek_wrapped BLOB NOT NULL,
  key_version TEXT NOT NULL,
  allowed_tools TEXT NOT NULL,
  created_by TEXT NOT NULL,
  rotated_at DATETIME,
  last_used_at DATETIME,
  revoked_at DATETIME,
  version INTEGER NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_credentials_account ON credentials (account_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_credentials_account_name_active ON credentials (account_id, name) WHERE revoked_at IS NULL;

CREATE TABLE IF NOT EXISTS credential_grants (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  credential_id TEXT NOT NULL REFERENCES credentials(id),
  bot_id TEXT NOT NULL REFERENCES bots(id),
  granted_by TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id),
  UNIQUE (credential_id, bot_id)
);
CREATE INDEX IF NOT EXISTS idx_credential_grants_account ON credential_grants (account_id);
CREATE INDEX IF NOT EXISTS idx_credential_grants_credential_id ON credential_grants (credential_id);
CREATE INDEX IF NOT EXISTS idx_credential_grants_bot_id ON credential_grants (bot_id);
`

// ApplySQLiteCloudTables idempotently creates the cloud-only capability tables
// (`credentials`, `credential_grants`) on a SQLite database after
// db.BotMigrations() has run.
func ApplySQLiteCloudTables(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("capabilities: nil sqlite db")
	}
	if _, err := sqlDB.ExecContext(ctx, sqliteCloudTablesDDL); err != nil {
		return fmt.Errorf("capabilities: apply sqlite cloud tables: %w", err)
	}
	return nil
}

// MigrateSQLite applies db.BotMigrations() (0001_bot.sql + 0002_capabilities.sql)
// followed by ApplySQLiteCloudTables on sqlDB.
func MigrateSQLite(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("capabilities: nil sqlite db")
	}
	runner, err := migrate.NewBot(sqlDB)
	if err != nil {
		return fmt.Errorf("capabilities: create bot migrator: %w", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		return fmt.Errorf("capabilities: run bot migrations: %w", err)
	}
	return ApplySQLiteCloudTables(ctx, sqlDB)
}
