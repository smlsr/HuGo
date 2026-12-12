// Package bots implements the GORM models and tenant-scoped repositories for
// the 11 tables defined in db/migrations/0003_bots.sql (and mirrored in
// db/migrations/bot/0001_bot.sql): bots, bot_grants, channels,
// channel_members, conversations, messages, runs, tool_calls, assignments,
// memory_files, and memory_journal.
//
// Both Postgres (cloud) and pure-Go SQLite (hugod) share one model package
// controlled by the Dialect switch.
package bots

import (
	"context"
	cryptorand "crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the target SQL backend shared by all models in this package.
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

const maxULIDLen = 26

// Option customizes a Store constructed via Open, New, or NewFromSQL.
type Option func(*storeConfig)

type storeConfig struct {
	clock  ports.Clock
	logger *slog.Logger
}

// WithClock overrides the clock used for default timestamps and ULID generation.
func WithClock(c ports.Clock) Option {
	return func(cfg *storeConfig) {
		if c != nil {
			cfg.clock = c
		}
	}
}

// WithLogger overrides the structured slog.Logger used for db.db_bots events.
func WithLogger(l *slog.Logger) Option {
	return func(cfg *storeConfig) {
		if l != nil {
			cfg.logger = l
		}
	}
}

// JSON stores a raw JSON document mapped to Postgres jsonb and SQLite text.
type JSON json.RawMessage

// Value implements driver.Valuer.
func (j JSON) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, nil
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
		return fmt.Errorf("bots: cannot scan %T into JSON", value)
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
	if j == nil {
		return errors.New("bots: UnmarshalJSON on nil *JSON")
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*j = nil
		return nil
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	*j = JSON(cp)
	return nil
}

// GormDataType returns the logical GORM data type name.
func (JSON) GormDataType() string {
	return "json"
}

// GormDBDataType selects jsonb on Postgres and text on SQLite.
func (JSON) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == string(DialectPostgres) {
		return "jsonb"
	}
	return "text"
}

const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// ulidGenerator mints monotonic Crockford base32 ULIDs using crypto/rand
// without requiring external ULID module dependencies.
type ulidGenerator struct {
	mu      sync.Mutex
	hasLast bool
	lastMS  uint64
	entropy [10]byte
}

var defaultULIDGen = &ulidGenerator{}

// NewULID returns a new monotonic 26-character Crockford Base32 ULID stamped
// with clk (or UTC wall time when clk is nil).
func NewULID(clk ports.Clock) string {
	now := time.Now().UTC()
	if clk != nil {
		now = clk.Now().UTC()
	}
	var ms uint64
	if raw := now.UnixMilli(); raw > 0 {
		ms = uint64(raw)
	}

	defaultULIDGen.mu.Lock()
	var ent [10]byte
	if defaultULIDGen.hasLast && ms == defaultULIDGen.lastMS {
		ent = defaultULIDGen.entropy
		carry := true
		for i := len(ent) - 1; i >= 0 && carry; i-- {
			ent[i]++
			carry = ent[i] == 0
		}
		if carry {
			// 80-bit overflow within a single millisecond: advance ms by 1 and re-seed.
			ms++
			if _, err := cryptorand.Read(ent[:]); err != nil {
				defaultULIDGen.mu.Unlock()
				panic(fmt.Sprintf("bots: crypto/rand failed: %v", err))
			}
		}
		defaultULIDGen.lastMS = ms
		defaultULIDGen.entropy = ent
	} else {
		if _, err := cryptorand.Read(ent[:]); err != nil {
			defaultULIDGen.mu.Unlock()
			panic(fmt.Sprintf("bots: crypto/rand failed: %v", err))
		}
		defaultULIDGen.hasLast = true
		defaultULIDGen.lastMS = ms
		defaultULIDGen.entropy = ent
	}
	defaultULIDGen.mu.Unlock()

	var out [maxULIDLen]byte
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

	hi := uint64(ent[0])<<32 | uint64(ent[1])<<24 | uint64(ent[2])<<16 | uint64(ent[3])<<8 | uint64(ent[4])
	lo := uint64(ent[5])<<32 | uint64(ent[6])<<24 | uint64(ent[7])<<16 | uint64(ent[8])<<8 | uint64(ent[9])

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

// trimChar strips trailing blank padding added by PostgreSQL char(26) (bpchar)
// when storing identifiers shorter than 26 bytes (for example conformance test
// identifiers such as "plugin/github").
func trimChar(s string) string {
	return strings.TrimRight(s, " ")
}

func trimCharPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := trimChar(*p)
	return &v
}

func normalizeOptionalIDPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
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
	v := t.UTC().Truncate(time.Microsecond)
	return &v
}

func validateCharLen(field, val string, required bool) error {
	if required && val == "" {
		return fmt.Errorf("%w: %s is required", ports.ErrInvalidInput, field)
	}
	if len(val) > maxULIDLen {
		return fmt.Errorf("%w: %s exceeds %d characters", ports.ErrInvalidInput, field, maxULIDLen)
	}
	return nil
}

func validateCharPtrLen(field string, p *string) error {
	if p == nil {
		return nil
	}
	return validateCharLen(field, *p, false)
}

func normalizeRequiredJSON(j JSON, fallback string) (JSON, error) {
	if len(j) == 0 {
		return JSON([]byte(fallback)), nil
	}
	if !json.Valid(j) {
		return nil, fmt.Errorf("%w: invalid json document", ports.ErrInvalidInput)
	}
	return j, nil
}

func normalizeOptionalJSON(j *JSON) (*JSON, error) {
	if j == nil || len(*j) == 0 {
		return nil, nil
	}
	if !json.Valid(*j) {
		return nil, fmt.Errorf("%w: invalid json document", ports.ErrInvalidInput)
	}
	cp := make(JSON, len(*j))
	copy(cp, *j)
	return &cp, nil
}

// --- 11 GORM Models for db/migrations/0003_bots.sql ---

// Bot models a row in the `bots` table.
type Bot struct {
	ID           string     `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID    string     `gorm:"column:account_id;size:26;not null;index:idx_bots_account" json:"account_id"`
	Name         string     `gorm:"column:name;not null" json:"name"`
	Avatar       *string    `gorm:"column:avatar" json:"avatar,omitempty"`
	Instructions string     `gorm:"column:instructions;not null" json:"instructions"`
	Models       JSON       `gorm:"column:models;not null" json:"models"`
	ComputerID   *string    `gorm:"column:computer_id;size:26" json:"computer_id,omitempty"`
	Placement    string     `gorm:"column:placement;not null" json:"placement"`
	ApprovalMode string     `gorm:"column:approval_mode;not null" json:"approval_mode"`
	MemoryOn     bool       `gorm:"column:memory_on;not null" json:"memory_on"`
	Version      int64      `gorm:"column:version;not null" json:"version"`
	DeletedAt    *time.Time `gorm:"column:deleted_at" json:"deleted_at,omitempty"`
	CreatedAt    time.Time  `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the SQL table name for Bot.
func (Bot) TableName() string { return "bots" }

// AfterFind normalizes Postgres char(26) padding and UTC microsecond timestamps.
func (b *Bot) AfterFind(_ *gorm.DB) error {
	b.ID = trimChar(b.ID)
	b.AccountID = trimChar(b.AccountID)
	b.ComputerID = trimCharPtr(b.ComputerID)
	b.CreatedAt = normalizeTime(b.CreatedAt)
	b.DeletedAt = normalizeTimePtr(b.DeletedAt)
	return nil
}

// BotGrant models a row in the `bot_grants` table.
type BotGrant struct {
	ID        string `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID string `gorm:"column:account_id;size:26;not null;index:idx_bot_grants_account" json:"account_id"`
	BotID     string `gorm:"column:bot_id;size:26;not null" json:"bot_id"`
	Kind      string `gorm:"column:kind;not null" json:"kind"`
	Ref       string `gorm:"column:ref;not null" json:"ref"`
}

// TableName returns the SQL table name for BotGrant.
func (BotGrant) TableName() string { return "bot_grants" }

// AfterFind normalizes Postgres char(26) padding.
func (g *BotGrant) AfterFind(_ *gorm.DB) error {
	g.ID = trimChar(g.ID)
	g.AccountID = trimChar(g.AccountID)
	g.BotID = trimChar(g.BotID)
	return nil
}

// Channel models a row in the `channels` table.
type Channel struct {
	ID           string  `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID    string  `gorm:"column:account_id;size:26;not null;index:idx_channels_account" json:"account_id"`
	Name         string  `gorm:"column:name;not null" json:"name"`
	Instructions *string `gorm:"column:instructions" json:"instructions,omitempty"`
	LeadBotID    *string `gorm:"column:lead_bot_id;size:26" json:"lead_bot_id,omitempty"`
	Routing      string  `gorm:"column:routing;not null" json:"routing"`
	Version      int64   `gorm:"column:version;not null" json:"version"`
}

// TableName returns the SQL table name for Channel.
func (Channel) TableName() string { return "channels" }

// AfterFind normalizes Postgres char(26) padding.
func (c *Channel) AfterFind(_ *gorm.DB) error {
	c.ID = trimChar(c.ID)
	c.AccountID = trimChar(c.AccountID)
	c.LeadBotID = trimCharPtr(c.LeadBotID)
	return nil
}

// ChannelMember models a row in the `channel_members` table.
type ChannelMember struct {
	ChannelID  string `gorm:"column:channel_id;primaryKey;size:26" json:"channel_id"`
	MemberKind string `gorm:"column:member_kind;primaryKey" json:"member_kind"`
	MemberID   string `gorm:"column:member_id;primaryKey;size:26" json:"member_id"`
	AccountID  string `gorm:"column:account_id;size:26;not null;index:idx_channel_members_account" json:"account_id"`
}

// TableName returns the SQL table name for ChannelMember.
func (ChannelMember) TableName() string { return "channel_members" }

// AfterFind normalizes Postgres char(26) padding.
func (m *ChannelMember) AfterFind(_ *gorm.DB) error {
	m.ChannelID = trimChar(m.ChannelID)
	m.MemberID = trimChar(m.MemberID)
	m.AccountID = trimChar(m.AccountID)
	return nil
}

// Key returns the canonical composite repository key for m.
func (m ChannelMember) Key() string {
	return ChannelMemberKey(m.ChannelID, m.MemberKind, m.MemberID)
}

// Conversation models a row in the `conversations` table.
type Conversation struct {
	ID        string    `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID string    `gorm:"column:account_id;size:26;not null;index:idx_conversations_account" json:"account_id"`
	BotID     *string   `gorm:"column:bot_id;size:26" json:"bot_id,omitempty"`
	ChannelID *string   `gorm:"column:channel_id;size:26" json:"channel_id,omitempty"`
	Kind      string    `gorm:"column:kind;not null" json:"kind"`
	Title     *string   `gorm:"column:title" json:"title,omitempty"`
	ParentID  *string   `gorm:"column:parent_id;size:26" json:"parent_id,omitempty"`
	CreatedAt time.Time `gorm:"column:created_at;not null;index:idx_conversations_created_at" json:"created_at"`
}

// TableName returns the SQL table name for Conversation.
func (Conversation) TableName() string { return "conversations" }

// AfterFind normalizes Postgres char(26) padding and UTC microsecond timestamps.
func (c *Conversation) AfterFind(_ *gorm.DB) error {
	c.ID = trimChar(c.ID)
	c.AccountID = trimChar(c.AccountID)
	c.BotID = trimCharPtr(c.BotID)
	c.ChannelID = trimCharPtr(c.ChannelID)
	c.ParentID = trimCharPtr(c.ParentID)
	c.CreatedAt = normalizeTime(c.CreatedAt)
	return nil
}

// Message models a row in the `messages` table.
type Message struct {
	ID             string    `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID      string    `gorm:"column:account_id;size:26;not null;index:idx_messages_account" json:"account_id"`
	ConversationID string    `gorm:"column:conversation_id;size:26;not null;index:idx_messages_conversation_id" json:"conversation_id"`
	Role           string    `gorm:"column:role;not null" json:"role"`
	Blocks         JSON      `gorm:"column:blocks;not null" json:"blocks"`
	RunID          *string   `gorm:"column:run_id;size:26" json:"run_id,omitempty"`
	CreatedAt      time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the SQL table name for Message.
func (Message) TableName() string { return "messages" }

// AfterFind normalizes Postgres char(26) padding and UTC microsecond timestamps.
func (m *Message) AfterFind(_ *gorm.DB) error {
	m.ID = trimChar(m.ID)
	m.AccountID = trimChar(m.AccountID)
	m.ConversationID = trimChar(m.ConversationID)
	m.RunID = trimCharPtr(m.RunID)
	m.CreatedAt = normalizeTime(m.CreatedAt)
	return nil
}

// Run models a row in the `runs` table.
type Run struct {
	ID             string     `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID      string     `gorm:"column:account_id;size:26;not null;index:idx_runs_account" json:"account_id"`
	BotID          string     `gorm:"column:bot_id;size:26;not null" json:"bot_id"`
	ConversationID string     `gorm:"column:conversation_id;size:26;not null" json:"conversation_id"`
	Origin         string     `gorm:"column:origin;not null" json:"origin"`
	ParentRun      *string    `gorm:"column:parent_run;size:26" json:"parent_run,omitempty"`
	Status         string     `gorm:"column:status;not null;index:idx_runs_status" json:"status"`
	Fence          int64      `gorm:"column:fence;not null" json:"fence"`
	Usage          *JSON      `gorm:"column:usage" json:"usage,omitempty"`
	StartedAt      time.Time  `gorm:"column:started_at;not null" json:"started_at"`
	EndedAt        *time.Time `gorm:"column:ended_at" json:"ended_at,omitempty"`
}

// TableName returns the SQL table name for Run.
func (Run) TableName() string { return "runs" }

// AfterFind normalizes Postgres char(26) padding and UTC microsecond timestamps.
func (r *Run) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.BotID = trimChar(r.BotID)
	r.ConversationID = trimChar(r.ConversationID)
	r.ParentRun = trimCharPtr(r.ParentRun)
	r.StartedAt = normalizeTime(r.StartedAt)
	r.EndedAt = normalizeTimePtr(r.EndedAt)
	return nil
}

// ToolCall models a row in the `tool_calls` table.
type ToolCall struct {
	ID         string  `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID  string  `gorm:"column:account_id;size:26;not null;index:idx_tool_calls_account" json:"account_id"`
	RunID      string  `gorm:"column:run_id;size:26;not null;index:idx_tool_calls_run_id" json:"run_id"`
	Tool       string  `gorm:"column:tool;not null" json:"tool"`
	Kind       string  `gorm:"column:kind;not null" json:"kind"`
	Args       JSON    `gorm:"column:args;not null" json:"args"`
	ResultRef  *string `gorm:"column:result_ref" json:"result_ref,omitempty"`
	Decision   string  `gorm:"column:decision;not null" json:"decision"`
	DurationMS *int    `gorm:"column:duration_ms" json:"duration_ms,omitempty"`
}

// TableName returns the SQL table name for ToolCall.
func (ToolCall) TableName() string { return "tool_calls" }

// AfterFind normalizes Postgres char(26) padding.
func (tc *ToolCall) AfterFind(_ *gorm.DB) error {
	tc.ID = trimChar(tc.ID)
	tc.AccountID = trimChar(tc.AccountID)
	tc.RunID = trimChar(tc.RunID)
	return nil
}

// Assignment models a row in the `assignments` table.
type Assignment struct {
	ID        string     `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID string     `gorm:"column:account_id;size:26;not null;index:idx_assignments_account" json:"account_id"`
	RootID    string     `gorm:"column:root_id;size:26;not null;index:idx_assignments_root_id" json:"root_id"`
	ParentID  *string    `gorm:"column:parent_id;size:26" json:"parent_id,omitempty"`
	Depth     int        `gorm:"column:depth;not null" json:"depth"`
	Origin    string     `gorm:"column:origin;not null" json:"origin"`
	Requester JSON       `gorm:"column:requester;not null" json:"requester"`
	Assignee  JSON       `gorm:"column:assignee;not null" json:"assignee"`
	Brief     string     `gorm:"column:brief;not null" json:"brief"`
	Mode      string     `gorm:"column:mode;not null" json:"mode"`
	Status    string     `gorm:"column:status;not null" json:"status"`
	Result    *string    `gorm:"column:result" json:"result,omitempty"`
	Deadline  *time.Time `gorm:"column:deadline" json:"deadline,omitempty"`
}

// TableName returns the SQL table name for Assignment.
func (Assignment) TableName() string { return "assignments" }

// AfterFind normalizes Postgres char(26) padding and UTC microsecond timestamps.
func (a *Assignment) AfterFind(_ *gorm.DB) error {
	a.ID = trimChar(a.ID)
	a.AccountID = trimChar(a.AccountID)
	a.RootID = trimChar(a.RootID)
	a.ParentID = trimCharPtr(a.ParentID)
	a.Deadline = normalizeTimePtr(a.Deadline)
	return nil
}

// MemoryFile models a row in the `memory_files` table.
type MemoryFile struct {
	BotID     string    `gorm:"column:bot_id;primaryKey;size:26" json:"bot_id"`
	Path      string    `gorm:"column:path;primaryKey" json:"path"`
	AccountID string    `gorm:"column:account_id;size:26;not null;index:idx_memory_files_account" json:"account_id"`
	Content   string    `gorm:"column:content;not null" json:"content"`
	Rev       int64     `gorm:"column:rev;not null" json:"rev"`
	UpdatedAt time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
}

// TableName returns the SQL table name for MemoryFile.
func (MemoryFile) TableName() string { return "memory_files" }

// AfterFind normalizes Postgres char(26) padding and UTC microsecond timestamps.
func (mf *MemoryFile) AfterFind(_ *gorm.DB) error {
	mf.BotID = trimChar(mf.BotID)
	mf.AccountID = trimChar(mf.AccountID)
	mf.UpdatedAt = normalizeTime(mf.UpdatedAt)
	return nil
}

// Key returns the canonical composite repository key for mf.
func (mf MemoryFile) Key() string {
	return MemoryFileKey(mf.BotID, mf.Path)
}

// MemoryJournal models a row in the `memory_journal` table.
type MemoryJournal struct {
	ID        string    `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID string    `gorm:"column:account_id;size:26;not null;index:idx_memory_journal_account" json:"account_id"`
	BotID     string    `gorm:"column:bot_id;size:26;not null;index:idx_memory_journal_bot_id" json:"bot_id"`
	Path      string    `gorm:"column:path;not null" json:"path"`
	Before    *string   `gorm:"column:before" json:"before,omitempty"`
	After     *string   `gorm:"column:after" json:"after,omitempty"`
	RunID     *string   `gorm:"column:run_id;size:26" json:"run_id,omitempty"`
	Actor     string    `gorm:"column:actor;not null" json:"actor"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the SQL table name for MemoryJournal.
func (MemoryJournal) TableName() string { return "memory_journal" }

// AfterFind normalizes Postgres char(26) padding and UTC microsecond timestamps.
func (mj *MemoryJournal) AfterFind(_ *gorm.DB) error {
	mj.ID = trimChar(mj.ID)
	mj.AccountID = trimChar(mj.AccountID)
	mj.BotID = trimChar(mj.BotID)
	mj.RunID = trimCharPtr(mj.RunID)
	mj.CreatedAt = normalizeTime(mj.CreatedAt)
	return nil
}

// --- Store Constructors ---

// Open opens a Postgres or SQLite connection using the requested dialect and
// returns a Store exposing all 11 repositories and ports.Tx. Raw DSN credentials
// are never included in error strings.
func Open(ctx context.Context, dialect Dialect, dsn string, opts ...Option) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !dialect.Valid() {
		return nil, fmt.Errorf("%w: unsupported dialect %q (valid: postgres, sqlite)", ports.ErrInvalidInput, dialect)
	}
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("%w: empty database dsn", ports.ErrInvalidInput)
	}

	var (
		sqlDB *sql.DB
		err   error
	)

	switch dialect {
	case DialectPostgres:
		sqlDB, err = sql.Open("pgx", dsn)
		if err != nil {
			return nil, fmt.Errorf("bots: open postgres (%s): invalid configuration", migrate.RedactDSN(dsn))
		}
		if pingErr := sqlDB.PingContext(ctx); pingErr != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("bots: connect postgres (%s): connection failed", migrate.RedactDSN(dsn))
		}
	case DialectSQLite:
		openDSN := prepareSQLiteDSN(dsn)
		sqlDB, err = sql.Open(sqliteDriverName, openDSN)
		if err != nil {
			return nil, fmt.Errorf("bots: open sqlite (%s): invalid configuration", migrate.RedactDSN(dsn))
		}
		// Serialize SQLite pool connections so :memory: databases stay pinned
		// and PRAGMA foreign_keys / busy_timeout apply deterministically under -race.
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
		sqlDB.SetConnMaxLifetime(0)
		if err := configureSQLiteConn(ctx, sqlDB, isMemorySQLiteDSN(dsn)); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("bots: configure sqlite (%s): connection failed", migrate.RedactDSN(dsn))
		}
	}

	st, err := newStoreFromSQL(sqlDB, dialect, true, opts...)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return st, nil
}

// NewFromSQL wraps an existing *sql.DB in a GORM-backed Store for the given
// dialect. The caller retains ownership of sqlDB (Store.Close is a no-op).
func NewFromSQL(sqlDB *sql.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: nil sql.DB", ports.ErrInvalidInput)
	}
	if !dialect.Valid() {
		return nil, fmt.Errorf("%w: unsupported dialect %q (valid: postgres, sqlite)", ports.ErrInvalidInput, dialect)
	}
	if dialect == DialectSQLite {
		if err := configureSQLiteConn(context.Background(), sqlDB, true); err != nil {
			return nil, err
		}
	}
	return newStoreFromSQL(sqlDB, dialect, false, opts...)
}

// New wraps an existing *gorm.DB in a Store for the given dialect. The caller
// retains ownership of db's underlying connection pool.
func New(db *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil gorm.DB", ports.ErrInvalidInput)
	}
	if !dialect.Valid() {
		return nil, fmt.Errorf("%w: unsupported dialect %q (valid: postgres, sqlite)", ports.ErrInvalidInput, dialect)
	}
	if db.Dialector != nil && db.Dialector.Name() != "" && db.Dialector.Name() != string(dialect) {
		return nil, fmt.Errorf("%w: gorm dialector %q does not match requested dialect %q", ports.ErrInvalidInput, db.Dialector.Name(), dialect)
	}
	cfg := defaultStoreConfig(opts...)
	return &Store{
		gormDB:  db,
		dialect: dialect,
		clock:   cfg.clock,
		logger:  cfg.logger,
	}, nil
}

func defaultStoreConfig(opts ...Option) storeConfig {
	cfg := storeConfig{
		clock:  ports.RealClock{},
		logger: slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.clock == nil {
		cfg.clock = ports.RealClock{}
	}
	if cfg.logger == nil {
		cfg.logger = slog.Default()
	}
	return cfg
}

func newStoreFromSQL(sqlDB *sql.DB, dialect Dialect, ownsDB bool, opts ...Option) (*Store, error) {
	cfg := defaultStoreConfig(opts...)

	var dial gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dial = postgres.New(postgres.Config{Conn: sqlDB})
	case DialectSQLite:
		dial = sqliteDialector{Conn: sqlDB}
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	gormDB, err := gorm.Open(dial, &gorm.Config{
		Logger:                 logger.Discard,
		TranslateError:         true,
		SkipDefaultTransaction: true,
		NowFunc: func() time.Time {
			return cfg.clock.Now().UTC().Truncate(time.Microsecond)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("bots: initialize gorm (%s): %w", dialect, err)
	}

	return &Store{
		gormDB:  gormDB,
		sqlDB:   sqlDB,
		ownsDB:  ownsDB,
		dialect: dialect,
		clock:   cfg.clock,
		logger:  cfg.logger,
	}, nil
}

func isMemorySQLiteDSN(dsn string) bool {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == ":memory:" {
		return true
	}
	if strings.HasPrefix(trimmed, "file::memory:") {
		return true
	}
	return strings.Contains(trimmed, "mode=memory")
}

func prepareSQLiteDSN(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == ":memory:" {
		return trimmed
	}
	if strings.HasPrefix(trimmed, "file:") {
		if u, err := url.Parse(trimmed); err == nil {
			q := u.Query()
			hasFK := false
			hasBusy := false
			for _, p := range q["_pragma"] {
				lp := strings.ToLower(p)
				if strings.HasPrefix(lp, "foreign_keys") {
					hasFK = true
				}
				if strings.HasPrefix(lp, "busy_timeout") {
					hasBusy = true
				}
			}
			if !hasFK {
				q.Add("_pragma", "foreign_keys(1)")
			}
			if !hasBusy {
				q.Add("_pragma", "busy_timeout(5000)")
			}
			u.RawQuery = q.Encode()
			return u.String()
		}
		return trimmed
	}
	if strings.Contains(trimmed, "?") {
		lower := strings.ToLower(trimmed)
		var extra []string
		if !strings.Contains(lower, "foreign_keys") {
			extra = append(extra, "_pragma=foreign_keys(1)")
		}
		if !strings.Contains(lower, "busy_timeout") {
			extra = append(extra, "_pragma=busy_timeout(5000)")
		}
		if len(extra) == 0 {
			return trimmed
		}
		return trimmed + "&" + strings.Join(extra, "&")
	}
	return trimmed + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
}

func configureSQLiteConn(ctx context.Context, sqlDB *sql.DB, isMemory bool) error {
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return fmt.Errorf("enable foreign_keys: %w", err)
	}
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
		return fmt.Errorf("set busy_timeout: %w", err)
	}
	if !isMemory {
		if _, err := sqlDB.ExecContext(ctx, "PRAGMA journal_mode = WAL"); err != nil {
			return fmt.Errorf("enable WAL: %w", err)
		}
	}
	return nil
}
