// Package attachments implements tenant-scoped GORM persistence for task
// attachments (`task_attachments`) and settled routine fire outputs
// (`routine_runs.reply_sentinel`, `output_*`, `delivered_to`, `completed_at`)
// across both Postgres (cloud) and SQLite (bot daemon), per D-081.
package attachments

import (
	"crypto/rand"
	"database/sql/driver"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// tsLayout is a fixed-width 9-digit nanosecond UTC RFC3339 format so lexical
// TEXT comparisons in SQLite preserve exact chronological order within the same second.
const tsLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string {
	return t.UTC().Format(tsLayout)
}

func parseTimeString(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{
		tsLayout,
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999 +0000 UTC",
		"2006-01-02 15:04:05 +0000 UTC",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("store/attachments: parse timestamp %q", s)
}

// utcTimestamp encodes timestamps in fixed-width 9-digit UTC RFC3339 format so
// SQLite TEXT keyset comparisons are strictly chronological while Postgres
// timestamptz columns parse and scan natively.
type utcTimestamp time.Time

func (u utcTimestamp) Value() (driver.Value, error) {
	return time.Time(u).UTC().Format(tsLayout), nil
}

func (u *utcTimestamp) Scan(src any) error {
	if src == nil {
		*u = utcTimestamp(time.Time{})
		return nil
	}
	switch v := src.(type) {
	case time.Time:
		*u = utcTimestamp(v.UTC())
		return nil
	case string:
		t, err := parseTimeString(v)
		if err != nil {
			return err
		}
		*u = utcTimestamp(t)
		return nil
	case []byte:
		t, err := parseTimeString(string(v))
		if err != nil {
			return err
		}
		*u = utcTimestamp(t)
		return nil
	default:
		return fmt.Errorf("store/attachments: unsupported timestamp scan type %T", src)
	}
}

type taskAttachmentRow struct {
	ID             string        `gorm:"column:id;primaryKey"`
	AccountID      string        `gorm:"column:account_id;not null"`
	BotID          *string       `gorm:"column:bot_id"`
	RunID          *string       `gorm:"column:run_id"`
	ConversationID *string       `gorm:"column:conversation_id"`
	MessageID      *string       `gorm:"column:message_id"`
	AssignmentID   *string       `gorm:"column:assignment_id"`
	RoutineID      *string       `gorm:"column:routine_id"`
	RoutineFireID  *string       `gorm:"column:routine_fire_id"`
	BoardPostID    *string       `gorm:"column:board_post_id"`
	DMMessageID    *string       `gorm:"column:dm_message_id"`
	TransferID     *string       `gorm:"column:transfer_id"`
	Direction      string        `gorm:"column:direction;not null"`
	Role           string        `gorm:"column:role;not null"`
	Source         string        `gorm:"column:source;not null"`
	BlobSHA256     string        `gorm:"column:blob_sha256;not null"`
	Filename       string        `gorm:"column:filename;not null"`
	MimeType       string        `gorm:"column:mime_type;not null"`
	SizeBytes      int64         `gorm:"column:size_bytes;not null"`
	Label          *string       `gorm:"column:label"`
	Standing       bool          `gorm:"column:standing;not null"`
	Tainted        bool          `gorm:"column:tainted;not null"`
	CreatedByKind  string        `gorm:"column:created_by_kind;not null"`
	CreatedByID    string        `gorm:"column:created_by_id;not null"`
	CreatedAt      utcTimestamp  `gorm:"column:created_at;not null"`
	DeletedAt      *utcTimestamp `gorm:"column:deleted_at"`
}

func (taskAttachmentRow) TableName() string { return "task_attachments" }

func toAttachmentRow(a TaskAttachment) taskAttachmentRow {
	var del *utcTimestamp
	if a.DeletedAt != nil {
		u := utcTimestamp(a.DeletedAt.UTC())
		del = &u
	}
	return taskAttachmentRow{
		ID:             a.ID,
		AccountID:      a.AccountID,
		BotID:          a.BotID,
		RunID:          a.RunID,
		ConversationID: a.ConversationID,
		MessageID:      a.MessageID,
		AssignmentID:   a.AssignmentID,
		RoutineID:      a.RoutineID,
		RoutineFireID:  a.RoutineFireID,
		BoardPostID:    a.BoardPostID,
		DMMessageID:    a.DMMessageID,
		TransferID:     a.TransferID,
		Direction:      a.Direction,
		Role:           a.Role,
		Source:         a.Source,
		BlobSHA256:     a.BlobSHA256,
		Filename:       a.Filename,
		MimeType:       a.MimeType,
		SizeBytes:      a.SizeBytes,
		Label:          a.Label,
		Standing:       a.Standing,
		Tainted:        a.Tainted,
		CreatedByKind:  a.CreatedByKind,
		CreatedByID:    a.CreatedByID,
		CreatedAt:      utcTimestamp(a.CreatedAt.UTC()),
		DeletedAt:      del,
	}
}

func (r taskAttachmentRow) toDomain() TaskAttachment {
	var del *time.Time
	if r.DeletedAt != nil {
		t := time.Time(*r.DeletedAt).UTC()
		if !t.IsZero() {
			del = &t
		}
	}
	return TaskAttachment{
		ID:             r.ID,
		AccountID:      r.AccountID,
		BotID:          r.BotID,
		RunID:          r.RunID,
		ConversationID: r.ConversationID,
		MessageID:      r.MessageID,
		AssignmentID:   r.AssignmentID,
		RoutineID:      r.RoutineID,
		RoutineFireID:  r.RoutineFireID,
		BoardPostID:    r.BoardPostID,
		DMMessageID:    r.DMMessageID,
		TransferID:     r.TransferID,
		Direction:      r.Direction,
		Role:           r.Role,
		Source:         r.Source,
		BlobSHA256:     r.BlobSHA256,
		Filename:       r.Filename,
		MimeType:       r.MimeType,
		SizeBytes:      r.SizeBytes,
		Label:          r.Label,
		Standing:       r.Standing,
		Tainted:        r.Tainted,
		CreatedByKind:  r.CreatedByKind,
		CreatedByID:    r.CreatedByID,
		CreatedAt:      time.Time(r.CreatedAt).UTC(),
		DeletedAt:      del,
	}
}

// Dialect selects the SQL engine flavor.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// MaxStandingRoutineAttachments caps standing context attachments per routine (OpenAPI contract).
const MaxStandingRoutineAttachments = 20

// DefaultListLimit and MaxListLimit bound paginated attachment listings.
const (
	DefaultListLimit = 50
	MaxListLimit     = 200
)

// Valid enum sets matching db/migrations/0025_task_transfer_attachments.sql and OpenAPI.
var (
	validDirections = map[string]struct{}{
		"input":  {},
		"output": {},
	}
	validRoles = map[string]struct{}{
		"input":           {},
		"artifact":        {},
		"report":          {},
		"screenshot":      {},
		"tool_result":     {},
		"export":          {},
		"transfer_bundle": {},
	}
	validSources = map[string]struct{}{
		"user":            {},
		"tool":            {},
		"routine_context": {},
		"routine_output":  {},
		"a2a":             {},
		"board":           {},
		"direct_message":  {},
		"transfer":        {},
	}
	validActorKinds = map[string]struct{}{
		"user":   {},
		"bot":    {},
		"system": {},
	}
	validSentinels = map[string]struct{}{
		"none":        {},
		"silent":      {},
		"needs_input": {},
		"failure":     {},
	}
)

// TaskAttachment maps 1:1 to table `task_attachments`.
type TaskAttachment struct {
	ID             string     `gorm:"column:id;primaryKey"`
	AccountID      string     `gorm:"column:account_id;not null"`
	BotID          *string    `gorm:"column:bot_id"`
	RunID          *string    `gorm:"column:run_id"`
	ConversationID *string    `gorm:"column:conversation_id"`
	MessageID      *string    `gorm:"column:message_id"`
	AssignmentID   *string    `gorm:"column:assignment_id"`
	RoutineID      *string    `gorm:"column:routine_id"`
	RoutineFireID  *string    `gorm:"column:routine_fire_id"`
	BoardPostID    *string    `gorm:"column:board_post_id"`
	DMMessageID    *string    `gorm:"column:dm_message_id"`
	TransferID     *string    `gorm:"column:transfer_id"`
	Direction      string     `gorm:"column:direction;not null"`
	Role           string     `gorm:"column:role;not null"`
	Source         string     `gorm:"column:source;not null"`
	BlobSHA256     string     `gorm:"column:blob_sha256;not null"`
	Filename       string     `gorm:"column:filename;not null"`
	MimeType       string     `gorm:"column:mime_type;not null"`
	SizeBytes      int64      `gorm:"column:size_bytes;not null"`
	Label          *string    `gorm:"column:label"`
	Standing       bool       `gorm:"column:standing;not null"`
	Tainted        bool       `gorm:"column:tainted;not null"`
	CreatedByKind  string     `gorm:"column:created_by_kind;not null"`
	CreatedByID    string     `gorm:"column:created_by_id;not null"`
	CreatedAt      time.Time  `gorm:"column:created_at;not null"`
	DeletedAt      *time.Time `gorm:"column:deleted_at"`
}

// TableName returns the database table name.
func (TaskAttachment) TableName() string { return "task_attachments" }

// DeliveryTarget identifies one delivery destination recorded on `routine_runs.delivered_to`.
type DeliveryTarget struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

// RoutineRunOutput is the settled output view of a routine fire.
type RoutineRunOutput struct {
	AccountID       string
	RoutineID       string
	FireID          string
	RunID           *string
	Sentinel        string
	OutputMessageID *string
	Summary         *string
	DeliveredTo     []DeliveryTarget
	Attachments     []TaskAttachment
	CompletedAt     *time.Time
}

// ListFilter narrows attachment queries within the caller's tenant account.
type ListFilter struct {
	BotID          string
	RunID          string
	ConversationID string
	RoutineID      string
	RoutineFireID  string
	AssignmentID   string
	BoardPostID    string
	DMMessageID    string
	TransferID     string
	Direction      string
	Role           string
	Source         string
	Standing       *bool
	Since          *time.Time
	IncludeDeleted bool
	Cursor         string
	Limit          int
}

// ListPage is a keyset-paginated page of task attachments (newest first).
type ListPage struct {
	Items      []TaskAttachment
	NextCursor string
}

// RunRef summarizes a tenant-verified run record.
type RunRef struct {
	ID             string
	AccountID      string
	BotID          string
	ConversationID string
	Status         string
}

// ConversationRef summarizes a tenant-verified conversation record.
type ConversationRef struct {
	ID        string
	AccountID string
	BotID     string
}

// RoutineRef summarizes a tenant-verified routine record.
type RoutineRef struct {
	ID        string
	AccountID string
	BotID     string
}

// ValidateAttachment checks invariant fields before persistence.
func ValidateAttachment(a *TaskAttachment) error {
	if a == nil {
		return fmt.Errorf("%w: nil attachment", ports.ErrInvalidInput)
	}
	if _, ok := validDirections[a.Direction]; !ok {
		return fmt.Errorf("%w: invalid direction %q", ports.ErrInvalidInput, a.Direction)
	}
	if _, ok := validRoles[a.Role]; !ok {
		return fmt.Errorf("%w: invalid role %q", ports.ErrInvalidInput, a.Role)
	}
	if _, ok := validSources[a.Source]; !ok {
		return fmt.Errorf("%w: invalid source %q", ports.ErrInvalidInput, a.Source)
	}
	if _, ok := validActorKinds[a.CreatedByKind]; !ok {
		return fmt.Errorf("%w: invalid created_by_kind %q", ports.ErrInvalidInput, a.CreatedByKind)
	}
	if a.CreatedByID == "" {
		return fmt.Errorf("%w: created_by_id is required", ports.ErrInvalidInput)
	}
	if !ports.IsValidSHA256(a.BlobSHA256) {
		return fmt.Errorf("%w: blob_sha256 must be 64 lowercase hex characters", ports.ErrInvalidInput)
	}
	if a.Filename == "" || len(a.Filename) > 255 {
		return fmt.Errorf("%w: filename must be 1..255 characters", ports.ErrInvalidInput)
	}
	if a.MimeType == "" || len(a.MimeType) > 255 {
		return fmt.Errorf("%w: mime_type is required", ports.ErrInvalidInput)
	}
	if a.SizeBytes <= 0 {
		return fmt.Errorf("%w: size_bytes must be positive", ports.ErrInvalidInput)
	}
	if a.Label != nil && len(*a.Label) > 200 {
		return fmt.Errorf("%w: label exceeds 200 characters", ports.ErrInvalidInput)
	}
	return nil
}

// IsValidSentinel reports whether s is one of the canonical routine reply sentinels.
func IsValidSentinel(s string) bool {
	_, ok := validSentinels[s]
	return ok
}

// Monotonic Crockford Base32 ULID generator (matches internal/store/capabilities).
const crockford32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu      sync.Mutex
	ulidLastMS  uint64
	ulidLastRnd [10]byte
)

// NewULID returns a lexicographically sortable, strictly monotonic 26-char ULID.
func NewULID() string {
	ulidMu.Lock()
	defer ulidMu.Unlock()

	nowMS := uint64(time.Now().UTC().UnixMilli())
	var rnd [10]byte
	if nowMS <= ulidLastMS {
		nowMS = ulidLastMS
		rnd = ulidLastRnd
		carry := true
		for i := len(rnd) - 1; i >= 0 && carry; i-- {
			rnd[i]++
			if rnd[i] != 0 {
				carry = false
			}
		}
		if carry {
			nowMS++
			_, _ = rand.Read(rnd[:])
		}
	} else {
		_, _ = rand.Read(rnd[:])
	}
	ulidLastMS = nowMS
	ulidLastRnd = rnd

	var raw [16]byte
	var tsBuf [8]byte
	binary.BigEndian.PutUint64(tsBuf[:], nowMS)
	copy(raw[0:6], tsBuf[2:8])
	copy(raw[6:16], rnd[:])

	var out [26]byte
	out[0] = crockford32[(raw[0]&0xE0)>>5]
	out[1] = crockford32[raw[0]&0x1F]
	out[2] = crockford32[(raw[1]&0xF8)>>3]
	out[3] = crockford32[((raw[1]&0x07)<<2)|((raw[2]&0xC0)>>6)]
	out[4] = crockford32[(raw[2]&0x3E)>>1]
	out[5] = crockford32[((raw[2]&0x01)<<4)|((raw[3]&0xF0)>>4)]
	out[6] = crockford32[((raw[3]&0x0F)<<1)|((raw[4]&0x80)>>7)]
	out[7] = crockford32[(raw[4]&0x7C)>>2]
	out[8] = crockford32[((raw[4]&0x03)<<3)|((raw[5]&0xE0)>>5)]
	out[9] = crockford32[raw[5]&0x1F]
	out[10] = crockford32[(raw[6]&0xF8)>>3]
	out[11] = crockford32[((raw[6]&0x07)<<2)|((raw[7]&0xC0)>>6)]
	out[12] = crockford32[(raw[7]&0x3E)>>1]
	out[13] = crockford32[((raw[7]&0x01)<<4)|((raw[8]&0xF0)>>4)]
	out[14] = crockford32[((raw[8]&0x0F)<<1)|((raw[9]&0x80)>>7)]
	out[15] = crockford32[(raw[9]&0x7C)>>2]
	out[16] = crockford32[((raw[9]&0x03)<<3)|((raw[10]&0xE0)>>5)]
	out[17] = crockford32[raw[10]&0x1F]
	out[18] = crockford32[(raw[11]&0xF8)>>3]
	out[19] = crockford32[((raw[11]&0x07)<<2)|((raw[12]&0xC0)>>6)]
	out[20] = crockford32[(raw[12]&0x3E)>>1]
	out[21] = crockford32[((raw[12]&0x01)<<4)|((raw[13]&0xF0)>>4)]
	out[22] = crockford32[((raw[13]&0x0F)<<1)|((raw[14]&0x80)>>7)]
	out[23] = crockford32[(raw[14]&0x7C)>>2]
	out[24] = crockford32[((raw[14]&0x03)<<3)|((raw[15]&0xE0)>>5)]
	out[25] = crockford32[raw[15]&0x1F]
	return string(out[:])
}
