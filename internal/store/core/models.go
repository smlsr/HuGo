// Package core implements GORM models, dual-dialect (PostgreSQL 17 and pure-Go
// SQLite) database connections, transactions, and pkg/ports repositories for
// the 11 tables defined in db/migrations/0001_core.sql (accounts, users,
// memberships, grants, sessions, api_keys, oidc_providers, sso_group_mappings,
// sso_states, casbin_rule, and push_tokens).
package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the SQL backend targeted by a Store.
type Dialect string

const (
	// DialectPostgres targets cloud PostgreSQL 17 via pgx/v5.
	DialectPostgres Dialect = "postgres"
	// DialectSQLite targets pure-Go SQLite via modernc.org/sqlite (no CGO).
	DialectSQLite Dialect = "sqlite"
)

// Config configures Open / OpenLazy for a core Store.
type Config struct {
	Dialect Dialect
	DSN     string
	Logger  *slog.Logger
	Clock   ports.Clock
}

// Store owns or wraps a GORM database handle for the 0001_core schema and
// implements ports.Tx along with constructors for all 11 core repositories.
type Store struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	dialect Dialect
	ownsDB  bool
	logger  *slog.Logger
	clock   ports.Clock
	spSeq   atomic.Uint64
}

var _ ports.Tx = (*Store)(nil)

const (
	ulidEncodedSize = 26
	ulidAlphabet    = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

var (
	ulidMu       sync.Mutex
	ulidLastMS   uint64
	ulidLastRand [10]byte
)

// NewULID returns a new monotonic 26-character Crockford Base32 ULID string
// matching the ^[0-9A-HJKMNP-TV-Z]{26}$ contract in docs/spec/SCHEMA.md.
func NewULID() string {
	ulidMu.Lock()
	defer ulidMu.Unlock()

	nowMS := uint64(time.Now().UTC().UnixMilli())
	if nowMS <= ulidLastMS {
		// Increment 80-bit random payload monotonically within the same millisecond.
		carry := true
		for i := len(ulidLastRand) - 1; i >= 0 && carry; i-- {
			ulidLastRand[i]++
			carry = ulidLastRand[i] == 0
		}
		if carry {
			ulidLastMS++
			if _, err := rand.Read(ulidLastRand[:]); err != nil {
				panic(fmt.Sprintf("core: ulid entropy failure: %v", err))
			}
		}
		nowMS = ulidLastMS
	} else {
		ulidLastMS = nowMS
		if _, err := rand.Read(ulidLastRand[:]); err != nil {
			panic(fmt.Sprintf("core: ulid entropy failure: %v", err))
		}
	}

	var b [16]byte
	b[0] = byte(nowMS >> 40)
	b[1] = byte(nowMS >> 32)
	b[2] = byte(nowMS >> 24)
	b[3] = byte(nowMS >> 16)
	b[4] = byte(nowMS >> 8)
	b[5] = byte(nowMS)
	copy(b[6:], ulidLastRand[:])

	var out [ulidEncodedSize]byte
	out[0] = ulidAlphabet[(b[0]&224)>>5]
	out[1] = ulidAlphabet[b[0]&31]
	out[2] = ulidAlphabet[(b[1]&248)>>3]
	out[3] = ulidAlphabet[((b[1]&7)<<2)|((b[2]&192)>>6)]
	out[4] = ulidAlphabet[(b[2]&62)>>1]
	out[5] = ulidAlphabet[((b[2]&1)<<4)|((b[3]&240)>>4)]
	out[6] = ulidAlphabet[((b[3]&15)<<1)|((b[4]&128)>>7)]
	out[7] = ulidAlphabet[(b[4]&124)>>2]
	out[8] = ulidAlphabet[((b[4]&3)<<3)|((b[5]&224)>>5)]
	out[9] = ulidAlphabet[b[5]&31]
	out[10] = ulidAlphabet[(b[6]&248)>>3]
	out[11] = ulidAlphabet[((b[6]&7)<<2)|((b[7]&192)>>6)]
	out[12] = ulidAlphabet[(b[7]&62)>>1]
	out[13] = ulidAlphabet[((b[7]&1)<<4)|((b[8]&240)>>4)]
	out[14] = ulidAlphabet[((b[8]&15)<<1)|((b[9]&128)>>7)]
	out[15] = ulidAlphabet[(b[9]&124)>>2]
	out[16] = ulidAlphabet[((b[9]&3)<<3)|((b[10]&224)>>5)]
	out[17] = ulidAlphabet[b[10]&31]
	out[18] = ulidAlphabet[(b[11]&248)>>3]
	out[19] = ulidAlphabet[((b[11]&7)<<2)|((b[12]&192)>>6)]
	out[20] = ulidAlphabet[(b[12]&62)>>1]
	out[21] = ulidAlphabet[((b[12]&1)<<4)|((b[13]&240)>>4)]
	out[22] = ulidAlphabet[((b[13]&15)<<1)|((b[14]&128)>>7)]
	out[23] = ulidAlphabet[(b[14]&124)>>2]
	out[24] = ulidAlphabet[((b[14]&3)<<3)|((b[15]&224)>>5)]
	out[25] = ulidAlphabet[b[15]&31]
	return string(out[:])
}

// IsValidULID reports whether s is a canonical 26-character Crockford Base32 ULID.
func IsValidULID(s string) bool {
	if len(s) != ulidEncodedSize {
		return false
	}
	if s[0] < '0' || s[0] > '7' {
		return false
	}
	for i := 0; i < ulidEncodedSize; i++ {
		if strings.IndexByte(ulidAlphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}

// Open opens a PostgreSQL or SQLite connection for cfg, verifies connectivity
// with a ping, and returns an owning *Store released by Close. Errors never
// include raw DSN credentials or passwords.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	return openStore(ctx, cfg, true)
}

// OpenLazy opens a PostgreSQL or SQLite pool for cfg without performing an
// eager network ping (used by composition-root wiring where readiness probes
// manage startup dependency checks).
func OpenLazy(ctx context.Context, cfg Config) (*Store, error) {
	return openStore(ctx, cfg, false)
}

func openStore(ctx context.Context, cfg Config, ping bool) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dsn := strings.TrimSpace(cfg.DSN)
	if dsn == "" {
		return nil, errors.New("core: dsn must not be empty")
	}

	var (
		sqlDB     *sql.DB
		dialector gorm.Dialector
		label     string
		err       error
	)

	switch cfg.Dialect {
	case DialectPostgres:
		label = migrate.RedactDSN(dsn)
		pgxCfg, parseErr := pgx.ParseConfig(dsn)
		if parseErr != nil {
			return nil, fmt.Errorf("core: invalid postgres dsn (%s): invalid configuration", label)
		}
		sqlDB = stdlib.OpenDB(*pgxCfg)
		dialector = postgres.New(postgres.Config{Conn: sqlDB})
	case DialectSQLite:
		label = migrate.RedactDSN(dsn)
		sqlDB, err = openSQLiteDB(ctx, dsn)
		if err != nil {
			return nil, fmt.Errorf("core: open sqlite (%s): %w", label, err)
		}
		dialector = NewSQLiteDialectorWithConn(sqlDB)
	default:
		return nil, fmt.Errorf("core: unsupported dialect %q (valid: postgres, sqlite)", cfg.Dialect)
	}

	if ping {
		if err := sqlDB.PingContext(ctx); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("core: connect %s (%s): connection failed", cfg.Dialect, label)
		}
	}

	gormDB, err := gorm.Open(dialector, &gorm.Config{
		Logger:               gormlogger.Discard,
		TranslateError:       true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("core: init gorm (%s, %s): initialization failed", cfg.Dialect, label)
	}

	s := newStore(gormDB, sqlDB, cfg.Dialect, true, cfg.Logger, cfg.Clock)
	s.logEvent(ctx, slog.LevelInfo, "opened",
		slog.String("op", "open"),
	)
	return s, nil
}

// NewFromSQLDB wraps a caller-managed *sql.DB as a core *Store. Calling Close
// on a Store returned by NewFromSQLDB does not close sqlDB.
func NewFromSQLDB(sqlDB *sql.DB, dialect Dialect, logger *slog.Logger, clock ports.Clock) (*Store, error) {
	if sqlDB == nil {
		return nil, errors.New("core: sql.DB must not be nil")
	}

	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{Conn: sqlDB})
	case DialectSQLite:
		dialector = NewSQLiteDialectorWithConn(sqlDB)
	default:
		return nil, fmt.Errorf("core: unsupported dialect %q (valid: postgres, sqlite)", dialect)
	}

	gormDB, err := gorm.Open(dialector, &gorm.Config{
		Logger:               gormlogger.Discard,
		TranslateError:       true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		return nil, fmt.Errorf("core: init gorm (%s): initialization failed", dialect)
	}

	return newStore(gormDB, sqlDB, dialect, false, logger, clock), nil
}

func newStore(gormDB *gorm.DB, sqlDB *sql.DB, dialect Dialect, ownsDB bool, logger *slog.Logger, clock ports.Clock) *Store {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &Store{
		db:      gormDB,
		sqlDB:   sqlDB,
		dialect: dialect,
		ownsDB:  ownsDB,
		logger:  logger,
		clock:   clock,
	}
}

// Close closes the underlying *sql.DB when the Store owns it.
func (s *Store) Close() error {
	if s == nil || !s.ownsDB || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// Dialect returns the configured database dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB handle for store-internal use.
func (s *Store) DB() *gorm.DB { return s.db }

// SQLDB returns the underlying *sql.DB pool.
func (s *Store) SQLDB() *sql.DB { return s.sqlDB }

// Migrate applies the 0001_core schema idempotently for the Store's dialect:
// on Postgres it runs Goose over db.CloudMigrations() (via internal/store/migrate);
// on SQLite it applies the idempotent 11-table SQLite core mirror.
func (s *Store) Migrate(ctx context.Context) error {
	if s == nil || s.sqlDB == nil {
		return errors.New("core: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var err error
	switch s.dialect {
	case DialectPostgres:
		var runner *migrate.Runner
		runner, err = migrate.NewCloud(s.sqlDB, migrate.WithLogger(s.logger))
		if err == nil {
			_, err = runner.Up(ctx)
		}
	case DialectSQLite:
		err = MigrateSQLite(ctx, s.sqlDB)
	default:
		err = fmt.Errorf("core: unsupported dialect %q", s.dialect)
	}
	if err != nil {
		s.logEvent(ctx, slog.LevelError, "migrate_failed", slog.String("op", "migrate"))
		return err
	}
	s.logEvent(ctx, slog.LevelInfo, "migrated", slog.String("op", "migrate"))
	return nil
}

// StringSliceJSON stores a []string in a Postgres jsonb column or SQLite TEXT
// column, guaranteeing valid non-null JSON ("[]") on nil slices.
type StringSliceJSON []string

// Value implements driver.Valuer.
func (s StringSliceJSON) Value() (driver.Value, error) {
	if s == nil {
		return "[]", nil
	}
	raw, err := json.Marshal([]string(s))
	if err != nil {
		return nil, fmt.Errorf("core: marshal StringSliceJSON: %w", err)
	}
	return string(raw), nil
}

// Scan implements sql.Scanner for both []byte (Postgres jsonb) and string (SQLite TEXT).
func (s *StringSliceJSON) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*s = StringSliceJSON{}
		return nil
	case []byte:
		if len(v) == 0 {
			*s = StringSliceJSON{}
			return nil
		}
		var out []string
		if err := json.Unmarshal(v, &out); err != nil {
			return fmt.Errorf("core: unmarshal StringSliceJSON: %w", err)
		}
		if out == nil {
			out = []string{}
		}
		*s = StringSliceJSON(out)
		return nil
	case string:
		if strings.TrimSpace(v) == "" {
			*s = StringSliceJSON{}
			return nil
		}
		var out []string
		if err := json.Unmarshal([]byte(v), &out); err != nil {
			return fmt.Errorf("core: unmarshal StringSliceJSON: %w", err)
		}
		if out == nil {
			out = []string{}
		}
		*s = StringSliceJSON(out)
		return nil
	default:
		return fmt.Errorf("core: unsupported StringSliceJSON scan type %T", src)
	}
}

// GormDBDataType selects jsonb on PostgreSQL and text on SQLite.
func (StringSliceJSON) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	switch db.Dialector.Name() {
	case string(DialectPostgres):
		return "jsonb"
	default:
		return "text"
	}
}

func trimBPChar(s string) string {
	return strings.TrimRight(s, " ")
}

func normTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC().Truncate(time.Microsecond)
}

func normTimePtr(tp *time.Time) *time.Time {
	if tp == nil {
		return nil
	}
	t := normTime(*tp)
	return &t
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// --- 0001_core GORM models (11 tables) ---

// Account maps table `accounts` (global scope).
type Account struct {
	ID        string    `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	Name      string    `gorm:"column:name;not null" json:"name"`
	Slug      string    `gorm:"column:slug;not null;uniqueIndex" json:"slug"`
	PlanID    string    `gorm:"column:plan_id;not null" json:"plan_id"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (Account) TableName() string { return "accounts" }

func (a *Account) normalize() {
	a.ID = trimBPChar(a.ID)
	a.CreatedAt = normTime(a.CreatedAt)
}

func (a *Account) AfterFind(_ *gorm.DB) error {
	a.normalize()
	return nil
}

// User maps table `users` (global scope).
type User struct {
	ID          string    `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	Email       string    `gorm:"column:email;not null;uniqueIndex" json:"email"`
	DisplayName *string   `gorm:"column:display_name" json:"display_name,omitempty"`
	AuthType    string    `gorm:"column:auth_type;not null" json:"auth_type"`
	IDP         *string   `gorm:"column:idp" json:"idp,omitempty"`
	IDPSubject  *string   `gorm:"column:idp_subject;index:idx_users_idp_subject" json:"idp_subject,omitempty"`
	Status      string    `gorm:"column:status;not null" json:"status"`
	CreatedAt   time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (User) TableName() string { return "users" }

func (u *User) normalize() {
	u.ID = trimBPChar(u.ID)
	u.DisplayName = cloneStringPtr(u.DisplayName)
	u.IDP = cloneStringPtr(u.IDP)
	u.IDPSubject = cloneStringPtr(u.IDPSubject)
	u.CreatedAt = normTime(u.CreatedAt)
}

func (u *User) AfterFind(_ *gorm.DB) error {
	u.normalize()
	return nil
}

// Membership maps table `memberships` (tenant scope).
type Membership struct {
	ID        string    `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID string    `gorm:"column:account_id;not null;type:char(26);index:idx_memberships_account" json:"account_id"`
	UserID    string    `gorm:"column:user_id;not null;type:char(26)" json:"user_id"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (Membership) TableName() string { return "memberships" }

func (m *Membership) normalize() {
	m.ID = trimBPChar(m.ID)
	m.AccountID = trimBPChar(m.AccountID)
	m.UserID = trimBPChar(m.UserID)
	m.CreatedAt = normTime(m.CreatedAt)
}

func (m *Membership) AfterFind(_ *gorm.DB) error {
	m.normalize()
	return nil
}

// Grant maps table `grants` (tenant scope).
type Grant struct {
	ID        string    `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID string    `gorm:"column:account_id;not null;type:char(26);index:idx_grants_account" json:"account_id"`
	UserID    string    `gorm:"column:user_id;not null;type:char(26)" json:"user_id"`
	Role      string    `gorm:"column:role;not null" json:"role"`
	ScopeType string    `gorm:"column:scope_type;not null" json:"scope_type"`
	ScopeID   string    `gorm:"column:scope_id;not null" json:"scope_id"`
	GrantedBy string    `gorm:"column:granted_by;not null" json:"granted_by"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (Grant) TableName() string { return "grants" }

func (g *Grant) normalize() {
	g.ID = trimBPChar(g.ID)
	g.AccountID = trimBPChar(g.AccountID)
	g.UserID = trimBPChar(g.UserID)
	g.CreatedAt = normTime(g.CreatedAt)
}

func (g *Grant) AfterFind(_ *gorm.DB) error {
	g.normalize()
	return nil
}

// Session maps table `sessions` (global scope; carries account_id FK).
type Session struct {
	ID          string     `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	UserID      string     `gorm:"column:user_id;not null;type:char(26)" json:"user_id"`
	AccountID   string     `gorm:"column:account_id;not null;type:char(26)" json:"account_id"`
	RefreshHash string     `gorm:"column:refresh_hash;not null;uniqueIndex" json:"-"`
	ExpiresAt   time.Time  `gorm:"column:expires_at;not null" json:"expires_at"`
	RevokedAt   *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
}

func (Session) TableName() string { return "sessions" }

func (s *Session) normalize() {
	s.ID = trimBPChar(s.ID)
	s.UserID = trimBPChar(s.UserID)
	s.AccountID = trimBPChar(s.AccountID)
	s.ExpiresAt = normTime(s.ExpiresAt)
	s.RevokedAt = normTimePtr(s.RevokedAt)
}

func (s *Session) AfterFind(_ *gorm.DB) error {
	s.normalize()
	return nil
}

// APIKey maps table `api_keys` (tenant scope).
type APIKey struct {
	ID         string          `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID  string          `gorm:"column:account_id;not null;type:char(26);index:idx_api_keys_account" json:"account_id"`
	Name       string          `gorm:"column:name;not null" json:"name"`
	KeyHash    string          `gorm:"column:key_hash;not null;uniqueIndex" json:"-"`
	Scopes     StringSliceJSON `gorm:"column:scopes;not null" json:"scopes"`
	LastUsedAt *time.Time      `gorm:"column:last_used_at" json:"last_used_at,omitempty"`
	RevokedAt  *time.Time      `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	CreatedAt  time.Time       `gorm:"column:created_at;not null" json:"created_at"`
}

func (APIKey) TableName() string { return "api_keys" }

func (k *APIKey) normalize() {
	k.ID = trimBPChar(k.ID)
	k.AccountID = trimBPChar(k.AccountID)
	if k.Scopes == nil {
		k.Scopes = StringSliceJSON{}
	}
	k.LastUsedAt = normTimePtr(k.LastUsedAt)
	k.RevokedAt = normTimePtr(k.RevokedAt)
	k.CreatedAt = normTime(k.CreatedAt)
}

func (k *APIKey) AfterFind(_ *gorm.DB) error {
	k.normalize()
	return nil
}

// OIDCProvider maps table `oidc_providers` (tenant scope).
type OIDCProvider struct {
	ID           string          `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID    string          `gorm:"column:account_id;not null;type:char(26);index:idx_oidc_providers_account" json:"account_id"`
	IDP          string          `gorm:"column:idp;not null" json:"idp"`
	Issuer       string          `gorm:"column:issuer;not null" json:"issuer"`
	ClientID     string          `gorm:"column:client_id;not null" json:"client_id"`
	SecretRef    *string         `gorm:"column:secret_ref" json:"-"`
	RedirectURIs StringSliceJSON `gorm:"column:redirect_uris;not null" json:"redirect_uris"`
	Enabled      bool            `gorm:"column:enabled;not null" json:"enabled"`
}

func (OIDCProvider) TableName() string { return "oidc_providers" }

func (p *OIDCProvider) normalize() {
	p.ID = trimBPChar(p.ID)
	p.AccountID = trimBPChar(p.AccountID)
	p.SecretRef = cloneStringPtr(p.SecretRef)
	if p.RedirectURIs == nil {
		p.RedirectURIs = StringSliceJSON{}
	}
}

func (p *OIDCProvider) AfterFind(_ *gorm.DB) error {
	p.normalize()
	return nil
}

// SSOGroupMapping maps table `sso_group_mappings` (tenant scope).
type SSOGroupMapping struct {
	ID        string `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID string `gorm:"column:account_id;not null;type:char(26);index:idx_sso_group_mappings_account" json:"account_id"`
	IDP       string `gorm:"column:idp;not null" json:"idp"`
	IDPGroup  string `gorm:"column:idp_group;not null" json:"idp_group"`
	Role      string `gorm:"column:role;not null" json:"role"`
	ScopeType string `gorm:"column:scope_type;not null" json:"scope_type"`
	ScopeID   string `gorm:"column:scope_id;not null" json:"scope_id"`
}

func (SSOGroupMapping) TableName() string { return "sso_group_mappings" }

func (m *SSOGroupMapping) normalize() {
	m.ID = trimBPChar(m.ID)
	m.AccountID = trimBPChar(m.AccountID)
}

func (m *SSOGroupMapping) AfterFind(_ *gorm.DB) error {
	m.normalize()
	return nil
}

// SSOState maps table `sso_states` (global scope; PK is state text).
type SSOState struct {
	State     string    `gorm:"column:state;primaryKey" json:"state"`
	Pending   []byte    `gorm:"column:pending;not null" json:"-"`
	ExpiresAt time.Time `gorm:"column:expires_at;not null;index:idx_sso_states_expires_at" json:"expires_at"`
}

func (SSOState) TableName() string { return "sso_states" }

func (s *SSOState) normalize() {
	if s.Pending == nil {
		s.Pending = []byte{}
	}
	s.ExpiresAt = normTime(s.ExpiresAt)
}

func (s *SSOState) AfterFind(_ *gorm.DB) error {
	s.normalize()
	return nil
}

// CasbinRule maps table `casbin_rule` (global scope; PK is bigserial id).
type CasbinRule struct {
	ID    int64   `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	PType string  `gorm:"column:ptype;not null" json:"ptype"`
	V0    *string `gorm:"column:v0" json:"v0,omitempty"`
	V1    *string `gorm:"column:v1" json:"v1,omitempty"`
	V2    *string `gorm:"column:v2" json:"v2,omitempty"`
	V3    *string `gorm:"column:v3" json:"v3,omitempty"`
	V4    *string `gorm:"column:v4" json:"v4,omitempty"`
	V5    *string `gorm:"column:v5" json:"v5,omitempty"`
}

func (CasbinRule) TableName() string { return "casbin_rule" }

func (r *CasbinRule) normalize() {
	r.V0 = cloneStringPtr(r.V0)
	r.V1 = cloneStringPtr(r.V1)
	r.V2 = cloneStringPtr(r.V2)
	r.V3 = cloneStringPtr(r.V3)
	r.V4 = cloneStringPtr(r.V4)
	r.V5 = cloneStringPtr(r.V5)
}

func (r *CasbinRule) AfterFind(_ *gorm.DB) error {
	r.normalize()
	return nil
}

// PushToken maps table `push_tokens` (tenant scope).
type PushToken struct {
	ID        string    `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID string    `gorm:"column:account_id;not null;type:char(26);index:idx_push_tokens_account" json:"account_id"`
	UserID    string    `gorm:"column:user_id;not null;type:char(26)" json:"user_id"`
	Platform  string    `gorm:"column:platform;not null" json:"platform"`
	Token     string    `gorm:"column:token;not null;uniqueIndex" json:"-"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (PushToken) TableName() string { return "push_tokens" }

func (p *PushToken) normalize() {
	p.ID = trimBPChar(p.ID)
	p.AccountID = trimBPChar(p.AccountID)
	p.UserID = trimBPChar(p.UserID)
	p.CreatedAt = normTime(p.CreatedAt)
}

func (p *PushToken) AfterFind(_ *gorm.DB) error {
	p.normalize()
	return nil
}
