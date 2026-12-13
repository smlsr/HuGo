package calendar

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Option configures a calendar Store.
type Option func(*Store)

// WithClock overrides the clock used for timestamps.
func WithClock(clk ports.Clock) Option {
	return func(s *Store) {
		if clk != nil {
			s.clock = clk
		}
	}
}

// WithLogger overrides the structured logger used by Store.
func WithLogger(l *slog.Logger) Option {
	return func(s *Store) {
		if l != nil {
			s.logger = l
		}
	}
}

// Store persists calendar_events and calendar_reminders and reads tenant-scoped
// timezone and projection metadata on either Postgres or SQLite.
type Store struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	dialect Dialect
	clock   ports.Clock
	logger  *slog.Logger
	ownsDB  bool
	mu      sync.Mutex // serializes SQLite write transactions cleanly under -race
}

// New wraps an existing *sql.DB in a calendar Store for dialect.
func New(dialect Dialect, sqlDB *sql.DB, opts ...Option) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: calendar store requires non-nil *sql.DB", ports.ErrInvalidInput)
	}
	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{Conn: sqlDB})
	case DialectSQLite:
		dialector = newSQLiteDialector(sqlDB)
	default:
		return nil, fmt.Errorf("%w: unsupported calendar dialect %q", ports.ErrInvalidInput, dialect)
	}
	gdb, err := gorm.Open(dialector, &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("calendar: open gorm (%s): %w", dialect, err)
	}
	return NewFromGORM(gdb, dialect, opts...)
}

// NewFromGORM wraps an existing *gorm.DB in a calendar Store.
func NewFromGORM(gdb *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if gdb == nil {
		return nil, fmt.Errorf("%w: calendar store requires non-nil *gorm.DB", ports.ErrInvalidInput)
	}
	if dialect != DialectPostgres && dialect != DialectSQLite {
		return nil, fmt.Errorf("%w: unsupported calendar dialect %q", ports.ErrInvalidInput, dialect)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return nil, fmt.Errorf("calendar: extract sql.DB: %w", err)
	}
	s := &Store{
		db:      gdb,
		sqlDB:   sqlDB,
		dialect: dialect,
		clock:   ports.RealClock{},
		logger:  slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Close closes the underlying database when owned by this Store.
func (s *Store) Close() error {
	if s == nil || !s.ownsDB || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// DB returns the underlying *gorm.DB.
func (s *Store) DB() *gorm.DB { return s.db }

// SQLDB returns the underlying *sql.DB.
func (s *Store) SQLDB() *sql.DB { return s.sqlDB }

// Dialect returns the configured SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

var errOptionalRelationMissing = errors.New("calendar: optional relation missing")

func (s *Store) withTenantTx(ctx context.Context, fn func(tx *gorm.DB, accountID string) error) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("%w: calendar store is nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if s.dialect == DialectSQLite {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if err := tx.Exec(`SELECT set_config('app.account_id', ?, true)`, accountID).Error; err != nil {
				return fmt.Errorf("calendar: set RLS tenant context: %w", err)
			}
		}
		return fn(tx, accountID)
	})
}

// withOptionalTenantTx runs fn inside a tenant transaction and cleanly rolls
// back and returns (missing=true, err=nil) when an optional sibling relation
// (bots, kv_entries, routines, routine_triggers, assignments) is absent.
func (s *Store) withOptionalTenantTx(ctx context.Context, fn func(tx *gorm.DB, accountID string) error) (bool, error) {
	txErr := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		if err := fn(tx, accountID); err != nil {
			if isMissingRelationErr(s.dialect, err) {
				return errOptionalRelationMissing
			}
			return err
		}
		return nil
	})
	if errors.Is(txErr, errOptionalRelationMissing) {
		return true, nil
	}
	return false, txErr
}

// CreateEvent inserts a new calendar_events row at version 1.
func (s *Store) CreateEvent(ctx context.Context, ev Event) (Event, error) {
	var created Event
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		ev.AccountID = accountID
		now := normalizeTS(s.clock.Now())
		if ev.CreatedAt.IsZero() {
			ev.CreatedAt = now
		} else {
			ev.CreatedAt = normalizeTS(ev.CreatedAt)
		}
		if ev.UpdatedAt.IsZero() {
			ev.UpdatedAt = now
		} else {
			ev.UpdatedAt = normalizeTS(ev.UpdatedAt)
		}
		ev.StartsAt = normalizeTS(ev.StartsAt)
		if ev.EndsAt != nil {
			u := normalizeTS(*ev.EndsAt)
			ev.EndsAt = &u
		}
		if ev.Version <= 0 {
			ev.Version = 1
		}
		if strings.TrimSpace(ev.Source) == "" {
			ev.Source = SourceNative
		}
		if strings.TrimSpace(ev.Status) == "" {
			ev.Status = StatusScheduled
		}
		if err := validateEvent(ev); err != nil {
			return err
		}
		row, err := ev.toRow()
		if err != nil {
			return err
		}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("calendar: create event: %w", err)
		}
		created = row.toDomain()
		return nil
	})
	return created, err
}

// GetEvent fetches a single calendar_events row by ID scoped to the caller's
// tenant. Returns ports.ErrNotFound for missing or cross-tenant IDs.
func (s *Store) GetEvent(ctx context.Context, id string) (Event, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return Event{}, fmt.Errorf("%w: event id is required", ports.ErrInvalidInput)
	}
	var out Event
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		var row EventRow
		err := tx.Where("account_id = ? AND id = ?", accountID, trimmed).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("calendar: get event: %w", err)
		}
		out = row.toDomain()
		return nil
	})
	return out, err
}

// ListEvents returns native (and mirrored) calendar_events rows matching filter
// for the caller's tenant, ordered by starts_at ASC, id ASC.
func (s *Store) ListEvents(ctx context.Context, filter ListFilter) ([]Event, error) {
	var out []Event
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		q := tx.Model(&EventRow{}).Where("account_id = ?", accountID)
		if botID := strings.TrimSpace(filter.BotID); botID != "" {
			// Include bot-scoped entries plus account-wide entries (bot_id IS NULL or '').
			q = q.Where("(bot_id = ? OR bot_id IS NULL OR bot_id = '')", botID)
		}
		if kind := strings.TrimSpace(filter.Kind); kind != "" {
			q = q.Where("kind = ?", kind)
		}
		if !filter.IncludeCancelled {
			q = q.Where("status <> ?", StatusCancelled)
		}
		if filter.WindowEnd != nil {
			q = q.Where("starts_at < ?", normalizeTS(*filter.WindowEnd))
		}
		if filter.WindowStart != nil {
			// Keep recurring entries so callers expand RRULE occurrences into
			// [WindowStart, WindowEnd), plus single entries overlapping WindowStart.
			ws := normalizeTS(*filter.WindowStart)
			q = q.Where(
				"((rrule IS NOT NULL AND rrule <> '') OR starts_at >= ? OR (ends_at IS NOT NULL AND ends_at > ?))",
				ws, ws,
			)
		}
		var rows []EventRow
		if err := q.Order("starts_at ASC, id ASC").Find(&rows).Error; err != nil {
			return fmt.Errorf("calendar: list events: %w", err)
		}
		out = make([]Event, len(rows))
		for i := range rows {
			out[i] = rows[i].toDomain()
		}
		return nil
	})
	return out, err
}

// UpdateEvent applies mutate to an existing native calendar_events row with
// optimistic concurrency (`expectedVersion`). Mirrored (`mcp`) rows return
// ReadOnlyError (409). Missing or cross-tenant IDs return ports.ErrNotFound.
func (s *Store) UpdateEvent(
	ctx context.Context,
	id string,
	expectedVersion *int64,
	mutate func(*Event) error,
) (Event, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return Event{}, fmt.Errorf("%w: event id is required", ports.ErrInvalidInput)
	}
	var updated Event
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		var row EventRow
		err := tx.Where("account_id = ? AND id = ?", accountID, trimmed).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("calendar: load event for update: %w", err)
		}
		ev := row.toDomain()
		if ev.Source == SourceMCP {
			return &ReadOnlyError{Source: ev.Source}
		}
		if expectedVersion != nil && ev.Version != *expectedVersion {
			return &ConflictError{ExpectedVersion: *expectedVersion, CurrentVersion: ev.Version}
		}
		if mutate != nil {
			if err := mutate(&ev); err != nil {
				return err
			}
		}
		ev.AccountID = accountID
		ev.ID = trimmed
		ev.Version = row.Version + 1
		ev.StartsAt = normalizeTS(ev.StartsAt)
		if ev.EndsAt != nil {
			u := normalizeTS(*ev.EndsAt)
			ev.EndsAt = &u
		}
		ev.UpdatedAt = normalizeTS(s.clock.Now())
		if err := validateEvent(ev); err != nil {
			return err
		}
		nextRow, err := ev.toRow()
		if err != nil {
			return err
		}
		res := tx.Model(&EventRow{}).
			Where("account_id = ? AND id = ? AND version = ?", accountID, trimmed, row.Version).
			Select("*").
			Updates(&nextRow)
		if res.Error != nil {
			return fmt.Errorf("calendar: update event: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return &ConflictError{ExpectedVersion: row.Version, CurrentVersion: row.Version + 1}
		}
		updated = nextRow.toDomain()
		return nil
	})
	return updated, err
}

// CancelEvent sets status = 'cancelled', clears wake_trigger_id, increments
// version, and cancels all pending calendar_reminders for the event in one
// transaction. It atomically returns the previously stored wake_trigger_id (if
// any) cleared by this transition so callers can delete the linked routine once
// trigger without a TOCTOU race.
func (s *Store) CancelEvent(ctx context.Context, id string, expectedVersion *int64) (Event, *string, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return Event{}, nil, fmt.Errorf("%w: event id is required", ports.ErrInvalidInput)
	}
	var (
		cancelled         Event
		prevWakeTriggerID *string
	)
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		q := tx
		if s.dialect == DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row EventRow
		err := q.Where("account_id = ? AND id = ?", accountID, trimmed).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("calendar: load event for cancel: %w", err)
		}
		ev := row.toDomain()
		if ev.Source == SourceMCP {
			return &ReadOnlyError{Source: ev.Source}
		}
		if expectedVersion != nil && ev.Version != *expectedVersion {
			return &ConflictError{ExpectedVersion: *expectedVersion, CurrentVersion: ev.Version}
		}
		if ev.WakeTriggerID != nil && strings.TrimSpace(*ev.WakeTriggerID) != "" {
			v := strings.TrimSpace(*ev.WakeTriggerID)
			prevWakeTriggerID = &v
		}
		ev.Status = StatusCancelled
		ev.WakeTriggerID = nil
		ev.Version = row.Version + 1
		ev.UpdatedAt = normalizeTS(s.clock.Now())
		nextRow, err := ev.toRow()
		if err != nil {
			return err
		}
		res := tx.Model(&EventRow{}).
			Where("account_id = ? AND id = ? AND version = ?", accountID, trimmed, row.Version).
			Updates(map[string]any{
				"status":          StatusCancelled,
				"wake_trigger_id": nil,
				"version":         ev.Version,
				"updated_at":      ev.UpdatedAt,
			})
		if res.Error != nil {
			return fmt.Errorf("calendar: cancel event: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return &ConflictError{ExpectedVersion: row.Version, CurrentVersion: row.Version + 1}
		}
		if err := tx.Model(&ReminderRow{}).
			Where("account_id = ? AND event_id = ? AND status = ?", accountID, trimmed, ReminderPending).
			Updates(map[string]any{
				"status":          ReminderCancelled,
				"next_attempt_at": nil,
			}).Error; err != nil {
			return fmt.Errorf("calendar: cancel pending reminders: %w", err)
		}
		cancelled = nextRow.toDomain()
		return nil
	})
	if err != nil {
		return Event{}, nil, err
	}
	return cancelled, prevWakeTriggerID, nil
}

// SyncEventReminders replaces pending reminders for eventID with reminders
// (cancelling superseded pending rows and upserting new ones without altering
// already-fired rows). Returns ports.ErrNotFound if eventID does not belong
// to the caller's tenant.
func (s *Store) SyncEventReminders(ctx context.Context, eventID string, reminders []Reminder) error {
	trimmed := strings.TrimSpace(eventID)
	if trimmed == "" {
		return fmt.Errorf("%w: event id is required", ports.ErrInvalidInput)
	}
	return s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		var ownerCount int64
		if err := tx.Model(&EventRow{}).
			Where("account_id = ? AND id = ?", accountID, trimmed).
			Count(&ownerCount).Error; err != nil {
			return fmt.Errorf("calendar: verify event ownership: %w", err)
		}
		if ownerCount == 0 {
			return ports.ErrNotFound
		}

		if err := tx.Model(&ReminderRow{}).
			Where("account_id = ? AND event_id = ? AND status = ?", accountID, trimmed, ReminderPending).
			Update("status", ReminderCancelled).Error; err != nil {
			return fmt.Errorf("calendar: cancel superseded reminders: %w", err)
		}
		for _, r := range reminders {
			row := ReminderRow{
				ID:           strings.TrimSpace(r.ID),
				AccountID:    accountID,
				EventID:      trimmed,
				OccurrenceAt: normalizeTS(r.OccurrenceAt),
				DueAt:        normalizeTS(r.DueAt),
				Status:       ReminderPending,
			}
			// Preserve already-fired rows; re-activate a previously cancelled row if
			// the same (account_id, event_id, occurrence_at, due_at) is re-scheduled.
			var existing ReminderRow
			err := tx.Where(
				"account_id = ? AND event_id = ? AND occurrence_at = ? AND due_at = ?",
				accountID, row.EventID, row.OccurrenceAt, row.DueAt,
			).First(&existing).Error
			if err == nil {
				if existing.Status == ReminderCancelled {
					if uErr := tx.Model(&ReminderRow{}).
						Where("account_id = ? AND id = ?", accountID, existing.ID).
						Update("status", ReminderPending).Error; uErr != nil {
						return fmt.Errorf("calendar: reactivate reminder: %w", uErr)
					}
				}
				continue
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("calendar: lookup reminder: %w", err)
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return fmt.Errorf("calendar: insert reminder: %w", err)
			}
		}
		return nil
	})
}

// EnsureEventReminders inserts any missing future reminder rows for eventID
// without cancelling or reactivating existing rows (used for rolling recurring
// reminder top-up after occurrences fire). Returns ports.ErrNotFound if eventID
// does not belong to the caller's tenant. When the live event row is no longer
// `scheduled`, or when expectedVersion is non-nil and no longer matches the
// live row version, EnsureEventReminders is a safe no-op so stale snapshots
// never re-introduce pending reminders.
func (s *Store) EnsureEventReminders(ctx context.Context, eventID string, expectedVersion *int64, reminders []Reminder) error {
	trimmed := strings.TrimSpace(eventID)
	if trimmed == "" {
		return fmt.Errorf("%w: event id is required", ports.ErrInvalidInput)
	}
	return s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		q := tx
		if s.dialect == DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var evRow EventRow
		err := q.Where("account_id = ? AND id = ?", accountID, trimmed).First(&evRow).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("calendar: load event for ensure reminders: %w", err)
		}
		if evRow.Status != StatusScheduled {
			return nil
		}
		if expectedVersion != nil && evRow.Version != *expectedVersion {
			return nil
		}
		for _, r := range reminders {
			row := ReminderRow{
				ID:           strings.TrimSpace(r.ID),
				AccountID:    accountID,
				EventID:      trimmed,
				OccurrenceAt: normalizeTS(r.OccurrenceAt),
				DueAt:        normalizeTS(r.DueAt),
				Status:       ReminderPending,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return fmt.Errorf("calendar: ensure reminder: %w", err)
			}
		}
		return nil
	})
}

// ListRemindersForEvent returns all reminder rows for eventID scoped to the
// caller's tenant.
func (s *Store) ListRemindersForEvent(ctx context.Context, eventID string) ([]Reminder, error) {
	trimmed := strings.TrimSpace(eventID)
	var out []Reminder
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		var rows []ReminderRow
		if err := tx.Where("account_id = ? AND event_id = ?", accountID, trimmed).
			Order("due_at ASC, id ASC").
			Find(&rows).Error; err != nil {
			return fmt.Errorf("calendar: list reminders: %w", err)
		}
		out = make([]Reminder, len(rows))
		for i := range rows {
			out[i] = rows[i].toDomain()
		}
		return nil
	})
	return out, err
}

// ListDueReminders returns pending reminders whose due_at <= now and whose
// optional retry backoff next_attempt_at is NULL or <= now, paired with their
// parent events. Ordering uses COALESCE(r.next_attempt_at, r.due_at) so
// backed-off retries never jump ahead of healthy reminders due earlier.
// When ctx carries a tenant account ID, results are scoped to that tenant;
// when no account is attached (e.g. local scheduler tick), pending reminders
// across all accounts on this node are returned.
func (s *Store) ListDueReminders(ctx context.Context, now time.Time, limit int) ([]DueReminder, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("%w: calendar store is nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 100
	}
	rawAcct, _ := ports.AccountFromContext(ctx)
	acct := strings.TrimSpace(rawAcct)
	nowNorm := normalizeTS(now)
	run := func(tx *gorm.DB) ([]DueReminder, error) {
		q := tx.Table("calendar_reminders AS r").
			Select("r.*").
			Joins("JOIN calendar_events AS e ON e.id = r.event_id AND e.account_id = r.account_id").
			Where("r.status = ? AND r.due_at <= ? AND (r.next_attempt_at IS NULL OR r.next_attempt_at <= ?) AND e.status = ?", ReminderPending, nowNorm, nowNorm, StatusScheduled)
		if acct != "" {
			q = q.Where("r.account_id = ?", acct)
		}
		var rRows []ReminderRow
		if err := q.Order("COALESCE(r.next_attempt_at, r.due_at) ASC, r.id ASC").Limit(limit).Find(&rRows).Error; err != nil {
			return nil, fmt.Errorf("calendar: list due reminders: %w", err)
		}
		out := make([]DueReminder, 0, len(rRows))
		for _, rr := range rRows {
			var evRow EventRow
			err := tx.Where("account_id = ? AND id = ?", rr.AccountID, rr.EventID).First(&evRow).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("calendar: load reminder event: %w", err)
			}
			if evRow.Status != StatusScheduled {
				continue
			}
			out = append(out, DueReminder{
				Reminder: rr.toDomain(),
				Event:    evRow.toDomain(),
			})
		}
		return out, nil
	}
	if acct != "" {
		var out []DueReminder
		err := s.withTenantTx(ctx, func(tx *gorm.DB, _ string) error {
			var innerErr error
			out, innerErr = run(tx)
			return innerErr
		})
		return out, err
	}
	if s.dialect == DialectSQLite {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	var out []DueReminder
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var innerErr error
		out, innerErr = run(tx)
		return innerErr
	})
	return out, err
}

// ClaimReminder atomically transitions a pending reminder to `fired` with
// firedAt and returns true if this call won the claim.
func (s *Store) ClaimReminder(ctx context.Context, reminderID string, firedAt time.Time) (bool, error) {
	trimmed := strings.TrimSpace(reminderID)
	if trimmed == "" {
		return false, fmt.Errorf("%w: reminder id is required", ports.ErrInvalidInput)
	}
	var claimed bool
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		t := normalizeTS(firedAt)
		res := tx.Model(&ReminderRow{}).
			Where("account_id = ? AND id = ? AND status = ?", accountID, trimmed, ReminderPending).
			Updates(map[string]any{
				"status":   ReminderFired,
				"fired_at": t,
			})
		if res.Error != nil {
			return fmt.Errorf("calendar: claim reminder: %w", res.Error)
		}
		claimed = res.RowsAffected == 1
		return nil
	})
	return claimed, err
}

// DefaultReminderRetryGrace is the maximum time after a reminder's immutable
// due_at during which a failed reminder dispatch may be re-queued with backoff.
const DefaultReminderRetryGrace = 15 * time.Minute

// ReleaseReminder transitions a claimed (`fired`) reminder back to `pending`
// with a backed-off `next_attempt_at` (>= retryAt) while leaving `due_at`
// completely immutable (preserving `(event_id, occurrence_at, due_at)`
// deduplication, wake classification, and lateness accounting). If backing off
// would push past maxRetryAt (defaulting to due_at + DefaultReminderRetryGrace
// when zero), the reminder is marked terminally `cancelled` instead of
// re-queueing forever. Returns true when re-queued as `pending`.
func (s *Store) ReleaseReminder(ctx context.Context, reminderID string, retryAt, maxRetryAt time.Time) (bool, error) {
	trimmed := strings.TrimSpace(reminderID)
	if trimmed == "" {
		return false, fmt.Errorf("%w: reminder id is required", ports.ErrInvalidInput)
	}
	var requeued bool
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		q := tx
		if s.dialect == DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row ReminderRow
		err := q.Where("account_id = ? AND id = ? AND status = ?", accountID, trimmed, ReminderFired).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("calendar: load reminder for release: %w", err)
		}

		origDueAt := normalizeTS(row.DueAt)
		deadline := normalizeTS(maxRetryAt)
		if maxRetryAt.IsZero() {
			deadline = normalizeTS(origDueAt.Add(DefaultReminderRetryGrace))
		}
		nextAttempt := normalizeTS(retryAt)
		if retryAt.IsZero() {
			nextAttempt = normalizeTS(s.clock.Now().Add(time.Minute))
		}
		if !nextAttempt.After(origDueAt) {
			nextAttempt = normalizeTS(origDueAt.Add(time.Minute))
		}
		if row.NextAttemptAt != nil {
			prevNext := normalizeTS(*row.NextAttemptAt)
			if !nextAttempt.After(prevNext) {
				nextAttempt = normalizeTS(prevNext.Add(time.Minute))
			}
		}

		if nextAttempt.After(deadline) {
			res := tx.Model(&ReminderRow{}).
				Where("account_id = ? AND id = ? AND status = ?", accountID, trimmed, ReminderFired).
				Updates(map[string]any{
					"status":          ReminderCancelled,
					"fired_at":        nil,
					"next_attempt_at": nil,
				})
			if res.Error != nil {
				return fmt.Errorf("calendar: expire reminder past retry grace: %w", res.Error)
			}
			requeued = false
			return nil
		}

		res := tx.Model(&ReminderRow{}).
			Where("account_id = ? AND id = ? AND status = ?", accountID, trimmed, ReminderFired).
			Updates(map[string]any{
				"status":          ReminderPending,
				"fired_at":        nil,
				"next_attempt_at": nextAttempt,
			})
		if res.Error != nil {
			return fmt.Errorf("calendar: release reminder: %w", res.Error)
		}
		requeued = res.RowsAffected == 1
		return nil
	})
	return requeued, err
}

// BotExists reports whether botID exists and is non-deleted for the caller's
// tenant. Propagates database errors fail-closed (never assumes existence on error).
func (s *Store) BotExists(ctx context.Context, botID string) (bool, error) {
	trimmed := strings.TrimSpace(botID)
	if trimmed == "" {
		return false, nil
	}
	var exists bool
	err := s.withTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		var count int64
		err := tx.Table("bots").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", accountID, trimmed).
			Count(&count).Error
		if err != nil {
			return fmt.Errorf("calendar: check bot exists: %w", err)
		}
		exists = count > 0
		return nil
	})
	return exists, err
}

// LookupBotTimezone reads `bots.timezone` for a non-deleted botID within the
// caller's tenant.
func (s *Store) LookupBotTimezone(ctx context.Context, botID string) (string, error) {
	trimmed := strings.TrimSpace(botID)
	if trimmed == "" {
		return "", nil
	}
	var tz string
	_, err := s.withOptionalTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		var row struct {
			Timezone *string `gorm:"column:timezone"`
		}
		err := tx.Table("bots").
			Select("timezone").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", accountID, trimmed).
			Take(&row).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return fmt.Errorf("calendar: lookup bot timezone: %w", err)
		}
		if row.Timezone != nil {
			tz = strings.TrimSpace(*row.Timezone)
		}
		return nil
	})
	return tz, err
}

// LookupTaskTimezone checks `kv_entries` for a task-scoped `timezone` override
// (namespace = 'task', bot_id = botID, task_slug = taskSlug, key = 'timezone').
func (s *Store) LookupTaskTimezone(ctx context.Context, botID, taskSlug string) (string, error) {
	b := strings.TrimSpace(botID)
	slug := strings.TrimSpace(taskSlug)
	if b == "" || slug == "" {
		return "", nil
	}
	return s.lookupKVString(ctx, "task", b, slug, "timezone")
}

// LookupAccountTimezone checks `kv_entries` for an account-scoped timezone key
// (`org.timezone` or `timezone`).
func (s *Store) LookupAccountTimezone(ctx context.Context) (string, error) {
	tz, err := s.lookupKVString(ctx, "account", "", "", "org.timezone")
	if err != nil || tz != "" {
		return tz, err
	}
	return s.lookupKVString(ctx, "account", "", "", "timezone")
}

func (s *Store) lookupKVString(ctx context.Context, namespace, botID, taskSlug, key string) (string, error) {
	var out string
	_, err := s.withOptionalTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		var row struct {
			Value     string     `gorm:"column:value"`
			ExpiresAt *time.Time `gorm:"column:expires_at"`
		}
		err := tx.Table("kv_entries").
			Select("value, expires_at").
			Where("account_id = ? AND namespace = ? AND bot_id = ? AND task_slug = ? AND key = ?",
				accountID, namespace, botID, taskSlug, key).
			Take(&row).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return fmt.Errorf("calendar: lookup kv timezone: %w", err)
		}
		if row.ExpiresAt != nil && !normalizeTS(*row.ExpiresAt).After(normalizeTS(s.clock.Now())) {
			return nil
		}
		var str string
		if jsonErr := json.Unmarshal([]byte(row.Value), &str); jsonErr == nil {
			out = strings.TrimSpace(str)
		}
		return nil
	})
	return out, err
}

// ListProjectedRoutines loads enabled routine clock triggers (`schedule`, `once`)
// for projection onto the calendar timeline.
func (s *Store) ListProjectedRoutines(ctx context.Context, botID string) ([]ProjectedRoutine, error) {
	var out []ProjectedRoutine
	_, err := s.withOptionalTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		type joinedRow struct {
			RoutineID   string `gorm:"column:routine_id"`
			AccountID   string `gorm:"column:account_id"`
			BotID       string `gorm:"column:bot_id"`
			Name        string `gorm:"column:name"`
			TriggerID   string `gorm:"column:trigger_id"`
			TriggerKind string `gorm:"column:trigger_kind"`
			TriggerSpec string `gorm:"column:trigger_spec"`
			Version     int64  `gorm:"column:version"`
		}
		q := tx.Table("routines r").
			Select("r.id AS routine_id, r.account_id, r.bot_id, r.name, t.id AS trigger_id, t.kind AS trigger_kind, t.spec AS trigger_spec, r.version").
			Joins("JOIN routine_triggers t ON t.routine_id = r.id AND t.account_id = r.account_id").
			Where("r.account_id = ? AND r.enabled = ? AND t.kind IN (?, ?)", accountID, true, "schedule", "once")
		if b := strings.TrimSpace(botID); b != "" {
			q = q.Where("r.bot_id = ?", b)
		}
		var rows []joinedRow
		if err := q.Order("r.id ASC, t.id ASC").Find(&rows).Error; err != nil {
			return fmt.Errorf("calendar: list projected routines: %w", err)
		}
		out = make([]ProjectedRoutine, len(rows))
		now := normalizeTS(s.clock.Now())
		for i, r := range rows {
			out[i] = ProjectedRoutine{
				RoutineID:   strings.TrimSpace(r.RoutineID),
				AccountID:   strings.TrimSpace(r.AccountID),
				BotID:       strings.TrimSpace(r.BotID),
				Name:        r.Name,
				TriggerID:   strings.TrimSpace(r.TriggerID),
				TriggerKind: strings.TrimSpace(r.TriggerKind),
				TriggerSpec: json.RawMessage(r.TriggerSpec),
				Version:     r.Version,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
		}
		return nil
	})
	return out, err
}

// ListProjectedAssignments loads open assignments with deadlines for projection
// onto the calendar timeline.
func (s *Store) ListProjectedAssignments(ctx context.Context, botID string) ([]ProjectedAssignment, error) {
	var out []ProjectedAssignment
	_, err := s.withOptionalTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		type assignRow struct {
			ID       string    `gorm:"column:id"`
			Account  string    `gorm:"column:account_id"`
			Assignee string    `gorm:"column:assignee"`
			Brief    string    `gorm:"column:brief"`
			Status   string    `gorm:"column:status"`
			Deadline time.Time `gorm:"column:deadline"`
		}
		var rows []assignRow
		err := tx.Table("assignments").
			Select("id, account_id, assignee, brief, status, deadline").
			Where("account_id = ? AND deadline IS NOT NULL AND status NOT IN (?, ?, ?, ?)",
				accountID, "done", "completed", "cancelled", "failed").
			Order("deadline ASC, id ASC").
			Find(&rows).Error
		if err != nil {
			return fmt.Errorf("calendar: list projected assignments: %w", err)
		}
		filterBot := strings.TrimSpace(botID)
		for _, r := range rows {
			assigneeBot := extractAssigneeBotID(r.Assignee)
			if filterBot != "" && assigneeBot != "" && assigneeBot != filterBot {
				continue
			}
			out = append(out, ProjectedAssignment{
				ID:        strings.TrimSpace(r.ID),
				AccountID: strings.TrimSpace(r.Account),
				BotID:     assigneeBot,
				Brief:     r.Brief,
				Status:    strings.TrimSpace(r.Status),
				Deadline:  normalizeTS(r.Deadline),
			})
		}
		return nil
	})
	return out, err
}

// CreateOnceTrigger persists a `once` routine_triggers row backing a waking
// calendar event when a routine exists for the event's bot. Returns "" if no
// routine table or matching routine is present.
func (s *Store) CreateOnceTrigger(ctx context.Context, triggerID, routineID string, wakeAt time.Time) (string, error) {
	tid := strings.TrimSpace(triggerID)
	rid := strings.TrimSpace(routineID)
	if tid == "" || rid == "" {
		return "", nil
	}
	specBytes, err := json.Marshal(map[string]any{
		"at": normalizeTS(wakeAt).Format(time.RFC3339),
	})
	if err != nil {
		return "", err
	}
	var createdID string
	_, err = s.withOptionalTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		var count int64
		if err := tx.Table("routines").
			Where("account_id = ? AND id = ?", accountID, rid).
			Count(&count).Error; err != nil {
			return fmt.Errorf("calendar: lookup routine for wake trigger: %w", err)
		}
		if count == 0 {
			return nil
		}
		err := tx.Table("routine_triggers").Create(map[string]any{
			"id":         tid,
			"account_id": accountID,
			"routine_id": rid,
			"kind":       "once",
			"spec":       string(specBytes),
		}).Error
		if err != nil {
			return fmt.Errorf("calendar: create wake trigger: %w", err)
		}
		createdID = tid
		return nil
	})
	return createdID, err
}

// DeleteOnceTrigger removes a `once` routine_triggers row created for a waking
// calendar event. Idempotent if the trigger was already deleted.
func (s *Store) DeleteOnceTrigger(ctx context.Context, triggerID string) error {
	tid := strings.TrimSpace(triggerID)
	if tid == "" {
		return nil
	}
	_, err := s.withOptionalTenantTx(ctx, func(tx *gorm.DB, accountID string) error {
		if err := tx.Table("routine_triggers").
			Where("account_id = ? AND id = ?", accountID, tid).
			Delete(nil).Error; err != nil {
			return fmt.Errorf("calendar: delete wake trigger: %w", err)
		}
		return nil
	})
	return err
}

func extractAssigneeBotID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
		return ""
	}
	for _, k := range []string{"bot_id", "id"} {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func validateEvent(ev Event) error {
	if strings.TrimSpace(ev.ID) == "" {
		return fmt.Errorf("%w: event id is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(ev.AccountID) == "" {
		return fmt.Errorf("%w: account_id is required", ports.ErrInvalidInput)
	}
	if !IsNativeKind(ev.Kind) {
		return fmt.Errorf("%w: invalid calendar event kind %q", ports.ErrInvalidInput, ev.Kind)
	}
	if strings.TrimSpace(ev.Title) == "" {
		return fmt.Errorf("%w: title is required", ports.ErrInvalidInput)
	}
	if ev.StartsAt.IsZero() {
		return fmt.Errorf("%w: starts_at is required", ports.ErrInvalidInput)
	}
	if ev.EndsAt != nil && ev.EndsAt.Before(ev.StartsAt) {
		return fmt.Errorf("%w: ends_at must not precede starts_at", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(ev.Timezone) == "" {
		return fmt.Errorf("%w: timezone is required", ports.ErrInvalidInput)
	}
	if !IsValidStatus(ev.Status) {
		return fmt.Errorf("%w: invalid status %q", ports.ErrInvalidInput, ev.Status)
	}
	if !IsValidSource(ev.Source) {
		return fmt.Errorf("%w: invalid source %q", ports.ErrInvalidInput, ev.Source)
	}
	if !IsValidActorKind(ev.CreatedByKind) {
		return fmt.Errorf("%w: invalid created_by_kind %q", ports.ErrInvalidInput, ev.CreatedByKind)
	}
	if strings.TrimSpace(ev.CreatedByID) == "" {
		return fmt.Errorf("%w: created_by_id is required", ports.ErrInvalidInput)
	}
	return nil
}
