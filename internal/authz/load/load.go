// Package load parses, validates, and idempotently loads Casbin policy `p` rows
// from config/casbin/policy.csv into the `casbin_rule` table, replacing only
// `p` rows while leaving role-assignment (`g`) rows intact.
package load

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"

	"gorm.io/gorm"

	casbinconfig "github.com/hugo-ai/hugo/config/casbin"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the target SQL database dialect for LoadSQL.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

const (
	rolePrefix      = "role:"
	acctPrefix      = "acct:"
	maxPolicyLine   = 1 << 20
	advisoryLockKey = int64(0x4855474f43415342) // "HUGOCASB"
)

var (
	// ErrUnknownRole is returned when a policy row names a role outside the
	// canonical vocabulary in docs/spec/AUTH-TENANCY.md §2.
	ErrUnknownRole = errors.New("authz/load: unknown role in policy row")

	// ErrInvalidPolicyRow is returned when a policy CSV row has invalid arity,
	// ptype, domain, object, action, or effect.
	ErrInvalidPolicyRow = errors.New("authz/load: invalid policy row")

	// ErrDuplicatePolicyRow is returned when two policy rows share the same
	// (sub, dom, obj, act) tuple.
	ErrDuplicatePolicyRow = errors.New("authz/load: duplicate policy row")

	// ErrEmptyPolicy is returned when a policy document contains no `p` rows.
	ErrEmptyPolicy = errors.New("authz/load: policy contains no p rows")

	// ErrInvalidModel is returned when a Casbin model.conf fails structural or
	// semantic validation against docs/spec/AUTH-TENANCY.md §5.
	ErrInvalidModel = errors.New("authz/load: invalid casbin model")

	// ErrUnsupportedDialect is returned when an unknown SQL dialect is supplied.
	ErrUnsupportedDialect = errors.New("authz/load: unsupported dialect")
)

var (
	canonicalRoles = []string{"owner", "admin", "member", "viewer", "approver", "operator"}
	validRoleSet   = map[string]struct{}{
		"owner":    {},
		"admin":    {},
		"member":   {},
		"viewer":   {},
		"approver": {},
		"operator": {},
	}
	validEffectSet = map[string]struct{}{
		"allow": {},
		"deny":  {},
	}
	validIdentRe = regexp.MustCompile(`^[A-Za-z0-9_:/*.-]+$`)
	validAcctRe  = regexp.MustCompile(`^[A-Za-z0-9_:-]+$`)
)

// CanonicalRoles returns a copy of the canonical HUGO role vocabulary from
// docs/spec/AUTH-TENANCY.md §2.
func CanonicalRoles() []string {
	return slices.Clone(canonicalRoles)
}

// IsValidRole reports whether name is in the canonical HUGO role vocabulary.
func IsValidRole(name string) bool {
	_, ok := validRoleSet[name]
	return ok
}

// PolicyRow represents one validated Casbin `p` row (`p, sub, dom, obj, act, eft`).
type PolicyRow struct {
	Line  int
	PType string
	Sub   string
	Dom   string
	Obj   string
	Act   string
	Eft   string
}

type policyTuple struct {
	v0 string
	v1 string
	v2 string
	v3 string
	v4 string
	v5 string
}

type policyKey struct {
	sub string
	dom string
	obj string
	act string
}

// ToCoreRule converts r into a corestore.CasbinRule row with V5 = nil.
func (r PolicyRow) ToCoreRule() corestore.CasbinRule {
	v0, v1, v2, v3, v4 := r.Sub, r.Dom, r.Obj, r.Act, r.Eft
	return corestore.CasbinRule{
		PType: r.PType,
		V0:    &v0,
		V1:    &v1,
		V2:    &v2,
		V3:    &v3,
		V4:    &v4,
	}
}

func (r PolicyRow) tuple() policyTuple {
	return policyTuple{
		v0: r.Sub,
		v1: r.Dom,
		v2: r.Obj,
		v3: r.Act,
		v4: r.Eft,
		v5: "",
	}
}

// Result summarizes one Load execution against casbin_rule.
type Result struct {
	Total     int `json:"total"`
	Inserted  int `json:"inserted"`
	Deleted   int `json:"deleted"`
	Changed   int `json:"changed"`
	Unchanged int `json:"unchanged"`
}

// Option configures LoadSQL / LoadGORM / LoadDefault execution.
type Option func(*loadConfig)

type loadConfig struct {
	logger *slog.Logger
}

// WithLogger attaches a structured slog.Logger for auth.auth_casbin_model
// telemetry events. When nil or omitted, logs are discarded.
func WithLogger(logger *slog.Logger) Option {
	return func(c *loadConfig) {
		c.logger = logger
	}
}

func buildConfig(opts []Option) loadConfig {
	cfg := loadConfig{logger: slog.New(slog.DiscardHandler)}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.logger == nil {
		cfg.logger = slog.New(slog.DiscardHandler)
	}
	return cfg
}

// ValidateModel verifies that a Casbin model.conf defines HUGO's required
// RBAC-with-domains, deny-overrides, keyMatch2 model (docs/spec/AUTH-TENANCY.md §5).
func ValidateModel(r io.Reader) error {
	if r == nil {
		return fmt.Errorf("%w: reader must not be nil", ErrInvalidModel)
	}
	sections := make(map[string]map[string]string)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 16*1024), maxPolicyLine)

	currentSection := ""
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Text()
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			currentSection = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if currentSection == "" {
				return fmt.Errorf("%w: empty section header on line %d", ErrInvalidModel, lineNo)
			}
			if _, exists := sections[currentSection]; !exists {
				sections[currentSection] = make(map[string]string)
			}
			continue
		}
		if currentSection == "" {
			return fmt.Errorf("%w: key-value outside section on line %d", ErrInvalidModel, lineNo)
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			return fmt.Errorf("%w: expected key = value on line %d", ErrInvalidModel, lineNo)
		}
		sections[currentSection][strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("%w: read model: %v", ErrInvalidModel, err)
	}

	reqDef := compactSpaces(sections["request_definition"]["r"])
	if reqDef != "sub, dom, obj, act" {
		return fmt.Errorf("%w: request_definition r = %q, want %q", ErrInvalidModel, reqDef, "sub, dom, obj, act")
	}
	polDef := compactSpaces(sections["policy_definition"]["p"])
	if polDef != "sub, dom, obj, act, eft" {
		return fmt.Errorf("%w: policy_definition p = %q, want %q", ErrInvalidModel, polDef, "sub, dom, obj, act, eft")
	}
	roleDef := compactSpaces(sections["role_definition"]["g"])
	if roleDef != "_, _, _" {
		return fmt.Errorf("%w: role_definition g = %q, want %q", ErrInvalidModel, roleDef, "_, _, _")
	}
	eff := compactSpaces(sections["policy_effect"]["e"])
	if !strings.Contains(eff, "some(where (p.eft == allow))") || !strings.Contains(eff, "!some(where (p.eft == deny))") {
		return fmt.Errorf("%w: policy_effect e must enforce allow with deny-override, got %q", ErrInvalidModel, eff)
	}
	matcher := compactSpaces(sections["matchers"]["m"])
	for _, want := range []string{
		"g(r.sub, p.sub, r.dom)",
		`p.dom == "*" || p.dom == r.dom`,
		"keyMatch2(r.obj, p.obj)",
		"r.act == p.act",
	} {
		if !strings.Contains(matcher, want) {
			return fmt.Errorf("%w: matcher m missing %q (got %q)", ErrInvalidModel, want, matcher)
		}
	}
	return nil
}

// ValidateDefaultModel validates the embedded config/casbin/model.conf.
func ValidateDefaultModel() error {
	return ValidateModel(strings.NewReader(casbinconfig.ModelConf))
}

func compactSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// ParsePolicy parses and strictly validates a Casbin policy CSV stream.
// Only `p` rows referencing canonical HUGO roles are permitted; every error
// names the offending 1-based line number and row text.
func ParsePolicy(r io.Reader) ([]PolicyRow, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: reader must not be nil", ErrInvalidPolicyRow)
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxPolicyLine)

	var (
		rows   []PolicyRow
		seen   = make(map[policyKey]int)
		lineNo = 0
	)

	for scanner.Scan() {
		lineNo++
		raw := scanner.Text()
		if lineNo == 1 {
			raw = strings.TrimPrefix(raw, "\uFEFF")
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		parts := strings.Split(trimmed, ",")
		if len(parts) != 6 {
			return nil, fmt.Errorf("%w: line %d (%q): want 6 comma-separated fields (p, sub, dom, obj, act, eft), got %d", ErrInvalidPolicyRow, lineNo, trimmed, len(parts))
		}
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}

		ptype, sub, dom, obj, act, eft := parts[0], parts[1], parts[2], parts[3], parts[4], parts[5]
		if ptype != "p" {
			return nil, fmt.Errorf("%w: line %d (%q): only p rows are allowed in policy.csv, got ptype %q", ErrInvalidPolicyRow, lineNo, trimmed, ptype)
		}
		if !strings.HasPrefix(sub, rolePrefix) {
			return nil, fmt.Errorf("%w: line %d (%q): subject %q must have %q prefix", ErrUnknownRole, lineNo, trimmed, sub, rolePrefix)
		}
		roleName := strings.TrimPrefix(sub, rolePrefix)
		if !IsValidRole(roleName) {
			return nil, fmt.Errorf("%w: line %d (%q): role %q is not in canonical role list %v", ErrUnknownRole, lineNo, trimmed, roleName, canonicalRoles)
		}
		if !isValidDomain(dom) {
			return nil, fmt.Errorf("%w: line %d (%q): invalid domain %q", ErrInvalidPolicyRow, lineNo, trimmed, dom)
		}
		if !validIdentRe.MatchString(obj) {
			return nil, fmt.Errorf("%w: line %d (%q): invalid object %q", ErrInvalidPolicyRow, lineNo, trimmed, obj)
		}
		if !validIdentRe.MatchString(act) {
			return nil, fmt.Errorf("%w: line %d (%q): invalid action %q", ErrInvalidPolicyRow, lineNo, trimmed, act)
		}
		if _, ok := validEffectSet[eft]; !ok {
			return nil, fmt.Errorf("%w: line %d (%q): invalid effect %q (want allow or deny)", ErrInvalidPolicyRow, lineNo, trimmed, eft)
		}

		key := policyKey{sub: sub, dom: dom, obj: obj, act: act}
		if prevLine, dup := seen[key]; dup {
			return nil, fmt.Errorf("%w: line %d (%q) duplicates line %d", ErrDuplicatePolicyRow, lineNo, trimmed, prevLine)
		}
		seen[key] = lineNo

		rows = append(rows, PolicyRow{
			Line:  lineNo,
			PType: ptype,
			Sub:   sub,
			Dom:   dom,
			Obj:   obj,
			Act:   act,
			Eft:   eft,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%w: scan policy: %v", ErrInvalidPolicyRow, err)
	}
	if len(rows) == 0 {
		return nil, ErrEmptyPolicy
	}
	return rows, nil
}

// ParseDefaultPolicy parses and validates the embedded config/casbin/policy.csv.
func ParseDefaultPolicy() ([]PolicyRow, error) {
	return ParsePolicy(strings.NewReader(casbinconfig.PolicyCSV))
}

func isValidDomain(dom string) bool {
	if dom == "*" {
		return true
	}
	if rest, ok := strings.CutPrefix(dom, acctPrefix); ok && rest != "" && validAcctRe.MatchString(rest) {
		return true
	}
	return false
}

// LoadDefault parses the embedded config/casbin/policy.csv and idempotently
// loads its `p` rows into casbin_rule over sqlDB, replacing only `p` rows.
func LoadDefault(ctx context.Context, sqlDB *sql.DB, dialect Dialect, opts ...Option) (Result, error) {
	return LoadSQL(ctx, sqlDB, dialect, strings.NewReader(casbinconfig.PolicyCSV), opts...)
}

// LoadFile reads policyPath from disk and idempotently loads its `p` rows into
// casbin_rule over sqlDB, replacing only `p` rows.
func LoadFile(ctx context.Context, sqlDB *sql.DB, dialect Dialect, policyPath string, opts ...Option) (Result, error) {
	f, err := os.Open(policyPath)
	if err != nil {
		return Result{}, fmt.Errorf("authz/load: open policy file: %w", err)
	}
	defer func() { _ = f.Close() }()
	return LoadSQL(ctx, sqlDB, dialect, f, opts...)
}

// LoadSQL parses policy rows from r, validates every row before opening a
// transaction, and atomically replaces only `ptype = 'p'` rows in casbin_rule.
// Re-running with an unchanged policy performs zero mutations and returns
// Changed == 0. Non-`p` rows (such as `g` role assignments) are never modified.
func LoadSQL(ctx context.Context, sqlDB *sql.DB, dialect Dialect, r io.Reader, opts ...Option) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := buildConfig(opts)
	if err := ctx.Err(); err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelWarn, dialect, "canceled", Result{})
		return Result{}, err
	}
	if sqlDB == nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "invalid_db", Result{})
		return Result{}, errors.New("authz/load: sql.DB must not be nil")
	}
	if dialect != DialectPostgres && dialect != DialectSQLite {
		logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "unsupported_dialect", Result{})
		return Result{}, fmt.Errorf("%w: %q", ErrUnsupportedDialect, dialect)
	}

	rows, err := ParsePolicy(r)
	if err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelWarn, dialect, "invalid_policy", Result{})
		return Result{}, err
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "tx_begin_failed", Result{})
		return Result{}, fmt.Errorf("authz/load: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if dialect == DialectPostgres {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", advisoryLockKey); err != nil {
			logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "lock_failed", Result{})
			return Result{}, fmt.Errorf("authz/load: acquire advisory lock: %w", err)
		}
	}

	existing, err := queryExistingPRowsSQL(ctx, tx)
	if err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "query_failed", Result{})
		return Result{}, err
	}

	if tuplesMatchExactly(existing, rows) {
		if err := tx.Commit(); err != nil {
			logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "commit_failed", Result{})
			return Result{}, fmt.Errorf("authz/load: commit transaction: %w", err)
		}
		res := Result{
			Total:     len(rows),
			Unchanged: len(rows),
		}
		logOutcome(ctx, cfg.logger, slog.LevelInfo, dialect, "unchanged", res)
		return res, nil
	}

	delRes, err := tx.ExecContext(ctx, "DELETE FROM casbin_rule WHERE ptype = 'p'")
	if err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "delete_failed", Result{})
		return Result{}, fmt.Errorf("authz/load: delete existing p rows: %w", err)
	}
	deleted, _ := delRes.RowsAffected()

	insertSQL := "INSERT INTO casbin_rule (ptype, v0, v1, v2, v3, v4, v5) VALUES ('p', ?, ?, ?, ?, ?, NULL)"
	if dialect == DialectPostgres {
		insertSQL = "INSERT INTO casbin_rule (ptype, v0, v1, v2, v3, v4, v5) VALUES ('p', $1, $2, $3, $4, $5, NULL)"
	}
	stmt, err := tx.PrepareContext(ctx, insertSQL)
	if err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "prepare_failed", Result{})
		return Result{}, fmt.Errorf("authz/load: prepare insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for _, row := range rows {
		if _, err := stmt.ExecContext(ctx, row.Sub, row.Dom, row.Obj, row.Act, row.Eft); err != nil {
			logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "insert_failed", Result{})
			return Result{}, fmt.Errorf("authz/load: insert p row (line %d): %w", row.Line, err)
		}
	}

	if err := tx.Commit(); err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "commit_failed", Result{})
		return Result{}, fmt.Errorf("authz/load: commit transaction: %w", err)
	}

	res := Result{
		Total:    len(rows),
		Inserted: len(rows),
		Deleted:  int(deleted),
		Changed:  len(rows),
	}
	logOutcome(ctx, cfg.logger, slog.LevelInfo, dialect, "replaced", res)
	return res, nil
}

// LoadDefaultGORM loads the embedded config/casbin/policy.csv into casbin_rule
// via gormDB, replacing only `p` rows.
func LoadDefaultGORM(ctx context.Context, gormDB *gorm.DB, opts ...Option) (Result, error) {
	return LoadGORM(ctx, gormDB, strings.NewReader(casbinconfig.PolicyCSV), opts...)
}

// LoadGORM parses policy rows from r, validates every row before opening a
// transaction, and atomically replaces only `ptype = 'p'` rows in casbin_rule
// through GORM (supporting both PostgreSQL 17 and pure-Go SQLite).
func LoadGORM(ctx context.Context, gormDB *gorm.DB, r io.Reader, opts ...Option) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := buildConfig(opts)
	if err := ctx.Err(); err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelWarn, "", "canceled", Result{})
		return Result{}, err
	}
	if gormDB == nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, "", "invalid_db", Result{})
		return Result{}, errors.New("authz/load: gorm.DB must not be nil")
	}

	dialect, err := dialectFromGORM(gormDB)
	if err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, "", "unsupported_dialect", Result{})
		return Result{}, err
	}

	rows, err := ParsePolicy(r)
	if err != nil {
		logOutcome(ctx, cfg.logger, slog.LevelWarn, dialect, "invalid_policy", Result{})
		return Result{}, err
	}

	var res Result
	var outcome string
	txErr := gormDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if dialect == DialectPostgres {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", advisoryLockKey).Error; err != nil {
				return fmt.Errorf("authz/load: acquire advisory lock: %w", err)
			}
		}

		var existingModels []corestore.CasbinRule
		if err := tx.Table((corestore.CasbinRule{}).TableName()).
			Where("ptype = ?", "p").
			Order("id ASC").
			Find(&existingModels).Error; err != nil {
			return fmt.Errorf("authz/load: query existing p rows: %w", err)
		}

		existing := make([]policyTuple, 0, len(existingModels))
		for _, m := range existingModels {
			existing = append(existing, policyTuple{
				v0: derefString(m.V0),
				v1: derefString(m.V1),
				v2: derefString(m.V2),
				v3: derefString(m.V3),
				v4: derefString(m.V4),
				v5: derefString(m.V5),
			})
		}

		if tuplesMatchExactly(existing, rows) {
			res = Result{
				Total:     len(rows),
				Unchanged: len(rows),
			}
			outcome = "unchanged"
			return nil
		}

		delRes := tx.Exec("DELETE FROM casbin_rule WHERE ptype = ?", "p")
		if delRes.Error != nil {
			return fmt.Errorf("authz/load: delete existing p rows: %w", delRes.Error)
		}

		toInsert := make([]corestore.CasbinRule, 0, len(rows))
		for _, row := range rows {
			toInsert = append(toInsert, row.ToCoreRule())
		}
		if err := tx.Table((corestore.CasbinRule{}).TableName()).CreateInBatches(toInsert, 100).Error; err != nil {
			return fmt.Errorf("authz/load: insert p rows: %w", err)
		}

		res = Result{
			Total:    len(rows),
			Inserted: len(rows),
			Deleted:  int(delRes.RowsAffected),
			Changed:  len(rows),
		}
		outcome = "replaced"
		return nil
	})
	if txErr != nil {
		logOutcome(ctx, cfg.logger, slog.LevelError, dialect, "tx_failed", Result{})
		return Result{}, txErr
	}

	logOutcome(ctx, cfg.logger, slog.LevelInfo, dialect, outcome, res)
	return res, nil
}

// LoadCoreStore loads policy rows from r into store's casbin_rule table inside
// a single transaction, replacing only `p` rows.
func LoadCoreStore(ctx context.Context, store *corestore.Store, r io.Reader, opts ...Option) (Result, error) {
	if store == nil || store.DB() == nil {
		return Result{}, errors.New("authz/load: core store must not be nil")
	}
	return LoadGORM(ctx, store.DB(), r, opts...)
}

// Loader binds a corestore.Store and logger for composition-root registration
// in hugo-cloud (cmd/hugo-cloud/wire.go).
type Loader struct {
	store  *corestore.Store
	logger *slog.Logger
}

// NewLoader constructs a Loader backed by store.
func NewLoader(store *corestore.Store, logger *slog.Logger) *Loader {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Loader{store: store, logger: logger}
}

// LoadDefault loads the embedded config/casbin/policy.csv into casbin_rule.
func (l *Loader) LoadDefault(ctx context.Context) (Result, error) {
	if l == nil || l.store == nil {
		return Result{}, errors.New("authz/load: loader store must not be nil")
	}
	return LoadCoreStore(ctx, l.store, strings.NewReader(casbinconfig.PolicyCSV), WithLogger(l.logger))
}

// Load reads policy rows from r and loads them into casbin_rule.
func (l *Loader) Load(ctx context.Context, r io.Reader) (Result, error) {
	if l == nil || l.store == nil {
		return Result{}, errors.New("authz/load: loader store must not be nil")
	}
	return LoadCoreStore(ctx, l.store, r, WithLogger(l.logger))
}

// WireApp registers the Casbin policy loader on hugo-cloud's App repository
// registry ("authz.policy_loader") whenever corestore.WireApp has registered
// "core.store".
func WireApp(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	raw, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := raw.(*corestore.Store)
	if !ok || store == nil {
		return
	}
	a.Repos.Register("authz.policy_loader", NewLoader(store, a.Logger))
}

func queryExistingPRowsSQL(ctx context.Context, tx *sql.Tx) ([]policyTuple, error) {
	sqlRows, err := tx.QueryContext(ctx, `
		SELECT COALESCE(v0, ''), COALESCE(v1, ''), COALESCE(v2, ''), COALESCE(v3, ''), COALESCE(v4, ''), COALESCE(v5, '')
		FROM casbin_rule
		WHERE ptype = 'p'
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("authz/load: query existing p rows: %w", err)
	}
	defer func() { _ = sqlRows.Close() }()

	var existing []policyTuple
	for sqlRows.Next() {
		var t policyTuple
		if err := sqlRows.Scan(&t.v0, &t.v1, &t.v2, &t.v3, &t.v4, &t.v5); err != nil {
			return nil, fmt.Errorf("authz/load: scan existing p row: %w", err)
		}
		existing = append(existing, t)
	}
	if err := sqlRows.Err(); err != nil {
		return nil, fmt.Errorf("authz/load: iterate existing p rows: %w", err)
	}
	return existing, nil
}

func tuplesMatchExactly(existing []policyTuple, desired []PolicyRow) bool {
	if len(existing) != len(desired) {
		return false
	}
	counts := make(map[policyTuple]int, len(desired))
	for _, row := range desired {
		counts[row.tuple()]++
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

func dialectFromGORM(db *gorm.DB) (Dialect, error) {
	if db == nil || db.Dialector == nil {
		return "", fmt.Errorf("%w: missing gorm dialector", ErrUnsupportedDialect)
	}
	switch strings.ToLower(strings.TrimSpace(db.Dialector.Name())) {
	case "postgres", "postgresql", "pgx":
		return DialectPostgres, nil
	case "sqlite", "sqlite3":
		return DialectSQLite, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedDialect, db.Dialector.Name())
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func logOutcome(ctx context.Context, logger *slog.Logger, level slog.Level, dialect Dialect, outcome string, res Result) {
	if logger == nil {
		return
	}
	acct, _ := ports.AccountFromContext(ctx)
	logger.LogAttrs(ctx, level, "auth.auth_casbin_model",
		slog.String("account_id", acct),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("dialect", string(dialect)),
		slog.Int("total", res.Total),
		slog.Int("changed", res.Changed),
		slog.Int("inserted", res.Inserted),
		slog.Int("deleted", res.Deleted),
		slog.Int("unchanged", res.Unchanged),
	)
}
