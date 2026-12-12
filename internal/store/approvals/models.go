// Package approvals implements HUGO's GORM-backed store for the
// 0004_approvals_audit schema group (`approvals`, `policy_rules`, and
// `audit_events`) across PostgreSQL 17 (cloud) and pure-Go SQLite (bot, via
// modernc.org/sqlite).
package approvals

import (
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect selects the underlying SQL dialect for GORM (Postgres in hugo-cloud,
// pure-Go SQLite in hugod).
type Dialect = migrate.Dialect

const (
	// DialectPostgres targets cloud PostgreSQL 17 via gorm.io/driver/postgres.
	DialectPostgres Dialect = migrate.DialectPostgres

	// DialectSQLite targets local bot SQLite via pure-Go modernc.org/sqlite.
	DialectSQLite Dialect = migrate.DialectSQLite
)

// ApprovalStatus values persisted in `approvals.status`.
const (
	ApprovalStatusOpen      = "open"
	ApprovalStatusAnswered  = "answered"
	ApprovalStatusExpired   = "expired"
	ApprovalStatusCancelled = "cancelled"
)

// JSONBytes stores arbitrary JSON documents as `jsonb` on PostgreSQL and `text`
// on SQLite while validating JSON well-formedness on write.
type JSONBytes json.RawMessage

// Value implements driver.Valuer. Empty or nil values default to `{}`.
func (j JSONBytes) Value() (driver.Value, error) {
	trimmed := strings.TrimSpace(string(j))
	if trimmed == "" {
		return "{}", nil
	}
	if !json.Valid([]byte(trimmed)) {
		return nil, fmt.Errorf("%w: invalid json value", ports.ErrInvalidInput)
	}
	return trimmed, nil
}

// Scan implements sql.Scanner across Postgres jsonb ([]byte/string) and SQLite TEXT.
func (j *JSONBytes) Scan(src any) error {
	if src == nil {
		*j = JSONBytes("{}")
		return nil
	}
	switch v := src.(type) {
	case []byte:
		if len(v) == 0 {
			*j = JSONBytes("{}")
			return nil
		}
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = JSONBytes(cp)
		return nil
	case string:
		if strings.TrimSpace(v) == "" {
			*j = JSONBytes("{}")
			return nil
		}
		*j = JSONBytes(v)
		return nil
	default:
		return fmt.Errorf("%w: unsupported json scan type %T", ports.ErrInvalidInput, src)
	}
}

// MarshalJSON implements json.Marshaler.
func (j JSONBytes) MarshalJSON() ([]byte, error) {
	trimmed := strings.TrimSpace(string(j))
	if trimmed == "" {
		return []byte("{}"), nil
	}
	return []byte(trimmed), nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (j *JSONBytes) UnmarshalJSON(data []byte) error {
	if len(data) == 0 {
		*j = JSONBytes("{}")
		return nil
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	*j = JSONBytes(cp)
	return nil
}

// GormDBDataType selects `jsonb` for Postgres and `text` for SQLite.
func (JSONBytes) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == string(DialectPostgres) {
		return "jsonb"
	}
	return "text"
}

// Approval is the GORM model for the `approvals` table (SCHEMA.md 0004_approvals_audit).
type Approval struct {
	ID         string     `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID  string     `gorm:"column:account_id;not null;index:idx_approvals_account;type:char(26)" json:"account_id"`
	RunID      string     `gorm:"column:run_id;not null;type:char(26)" json:"run_id"`
	ToolCallID string     `gorm:"column:tool_call_id;not null;type:char(26)" json:"tool_call_id"`
	Kind       string     `gorm:"column:kind;not null" json:"kind"`
	Summary    string     `gorm:"column:summary;not null" json:"summary"`
	Detail     JSONBytes  `gorm:"column:detail;not null" json:"detail"`
	Status     string     `gorm:"column:status;not null;index:idx_approvals_status" json:"status"`
	Answer     *string    `gorm:"column:answer" json:"answer,omitempty"`
	AnsweredBy *string    `gorm:"column:answered_by;type:char(26)" json:"answered_by,omitempty"`
	AnsweredAt *time.Time `gorm:"column:answered_at" json:"answered_at,omitempty"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the canonical SQL table name for Approval.
func (Approval) TableName() string { return "approvals" }

// AfterFind trims Postgres char(26) right-padding and normalizes timestamps to UTC.
func (a *Approval) AfterFind(_ *gorm.DB) error {
	a.normalize()
	return nil
}

func (a *Approval) normalize() {
	a.ID = trimFixedID(a.ID)
	a.AccountID = trimFixedID(a.AccountID)
	a.RunID = trimFixedID(a.RunID)
	a.ToolCallID = trimFixedID(a.ToolCallID)
	a.AnsweredBy = trimFixedIDPtr(a.AnsweredBy)
	if !a.CreatedAt.IsZero() {
		a.CreatedAt = a.CreatedAt.UTC().Truncate(time.Microsecond)
	}
	if a.AnsweredAt != nil && !a.AnsweredAt.IsZero() {
		t := a.AnsweredAt.UTC().Truncate(time.Microsecond)
		a.AnsweredAt = &t
	}
	if len(a.Detail) == 0 {
		a.Detail = JSONBytes("{}")
	}
}

// PolicyRule is the GORM model for the `policy_rules` table (SCHEMA.md 0004_approvals_audit).
type PolicyRule struct {
	ID                string  `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID         string  `gorm:"column:account_id;not null;index:idx_policy_rules_account;type:char(26)" json:"account_id"`
	Scope             string  `gorm:"column:scope;not null" json:"scope"`
	RuleID            string  `gorm:"column:rule_id;not null" json:"rule_id"`
	WhenCEL           string  `gorm:"column:when_cel;not null" json:"when_cel"`
	Then              string  `gorm:"column:then;not null" json:"then"`
	Reason            *string `gorm:"column:reason" json:"reason,omitempty"`
	GrantedOnKindCard bool    `gorm:"column:granted_on_kind_card;not null" json:"granted_on_kind_card"`
	Version           int64   `gorm:"column:version;not null" json:"version"`
}

// TableName returns the canonical SQL table name for PolicyRule.
func (PolicyRule) TableName() string { return "policy_rules" }

// AfterFind trims Postgres char(26) right-padding.
func (p *PolicyRule) AfterFind(_ *gorm.DB) error {
	p.normalize()
	return nil
}

func (p *PolicyRule) normalize() {
	p.ID = trimFixedID(p.ID)
	p.AccountID = trimFixedID(p.AccountID)
}

// AuditEvent is the GORM model for the `audit_events` table (SCHEMA.md 0004_approvals_audit).
type AuditEvent struct {
	ID        string    `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID string    `gorm:"column:account_id;not null;index:idx_audit_events_account;type:char(26)" json:"account_id"`
	At        time.Time `gorm:"column:at;not null;index:idx_audit_events_at" json:"at"`
	Actor     string    `gorm:"column:actor;not null" json:"actor"`
	BotID     *string   `gorm:"column:bot_id;type:char(26)" json:"bot_id,omitempty"`
	RunID     *string   `gorm:"column:run_id;type:char(26)" json:"run_id,omitempty"`
	Action    string    `gorm:"column:action;not null" json:"action"`
	Kind      *string   `gorm:"column:kind" json:"kind,omitempty"`
	Target    *string   `gorm:"column:target" json:"target,omitempty"`
	RuleID    *string   `gorm:"column:rule_id" json:"rule_id,omitempty"`
	Outcome   string    `gorm:"column:outcome;not null" json:"outcome"`
	HashPrev  string    `gorm:"column:hash_prev;not null" json:"hash_prev"`
	Hash      string    `gorm:"column:hash;not null" json:"hash"`
}

// TableName returns the canonical SQL table name for AuditEvent.
func (AuditEvent) TableName() string { return "audit_events" }

// AfterFind trims Postgres char(26) right-padding and normalizes timestamps to UTC microseconds.
func (e *AuditEvent) AfterFind(_ *gorm.DB) error {
	e.normalize()
	return nil
}

func (e *AuditEvent) normalize() {
	e.ID = trimFixedID(e.ID)
	e.AccountID = trimFixedID(e.AccountID)
	e.BotID = trimFixedIDPtr(e.BotID)
	e.RunID = trimFixedIDPtr(e.RunID)
	if !e.At.IsZero() {
		e.At = e.At.UTC().Truncate(time.Microsecond)
	}
}

func trimFixedID(s string) string {
	return strings.TrimRight(s, " ")
}

func trimFixedIDPtr(p *string) *string {
	if p == nil {
		return nil
	}
	trimmed := strings.TrimRight(*p, " ")
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// NewDialector returns a GORM dialector for dialect backed by sqlDB.
// PostgreSQL uses gorm.io/driver/postgres; SQLite uses a pure-Go dialector
// backed directly by modernc.org/sqlite (zero CGO, no third-party fork).
func NewDialector(dialect Dialect, sqlDB *sql.DB) (gorm.Dialector, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: sql.DB must not be nil", ports.ErrInvalidInput)
	}
	switch dialect {
	case DialectPostgres:
		return postgres.New(postgres.Config{
			Conn: sqlDB,
		}), nil
	case DialectSQLite:
		return &moderncSQLiteDialector{conn: sqlDB}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
}

// moderncSQLiteDialector implements gorm.Dialector directly over an existing
// pure-Go modernc.org/sqlite *sql.DB handle.
type moderncSQLiteDialector struct {
	conn *sql.DB
}

var _ gorm.Dialector = (*moderncSQLiteDialector)(nil)

func (d *moderncSQLiteDialector) Name() string { return string(DialectSQLite) }

func (d *moderncSQLiteDialector) Initialize(db *gorm.DB) error {
	if d.conn == nil {
		return errors.New("approvals: sqlite conn must not be nil")
	}
	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
		LastInsertIDReversed: true,
	})
	db.ConnPool = d.conn
	db.ClauseBuilders["LIMIT"] = func(c clause.Clause, builder clause.Builder) {
		if limit, ok := c.Expression.(clause.Limit); ok {
			var lmt = -1
			if limit.Limit != nil && *limit.Limit >= 0 {
				lmt = *limit.Limit
			}
			if lmt >= 0 || limit.Offset > 0 {
				_, _ = builder.WriteString("LIMIT ")
				_, _ = builder.WriteString(strconv.Itoa(lmt))
			}
			if limit.Offset > 0 {
				_, _ = builder.WriteString(" OFFSET ")
				_, _ = builder.WriteString(strconv.Itoa(limit.Offset))
			}
		}
	}
	return nil
}

func (d *moderncSQLiteDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return migrator.Migrator{
		Config: migrator.Config{
			DB:        db,
			Dialector: d,
		},
	}
}

func (d *moderncSQLiteDialector) DataTypeOf(field *schema.Field) string {
	switch field.DataType {
	case schema.Bool:
		return "boolean"
	case schema.Int, schema.Uint:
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

func (d *moderncSQLiteDialector) DefaultValueOf(_ *schema.Field) clause.Expression {
	return clause.Expr{SQL: "NULL"}
}

func (d *moderncSQLiteDialector) BindVarTo(writer clause.Writer, _ *gorm.Statement, _ any) {
	_ = writer.WriteByte('?')
}

func (d *moderncSQLiteDialector) QuoteTo(writer clause.Writer, str string) {
	parts := strings.Split(str, ".")
	for i, part := range parts {
		if i > 0 {
			_ = writer.WriteByte('.')
		}
		_ = writer.WriteByte('"')
		_, _ = writer.WriteString(strings.ReplaceAll(part, `"`, `""`))
		_ = writer.WriteByte('"')
	}
}

func (d *moderncSQLiteDialector) Explain(sqlStr string, vars ...any) string {
	return gormlogger.ExplainSQL(sqlStr, nil, `"`, vars...)
}

// --- ULID helpers (26-char Crockford Base32) ---

const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var ulidDecodeTable = func() [256]int8 {
	var t [256]int8
	for i := range t {
		t[i] = -1
	}
	for i := 0; i < len(ulidAlphabet); i++ {
		c := ulidAlphabet[i]
		t[c] = int8(i)
		if c >= 'A' && c <= 'Z' {
			t[c-'A'+'a'] = int8(i)
		}
	}
	return t
}()

// NewULID generates a 26-character Crockford Base32 ULID for timestamp ts.
func NewULID(ts time.Time) (string, error) {
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	ms := ts.UTC().UnixMilli()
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
		return "", fmt.Errorf("approvals: ulid rand: %w", err)
	}
	return encodeULID(raw), nil
}

// NextMonotonicULID generates a 26-character ULID guaranteed to sort strictly
// after prev (lexicographically) even when multiple events share a millisecond.
func NextMonotonicULID(ts time.Time, prev string) (string, error) {
	candidate, err := NewULID(ts)
	if err != nil {
		return "", err
	}
	prev = strings.TrimSpace(prev)
	if prev == "" || candidate > prev {
		return candidate, nil
	}
	prevRaw, ok := decodeULID(prev)
	if !ok {
		return "", fmt.Errorf("%w: previous audit id %q is not a valid ULID", ports.ErrConflict, prev)
	}
	// Increment the 80-bit random suffix (bytes 6..15); overflow into timestamp
	// only if all 80 bits are saturated.
	carry := true
	for i := 15; i >= 0 && carry; i-- {
		prevRaw[i]++
		carry = prevRaw[i] == 0
	}
	if carry {
		return "", fmt.Errorf("%w: ulid overflow", ports.ErrConflict)
	}
	return encodeULID(prevRaw), nil
}

func encodeULID(b [16]byte) string {
	var out [26]byte
	// 48-bit timestamp -> 10 Crockford Base32 chars.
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
	// 80-bit entropy -> 16 Crockford Base32 chars.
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

func decodeULID(s string) ([16]byte, bool) {
	var b [16]byte
	if len(s) != 26 {
		return b, false
	}
	var v [26]byte
	for i := 0; i < 26; i++ {
		d := ulidDecodeTable[s[i]]
		if d < 0 {
			return b, false
		}
		v[i] = byte(d)
	}
	if v[0] > 7 {
		return b, false
	}
	b[0] = (v[0] << 5) | v[1]
	b[1] = (v[2] << 3) | (v[3] >> 2)
	b[2] = (v[3] << 6) | (v[4] << 1) | (v[5] >> 4)
	b[3] = (v[5] << 4) | (v[6] >> 1)
	b[4] = (v[6] << 7) | (v[7] << 2) | (v[8] >> 3)
	b[5] = (v[8] << 5) | v[9]
	b[6] = (v[10] << 3) | (v[11] >> 2)
	b[7] = (v[11] << 6) | (v[12] << 1) | (v[13] >> 4)
	b[8] = (v[13] << 4) | (v[14] >> 1)
	b[9] = (v[14] << 7) | (v[15] << 2) | (v[16] >> 3)
	b[10] = (v[16] << 5) | v[17]
	b[11] = (v[18] << 3) | (v[19] >> 2)
	b[12] = (v[19] << 6) | (v[20] << 1) | (v[21] >> 4)
	b[13] = (v[21] << 4) | (v[22] >> 1)
	b[14] = (v[22] << 7) | (v[23] << 2) | (v[24] >> 3)
	b[15] = (v[24] << 5) | v[25]
	return b, true
}

// Option configures a Store.
type Option func(*storeConfig)

type storeConfig struct {
	clock       ports.Clock
	logger      *slog.Logger
	serviceName string
}

// WithClock attaches a ports.Clock (useful for deterministic timestamps in tests).
func WithClock(clock ports.Clock) Option {
	return func(c *storeConfig) {
		if clock != nil {
			c.clock = clock
		}
	}
}

// WithLogger attaches a structured slog.Logger for db.db_approvals events.
func WithLogger(logger *slog.Logger) Option {
	return func(c *storeConfig) {
		if logger != nil {
			c.logger = logger
		}
	}
}

// WithServiceName overrides the service label in structured logs.
func WithServiceName(name string) Option {
	return func(c *storeConfig) {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			c.serviceName = trimmed
		}
	}
}
