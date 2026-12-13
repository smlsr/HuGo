package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/api/gen"
	storecal "github.com/hugo-ai/hugo/internal/store/calendar"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// UnattendedModeCheckIn is the run_mode.unattended value for calendar
	// reminder and check-back wakes (docs/spec/PROMPTS.md S13).
	UnattendedModeCheckIn = "check_in"

	// LateThreshold marks a calendar wake late when fired >= 15 minutes past due.
	LateThreshold = 15 * time.Minute

	// ReminderRetryBackoff sets a failed reminder's next_attempt_at forward
	// (while leaving due_at immutable) so persistently failing rows move behind
	// healthy due reminders in ListDueReminders rather than starving the batch.
	ReminderRetryBackoff = 1 * time.Minute

	// ReminderRetryGrace is the maximum window after a reminder's immutable
	// due_at during which a failed dispatch is re-queued before expiring
	// terminally.
	ReminderRetryGrace = storecal.DefaultReminderRetryGrace

	// reminderReleaseTimeout bounds the detached cleanup context used to
	// release a reminder even when the caller context was cancelled.
	reminderReleaseTimeout = 5 * time.Second
)

// ReminderWakeRequest describes the unattended bot run started when a calendar
// reminder or wake trigger becomes due.
type ReminderWakeRequest struct {
	AccountID            string
	BotID                string
	EventID              string
	ReminderID           string
	Kind                 string
	Title                string
	OccurrenceAt         time.Time
	DueAt                time.Time
	FiredAt              time.Time
	Timezone             string
	RunModeUnattended    string // always "check_in"
	Late                 bool
	MinutesLate          int
	LinkedConversationID string
	FramePrompt          string
}

// ReminderRunner starts one unattended bot run for a due calendar reminder.
type ReminderRunner interface {
	StartReminderRun(ctx context.Context, req ReminderWakeRequest) (runID string, err error)
}

// ReminderRunnerFunc adapts a plain function to ReminderRunner.
type ReminderRunnerFunc func(ctx context.Context, req ReminderWakeRequest) (string, error)

// StartReminderRun invokes f(ctx, req).
func (f ReminderRunnerFunc) StartReminderRun(ctx context.Context, req ReminderWakeRequest) (string, error) {
	if f == nil {
		return "", nil
	}
	return f(ctx, req)
}

// ReminderFireResult reports one fired reminder from ProcessDueReminders.
type ReminderFireResult struct {
	ReminderID string
	EventID    string
	AccountID  string
	BotID      string
	RunID      string
	Late       bool
	WakeKind   string
	Request    ReminderWakeRequest
}

// TickReminders implements local.ReminderTicker so the routine scheduler calls
// ProcessDueReminders on every Tick(ctx) (TestAC3).
func (s *Service) TickReminders(ctx context.Context) error {
	_, err := s.ProcessDueReminders(ctx)
	return err
}

// ProcessDueReminders finds all pending calendar_reminders with due_at <= now,
// atomically claims each row as `fired`, starts one unattended run with
// `run_mode.unattended = check_in`, emits `calendar.reminder.due` (never notes
// or attendees), and increments `hugo.calendar.wakes{kind, late}`.
func (s *Service) ProcessDueReminders(ctx context.Context) ([]ReminderFireResult, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("%w: calendar service is nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := storecal.NormalizeTS(s.clock.Now())
	dueList, err := s.store.ListDueReminders(ctx, now, 100)
	if err != nil {
		return nil, err
	}

	runner := s.runner()
	results := make([]ReminderFireResult, 0, len(dueList))
	toppedUp := make(map[string]struct{})
	var errs []error
	// topUpRecurring materializes upcoming recurring occurrences beyond
	// MaxScheduledReminderOccurrences using the live event row guarded by
	// status/version so cancelled or updated events never receive stale rows.
	topUpRecurring := func(topCtx context.Context, item storecal.DueReminder, refTime time.Time) {
		if item.Event.RRule == nil || strings.TrimSpace(*item.Event.RRule) == "" {
			return
		}
		topKey := item.Reminder.AccountID + ":" + item.Event.ID
		if _, done := toppedUp[topKey]; done {
			return
		}
		toppedUp[topKey] = struct{}{}
		freshEv, getErr := s.store.GetEvent(topCtx, item.Event.ID)
		if getErr != nil {
			if !errors.Is(getErr, ports.ErrNotFound) {
				errs = append(errs, getErr)
			}
			return
		}
		if freshEv.Status != storecal.StatusScheduled || freshEv.RRule == nil || strings.TrimSpace(*freshEv.RRule) == "" {
			return
		}
		topUpFrom := item.Reminder.OccurrenceAt.Add(time.Microsecond)
		if refTime.After(topUpFrom) {
			topUpFrom = refTime
		}
		nextReminders, bErr := s.buildReminders(freshEv, topUpFrom)
		if bErr != nil || len(nextReminders) == 0 {
			return
		}
		ver := freshEv.Version
		if eErr := s.store.EnsureEventReminders(topCtx, freshEv.ID, &ver, nextReminders); eErr != nil {
			errs = append(errs, eErr)
		}
	}

	for _, item := range dueList {
		acctCtx := ports.WithAccount(ctx, item.Reminder.AccountID)
		claimed, claimErr := s.store.ClaimReminder(acctCtx, item.Reminder.ID, now)
		if claimErr != nil {
			errs = append(errs, claimErr)
			continue
		}
		if !claimed {
			continue
		}

		lateness := now.Sub(item.Reminder.DueAt)
		if lateness < 0 {
			lateness = 0
		}
		late := lateness >= LateThreshold
		minsLate := int(lateness / time.Minute)

		botID := ""
		if item.Event.BotID != nil {
			botID = *item.Event.BotID
		}
		convID := ""
		if item.Event.LinkedConversationID != nil {
			convID = *item.Event.LinkedConversationID
		}

		wakeKind := classifyWakeKind(item.Event, item.Reminder)
		req := ReminderWakeRequest{
			AccountID:            item.Reminder.AccountID,
			BotID:                botID,
			EventID:              item.Event.ID,
			ReminderID:           item.Reminder.ID,
			Kind:                 item.Event.Kind,
			Title:                item.Event.Title,
			OccurrenceAt:         item.Reminder.OccurrenceAt.UTC(),
			DueAt:                item.Reminder.DueAt.UTC(),
			FiredAt:              now,
			Timezone:             item.Event.Timezone,
			RunModeUnattended:    UnattendedModeCheckIn,
			Late:                 late,
			MinutesLate:          minsLate,
			LinkedConversationID: convID,
			FramePrompt:          renderReminderFrame(item.Event, item.Reminder, now, late, minsLate),
		}

		var runID string
		if runner != nil {
			var runErr error
			runID, runErr = runner.StartReminderRun(acctCtx, req)
			if runErr != nil {
				errs = append(errs, runErr)
				// Compute retryAt from fresh post-failure clock reading so slow
				// dispatch timeouts do not collapse the backoff window.
				failNow := storecal.NormalizeTS(s.clock.Now())
				retryBase := failNow
				if item.Reminder.DueAt.After(retryBase) {
					retryBase = item.Reminder.DueAt
				}
				retryAt := retryBase.Add(ReminderRetryBackoff)
				maxRetryAt := item.Reminder.DueAt.Add(ReminderRetryGrace)
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(acctCtx), reminderReleaseTimeout)
				requeued, relErr := s.store.ReleaseReminder(cleanupCtx, item.Reminder.ID, retryAt, maxRetryAt)
				if relErr != nil {
					errs = append(errs, relErr)
				} else if !requeued {
					// Reminder expired terminally past retry grace: still top up
					// future recurring occurrences so the series never stalls.
					topUpRecurring(cleanupCtx, item, failNow)
				}
				cancel()
				s.logger.ErrorContext(acctCtx, LogEvent,
					slog.String("account_id", item.Reminder.AccountID),
					slog.String("bot_id", botID),
					slog.String("event_id", item.Event.ID),
					slog.String("reminder_id", item.Reminder.ID),
					slog.Bool("requeued", requeued),
					slog.String("outcome", "reminder_dispatch_failed"),
				)
				continue
			}
		}

		topUpRecurring(acctCtx, item, now)

		s.recordWakeMetric(acctCtx, wakeKind, late)
		s.publishReminderDue(acctCtx, req, wakeKind, runID)

		s.logger.InfoContext(acctCtx, LogEvent,
			slog.String("account_id", item.Reminder.AccountID),
			slog.String("bot_id", botID),
			slog.String("run_id", runID),
			slog.String("event_id", item.Event.ID),
			slog.String("reminder_id", item.Reminder.ID),
			slog.String("wake_kind", wakeKind),
			slog.Bool("late", late),
			slog.String("outcome", "reminder_fired"),
		)

		results = append(results, ReminderFireResult{
			ReminderID: item.Reminder.ID,
			EventID:    item.Event.ID,
			AccountID:  item.Reminder.AccountID,
			BotID:      botID,
			RunID:      runID,
			Late:       late,
			WakeKind:   wakeKind,
			Request:    req,
		})
	}
	return results, errors.Join(errs...)
}

func classifyWakeKind(ev storecal.Event, rem storecal.Reminder) string {
	if ev.Kind == storecal.KindReminder && ev.Wake {
		return "check_back"
	}
	if rem.DueAt.Equal(rem.OccurrenceAt) && ev.Wake {
		return "wake"
	}
	return "reminder"
}

func renderReminderFrame(ev storecal.Event, rem storecal.Reminder, firedAt time.Time, late bool, minsLate int) string {
	loc, err := loadLocationOrUTC(ev.Timezone)
	if err != nil {
		loc = time.UTC
	}
	title := sanitizeInline(ev.Title)
	if ev.Source == storecal.SourceMCP {
		title = fenceUntrusted(ev.Source, ev.Title)
	}
	frame := fmt.Sprintf(
		"[Unattended Run: %s]\n[Calendar Reminder]\nevent_kind: %s\ntitle: %s\noccurrence_local: %s\ndue_local: %s\nstarted_local: %s\ntz: %s\n",
		UnattendedModeCheckIn,
		ev.Kind,
		title,
		rem.OccurrenceAt.In(loc).Format(time.RFC3339),
		rem.DueAt.In(loc).Format(time.RFC3339),
		firedAt.In(loc).Format(time.RFC3339),
		ev.Timezone,
	)
	if late {
		frame += fmt.Sprintf("[Late Notice]\nminutes_late: %d\n", minsLate)
	}
	return frame
}

func (s *Service) recordWakeMetric(ctx context.Context, kind string, late bool) {
	if s == nil {
		return
	}
	// Cardinality budget: bounded attributes only (kind, late — zero entity IDs).
	s.wakesCounter.Add(ctx, 1,
		attribute.String("kind", kind),
		attribute.String("late", strconv.FormatBool(late)),
	)
}

// publishReminderDue emits a secret-, notes-, and attendees-free
// `calendar.reminder.due` event on ports.Bus.
func (s *Service) publishReminderDue(ctx context.Context, req ReminderWakeRequest, wakeKind, runID string) {
	if s == nil || s.bus == nil {
		return
	}
	now := s.clock.Now().UTC()
	payload := map[string]any{
		"event_id":            req.EventID,
		"reminder_id":         req.ReminderID,
		"bot_id":              req.BotID,
		"kind":                req.Kind,
		"wake_kind":           wakeKind,
		"run_mode_unattended": req.RunModeUnattended,
		"occurrence_at":       req.OccurrenceAt.UTC().Format(time.RFC3339),
		"due_at":              req.DueAt.UTC().Format(time.RFC3339),
		"fired_at":            req.FiredAt.UTC().Format(time.RFC3339),
		"late":                req.Late,
		"run_id":              runID,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	env := gen.EventEnvelope{
		Type:      TopicCalendarReminderDue,
		AccountID: req.AccountID,
		At:        now,
		BotID:     req.BotID,
		RunID:     runID,
		Data:      data,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return
	}
	_ = s.bus.Publish(ctx, TopicCalendarReminderDue, raw)
}
