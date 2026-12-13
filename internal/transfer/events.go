package transfer

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	xferstore "github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// TopicTransferRequested is published on ports.Bus when a run transfer is created.
	TopicTransferRequested = "run.transfer.requested"
	// TopicTransferCompleted is published on ports.Bus when a run resumes on the target device.
	TopicTransferCompleted = "run.transfer.completed"
	// TopicTransferFailed is published on ports.Bus when a run transfer fails or is cancelled.
	TopicTransferFailed = "run.transfer.failed"
)

// TransferEvent is the secret-free JSON event payload published on ports.Bus
// for CR-018 transfer lifecycle events (D-080, docs/spec/EVENTS.md).
type TransferEvent struct {
	Type           string    `json:"type"`
	TransferID     string    `json:"transfer_id"`
	AccountID      string    `json:"account_id"`
	BotID          string    `json:"bot_id"`
	RunID          string    `json:"run_id"`
	BatchID        string    `json:"batch_id,omitempty"`
	SourceDeviceID string    `json:"source_device_id"`
	TargetDeviceID string    `json:"target_device_id"`
	Mode           string    `json:"mode"`
	Status         string    `json:"status"`
	FromFence      int64     `json:"from_fence"`
	ToFence        *int64    `json:"to_fence,omitempty"`
	PromptPackSHA  string    `json:"prompt_pack_sha,omitempty"`
	BytesTotal     int64     `json:"bytes_total"`
	BytesMoved     int64     `json:"bytes_moved"`
	FailureCode    string    `json:"failure_code,omitempty"`
	At             time.Time `json:"at"`
}

func (s *Service) publishEvent(ctx context.Context, topic string, tx xferstore.RunTransfer) {
	if s.bus == nil {
		return
	}
	ev := TransferEvent{
		Type:           topic,
		TransferID:     tx.ID,
		AccountID:      tx.AccountID,
		BotID:          tx.BotID,
		RunID:          tx.RunID,
		SourceDeviceID: tx.SourceDeviceID,
		TargetDeviceID: tx.TargetDeviceID,
		Mode:           tx.Mode,
		Status:         tx.Status,
		FromFence:      tx.FromFence,
		ToFence:        tx.ToFence,
		BytesTotal:     tx.BytesTotal,
		BytesMoved:     tx.BytesMoved,
		At:             s.now(),
	}
	if tx.BatchID != nil {
		ev.BatchID = *tx.BatchID
	}
	if tx.PromptPackSHA != nil {
		ev.PromptPackSHA = *tx.PromptPackSHA
	}
	if tx.FailureCode != nil {
		ev.FailureCode = *tx.FailureCode
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		s.logger.WarnContext(ctx, "transfer.event_marshal_failed",
			slog.String("topic", topic),
			slog.String("error", err.Error()),
		)
		return
	}
	if err := s.bus.Publish(ctx, topic, raw); err != nil {
		s.logger.WarnContext(ctx, "transfer.event_publish_failed",
			slog.String("topic", topic),
			slog.String("error", err.Error()),
		)
	}
}

var _ ports.Bus = (ports.Bus)(nil)
