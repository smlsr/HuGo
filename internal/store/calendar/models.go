// Package calendar provides the GORM persistence layer for native calendar
// entries (`calendar_events`), scheduled reminders (`calendar_reminders`),
// timezone chain lookups, and read-only projections of routine fires,
// check-backs, and assignment deadlines (CR-018 / CAP-MEM-KV-CALENDAR-02,
// D-079).
package calendar

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// NormalizeTS normalizes timestamps to UTC with microsecond precision so
// Postgres TIMESTAMPTZ and SQLite DATETIME round-trips match identically.
func NormalizeTS(t time.Time) time.Time {
	return normalizeTS(t)
}

func normalizeTS(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

// Dialect selects the SQL backend used by Store.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// Native entry kinds stored in `calendar_events`.
const (
	KindEvent     = "event"
	KindMilestone = "milestone"
	KindDeadline  = "deadline"
	KindReminder  = "reminder"
	KindBlock     = "block"

	// Projected (read-only) kinds synthesized on read.
	KindRoutineFire        = "routine_fire"
	KindCheckBack          = "check_back"
	KindAssignmentDeadline = "assignment_deadline"
)

// Entry statuses stored in `calendar_events`.
const (
	StatusScheduled = "scheduled"
	StatusDone      = "done"
	StatusCancelled = "cancelled"
)

// Entry sources stored in `calendar_events` (plus projected sources).
const (
	SourceNative     = "native"
	SourceMCP        = "mcp"
	SourceRoutine    = "routine"
	SourceAssignment = "assignment"
)

// Reminder statuses stored in `calendar_reminders`.
const (
	ReminderPending   = "pending"
	ReminderFired     = "fired"
	ReminderCancelled = "cancelled"
)

// Actor kinds for `created_by_kind`.
const (
	ActorUser   = "user"
	ActorBot    = "bot"
	ActorSystem = "system"
)

// ConflictError indicates an optimistic-concurrency mismatch on expected_version.
type ConflictError struct {
	ExpectedVersion int64
	CurrentVersion  int64
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("calendar: version conflict (expected %d, current %d)", e.ExpectedVersion, e.CurrentVersion)
}

// Unwrap lets callers match ConflictError against ports.ErrConflict.
func (e *ConflictError) Unwrap() error { return ports.ErrConflict }

// ReadOnlyError indicates an attempt to mutate or cancel a projected or mirrored
// (`mcp`) calendar item.
type ReadOnlyError struct {
	Source string
}

func (e *ReadOnlyError) Error() string {
	return fmt.Sprintf("calendar: item from source %q is read-only", e.Source)
}

// Unwrap lets callers match ReadOnlyError against ports.ErrConflict.
func (e *ReadOnlyError) Unwrap() error { return ports.ErrConflict }

// IsNativeKind reports whether k is one of the five mutable native entry kinds.
func IsNativeKind(k string) bool {
	switch k {
	case KindEvent, KindMilestone, KindDeadline, KindReminder, KindBlock:
		return true
	default:
		return false
	}
}

// IsValidKind reports whether k is any valid native or projected kind.
func IsValidKind(k string) bool {
	if IsNativeKind(k) {
		return true
	}
	switch k {
	case KindRoutineFire, KindCheckBack, KindAssignmentDeadline:
		return true
	default:
		return false
	}
}

// IsValidStatus reports whether s is a valid `calendar_events.status` value.
func IsValidStatus(s string) bool {
	switch s {
	case StatusScheduled, StatusDone, StatusCancelled:
		return true
	default:
		return false
	}
}

// IsValidSource reports whether src is a valid `calendar_events.source` value.
func IsValidSource(src string) bool {
	return src == SourceNative || src == SourceMCP
}

// IsValidActorKind reports whether k is a valid `created_by_kind`.
func IsValidActorKind(k string) bool {
	return k == ActorUser || k == ActorBot || k == ActorSystem
}

// Event is the domain representation of one row in `calendar_events`.
type Event struct {
	ID                   string
	AccountID            string
	BotID                *string
	RoutineID            *string
	Kind                 string
	Title                string
	Notes                *string
	StartsAt             time.Time
	EndsAt               *time.Time
	AllDay               bool
	Timezone             string
	RRule                *string
	Wake                 bool
	WakeTriggerID        *string
	RemindBeforeMinutes  []int
	Attendees            []string
	Status               string
	Source               string
	ExternalRef          *string
	LinkedConversationID *string
	LinkedAssignmentID   *string
	CreatedByKind        string
	CreatedByID          string
	Version              int64
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// Reminder is the domain representation of one row in `calendar_reminders`.
type Reminder struct {
	ID            string
	AccountID     string
	EventID       string
	OccurrenceAt  time.Time
	DueAt         time.Time
	Status        string
	FiredAt       *time.Time
	NextAttemptAt *time.Time
}

// DueReminder pairs a pending reminder with its parent event for firing.
type DueReminder struct {
	Reminder Reminder
	Event    Event
}

// ListFilter scopes ListEvents queries.
type ListFilter struct {
	BotID            string
	Kind             string
	IncludeCancelled bool
	// WindowStart and WindowEnd narrow non-recurring events; recurring events
	// whose StartsAt is before WindowEnd are always returned so callers can
	// expand their RRULE occurrences into [WindowStart, WindowEnd).
	WindowStart *time.Time
	WindowEnd   *time.Time
}

// ProjectedRoutine captures one enabled routine trigger (`schedule` or `once`)
// projected onto the calendar timeline.
type ProjectedRoutine struct {
	RoutineID   string
	AccountID   string
	BotID       string
	Name        string
	TriggerID   string
	TriggerKind string
	TriggerSpec json.RawMessage
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ProjectedAssignment captures an open assignment with a deadline projected
// onto the calendar timeline.
type ProjectedAssignment struct {
	ID        string
	AccountID string
	BotID     string
	Brief     string
	Status    string
	Deadline  time.Time
}

// EventRow is the GORM table model for `calendar_events`.
type EventRow struct {
	ID                   string     `gorm:"column:id;primaryKey"`
	AccountID            string     `gorm:"column:account_id;not null"`
	BotID                *string    `gorm:"column:bot_id"`
	RoutineID            *string    `gorm:"column:routine_id"`
	Kind                 string     `gorm:"column:kind;not null"`
	Title                string     `gorm:"column:title;not null"`
	Notes                *string    `gorm:"column:notes"`
	StartsAt             time.Time  `gorm:"column:starts_at;not null"`
	EndsAt               *time.Time `gorm:"column:ends_at"`
	AllDay               bool       `gorm:"column:all_day;not null"`
	Timezone             string     `gorm:"column:timezone;not null"`
	RRule                *string    `gorm:"column:rrule"`
	Wake                 bool       `gorm:"column:wake;not null"`
	WakeTriggerID        *string    `gorm:"column:wake_trigger_id"`
	RemindBeforeMinutes  string     `gorm:"column:remind_before_minutes;not null"`
	Attendees            string     `gorm:"column:attendees;not null"`
	Status               string     `gorm:"column:status;not null"`
	Source               string     `gorm:"column:source;not null"`
	ExternalRef          *string    `gorm:"column:external_ref"`
	LinkedConversationID *string    `gorm:"column:linked_conversation_id"`
	LinkedAssignmentID   *string    `gorm:"column:linked_assignment_id"`
	CreatedByKind        string     `gorm:"column:created_by_kind;not null"`
	CreatedByID          string     `gorm:"column:created_by_id;not null"`
	Version              int64      `gorm:"column:version;not null"`
	CreatedAt            time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt            time.Time  `gorm:"column:updated_at;not null"`
}

// TableName returns the canonical SQL table name.
func (EventRow) TableName() string { return "calendar_events" }

// ReminderRow is the GORM table model for `calendar_reminders`.
type ReminderRow struct {
	ID            string     `gorm:"column:id;primaryKey"`
	AccountID     string     `gorm:"column:account_id;not null"`
	EventID       string     `gorm:"column:event_id;not null"`
	OccurrenceAt  time.Time  `gorm:"column:occurrence_at;not null"`
	DueAt         time.Time  `gorm:"column:due_at;not null"`
	Status        string     `gorm:"column:status;not null"`
	FiredAt       *time.Time `gorm:"column:fired_at"`
	NextAttemptAt *time.Time `gorm:"column:next_attempt_at"`
}

// TableName returns the canonical SQL table name.
func (ReminderRow) TableName() string { return "calendar_reminders" }

func (e Event) toRow() (EventRow, error) {
	reminds := e.RemindBeforeMinutes
	if reminds == nil {
		reminds = []int{}
	}
	remindJSON, err := json.Marshal(reminds)
	if err != nil {
		return EventRow{}, fmt.Errorf("calendar: encode remind_before_minutes: %w", err)
	}
	attendees := e.Attendees
	if attendees == nil {
		attendees = []string{}
	}
	attJSON, err := json.Marshal(attendees)
	if err != nil {
		return EventRow{}, fmt.Errorf("calendar: encode attendees: %w", err)
	}

	var endsAt *time.Time
	if e.EndsAt != nil {
		u := normalizeTS(*e.EndsAt)
		endsAt = &u
	}
	return EventRow{
		ID:                   strings.TrimSpace(e.ID),
		AccountID:            strings.TrimSpace(e.AccountID),
		BotID:                trimOptStr(e.BotID),
		RoutineID:            trimOptStr(e.RoutineID),
		Kind:                 strings.TrimSpace(e.Kind),
		Title:                strings.TrimSpace(e.Title),
		Notes:                cloneOptStr(e.Notes),
		StartsAt:             normalizeTS(e.StartsAt),
		EndsAt:               endsAt,
		AllDay:               e.AllDay,
		Timezone:             strings.TrimSpace(e.Timezone),
		RRule:                trimOptStr(e.RRule),
		Wake:                 e.Wake,
		WakeTriggerID:        trimOptStr(e.WakeTriggerID),
		RemindBeforeMinutes:  string(remindJSON),
		Attendees:            string(attJSON),
		Status:               strings.TrimSpace(e.Status),
		Source:               strings.TrimSpace(e.Source),
		ExternalRef:          trimOptStr(e.ExternalRef),
		LinkedConversationID: trimOptStr(e.LinkedConversationID),
		LinkedAssignmentID:   trimOptStr(e.LinkedAssignmentID),
		CreatedByKind:        strings.TrimSpace(e.CreatedByKind),
		CreatedByID:          strings.TrimSpace(e.CreatedByID),
		Version:              e.Version,
		CreatedAt:            normalizeTS(e.CreatedAt),
		UpdatedAt:            normalizeTS(e.UpdatedAt),
	}, nil
}

func (r EventRow) toDomain() Event {
	var reminds []int
	if strings.TrimSpace(r.RemindBeforeMinutes) != "" {
		_ = json.Unmarshal([]byte(r.RemindBeforeMinutes), &reminds)
	}
	if reminds == nil {
		reminds = []int{}
	}
	var attendees []string
	if strings.TrimSpace(r.Attendees) != "" {
		_ = json.Unmarshal([]byte(r.Attendees), &attendees)
	}
	if attendees == nil {
		attendees = []string{}
	}
	var endsAt *time.Time
	if r.EndsAt != nil {
		u := normalizeTS(*r.EndsAt)
		endsAt = &u
	}
	return Event{
		ID:                   strings.TrimSpace(r.ID),
		AccountID:            strings.TrimSpace(r.AccountID),
		BotID:                trimOptStr(r.BotID),
		RoutineID:            trimOptStr(r.RoutineID),
		Kind:                 strings.TrimSpace(r.Kind),
		Title:                r.Title,
		Notes:                cloneOptStr(r.Notes),
		StartsAt:             normalizeTS(r.StartsAt),
		EndsAt:               endsAt,
		AllDay:               r.AllDay,
		Timezone:             strings.TrimSpace(r.Timezone),
		RRule:                trimOptStr(r.RRule),
		Wake:                 r.Wake,
		WakeTriggerID:        trimOptStr(r.WakeTriggerID),
		RemindBeforeMinutes:  reminds,
		Attendees:            attendees,
		Status:               strings.TrimSpace(r.Status),
		Source:               strings.TrimSpace(r.Source),
		ExternalRef:          trimOptStr(r.ExternalRef),
		LinkedConversationID: trimOptStr(r.LinkedConversationID),
		LinkedAssignmentID:   trimOptStr(r.LinkedAssignmentID),
		CreatedByKind:        strings.TrimSpace(r.CreatedByKind),
		CreatedByID:          strings.TrimSpace(r.CreatedByID),
		Version:              r.Version,
		CreatedAt:            normalizeTS(r.CreatedAt),
		UpdatedAt:            normalizeTS(r.UpdatedAt),
	}
}

func (r ReminderRow) toDomain() Reminder {
	var firedAt *time.Time
	if r.FiredAt != nil {
		u := normalizeTS(*r.FiredAt)
		firedAt = &u
	}
	var nextAttemptAt *time.Time
	if r.NextAttemptAt != nil {
		u := normalizeTS(*r.NextAttemptAt)
		nextAttemptAt = &u
	}
	return Reminder{
		ID:            strings.TrimSpace(r.ID),
		AccountID:     strings.TrimSpace(r.AccountID),
		EventID:       strings.TrimSpace(r.EventID),
		OccurrenceAt:  normalizeTS(r.OccurrenceAt),
		DueAt:         normalizeTS(r.DueAt),
		Status:        strings.TrimSpace(r.Status),
		FiredAt:       firedAt,
		NextAttemptAt: nextAttemptAt,
	}
}

func trimOptStr(p *string) *string {
	if p == nil {
		return nil
	}
	s := strings.TrimSpace(*p)
	if s == "" {
		return nil
	}
	return &s
}

func cloneOptStr(p *string) *string {
	if p == nil {
		return nil
	}
	s := *p
	return &s
}

func isMissingRelationErr(dialect Dialect, err error) bool {
	if err == nil {
		return false
	}
	switch dialect {
	case DialectPostgres:
		var pgErr *pgconn.PgError
		return errors.As(err, &pgErr) && pgErr.Code == "42P01"
	case DialectSQLite:
		return strings.Contains(strings.ToLower(err.Error()), "no such table")
	default:
		return false
	}
}
