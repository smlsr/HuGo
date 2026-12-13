package attachments

import (
	"context"
	"strings"

	"github.com/hugo-ai/hugo/internal/routines/run"
	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
)

// RoutineOutputHook connects internal/routines/run.Executor to the attachments
// service for standing inputs, attach_file fire tagging, MEDIA: reply lines,
// and settled routine_runs output records.
type RoutineOutputHook struct {
	svc *Service
}

var _ run.OutputHook = (*RoutineOutputHook)(nil)

// NewRoutineOutputHook returns a RoutineOutputHook backed by svc.
func NewRoutineOutputHook(svc *Service) *RoutineOutputHook {
	return &RoutineOutputHook{svc: svc}
}

// WithFireContext embeds routine fire identifiers on ctx for tool handlers.
func (h *RoutineOutputHook) WithFireContext(ctx context.Context, routineID, fireID string) context.Context {
	return WithRoutineFireContext(ctx, RoutineFireContext{
		RoutineID: routineID,
		FireID:    fireID,
	})
}

// RenderStandingAttachments loads standing inputs for routineID and renders
// the `turn.attachments` slot block with secret scrubbing and fencing.
func (h *RoutineOutputHook) RenderStandingAttachments(ctx context.Context, routineID string, knownSecrets []string) (string, error) {
	if h == nil || h.svc == nil {
		return "", nil
	}
	items, err := h.svc.ListRoutineStanding(ctx, routineID)
	if err != nil || len(items) == 0 {
		return "", err
	}
	rendered := RenderTurnAttachments(ctx, items, RenderOptions{
		Blobs:        h.svc.blobs,
		KnownSecrets: knownSecrets,
	})
	return rendered.Text, nil
}

// SettleRoutineOutput parses MEDIA: output lines and reply sentinels, records
// routine_output attachments, and persists settled output columns on routine_runs.
func (h *RoutineOutputHook) SettleRoutineOutput(ctx context.Context, settle run.RoutineOutputSettle) (run.RoutineOutputDecision, error) {
	cleanedReply, mediaRefs := ParseMediaLines(settle.FinalReply)
	sentinel, summary := ParseReplySentinel(cleanedReply)

	if h != nil && h.svc != nil && len(mediaRefs) > 0 && strings.TrimSpace(settle.WorkspaceDir) != "" {
		if _, err := h.svc.MaterializeMediaLines(ctx, settle.WorkspaceDir, mediaRefs, UploadRequest{
			BotID:          settle.BotID,
			RunID:          settle.RunID,
			ConversationID: settle.ThreadID,
			RoutineID:      settle.RoutineID,
			RoutineFireID:  settle.FireID,
			Direction:      "output",
			Role:           "report",
			Source:         "routine_output",
			Actor:          Actor{Kind: "bot", ID: settle.BotID},
		}); err != nil {
			return run.RoutineOutputDecision{}, err
		}
	}

	suppressChat := sentinel == "silent"
	var deliveredTo []attstore.DeliveryTarget
	var outputMsgID *string
	if !suppressChat && strings.TrimSpace(settle.CreatingChatID) != "" {
		deliveredTo = append(deliveredTo, attstore.DeliveryTarget{
			Kind: "conversation",
			ID:   strings.TrimSpace(settle.CreatingChatID),
		})
		if strings.TrimSpace(settle.OutputMessageID) != "" {
			v := strings.TrimSpace(settle.OutputMessageID)
			outputMsgID = &v
		}
	}
	if deliveredTo == nil {
		deliveredTo = []attstore.DeliveryTarget{}
	}

	if h != nil && h.svc != nil {
		completedAt := settle.CompletedAt.UTC()
		var summaryPtr *string
		if summary != "" {
			s := summary
			summaryPtr = &s
		}
		var runIDPtr *string
		if strings.TrimSpace(settle.RunID) != "" {
			r := strings.TrimSpace(settle.RunID)
			runIDPtr = &r
		}
		if err := h.svc.RecordRoutineRunOutput(ctx, attstore.RoutineRunOutput{
			AccountID:       settle.AccountID,
			RoutineID:       settle.RoutineID,
			FireID:          settle.FireID,
			RunID:           runIDPtr,
			Sentinel:        sentinel,
			OutputMessageID: outputMsgID,
			Summary:         summaryPtr,
			DeliveredTo:     deliveredTo,
			CompletedAt:     &completedAt,
		}); err != nil {
			return run.RoutineOutputDecision{}, err
		}
	}

	return run.RoutineOutputDecision{
		Sentinel:             sentinel,
		CleanedSummary:       summary,
		SuppressChatDelivery: suppressChat,
	}, nil
}
