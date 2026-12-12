package computers

import (
	"crypto/rand"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	ulidLength   = 26
	ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

// NewULID generates a 26-character Crockford Base32 ULID using the current UTC
// millisecond timestamp and 80 bits of cryptographic randomness.
func NewULID() string {
	return newULIDAt(time.Now().UTC())
}

func newULIDAt(t time.Time) string {
	ms := uint64(t.UTC().UnixMilli())
	var entropy [10]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		panic(fmt.Sprintf("computers: crypto/rand failed: %v", err))
	}

	var out [ulidLength]byte
	// 48-bit timestamp -> first 10 Base32 characters.
	out[0] = ulidAlphabet[(ms>>45)&0x1f]
	out[1] = ulidAlphabet[(ms>>40)&0x1f]
	out[2] = ulidAlphabet[(ms>>35)&0x1f]
	out[3] = ulidAlphabet[(ms>>30)&0x1f]
	out[4] = ulidAlphabet[(ms>>25)&0x1f]
	out[5] = ulidAlphabet[(ms>>20)&0x1f]
	out[6] = ulidAlphabet[(ms>>15)&0x1f]
	out[7] = ulidAlphabet[(ms>>10)&0x1f]
	out[8] = ulidAlphabet[(ms>>5)&0x1f]
	out[9] = ulidAlphabet[ms&0x1f]

	// 80-bit entropy -> remaining 16 Base32 characters (two 40-bit halves).
	hi := uint64(entropy[0])<<32 | uint64(entropy[1])<<24 | uint64(entropy[2])<<16 | uint64(entropy[3])<<8 | uint64(entropy[4])
	lo := uint64(entropy[5])<<32 | uint64(entropy[6])<<24 | uint64(entropy[7])<<16 | uint64(entropy[8])<<8 | uint64(entropy[9])

	out[10] = ulidAlphabet[(hi>>35)&0x1f]
	out[11] = ulidAlphabet[(hi>>30)&0x1f]
	out[12] = ulidAlphabet[(hi>>25)&0x1f]
	out[13] = ulidAlphabet[(hi>>20)&0x1f]
	out[14] = ulidAlphabet[(hi>>15)&0x1f]
	out[15] = ulidAlphabet[(hi>>10)&0x1f]
	out[16] = ulidAlphabet[(hi>>5)&0x1f]
	out[17] = ulidAlphabet[hi&0x1f]

	out[18] = ulidAlphabet[(lo>>35)&0x1f]
	out[19] = ulidAlphabet[(lo>>30)&0x1f]
	out[20] = ulidAlphabet[(lo>>25)&0x1f]
	out[21] = ulidAlphabet[(lo>>20)&0x1f]
	out[22] = ulidAlphabet[(lo>>15)&0x1f]
	out[23] = ulidAlphabet[(lo>>10)&0x1f]
	out[24] = ulidAlphabet[(lo>>5)&0x1f]
	out[25] = ulidAlphabet[lo&0x1f]

	return string(out[:])
}

// IsValidULID reports whether s is a syntactically valid 26-character Crockford
// Base32 ULID whose leading timestamp character does not overflow 48 bits.
func IsValidULID(s string) bool {
	if len(s) != ulidLength {
		return false
	}
	if s[0] > '7' {
		return false
	}
	for i := 0; i < ulidLength; i++ {
		if strings.IndexByte(ulidAlphabet, s[i]) < 0 {
			return false
		}
	}
	return true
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

func utcTimePtr(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := p.UTC()
	return &v
}

// JSON stores a JSON document that maps to jsonb on PostgreSQL and text on SQLite.
type JSON json.RawMessage

// Value validates and encodes JSON as a UTF-8 string accepted by both Postgres
// jsonb and SQLite text columns.
func (j JSON) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, fmt.Errorf("computers: json value must not be empty: %w", ports.ErrInvalidInput)
	}
	if !json.Valid(j) {
		return nil, fmt.Errorf("computers: invalid json value: %w", ports.ErrInvalidInput)
	}
	return string(j), nil
}

// Scan decodes a Postgres jsonb or SQLite text value into JSON.
func (j *JSON) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*j = nil
		return nil
	case []byte:
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = JSON(cp)
		return nil
	case string:
		*j = JSON([]byte(v))
		return nil
	default:
		return fmt.Errorf("computers: unsupported json scan source %T", src)
	}
}

// MarshalJSON encodes j as raw JSON.
func (j JSON) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return json.RawMessage(j).MarshalJSON()
}

// UnmarshalJSON copies data into j.
func (j *JSON) UnmarshalJSON(data []byte) error {
	if j == nil {
		return fmt.Errorf("computers: UnmarshalJSON on nil *JSON")
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	*j = JSON(cp)
	return nil
}

// GormDBDataType selects jsonb on PostgreSQL and text on SQLite.
func (JSON) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == string(DialectPostgres) {
		return "jsonb"
	}
	return "text"
}

// Computer mirrors the computers table (0007_computers_plans.sql, tenant + bot scope).
type Computer struct {
	ID           string     `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID    string     `gorm:"column:account_id;type:char(26);not null;index" json:"account_id"`
	Name         string     `gorm:"column:name;type:text;not null" json:"name"`
	Provider     string     `gorm:"column:provider;type:text;not null" json:"provider"`
	ProviderRef  *string    `gorm:"column:provider_ref;type:text" json:"provider_ref,omitempty"`
	Size         string     `gorm:"column:size;type:text;not null" json:"size"`
	Region       *string    `gorm:"column:region;type:text" json:"region,omitempty"`
	State        string     `gorm:"column:state;type:text;not null" json:"state"`
	Role         string     `gorm:"column:role;type:text;not null" json:"role"`
	AlwaysOn     bool       `gorm:"column:always_on;not null" json:"always_on"`
	DeviceID     *string    `gorm:"column:device_id;type:char(26)" json:"device_id,omitempty"`
	LastActiveAt *time.Time `gorm:"column:last_active_at" json:"last_active_at,omitempty"`
	CreatedAt    time.Time  `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the SQL table name for Computer.
func (Computer) TableName() string { return "computers" }

// BeforeCreate populates a ULID primary key and UTC CreatedAt when unset.
func (c *Computer) BeforeCreate(_ *gorm.DB) error {
	if strings.TrimSpace(c.ID) == "" {
		c.ID = NewULID()
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	} else {
		c.CreatedAt = c.CreatedAt.UTC()
	}
	c.LastActiveAt = utcTimePtr(c.LastActiveAt)
	return nil
}

// AfterFind trims Postgres char(26) padding and normalizes timestamps to UTC.
func (c *Computer) AfterFind(_ *gorm.DB) error {
	c.ID = trimChar26(c.ID)
	c.AccountID = trimChar26(c.AccountID)
	c.DeviceID = trimChar26Ptr(c.DeviceID)
	c.CreatedAt = c.CreatedAt.UTC()
	c.LastActiveAt = utcTimePtr(c.LastActiveAt)
	return nil
}

// SignInRequest mirrors the sign_in_requests table (0007_computers_plans.sql, tenant + bot scope).
type SignInRequest struct {
	ID         string    `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID  string    `gorm:"column:account_id;type:char(26);not null;index" json:"account_id"`
	BotID      string    `gorm:"column:bot_id;type:char(26);not null;index" json:"bot_id"`
	ComputerID string    `gorm:"column:computer_id;type:char(26);not null;index" json:"computer_id"`
	Site       string    `gorm:"column:site;type:text;not null" json:"site"`
	Reason     *string   `gorm:"column:reason;type:text" json:"reason,omitempty"`
	Status     string    `gorm:"column:status;type:text;not null" json:"status"`
	CreatedAt  time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the SQL table name for SignInRequest.
func (SignInRequest) TableName() string { return "sign_in_requests" }

// BeforeCreate populates a ULID primary key and UTC CreatedAt when unset.
func (r *SignInRequest) BeforeCreate(_ *gorm.DB) error {
	if strings.TrimSpace(r.ID) == "" {
		r.ID = NewULID()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	} else {
		r.CreatedAt = r.CreatedAt.UTC()
	}
	return nil
}

// AfterFind trims Postgres char(26) padding and normalizes timestamps to UTC.
func (r *SignInRequest) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar26(r.ID)
	r.AccountID = trimChar26(r.AccountID)
	r.BotID = trimChar26(r.BotID)
	r.ComputerID = trimChar26(r.ComputerID)
	r.CreatedAt = r.CreatedAt.UTC()
	return nil
}

// Plan mirrors the plans table (0007_computers_plans.sql, global scope).
type Plan struct {
	ID           string `gorm:"column:id;type:text;primaryKey" json:"id"`
	Name         string `gorm:"column:name;type:text;not null" json:"name"`
	Entitlements JSON   `gorm:"column:entitlements;not null" json:"entitlements"`
}

// TableName returns the SQL table name for Plan.
func (Plan) TableName() string { return "plans" }

// EntitlementOverride mirrors the account_entitlement_overrides table
// (0007_computers_plans.sql, tenant scope, composite PK (account_id, key)).
type EntitlementOverride struct {
	AccountID string    `gorm:"column:account_id;type:char(26);primaryKey" json:"account_id"`
	Key       string    `gorm:"column:key;type:text;primaryKey" json:"key"`
	Value     JSON      `gorm:"column:value;not null" json:"value"`
	SetBy     string    `gorm:"column:set_by;type:text;not null" json:"set_by"`
	Reason    string    `gorm:"column:reason;type:text;not null" json:"reason"`
	SetAt     time.Time `gorm:"column:set_at;not null" json:"set_at"`
}

// TableName returns the SQL table name for EntitlementOverride.
func (EntitlementOverride) TableName() string { return "account_entitlement_overrides" }

// BeforeCreate ensures SetAt is populated in UTC.
func (e *EntitlementOverride) BeforeCreate(_ *gorm.DB) error {
	if e.SetAt.IsZero() {
		e.SetAt = time.Now().UTC()
	} else {
		e.SetAt = e.SetAt.UTC()
	}
	return nil
}

// AfterFind trims Postgres char(26) padding and normalizes timestamps to UTC.
func (e *EntitlementOverride) AfterFind(_ *gorm.DB) error {
	e.AccountID = trimChar26(e.AccountID)
	e.SetAt = e.SetAt.UTC()
	return nil
}

// KeyEscrow mirrors the key_escrow table (0007_computers_plans.sql, tenant scope).
type KeyEscrow struct {
	ID         string `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID  string `gorm:"column:account_id;type:char(26);not null;index" json:"account_id"`
	DeviceID   string `gorm:"column:device_id;type:char(26);not null;index" json:"device_id"`
	Name       string `gorm:"column:name;type:text;not null" json:"name"`
	Ciphertext []byte `gorm:"column:ciphertext;not null" json:"ciphertext"`
}

// TableName returns the SQL table name for KeyEscrow.
func (KeyEscrow) TableName() string { return "key_escrow" }

// BeforeCreate populates a ULID primary key when unset.
func (k *KeyEscrow) BeforeCreate(_ *gorm.DB) error {
	if strings.TrimSpace(k.ID) == "" {
		k.ID = NewULID()
	}
	return nil
}

// AfterFind trims Postgres char(26) padding.
func (k *KeyEscrow) AfterFind(_ *gorm.DB) error {
	k.ID = trimChar26(k.ID)
	k.AccountID = trimChar26(k.AccountID)
	k.DeviceID = trimChar26(k.DeviceID)
	return nil
}

// LogValue redacts Ciphertext so encrypted key material can never be emitted to
// structured logs even if a KeyEscrow value is passed directly to slog.
func (k KeyEscrow) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", k.ID),
		slog.String("account_id", k.AccountID),
		slog.String("device_id", k.DeviceID),
		slog.String("name", k.Name),
		slog.String("ciphertext", "[REDACTED]"),
	)
}
