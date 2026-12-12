// Package mcpskills implements the GORM-backed Postgres and SQLite store for
// migration 0006_mcp_skills_plugins: MCP servers, MCP gateway connections,
// skills, skill revisions, teach recordings, installed plugins, publishers,
// publisher keys, registry plugins, and registry versions.
package mcpskills

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/migrator"
	"gorm.io/gorm/schema"
	moderncsqlite "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect selects the SQL database backend for the store.
type Dialect string

const (
	// DialectPostgres selects PostgreSQL 17 over github.com/jackc/pgx/v5/stdlib.
	DialectPostgres Dialect = "postgres"

	// DialectSQLite selects pure-Go SQLite over modernc.org/sqlite (no CGO).
	DialectSQLite Dialect = "sqlite"
)

// ErrUnsupportedDialect is returned when an unknown Dialect is supplied.
var ErrUnsupportedDialect = errors.New("mcpskills: unsupported dialect (valid: postgres, sqlite)")

// ulidCharLen is the fixed char(26) length of ULID columns in Postgres.
const ulidCharLen = 26

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu      sync.Mutex
	ulidLastMS  int64
	ulidLastEnt [10]byte
	memoryDBSeq atomic.Uint64
)

// NewULID returns a new 26-character uppercase Crockford Base32 ULID generated
// with monotonic cryptographic entropy (48-bit UTC millisecond timestamp +
// 80-bit monotonic random payload).
func NewULID() string {
	ulidMu.Lock()
	defer ulidMu.Unlock()

	ms := time.Now().UTC().UnixMilli()
	if ms < 0 {
		ms = 0
	}
	if ms <= ulidLastMS {
		ms = ulidLastMS
		// Big-endian monotonic +1 on 80-bit entropy.
		carry := true
		for i := len(ulidLastEnt) - 1; i >= 0 && carry; i-- {
			ulidLastEnt[i]++
			if ulidLastEnt[i] != 0 {
				carry = false
			}
		}
		if carry {
			ms++
			ulidLastMS = ms
			if _, err := rand.Read(ulidLastEnt[:]); err != nil {
				panic("mcpskills: crypto/rand failed: " + err.Error())
			}
		}
	} else {
		ulidLastMS = ms
		if _, err := rand.Read(ulidLastEnt[:]); err != nil {
			panic("mcpskills: crypto/rand failed: " + err.Error())
		}
	}

	var raw [16]byte
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	copy(raw[6:], ulidLastEnt[:])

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

// JSONRaw stores a non-null JSON document mapped to jsonb on Postgres and TEXT
// on SQLite. Empty values default to "{}" on write.
type JSONRaw json.RawMessage

// GormDataType returns the canonical GORM data type for JSONRaw.
func (JSONRaw) GormDataType() string { return "jsonb" }

// GormDBDataType maps JSONRaw to jsonb on Postgres and text on SQLite.
func (JSONRaw) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == string(DialectSQLite) {
		return "text"
	}
	return "jsonb"
}

// Value validates and encodes j for database storage.
func (j JSONRaw) Value() (driver.Value, error) {
	trimmed := bytes.TrimSpace(j)
	if len(trimmed) == 0 {
		return "{}", nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: invalid json payload", ports.ErrInvalidInput)
	}
	return string(trimmed), nil
}

// Scan decodes a database jsonb/text value into j.
func (j *JSONRaw) Scan(src any) error {
	if j == nil {
		return errors.New("mcpskills: scan into nil JSONRaw")
	}
	switch v := src.(type) {
	case nil:
		*j = nil
		return nil
	case []byte:
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = JSONRaw(cp)
		return nil
	case string:
		*j = JSONRaw([]byte(v))
		return nil
	default:
		return fmt.Errorf("mcpskills: unsupported JSONRaw scan type %T", src)
	}
}

// MarshalJSON emits j as raw JSON, defaulting empty values to null.
func (j JSONRaw) MarshalJSON() ([]byte, error) {
	trimmed := bytes.TrimSpace(j)
	if len(trimmed) == 0 {
		return []byte("null"), nil
	}
	return trimmed, nil
}

// UnmarshalJSON stores raw JSON bytes into j.
func (j *JSONRaw) UnmarshalJSON(data []byte) error {
	if j == nil {
		return errors.New("mcpskills: unmarshal into nil JSONRaw")
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	*j = JSONRaw(cp)
	return nil
}

// NullableJSONRaw stores an optional JSON document mapped to nullable jsonb on
// Postgres and nullable TEXT on SQLite. Empty or "null" values store SQL NULL.
type NullableJSONRaw json.RawMessage

// GormDataType returns the canonical GORM data type for NullableJSONRaw.
func (NullableJSONRaw) GormDataType() string { return "jsonb" }

// GormDBDataType maps NullableJSONRaw to jsonb on Postgres and text on SQLite.
func (NullableJSONRaw) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == string(DialectSQLite) {
		return "text"
	}
	return "jsonb"
}

// Value validates and encodes j for database storage, returning nil for empty
// or JSON null values so Postgres jsonb stores SQL NULL.
func (j NullableJSONRaw) Value() (driver.Value, error) {
	trimmed := bytes.TrimSpace(j)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: invalid json payload", ports.ErrInvalidInput)
	}
	return string(trimmed), nil
}

// Scan decodes a nullable database jsonb/text value into j.
func (j *NullableJSONRaw) Scan(src any) error {
	if j == nil {
		return errors.New("mcpskills: scan into nil NullableJSONRaw")
	}
	switch v := src.(type) {
	case nil:
		*j = nil
		return nil
	case []byte:
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = NullableJSONRaw(cp)
		return nil
	case string:
		*j = NullableJSONRaw([]byte(v))
		return nil
	default:
		return fmt.Errorf("mcpskills: unsupported NullableJSONRaw scan type %T", src)
	}
}

// MarshalJSON emits j as raw JSON, defaulting empty values to null.
func (j NullableJSONRaw) MarshalJSON() ([]byte, error) {
	trimmed := bytes.TrimSpace(j)
	if len(trimmed) == 0 {
		return []byte("null"), nil
	}
	return trimmed, nil
}

// UnmarshalJSON stores raw JSON bytes into j, mapping JSON null to nil.
func (j *NullableJSONRaw) UnmarshalJSON(data []byte) error {
	if j == nil {
		return errors.New("mcpskills: unmarshal into nil NullableJSONRaw")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*j = nil
		return nil
	}
	cp := make([]byte, len(trimmed))
	copy(cp, trimmed)
	*j = NullableJSONRaw(cp)
	return nil
}

func trimChar26(s string) string {
	return strings.TrimRight(s, " ")
}

func trimChar26Ptr(p *string) *string {
	if p == nil {
		return nil
	}
	trimmed := trimChar26(*p)
	return &trimmed
}

func utcTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}

func utcTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// MCPServer maps a row of the `mcp_servers` table (tenant + bot).
type MCPServer struct {
	ID        string          `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID string          `gorm:"column:account_id;type:char(26);not null;index:idx_mcp_servers_account" json:"account_id"`
	Name      string          `gorm:"column:name;type:text;not null" json:"name"`
	Transport string          `gorm:"column:transport;type:text;not null" json:"transport"`
	Command   *string         `gorm:"column:command;type:text" json:"command,omitempty"`
	Args      NullableJSONRaw `gorm:"column:args" json:"args,omitempty"`
	URL       *string         `gorm:"column:url;type:text" json:"url,omitempty"`
	RunsOn    string          `gorm:"column:runs_on;type:text;not null" json:"runs_on"`
	Scope     string          `gorm:"column:scope;type:text;not null" json:"scope"`
	Source    string          `gorm:"column:source;type:text;not null" json:"source"`
	Enabled   bool            `gorm:"column:enabled;not null" json:"enabled"`
	Sampling  bool            `gorm:"column:sampling;not null" json:"sampling"`
	Tools     NullableJSONRaw `gorm:"column:tools" json:"tools,omitempty"`
	Health    *string         `gorm:"column:health;type:text" json:"health,omitempty"`
	Version   int64           `gorm:"column:version;not null" json:"version"`
}

// TableName returns the SQL table name for MCPServer.
func (MCPServer) TableName() string { return "mcp_servers" }

// BeforeCreate populates a ULID primary key if absent.
func (m *MCPServer) BeforeCreate(_ *gorm.DB) error {
	if m.ID == "" {
		m.ID = NewULID()
	}
	return nil
}

// AfterFind strips Postgres char(26) right-padding from ULID fields.
func (m *MCPServer) AfterFind(_ *gorm.DB) error {
	m.ID = trimChar26(m.ID)
	m.AccountID = trimChar26(m.AccountID)
	return nil
}

// MCPGatewayConnection maps a row of the `mcp_gateway_connections` table (tenant, cloud-only).
// TokenCiphertext is never marshaled to JSON or emitted in structured logs.
type MCPGatewayConnection struct {
	ID              string     `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID       string     `gorm:"column:account_id;type:char(26);not null;index:idx_mcp_gateway_connections_account" json:"account_id"`
	ServerID        string     `gorm:"column:server_id;type:char(26);not null" json:"server_id"`
	TokenCiphertext []byte     `gorm:"column:token_ciphertext" json:"-"`
	ExpiresAt       *time.Time `gorm:"column:expires_at" json:"expires_at,omitempty"`
	Status          string     `gorm:"column:status;type:text;not null" json:"status"`
}

// TableName returns the SQL table name for MCPGatewayConnection.
func (MCPGatewayConnection) TableName() string { return "mcp_gateway_connections" }

// LogValue redacts TokenCiphertext if an MCPGatewayConnection is passed to slog.
func (m MCPGatewayConnection) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", m.ID),
		slog.String("account_id", m.AccountID),
		slog.String("server_id", m.ServerID),
		slog.String("status", m.Status),
	)
}

// BeforeCreate populates a ULID primary key if absent.
func (m *MCPGatewayConnection) BeforeCreate(_ *gorm.DB) error {
	if m.ID == "" {
		m.ID = NewULID()
	}
	return nil
}

// BeforeSave normalizes timestamps to UTC.
func (m *MCPGatewayConnection) BeforeSave(_ *gorm.DB) error {
	m.ExpiresAt = utcTimePtr(m.ExpiresAt)
	return nil
}

// AfterFind strips Postgres char(26) padding and normalizes timestamps to UTC.
func (m *MCPGatewayConnection) AfterFind(_ *gorm.DB) error {
	m.ID = trimChar26(m.ID)
	m.AccountID = trimChar26(m.AccountID)
	m.ServerID = trimChar26(m.ServerID)
	m.ExpiresAt = utcTimePtr(m.ExpiresAt)
	return nil
}

// Skill maps a row of the `skills` table (tenant + bot).
type Skill struct {
	ID          string  `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID   string  `gorm:"column:account_id;type:char(26);not null;index:idx_skills_account" json:"account_id"`
	BotID       *string `gorm:"column:bot_id;type:char(26)" json:"bot_id,omitempty"`
	Name        string  `gorm:"column:name;type:text;not null" json:"name"`
	Description string  `gorm:"column:description;type:text;not null" json:"description"`
	Source      string  `gorm:"column:source;type:text;not null" json:"source"`
	Revision    int     `gorm:"column:revision;not null" json:"revision"`
	Digest      string  `gorm:"column:digest;type:text;not null" json:"digest"`
	ContentRef  string  `gorm:"column:content_ref;type:text;not null" json:"content_ref"`
	Enabled     bool    `gorm:"column:enabled;not null" json:"enabled"`
}

// TableName returns the SQL table name for Skill.
func (Skill) TableName() string { return "skills" }

// BeforeCreate populates a ULID primary key if absent.
func (m *Skill) BeforeCreate(_ *gorm.DB) error {
	if m.ID == "" {
		m.ID = NewULID()
	}
	return nil
}

// AfterFind strips Postgres char(26) padding from ULID fields.
func (m *Skill) AfterFind(_ *gorm.DB) error {
	m.ID = trimChar26(m.ID)
	m.AccountID = trimChar26(m.AccountID)
	m.BotID = trimChar26Ptr(m.BotID)
	return nil
}

// SkillRevision maps a row of the `skill_revisions` table (tenant + bot).
type SkillRevision struct {
	SkillID    string    `gorm:"column:skill_id;type:char(26);primaryKey" json:"skill_id"`
	Revision   int       `gorm:"column:revision;primaryKey" json:"revision"`
	AccountID  string    `gorm:"column:account_id;type:char(26);not null;index:idx_skill_revisions_account" json:"account_id"`
	Digest     string    `gorm:"column:digest;type:text;not null" json:"digest"`
	ContentRef string    `gorm:"column:content_ref;type:text;not null" json:"content_ref"`
	Author     string    `gorm:"column:author;type:text;not null" json:"author"`
	CreatedAt  time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the SQL table name for SkillRevision.
func (SkillRevision) TableName() string { return "skill_revisions" }

// BeforeSave normalizes timestamps to UTC.
func (m *SkillRevision) BeforeSave(_ *gorm.DB) error {
	m.CreatedAt = utcTime(m.CreatedAt)
	return nil
}

// AfterFind strips Postgres char(26) padding and normalizes timestamps to UTC.
func (m *SkillRevision) AfterFind(_ *gorm.DB) error {
	m.SkillID = trimChar26(m.SkillID)
	m.AccountID = trimChar26(m.AccountID)
	m.CreatedAt = utcTime(m.CreatedAt)
	return nil
}

// TeachRecording maps a row of the `teach_recordings` table (tenant + bot).
type TeachRecording struct {
	ID        string     `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID string     `gorm:"column:account_id;type:char(26);not null;index:idx_teach_recordings_account" json:"account_id"`
	BotID     string     `gorm:"column:bot_id;type:char(26);not null" json:"bot_id"`
	Goal      string     `gorm:"column:goal;type:text;not null" json:"goal"`
	Status    string     `gorm:"column:status;type:text;not null" json:"status"`
	EventsRef *string    `gorm:"column:events_ref;type:text" json:"events_ref,omitempty"`
	SkillID   *string    `gorm:"column:skill_id;type:char(26)" json:"skill_id,omitempty"`
	StartedAt time.Time  `gorm:"column:started_at;not null" json:"started_at"`
	StoppedAt *time.Time `gorm:"column:stopped_at" json:"stopped_at,omitempty"`
}

// TableName returns the SQL table name for TeachRecording.
func (TeachRecording) TableName() string { return "teach_recordings" }

// BeforeCreate populates a ULID primary key if absent.
func (m *TeachRecording) BeforeCreate(_ *gorm.DB) error {
	if m.ID == "" {
		m.ID = NewULID()
	}
	return nil
}

// BeforeSave normalizes timestamps to UTC.
func (m *TeachRecording) BeforeSave(_ *gorm.DB) error {
	m.StartedAt = utcTime(m.StartedAt)
	m.StoppedAt = utcTimePtr(m.StoppedAt)
	return nil
}

// AfterFind strips Postgres char(26) padding and normalizes timestamps to UTC.
func (m *TeachRecording) AfterFind(_ *gorm.DB) error {
	m.ID = trimChar26(m.ID)
	m.AccountID = trimChar26(m.AccountID)
	m.BotID = trimChar26(m.BotID)
	m.SkillID = trimChar26Ptr(m.SkillID)
	m.StartedAt = utcTime(m.StartedAt)
	m.StoppedAt = utcTimePtr(m.StoppedAt)
	return nil
}

// PluginInstalled maps a row of the `plugins_installed` table (tenant + bot).
type PluginInstalled struct {
	Name        string    `gorm:"column:name;type:text;primaryKey" json:"name"`
	AccountID   string    `gorm:"column:account_id;type:char(26);primaryKey;index:idx_plugins_installed_account" json:"account_id"`
	Version     string    `gorm:"column:version;type:text;not null" json:"version"`
	Digest      string    `gorm:"column:digest;type:text;not null" json:"digest"`
	Publisher   *string   `gorm:"column:publisher;type:text" json:"publisher,omitempty"`
	SignatureOK bool      `gorm:"column:signature_ok;not null" json:"signature_ok"`
	Consent     JSONRaw   `gorm:"column:consent;not null" json:"consent"`
	InstalledAt time.Time `gorm:"column:installed_at;not null" json:"installed_at"`
}

// TableName returns the SQL table name for PluginInstalled.
func (PluginInstalled) TableName() string { return "plugins_installed" }

// BeforeSave normalizes timestamps to UTC.
func (m *PluginInstalled) BeforeSave(_ *gorm.DB) error {
	m.InstalledAt = utcTime(m.InstalledAt)
	return nil
}

// AfterFind strips Postgres char(26) padding and normalizes timestamps to UTC.
func (m *PluginInstalled) AfterFind(_ *gorm.DB) error {
	m.AccountID = trimChar26(m.AccountID)
	m.InstalledAt = utcTime(m.InstalledAt)
	return nil
}

// Publisher maps a row of the `publishers` table (global, cloud-only).
type Publisher struct {
	ID             string    `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID      string    `gorm:"column:account_id;type:char(26);not null" json:"account_id"`
	Namespace      string    `gorm:"column:namespace;type:text;not null;uniqueIndex" json:"namespace"`
	VerifiedDomain *string   `gorm:"column:verified_domain;type:text" json:"verified_domain,omitempty"`
	CreatedAt      time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the SQL table name for Publisher.
func (Publisher) TableName() string { return "publishers" }

// BeforeCreate populates a ULID primary key if absent.
func (m *Publisher) BeforeCreate(_ *gorm.DB) error {
	if m.ID == "" {
		m.ID = NewULID()
	}
	return nil
}

// BeforeSave normalizes timestamps to UTC.
func (m *Publisher) BeforeSave(_ *gorm.DB) error {
	m.CreatedAt = utcTime(m.CreatedAt)
	return nil
}

// AfterFind strips Postgres char(26) padding and normalizes timestamps to UTC.
func (m *Publisher) AfterFind(_ *gorm.DB) error {
	m.ID = trimChar26(m.ID)
	m.AccountID = trimChar26(m.AccountID)
	m.CreatedAt = utcTime(m.CreatedAt)
	return nil
}

// PublisherKey maps a row of the `publisher_keys` table (global, cloud-only).
type PublisherKey struct {
	ID          string     `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	PublisherID string     `gorm:"column:publisher_id;type:char(26);not null" json:"publisher_id"`
	PublicKey   []byte     `gorm:"column:public_key;not null" json:"public_key"`
	RevokedAt   *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
}

// TableName returns the SQL table name for PublisherKey.
func (PublisherKey) TableName() string { return "publisher_keys" }

// LogValue redacts PublicKey bytes if a PublisherKey is passed to slog.
func (m PublisherKey) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", m.ID),
		slog.String("publisher_id", m.PublisherID),
		slog.Bool("revoked", m.RevokedAt != nil),
	)
}

// BeforeCreate populates a ULID primary key if absent.
func (m *PublisherKey) BeforeCreate(_ *gorm.DB) error {
	if m.ID == "" {
		m.ID = NewULID()
	}
	return nil
}

// BeforeSave normalizes timestamps to UTC.
func (m *PublisherKey) BeforeSave(_ *gorm.DB) error {
	m.RevokedAt = utcTimePtr(m.RevokedAt)
	return nil
}

// AfterFind strips Postgres char(26) padding and normalizes timestamps to UTC.
func (m *PublisherKey) AfterFind(_ *gorm.DB) error {
	m.ID = trimChar26(m.ID)
	m.PublisherID = trimChar26(m.PublisherID)
	m.RevokedAt = utcTimePtr(m.RevokedAt)
	return nil
}

// RegistryPlugin maps a row of the `registry_plugins` table (global, cloud-only).
type RegistryPlugin struct {
	Name        string          `gorm:"column:name;type:text;primaryKey" json:"name"`
	PublisherID string          `gorm:"column:publisher_id;type:char(26);not null" json:"publisher_id"`
	Description *string         `gorm:"column:description;type:text" json:"description,omitempty"`
	Keywords    NullableJSONRaw `gorm:"column:keywords" json:"keywords,omitempty"`
	Listing     string          `gorm:"column:listing;type:text;not null" json:"listing"`
}

// TableName returns the SQL table name for RegistryPlugin.
func (RegistryPlugin) TableName() string { return "registry_plugins" }

// AfterFind strips Postgres char(26) padding from ULID fields.
func (m *RegistryPlugin) AfterFind(_ *gorm.DB) error {
	m.PublisherID = trimChar26(m.PublisherID)
	return nil
}

// RegistryVersion maps a row of the `registry_versions` table (global, cloud-only).
type RegistryVersion struct {
	Name        string     `gorm:"column:name;type:text;primaryKey" json:"name"`
	Version     string     `gorm:"column:version;type:text;primaryKey" json:"version"`
	Digest      string     `gorm:"column:digest;type:text;not null" json:"digest"`
	Signature   []byte     `gorm:"column:signature;not null" json:"signature"`
	BlobSHA     string     `gorm:"column:blob_sha;type:text;not null" json:"blob_sha"`
	Permissions JSONRaw    `gorm:"column:permissions;not null" json:"permissions"`
	PriceMicros int64      `gorm:"column:price_micros;not null" json:"price_micros"`
	RevokedAt   *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	PublishedAt time.Time  `gorm:"column:published_at;not null" json:"published_at"`
}

// TableName returns the SQL table name for RegistryVersion.
func (RegistryVersion) TableName() string { return "registry_versions" }

// LogValue redacts Signature bytes if a RegistryVersion is passed to slog.
func (m RegistryVersion) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("name", m.Name),
		slog.String("version", m.Version),
		slog.String("digest", m.Digest),
		slog.Bool("revoked", m.RevokedAt != nil),
	)
}

// BeforeSave normalizes timestamps to UTC.
func (m *RegistryVersion) BeforeSave(_ *gorm.DB) error {
	m.RevokedAt = utcTimePtr(m.RevokedAt)
	m.PublishedAt = utcTime(m.PublishedAt)
	return nil
}

// AfterFind normalizes timestamps to UTC.
func (m *RegistryVersion) AfterFind(_ *gorm.DB) error {
	m.RevokedAt = utcTimePtr(m.RevokedAt)
	m.PublishedAt = utcTime(m.PublishedAt)
	return nil
}

// sqliteConnector wraps modernc.org/sqlite so every new SQLite connection
// applies foreign_keys, busy_timeout, and (for file DBs) WAL journal mode.
type sqliteConnector struct {
	drv     driver.Driver
	dsn     string
	pragmas []string
}

func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("mcpskills: sqlite driver connection does not implement ExecerContext")
	}
	for _, stmt := range c.pragmas {
		if _, err := execer.ExecContext(ctx, stmt, nil); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("mcpskills: sqlite %s: %w", stmt, err)
		}
	}
	return conn, nil
}

func (c *sqliteConnector) Driver() driver.Driver { return c.drv }

func isMemorySQLite(dsn string) bool {
	low := strings.ToLower(strings.TrimSpace(dsn))
	return low == ":memory:" || strings.Contains(low, "mode=memory")
}

// sqliteDialector is a pure-Go GORM Dialector bound directly to a
// modernc.org/sqlite *sql.DB, avoiding CGO and duplicate driver registration.
type sqliteDialector struct {
	conn gorm.ConnPool
}

var (
	_ gorm.Dialector                     = (*sqliteDialector)(nil)
	_ gorm.SavePointerDialectorInterface = (*sqliteDialector)(nil)
)

func (d *sqliteDialector) Name() string { return string(DialectSQLite) }

func (d *sqliteDialector) Initialize(db *gorm.DB) error {
	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{})
	db.ConnPool = d.conn
	db.ClauseBuilders["LIMIT"] = func(c clause.Clause, builder clause.Builder) {
		if limit, ok := c.Expression.(clause.Limit); ok {
			lmt := -1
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
	}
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
	return gormlogger.ExplainSQL(sql, nil, `"`, vars...)
}

func (d *sqliteDialector) SavePoint(tx *gorm.DB, name string) error {
	return tx.Exec(`SAVEPOINT "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Error
}

func (d *sqliteDialector) RollbackTo(tx *gorm.DB, name string) error {
	return tx.Exec(`ROLLBACK TO SAVEPOINT "` + strings.ReplaceAll(name, `"`, `""`) + `"`).Error
}

// openGORM wraps an existing *sql.DB with the requested GORM dialect.
func openGORM(dialect Dialect, sqlDB *sql.DB, clock ports.Clock) (*gorm.DB, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: sql.DB must not be nil", ports.ErrInvalidInput)
	}
	var dial gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dial = gormpostgres.New(gormpostgres.Config{Conn: sqlDB})
	case DialectSQLite:
		dial = &sqliteDialector{conn: sqlDB}
	default:
		return nil, ErrUnsupportedDialect
	}

	if clock == nil {
		clock = ports.RealClock{}
	}
	return gorm.Open(dial, &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
		NowFunc: func() time.Time {
			return clock.Now().UTC()
		},
	})
}

func openPostgresSQLDB(ctx context.Context, dsn string) (*sql.DB, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, fmt.Errorf("mcpskills: invalid postgres dsn (%s): invalid configuration", "[REDACTED-DSN]")
	}
	redacted := migrate.RedactDSN(trimmed)
	if redacted == "[REDACTED-DSN]" || !strings.HasPrefix(redacted, "postgres://") {
		return nil, fmt.Errorf("mcpskills: invalid postgres dsn (%s): invalid configuration", redacted)
	}
	if _, err := pgconn.ParseConfig(trimmed); err != nil {
		return nil, fmt.Errorf("mcpskills: invalid postgres dsn (%s): invalid configuration", redacted)
	}
	sqlDB, err := sql.Open("pgx", trimmed)
	if err != nil {
		return nil, fmt.Errorf("mcpskills: open postgres (%s): %w", redacted, sanitizeConnError(err))
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("mcpskills: ping postgres (%s): %w", redacted, sanitizeConnError(err))
	}
	return sqlDB, nil
}

func openSQLiteSQLDB(ctx context.Context, dsn string) (*sql.DB, driver.Conn, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, nil, fmt.Errorf("mcpskills: invalid sqlite dsn (%s): invalid configuration", "[REDACTED-DSN]")
	}
	redacted := migrate.RedactDSN(trimmed)
	if redacted == "[REDACTED-DSN]" || redacted == "file:[REDACTED-DSN]" || strings.HasPrefix(redacted, "postgres://") {
		return nil, nil, fmt.Errorf("mcpskills: invalid sqlite dsn (%s): invalid configuration", redacted)
	}

	mem := isMemorySQLite(trimmed)
	effectiveDSN := trimmed
	if strings.EqualFold(trimmed, ":memory:") {
		seq := memoryDBSeq.Add(1)
		effectiveDSN = fmt.Sprintf("file:hugo_mcpskills_mem_%d_%d?mode=memory&cache=shared", os.Getpid(), seq)
	} else if !mem && !strings.HasPrefix(trimmed, "file:") {
		pathOnly := trimmed
		if q := strings.IndexByte(pathOnly, '?'); q >= 0 {
			pathOnly = pathOnly[:q]
		}
		if dir := filepath.Dir(pathOnly); dir != "" && dir != "." {
			if _, err := os.Stat(dir); err != nil {
				return nil, nil, fmt.Errorf("mcpskills: open sqlite (%s): %w", redacted, sanitizeConnError(err))
			}
		}
	}

	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	}
	if !mem {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL")
	}

	connector := &sqliteConnector{
		drv:     &moderncsqlite.Driver{},
		dsn:     effectiveDSN,
		pragmas: pragmas,
	}

	var keepalive driver.Conn
	if strings.EqualFold(trimmed, ":memory:") {
		var err error
		keepalive, err = connector.Connect(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("mcpskills: open sqlite (%s): %w", redacted, sanitizeConnError(err))
		}
	}

	sqlDB := sql.OpenDB(connector)
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxIdleTime(0)
	sqlDB.SetConnMaxLifetime(0)

	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		if keepalive != nil {
			_ = keepalive.Close()
		}
		return nil, nil, fmt.Errorf("mcpskills: ping sqlite (%s): %w", redacted, sanitizeConnError(err))
	}
	return sqlDB, keepalive, nil
}

// sanitizeConnError classifies low-level connection errors into static messages
// so raw driver error text (which may contain credentials or DSN fragments) is
// never leaked in errors or logs.
func sanitizeConnError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("connection timed out: %w", context.DeadlineExceeded)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("connection canceled: %w", context.Canceled)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr != nil {
		code := pgErr.Code
		if len(code) != 5 {
			code = "unknown"
		}
		return fmt.Errorf("postgres server error (SQLSTATE %s)", code)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return errors.New("dns lookup failed")
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return errors.New("connection refused")
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return errors.New("network i/o timeout")
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return errors.New("network error")
	}
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("database path does not exist")
	}
	if errors.Is(err, fs.ErrPermission) {
		return errors.New("permission denied")
	}
	return errors.New("invalid configuration or driver error")
}
