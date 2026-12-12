package seed

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

const redactedPostgresDSN = "[REDACTED-DSN]"

var sqlStateRe = regexp.MustCompile(`^[0-9A-Z]{5}$`)

type pgTxContextKey struct{}

type pgColumnMeta struct {
	name       string
	typeName   string
	notNull    bool
	hasDefault bool
	isPK       bool
}

// PostgresStore implements Store directly against a migrated PostgreSQL 17
// database using parameterized natural-key upserts with database-side
// IS DISTINCT FROM change detection so unchanged rows report 0 changes.
type PostgresStore struct {
	db          *sql.DB
	ownsDB      bool
	cacheMu     sync.RWMutex
	columnCache map[string]map[string]pgColumnMeta
}

// NewPostgresStore wraps an existing Postgres *sql.DB as a seed Store.
// Calling Close on a store created with NewPostgresStore does not close db.
func NewPostgresStore(db *sql.DB) (*PostgresStore, error) {
	if db == nil {
		return nil, errors.New("seed: sql.DB must not be nil")
	}
	return &PostgresStore{
		db:          db,
		ownsDB:      false,
		columnCache: make(map[string]map[string]pgColumnMeta),
	}, nil
}

// OpenPostgresStore validates dsn with pgx.ParseConfig, opens and pings
// Postgres, and returns an owning *PostgresStore. Errors label the DSN only
// with a redacted Postgres form and classify driver errors into fixed text
// without echoing raw driver messages or credentials.
func OpenPostgresStore(ctx context.Context, dsn string) (*PostgresStore, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, errors.New("seed: postgres dsn must not be empty")
	}
	connCfg, parseErr := pgx.ParseConfig(trimmed)
	if parseErr != nil {
		return nil, fmt.Errorf("seed: invalid postgres dsn (%s): invalid configuration", redactedPostgresDSN)
	}
	label := safePostgresLabel(trimmed)
	sqlDB := stdlib.OpenDB(*connCfg)
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("seed: connect postgres (%s): %w", label, classifyConnError(err))
	}
	return &PostgresStore{
		db:          sqlDB,
		ownsDB:      true,
		columnCache: make(map[string]map[string]pgColumnMeta),
	}, nil
}

// Close releases the underlying *sql.DB when opened by OpenPostgresStore.
func (s *PostgresStore) Close() error {
	if s == nil || !s.ownsDB || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// AfterSeed reconciles Casbin policy (`p`) rows from config/casbin/policy.csv
// and grouping (`g`) rows from `grants` whenever a seed run applied a manifest
// containing the `grants` entity. Both operations are idempotent and leave
// `report.RowsChanged` at 0 on an unchanged second run.
func (s *PostgresStore) AfterSeed(ctx context.Context, report Report) error {
	if s == nil || s.db == nil {
		return nil
	}
	seededGrants := false
	for _, m := range report.Manifests {
		if slices.Contains(m.Entities, "grants") {
			seededGrants = true
			break
		}
	}
	if !seededGrants {
		return nil
	}
	if _, err := authzload.LoadDefault(ctx, s.db, authzload.DialectPostgres); err != nil {
		return fmt.Errorf("seed: load casbin policy rows: %w", err)
	}
	if _, err := authzgrants.BackfillSQL(ctx, s.db, corestore.DialectPostgres); err != nil {
		return fmt.Errorf("seed: backfill casbin g rows: %w", err)
	}
	return nil
}

// InTx runs fn inside a single PostgreSQL transaction, committing on nil error
// and rolling back on error or panic.
func (s *PostgresStore) InTx(ctx context.Context, fn func(ctx context.Context) error) (retErr error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", classifyConnError(err))
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if retErr != nil {
			_ = tx.Rollback()
		}
	}()
	txCtx := context.WithValue(ctx, pgTxContextKey{}, tx)
	if err := fn(txCtx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", classifyConnError(err))
	}
	return nil
}

type sqlExecQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *PostgresStore) querier(ctx context.Context) sqlExecQuerier {
	if tx, ok := ctx.Value(pgTxContextKey{}).(*sql.Tx); ok && tx != nil {
		return tx
	}
	return s.db
}

// Reset deletes all rows from entity and any transitive FK-referencing child
// tables in leaf-first topological order inside the active transaction, never
// touching schema_migrations or goose_db_version.
func (s *PostgresStore) Reset(ctx context.Context, entity string, _ bool) (int, error) {
	if !validSQLIdentRe.MatchString(entity) || entity == "schema_migrations" || entity == "goose_db_version" {
		return 0, fmt.Errorf("%w: invalid table name %q", ErrInvalidManifest, entity)
	}
	if _, err := s.loadTableColumns(ctx, entity); err != nil {
		return 0, err
	}
	tables, err := s.dependentTablesLeafFirst(ctx, entity)
	if err != nil {
		return 0, err
	}
	totalDeleted := 0
	for _, tbl := range tables {
		q := fmt.Sprintf("DELETE FROM %s", quoteIdent(tbl))
		res, err := s.querier(ctx).ExecContext(ctx, q)
		if err != nil {
			return totalDeleted, fmt.Errorf("delete from %s: %w", tbl, classifyConnError(err))
		}
		if n, err := res.RowsAffected(); err == nil {
			totalDeleted += int(n)
		}
	}
	return totalDeleted, nil
}

// dependentTablesLeafFirst queries pg_constraint for foreign keys in the
// current schema and returns all transitive FK-referencing child tables of
// target followed by target itself in leaf-first topological order. Self-edges
// are ignored so self-referencing tables delete cleanly in a single statement,
// and schema_migrations is never included.
func (s *PostgresStore) dependentTablesLeafFirst(ctx context.Context, target string) ([]string, error) {
	const q = `
SELECT DISTINCT child.relname, parent.relname
FROM pg_catalog.pg_constraint con
JOIN pg_catalog.pg_class child ON child.oid = con.conrelid
JOIN pg_catalog.pg_namespace cn ON cn.oid = child.relnamespace
JOIN pg_catalog.pg_class parent ON parent.oid = con.confrelid
JOIN pg_catalog.pg_namespace pn ON pn.oid = parent.relnamespace
WHERE con.contype = 'f'
  AND (current_schema() IS NULL OR cn.nspname = current_schema())
  AND (current_schema() IS NULL OR pn.nspname = current_schema())
  AND child.relname NOT IN ('schema_migrations', 'goose_db_version')
  AND parent.relname NOT IN ('schema_migrations', 'goose_db_version')
ORDER BY child.relname, parent.relname`

	rows, err := s.querier(ctx).QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("inspect foreign keys for %s: %w", target, classifyConnError(err))
	}
	defer rows.Close()

	childrenOf := make(map[string][]string)
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			return nil, fmt.Errorf("scan foreign keys for %s: %w", target, classifyConnError(err))
		}
		if child == parent || !validSQLIdentRe.MatchString(child) || !validSQLIdentRe.MatchString(parent) {
			continue
		}
		childrenOf[parent] = append(childrenOf[parent], child)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate foreign keys for %s: %w", target, classifyConnError(err))
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int)
	var order []string
	var dfs func(table string)
	dfs = func(table string) {
		state[table] = visiting
		for _, child := range childrenOf[table] {
			if state[child] == unvisited {
				dfs(child)
			}
		}
		state[table] = visited
		order = append(order, table)
	}
	dfs(target)
	return order, nil
}

// Upsert inserts or updates record in section.Entity matched by
// section.NaturalKey. It returns changed=false when an existing row matches all
// provided columns (including semantic JSONB and timestamptz equality).
func (s *PostgresStore) Upsert(ctx context.Context, section Section, record Record) (bool, error) {
	if !validSQLIdentRe.MatchString(section.Entity) {
		return false, fmt.Errorf("%w: invalid table name %q", ErrInvalidManifest, section.Entity)
	}
	colsMeta, err := s.loadTableColumns(ctx, section.Entity)
	if err != nil {
		return false, err
	}

	for col := range record {
		if _, ok := colsMeta[col]; !ok {
			return false, fmt.Errorf("%w: table %s has no column %q", ErrInvalidManifest, section.Entity, col)
		}
	}
	for _, nk := range section.NaturalKey {
		if _, ok := colsMeta[nk]; !ok {
			return false, fmt.Errorf("%w: table %s has no natural_key column %q", ErrInvalidManifest, section.Entity, nk)
		}
	}

	// Build natural-key WHERE clause using IS NOT DISTINCT FROM so NULL key
	// parts (e.g. casbin_rule.v5) match accurately.
	whereClauses := make([]string, 0, len(section.NaturalKey))
	whereArgs := make([]any, 0, len(section.NaturalKey))
	for i, nk := range section.NaturalKey {
		meta := colsMeta[nk]
		val, convErr := convertForPostgres(record[nk], meta.typeName)
		if convErr != nil {
			return false, fmt.Errorf("column %s.%s: %w", section.Entity, nk, convErr)
		}
		whereClauses = append(whereClauses, fmt.Sprintf("%s IS NOT DISTINCT FROM %s", quoteIdent(nk), pgPlaceholder(i+1, meta.typeName)))
		whereArgs = append(whereArgs, val)
	}

	existsQuery := fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE %s)", quoteIdent(section.Entity), strings.Join(whereClauses, " AND "))
	var exists bool
	if err := s.querier(ctx).QueryRowContext(ctx, existsQuery, whereArgs...).Scan(&exists); err != nil {
		return false, fmt.Errorf("lookup %s: %w", section.Entity, classifyConnError(err))
	}

	if !exists {
		return s.insertRecord(ctx, section, record, colsMeta)
	}

	nkSet := make(map[string]bool, len(section.NaturalKey))
	for _, nk := range section.NaturalKey {
		nkSet[nk] = true
	}

	updateCols := make([]string, 0, len(record))
	for col := range record {
		if nkSet[col] {
			continue
		}
		updateCols = append(updateCols, col)
	}
	if len(updateCols) == 0 {
		return false, nil
	}
	slices.Sort(updateCols)

	setClauses := make([]string, 0, len(updateCols))
	diffClauses := make([]string, 0, len(updateCols))
	args := make([]any, 0, len(updateCols)+len(section.NaturalKey))

	argIdx := 1
	for _, col := range updateCols {
		meta := colsMeta[col]
		val, convErr := convertForPostgres(record[col], meta.typeName)
		if convErr != nil {
			return false, fmt.Errorf("column %s.%s: %w", section.Entity, col, convErr)
		}
		ph := pgPlaceholder(argIdx, meta.typeName)
		setClauses = append(setClauses, fmt.Sprintf("%s = %s", quoteIdent(col), ph))
		diffClauses = append(diffClauses, fmt.Sprintf("%s IS DISTINCT FROM %s", quoteIdent(col), ph))
		args = append(args, val)
		argIdx++
	}

	updateWhere := make([]string, 0, len(section.NaturalKey))
	for i, nk := range section.NaturalKey {
		meta := colsMeta[nk]
		updateWhere = append(updateWhere, fmt.Sprintf("%s IS NOT DISTINCT FROM %s", quoteIdent(nk), pgPlaceholder(argIdx, meta.typeName)))
		args = append(args, whereArgs[i])
		argIdx++
	}

	updateQuery := fmt.Sprintf(
		"UPDATE %s SET %s WHERE %s AND (%s)",
		quoteIdent(section.Entity),
		strings.Join(setClauses, ", "),
		strings.Join(updateWhere, " AND "),
		strings.Join(diffClauses, " OR "),
	)
	res, err := s.querier(ctx).ExecContext(ctx, updateQuery, args...)
	if err != nil {
		return false, fmt.Errorf("update %s: %w", section.Entity, classifyConnError(err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, nil
	}
	return affected > 0, nil
}

func (s *PostgresStore) insertRecord(ctx context.Context, section Section, record Record, colsMeta map[string]pgColumnMeta) (bool, error) {
	insertMap := make(Record, len(record)+1)
	maps.Copy(insertMap, record)
	// If the table has a char(26) ULID primary key named "id" with no default
	// and the manifest omitted "id", derive a deterministic ULID from the
	// entity and natural key so inserts stay reproducible.
	if idMeta, ok := colsMeta["id"]; ok && idMeta.isPK && !idMeta.hasDefault && idMeta.typeName == "bpchar" {
		if _, hasID := insertMap["id"]; !hasID {
			insertMap["id"] = DeterministicULID(section.Entity, section.NaturalKey, record)
		}
	}

	cols := make([]string, 0, len(insertMap))
	for col := range insertMap {
		cols = append(cols, col)
	}
	slices.Sort(cols)

	quotedCols := make([]string, 0, len(cols))
	placeholders := make([]string, 0, len(cols))
	args := make([]any, 0, len(cols))
	for i, col := range cols {
		meta := colsMeta[col]
		val, convErr := convertForPostgres(insertMap[col], meta.typeName)
		if convErr != nil {
			return false, fmt.Errorf("column %s.%s: %w", section.Entity, col, convErr)
		}
		quotedCols = append(quotedCols, quoteIdent(col))
		placeholders = append(placeholders, pgPlaceholder(i+1, meta.typeName))
		args = append(args, val)
	}

	q := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s)",
		quoteIdent(section.Entity),
		strings.Join(quotedCols, ", "),
		strings.Join(placeholders, ", "),
	)
	if _, err := s.querier(ctx).ExecContext(ctx, q, args...); err != nil {
		return false, fmt.Errorf("insert %s: %w", section.Entity, classifyConnError(err))
	}
	return true, nil
}

func (s *PostgresStore) loadTableColumns(ctx context.Context, table string) (map[string]pgColumnMeta, error) {
	s.cacheMu.RLock()
	cached, ok := s.columnCache[table]
	s.cacheMu.RUnlock()
	if ok {
		return cached, nil
	}
	const q = `
SELECT
	a.attname,
	t.typname,
	a.attnotnull,
	a.atthasdef,
	COALESCE(i.indisprimary, false)
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
LEFT JOIN pg_catalog.pg_index i ON i.indrelid = c.oid AND i.indisprimary AND a.attnum = ANY(i.indkey)
WHERE (current_schema() IS NULL OR n.nspname = current_schema())
  AND c.relname = $1
  AND a.attnum > 0
  AND NOT a.attisdropped
ORDER BY a.attnum`

	rows, err := s.querier(ctx).QueryContext(ctx, q, table)
	if err != nil {
		return nil, fmt.Errorf("inspect table %s: %w", table, classifyConnError(err))
	}
	defer rows.Close()

	cols := make(map[string]pgColumnMeta)
	for rows.Next() {
		var m pgColumnMeta
		if err := rows.Scan(&m.name, &m.typeName, &m.notNull, &m.hasDefault, &m.isPK); err != nil {
			return nil, fmt.Errorf("scan table %s metadata: %w", table, classifyConnError(err))
		}
		cols[m.name] = m
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate table %s metadata: %w", table, classifyConnError(err))
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("%w: table %q does not exist in current schema (run make migrate first)", ErrInvalidManifest, table)
	}
	s.cacheMu.Lock()
	s.columnCache[table] = cols
	s.cacheMu.Unlock()
	return cols, nil
}

func quoteIdent(ident string) string {
	return `"` + ident + `"`
}

func pgPlaceholder(idx int, typeName string) string {
	p := "$" + strconv.Itoa(idx)
	switch typeName {
	case "jsonb":
		return p + "::jsonb"
	case "timestamptz":
		return p + "::timestamptz"
	case "bytea":
		return p + "::bytea"
	case "bool":
		return p + "::boolean"
	case "int8":
		return p + "::bigint"
	case "int4":
		return p + "::integer"
	default:
		return p
	}
}

func convertForPostgres(v any, typeName string) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch typeName {
	case "jsonb":
		b, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("marshal jsonb: %w", err)
		}
		return string(b), nil
	case "bytea":
		switch tv := v.(type) {
		case []byte:
			return tv, nil
		case string:
			if rest, ok := strings.CutPrefix(tv, "base64:"); ok {
				decoded, err := base64.StdEncoding.DecodeString(rest)
				if err != nil {
					return nil, fmt.Errorf("decode base64 bytea: %w", err)
				}
				return decoded, nil
			}
			if rest, ok := strings.CutPrefix(tv, "hex:"); ok {
				decoded, err := hex.DecodeString(rest)
				if err != nil {
					return nil, fmt.Errorf("decode hex bytea: %w", err)
				}
				return decoded, nil
			}
			return []byte(tv), nil
		default:
			return nil, fmt.Errorf("unsupported bytea value type %T", v)
		}
	case "timestamptz":
		switch tv := v.(type) {
		case time.Time:
			return tv.UTC(), nil
		case string:
			for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05"} {
				if parsed, err := time.Parse(layout, tv); err == nil {
					return parsed.UTC(), nil
				}
			}
			return nil, fmt.Errorf("invalid timestamp value")
		default:
			return nil, fmt.Errorf("unsupported timestamptz value type %T", v)
		}
	case "int8", "int4":
		switch tv := v.(type) {
		case int:
			return int64(tv), nil
		case int64:
			return tv, nil
		case uint64:
			return int64(tv), nil
		case float64:
			return int64(tv), nil
		default:
			return v, nil
		}
	default:
		return v, nil
	}
}

// safePostgresLabel returns the canonical redacted Postgres DSN when pgconn
// accepts it, and fails closed to "[REDACTED-DSN]" otherwise so non-Postgres
// strings never fall into SQLite path matching.
func safePostgresLabel(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if _, err := pgconn.ParseConfig(trimmed); err != nil {
		return redactedPostgresDSN
	}
	label := migrate.RedactDSN(trimmed)
	if !strings.HasPrefix(label, "postgres://") {
		return redactedPostgresDSN
	}
	return label
}

type connError struct {
	msg      string
	sentinel error
}

func (e *connError) Error() string { return e.msg }
func (e *connError) Unwrap() error { return e.sentinel }

// classifyConnError maps driver and network errors to static descriptions
// without ever reading err.Error(), so DSN credentials or server details cannot
// leak into logs or stderr.
func classifyConnError(err error) error {
	if err == nil {
		return nil
	}
	var (
		pgErr  *pgconn.PgError
		dnsErr *net.DNSError
		opErr  *net.OpError
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &connError{msg: "connection timed out", sentinel: context.DeadlineExceeded}
	case errors.Is(err, context.Canceled):
		return &connError{msg: "connection canceled", sentinel: context.Canceled}
	case errors.As(err, &pgErr):
		return &connError{msg: "postgres server error (SQLSTATE " + safeSQLState(pgErr.Code) + ")"}
	case errors.As(err, &dnsErr):
		return &connError{msg: "dns lookup failed"}
	case errors.As(err, &opErr):
		switch {
		case errors.Is(opErr, syscall.ECONNREFUSED):
			return &connError{msg: "connection refused"}
		case opErr.Timeout():
			return &connError{msg: "network i/o timeout"}
		default:
			return &connError{msg: "network error"}
		}
	case errors.Is(err, fs.ErrNotExist):
		return &connError{msg: "path does not exist"}
	case errors.Is(err, fs.ErrPermission):
		return &connError{msg: "permission denied"}
	default:
		return &connError{msg: "invalid configuration or driver error"}
	}
}

func safeSQLState(code string) string {
	if sqlStateRe.MatchString(code) {
		return code
	}
	return "unknown"
}
