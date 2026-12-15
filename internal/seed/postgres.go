package seed

import (
	"cmp"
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

	casbinconfig "github.com/hugo-ai/hugo/config/casbin"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

const (
	redactedPostgresDSN               = "[REDACTED-DSN]"
	casbinPolicyAdvisoryLockKey       = int64(0x4855474f43415342) // matches internal/authz/load "HUGOCASB"
	casbinGrantsBackfillLockKey       = "hugo:casbin_g_backfill"  // matches internal/authz/grants
	bootstrapAdminAdvisoryLockKey     = "hugo:bootstrap_admin"
	platformAdminAuditAdvisoryLockKey = "hugo:platform_admin:audit" // matches internal/store/platformadmin
)

var sqlStateRe = regexp.MustCompile(`^[0-9A-Z]{5}$`)

type pgTxContextKey struct{}

type pgTxState struct {
	tx          *sql.Tx
	mu          sync.Mutex
	resetTables map[string]bool
}

func (st *pgTxState) markReset(table string) {
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.resetTables == nil {
		st.resetTables = make(map[string]bool)
	}
	st.resetTables[table] = true
	st.mu.Unlock()
}

func (st *pgTxState) wasReset(table string) bool {
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.resetTables[table]
}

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

// ResolveCanonicalCloudOwnerID looks up the active non-.test cloud owner ID
// inside the active seed transaction so TransformRecordForEnv rewrites `.test`
// acme ownership fields to the real database owner ID with zero repeat drift.
func (s *PostgresStore) ResolveCanonicalCloudOwnerID(ctx context.Context, opts RunOptions) (string, error) {
	if s == nil || s.db == nil {
		return "", nil
	}
	state, _ := ctx.Value(pgTxContextKey{}).(*pgTxState)
	if state == nil || state.tx == nil {
		return "", nil
	}
	hasUsers, err := sqlTableExistsTx(ctx, state.tx, true, "users")
	if err != nil {
		return "", classifyAfterSeedError("check users table for cloud owner", err)
	}
	if !hasUsers {
		return "", nil
	}
	ownerID, err := ResolveCanonicalCloudOwnerIDTx(ctx, state.tx, true, opts)
	if err != nil {
		return "", classifyAfterSeedError("resolve canonical cloud owner", err)
	}
	return ownerID, nil
}

// AfterSeed reconciles Casbin policy (`p`) rows from config/casbin/policy.csv
// and grouping (`g`) rows from `grants` atomically inside the active seed
// transaction whenever `grants` was seeded or cleared by a `--reset` FK cascade.
// Both operations are idempotent, leave `p` rows intact across `--reset`, and
// classify all database errors through classifyConnError.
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
	state, _ := ctx.Value(pgTxContextKey{}).(*pgTxState)
	resetGrants := state.wasReset("grants")
	opts := runOptionsFromContext(ctx)
	nonLocalEnv := !googlejitstore.IsLocalOrTestEnv(opts.Env)
	hasBootstrap := nonLocalEnv && ResolveBootstrapAdminPassword(ctx, opts) != ""
	if !seededGrants && !resetGrants && !nonLocalEnv && !hasBootstrap {
		return nil
	}

	runSync := func(txCtx context.Context, tx *sql.Tx) error {
		bootstrapChanged := false
		if hasBootstrap {
			var err error
			bootstrapChanged, err = UpsertBootstrapAdminTx(txCtx, tx, true, opts)
			if err != nil {
				return classifyAfterSeedError("upsert bootstrap admin", err)
			}
		}
		if nonLocalEnv {
			if _, err := ApplyCloudSeedHygieneTx(txCtx, tx, true, opts); err != nil {
				return classifyAfterSeedError("apply cloud seed hygiene", err)
			}
		}
		if !seededGrants && !resetGrants && !bootstrapChanged {
			return nil
		}

		var policyChanged, grantsChanged bool
		if seededGrants {
			var err error
			policyChanged, err = syncCasbinPolicyTx(txCtx, tx)
			if err != nil {
				return classifyAfterSeedError("load casbin policy rows", err)
			}
		}
		var err error
		grantsChanged, err = syncCasbinGrantsTx(txCtx, tx)
		if err != nil {
			return classifyAfterSeedError("backfill casbin g rows", err)
		}
		if policyChanged || grantsChanged {
			if _, err := tx.ExecContext(txCtx, "SELECT pg_notify($1, $2)", authzgrants.DefaultNotifyChannel, "seed_backfill:"+corestore.NewULID()); err != nil {
				return classifyAfterSeedError("notify casbin policy change", err)
			}
		}
		return nil
	}

	if state != nil && state.tx != nil {
		return runSync(ctx, state.tx)
	}
	return s.InTx(ctx, func(txCtx context.Context) error {
		txState, _ := txCtx.Value(pgTxContextKey{}).(*pgTxState)
		return runSync(txCtx, txState.tx)
	})
}

type casbinPolicyTuple struct {
	v0, v1, v2, v3, v4, v5 string
}

func syncCasbinPolicyTx(ctx context.Context, tx *sql.Tx) (bool, error) {
	rows, err := authzload.ParsePolicy(strings.NewReader(casbinconfig.PolicyCSV))
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", casbinPolicyAdvisoryLockKey); err != nil {
		return false, err
	}

	sqlRows, err := tx.QueryContext(ctx, `
		SELECT COALESCE(v0, ''), COALESCE(v1, ''), COALESCE(v2, ''), COALESCE(v3, ''), COALESCE(v4, ''), COALESCE(v5, '')
		FROM casbin_rule
		WHERE ptype = 'p'
		ORDER BY id ASC
	`)
	if err != nil {
		return false, err
	}
	var existing []casbinPolicyTuple
	for sqlRows.Next() {
		var t casbinPolicyTuple
		if err := sqlRows.Scan(&t.v0, &t.v1, &t.v2, &t.v3, &t.v4, &t.v5); err != nil {
			_ = sqlRows.Close()
			return false, err
		}
		existing = append(existing, t)
	}
	if err := sqlRows.Err(); err != nil {
		_ = sqlRows.Close()
		return false, err
	}
	_ = sqlRows.Close()

	if casbinPolicyTuplesMatch(existing, rows) {
		return false, nil
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM casbin_rule WHERE ptype = 'p'"); err != nil {
		return false, err
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO casbin_rule (ptype, v0, v1, v2, v3, v4, v5) VALUES ('p', $1, $2, $3, $4, $5, NULL)")
	if err != nil {
		return false, err
	}
	defer func() { _ = stmt.Close() }()

	for _, row := range rows {
		if _, err := stmt.ExecContext(ctx, row.Sub, row.Dom, row.Obj, row.Act, row.Eft); err != nil {
			return false, err
		}
	}
	return true, nil
}

func casbinPolicyTuplesMatch(existing []casbinPolicyTuple, desired []authzload.PolicyRow) bool {
	if len(existing) != len(desired) {
		return false
	}
	counts := make(map[casbinPolicyTuple]int, len(desired))
	for _, r := range desired {
		t := casbinPolicyTuple{v0: r.Sub, v1: r.Dom, v2: r.Obj, v3: r.Act, v4: r.Eft}
		counts[t]++
	}
	for _, got := range existing {
		c, ok := counts[got]
		if !ok || c == 0 {
			return false
		}
		counts[got] = c - 1
	}
	for _, rem := range counts {
		if rem != 0 {
			return false
		}
	}
	return true
}

func syncCasbinGrantsTx(ctx context.Context, tx *sql.Tx) (bool, error) {
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", casbinGrantsBackfillLockKey); err != nil {
		return false, err
	}

	grantRows, err := tx.QueryContext(ctx, `
		SELECT id, account_id, user_id, role, scope_type, scope_id, granted_by
		FROM grants
		ORDER BY account_id ASC, user_id ASC, role ASC, scope_type ASC, scope_id ASC, id ASC
	`)
	if err != nil {
		return false, err
	}
	desired := make(map[authzgrants.Rule]struct{})
	for grantRows.Next() {
		var g corestore.Grant
		if err := grantRows.Scan(&g.ID, &g.AccountID, &g.UserID, &g.Role, &g.ScopeType, &g.ScopeID, &g.GrantedBy); err != nil {
			_ = grantRows.Close()
			return false, err
		}
		rule, err := authzgrants.RuleForGrant(g)
		if err != nil {
			_ = grantRows.Close()
			return false, err
		}
		desired[rule] = struct{}{}
	}
	if err := grantRows.Err(); err != nil {
		_ = grantRows.Close()
		return false, err
	}
	_ = grantRows.Close()

	// Preserve active Platform Admin bindings (`role:operator`, `*`) so syncing
	// Casbin `g` rules from `grants` never wipes `platform_admins` records.
	platformAdminUIDs, err := collectPlatformAdminRulesTx(ctx, tx, true)
	if err != nil {
		return false, err
	}
	for _, uid := range platformAdminUIDs {
		desired[authzgrants.Rule{
			Subject: "user:" + uid,
			Role:    "role:operator",
			Domain:  "*",
		}] = struct{}{}
	}

	existingRows, err := tx.QueryContext(ctx, `
		SELECT id, COALESCE(v0, ''), COALESCE(v1, ''), COALESCE(v2, ''), COALESCE(v3, ''), COALESCE(v4, ''), COALESCE(v5, '')
		FROM casbin_rule
		WHERE ptype = 'g'
		ORDER BY id ASC
	`)
	if err != nil {
		return false, err
	}
	kept := make(map[authzgrants.Rule]struct{}, len(desired))
	var deleteIDs []int64
	for existingRows.Next() {
		var (
			id                     int64
			v0, v1, v2, v3, v4, v5 string
		)
		if err := existingRows.Scan(&id, &v0, &v1, &v2, &v3, &v4, &v5); err != nil {
			_ = existingRows.Close()
			return false, err
		}
		v0, v1, v2 = strings.TrimSpace(v0), strings.TrimSpace(v1), strings.TrimSpace(v2)
		if v0 == "" || v1 == "" || v2 == "" || strings.TrimSpace(v3) != "" || strings.TrimSpace(v4) != "" || strings.TrimSpace(v5) != "" {
			deleteIDs = append(deleteIDs, id)
			continue
		}
		rule := authzgrants.Rule{Subject: v0, Role: v1, Domain: v2}
		if _, want := desired[rule]; !want {
			deleteIDs = append(deleteIDs, id)
			continue
		}
		if _, alreadyKept := kept[rule]; alreadyKept {
			deleteIDs = append(deleteIDs, id)
			continue
		}
		kept[rule] = struct{}{}
	}
	if err := existingRows.Err(); err != nil {
		_ = existingRows.Close()
		return false, err
	}
	_ = existingRows.Close()

	toInsert := make([]authzgrants.Rule, 0, len(desired))
	for rule := range desired {
		if _, ok := kept[rule]; !ok {
			toInsert = append(toInsert, rule)
		}
	}
	slices.SortFunc(toInsert, func(a, b authzgrants.Rule) int {
		if c := cmp.Compare(a.Subject, b.Subject); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Role, b.Role); c != 0 {
			return c
		}
		return cmp.Compare(a.Domain, b.Domain)
	})

	changed := false
	if len(deleteIDs) > 0 {
		delStmt, err := tx.PrepareContext(ctx, "DELETE FROM casbin_rule WHERE ptype = 'g' AND id = $1")
		if err != nil {
			return false, err
		}
		defer func() { _ = delStmt.Close() }()
		for _, id := range deleteIDs {
			res, err := delStmt.ExecContext(ctx, id)
			if err != nil {
				return false, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed = true
			}
		}
	}

	if len(toInsert) > 0 {
		insStmt, err := tx.PrepareContext(ctx, "INSERT INTO casbin_rule (ptype, v0, v1, v2, v3, v4, v5) VALUES ('g', $1, $2, $3, NULL, NULL, NULL)")
		if err != nil {
			return false, err
		}
		defer func() { _ = insStmt.Close() }()
		for _, rule := range toInsert {
			if _, err := insStmt.ExecContext(ctx, rule.Subject, rule.Role, rule.Domain); err != nil {
				return false, err
			}
			changed = true
		}
	}

	return changed, nil
}

func classifyAfterSeedError(op string, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, authzgrants.ErrInvalidGrant):
		return fmt.Errorf("seed: %s: %w", op, authzgrants.ErrInvalidGrant)
	case errors.Is(err, authzload.ErrUnknownRole):
		return fmt.Errorf("seed: %s: %w", op, authzload.ErrUnknownRole)
	case errors.Is(err, authzload.ErrInvalidPolicyRow):
		return fmt.Errorf("seed: %s: %w", op, authzload.ErrInvalidPolicyRow)
	case errors.Is(err, authzload.ErrDuplicatePolicyRow):
		return fmt.Errorf("seed: %s: %w", op, authzload.ErrDuplicatePolicyRow)
	case errors.Is(err, authzload.ErrEmptyPolicy):
		return fmt.Errorf("seed: %s: %w", op, authzload.ErrEmptyPolicy)
	default:
		return fmt.Errorf("seed: %s: %w", op, classifyConnError(err))
	}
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
	txCtx := context.WithValue(ctx, pgTxContextKey{}, &pgTxState{
		tx:          tx,
		resetTables: make(map[string]bool),
	})
	// Acquire seed/audit advisory locks upfront before any manifest section
	// takes row-level locks on accounts/platform_admins/etc., matching the
	// canonical lock order in UpsertBootstrapAdminTx (`hugo:bootstrap_admin` ->
	// `hugo:platform_admin:audit` -> `hugo:audit_chain:<platform>`).
	for _, lockKey := range []string{
		bootstrapAdminAdvisoryLockKey,
		platformAdminAuditAdvisoryLockKey,
		"hugo:audit_chain:" + seedPlatformAccountID,
	} {
		if _, err := tx.ExecContext(txCtx,
			"SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
			lockKey,
		); err != nil {
			return fmt.Errorf("acquire seed advisory lock %s: %w", lockKey, classifyConnError(err))
		}
	}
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
	if state, ok := ctx.Value(pgTxContextKey{}).(*pgTxState); ok && state != nil && state.tx != nil {
		return state.tx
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
	state, _ := ctx.Value(pgTxContextKey{}).(*pgTxState)
	totalDeleted := 0
	for _, tbl := range tables {
		q := fmt.Sprintf("DELETE FROM %s", quoteIdent(tbl))
		res, err := s.querier(ctx).ExecContext(ctx, q)
		if err != nil {
			return totalDeleted, fmt.Errorf("delete from %s: %w", tbl, classifyConnError(err))
		}
		state.markReset(tbl)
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
		if section.Entity == "platform_admin_audit" {
			fits, err := PlatformAdminAuditRecordFitsChain(ctx, s.querier(ctx), record)
			if err != nil {
				return false, fmt.Errorf("verify platform_admin_audit chain fit: %w", classifyConnError(err))
			}
			if !fits {
				return false, nil
			}
		}
		return s.insertRecord(ctx, section, record, colsMeta)
	}

	// Immutable append-only release history: never overwrite an existing release
	// version (such as an operator-published custom release) during re-seeding.
	if section.Entity == "platform_pipeline_prompt_releases" {
		return false, nil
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
