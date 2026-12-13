// Package kv implements the GORM models and tenant-scoped repository over
// `kv_entries` (cloud migration 0025_kv_calendar.sql and bot SQLite mirror
// 0010_kv_calendar.sql) for CAP-MEM-KV-CALENDAR-01 (D-082).
package kv

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the target SQL backend shared by kv_entries models.
type Dialect string

const (
	// DialectPostgres targets PostgreSQL 17 (cloud store).
	DialectPostgres Dialect = "postgres"

	// DialectSQLite targets pure-Go SQLite via modernc.org/sqlite (bot store).
	DialectSQLite Dialect = "sqlite"
)

// Valid reports whether d is a supported storage dialect.
func (d Dialect) Valid() bool {
	return d == DialectPostgres || d == DialectSQLite
}

// Repository registry keys for hugo-cloud and hugod composition roots.
const (
	RepoNameStore   = "kv.store"
	RepoNameEntries = "kv.entries"
)

// Valid KV namespaces (D-082).
const (
	NamespaceBot     = "bot"
	NamespaceTask    = "task"
	NamespaceAccount = "account"
)

// Valid KV value types (validated on write).
const (
	ValueTypeString   = "string"
	ValueTypeNumber   = "number"
	ValueTypeBoolean  = "boolean"
	ValueTypeJSON     = "json"
	ValueTypeDatetime = "datetime"
	ValueTypeList     = "list"
)

// Valid provenance origins.
const (
	ProvenancePerson  = "person"
	ProvenanceBot     = "bot"
	ProvenanceImport  = "import"
	ProvenanceRoutine = "routine"
	ProvenanceA2A     = "a2a"
)

// Valid actor kinds for updated_by_kind.
const (
	ActorUser   = "user"
	ActorBot    = "bot"
	ActorSystem = "system"
)

// Operational defaults and schema limits (D-082 / 0025_kv_calendar.sql).
const (
	DefaultMaxValueBytes = 65536
	DefaultMaxKeysPerBot = 1000
	MaxTags              = 8
	MinTTLSeconds        = 1
	MaxTTLSeconds        = 31536000
	DefaultPageLimit     = 50
	MaxPageLimit         = 200
)

var (
	// KeyRegex enforces 0025_kv_calendar.sql CHECK constraint on kv_entries.key.
	KeyRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

	// TaskSlugRegex enforces clean task namespace slugs.
	TaskSlugRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

	// ErrTooLarge indicates an encoded KV value exceeds the configured byte limit.
	ErrTooLarge = fmt.Errorf("%w: value exceeds maximum encoded size", ports.ErrInvalidInput)

	// ErrKeyLimitExceeded indicates a bot has reached the maximum number of keys.
	ErrKeyLimitExceeded = fmt.Errorf("%w: bot KV key limit exceeded", ports.ErrConflict)
)

// ConflictError wraps ports.ErrConflict with the current stored version so
// callers can surface optimistic-concurrency details (HTTP 409).
type ConflictError struct {
	CurrentVersion int64
	Message        string
}

func (e *ConflictError) Error() string {
	if e == nil {
		return ports.ErrConflict.Error()
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("kv version conflict (current_version=%d)", e.CurrentVersion)
}

func (e *ConflictError) Unwrap() error {
	return ports.ErrConflict
}

// JSON stores a raw JSON document mapped to Postgres jsonb and SQLite text.
type JSON json.RawMessage

// Value implements driver.Valuer.
func (j JSON) Value() (driver.Value, error) {
	if len(j) == 0 {
		return "null", nil
	}
	if !json.Valid(j) {
		return nil, fmt.Errorf("%w: invalid json value", ports.ErrInvalidInput)
	}
	return string(j), nil
}

// Scan implements sql.Scanner.
func (j *JSON) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	switch v := value.(type) {
	case []byte:
		if len(v) == 0 {
			*j = nil
			return nil
		}
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = JSON(cp)
		return nil
	case string:
		if v == "" {
			*j = nil
			return nil
		}
		*j = JSON([]byte(v))
		return nil
	default:
		return fmt.Errorf("store/kv: cannot scan %T into JSON", value)
	}
}

// MarshalJSON implements json.Marshaler.
func (j JSON) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return []byte(j), nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (j *JSON) UnmarshalJSON(data []byte) error {
	if len(data) == 0 {
		*j = nil
		return nil
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	*j = JSON(cp)
	return nil
}

// Entry is the GORM model for table `kv_entries`.
type Entry struct {
	AccountID     string     `gorm:"column:account_id;primaryKey"`
	Namespace     string     `gorm:"column:namespace;primaryKey"`
	BotID         string     `gorm:"column:bot_id;primaryKey"`
	TaskSlug      string     `gorm:"column:task_slug;primaryKey"`
	Key           string     `gorm:"column:key;primaryKey"`
	Value         JSON       `gorm:"column:value;not null"`
	ValueType     string     `gorm:"column:value_type;not null"`
	Version       int64      `gorm:"column:version;not null"`
	Pinned        bool       `gorm:"column:pinned;not null"`
	Provenance    string     `gorm:"column:provenance;not null"`
	Tainted       bool       `gorm:"column:tainted;not null"`
	Tags          JSON       `gorm:"column:tags;not null"`
	SizeBytes     int        `gorm:"column:size_bytes;not null"`
	TTLSeconds    *int       `gorm:"column:ttl_seconds"`
	ExpiresAt     *time.Time `gorm:"column:expires_at"`
	UpdatedByKind string     `gorm:"column:updated_by_kind;not null"`
	UpdatedByID   string     `gorm:"column:updated_by_id;not null"`
	CreatedAt     time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt     time.Time  `gorm:"column:updated_at;not null"`
}

// TableName returns the canonical SQL table name.
func (Entry) TableName() string { return "kv_entries" }

// TagList decodes the JSON tags array into a clean Go string slice.
func (e Entry) TagList() []string {
	if len(e.Tags) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(e.Tags, &out); err != nil {
		return nil
	}
	return out
}

// IsExpired reports whether e has a TTL expiration at or before now.
func (e Entry) IsExpired(now time.Time) bool {
	if e.ExpiresAt == nil {
		return false
	}
	return !e.ExpiresAt.UTC().After(now.UTC())
}

// Option customizes a Store.
type Option func(*storeConfig)

type storeConfig struct {
	clock         ports.Clock
	logger        *slog.Logger
	maxValueBytes int
	maxKeysPerBot int
}

// WithClock overrides the clock used for timestamps and TTL checks.
func WithClock(c ports.Clock) Option {
	return func(cfg *storeConfig) {
		if c != nil {
			cfg.clock = c
		}
	}
}

// WithLogger overrides the structured logger used by the store.
func WithLogger(l *slog.Logger) Option {
	return func(cfg *storeConfig) {
		if l != nil {
			cfg.logger = l
		}
	}
}

// WithMaxValueBytes overrides the encoded value byte limit (default 65536).
func WithMaxValueBytes(n int) Option {
	return func(cfg *storeConfig) {
		if n > 0 {
			cfg.maxValueBytes = n
		}
	}
}

// WithMaxKeysPerBot overrides the per-bot key cap (default 1000).
func WithMaxKeysPerBot(n int) Option {
	return func(cfg *storeConfig) {
		if n > 0 {
			cfg.maxKeysPerBot = n
		}
	}
}

// Store manages GORM access and transactions over `kv_entries` for both
// Postgres (cloud) and SQLite (bot).
type Store struct {
	db            *gorm.DB
	sqlDB         *sql.DB
	ownsSQL       bool
	dialect       Dialect
	clock         ports.Clock
	logger        *slog.Logger
	maxValueBytes int
	maxKeysPerBot int
	repo          *Repo
}

type txCtxKey struct{}

// Open opens a Postgres or SQLite database and constructs a KV Store.
func Open(dialect Dialect, dsn string, opts ...Option) (*Store, error) {
	if !dialect.Valid() {
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty database dsn", ports.ErrInvalidInput)
	}
	driverName := "pgx"
	if dialect == DialectSQLite {
		driverName = "sqlite"
		trimmed = normalizeSQLiteDSN(trimmed)
	}
	sqlDB, err := sql.Open(driverName, trimmed)
	if err != nil {
		return nil, fmt.Errorf("store/kv open %s: %w", dialect, err)
	}
	if dialect == DialectSQLite {
		sqlDB.SetMaxOpenConns(1)
	}
	st, err := New(dialect, sqlDB, opts...)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	st.ownsSQL = true
	return st, nil
}

// New constructs a KV Store over an existing *sql.DB handle.
func New(dialect Dialect, sqlDB *sql.DB, opts ...Option) (*Store, error) {
	if !dialect.Valid() {
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: sql.DB must not be nil", ports.ErrInvalidInput)
	}
	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{
			Conn:                 sqlDB,
			PreferSimpleProtocol: false,
		})
	case DialectSQLite:
		dialector = newSQLiteDialector(sqlDB)
	}
	gdb, err := gorm.Open(dialector, &gorm.Config{
		Logger:                 logger.Default.LogMode(logger.Silent),
		SkipDefaultTransaction: true,
		NamingStrategy:         schema.NamingStrategy{SingularTable: false},
	})
	if err != nil {
		return nil, fmt.Errorf("store/kv gorm open (%s): %w", dialect, err)
	}
	return NewFromGORM(gdb, dialect, opts...)
}

// NewFromGORM wraps an already-initialized *gorm.DB handle.
func NewFromGORM(gdb *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if !dialect.Valid() {
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
	if gdb == nil {
		return nil, fmt.Errorf("%w: gorm.DB must not be nil", ports.ErrInvalidInput)
	}
	cfg := storeConfig{
		clock:         ports.RealClock{},
		logger:        slog.New(slog.DiscardHandler),
		maxValueBytes: DefaultMaxValueBytes,
		maxKeysPerBot: DefaultMaxKeysPerBot,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	sqlDB, _ := gdb.DB()
	s := &Store{
		db:            gdb,
		sqlDB:         sqlDB,
		dialect:       dialect,
		clock:         cfg.clock,
		logger:        cfg.logger,
		maxValueBytes: cfg.maxValueBytes,
		maxKeysPerBot: cfg.maxKeysPerBot,
	}
	s.repo = &Repo{store: s}
	return s, nil
}

// Close releases the underlying SQL connection pool if owned by Store.
func (s *Store) Close() error {
	if s == nil || !s.ownsSQL || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// SQLDB returns the underlying *sql.DB handle.
func (s *Store) SQLDB() *sql.DB { return s.sqlDB }

// Dialect returns the active storage dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// Entries returns the tenant-scoped KV entry repository.
func (s *Store) Entries() *Repo { return s.repo }

// MaxValueBytes returns the configured encoded value size limit.
func (s *Store) MaxValueBytes() int { return s.maxValueBytes }

// MaxKeysPerBot returns the configured per-bot key limit.
func (s *Store) MaxKeysPerBot() int { return s.maxKeysPerBot }

// EnsureSQLiteSchema applies the embedded bot migrations (including 0010_kv_calendar.sql)
// when running on SQLite.
func (s *Store) EnsureSQLiteSchema(ctx context.Context) error {
	if s == nil || s.dialect != DialectSQLite || s.sqlDB == nil {
		return nil
	}
	return MigrateSQLite(ctx, s.sqlDB)
}

// InTx executes fn inside a SQL transaction (supporting nested savepoints) and
// stamps Postgres RLS `app.account_id` when a tenant account is on ctx.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("%w: store is not initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if parentTx, ok := ctx.Value(txCtxKey{}).(*gorm.DB); ok && parentTx != nil {
		return parentTx.WithContext(ctx).Transaction(func(sp *gorm.DB) error {
			return fn(context.WithValue(ctx, txCtxKey{}, sp))
		})
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if acctID, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(acctID) != "" {
				if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", strings.TrimSpace(acctID)).Error; err != nil {
					return err
				}
			}
		}
		return fn(context.WithValue(ctx, txCtxKey{}, tx))
	})
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if tx, ok := ctx.Value(txCtxKey{}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.db.WithContext(ctx)
}

func (s *Store) nowUTC() time.Time {
	return s.clock.Now().UTC().Truncate(time.Microsecond)
}

func normalizeSQLiteDSN(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == ":memory:" {
		return "file:kv_mem?mode=memory&cache=shared&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"
	}
	if strings.HasPrefix(trimmed, "file:") {
		if u, err := url.Parse(trimmed); err == nil {
			q := u.Query()
			if !strings.Contains(strings.ToLower(trimmed), "foreign_keys") {
				q.Add("_pragma", "foreign_keys(ON)")
			}
			if !strings.Contains(strings.ToLower(trimmed), "busy_timeout") {
				q.Add("_pragma", "busy_timeout(5000)")
			}
			u.RawQuery = q.Encode()
			return u.String()
		}
		return trimmed
	}
	return "file:" + trimmed + "?_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"
}

func normalizeTimestamp(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

// ValidateNamespaceKey validates namespace, botID, taskSlug, and key according
// to 0025_kv_calendar.sql constraints.
func ValidateNamespaceKey(namespace, botID, taskSlug, key string) error {
	switch namespace {
	case NamespaceBot:
		if strings.TrimSpace(botID) == "" {
			return fmt.Errorf("%w: bot_id is required for bot namespace", ports.ErrInvalidInput)
		}
		if strings.TrimSpace(taskSlug) != "" {
			return fmt.Errorf("%w: task_slug must be empty for bot namespace", ports.ErrInvalidInput)
		}
	case NamespaceTask:
		if strings.TrimSpace(botID) == "" {
			return fmt.Errorf("%w: bot_id is required for task namespace", ports.ErrInvalidInput)
		}
		if !TaskSlugRegex.MatchString(taskSlug) {
			return fmt.Errorf("%w: invalid task_slug", ports.ErrInvalidInput)
		}
	case NamespaceAccount:
		if strings.TrimSpace(botID) != "" {
			return fmt.Errorf("%w: bot_id must be empty for account namespace", ports.ErrInvalidInput)
		}
		if strings.TrimSpace(taskSlug) != "" {
			return fmt.Errorf("%w: task_slug must be empty for account namespace", ports.ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w: unsupported namespace %q", ports.ErrInvalidInput, namespace)
	}
	if !KeyRegex.MatchString(key) {
		return fmt.Errorf("%w: invalid kv key", ports.ErrInvalidInput)
	}
	return nil
}

// ValidValueType reports whether vt is a supported kv_entries.value_type.
func ValidValueType(vt string) bool {
	switch vt {
	case ValueTypeString, ValueTypeNumber, ValueTypeBoolean, ValueTypeJSON, ValueTypeDatetime, ValueTypeList:
		return true
	default:
		return false
	}
}

// ValidProvenance reports whether p is a supported kv_entries.provenance.
func ValidProvenance(p string) bool {
	switch p {
	case ProvenancePerson, ProvenanceBot, ProvenanceImport, ProvenanceRoutine, ProvenanceA2A:
		return true
	default:
		return false
	}
}

// ValidActorKind reports whether k is a supported kv_entries.updated_by_kind.
func ValidActorKind(k string) bool {
	switch k {
	case ActorUser, ActorBot, ActorSystem:
		return true
	default:
		return false
	}
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "sqlstate 23505")
}
