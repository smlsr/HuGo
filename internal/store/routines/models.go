// Package routines provides GORM-backed Postgres and pure-Go SQLite
// repositories for HUGO's routines schema (db/migrations/0005_routines.sql and
// db/migrations/bot/0001_bot.sql): routines, routine_triggers, routine_runs,
// routine_items, webhook_endpoints, and inbound_emails.
package routines

import (
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the SQL backend served by a Store.
type Dialect string

const (
	// DialectPostgres targets cloud PostgreSQL 17 (db/migrations/0005_routines.sql).
	DialectPostgres Dialect = "postgres"

	// DialectSQLite targets the local bot SQLite store (db/migrations/bot/0001_bot.sql)
	// using pure-Go modernc.org/sqlite with zero CGO.
	DialectSQLite Dialect = "sqlite"
)

// ErrUnsupportedDialect is returned when an unknown Dialect is supplied.
var ErrUnsupportedDialect = errors.New("routines: unsupported dialect")

// ParseDialect parses a configuration dialect name into a canonical Dialect.
func ParseDialect(raw string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "postgres", "postgresql", "pg":
		return DialectPostgres, nil
	case "sqlite", "sqlite3":
		return DialectSQLite, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedDialect, raw)
	}
}

// NewDialector constructs the GORM dialector for dialect backed by sqlDB.
// SQLite uses a pure-Go modernc.org/sqlite dialector so CGO_ENABLED=0 builds
// work without mattn/go-sqlite3 or glebarez/sqlite.
func NewDialector(dialect Dialect, sqlDB *sql.DB) (gorm.Dialector, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: sql.DB must not be nil", ports.ErrInvalidInput)
	}
	switch dialect {
	case DialectPostgres:
		return postgres.New(postgres.Config{
			Conn:                 sqlDB,
			PreferSimpleProtocol: false,
		}), nil
	case DialectSQLite:
		return &sqliteDialector{conn: sqlDB}, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedDialect, dialect)
	}
}

// sqliteDialector is a pure-Go GORM dialector backed by modernc.org/sqlite.
type sqliteDialector struct {
	conn gorm.ConnPool
}

var (
	_ gorm.Dialector       = (*sqliteDialector)(nil)
	_ gorm.ErrorTranslator = (*sqliteDialector)(nil)
)

func (d *sqliteDialector) Name() string { return "sqlite" }

func (d *sqliteDialector) Initialize(db *gorm.DB) error {
	if d.conn == nil {
		return fmt.Errorf("%w: sqlite connection pool must not be nil", ports.ErrInvalidInput)
	}
	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{
		LastInsertIDReversed: true,
	})
	db.ConnPool = d.conn
	return nil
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

func (d *sqliteDialector) DefaultValueOf(_ *schema.Field) clause.Expression {
	return clause.Expr{SQL: "DEFAULT"}
}

func (d *sqliteDialector) BindVarTo(writer clause.Writer, _ *gorm.Statement, _ any) {
	_ = writer.WriteByte('?')
}

func (d *sqliteDialector) QuoteTo(writer clause.Writer, str string) {
	var (
		underQuoted, selfQuoted bool
		continuousBacktick      int8
		shiftDelimiter          int8
	)
	for _, v := range []byte(str) {
		switch v {
		case '"':
			continuousBacktick++
			if continuousBacktick == 2 {
				_, _ = writer.WriteString(`""`)
				continuousBacktick = 0
			}
		case '.':
			if continuousBacktick > 0 || !selfQuoted {
				shiftDelimiter = 0
				underQuoted = false
				continuousBacktick = 0
				_ = writer.WriteByte('"')
			}
			_ = writer.WriteByte(v)
			continue
		default:
			if shiftDelimiter-continuousBacktick <= 0 && !underQuoted {
				_ = writer.WriteByte('"')
				underQuoted = true
				if selfQuoted = continuousBacktick > 0; selfQuoted {
					continuousBacktick--
				}
			}
			for ; continuousBacktick > 0; continuousBacktick-- {
				_, _ = writer.WriteString(`""`)
			}
			_ = writer.WriteByte(v)
		}
		shiftDelimiter++
	}
	if continuousBacktick > 0 && !selfQuoted {
		_, _ = writer.WriteString(`""`)
	}
	_ = writer.WriteByte('"')
}

func (d *sqliteDialector) Explain(sqlStr string, vars ...any) string {
	return logger.ExplainSQL(sqlStr, nil, `'`, vars...)
}

func (d *sqliteDialector) Translate(err error) error {
	var sqlErr *sqlite.Error
	if errors.As(err, &sqlErr) {
		switch sqlErr.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return fmt.Errorf("%w: %v", gorm.ErrDuplicatedKey, err)
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return fmt.Errorf("%w: %v", gorm.ErrForeignKeyViolated, err)
		}
	}
	return err
}

// JSONB stores raw JSON payloads transparently as JSONB on PostgreSQL and TEXT
// on SQLite.
type JSONB []byte

// Value validates and encodes JSONB for database drivers. Empty/nil values map
// to SQL NULL so nullable JSONB columns stay NULL when unset.
func (j JSONB) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, nil
	}
	if !json.Valid(j) {
		return nil, fmt.Errorf("%w: invalid json payload", ports.ErrInvalidInput)
	}
	return string(j), nil
}

// Scan decodes JSONB/TEXT values from PostgreSQL or SQLite into a defensive copy.
func (j *JSONB) Scan(src any) error {
	if j == nil {
		return errors.New("routines: scan into nil JSONB")
	}
	switch v := src.(type) {
	case nil:
		*j = nil
		return nil
	case []byte:
		if len(v) == 0 {
			*j = nil
			return nil
		}
		out := make([]byte, len(v))
		copy(out, v)
		*j = out
		return nil
	case string:
		if len(v) == 0 {
			*j = nil
			return nil
		}
		*j = []byte(v)
		return nil
	default:
		return fmt.Errorf("routines: unsupported JSONB scan type %T", src)
	}
}

// MarshalJSON implements json.Marshaler.
func (j JSONB) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return j, nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (j *JSONB) UnmarshalJSON(data []byte) error {
	if j == nil {
		return errors.New("routines: unmarshal into nil JSONB")
	}
	if len(data) == 0 || string(data) == "null" {
		*j = nil
		return nil
	}
	out := make([]byte, len(data))
	copy(out, data)
	*j = out
	return nil
}

// Clone returns an independent copy of j.
func (j JSONB) Clone() JSONB {
	if j == nil {
		return nil
	}
	out := make(JSONB, len(j))
	copy(out, j)
	return out
}

// GormDataType implements schema.GormDataTypeInterface.
func (JSONB) GormDataType() string { return "json" }

// GormDBDataType implements migrator.GormDataTypeInterface so the same model
// maps to jsonb on PostgreSQL and text on SQLite.
func (JSONB) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == "postgres" {
		return "jsonb"
	}
	return "text"
}

const crockfordBase32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewULID generates a 26-character Crockford Base32 ULID using the current UTC
// millisecond timestamp and 80 bits of crypto/rand entropy.
func NewULID() string {
	return newULIDAt(time.Now().UTC())
}

func newULIDAt(t time.Time) string {
	var raw [16]byte
	ms := uint64(t.UTC().UnixMilli())
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	_, _ = rand.Read(raw[6:])

	var out [26]byte
	out[0] = crockfordBase32[(raw[0]&224)>>5]
	out[1] = crockfordBase32[raw[0]&31]
	out[2] = crockfordBase32[(raw[1]&248)>>3]
	out[3] = crockfordBase32[((raw[1]&7)<<2)|((raw[2]&192)>>6)]
	out[4] = crockfordBase32[(raw[2]&62)>>1]
	out[5] = crockfordBase32[((raw[2]&1)<<4)|((raw[3]&240)>>4)]
	out[6] = crockfordBase32[((raw[3]&15)<<1)|((raw[4]&128)>>7)]
	out[7] = crockfordBase32[(raw[4]&124)>>2]
	out[8] = crockfordBase32[((raw[4]&3)<<3)|((raw[5]&224)>>5)]
	out[9] = crockfordBase32[raw[5]&31]

	out[10] = crockfordBase32[(raw[6]&248)>>3]
	out[11] = crockfordBase32[((raw[6]&7)<<2)|((raw[7]&192)>>6)]
	out[12] = crockfordBase32[(raw[7]&62)>>1]
	out[13] = crockfordBase32[((raw[7]&1)<<4)|((raw[8]&240)>>4)]
	out[14] = crockfordBase32[((raw[8]&15)<<1)|((raw[9]&128)>>7)]
	out[15] = crockfordBase32[(raw[9]&124)>>2]
	out[16] = crockfordBase32[((raw[9]&3)<<3)|((raw[10]&224)>>5)]
	out[17] = crockfordBase32[raw[10]&31]
	out[18] = crockfordBase32[(raw[11]&248)>>3]
	out[19] = crockfordBase32[((raw[11]&7)<<2)|((raw[12]&192)>>6)]
	out[20] = crockfordBase32[(raw[12]&62)>>1]
	out[21] = crockfordBase32[((raw[12]&1)<<4)|((raw[13]&240)>>4)]
	out[22] = crockfordBase32[((raw[13]&15)<<1)|((raw[14]&128)>>7)]
	out[23] = crockfordBase32[(raw[14]&124)>>2]
	out[24] = crockfordBase32[((raw[14]&3)<<3)|((raw[15]&224)>>5)]
	out[25] = crockfordBase32[raw[15]&31]
	return string(out[:])
}

// TrimULID strips trailing spaces added by PostgreSQL char(26) (bpchar) columns
// when a test or caller supplies an identifier shorter than 26 characters.
func TrimULID(s string) string {
	return strings.TrimRight(s, " ")
}

func trimULIDPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := TrimULID(*p)
	return &v
}

// Routine maps to the `routines` table (tenant + bot).
type Routine struct {
	ID            string `gorm:"column:id;type:char(26);primaryKey"`
	AccountID     string `gorm:"column:account_id;type:char(26);not null;index:idx_routines_account"`
	BotID         string `gorm:"column:bot_id;type:char(26);not null;index:idx_routines_bot_id"`
	Name          string `gorm:"column:name;type:text;not null"`
	Instruction   string `gorm:"column:instruction;type:text;not null"`
	Model         JSONB  `gorm:"column:model"`
	Enabled       bool   `gorm:"column:enabled;not null"`
	RememberItems bool   `gorm:"column:remember_items;not null"`
	Retry         string `gorm:"column:retry;type:text;not null"`
	Version       int64  `gorm:"column:version;not null"`
}

// TableName returns the canonical SQL table name for Routine.
func (Routine) TableName() string { return "routines" }

// AfterFind normalizes PostgreSQL bpchar padding on ULID columns.
func (r *Routine) AfterFind(_ *gorm.DB) error {
	r.ID = TrimULID(r.ID)
	r.AccountID = TrimULID(r.AccountID)
	r.BotID = TrimULID(r.BotID)
	return nil
}

// RoutineTrigger maps to the `routine_triggers` table (tenant + bot).
type RoutineTrigger struct {
	ID        string `gorm:"column:id;type:char(26);primaryKey"`
	AccountID string `gorm:"column:account_id;type:char(26);not null;index:idx_routine_triggers_account"`
	RoutineID string `gorm:"column:routine_id;type:char(26);not null;index:idx_routine_triggers_routine_id"`
	Kind      string `gorm:"column:kind;type:text;not null"`
	Spec      JSONB  `gorm:"column:spec;not null"`
}

// TableName returns the canonical SQL table name for RoutineTrigger.
func (RoutineTrigger) TableName() string { return "routine_triggers" }

// AfterFind normalizes PostgreSQL bpchar padding on ULID columns.
func (t *RoutineTrigger) AfterFind(_ *gorm.DB) error {
	t.ID = TrimULID(t.ID)
	t.AccountID = TrimULID(t.AccountID)
	t.RoutineID = TrimULID(t.RoutineID)
	return nil
}

// RoutineRun maps to the `routine_runs` table (tenant + bot), keyed by unique
// fire_id to guarantee at-most-once execution across cloud, host, and companion.
type RoutineRun struct {
	FireID      string    `gorm:"column:fire_id;type:text;primaryKey"`
	AccountID   string    `gorm:"column:account_id;type:char(26);not null;index:idx_routine_runs_account"`
	RoutineID   string    `gorm:"column:routine_id;type:char(26);not null;index:idx_routine_runs_routine_id"`
	TriggerID   string    `gorm:"column:trigger_id;type:char(26);not null"`
	ScheduledAt time.Time `gorm:"column:scheduled_at;not null"`
	Status      string    `gorm:"column:status;type:text;not null"`
	RunID       *string   `gorm:"column:run_id;type:char(26)"`
	DeviceID    *string   `gorm:"column:device_id;type:char(26)"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
}

// TableName returns the canonical SQL table name for RoutineRun.
func (RoutineRun) TableName() string { return "routine_runs" }

// AfterFind normalizes PostgreSQL bpchar padding and UTC timestamps.
func (r *RoutineRun) AfterFind(_ *gorm.DB) error {
	r.AccountID = TrimULID(r.AccountID)
	r.RoutineID = TrimULID(r.RoutineID)
	r.TriggerID = TrimULID(r.TriggerID)
	r.RunID = trimULIDPtr(r.RunID)
	r.DeviceID = trimULIDPtr(r.DeviceID)
	if !r.ScheduledAt.IsZero() {
		r.ScheduledAt = r.ScheduledAt.UTC()
	}
	if !r.CreatedAt.IsZero() {
		r.CreatedAt = r.CreatedAt.UTC()
	}
	return nil
}

// RoutineItem maps to the `routine_items` table (tenant + bot) with composite
// primary key (routine_id, item_key) for 30-day reported-item deduplication.
type RoutineItem struct {
	RoutineID string    `gorm:"column:routine_id;type:char(26);primaryKey"`
	ItemKey   string    `gorm:"column:item_key;type:text;primaryKey"`
	AccountID string    `gorm:"column:account_id;type:char(26);not null;index:idx_routine_items_account"`
	SeenAt    time.Time `gorm:"column:seen_at;not null"`
}

// TableName returns the canonical SQL table name for RoutineItem.
func (RoutineItem) TableName() string { return "routine_items" }

// CompositeID encodes (RoutineID, ItemKey) as "<routine_id>:<item_key>" for
// single-string Repo[RoutineItem] lookups.
func (i RoutineItem) CompositeID() string {
	return FormatRoutineItemID(i.RoutineID, i.ItemKey)
}

// FormatRoutineItemID formats a routine_id and item_key into a composite ID.
func FormatRoutineItemID(routineID, itemKey string) string {
	return routineID + ":" + itemKey
}

// ParseRoutineItemID splits a "<routine_id>:<item_key>" composite ID.
func ParseRoutineItemID(id string) (routineID, itemKey string, ok bool) {
	rID, key, found := strings.Cut(id, ":")
	if !found || strings.TrimSpace(rID) == "" || key == "" {
		return "", "", false
	}
	return rID, key, true
}

// AfterFind normalizes PostgreSQL bpchar padding and UTC timestamps.
func (i *RoutineItem) AfterFind(_ *gorm.DB) error {
	i.RoutineID = TrimULID(i.RoutineID)
	i.AccountID = TrimULID(i.AccountID)
	if !i.SeenAt.IsZero() {
		i.SeenAt = i.SeenAt.UTC()
	}
	return nil
}

// WebhookEndpoint maps to the cloud-only `webhook_endpoints` table (tenant).
type WebhookEndpoint struct {
	ID         string    `gorm:"column:id;type:char(26);primaryKey"`
	AccountID  string    `gorm:"column:account_id;type:char(26);not null;index:idx_webhook_endpoints_account"`
	RoutineID  string    `gorm:"column:routine_id;type:char(26);not null"`
	SecretHash string    `gorm:"column:secret_hash;type:text;not null"`
	CreatedAt  time.Time `gorm:"column:created_at;not null"`
}

// TableName returns the canonical SQL table name for WebhookEndpoint.
func (WebhookEndpoint) TableName() string { return "webhook_endpoints" }

// AfterFind normalizes PostgreSQL bpchar padding and UTC timestamps.
func (w *WebhookEndpoint) AfterFind(_ *gorm.DB) error {
	w.ID = TrimULID(w.ID)
	w.AccountID = TrimULID(w.AccountID)
	w.RoutineID = TrimULID(w.RoutineID)
	if !w.CreatedAt.IsZero() {
		w.CreatedAt = w.CreatedAt.UTC()
	}
	return nil
}

// InboundEmail maps to the cloud-only `inbound_emails` table (tenant).
type InboundEmail struct {
	ID         string    `gorm:"column:id;type:char(26);primaryKey"`
	AccountID  string    `gorm:"column:account_id;type:char(26);not null;index:idx_inbound_emails_account"`
	BotID      string    `gorm:"column:bot_id;type:char(26);not null"`
	FromAddr   string    `gorm:"column:from_addr;type:text;not null"`
	Subject    *string   `gorm:"column:subject;type:text"`
	BlobSHA    string    `gorm:"column:blob_sha;type:text;not null"`
	ReceivedAt time.Time `gorm:"column:received_at;not null"`
}

// TableName returns the canonical SQL table name for InboundEmail.
func (InboundEmail) TableName() string { return "inbound_emails" }

// AfterFind normalizes PostgreSQL bpchar padding and UTC timestamps.
func (e *InboundEmail) AfterFind(_ *gorm.DB) error {
	e.ID = TrimULID(e.ID)
	e.AccountID = TrimULID(e.AccountID)
	e.BotID = TrimULID(e.BotID)
	if !e.ReceivedAt.IsZero() {
		e.ReceivedAt = e.ReceivedAt.UTC()
	}
	return nil
}
