package transfers

import (
	"fmt"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	StatusRequested = "requested"
	StatusParked    = "parked"
	StatusGranted   = "granted"
	StatusResumed   = "resumed"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"

	ModeCheckpoint = "checkpoint"
	ModeLive       = "live"

	PlacementHost      = "host"
	PlacementCompanion = "companion"

	ActorUser   = "user"
	ActorBot    = "bot"
	ActorSystem = "system"

	defaultListLimit = 50
	maxListLimit     = 200
)

var (
	// ErrTransferInFlight indicates the run already has a transfer in requested/parked/granted state.
	ErrTransferInFlight = fmt.Errorf("%w: run already has a transfer in flight", ports.ErrConflict)

	// ErrCannotCancel indicates the transfer has already been granted or reached a terminal state.
	ErrCannotCancel = fmt.Errorf("%w: transfer can only be cancelled before lease grant", ports.ErrConflict)

	// ErrTransferCancelled indicates ClaimGrant lost the commit race to a concurrent cancellation.
	ErrTransferCancelled = fmt.Errorf("%w: transfer was cancelled before grant", ports.ErrConflict)

	// ErrInvalidTransition indicates a requested transfer state transition is not permitted.
	ErrInvalidTransition = fmt.Errorf("%w: invalid transfer state transition", ports.ErrConflict)
)

// RunTransfer mirrors table `run_transfers` (migration 0024 / bot 0009).
type RunTransfer struct {
	ID                string     `json:"id"`
	AccountID         string     `json:"account_id"`
	BotID             string     `json:"bot_id"`
	RunID             string     `json:"run_id"`
	BatchID           *string    `json:"batch_id,omitempty"`
	SourceDeviceID    string     `json:"source_device_id"`
	TargetDeviceID    string     `json:"target_device_id"`
	Mode              string     `json:"mode"`
	Status            string     `json:"status"`
	FromFence         int64      `json:"from_fence"`
	ToFence           *int64     `json:"to_fence,omitempty"`
	SnapshotSHA256    *string    `json:"snapshot_sha256,omitempty"`
	ManifestSHA256    *string    `json:"manifest_sha256,omitempty"`
	PromptPackSHA     *string    `json:"prompt_pack_sha,omitempty"`
	KVSnapshotVersion *int64     `json:"kv_snapshot_version,omitempty"`
	AttachmentCount   int        `json:"attachment_count"`
	BytesTotal        int64      `json:"bytes_total"`
	BytesMoved        int64      `json:"bytes_moved"`
	FailureCode       *string    `json:"failure_code,omitempty"`
	Reason            *string    `json:"reason,omitempty"`
	RequestedByKind   string     `json:"requested_by_kind"`
	RequestedByID     string     `json:"requested_by_id"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
}

// ParkedUpdate carries snapshot metadata recorded when a transfer enters `parked`.
type ParkedUpdate struct {
	SnapshotSHA256    string
	ManifestSHA256    string
	PromptPackSHA     string
	KVSnapshotVersion int64
	AttachmentCount   int
	BytesTotal        int64
	BytesMoved        int64
}

// ListPage holds one cursor-paginated slice of RunTransfer rows.
type ListPage struct {
	Items      []RunTransfer `json:"items"`
	NextCursor string        `json:"next_cursor"`
}

// RunInfo summarizes a tenant-verified row from table `runs`.
type RunInfo struct {
	ID             string
	AccountID      string
	BotID          string
	ConversationID string
	Status         string
	Fence          int64
}

// DeviceInfo summarizes a tenant-verified row from table `devices`.
type DeviceInfo struct {
	ID         string
	AccountID  string
	Name       string
	Kind       string
	LastSeenAt *time.Time
	RevokedAt  *time.Time
}

// IsCompanion reports whether the device kind represents an always-on companion.
func (d DeviceInfo) IsCompanion() bool {
	return strings.EqualFold(strings.TrimSpace(d.Kind), PlacementCompanion)
}

// IsHost reports whether the device kind represents a host (desktop/server/laptop).
func (d DeviceInfo) IsHost() bool {
	k := strings.ToLower(strings.TrimSpace(d.Kind))
	return k == "desktop" || k == "server" || k == "host" || k == "laptop" || k == "local"
}

// IsOnline reports whether the device is not revoked and was seen within maxAge of now.
func (d DeviceInfo) IsOnline(now time.Time, maxAge time.Duration) bool {
	if d.RevokedAt != nil {
		return false
	}
	if d.LastSeenAt == nil {
		return false
	}
	if maxAge <= 0 {
		return true
	}
	return now.UTC().Sub(d.LastSeenAt.UTC()) <= maxAge
}

// IsTerminal reports whether a transfer status is final.
func IsTerminal(status string) bool {
	return status == StatusResumed || status == StatusFailed || status == StatusCancelled
}

// ValidMode checks whether mode is `checkpoint` or `live`.
func ValidMode(mode string) bool {
	return mode == ModeCheckpoint || mode == ModeLive
}

// ValidPlacement checks whether placement is `host` or `companion`.
func ValidPlacement(p string) bool {
	return p == PlacementHost || p == PlacementCompanion
}

type runTransferRow struct {
	ID                string  `gorm:"column:id;primaryKey"`
	AccountID         string  `gorm:"column:account_id"`
	BotID             string  `gorm:"column:bot_id"`
	RunID             string  `gorm:"column:run_id"`
	BatchID           *string `gorm:"column:batch_id"`
	SourceDeviceID    string  `gorm:"column:source_device_id"`
	TargetDeviceID    string  `gorm:"column:target_device_id"`
	Mode              string  `gorm:"column:mode"`
	Status            string  `gorm:"column:status"`
	FromFence         int64   `gorm:"column:from_fence"`
	ToFence           *int64  `gorm:"column:to_fence"`
	SnapshotSHA256    *string `gorm:"column:snapshot_sha256"`
	ManifestSHA256    *string `gorm:"column:manifest_sha256"`
	PromptPackSHA     *string `gorm:"column:prompt_pack_sha"`
	KVSnapshotVersion *int64  `gorm:"column:kv_snapshot_version"`
	AttachmentCount   int     `gorm:"column:attachment_count"`
	BytesTotal        int64   `gorm:"column:bytes_total"`
	BytesMoved        int64   `gorm:"column:bytes_moved"`
	FailureCode       *string `gorm:"column:failure_code"`
	Reason            *string `gorm:"column:reason"`
	RequestedByKind   string  `gorm:"column:requested_by_kind"`
	RequestedByID     string  `gorm:"column:requested_by_id"`
	CreatedAt         string  `gorm:"column:created_at"`
	UpdatedAt         string  `gorm:"column:updated_at"`
	CompletedAt       *string `gorm:"column:completed_at"`
}

func (runTransferRow) TableName() string { return "run_transfers" }

// tsLayout is a fixed-width 9-digit nanosecond UTC RFC3339 format so lexical
// TEXT comparisons in SQLite preserve exact chronological order within the same second.
const tsLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string {
	return t.UTC().Format(tsLayout)
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		tsLayout,
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func parseTimePtr(s *string) *time.Time {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	t := parseTime(*s)
	if t.IsZero() {
		return nil
	}
	return &t
}

func (r runTransferRow) toDomain() RunTransfer {
	return RunTransfer{
		ID:                strings.TrimSpace(r.ID),
		AccountID:         strings.TrimSpace(r.AccountID),
		BotID:             strings.TrimSpace(r.BotID),
		RunID:             strings.TrimSpace(r.RunID),
		BatchID:           trimStrPtr(r.BatchID),
		SourceDeviceID:    strings.TrimSpace(r.SourceDeviceID),
		TargetDeviceID:    strings.TrimSpace(r.TargetDeviceID),
		Mode:              strings.TrimSpace(r.Mode),
		Status:            strings.TrimSpace(r.Status),
		FromFence:         r.FromFence,
		ToFence:           r.ToFence,
		SnapshotSHA256:    trimStrPtr(r.SnapshotSHA256),
		ManifestSHA256:    trimStrPtr(r.ManifestSHA256),
		PromptPackSHA:     trimStrPtr(r.PromptPackSHA),
		KVSnapshotVersion: r.KVSnapshotVersion,
		AttachmentCount:   r.AttachmentCount,
		BytesTotal:        r.BytesTotal,
		BytesMoved:        r.BytesMoved,
		FailureCode:       trimStrPtr(r.FailureCode),
		Reason:            trimStrPtr(r.Reason),
		RequestedByKind:   strings.TrimSpace(r.RequestedByKind),
		RequestedByID:     strings.TrimSpace(r.RequestedByID),
		CreatedAt:         parseTime(r.CreatedAt),
		UpdatedAt:         parseTime(r.UpdatedAt),
		CompletedAt:       parseTimePtr(r.CompletedAt),
	}
}

func trimStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return &v
}

func strPtrIfNonEmpty(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}
