package attachments

import (
	"context"
	"encoding/json"
	"time"

	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
)

// TopicAttachmentAdded is the ports.Bus topic emitted whenever an attachment
// link is created (docs/spec/EVENTS.md, D-081).
const TopicAttachmentAdded = "attachment.added"

// AttachmentAddedEvent is the secret-free event envelope published on ports.Bus.
// Payloads NEVER carry file bytes, extracted text, or secret values.
type AttachmentAddedEvent struct {
	Type           string    `json:"type"`
	AttachmentID   string    `json:"attachment_id"`
	AccountID      string    `json:"account_id"`
	BotID          string    `json:"bot_id,omitempty"`
	RunID          string    `json:"run_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	RoutineID      string    `json:"routine_id,omitempty"`
	RoutineFireID  string    `json:"routine_fire_id,omitempty"`
	TransferID     string    `json:"transfer_id,omitempty"`
	Direction      string    `json:"direction"`
	Role           string    `json:"role"`
	Source         string    `json:"source"`
	BlobSHA256     string    `json:"blob_sha256"`
	Filename       string    `json:"filename"`
	MimeType       string    `json:"mime_type"`
	SizeBytes      int64     `json:"size_bytes"`
	Standing       bool      `json:"standing"`
	Tainted        bool      `json:"tainted"`
	CreatedByKind  string    `json:"created_by_kind"`
	CreatedByID    string    `json:"created_by_id"`
	At             time.Time `json:"at"`
}

func (s *Service) emitAttachmentAdded(ctx context.Context, att attstore.TaskAttachment) {
	if s.bus == nil {
		return
	}
	ev := AttachmentAddedEvent{
		Type:           TopicAttachmentAdded,
		AttachmentID:   att.ID,
		AccountID:      att.AccountID,
		BotID:          deref(att.BotID),
		RunID:          deref(att.RunID),
		ConversationID: deref(att.ConversationID),
		RoutineID:      deref(att.RoutineID),
		RoutineFireID:  deref(att.RoutineFireID),
		TransferID:     deref(att.TransferID),
		Direction:      att.Direction,
		Role:           att.Role,
		Source:         att.Source,
		BlobSHA256:     att.BlobSHA256,
		Filename:       att.Filename,
		MimeType:       att.MimeType,
		SizeBytes:      att.SizeBytes,
		Standing:       att.Standing,
		Tainted:        att.Tainted,
		CreatedByKind:  att.CreatedByKind,
		CreatedByID:    att.CreatedByID,
		At:             att.CreatedAt.UTC(),
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	if err := s.bus.Publish(ctx, TopicAttachmentAdded, payload); err != nil && s.logger != nil {
		s.logger.WarnContext(ctx, "attachments.event_publish_failed",
			"account_id", att.AccountID,
			"attachment_id", att.ID,
			"outcome", "warn",
		)
	}
}
