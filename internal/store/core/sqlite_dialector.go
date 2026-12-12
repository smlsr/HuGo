package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	moderncsqlite "modernc.org/sqlite"
)

// SQLiteDriverName is the database/sql driver name registered by
// modernc.org/sqlite (already linked by internal/store/migrate and hugod).
const SQLiteDriverName = "sqlite"

// SQLite extended constraint error codes (https://www.sqlite.org/rescode.html).
const (
	sqliteErrConstraintForeignKey = 787
	sqliteErrConstraintNotNull    = 1299
	sqliteErrConstraintPrimaryKey = 1555
	sqliteErrConstraintUnique     = 2067
	sqliteErrConstraintCheck      = 275
)

var validSavepointRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// SQLiteDialector is a pure-Go (no CGO) GORM dialector backed by
// modernc.org/sqlite. Using modernc.org/sqlite directly avoids the fatal
// sql.Register("sqlite") driver collision caused by github.com/glebarez/sqlite
// alongside internal/store/migrate while preserving static CGO_ENABLED=0 builds.
type SQLiteDialector struct {
	DriverName string
	DSN        string
	Conn       gorm.ConnPool
}

// NewSQLiteDialector returns a pure-Go GORM SQLite dialector for dsn.
func NewSQLiteDialector(dsn string) gorm.Dialector {
	return &SQLiteDialector{
		DriverName: SQLiteDriverName,
		DSN:        dsn,
	}
}

// NewSQLiteDialectorWithConn returns a pure-Go GORM SQLite dialector wrapping
// an existing connection pool (such as *sql.DB).
func NewSQLiteDialectorWithConn(conn gorm.ConnPool) gorm.Dialector {
	return &SQLiteDialector{
		DriverName: SQLiteDriverName,
		Conn:       conn,
	}
}

// Name returns the GORM dialector name.
func (d SQLiteDialector) Name() string {
	return string(DialectSQLite)
}

// Initialize binds the SQLite connection pool and registers SQLite callbacks
// and clause builders on db.
func (d SQLiteDialector) Initialize(db *gorm.DB) error {
	if d.DriverName == "" {
		d.DriverName = SQLiteDriverName
	}

	if d.Conn != nil {
		db.ConnPool = d.Conn
	} else {
		sqlDB, err := openSQLiteDB(context.Background(), d.DSN)
		if err != nil {
			return err
		}
		db.ConnPool = sqlDB
	}

	var version string
	if err := db.ConnPool.QueryRowContext(context.Background(), "SELECT sqlite_version()").Scan(&version); err != nil {
		return fmt.Errorf("core: query sqlite_version: %w", err)
	}

	if compareSemver(version, "3.35.0") >= 0 {
		callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
			CreateClauses:        []string{"INSERT", "VALUES", "ON CONFLICT", "RETURNING"},
			UpdateClauses:        []string{"UPDATE", "SET", "FROM", "WHERE", "RETURNING"},
			DeleteClauses:        []string{"DELETE", "FROM", "WHERE", "RETURNING"},
			LastInsertIDReversed: true,
		})
	} else {
		callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
			LastInsertIDReversed: true,
		})
	}

	for k, v := range d.ClauseBuilders() {
		if _, ok := db.ClauseBuilders[k]; !ok {
			db.ClauseBuilders[k] = v
		}
	}
	return nil
}

// ClauseBuilders registers SQLite-specific INSERT, LIMIT, and FOR builders.
func (d SQLiteDialector) ClauseBuilders() map[string]clause.ClauseBuilder {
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
				// SQLite does not support row-level SELECT ... FOR UPDATE locking.
				return
			}
			c.Build(builder)
		},
	}
}

// DefaultValueOf emits SQLite default column expressions.
func (d SQLiteDialector) DefaultValueOf(field *schema.Field) clause.Expression {
	if field.AutoIncrement {
		return clause.Expr{SQL: "NULL"}
	}
	return clause.Expr{SQL: "DEFAULT"}
}

// Migrator returns a base GORM migrator bound to this dialector.
func (d SQLiteDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return migrator.Migrator{Config: migrator.Config{
		DB:                          db,
		Dialector:                   d,
		CreateIndexAfterCreateTable: true,
	}}
}

// BindVarTo writes SQLite positional placeholders.
func (d SQLiteDialector) BindVarTo(writer clause.Writer, _ *gorm.Statement, _ any) {
	writer.WriteByte('?')
}

// QuoteTo quotes SQLite identifiers using backticks.
func (d SQLiteDialector) QuoteTo(writer clause.Writer, str string) {
	var (
		underQuoted, selfQuoted bool
		continuousBacktick      int8
		shiftDelimiter          int8
	)

	for _, v := range []byte(str) {
		switch v {
		case '`':
			continuousBacktick++
			if continuousBacktick == 2 {
				writer.WriteString("``")
				continuousBacktick = 0
			}
		case '.':
			if continuousBacktick > 0 || !selfQuoted {
				shiftDelimiter = 0
				underQuoted = false
				continuousBacktick = 0
				writer.WriteString("`")
			}
			writer.WriteByte(v)
			continue
		default:
			if shiftDelimiter-continuousBacktick <= 0 && !underQuoted {
				writer.WriteString("`")
				underQuoted = true
				if selfQuoted = continuousBacktick > 0; selfQuoted {
					continuousBacktick--
				}
			}
			for ; continuousBacktick > 0; continuousBacktick-- {
				writer.WriteString("``")
			}
			writer.WriteByte(v)
		}
		shiftDelimiter++
	}

	if continuousBacktick > 0 && !selfQuoted {
		writer.WriteString("``")
	}
	writer.WriteString("`")
}

// Explain formats SQL for debug diagnostics without leaking into production logs.
func (d SQLiteDialector) Explain(sqlStr string, vars ...any) string {
	return logger.ExplainSQL(sqlStr, nil, `"`, vars...)
}

// DataTypeOf maps GORM schema field types to SQLite column affinities.
func (d SQLiteDialector) DataTypeOf(field *schema.Field) string {
	switch field.DataType {
	case schema.Bool:
		return "integer"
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

// SavePoint implements gorm.SavePointerDialectorInterface for nested transactions.
func (d SQLiteDialector) SavePoint(tx *gorm.DB, name string) error {
	if !validSavepointRe.MatchString(name) {
		return fmt.Errorf("core: invalid savepoint name")
	}
	return tx.Exec("SAVEPOINT " + name).Error
}

// RollbackTo implements gorm.SavePointerDialectorInterface for nested transactions.
func (d SQLiteDialector) RollbackTo(tx *gorm.DB, name string) error {
	if !validSavepointRe.MatchString(name) {
		return fmt.Errorf("core: invalid savepoint name")
	}
	return tx.Exec("ROLLBACK TO SAVEPOINT " + name).Error
}

// Translate implements gorm.ErrorTranslator for modernc.org/sqlite errors.
func (d SQLiteDialector) Translate(err error) error {
	if err == nil {
		return nil
	}
	var se *moderncsqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqliteErrConstraintPrimaryKey, sqliteErrConstraintUnique:
			return gorm.ErrDuplicatedKey
		case sqliteErrConstraintForeignKey:
			return gorm.ErrForeignKeyViolated
		}
	}
	return err
}

func openSQLiteDB(ctx context.Context, dsn string) (*sql.DB, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, errors.New("core: sqlite dsn must not be empty")
	}
	sqlDB, err := sql.Open(SQLiteDriverName, trimmed)
	if err != nil {
		return nil, fmt.Errorf("core: open sqlite: %w", err)
	}
	// Single connection guarantees :memory: DBs are shared across queries and
	// prevents SQLITE_BUSY write contention under concurrent test goroutines.
	sqlDB.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	}
	if !isInMemorySQLiteDSN(trimmed) {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL")
	}
	for _, stmt := range pragmas {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("core: apply sqlite pragma %q: %w", stmt, err)
		}
	}
	return sqlDB, nil
}

func isInMemorySQLiteDSN(dsn string) bool {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == ":memory:" {
		return true
	}
	return strings.Contains(strings.ToLower(trimmed), "mode=memory")
}

func compareSemver(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}
