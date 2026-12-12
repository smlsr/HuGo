// Package billing implements the GORM-backed store for HUGO's billing and
// inference metering tables (price_list, virtual_keys, credit_balances,
// usage_ledger, invoices) across PostgreSQL 17 (cloud) and pure-Go SQLite.
package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect selects the SQL engine used by the billing store.
type Dialect string

const (
	// DialectPostgres targets the cloud PostgreSQL 17 database.
	DialectPostgres Dialect = "postgres"

	// DialectSQLite targets pure-Go SQLite (modernc.org/sqlite, no CGO).
	DialectSQLite Dialect = "sqlite"

	maxULIDLen = 26
)

// PriceList maps to the global price_list table (0008_billing.sql).
type PriceList struct {
	Model               string `gorm:"column:model;primaryKey;type:text" json:"model"`
	InputPerMTokMicros  int64  `gorm:"column:input_per_mtok_micros;not null" json:"input_per_mtok_micros"`
	OutputPerMTokMicros int64  `gorm:"column:output_per_mtok_micros;not null" json:"output_per_mtok_micros"`
	UpstreamModel       string `gorm:"column:upstream_model;type:text;not null" json:"upstream_model"`
	Enabled             bool   `gorm:"column:enabled;not null" json:"enabled"`
}

// TableName returns the canonical SQL table name for PriceList.
func (PriceList) TableName() string { return "price_list" }

// VirtualKey maps to the tenant-scoped virtual_keys table (0008_billing.sql).
// Ciphertext holds the envelope-encrypted Bifrost virtual key and is never logged.
type VirtualKey struct {
	AccountID    string    `gorm:"column:account_id;primaryKey;size:26;not null" json:"account_id"`
	Ciphertext   []byte    `gorm:"column:ciphertext;not null" json:"-"`
	BifrostKeyID string    `gorm:"column:bifrost_key_id;type:text;not null" json:"bifrost_key_id"`
	CreatedAt    time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the canonical SQL table name for VirtualKey.
func (VirtualKey) TableName() string { return "virtual_keys" }

// CreditBalance maps to the tenant-scoped credit_balances table (0008_billing.sql).
type CreditBalance struct {
	AccountID      string    `gorm:"column:account_id;primaryKey;size:26;not null" json:"account_id"`
	BalanceMicros  int64     `gorm:"column:balance_micros;not null" json:"balance_micros"`
	ReservedMicros int64     `gorm:"column:reserved_micros;not null" json:"reserved_micros"`
	UpdatedAt      time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
}

// TableName returns the canonical SQL table name for CreditBalance.
func (CreditBalance) TableName() string { return "credit_balances" }

// UsageLedgerEntry maps to the tenant-scoped usage_ledger table (0008_billing.sql).
type UsageLedgerEntry struct {
	ID           string    `gorm:"column:id;primaryKey;size:26;not null" json:"id"`
	AccountID    string    `gorm:"column:account_id;size:26;not null;index:idx_usage_ledger_account_id" json:"account_id"`
	At           time.Time `gorm:"column:at;not null;index:idx_usage_ledger_at" json:"at"`
	Kind         string    `gorm:"column:kind;type:text;not null" json:"kind"`
	Model        *string   `gorm:"column:model;type:text" json:"model,omitempty"`
	InputTokens  *int64    `gorm:"column:input_tokens" json:"input_tokens,omitempty"`
	OutputTokens *int64    `gorm:"column:output_tokens" json:"output_tokens,omitempty"`
	Seconds      *int64    `gorm:"column:seconds" json:"seconds,omitempty"`
	CostMicros   int64     `gorm:"column:cost_micros;not null" json:"cost_micros"`
	RunID        *string   `gorm:"column:run_id;size:26" json:"run_id,omitempty"`
	UpstreamID   *string   `gorm:"column:upstream_id;type:text" json:"upstream_id,omitempty"`
}

// TableName returns the canonical SQL table name for UsageLedgerEntry.
func (UsageLedgerEntry) TableName() string { return "usage_ledger" }

// Invoice maps to the tenant-scoped invoices table (0008_billing.sql).
type Invoice struct {
	ID          string    `gorm:"column:id;primaryKey;size:26;not null" json:"id"`
	AccountID   string    `gorm:"column:account_id;size:26;not null;index:idx_invoices_account" json:"account_id"`
	PeriodStart time.Time `gorm:"column:period_start;not null" json:"period_start"`
	PeriodEnd   time.Time `gorm:"column:period_end;not null" json:"period_end"`
	TotalMicros int64     `gorm:"column:total_micros;not null" json:"total_micros"`
	ProviderRef *string   `gorm:"column:provider_ref;type:text" json:"provider_ref,omitempty"`
	Status      string    `gorm:"column:status;type:text;not null" json:"status"`
}

// TableName returns the canonical SQL table name for Invoice.
func (Invoice) TableName() string { return "invoices" }

// Option configures a billing Store.
type Option func(*storeConfig)

type storeConfig struct {
	clock       ports.Clock
	logger      *slog.Logger
	serviceName string
}

// WithClock overrides the clock used for timestamps (defaults to ports.RealClock).
func WithClock(clock ports.Clock) Option {
	return func(c *storeConfig) {
		if clock != nil {
			c.clock = clock
		}
	}
}

// WithLogger attaches a structured slog.Logger for db.db_billing events.
func WithLogger(l *slog.Logger) Option {
	return func(c *storeConfig) {
		if l != nil {
			c.logger = l
		}
	}
}

// WithServiceName overrides the service attribute emitted in structured logs.
func WithServiceName(service string) Option {
	return func(c *storeConfig) {
		if s := strings.TrimSpace(service); s != "" {
			c.serviceName = s
		}
	}
}

// Store owns the GORM database handle, transaction coordinator, and billing
// repositories for either PostgreSQL 17 or pure-Go SQLite.
type Store struct {
	dialect     Dialect
	db          *gorm.DB
	sqlDB       *sql.DB
	ownsDB      bool
	clock       ports.Clock
	logger      *slog.Logger
	serviceName string
}

// New wraps an existing *gorm.DB for dialect. Calling Close on a Store created
// with New does not close the underlying *sql.DB.
func New(dialect Dialect, db *gorm.DB, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, errors.New("billing: gorm.DB must not be nil")
	}
	if dialect != DialectPostgres && dialect != DialectSQLite {
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
	cfg := defaultStoreConfig(dialect, opts...)
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("billing: extract sql.DB: %w", err)
	}
	return &Store{
		dialect:     dialect,
		db:          db,
		sqlDB:       sqlDB,
		ownsDB:      false,
		clock:       cfg.clock,
		logger:      cfg.logger,
		serviceName: cfg.serviceName,
	}, nil
}

// Open opens a PostgreSQL or pure-Go SQLite database connection for dsn and
// returns an owning Store whose connection is released by Close. Errors never
// leak raw DSNs or credentials.
func Open(ctx context.Context, dialect Dialect, dsn string, opts ...Option) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, errors.New("billing: dsn must not be empty")
	}

	var (
		sqlDB     *sql.DB
		dialector gorm.Dialector
		label     = migrate.RedactDSN(trimmed)
	)

	switch dialect {
	case DialectPostgres:
		connCfg, err := pgx.ParseConfig(trimmed)
		if err != nil {
			return nil, fmt.Errorf("billing: invalid postgres dsn (%s): invalid configuration", label)
		}
		sqlDB = stdlib.OpenDB(*connCfg)
		if err := sqlDB.PingContext(ctx); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("billing: connect postgres (%s): connection failed", label)
		}
		dialector = postgres.New(postgres.Config{Conn: sqlDB})
	case DialectSQLite:
		opened, err := openPureGoSQLite(ctx, trimmed)
		if err != nil {
			return nil, fmt.Errorf("billing: open sqlite (%s): invalid configuration or driver error", label)
		}
		sqlDB = opened
		dialector = &sqliteDialector{conn: sqlDB}
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	cfg := defaultStoreConfig(dialect, opts...)
	gormDB, err := gorm.Open(dialector, &gorm.Config{
		Logger: logger.Discard,
		NowFunc: func() time.Time {
			return cfg.clock.Now().UTC()
		},
	})
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("billing: init gorm (%s): initialization failed", dialect)
	}

	return &Store{
		dialect:     dialect,
		db:          gormDB,
		sqlDB:       sqlDB,
		ownsDB:      true,
		clock:       cfg.clock,
		logger:      cfg.logger,
		serviceName: cfg.serviceName,
	}, nil
}

// NewDialector returns a GORM Dialector for dialect using an existing *sql.DB
// (pure-Go modernc.org/sqlite for DialectSQLite, pgx/postgres for DialectPostgres).
func NewDialector(dialect Dialect, conn *sql.DB) (gorm.Dialector, error) {
	if conn == nil {
		return nil, errors.New("billing: sql.DB must not be nil")
	}
	switch dialect {
	case DialectPostgres:
		return postgres.New(postgres.Config{Conn: conn}), nil
	case DialectSQLite:
		return &sqliteDialector{conn: conn}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
}

func defaultStoreConfig(dialect Dialect, opts ...Option) storeConfig {
	defaultSvc := "hugo-cloud"
	if dialect == DialectSQLite {
		defaultSvc = "hugod"
	}
	cfg := storeConfig{
		clock:       ports.RealClock{},
		logger:      slog.New(slog.DiscardHandler),
		serviceName: defaultSvc,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// Dialect returns the store's active SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// Close releases the underlying *sql.DB if this Store opened it via Open.
func (s *Store) Close() error {
	if s == nil || !s.ownsDB || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// MigrateSQLite applies the idempotent SQLite schema equivalent of
// db/migrations/0008_billing.sql (same tables, columns, nullability, PKs, and
// indexes, omitting Postgres-only ROW LEVEL SECURITY and cloud-only accounts FK).
func (s *Store) MigrateSQLite(ctx context.Context) error {
	if s.dialect != DialectSQLite {
		return fmt.Errorf("%w: MigrateSQLite requires sqlite dialect, got %q", ports.ErrInvalidInput, s.dialect)
	}
	return ApplySQLiteSchema(ctx, s.db)
}

// ApplySQLiteSchema executes the idempotent SQLite DDL for all five billing tables.
func ApplySQLiteSchema(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return errors.New("billing: gorm.DB must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, stmt := range sqliteBillingDDL {
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("billing: apply sqlite schema: %w", err)
		}
	}
	return nil
}

var sqliteBillingDDL = []string{
	`CREATE TABLE IF NOT EXISTS price_list (
  model TEXT NOT NULL,
  input_per_mtok_micros INTEGER NOT NULL,
  output_per_mtok_micros INTEGER NOT NULL,
  upstream_model TEXT NOT NULL,
  enabled BOOLEAN NOT NULL,
  PRIMARY KEY (model)
)`,
	`CREATE TABLE IF NOT EXISTS virtual_keys (
  account_id TEXT NOT NULL,
  ciphertext BLOB NOT NULL,
  bifrost_key_id TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (account_id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_virtual_keys_account ON virtual_keys (account_id)`,
	`CREATE TABLE IF NOT EXISTS credit_balances (
  account_id TEXT NOT NULL,
  balance_micros INTEGER NOT NULL,
  reserved_micros INTEGER NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (account_id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_credit_balances_account ON credit_balances (account_id)`,
	`CREATE TABLE IF NOT EXISTS usage_ledger (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  at DATETIME NOT NULL,
  kind TEXT NOT NULL,
  model TEXT,
  input_tokens INTEGER,
  output_tokens INTEGER,
  seconds INTEGER,
  cost_micros INTEGER NOT NULL,
  run_id TEXT,
  upstream_id TEXT,
  PRIMARY KEY (id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_id ON usage_ledger (account_id)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_ledger_at ON usage_ledger (at)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_ledger_account ON usage_ledger (account_id)`,
	`CREATE TABLE IF NOT EXISTS invoices (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  period_start DATETIME NOT NULL,
  period_end DATETIME NOT NULL,
  total_micros INTEGER NOT NULL,
  provider_ref TEXT,
  status TEXT NOT NULL,
  PRIMARY KEY (id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_invoices_account ON invoices (account_id)`,
}

func openPureGoSQLite(ctx context.Context, dsn string) (*sql.DB, error) {
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single open connection guarantees :memory: databases are shared across
	// queries and serializes concurrent SQLite write transactions cleanly.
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
			return nil, err
		}
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, err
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

// sqliteDialector is a pure-Go GORM Dialector backed directly by modernc.org/sqlite
// (driver name "sqlite"), requiring neither CGO nor third-party driver forks.
type sqliteDialector struct {
	dsn  string
	conn gorm.ConnPool
}

var (
	_ gorm.Dialector                     = (*sqliteDialector)(nil)
	_ gorm.SavePointerDialectorInterface = (*sqliteDialector)(nil)
)

func (d *sqliteDialector) Name() string { return "sqlite" }

func (d *sqliteDialector) Initialize(db *gorm.DB) error {
	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{})

	if d.conn != nil {
		db.ConnPool = d.conn
	} else {
		sqlDB, err := openPureGoSQLite(context.Background(), d.dsn)
		if err != nil {
			return err
		}
		db.ConnPool = sqlDB
	}

	for k, v := range sqliteClauseBuilders() {
		db.ClauseBuilders[k] = v
	}
	return nil
}

func sqliteClauseBuilders() map[string]clause.ClauseBuilder {
	return map[string]clause.ClauseBuilder{
		"LIMIT": func(c clause.Clause, builder clause.Builder) {
			if limit, ok := c.Expression.(clause.Limit); ok {
				var lmt = -1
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
		if field.AutoIncrement {
			return "integer"
		}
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

func (d *sqliteDialector) DefaultValueOf(*schema.Field) clause.Expression {
	return clause.Expr{SQL: "DEFAULT"}
}

func (d *sqliteDialector) BindVarTo(writer clause.Writer, _ *gorm.Statement, _ any) {
	_ = writer.WriteByte('?')
}

func (d *sqliteDialector) QuoteTo(writer clause.Writer, str string) {
	_ = writer.WriteByte('"')
	for _, r := range str {
		if r == '"' {
			_, _ = writer.WriteString(`""`)
		} else {
			_, _ = writer.WriteString(string(r))
		}
	}
	_ = writer.WriteByte('"')
}

func (d *sqliteDialector) Explain(sql string, vars ...any) string {
	return logger.ExplainSQL(sql, nil, `"`, vars...)
}

func (d *sqliteDialector) SavePoint(tx *gorm.DB, name string) error {
	return tx.Exec(`SAVEPOINT "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Error
}

func (d *sqliteDialector) RollbackTo(tx *gorm.DB, name string) error {
	return tx.Exec(`ROLLBACK TO SAVEPOINT "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Error
}

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewULID generates a 26-character uppercase Crockford Base32 ULID using the
// UTC millisecond timestamp of now and 80 bits of crypto/rand entropy.
func NewULID(now time.Time) string {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ms := now.UTC().UnixMilli()
	if ms < 0 {
		ms = 0
	}
	var raw [16]byte
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	if _, err := rand.Read(raw[6:]); err != nil {
		panic("billing: crypto/rand failed: " + err.Error())
	}

	var out [26]byte
	out[0] = crockfordAlphabet[(raw[0]&0xE0)>>5]
	out[1] = crockfordAlphabet[raw[0]&0x1F]
	out[2] = crockfordAlphabet[(raw[1]&0xF8)>>3]
	out[3] = crockfordAlphabet[((raw[1]&0x07)<<2)|((raw[2]&0xC0)>>6)]
	out[4] = crockfordAlphabet[(raw[2]&0x3E)>>1]
	out[5] = crockfordAlphabet[((raw[2]&0x01)<<4)|((raw[3]&0xF0)>>4)]
	out[6] = crockfordAlphabet[((raw[3]&0x0F)<<1)|((raw[4]&0x80)>>7)]
	out[7] = crockfordAlphabet[(raw[4]&0x7C)>>2]
	out[8] = crockfordAlphabet[((raw[4]&0x03)<<3)|((raw[5]&0xE0)>>5)]
	out[9] = crockfordAlphabet[raw[5]&0x1F]
	out[10] = crockfordAlphabet[(raw[6]&0xF8)>>3]
	out[11] = crockfordAlphabet[((raw[6]&0x07)<<2)|((raw[7]&0xC0)>>6)]
	out[12] = crockfordAlphabet[(raw[7]&0x3E)>>1]
	out[13] = crockfordAlphabet[((raw[7]&0x01)<<4)|((raw[8]&0xF0)>>4)]
	out[14] = crockfordAlphabet[((raw[8]&0x0F)<<1)|((raw[9]&0x80)>>7)]
	out[15] = crockfordAlphabet[(raw[9]&0x7C)>>2]
	out[16] = crockfordAlphabet[((raw[9]&0x03)<<3)|((raw[10]&0xE0)>>5)]
	out[17] = crockfordAlphabet[raw[10]&0x1F]
	out[18] = crockfordAlphabet[(raw[11]&0xF8)>>3]
	out[19] = crockfordAlphabet[((raw[11]&0x07)<<2)|((raw[12]&0xC0)>>6)]
	out[20] = crockfordAlphabet[(raw[12]&0x3E)>>1]
	out[21] = crockfordAlphabet[((raw[12]&0x01)<<4)|((raw[13]&0xF0)>>4)]
	out[22] = crockfordAlphabet[((raw[13]&0x0F)<<1)|((raw[14]&0x80)>>7)]
	out[23] = crockfordAlphabet[(raw[14]&0x7C)>>2]
	out[24] = crockfordAlphabet[((raw[14]&0x03)<<3)|((raw[15]&0xE0)>>5)]
	out[25] = crockfordAlphabet[raw[15]&0x1F]
	return string(out[:])
}

func trimChar26(s string) string {
	return strings.TrimRight(s, " ")
}

func trimChar26Ptr(p *string) *string {
	if p == nil {
		return nil
	}
	v := trimChar26(*p)
	return &v
}

func normalizeUTC(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}

func (s *Store) nowUTC() time.Time {
	return s.clock.Now().UTC()
}

func (s *Store) logEvent(ctx context.Context, level slog.Level, accountID, runID, outcome string, attrs ...slog.Attr) {
	if s.logger == nil {
		return
	}
	base := []slog.Attr{
		slog.String("service", s.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("outcome", outcome),
	}
	if runID != "" {
		base = append(base, slog.String("run_id", runID))
	}
	base = append(base, attrs...)
	s.logger.LogAttrs(ctx, level, "db.db_billing", base...)
}

// safeAddInt64 returns (a + b, true) when the sum fits in int64, else (0, false).
func safeAddInt64(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, false
	}
	return a + b, true
}

// safeSubInt64 returns (a - b, true) when the difference fits in int64, else (0, false).
func safeSubInt64(a, b int64) (int64, bool) {
	if b > 0 && a < math.MinInt64+b {
		return 0, false
	}
	if b < 0 && a > math.MaxInt64+b {
		return 0, false
	}
	return a - b, true
}
