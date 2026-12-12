package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// GetRun implements GET /api/v1/runs/{runId}.
func (s *Server) GetRun(w http.ResponseWriter, r *http.Request, runId string) {
	ident, ok := s.authorizeRequest(w, r, "run", "read", "getRun")
	if !ok {
		return
	}
	rec, err := s.repos.Runs.Get(r.Context(), strings.TrimSpace(runId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.BotID, rec.ID, "ok", "getRun", http.StatusOK)
	_ = (gen.GetRun200JSONResponse{Body: runRecordToGen(rec)}).VisitGetRunResponse(w)
}

// CancelRun implements POST /api/v1/runs/{runId}/cancel.
// It cancels queued, actively executing, or parked runs, persists the
// cancelled status and ended_at timestamp in SQLite, ensures a run.cancelled
// event is emitted to the local event log, and is idempotent on already
// cancelled runs.
func (s *Server) CancelRun(w http.ResponseWriter, r *http.Request, runId string, _ gen.CancelRunParams) {
	ident, ok := s.authorizeRequest(w, r, "run", "write", "cancelRun")
	if !ok {
		return
	}
	var body gen.CancelRunJSONRequestBody
	if !decodeJSONBody(w, r, &body, true) {
		return
	}

	reason := "cancelled_by_user"
	if rawReason, exists := body["reason"]; exists && rawReason != nil {
		rs, okStr := rawReason.(string)
		if !okStr {
			writeValidationError(w, r, []httpx.FieldError{{Field: "/reason", Message: "reason must be a string"}})
			return
		}
		if trimmed := strings.TrimSpace(rs); trimmed != "" {
			reason = trimmed
		}
	}

	ctx := r.Context()
	id := strings.TrimSpace(runId)
	rec, err := s.repos.Runs.Get(ctx, id)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	curStatus := loop.RunStatus(rec.Status)
	if curStatus == loop.StatusCancelled {
		s.logEvent(ctx, slog.LevelInfo, ident.AccountID, rec.BotID, rec.ID, "already_cancelled", "cancelRun", http.StatusOK)
		_ = (gen.CancelRun200JSONResponse{Body: runRecordToGen(rec)}).VisitCancelRunResponse(w)
		return
	}
	if curStatus.IsTerminal() {
		s.logEvent(ctx, slog.LevelInfo, ident.AccountID, rec.BotID, rec.ID, "already_terminal", "cancelRun", http.StatusConflict)
		httpx.FromError(w, r, fmt.Errorf("%w: run is already in terminal state %q", ports.ErrConflict, curStatus))
		return
	}

	// Cancel in the live queue if present and wait for the worker handle (already
	// closed synchronously when removed while queued; completes promptly when an
	// active run exits on context cancellation).
	handle := s.lookupHandle(id)
	var cancelledInQueue bool
	if s.queue != nil {
		cancelledInQueue = s.queue.Cancel(id)
	}

	if cancelledInQueue {
		if handle != nil {
			waitCtx, cancel := context.WithTimeout(ctx, defaultCancelWaitPeriod)
			_, _ = handle.Wait(waitCtx)
			cancel()
		}
		s.untrackHandle(id)

		updated, getErr := s.repos.Runs.Get(ctx, id)
		if getErr != nil {
			httpx.FromError(w, r, getErr)
			return
		}
		if loop.RunStatus(updated.Status) != loop.StatusCancelled && loop.RunStatus(updated.Status).IsTerminal() {
			httpx.FromError(w, r, fmt.Errorf("%w: run completed as %q before cancellation took effect", ports.ErrConflict, updated.Status))
			return
		}

		now := s.clock.Now().UTC()
		if loop.RunStatus(updated.Status) != loop.StatusCancelled {
			updated.Status = string(loop.StatusCancelled)
			updated.EndedAt = &now
			if err := s.repos.Runs.Put(ctx, updated); err != nil {
				httpx.FromError(w, r, err)
				return
			}
		}

		// Emit run.cancelled only if the runner did not already append a terminal
		// event (for example when removed from the queue before Execute began).
		if s.events != nil {
			_, hasTerm, termErr := s.findTerminalRunEventSeq(ctx, updated)
			if termErr == nil && !hasTerm {
				_, _ = s.events.Append(ctx, eventlog.AppendRequest{
					Event: gen.RunCancelledEvent{
						RunID:       updated.ID,
						Status:      string(loop.StatusCancelled),
						CancelledBy: ident.Actor,
						EndedAt:     now.Format(time.RFC3339Nano),
						Reason:      reason,
					},
					BotID:          updated.BotID,
					ConversationID: updated.ConversationID,
					RunID:          updated.ID,
					At:             now,
				})
			}
		}
		s.logEvent(ctx, slog.LevelInfo, ident.AccountID, updated.BotID, updated.ID, "run_cancelled", "cancelRun", http.StatusOK)
		_ = (gen.CancelRun200JSONResponse{Body: runRecordToGen(updated)}).VisitCancelRunResponse(w)
		return
	}

	// Parked run cancellation when a park.Manager is wired.
	if s.parkManager != nil && (curStatus == loop.StatusWaitingApproval || curStatus == loop.StatusWaitingUser) {
		if _, err := s.parkManager.Cancel(ctx, id, reason); err != nil && !errors.Is(err, ports.ErrNotFound) {
			httpx.FromError(w, r, err)
			return
		}
		if updated, getErr := s.repos.Runs.Get(ctx, id); getErr == nil {
			if loop.RunStatus(updated.Status) != loop.StatusCancelled {
				now := s.clock.Now().UTC()
				updated.Status = string(loop.StatusCancelled)
				updated.EndedAt = &now
				_ = s.repos.Runs.Put(ctx, updated)
			}
			s.logEvent(ctx, slog.LevelInfo, ident.AccountID, updated.BotID, updated.ID, "run_cancelled_parked", "cancelRun", http.StatusOK)
			_ = (gen.CancelRun200JSONResponse{Body: runRecordToGen(updated)}).VisitCancelRunResponse(w)
			return
		}
	}

	// Non-terminal run not tracked in the live queue (for example recovered
	// from SQLite after restart): mark cancelled and emit run.cancelled.
	now := s.clock.Now().UTC()
	rec.Status = string(loop.StatusCancelled)
	rec.EndedAt = &now
	if err := s.repos.Runs.Put(ctx, rec); err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if s.events != nil {
		_, _ = s.events.Append(ctx, eventlog.AppendRequest{
			Event: gen.RunCancelledEvent{
				RunID:       rec.ID,
				Status:      string(loop.StatusCancelled),
				CancelledBy: ident.Actor,
				EndedAt:     now.Format(time.RFC3339Nano),
				Reason:      reason,
			},
			BotID:          rec.BotID,
			ConversationID: rec.ConversationID,
			RunID:          rec.ID,
			At:             now,
		})
	}
	s.logEvent(ctx, slog.LevelInfo, ident.AccountID, rec.BotID, rec.ID, "run_cancelled_persisted", "cancelRun", http.StatusOK)
	_ = (gen.CancelRun200JSONResponse{Body: runRecordToGen(rec)}).VisitCancelRunResponse(w)
}
