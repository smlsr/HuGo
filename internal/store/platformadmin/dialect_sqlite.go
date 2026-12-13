// Package platformadmin implements dual-dialect (PostgreSQL 17 + pure-Go SQLite)
// GORM repositories for CR-014 Platform Admin control-plane persistence
// (db/migrations/0023_platform_admin.sql, ticket CAP-PLAT-ADMIN-STORE-API).
//
// All platform secrets live exclusively in `platform_secrets` and
// `platform_secret_versions` (`plane = 'platform_managed'`) and are strictly
// isolated from tenant/user BYOK `credentials`.
package platformadmin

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
)

// Dialect identifies the backing SQL engine for Store.
type Dialect string

const (
	// DialectPostgres targets PostgreSQL 17 via pgx/v5/stdlib.
	DialectPostgres Dialect = "postgres"
	// DialectSQLite targets pure-Go SQLite via modernc.org/sqlite.
	DialectSQLite Dialect = "sqlite"
)

const sqliteDriverName = "sqlite"

const (
	sqliteErrCheck      = 275  // SQLITE_CONSTRAINT_CHECK
	sqliteErrForeignKey = 787  // SQLITE_CONSTRAINT_FOREIGNKEY
	sqliteErrPrimaryKey = 1555 // SQLITE_CONSTRAINT_PRIMARYKEY
	sqliteErrTrigger    = 1811 // SQLITE_CONSTRAINT_TRIGGER
	sqliteErrUnique     = 2067 // SQLITE_CONSTRAINT_UNIQUE
)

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
			return fmt.Errorf("platformadmin: open sqlite: %w", err)
		}
		ownedConn = conn
		db.ConnPool = conn
	}

	var version string
	if err := db.ConnPool.QueryRowContext(context.Background(), "SELECT sqlite_version()").Scan(&version); err != nil {
		if ownedConn != nil {
			_ = ownedConn.Close()
		}
		return fmt.Errorf("platformadmin: probe sqlite version: %w", err)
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

// sqliteSchemaDDL mirrors db/migrations/0023_platform_admin.sql for pure-Go
// SQLite tests (CGO_ENABLED=0).
const sqliteSchemaDDL = `
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS platform_admins (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL UNIQUE,
  canonical_role TEXT NOT NULL DEFAULT 'operator' CHECK (canonical_role = 'operator'),
  role_label TEXT NOT NULL DEFAULT 'Platform Admin',
  alias_of TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
  note TEXT NOT NULL DEFAULT '',
  last_active_at DATETIME,
  created_by TEXT NOT NULL DEFAULT 'seed',
  created_at DATETIME NOT NULL,
  updated_by TEXT NOT NULL DEFAULT 'seed',
  updated_at DATETIME NOT NULL,
  revoked_at DATETIME,
  revoked_by TEXT
);
CREATE INDEX IF NOT EXISTS idx_platform_admins_status ON platform_admins (status);
CREATE INDEX IF NOT EXISTS idx_platform_admins_user_id ON platform_admins (user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_platform_admins_active_user_id
  ON platform_admins (user_id)
  WHERE status = 'active' AND user_id <> '';

CREATE TABLE IF NOT EXISTS platform_maintenance (
  id TEXT PRIMARY KEY DEFAULT 'default',
  maintenance_mode BOOLEAN NOT NULL DEFAULT 0,
  drain_state TEXT NOT NULL DEFAULT 'idle' CHECK (drain_state IN ('idle', 'draining', 'drained')),
  cache_state TEXT NOT NULL DEFAULT 'warm' CHECK (cache_state IN ('warm', 'reconciling', 'cold')),
  fleet_version TEXT NOT NULL DEFAULT '0.1.0.0.dev',
  fleet_health TEXT NOT NULL DEFAULT 'ok' CHECK (fleet_health IN ('ok', 'degraded', 'maintenance')),
  reason TEXT NOT NULL DEFAULT '',
  updated_by TEXT NOT NULL DEFAULT 'seed',
  updated_at DATETIME NOT NULL,
  version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1)
);

CREATE TABLE IF NOT EXISTS platform_secrets (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  plane TEXT NOT NULL DEFAULT 'platform_managed' CHECK (plane = 'platform_managed'),
  provider TEXT NOT NULL,
  service TEXT NOT NULL DEFAULT 'bifrost',
  secret_ref TEXT NOT NULL DEFAULT '',
  fingerprint TEXT NOT NULL,
  active_version INTEGER NOT NULL DEFAULT 1 CHECK (active_version >= 1),
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
  health TEXT NOT NULL DEFAULT 'ok' CHECK (health IN ('ok', 'pending_ref', 'revoked')),
  ciphertext BLOB,
  dek_wrapped BLOB,
  kms_key_version TEXT NOT NULL DEFAULT '',
  rotated_at DATETIME,
  revoked_at DATETIME,
  created_by TEXT NOT NULL DEFAULT 'seed',
  updated_by TEXT NOT NULL DEFAULT 'seed',
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_platform_secrets_provider ON platform_secrets (provider);
CREATE INDEX IF NOT EXISTS idx_platform_secrets_service ON platform_secrets (service);
CREATE INDEX IF NOT EXISTS idx_platform_secrets_status ON platform_secrets (status);

CREATE TABLE IF NOT EXISTS platform_secret_versions (
  id TEXT PRIMARY KEY,
  secret_id TEXT NOT NULL REFERENCES platform_secrets (id) ON DELETE CASCADE,
  version_num INTEGER NOT NULL CHECK (version_num >= 1),
  secret_ref TEXT NOT NULL DEFAULT '',
  fingerprint TEXT NOT NULL,
  ciphertext BLOB,
  dek_wrapped BLOB,
  kms_key_version TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'superseded', 'revoked')),
  created_by TEXT NOT NULL DEFAULT 'seed',
  created_at DATETIME NOT NULL,
  revoked_at DATETIME,
  revoked_by TEXT,
  UNIQUE (secret_id, version_num)
);
CREATE INDEX IF NOT EXISTS idx_platform_secret_versions_secret ON platform_secret_versions (secret_id, version_num DESC);

CREATE TABLE IF NOT EXISTS platform_config_revisions (
  id TEXT PRIMARY KEY,
  component TEXT NOT NULL CHECK (component IN ('maintenance', 'otel', 'bifrost')),
  revision INTEGER NOT NULL CHECK (revision >= 1),
  digest TEXT NOT NULL,
  storage_ref TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('draft', 'validated', 'active', 'rolled_back', 'failed')),
  metadata TEXT NOT NULL DEFAULT '{}',
  created_by TEXT NOT NULL DEFAULT 'seed',
  created_at DATETIME NOT NULL,
  applied_at DATETIME,
  UNIQUE (component, revision)
);
CREATE INDEX IF NOT EXISTS idx_platform_config_revisions_component ON platform_config_revisions (component, revision DESC);

CREATE TABLE IF NOT EXISTS platform_admin_audit (
  id TEXT PRIMARY KEY,
  at DATETIME NOT NULL,
  actor TEXT NOT NULL,
  action TEXT NOT NULL,
  resource_type TEXT NOT NULL,
  resource_id TEXT NOT NULL,
  outcome TEXT NOT NULL CHECK (outcome IN ('allow', 'deny', 'error')),
  reason TEXT NOT NULL DEFAULT '',
  metadata TEXT NOT NULL DEFAULT '{}',
  hash_prev TEXT NOT NULL,
  hash TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_platform_admin_audit_at ON platform_admin_audit (at DESC);
CREATE INDEX IF NOT EXISTS idx_platform_admin_audit_resource ON platform_admin_audit (resource_type, resource_id, id DESC);

CREATE TRIGGER IF NOT EXISTS trg_platform_admin_audit_immutable
  BEFORE UPDATE ON platform_admin_audit
BEGIN
  SELECT RAISE(ABORT, 'platform_admin_audit rows are immutable');
END;
`

// ApplySQLiteSchema idempotently applies the SQLite mirror of
// db/migrations/0023_platform_admin.sql to sqlDB.
func ApplySQLiteSchema(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("platformadmin: nil sqlite db")
	}
	if _, err := sqlDB.ExecContext(ctx, sqliteSchemaDDL); err != nil {
		return fmt.Errorf("platformadmin: apply sqlite schema: %w", err)
	}
	return nil
}
