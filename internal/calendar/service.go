package calendar

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	storecal "github.com/hugo-ai/hugo/internal/store/calendar"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// LogEvent is the structured slog event name for the calendar subsystem.
	LogEvent = "cap.calendar"

	// TopicCalendarEventChanged is the bus topic published on native event
	// create/update/cancel (secret-, notes-, and attendees-free).
	TopicCalendarEventChanged = "calendar.event.changed"

	// TopicCalendarReminderDue is the bus topic published when a scheduled
	// reminder fires (secret-, notes-, and attendees-free).
	TopicCalendarReminderDue = "calendar.reminder.due"

	// EnvAgendaItems overrides the maximum items rendered into turn.calendar.
	EnvAgendaItems = "HUGO_CALENDAR_AGENDA_ITEMS"

	// DefaultAgendaItems caps items injected into turn.calendar (PROMPTS.md S3).
	DefaultAgendaItems = 5

	// DefaultWindowHours is the default upcoming agenda horizon (48h).
	DefaultWindowHours = 48

	// MaxWindowHours caps getCalendarNow window_hours (336h = 14 days).
	MaxWindowHours = 336

	// ProjectedIDPrefix marks synthesized read-only timeline items.
	ProjectedIDPrefix = "proj:"

	// DefaultReminderHorizon schedules future recurring reminder rows ahead.
	DefaultReminderHorizon = 30 * 24 * time.Hour

	// MaxScheduledReminderOccurrences caps materialised reminder rows per event.
	MaxScheduledReminderOccurrences = 12
)

// Compile-time guarantee that Service satisfies collab.CalendarWindow.
var _ collab.CalendarWindow = (*Service)(nil)

// UserTimezoneLookup optionally resolves a user's preferred IANA timezone.
type UserTimezoneLookup func(ctx context.Context, userID string) string

// WakeTriggerManager optionally manages `once` routine triggers for waking
// calendar entries (defaults to Store's CreateOnceTrigger/DeleteOnceTrigger).
type WakeTriggerManager interface {
	CreateOnceTrigger(ctx context.Context, triggerID, routineID string, wakeAt time.Time) (string, error)
	DeleteOnceTrigger(ctx context.Context, triggerID string) error
}

// Config configures the Calendar domain Service.
type Config struct {
	Store          *storecal.Store
	Clock          ports.Clock
	Bus            ports.Bus
	Telemetry      *telemetry.Providers
	Meter          metric.Meter
	Logger         *slog.Logger
	AgendaItems    int
	UserTZLookup   UserTimezoneLookup
	ReminderRunner ReminderRunner
	WakeTriggers   WakeTriggerManager
}

// Service implements native calendar management, timezone resolution (`D-079`),
// RRULE expansion, projected routine/assignment views, `collab.CalendarWindow`,
// and reminder wake firing.
type Service struct {
	store          *storecal.Store
	clock          ports.Clock
	bus            ports.Bus
	logger         *slog.Logger
	wakesCounter   telemetry.Int64Counter
	agendaItems    int
	userTZLookup   UserTimezoneLookup
	runnerMu       sync.RWMutex
	reminderRunner ReminderRunner
	wakeTriggers   WakeTriggerManager
}

// New constructs a Calendar Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: calendar service requires non-nil Store", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		} else {
			logger = slog.New(slog.DiscardHandler)
		}
	}
	agendaItems := cfg.AgendaItems
	if agendaItems <= 0 {
		agendaItems = defaultAgendaItemsFromEnv()
	}

	var wakesCounter telemetry.Int64Counter
	if cfg.Telemetry != nil && cfg.Telemetry.Instruments != nil {
		wakesCounter = cfg.Telemetry.Instruments.CalendarWakes
	} else {
		meter := cfg.Meter
		if meter == nil {
			if cfg.Telemetry != nil && cfg.Telemetry.MeterProvider != nil {
				meter = cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)
			} else {
				meter = noop.NewMeterProvider().Meter("hugo.calendar")
			}
		}
		var err error
		wakesCounter, err = telemetry.NewCalendarWakes(meter)
		if err != nil {
			return nil, fmt.Errorf("calendar: create hugo.calendar.wakes counter: %w", err)
		}
	}

	wt := cfg.WakeTriggers
	if wt == nil {
		wt = cfg.Store
	}

	return &Service{
		store:          cfg.Store,
		clock:          clk,
		bus:            cfg.Bus,
		logger:         logger,
		wakesCounter:   wakesCounter,
		agendaItems:    agendaItems,
		userTZLookup:   cfg.UserTZLookup,
		reminderRunner: cfg.ReminderRunner,
		wakeTriggers:   wt,
	}, nil
}

// SetReminderRunner replaces the ReminderRunner invoked when a reminder fires.
func (s *Service) SetReminderRunner(r ReminderRunner) {
	if s == nil {
		return
	}
	s.runnerMu.Lock()
	s.reminderRunner = r
	s.runnerMu.Unlock()
}

func (s *Service) runner() ReminderRunner {
	if s == nil {
		return nil
	}
	s.runnerMu.RLock()
	r := s.reminderRunner
	s.runnerMu.RUnlock()
	return r
}

// AgendaItems returns the configured `turn.calendar` item cap.
func (s *Service) AgendaItems() int {
	if s == nil || s.agendaItems <= 0 {
		return DefaultAgendaItems
	}
	return s.agendaItems
}

// Store returns the underlying calendar store.
func (s *Service) Store() *storecal.Store {
	if s == nil {
		return nil
	}
	return s.store
}

// TimelineItem represents one native or projected item returned by the calendar
// timeline and `getCalendarNow.upcoming`.
type TimelineItem struct {
	ID                   string
	AccountID            string
	BotID                *string
	RoutineID            *string
	Kind                 string
	Projected            bool
	Title                string
	Notes                *string
	StartsAt             time.Time
	EndsAt               *time.Time
	AllDay               bool
	Timezone             string
	RRule                *string
	Wake                 bool
	RemindBeforeMinutes  []int
	Attendees            []string
	Status               string
	Source               string
	Trust                string // trusted | untrusted
	ExternalRef          *string
	LinkedConversationID *string
	LinkedAssignmentID   *string
	CreatedByKind        string
	CreatedByID          string
	Version              int64
	CreatedAt            time.Time
	UpdatedAt            time.Time
	NextOccurrenceAt     *time.Time
}

// NowQuery parameterises Service.Now (`getCalendarNow`).
type NowQuery struct {
	TZOverride  string
	BotID       string
	TaskSlug    string
	UserID      string
	WindowHours int
}

// NowSnapshot holds the full result of `getCalendarNow`.
type NowSnapshot struct {
	Clock       ResolvedClock
	WindowStart time.Time
	WindowEnd   time.Time
	Upcoming    []TimelineItem
}

// ListEventsQuery parameterises Service.ListEvents (`listCalendarEvents`).
type ListEventsQuery struct {
	From             *time.Time
	To               *time.Time
	BotID            string
	Kind             string
	IncludeProjected bool
	Cursor           string
	Limit            int
}

// ListEventsPage is one paginated slice of timeline items.
type ListEventsPage struct {
	Items      []TimelineItem
	NextCursor string
}

// CreateEventInput carries inputs for creating a native calendar entry.
type CreateEventInput struct {
	Kind                 string
	Title                string
	Notes                *string
	BotID                *string
	RoutineID            *string
	StartsAt             time.Time
	EndsAt               *time.Time
	AllDay               bool
	Timezone             *string
	RRule                *string
	Wake                 bool
	RemindBeforeMinutes  []int
	Attendees            []string
	Source               string // defaults to native; mcp only for mirror ingest
	ExternalRef          *string
	LinkedConversationID *string
	LinkedAssignmentID   *string
	CreatedByKind        string
	CreatedByID          string
}

// UpdateEventInput carries patch fields for a native calendar entry.
type UpdateEventInput struct {
	ID                  string
	ExpectedVersion     *int64
	Title               *string
	Notes               *string
	StartsAt            *time.Time
	EndsAt              *time.Time
	AllDay              *bool
	Timezone            *string
	RRule               *string
	Wake                *bool
	RemindBeforeMinutes *[]int
	Attendees           *[]string
	Status              *string
}

// CancelEventInput cancels a native calendar entry.
type CancelEventInput struct {
	ID              string
	ExpectedVersion *int64
	Reason          string
}

// ResolveClock resolves the D-079 timezone chain:
// override -> task -> bot -> user_profile -> account -> default (UTC).
func (s *Service) ResolveClock(
	ctx context.Context,
	tzOverride, botID, taskSlug, userID string,
	at time.Time,
) (ResolvedClock, error) {
	if s == nil || s.store == nil {
		return ResolvedClock{}, fmt.Errorf("%w: calendar service is nil", ports.ErrInvalidInput)
	}
	if at.IsZero() {
		at = s.clock.Now().UTC()
	}

	// 1. Explicit override (e.g. ?tz= query param) — invalid explicit value is 400/422.
	if trimmed := strings.TrimSpace(tzOverride); trimmed != "" {
		return ComputeClock(at, trimmed, TZSourceOverride)
	}

	// 2. Task timezone (task KV `timezone` key).
	if strings.TrimSpace(botID) != "" && strings.TrimSpace(taskSlug) != "" {
		if tz, err := s.store.LookupTaskTimezone(ctx, botID, taskSlug); err == nil && isValidIANA(tz) {
			return ComputeClock(at, tz, TZSourceTask)
		}
	}

	// 3. Bot timezone (`bots.timezone`).
	if strings.TrimSpace(botID) != "" {
		if tz, err := s.store.LookupBotTimezone(ctx, botID); err == nil && isValidIANA(tz) {
			return ComputeClock(at, tz, TZSourceBot)
		}
	}

	// 4. User profile timezone.
	if s.userTZLookup != nil && strings.TrimSpace(userID) != "" {
		if tz := strings.TrimSpace(s.userTZLookup(ctx, userID)); isValidIANA(tz) {
			return ComputeClock(at, tz, TZSourceUserProfile)
		}
	}

	// 5. Account timezone (`account` KV `org.timezone` / `timezone`).
	if tz, err := s.store.LookupAccountTimezone(ctx); err == nil && isValidIANA(tz) {
		return ComputeClock(at, tz, TZSourceAccount)
	}

	// 6. Default UTC.
	return ComputeClock(at, "UTC", TZSourceDefault)
}

// Clock implements collab.CalendarWindow.Clock.
func (s *Service) Clock(ctx context.Context, botID, taskSlug, userID string, at time.Time) (collab.LocalClock, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return collab.LocalClock{}, err
	}
	resolved, err := s.ResolveClock(ctx, "", botID, taskSlug, userID, at)
	if err != nil {
		return collab.LocalClock{}, err
	}
	return resolved.ToCollab(), nil
}

// Upcoming implements collab.CalendarWindow.Upcoming, returning up to limit
// (default HUGO_CALENDAR_AGENDA_ITEMS = 5) upcoming native and projected items
// within [from, from+horizon), sorted chronologically.
func (s *Service) Upcoming(
	ctx context.Context,
	botID string,
	from time.Time,
	horizon time.Duration,
	limit int,
) ([]collab.CalendarItem, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	if from.IsZero() {
		from = s.clock.Now().UTC()
	}
	if horizon <= 0 {
		horizon = DefaultWindowHours * time.Hour
	}
	if limit <= 0 {
		limit = s.AgendaItems()
	}
	to := from.UTC().Add(horizon)
	items, err := s.buildTimeline(ctx, from.UTC(), to, botID, "", true, limit)
	if err != nil {
		return nil, err
	}
	out := make([]collab.CalendarItem, 0, len(items))
	for _, it := range items {
		out = append(out, collab.CalendarItem{
			ID:        it.ID,
			Kind:      it.Kind,
			Title:     it.Title,
			StartsAt:  it.StartsAt.UTC(),
			EndsAt:    it.EndsAt,
			Source:    it.Source,
			Untrusted: it.Trust == "untrusted" || it.Source == storecal.SourceMCP,
		})
	}
	return out, nil
}

// Now implements `getCalendarNow`.
func (s *Service) Now(ctx context.Context, q NowQuery) (NowSnapshot, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return NowSnapshot{}, err
	}
	if botID := strings.TrimSpace(q.BotID); botID != "" {
		exists, err := s.store.BotExists(ctx, botID)
		if err != nil {
			return NowSnapshot{}, err
		}
		if !exists {
			return NowSnapshot{}, ports.ErrNotFound
		}
	}
	hours := q.WindowHours
	if hours == 0 {
		hours = DefaultWindowHours
	}
	if hours < 1 || hours > MaxWindowHours {
		return NowSnapshot{}, fmt.Errorf("%w: window_hours must be between 1 and %d", ports.ErrInvalidInput, MaxWindowHours)
	}
	now := s.clock.Now().UTC()
	resolved, err := s.ResolveClock(ctx, q.TZOverride, q.BotID, q.TaskSlug, q.UserID, now)
	if err != nil {
		return NowSnapshot{}, err
	}
	windowEnd := now.Add(time.Duration(hours) * time.Hour)
	upcoming, err := s.buildTimeline(ctx, now, windowEnd, q.BotID, "", true, s.AgendaItems())
	if err != nil {
		return NowSnapshot{}, err
	}
	return NowSnapshot{
		Clock:       resolved,
		WindowStart: now,
		WindowEnd:   windowEnd,
		Upcoming:    upcoming,
	}, nil
}

// ListEvents implements `listCalendarEvents`.
func (s *Service) ListEvents(ctx context.Context, q ListEventsQuery) (ListEventsPage, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ListEventsPage{}, err
	}
	if botID := strings.TrimSpace(q.BotID); botID != "" {
		exists, err := s.store.BotExists(ctx, botID)
		if err != nil {
			return ListEventsPage{}, err
		}
		if !exists {
			return ListEventsPage{}, ports.ErrNotFound
		}
	}
	if kind := strings.TrimSpace(q.Kind); kind != "" && !storecal.IsValidKind(kind) {
		return ListEventsPage{}, fmt.Errorf("%w: invalid calendar kind %q", ports.ErrInvalidInput, kind)
	}

	now := s.clock.Now().UTC()
	from := now
	if q.From != nil {
		from = q.From.UTC()
	}
	to := from.Add(7 * 24 * time.Hour)
	if q.To != nil {
		to = q.To.UTC()
	}
	if !to.After(from) {
		return ListEventsPage{}, fmt.Errorf("%w: to must be strictly after from", ports.ErrInvalidInput)
	}

	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	offset, err := decodeCursor(q.Cursor)
	if err != nil {
		return ListEventsPage{}, err
	}

	all, err := s.buildTimeline(ctx, from, to, q.BotID, q.Kind, q.IncludeProjected, offset+limit+1)
	if err != nil {
		return ListEventsPage{}, err
	}
	if offset >= len(all) {
		return ListEventsPage{Items: []TimelineItem{}}, nil
	}
	end := offset + limit
	var nextCursor string
	if end < len(all) {
		nextCursor = encodeCursor(end)
	} else {
		end = len(all)
	}
	return ListEventsPage{
		Items:      all[offset:end],
		NextCursor: nextCursor,
	}, nil
}

// GetEvent implements `getCalendarEvent`.
func (s *Service) GetEvent(ctx context.Context, eventID string) (TimelineItem, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return TimelineItem{}, err
	}
	trimmed := strings.TrimSpace(eventID)
	if trimmed == "" {
		return TimelineItem{}, fmt.Errorf("%w: event_id is required", ports.ErrInvalidInput)
	}
	if strings.HasPrefix(trimmed, ProjectedIDPrefix) {
		return TimelineItem{}, ports.ErrNotFound
	}
	ev, err := s.store.GetEvent(ctx, trimmed)
	if err != nil {
		return TimelineItem{}, err
	}
	return s.eventToTimelineItem(ev, ev.StartsAt), nil
}

// CreateEvent implements `createCalendarEvent`.
func (s *Service) CreateEvent(ctx context.Context, in CreateEventInput) (TimelineItem, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return TimelineItem{}, err
	}
	kind := strings.TrimSpace(in.Kind)
	if !storecal.IsNativeKind(kind) {
		return TimelineItem{}, fmt.Errorf("%w: kind %q must be one of event, milestone, deadline, reminder, block", ports.ErrInvalidInput, kind)
	}
	title := strings.TrimSpace(in.Title)
	if title == "" || len(title) > 200 {
		return TimelineItem{}, fmt.Errorf("%w: title must be between 1 and 200 characters", ports.ErrInvalidInput)
	}
	if in.StartsAt.IsZero() {
		return TimelineItem{}, fmt.Errorf("%w: starts_at is required", ports.ErrInvalidInput)
	}
	startsAt := storecal.NormalizeTS(in.StartsAt)
	var endsAt *time.Time
	if in.EndsAt != nil {
		e := storecal.NormalizeTS(*in.EndsAt)
		endsAt = &e
	}
	if endsAt != nil && endsAt.Before(startsAt) {
		return TimelineItem{}, fmt.Errorf("%w: ends_at must not precede starts_at", ports.ErrInvalidInput)
	}
	if in.BotID != nil && strings.TrimSpace(*in.BotID) != "" {
		exists, err := s.store.BotExists(ctx, *in.BotID)
		if err != nil {
			return TimelineItem{}, err
		}
		if !exists {
			return TimelineItem{}, ports.ErrNotFound
		}
	}

	tz := ""
	if in.Timezone != nil && strings.TrimSpace(*in.Timezone) != "" {
		tz = strings.TrimSpace(*in.Timezone)
		if _, err := loadLocationOrUTC(tz); err != nil {
			return TimelineItem{}, err
		}
	} else {
		botID := ""
		if in.BotID != nil {
			botID = *in.BotID
		}
		resolved, err := s.ResolveClock(ctx, "", botID, "", "", storecal.NormalizeTS(s.clock.Now()))
		if err != nil {
			return TimelineItem{}, err
		}
		tz = resolved.Timezone
	}

	if in.RRule != nil && strings.TrimSpace(*in.RRule) != "" {
		if _, err := ParseRRule(*in.RRule); err != nil {
			return TimelineItem{}, err
		}
	}
	for _, m := range in.RemindBeforeMinutes {
		if m < 0 || m > 40320 {
			return TimelineItem{}, fmt.Errorf("%w: remind_before_minutes value %d out of range [0, 40320]", ports.ErrInvalidInput, m)
		}
	}

	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = storecal.SourceNative
	}
	if !storecal.IsValidSource(source) {
		return TimelineItem{}, fmt.Errorf("%w: invalid source %q", ports.ErrInvalidInput, source)
	}
	actorKind := strings.TrimSpace(in.CreatedByKind)
	if actorKind == "" {
		actorKind = storecal.ActorUser
	}
	actorID := strings.TrimSpace(in.CreatedByID)
	if actorID == "" {
		actorID = "system"
	}

	now := storecal.NormalizeTS(s.clock.Now())
	id := newULID(now)

	var wakeTriggerID *string
	if in.Wake && in.RoutineID != nil && strings.TrimSpace(*in.RoutineID) != "" && s.wakeTriggers != nil {
		tid := newULID(now)
		createdTID, tErr := s.wakeTriggers.CreateOnceTrigger(ctx, tid, *in.RoutineID, startsAt)
		if tErr != nil {
			return TimelineItem{}, tErr
		}
		if createdTID != "" {
			wakeTriggerID = &createdTID
		}
	}

	created, err := s.store.CreateEvent(ctx, storecal.Event{
		ID:                   id,
		AccountID:            accountID,
		BotID:                in.BotID,
		RoutineID:            in.RoutineID,
		Kind:                 kind,
		Title:                title,
		Notes:                in.Notes,
		StartsAt:             startsAt,
		EndsAt:               endsAt,
		AllDay:               in.AllDay,
		Timezone:             tz,
		RRule:                in.RRule,
		Wake:                 in.Wake,
		WakeTriggerID:        wakeTriggerID,
		RemindBeforeMinutes:  dedupeInts(in.RemindBeforeMinutes),
		Attendees:            in.Attendees,
		Status:               storecal.StatusScheduled,
		Source:               source,
		ExternalRef:          in.ExternalRef,
		LinkedConversationID: in.LinkedConversationID,
		LinkedAssignmentID:   in.LinkedAssignmentID,
		CreatedByKind:        actorKind,
		CreatedByID:          actorID,
		Version:              1,
		CreatedAt:            now,
		UpdatedAt:            now,
	})
	if err != nil {
		if wakeTriggerID != nil && *wakeTriggerID != "" && s.wakeTriggers != nil {
			_ = s.wakeTriggers.DeleteOnceTrigger(ctx, *wakeTriggerID)
		}
		return TimelineItem{}, err
	}

	if err := s.syncRemindersForEvent(ctx, created); err != nil {
		return TimelineItem{}, err
	}

	s.publishEventChanged(ctx, accountID, "created", created)
	return s.eventToTimelineItem(created, created.StartsAt), nil
}

// UpdateEvent implements `updateCalendarEvent`.
func (s *Service) UpdateEvent(ctx context.Context, in UpdateEventInput) (TimelineItem, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return TimelineItem{}, err
	}
	trimmed := strings.TrimSpace(in.ID)
	if trimmed == "" {
		return TimelineItem{}, fmt.Errorf("%w: event_id is required", ports.ErrInvalidInput)
	}
	if strings.HasPrefix(trimmed, ProjectedIDPrefix) {
		return TimelineItem{}, &storecal.ReadOnlyError{Source: "projected"}
	}

	if in.Timezone != nil && strings.TrimSpace(*in.Timezone) != "" {
		if _, err := loadLocationOrUTC(*in.Timezone); err != nil {
			return TimelineItem{}, err
		}
	}
	if in.RRule != nil && strings.TrimSpace(*in.RRule) != "" {
		if _, err := ParseRRule(*in.RRule); err != nil {
			return TimelineItem{}, err
		}
	}
	if in.RemindBeforeMinutes != nil {
		for _, m := range *in.RemindBeforeMinutes {
			if m < 0 || m > 40320 {
				return TimelineItem{}, fmt.Errorf("%w: remind_before_minutes value %d out of range [0, 40320]", ports.ErrInvalidInput, m)
			}
		}
	}
	if in.Status != nil && !storecal.IsValidStatus(strings.TrimSpace(*in.Status)) {
		return TimelineItem{}, fmt.Errorf("%w: invalid status %q", ports.ErrInvalidInput, *in.Status)
	}

	cur, err := s.store.GetEvent(ctx, trimmed)
	if err != nil {
		return TimelineItem{}, err
	}
	if cur.Source == storecal.SourceMCP {
		return TimelineItem{}, &storecal.ReadOnlyError{Source: cur.Source}
	}
	if in.ExpectedVersion != nil && cur.Version != *in.ExpectedVersion {
		return TimelineItem{}, &storecal.ConflictError{
			ExpectedVersion: *in.ExpectedVersion,
			CurrentVersion:  cur.Version,
		}
	}

	next, err := applyEventPatch(cur, in)
	if err != nil {
		return TimelineItem{}, err
	}

	needs := next.Status == storecal.StatusScheduled &&
		next.Wake &&
		next.RoutineID != nil &&
		strings.TrimSpace(*next.RoutineID) != "" &&
		s.wakeTriggers != nil
	recreate := needs && (cur.WakeTriggerID == nil ||
		strings.TrimSpace(*cur.WakeTriggerID) == "" ||
		!next.StartsAt.Equal(cur.StartsAt) ||
		cur.Status != storecal.StatusScheduled ||
		!cur.Wake)

	var newTID *string
	if recreate {
		now := storecal.NormalizeTS(s.clock.Now())
		tid := newULID(now)
		createdTID, tErr := s.wakeTriggers.CreateOnceTrigger(ctx, tid, *next.RoutineID, next.StartsAt)
		if tErr != nil {
			return TimelineItem{}, tErr
		}
		if createdTID != "" {
			newTID = &createdTID
		}
	}

	updated, err := s.store.UpdateEvent(ctx, trimmed, in.ExpectedVersion, func(ev *storecal.Event) error {
		if ev.Version != cur.Version {
			return &storecal.ConflictError{
				ExpectedVersion: cur.Version,
				CurrentVersion:  ev.Version,
			}
		}
		patched, patchErr := applyEventPatch(*ev, in)
		if patchErr != nil {
			return patchErr
		}
		*ev = patched
		if !needs {
			ev.WakeTriggerID = nil
		} else if recreate {
			ev.WakeTriggerID = newTID
		}
		return nil
	})
	if err != nil {
		if newTID != nil && *newTID != "" && s.wakeTriggers != nil {
			_ = s.wakeTriggers.DeleteOnceTrigger(ctx, *newTID)
		}
		return TimelineItem{}, err
	}

	if cur.WakeTriggerID != nil && strings.TrimSpace(*cur.WakeTriggerID) != "" && s.wakeTriggers != nil {
		if !needs || recreate {
			_ = s.wakeTriggers.DeleteOnceTrigger(ctx, *cur.WakeTriggerID)
		}
	}
	if updated.Status == storecal.StatusScheduled {
		if err := s.syncRemindersForEvent(ctx, updated); err != nil {
			return TimelineItem{}, err
		}
	} else {
		_ = s.store.SyncEventReminders(ctx, updated.ID, nil)
	}

	s.publishEventChanged(ctx, accountID, "updated", updated)
	return s.eventToTimelineItem(updated, updated.StartsAt), nil
}

func applyEventPatch(cur storecal.Event, in UpdateEventInput) (storecal.Event, error) {
	ev := cur
	ev.StartsAt = storecal.NormalizeTS(ev.StartsAt)
	if ev.EndsAt != nil {
		e := storecal.NormalizeTS(*ev.EndsAt)
		ev.EndsAt = &e
	}
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" || len(t) > 200 {
			return storecal.Event{}, fmt.Errorf("%w: title must be between 1 and 200 characters", ports.ErrInvalidInput)
		}
		ev.Title = t
	}
	if in.Notes != nil {
		ev.Notes = in.Notes
	}
	if in.StartsAt != nil {
		ev.StartsAt = storecal.NormalizeTS(*in.StartsAt)
	}
	if in.EndsAt != nil {
		u := storecal.NormalizeTS(*in.EndsAt)
		ev.EndsAt = &u
	}
	if ev.EndsAt != nil && ev.EndsAt.Before(ev.StartsAt) {
		return storecal.Event{}, fmt.Errorf("%w: ends_at must not precede starts_at", ports.ErrInvalidInput)
	}
	if in.AllDay != nil {
		ev.AllDay = *in.AllDay
	}
	if in.Timezone != nil && strings.TrimSpace(*in.Timezone) != "" {
		ev.Timezone = strings.TrimSpace(*in.Timezone)
	}
	if in.RRule != nil {
		r := strings.TrimSpace(*in.RRule)
		if r == "" {
			ev.RRule = nil
		} else {
			ev.RRule = &r
		}
	}
	if in.Wake != nil {
		ev.Wake = *in.Wake
	}
	if in.RemindBeforeMinutes != nil {
		ev.RemindBeforeMinutes = dedupeInts(*in.RemindBeforeMinutes)
	}
	if in.Attendees != nil {
		ev.Attendees = *in.Attendees
	}
	if in.Status != nil {
		ev.Status = strings.TrimSpace(*in.Status)
	}
	return ev, nil
}

// CancelEvent implements `cancelCalendarEvent`.
func (s *Service) CancelEvent(ctx context.Context, in CancelEventInput) (TimelineItem, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return TimelineItem{}, err
	}
	trimmed := strings.TrimSpace(in.ID)
	if trimmed == "" {
		return TimelineItem{}, fmt.Errorf("%w: event_id is required", ports.ErrInvalidInput)
	}
	if strings.HasPrefix(trimmed, ProjectedIDPrefix) {
		return TimelineItem{}, &storecal.ReadOnlyError{Source: "projected"}
	}

	var prevWakeTriggerID *string
	if prev, gErr := s.store.GetEvent(ctx, trimmed); gErr == nil {
		prevWakeTriggerID = prev.WakeTriggerID
	}

	cancelled, err := s.store.CancelEvent(ctx, trimmed, in.ExpectedVersion)
	if err != nil {
		return TimelineItem{}, err
	}
	if prevWakeTriggerID != nil && strings.TrimSpace(*prevWakeTriggerID) != "" && s.wakeTriggers != nil {
		_ = s.wakeTriggers.DeleteOnceTrigger(ctx, *prevWakeTriggerID)
	}

	s.publishEventChanged(ctx, accountID, "cancelled", cancelled)
	return s.eventToTimelineItem(cancelled, cancelled.StartsAt), nil
}

// buildReminders computes the pending `calendar_reminders` rows for upcoming
// occurrences of ev starting from max(now, ev.StartsAt) across
// DefaultReminderHorizon.
func (s *Service) buildReminders(ev storecal.Event, now time.Time) ([]storecal.Reminder, error) {
	if ev.Status != storecal.StatusScheduled {
		return nil, nil
	}
	offsets := append([]int(nil), ev.RemindBeforeMinutes...)
	if ev.Wake && !containsInt(offsets, 0) && ev.WakeTriggerID == nil {
		// Materialise a 0-minute wake reminder row when wake=true without a
		// linked routine once trigger so the scheduler wakes the bot on time.
		offsets = append(offsets, 0)
	}
	if len(offsets) == 0 {
		return nil, nil
	}

	nowNorm := storecal.NormalizeTS(now)
	startsAt := storecal.NormalizeTS(ev.StartsAt)

	var occs []time.Time
	if ev.RRule != nil && strings.TrimSpace(*ev.RRule) != "" {
		from := nowNorm
		if startsAt.After(from) {
			from = startsAt
		}
		expanded, err := ExpandRRule(startsAt, ev.Timezone, *ev.RRule, from, from.Add(DefaultReminderHorizon), MaxScheduledReminderOccurrences)
		if err != nil {
			return nil, err
		}
		occs = expanded
	} else {
		occs = []time.Time{startsAt}
	}

	reminders := make([]storecal.Reminder, 0, len(occs)*len(offsets))
	for _, occ := range occs {
		occNorm := storecal.NormalizeTS(occ)
		for _, mins := range offsets {
			due := storecal.NormalizeTS(occNorm.Add(-time.Duration(mins) * time.Minute))
			reminders = append(reminders, storecal.Reminder{
				ID:           newULID(nowNorm),
				AccountID:    ev.AccountID,
				EventID:      ev.ID,
				OccurrenceAt: occNorm,
				DueAt:        due,
				Status:       storecal.ReminderPending,
			})
		}
	}
	return reminders, nil
}

// syncRemindersForEvent materializes pending `calendar_reminders` rows for
// upcoming occurrences of ev.
func (s *Service) syncRemindersForEvent(ctx context.Context, ev storecal.Event) error {
	reminders, err := s.buildReminders(ev, s.clock.Now())
	if err != nil {
		return err
	}
	return s.store.SyncEventReminders(ctx, ev.ID, reminders)
}

func (s *Service) buildTimeline(
	ctx context.Context,
	from, to time.Time,
	botID, kindFilter string,
	includeProjected bool,
	capItems int,
) ([]TimelineItem, error) {
	items := make([]TimelineItem, 0)

	// 1. Native (and mirrored mcp) events.
	if kindFilter == "" || storecal.IsNativeKind(kindFilter) {
		nativeEvents, err := s.store.ListEvents(ctx, storecal.ListFilter{
			BotID:       botID,
			Kind:        kindFilter,
			WindowStart: &from,
			WindowEnd:   &to,
		})
		if err != nil {
			return nil, err
		}
		for _, ev := range nativeEvents {
			ruleStr := ""
			if ev.RRule != nil {
				ruleStr = *ev.RRule
			}
			occs, err := ExpandRRule(ev.StartsAt, ev.Timezone, ruleStr, from, to, 200)
			if err != nil {
				s.logger.WarnContext(ctx, LogEvent,
					slog.String("account_id", ev.AccountID),
					slog.String("event_id", ev.ID),
					slog.String("outcome", "rrule_expand_skipped"),
				)
				continue
			}
			var duration time.Duration
			if ev.EndsAt != nil {
				duration = ev.EndsAt.Sub(ev.StartsAt)
			}
			for _, occ := range occs {
				item := s.eventToTimelineItem(ev, occ)
				if ev.EndsAt != nil {
					end := occ.Add(duration).UTC()
					item.EndsAt = &end
				}
				items = append(items, item)
			}
		}
	}

	// 2. Projected routine fires, check-backs, and assignment deadlines.
	if includeProjected {
		if kindFilter == "" || kindFilter == storecal.KindRoutineFire || kindFilter == storecal.KindCheckBack {
			projRoutines, err := s.store.ListProjectedRoutines(ctx, botID)
			if err != nil {
				return nil, err
			}
			for _, pr := range projRoutines {
				projItems := expandProjectedRoutine(pr, from, to)
				for _, pi := range projItems {
					if kindFilter != "" && pi.Kind != kindFilter {
						continue
					}
					items = append(items, pi)
				}
			}
		}
		if kindFilter == "" || kindFilter == storecal.KindAssignmentDeadline {
			projAssigns, err := s.store.ListProjectedAssignments(ctx, botID)
			if err != nil {
				return nil, err
			}
			for _, pa := range projAssigns {
				if pa.Deadline.Before(from) || !pa.Deadline.Before(to) {
					continue
				}
				var botPtr *string
				if pa.BotID != "" {
					b := pa.BotID
					botPtr = &b
				}
				dl := pa.Deadline.UTC()
				assignID := pa.ID
				title := strings.TrimSpace(pa.Brief)
				if title == "" {
					title = "Assignment deadline"
				}
				if len(title) > 160 {
					title = title[:160]
				}
				items = append(items, TimelineItem{
					ID:                 ProjectedIDPrefix + storecal.KindAssignmentDeadline + ":" + pa.ID,
					AccountID:          pa.AccountID,
					BotID:              botPtr,
					Kind:               storecal.KindAssignmentDeadline,
					Projected:          true,
					Title:              title,
					StartsAt:           dl,
					Timezone:           "UTC",
					Status:             storecal.StatusScheduled,
					Source:             storecal.SourceAssignment,
					Trust:              "trusted",
					LinkedAssignmentID: &assignID,
					Version:            1,
					NextOccurrenceAt:   &dl,
				})
			}
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if !items[i].StartsAt.Equal(items[j].StartsAt) {
			return items[i].StartsAt.Before(items[j].StartsAt)
		}
		return items[i].ID < items[j].ID
	})

	if capItems > 0 && len(items) > capItems {
		items = items[:capItems]
	}
	return items, nil
}

func expandProjectedRoutine(pr storecal.ProjectedRoutine, from, to time.Time) []TimelineItem {
	botID := pr.BotID
	routineID := pr.RoutineID
	var out []TimelineItem

	switch pr.TriggerKind {
	case "schedule":
		sched, err := cloud.ParseScheduleSpec(pr.TriggerSpec)
		if err != nil {
			return nil
		}
		tz := extractSpecTZ(pr.TriggerSpec)
		cursor := from.UTC().Add(-time.Minute)
		for range 50 {
			next, ok := sched.Next(cursor)
			if !ok || !next.Before(to.UTC()) {
				break
			}
			if !next.Before(from.UTC()) {
				occ := next.UTC()
				out = append(out, TimelineItem{
					ID:               ProjectedIDPrefix + storecal.KindRoutineFire + ":" + pr.RoutineID,
					AccountID:        pr.AccountID,
					BotID:            &botID,
					RoutineID:        &routineID,
					Kind:             storecal.KindRoutineFire,
					Projected:        true,
					Title:            pr.Name,
					StartsAt:         occ,
					Timezone:         tz,
					Wake:             true,
					Status:           storecal.StatusScheduled,
					Source:           storecal.SourceRoutine,
					Trust:            "trusted",
					Version:          pr.Version,
					CreatedAt:        pr.CreatedAt,
					UpdatedAt:        pr.UpdatedAt,
					NextOccurrenceAt: &occ,
				})
			}
			cursor = next
		}
	case "once":
		at, err := cloud.ParseOnceSpec(pr.TriggerSpec)
		if err != nil {
			return nil
		}
		occ := at.UTC()
		if !occ.Before(from.UTC()) && occ.Before(to.UTC()) {
			out = append(out, TimelineItem{
				ID:               ProjectedIDPrefix + storecal.KindCheckBack + ":" + pr.TriggerID,
				AccountID:        pr.AccountID,
				BotID:            &botID,
				RoutineID:        &routineID,
				Kind:             storecal.KindCheckBack,
				Projected:        true,
				Title:            pr.Name,
				StartsAt:         occ,
				Timezone:         extractSpecTZ(pr.TriggerSpec),
				Wake:             true,
				Status:           storecal.StatusScheduled,
				Source:           storecal.SourceRoutine,
				Trust:            "trusted",
				Version:          pr.Version,
				CreatedAt:        pr.CreatedAt,
				UpdatedAt:        pr.UpdatedAt,
				NextOccurrenceAt: &occ,
			})
		}
	}
	return out
}

func extractSpecTZ(spec json.RawMessage) string {
	var m map[string]any
	if err := json.Unmarshal(spec, &m); err == nil {
		if tz, ok := m["tz"].(string); ok && strings.TrimSpace(tz) != "" {
			return strings.TrimSpace(tz)
		}
		if tz, ok := m["timezone"].(string); ok && strings.TrimSpace(tz) != "" {
			return strings.TrimSpace(tz)
		}
	}
	return "UTC"
}

func (s *Service) eventToTimelineItem(ev storecal.Event, occStart time.Time) TimelineItem {
	trust := "trusted"
	if ev.Source == storecal.SourceMCP {
		trust = "untrusted"
	}
	now := s.clock.Now().UTC()
	ruleStr := ""
	if ev.RRule != nil {
		ruleStr = *ev.RRule
	}
	var nextOcc *time.Time
	if ev.Status == storecal.StatusScheduled {
		if occ, err := NextOccurrence(ev.StartsAt, ev.Timezone, ruleStr, now); err == nil && occ != nil {
			nextOcc = occ
		} else {
			t := occStart.UTC()
			nextOcc = &t
		}
	}
	return TimelineItem{
		ID:                   ev.ID,
		AccountID:            ev.AccountID,
		BotID:                ev.BotID,
		RoutineID:            ev.RoutineID,
		Kind:                 ev.Kind,
		Projected:            false,
		Title:                ev.Title,
		Notes:                ev.Notes,
		StartsAt:             occStart.UTC(),
		EndsAt:               ev.EndsAt,
		AllDay:               ev.AllDay,
		Timezone:             ev.Timezone,
		RRule:                ev.RRule,
		Wake:                 ev.Wake,
		RemindBeforeMinutes:  ev.RemindBeforeMinutes,
		Attendees:            ev.Attendees,
		Status:               ev.Status,
		Source:               ev.Source,
		Trust:                trust,
		ExternalRef:          ev.ExternalRef,
		LinkedConversationID: ev.LinkedConversationID,
		LinkedAssignmentID:   ev.LinkedAssignmentID,
		CreatedByKind:        ev.CreatedByKind,
		CreatedByID:          ev.CreatedByID,
		Version:              ev.Version,
		CreatedAt:            ev.CreatedAt.UTC(),
		UpdatedAt:            ev.UpdatedAt.UTC(),
		NextOccurrenceAt:     nextOcc,
	}
}

// publishEventChanged emits a secret-, notes-, and attendees-free
// `calendar.event.changed` envelope on ports.Bus.
func (s *Service) publishEventChanged(ctx context.Context, accountID, op string, ev storecal.Event) {
	if s == nil || s.bus == nil {
		return
	}
	now := s.clock.Now().UTC()
	botID := ""
	if ev.BotID != nil {
		botID = *ev.BotID
	}
	payload := map[string]any{
		"op":        op,
		"event_id":  ev.ID,
		"bot_id":    botID,
		"kind":      ev.Kind,
		"status":    ev.Status,
		"starts_at": ev.StartsAt.UTC().Format(time.RFC3339),
		"timezone":  ev.Timezone,
		"version":   ev.Version,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	env := gen.EventEnvelope{
		Type:      TopicCalendarEventChanged,
		AccountID: accountID,
		At:        now,
		BotID:     botID,
		Data:      data,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return
	}
	_ = s.bus.Publish(ctx, TopicCalendarEventChanged, raw)
}

func isValidIANA(tz string) bool {
	trimmed := strings.TrimSpace(tz)
	if trimmed == "" {
		return false
	}
	_, err := time.LoadLocation(trimmed)
	return err == nil
}

func defaultAgendaItemsFromEnv() int {
	if raw := strings.TrimSpace(os.Getenv(EnvAgendaItems)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 50 {
			return n
		}
	}
	return DefaultAgendaItems
}

func dedupeInts(in []int) []int {
	if len(in) == 0 {
		return []int{}
	}
	seen := make(map[int]bool, len(in))
	out := make([]int, 0, len(in))
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}

func containsInt(xs []int, target int) bool {
	for _, x := range xs {
		if x == target {
			return true
		}
	}
	return false
}

func encodeCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodeCursor(cur string) (int, error) {
	trimmed := strings.TrimSpace(cur)
	if trimmed == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: invalid cursor offset", ports.ErrInvalidInput)
	}
	return n, nil
}

// IsConflictError reports whether err is a version conflict or read-only conflict.
func IsConflictError(err error) bool {
	var ce *storecal.ConflictError
	var re *storecal.ReadOnlyError
	return errors.As(err, &ce) || errors.As(err, &re) || errors.Is(err, ports.ErrConflict)
}

const crockfordBase32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func newULID(t time.Time) string {
	var b [16]byte
	ms := uint64(t.UTC().UnixMilli())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	_, _ = rand.Read(b[6:])

	var out [26]byte
	// Timestamp: 48 bits -> 10 Crockford base32 chars
	out[0] = crockfordBase32[(b[0]&224)>>5]
	out[1] = crockfordBase32[b[0]&31]
	out[2] = crockfordBase32[(b[1]&248)>>3]
	out[3] = crockfordBase32[((b[1]&7)<<2)|((b[2]&192)>>6)]
	out[4] = crockfordBase32[(b[2]&62)>>1]
	out[5] = crockfordBase32[((b[2]&1)<<4)|((b[3]&240)>>4)]
	out[6] = crockfordBase32[((b[3]&15)<<1)|((b[4]&128)>>7)]
	out[7] = crockfordBase32[(b[4]&124)>>2]
	out[8] = crockfordBase32[((b[4]&3)<<3)|((b[5]&224)>>5)]
	out[9] = crockfordBase32[b[5]&31]
	// Randomness: 80 bits -> 16 Crockford base32 chars
	out[10] = crockfordBase32[(b[6]&248)>>3]
	out[11] = crockfordBase32[((b[6]&7)<<2)|((b[7]&192)>>6)]
	out[12] = crockfordBase32[(b[7]&62)>>1]
	out[13] = crockfordBase32[((b[7]&1)<<4)|((b[8]&240)>>4)]
	out[14] = crockfordBase32[((b[8]&15)<<1)|((b[9]&128)>>7)]
	out[15] = crockfordBase32[(b[9]&124)>>2]
	out[16] = crockfordBase32[((b[9]&3)<<3)|((b[10]&224)>>5)]
	out[17] = crockfordBase32[b[10]&31]
	out[18] = crockfordBase32[(b[11]&248)>>3]
	out[19] = crockfordBase32[((b[11]&7)<<2)|((b[12]&192)>>6)]
	out[20] = crockfordBase32[(b[12]&62)>>1]
	out[21] = crockfordBase32[((b[12]&1)<<4)|((b[13]&240)>>4)]
	out[22] = crockfordBase32[((b[13]&15)<<1)|((b[14]&128)>>7)]
	out[23] = crockfordBase32[(b[14]&124)>>2]
	out[24] = crockfordBase32[((b[14]&3)<<3)|((b[15]&224)>>5)]
	out[25] = crockfordBase32[b[15]&31]
	return string(out[:])
}
