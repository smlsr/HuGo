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
// the `turn.attachments` slot block with secret scrubbing, fencing, and taint propagation.
func (h *RoutineOutputHook) RenderStandingAttachments(ctx context.Context, routineID string, knownSecrets []string) (run.StandingAttachments, error) {
	if h == nil || h.svc == nil {
		return run.StandingAttachments{}, nil
	}
	items, err := h.svc.ListRoutineStanding(ctx, routineID)
	if err != nil || len(items) == 0 {
		return run.StandingAttachments{}, err
	}
	rendered := RenderTurnAttachments(ctx, items, RenderOptions{
		Service:      h.svc,
		Blobs:        h.svc.blobs,
		KnownSecrets: knownSecrets,
	})
	return run.StandingAttachments{
		Text:    rendered.Text,
		Tainted: rendered.AnyTainted,
	}, nil
}

// PrepareRoutineOutput parses MEDIA: output lines and reply sentinels and
// materializes workspace artifacts before chat delivery without recording
// delivery metadata prematurely.
func (h *RoutineOutputHook) PrepareRoutineOutput(ctx context.Context, prep run.RoutineOutputPrepare) (run.RoutineOutputDecision, error) {
	cleanedReply, mediaRefs := ParseMediaLines(prep.FinalReply)
	sentinel, summary := ParseReplySentinel(cleanedReply)

	if h != nil && h.svc != nil && len(mediaRefs) > 0 && strings.TrimSpace(prep.WorkspaceDir) != "" {
		if _, err := h.svc.MaterializeMediaLines(ctx, prep.WorkspaceDir, mediaRefs, UploadRequest{
			BotID:          prep.BotID,
			RunID:          prep.RunID,
			ConversationID: prep.ThreadID,
			RoutineID:      prep.RoutineID,
			RoutineFireID:  prep.FireID,
			Direction:      "output",
			Role:           "report",
			Source:         "routine_output",
			Actor:          Actor{Kind: "bot", ID: prep.BotID},
		}); err != nil {
			return run.RoutineOutputDecision{}, err
		}
	}

	return run.RoutineOutputDecision{
		Sentinel:             sentinel,
		CleanedSummary:       ScrubSecrets(summary, nil),
		SuppressChatDelivery: sentinel == "silent",
	}, nil
}

// RecordRoutineOutput persists settled routine output metadata on routine_runs
// after chat reporting completes. OutputMessageID and DeliveredTo are stored
// only when the caller confirms delivery succeeded.
func (h *RoutineOutputHook) RecordRoutineOutput(ctx context.Context, rec run.RoutineOutputRecord) error {
	if h == nil || h.svc == nil {
		return nil
	}
	deliveredTo := make([]attstore.DeliveryTarget, 0, len(rec.DeliveredTo))
	for _, target := range rec.DeliveredTo {
		if strings.TrimSpace(target.Kind) == "" || strings.TrimSpace(target.ID) == "" {
			continue
		}
		deliveredTo = append(deliveredTo, attstore.DeliveryTarget{
			Kind: strings.TrimSpace(target.Kind),
			ID:   strings.TrimSpace(target.ID),
		})
	}
	var outputMsgID *string
	if len(deliveredTo) > 0 && strings.TrimSpace(rec.OutputMessageID) != "" {
		v := strings.TrimSpace(rec.OutputMessageID)
		outputMsgID = &v
	}
	var summaryPtr *string
	if clean := ScrubSecrets(strings.TrimSpace(rec.Summary), nil); clean != "" {
		summaryPtr = &clean
	}
	var runIDPtr *string
	if strings.TrimSpace(rec.RunID) != "" {
		r := strings.TrimSpace(rec.RunID)
		runIDPtr = &r
	}
	completedAt := rec.CompletedAt.UTC()
	return h.svc.RecordRoutineRunOutput(ctx, attstore.RoutineRunOutput{
		AccountID:       rec.AccountID,
		RoutineID:       rec.RoutineID,
		FireID:          rec.FireID,
		RunID:           runIDPtr,
		Sentinel:        rec.Sentinel,
		OutputMessageID: outputMsgID,
		Summary:         summaryPtr,
		DeliveredTo:     deliveredTo,
		CompletedAt:     &completedAt,
	})
}
