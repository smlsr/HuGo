// Package devices provides GORM models and tenant-scoped repositories for the
// 0002_devices_sync schema group (devices, device_links, device_events,
// commands, bot_leases, and blobs) on PostgreSQL and pure-Go SQLite.
package devices

import (
	"bytes"
	"crypto/rand"
	"database/sql/driver"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect selects the target SQL engine and column-type mapping for GORM models
// and locking syntax.
type Dialect string

const (
	// DialectPostgres targets the cloud PostgreSQL database (jsonb, bytea,
	// timestamptz, char(26), SELECT ... FOR UPDATE).
	DialectPostgres Dialect = "postgres"

	// DialectSQLite targets the local pure-Go SQLite database (text, blob,
	// datetime, text, serialized single-writer transactions).
	DialectSQLite Dialect = "sqlite"
)

// Validate reports whether d is a supported Dialect.
func (d Dialect) Validate() error {
	switch d {
	case DialectPostgres, DialectSQLite:
		return nil
	default:
		return fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, d)
	}
}

// DialectFromMigrate converts a migrate.Dialect to a devices.Dialect.
func DialectFromMigrate(d migrate.Dialect) (Dialect, error) {
	out := Dialect(d)
	if err := out.Validate(); err != nil {
		return "", err
	}
	return out, nil
}

// ToMigrateDialect converts d to migrate.Dialect.
func (d Dialect) ToMigrateDialect() migrate.Dialect {
	return migrate.Dialect(d)
}

// JSONType returns the SQL column type for JSON payloads on this dialect.
func (d Dialect) JSONType() string {
	if d == DialectSQLite {
		return "text"
	}
	return "jsonb"
}

// BytesType returns the SQL column type for binary columns on this dialect.
func (d Dialect) BytesType() string {
	if d == DialectSQLite {
		return "blob"
	}
	return "bytea"
}

// TimestampType returns the SQL column type for timestamps on this dialect.
func (d Dialect) TimestampType() string {
	if d == DialectSQLite {
		return "datetime"
	}
	return "timestamptz"
}

// ULIDType returns the SQL column type for 26-char ULID columns on this dialect.
func (d Dialect) ULIDType() string {
	if d == DialectSQLite {
		return "text"
	}
	return "char(26)"
}

// Device kind values from docs/spec/SCHEMA.md and api/openapi/paths/devices.yaml.
const (
	DeviceKindDesktop   = "desktop"
	DeviceKindServer    = "server"
	DeviceKindCompanion = "companion"
)

// VirtualCloudDeviceIDPrefix prefixes deterministic per-account synthetic
// cloud-executor device rows used solely to satisfy the device_events FK.
// Crockford Base32 ULIDs never contain 'L', so real device IDs cannot collide.
const VirtualCloudDeviceIDPrefix = "01CLD"

// IsVirtualCloudDeviceID reports whether id is a synthetic cloud-executor
// device row that must stay hidden from user-facing device listings and
// offline/host device routing.
func IsVirtualCloudDeviceID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), VirtualCloudDeviceIDPrefix)
}

// CloudRunClaimEventType is the internal device_events provenance marker
// written synchronously when CloudExecutor claims a run so peer API replicas
// detect cloud runs via SQL. It is not a registered AsyncAPI event type and
// must be filtered out of user-facing SSE and WebSocket event streams.
const CloudRunClaimEventType = "cloud.run.claimed"

// IsValidDeviceKind reports whether kind is a permitted devices.kind value.
func IsValidDeviceKind(kind string) bool {
	switch kind {
	case DeviceKindDesktop, DeviceKindServer, DeviceKindCompanion:
		return true
	default:
		return false
	}
}

// Command status values aligned with pkg/ports/remote.go.
const (
	CommandStatusPending   = string(ports.CommandStatusPending)
	CommandStatusDelivered = string(ports.CommandStatusDelivered)
	CommandStatusApplied   = string(ports.CommandStatusApplied)
	CommandStatusRejected  = string(ports.CommandStatusRejected)
)

// IsValidCommandStatus reports whether status is a permitted commands.status value.
func IsValidCommandStatus(status string) bool {
	switch status {
	case CommandStatusPending, CommandStatusDelivered, CommandStatusApplied, CommandStatusRejected:
		return true
	default:
		return false
	}
}

// IsTerminalCommandStatus reports whether a command status is final and must
// not transition further.
func IsTerminalCommandStatus(status string) bool {
	return status == CommandStatusApplied || status == CommandStatusRejected
}

// ErrLinkExpired indicates that a device_links row exists for the supplied code
// but its expires_at timestamp is at or before the current clock instant.
var ErrLinkExpired = errors.New("devices: device link expired")

// JSONB stores a JSON document backed by jsonb on PostgreSQL and TEXT on SQLite.
// Returning a string from Value ensures pgx binds jsonb cleanly while
// modernc.org/sqlite stores TEXT rather than BLOB.
type JSONB json.RawMessage

// Value implements driver.Valuer. Empty JSONB defaults to "{}" so non-nullable
// JSON columns always store valid JSON; use *JSONB for nullable columns.
func (j JSONB) Value() (driver.Value, error) {
	trimmed := bytes.TrimSpace(j)
	if len(trimmed) == 0 {
		return "{}", nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: invalid json value", ports.ErrInvalidInput)
	}
	return string(trimmed), nil
}

// Scan implements sql.Scanner, copying driver-owned buffers.
func (j *JSONB) Scan(src any) error {
	if j == nil {
		return errors.New("devices: scan into nil JSONB")
	}
	switch v := src.(type) {
	case nil:
		*j = nil
		return nil
	case []byte:
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = JSONB(cp)
		return nil
	case string:
		*j = JSONB([]byte(v))
		return nil
	default:
		return fmt.Errorf("devices: unsupported JSONB scan type %T", src)
	}
}

// GormDBDataType selects jsonb on PostgreSQL and text on SQLite.
func (JSONB) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == string(DialectSQLite) {
		return "text"
	}
	return "jsonb"
}

// MarshalJSON implements json.Marshaler.
func (j JSONB) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return json.RawMessage(j).MarshalJSON()
}

// UnmarshalJSON implements json.Unmarshaler.
func (j *JSONB) UnmarshalJSON(data []byte) error {
	var raw json.RawMessage
	if err := raw.UnmarshalJSON(data); err != nil {
		return err
	}
	*j = JSONB(raw)
	return nil
}

func cloneJSONB(src JSONB) JSONB {
	if src == nil {
		return nil
	}
	cp := make([]byte, len(src))
	copy(cp, src)
	return JSONB(cp)
}

func cloneJSONBPtr(src *JSONB) *JSONB {
	if src == nil {
		return nil
	}
	cp := cloneJSONB(*src)
	return &cp
}

func cloneBytes(src []byte) []byte {
	if src == nil {
		return nil
	}
	cp := make([]byte, len(src))
	copy(cp, src)
	return cp
}

func cloneStringPtr(src *string) *string {
	if src == nil {
		return nil
	}
	v := *src
	return &v
}

func normalizeTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

func normalizeTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	n := normalizeTime(*t)
	return &n
}

func trimChar26(s string) string {
	return strings.TrimRight(s, " ")
}

func trimChar26Ptr(s *string) *string {
	if s == nil {
		return nil
	}
	v := trimChar26(*s)
	return &v
}

func validateChar26(val string, field string) error {
	if val == "" || strings.TrimSpace(val) != val {
		return fmt.Errorf("%w: %s must be a non-empty identifier without surrounding whitespace", ports.ErrInvalidInput, field)
	}
	if len(val) > 26 {
		return fmt.Errorf("%w: %s exceeds 26 bytes", ports.ErrInvalidInput, field)
	}
	for i := 0; i < len(val); i++ {
		if val[i] < 0x21 || val[i] > 0x7e {
			return fmt.Errorf("%w: %s contains invalid character", ports.ErrInvalidInput, field)
		}
	}
	return nil
}

func validateSeqDeviceID(val string) error {
	if err := validateChar26(val, "device_id"); err != nil {
		return err
	}
	if strings.ContainsRune(val, ':') {
		return fmt.Errorf("%w: device_id must not contain ':'", ports.ErrInvalidInput)
	}
	return nil
}

const crockfordBase32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewULID generates a 26-character Crockford Base32 ULID stamped with now
// (48-bit Unix millisecond timestamp + 80-bit cryptographic randomness).
func NewULID(now time.Time) string {
	var raw [16]byte
	ms := uint64(max(now.UTC().UnixMilli(), 0))
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], ms)
	copy(raw[0:6], ts[2:8])
	_, _ = rand.Read(raw[6:16])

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

// FormatSeqID encodes a composite (device_id, seq/cseq) primary key into a
// canonical string whose lexicographic order matches SQL (device_id ASC, seq ASC).
func FormatSeqID(deviceID string, seq int64) string {
	return fmt.Sprintf("%s:%020d", deviceID, seq)
}

// ParseSeqID decodes a composite "<device_id>:<seq>" key produced by FormatSeqID
// (or a plain non-negative decimal sequence suffix).
func ParseSeqID(id string) (string, int64, bool) {
	idx := strings.LastIndexByte(id, ':')
	if idx <= 0 || idx == len(id)-1 {
		return "", 0, false
	}
	deviceID := id[:idx]
	seqPart := id[idx+1:]
	if err := validateSeqDeviceID(deviceID); err != nil {
		return "", 0, false
	}
	seq, err := strconv.ParseInt(seqPart, 10, 64)
	if err != nil || seq < 0 {
		return "", 0, false
	}
	return deviceID, seq, true
}

// Device models the devices table (tenant + bot scope).
type Device struct {
	ID              string     `gorm:"column:id;primaryKey;size:26;not null" json:"id"`
	AccountID       string     `gorm:"column:account_id;size:26;not null;index:idx_devices_account" json:"account_id"`
	Name            string     `gorm:"column:name;type:text;not null" json:"name"`
	Kind            string     `gorm:"column:kind;type:text;not null" json:"kind"`
	PublicKey       []byte     `gorm:"column:public_key;not null" json:"public_key"`
	Version         *string    `gorm:"column:version;type:text" json:"version,omitempty"`
	LastSeenAt      *time.Time `gorm:"column:last_seen_at" json:"last_seen_at,omitempty"`
	RevokedAt       *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	CreatedByUserID *string    `gorm:"column:created_by_user_id;size:26" json:"created_by_user_id,omitempty"`
	RunByUserID     *string    `gorm:"column:run_by_user_id;size:26" json:"run_by_user_id,omitempty"`
}

// TableName returns the canonical SQL table name for Device.
func (Device) TableName() string { return "devices" }

func (d *Device) normalize() {
	d.ID = trimChar26(d.ID)
	d.AccountID = trimChar26(d.AccountID)
	d.PublicKey = cloneBytes(d.PublicKey)
	d.Version = cloneStringPtr(d.Version)
	d.LastSeenAt = normalizeTimePtr(d.LastSeenAt)
	d.RevokedAt = normalizeTimePtr(d.RevokedAt)
	d.CreatedAt = normalizeTime(d.CreatedAt)
	d.CreatedByUserID = trimChar26Ptr(cloneStringPtr(d.CreatedByUserID))
	d.RunByUserID = trimChar26Ptr(cloneStringPtr(d.RunByUserID))
}

// AfterFind trims PostgreSQL char(26) padding and normalizes timestamps to UTC.
func (d *Device) AfterFind(_ *gorm.DB) error {
	d.normalize()
	return nil
}

// DeviceLink models the device_links table (global scope; account_id and
// approved_by are null until a signed-in user approves the link).
type DeviceLink struct {
	DeviceCode string    `gorm:"column:device_code;primaryKey;type:text;not null" json:"device_code"`
	UserCode   string    `gorm:"column:user_code;type:text;not null;uniqueIndex" json:"user_code"`
	PublicKey  []byte    `gorm:"column:public_key;not null" json:"public_key"`
	AccountID  *string   `gorm:"column:account_id;size:26" json:"account_id,omitempty"`
	ApprovedBy *string   `gorm:"column:approved_by;size:26" json:"approved_by,omitempty"`
	ExpiresAt  time.Time `gorm:"column:expires_at;not null" json:"expires_at"`
}

// TableName returns the canonical SQL table name for DeviceLink.
func (DeviceLink) TableName() string { return "device_links" }

func (l *DeviceLink) normalize() {
	l.PublicKey = cloneBytes(l.PublicKey)
	l.AccountID = trimChar26Ptr(l.AccountID)
	l.ApprovedBy = trimChar26Ptr(l.ApprovedBy)
	l.ExpiresAt = normalizeTime(l.ExpiresAt)
}

// AfterFind trims PostgreSQL char(26) padding and normalizes timestamps to UTC.
func (l *DeviceLink) AfterFind(_ *gorm.DB) error {
	l.normalize()
	return nil
}

// DeviceEvent models the device_events table (tenant scope; composite PK
// (device_id, seq)).
type DeviceEvent struct {
	DeviceID   string    `gorm:"column:device_id;primaryKey;size:26;not null" json:"device_id"`
	Seq        int64     `gorm:"column:seq;primaryKey;autoIncrement:false;not null" json:"seq"`
	AccountID  string    `gorm:"column:account_id;size:26;not null;index:idx_device_events_account" json:"account_id"`
	Fence      int64     `gorm:"column:fence;not null" json:"fence"`
	Type       string    `gorm:"column:type;type:text;not null;index:idx_device_events_type" json:"type"`
	Payload    JSONB     `gorm:"column:payload;not null" json:"payload"`
	ReceivedAt time.Time `gorm:"column:received_at;not null" json:"received_at"`
}

// TableName returns the canonical SQL table name for DeviceEvent.
func (DeviceEvent) TableName() string { return "device_events" }

// CompositeID returns the canonical "<device_id>:<20-digit-seq>" identifier.
func (e DeviceEvent) CompositeID() string {
	return FormatSeqID(e.DeviceID, e.Seq)
}

func (e *DeviceEvent) normalize() {
	e.DeviceID = trimChar26(e.DeviceID)
	e.AccountID = trimChar26(e.AccountID)
	e.Payload = cloneJSONB(e.Payload)
	e.ReceivedAt = normalizeTime(e.ReceivedAt)
}

// AfterFind trims PostgreSQL char(26) padding and normalizes timestamps to UTC.
func (e *DeviceEvent) AfterFind(_ *gorm.DB) error {
	e.normalize()
	return nil
}

// Command models the commands table (tenant + bot scope; composite PK
// (device_id, cseq)).
type Command struct {
	DeviceID  string    `gorm:"column:device_id;primaryKey;size:26;not null" json:"device_id"`
	CSeq      int64     `gorm:"column:cseq;primaryKey;autoIncrement:false;not null" json:"cseq"`
	AccountID string    `gorm:"column:account_id;size:26;not null;index:idx_commands_account" json:"account_id"`
	Type      string    `gorm:"column:type;type:text;not null" json:"type"`
	Payload   JSONB     `gorm:"column:payload;not null" json:"payload"`
	Status    string    `gorm:"column:status;type:text;not null" json:"status"`
	Result    *JSONB    `gorm:"column:result" json:"result,omitempty"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the canonical SQL table name for Command.
func (Command) TableName() string { return "commands" }

// CompositeID returns the canonical "<device_id>:<20-digit-cseq>" identifier.
func (c Command) CompositeID() string {
	return FormatSeqID(c.DeviceID, c.CSeq)
}

// ToPortCommand converts a stored Command row to pkg/ports.Command.
func (c Command) ToPortCommand() ports.Command {
	var res json.RawMessage
	if c.Result != nil {
		res = json.RawMessage(cloneJSONB(*c.Result))
	}
	return ports.Command{
		DeviceID:  c.DeviceID,
		CSeq:      c.CSeq,
		AccountID: c.AccountID,
		Type:      c.Type,
		Payload:   json.RawMessage(cloneJSONB(c.Payload)),
		Status:    ports.CommandStatus(c.Status),
		Result:    res,
		CreatedAt: c.CreatedAt,
	}
}

func (c *Command) normalize() {
	c.DeviceID = trimChar26(c.DeviceID)
	c.AccountID = trimChar26(c.AccountID)
	c.Payload = cloneJSONB(c.Payload)
	c.Result = cloneJSONBPtr(c.Result)
	c.CreatedAt = normalizeTime(c.CreatedAt)
}

// AfterFind trims PostgreSQL char(26) padding and normalizes timestamps to UTC.
func (c *Command) AfterFind(_ *gorm.DB) error {
	c.normalize()
	return nil
}

// BotLease models the bot_leases table (tenant scope; PK bot_id).
type BotLease struct {
	BotID     string    `gorm:"column:bot_id;primaryKey;size:26;not null" json:"bot_id"`
	AccountID string    `gorm:"column:account_id;size:26;not null;index:idx_bot_leases_account" json:"account_id"`
	DeviceID  string    `gorm:"column:device_id;size:26;not null" json:"device_id"`
	Fence     int64     `gorm:"column:fence;not null" json:"fence"`
	ExpiresAt time.Time `gorm:"column:expires_at;not null" json:"expires_at"`
}

// TableName returns the canonical SQL table name for BotLease.
func (BotLease) TableName() string { return "bot_leases" }

func (l *BotLease) normalize() {
	l.BotID = trimChar26(l.BotID)
	l.AccountID = trimChar26(l.AccountID)
	l.DeviceID = trimChar26(l.DeviceID)
	l.ExpiresAt = normalizeTime(l.ExpiresAt)
}

// AfterFind trims PostgreSQL char(26) padding and normalizes timestamps to UTC.
func (l *BotLease) AfterFind(_ *gorm.DB) error {
	l.normalize()
	return nil
}

// Blob models the blobs metadata table (tenant scope; composite PK
// (sha256, account_id)).
type Blob struct {
	SHA256      string    `gorm:"column:sha256;primaryKey;type:text;not null" json:"sha256"`
	AccountID   string    `gorm:"column:account_id;primaryKey;size:26;not null;index:idx_blobs_account" json:"account_id"`
	Size        int64     `gorm:"column:size;not null" json:"size"`
	ContentType *string   `gorm:"column:content_type;type:text" json:"content_type,omitempty"`
	CreatedAt   time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the canonical SQL table name for Blob.
func (Blob) TableName() string { return "blobs" }

func (b *Blob) normalize() {
	b.AccountID = trimChar26(b.AccountID)
	b.ContentType = cloneStringPtr(b.ContentType)
	b.CreatedAt = normalizeTime(b.CreatedAt)
}

// AfterFind trims PostgreSQL char(26) padding and normalizes timestamps to UTC.
func (b *Blob) AfterFind(_ *gorm.DB) error {
	b.normalize()
	return nil
}
