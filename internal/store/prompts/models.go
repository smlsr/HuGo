// Package prompts implements the GORM models and tenant-scoped repository for
// prompt_overrides and prompt_override_revisions defined in
// db/migrations/0024_prompt_registry.sql and db/migrations/bot/0008_prompt_registry.sql
// (CR-018 / CAP-AGENT-PIPELINE-02).
package prompts

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect selects the target SQL backend shared by cloud Postgres and bot SQLite.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// Status values for prompt_overrides.status.
const (
	StatusDraft    = "draft"
	StatusActive   = "active"
	StatusArchived = "archived"
)

// PromptOverride maps to the prompt_overrides table.
// Platform-scope rows carry AccountID == nil and ScopeKind == "platform".
type PromptOverride struct {
	ID          string    `gorm:"column:id;type:char(26);primaryKey"`
	AccountID   *string   `gorm:"column:account_id;type:char(26);index"`
	ScopeKind   string    `gorm:"column:scope_kind;type:text;not null"`
	ScopeID     string    `gorm:"column:scope_id;type:text;not null;default:''"`
	SlotID      string    `gorm:"column:slot_id;type:text;not null"`
	Mode        string    `gorm:"column:mode;type:text;not null"`
	Template    string    `gorm:"column:template;type:text;not null"`
	VarsDefault string    `gorm:"column:vars_default;type:text;not null;default:'{}'"`
	Status      string    `gorm:"column:status;type:text;not null"`
	Version     int64     `gorm:"column:version;not null"`
	Checksum    string    `gorm:"column:checksum;type:text;not null"`
	Note        *string   `gorm:"column:note;type:text"`
	CreatedBy   string    `gorm:"column:created_by;type:char(26);not null"`
	CreatedAt   time.Time `gorm:"column:created_at;not null"`
	UpdatedAt   time.Time `gorm:"column:updated_at;not null"`
}

// TableName binds PromptOverride to prompt_overrides.
func (PromptOverride) TableName() string { return "prompt_overrides" }

// AccountIDValue returns the dereferenced account ID or "" for platform rows.
func (p PromptOverride) AccountIDValue() string {
	if p.AccountID == nil {
		return ""
	}
	return strings.TrimSpace(*p.AccountID)
}

// NoteValue returns the dereferenced note string or "".
func (p PromptOverride) NoteValue() string {
	if p.Note == nil {
		return ""
	}
	return *p.Note
}

// VarsDefaultMap decodes VarsDefault JSON into a map.
func (p PromptOverride) VarsDefaultMap() map[string]any {
	if strings.TrimSpace(p.VarsDefault) == "" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(p.VarsDefault), &m); err != nil {
		return nil
	}
	return m
}

// PromptOverrideRevision maps to the immutable prompt_override_revisions table.
type PromptOverrideRevision struct {
	ID         string    `gorm:"column:id;type:char(26);primaryKey"`
	AccountID  *string   `gorm:"column:account_id;type:char(26);index"`
	OverrideID string    `gorm:"column:override_id;type:char(26);not null"`
	Version    int64     `gorm:"column:version;not null"`
	Mode       string    `gorm:"column:mode;type:text;not null"`
	Status     string    `gorm:"column:status;type:text;not null"`
	Template   string    `gorm:"column:template;type:text;not null"`
	Checksum   string    `gorm:"column:checksum;type:text;not null"`
	Actor      string    `gorm:"column:actor;type:char(26);not null"`
	CreatedAt  time.Time `gorm:"column:created_at;not null"`
}

// TableName binds PromptOverrideRevision to prompt_override_revisions.
func (PromptOverrideRevision) TableName() string { return "prompt_override_revisions" }

// ListFilter filters tenant prompt overrides.
type ListFilter struct {
	ScopeKind string
	ScopeID   string
	SlotID    string
	Status    string
	Cursor    string
	Limit     int
}

// Page holds a paginated slice of records and an optional opaque cursor.
type Page[T any] struct {
	Items      []T
	NextCursor string
}

// Option customizes Store construction.
type Option func(*storeConfig)

type storeConfig struct {
	clock  ports.Clock
	logger *slog.Logger
}

// WithClock overrides the clock used for timestamps and ULID generation.
func WithClock(c ports.Clock) Option {
	return func(cfg *storeConfig) {
		if c != nil {
			cfg.clock = c
		}
	}
}

// WithLogger overrides the structured logger.
func WithLogger(l *slog.Logger) Option {
	return func(cfg *storeConfig) {
		if l != nil {
			cfg.logger = l
		}
	}
}

// ErrNotDraft indicates an attempted edit against a non-draft override.
var ErrNotDraft = fmt.Errorf("%w: only draft overrides may be edited directly", ports.ErrConflict)

// ErrVersionMismatch indicates an optimistic concurrency conflict on expected_version.
var ErrVersionMismatch = fmt.Errorf("%w: override version mismatch", ports.ErrConflict)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu      sync.Mutex
	ulidLastMS  int64
	ulidLastRnd [10]byte
)

// NewULID generates a monotonic 26-character Crockford Base32 ULID.
func NewULID(clk ports.Clock) string {
	now := time.Now().UTC()
	if clk != nil {
		now = clk.Now().UTC()
	}
	ms := now.UnixMilli()
	if ms < 0 {
		ms = 0
	}

	ulidMu.Lock()
	defer ulidMu.Unlock()

	var rnd [10]byte
	if ms == ulidLastMS {
		rnd = ulidLastRnd
		for i := len(rnd) - 1; i >= 0; i-- {
			rnd[i]++
			if rnd[i] != 0 {
				break
			}
		}
	} else {
		_, _ = rand.Read(rnd[:])
		ulidLastMS = ms
	}
	ulidLastRnd = rnd

	var out [26]byte
	t := uint64(ms)
	for i := 9; i >= 0; i-- {
		out[i] = crockford[t&31]
		t >>= 5
	}
	// Encode 80 random bits into 16 base32 chars.
	out[10] = crockford[(rnd[0]&0xF8)>>3]
	out[11] = crockford[((rnd[0]&0x07)<<2)|((rnd[1]&0xC0)>>6)]
	out[12] = crockford[(rnd[1]&0x3E)>>1]
	out[13] = crockford[((rnd[1]&0x01)<<4)|((rnd[2]&0xF0)>>4)]
	out[14] = crockford[((rnd[2]&0x0F)<<1)|((rnd[3]&0x80)>>7)]
	out[15] = crockford[(rnd[3]&0x7C)>>2]
	out[16] = crockford[((rnd[3]&0x03)<<3)|((rnd[4]&0xE0)>>5)]
	out[17] = crockford[rnd[4]&0x1F]
	out[18] = crockford[(rnd[5]&0xF8)>>3]
	out[19] = crockford[((rnd[5]&0x07)<<2)|((rnd[6]&0xC0)>>6)]
	out[20] = crockford[(rnd[6]&0x3E)>>1]
	out[21] = crockford[((rnd[6]&0x01)<<4)|((rnd[7]&0xF0)>>4)]
	out[22] = crockford[((rnd[7]&0x0F)<<1)|((rnd[8]&0x80)>>7)]
	out[23] = crockford[(rnd[8]&0x7C)>>2]
	out[24] = crockford[((rnd[8]&0x03)<<3)|((rnd[9]&0xE0)>>5)]
	out[25] = crockford[rnd[9]&0x1F]
	return string(out[:])
}

func isUniqueViolation(err error) bool {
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

func normalizeVarsJSON(raw map[string]any) (string, error) {
	if len(raw) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return "", fmt.Errorf("%w: invalid vars_default: %v", ports.ErrInvalidInput, err)
	}
	return string(b), nil
}
