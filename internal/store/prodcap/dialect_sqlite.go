// Package prodcap implements dual-dialect (PostgreSQL 17 + pure-Go SQLite)
// GORM repositories for CR-009 product capabilities (db/migrations/0013_product_capabilities.sql
// and db/migrations/bot/0005_product_capabilities.sql).
package prodcap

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
	_ "modernc.org/sqlite" // Pure-Go SQLite driver (zero CGO, D-040).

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
			return fmt.Errorf("prodcap: open sqlite: %w", err)
		}
		ownedConn = conn
		db.ConnPool = conn
	}

	var version string
	if err := db.ConnPool.QueryRowContext(context.Background(), "SELECT sqlite_version()").Scan(&version); err != nil {
		if ownedConn != nil {
			_ = ownedConn.Close()
		}
		return fmt.Errorf("prodcap: probe sqlite version: %w", err)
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

// sqliteCloudTablesDDL mirrors the two global cloud tables from
// db/migrations/0013_product_capabilities.sql (`client_version_policies`,
// `known_connector_directory`) so SQLite unit and conformance suites run
// identically to PostgreSQL 17.
const sqliteCloudTablesDDL = `
CREATE TABLE IF NOT EXISTS client_version_policies (
  platform TEXT NOT NULL CHECK (platform IN ('macos', 'windows', 'linux', 'ios', 'android', 'web', 'hugod')),
  min_supported_version TEXT NOT NULL,
  recommended_version TEXT NOT NULL,
  force_update BOOLEAN NOT NULL DEFAULT 0,
  update_url TEXT NOT NULL,
  release_notes_url TEXT,
  message TEXT,
  updated_by TEXT NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (platform)
);

CREATE TABLE IF NOT EXISTS known_connector_directory (
  id TEXT NOT NULL,
  domain_pattern TEXT NOT NULL,
  vendor_name TEXT NOT NULL,
  connector_kind TEXT NOT NULL CHECK (connector_kind IN ('mcp', 'openapi', 'a2a', 'top20')),
  endpoint_url TEXT NOT NULL,
  transport TEXT NOT NULL CHECK (transport IN ('streamable_http', 'sse', 'stdio')),
  auth_method TEXT NOT NULL CHECK (auth_method IN ('oauth21', 'api_key', 'oidc', 'none')),
  trust_tier TEXT NOT NULL CHECK (trust_tier IN ('verified_first_party', 'verified_vendor', 'community')),
  capabilities TEXT NOT NULL DEFAULT '[]',
  signature TEXT NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS idx_known_connector_directory_domain ON known_connector_directory (domain_pattern);
CREATE INDEX IF NOT EXISTS idx_known_connector_directory_trust ON known_connector_directory (trust_tier);
`

// ApplySQLiteCloudTables idempotently creates the global cloud-only 0013 tables
// (`client_version_policies`, `known_connector_directory`) on a SQLite database
// after db.BotMigrations() has run.
func ApplySQLiteCloudTables(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("prodcap: nil sqlite db")
	}
	if _, err := sqlDB.ExecContext(ctx, sqliteCloudTablesDDL); err != nil {
		return fmt.Errorf("prodcap: apply sqlite cloud tables: %w", err)
	}
	return nil
}

// MigrateSQLite applies db.BotMigrations() followed by ApplySQLiteCloudTables.
func MigrateSQLite(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("prodcap: nil sqlite db")
	}
	runner, err := migrate.NewBot(sqlDB)
	if err != nil {
		return fmt.Errorf("prodcap: create bot migrator: %w", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		return fmt.Errorf("prodcap: run bot migrations: %w", err)
	}
	return ApplySQLiteCloudTables(ctx, sqlDB)
}
