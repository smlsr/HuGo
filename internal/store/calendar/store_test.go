package calendar_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	storecal "github.com/hugo-ai/hugo/internal/store/calendar"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func openTestStore(t *testing.T, clk ports.Clock) *storecal.Store {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "calendar.db")
	st, err := storecal.OpenSQLite(dsn, storecal.WithClock(clk))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := storecal.MigrateSQLite(context.Background(), st.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	return st
}

func TestStore_CRUDConcurrencyReadOnlyAndTenantIsolation(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	st := openTestStore(t, clk)

	acmeCtx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	globCtx := ports.WithAccount(context.Background(), "01J0000000000000000000GLOB")
	botID := "01J0SEED0000000000000B0T01"

	// Create native event.
	ev, err := st.CreateEvent(acmeCtx, storecal.Event{
		ID:                  "01J0CA10000000000000000001",
		BotID:               &botID,
		Kind:                storecal.KindReminder,
		Title:               "Send Q4 renewal quote",
		StartsAt:            now.Add(2 * time.Hour),
		Timezone:            "America/New_York",
		Wake:                true,
		RemindBeforeMinutes: []int{30, 10},
		Attendees:           []string{"@atlas"},
		Status:              storecal.StatusScheduled,
		Source:              storecal.SourceNative,
		CreatedByKind:       storecal.ActorUser,
		CreatedByID:         "01J00000000000000000ACME01",
	})
	if err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	if ev.Version != 1 {
		t.Fatalf("expected version 1, got %d", ev.Version)
	}

	// Cross-tenant get & cancel must return ports.ErrNotFound.
	if _, err := st.GetEvent(globCtx, ev.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetEvent: want ErrNotFound, got %v", err)
	}
	if _, _, err := st.CancelEvent(globCtx, ev.ID, nil); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant CancelEvent: want ErrNotFound, got %v", err)
	}

	// Optimistic concurrency mismatch returns ConflictError.
	stale := int64(99)
	if _, err := st.UpdateEvent(acmeCtx, ev.ID, &stale, func(e *storecal.Event) error {
		e.Title = "Should fail"
		return nil
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("stale UpdateEvent: want ErrConflict, got %v", err)
	}

	// Valid update increments version.
	v1 := int64(1)
	updated, err := st.UpdateEvent(acmeCtx, ev.ID, &v1, func(e *storecal.Event) error {
		e.Title = "Send Q4 renewal quote (v2)"
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateEvent: %v", err)
	}
	if updated.Version != 2 || updated.Title != "Send Q4 renewal quote (v2)" {
		t.Fatalf("unexpected updated event: %+v", updated)
	}

	// Reminders sync, claim, and cancel.
	if err := st.SyncEventReminders(acmeCtx, ev.ID, []storecal.Reminder{
		{
			ID:           "01J0REM0000000000000000001",
			OccurrenceAt: now.Add(2 * time.Hour),
			DueAt:        now.Add(-time.Minute),
		},
		{
			ID:           "01J0REM0000000000000000002",
			OccurrenceAt: now.Add(2 * time.Hour),
			DueAt:        now.Add(110 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("SyncEventReminders: %v", err)
	}

	due, err := st.ListDueReminders(context.Background(), now, 10)
	if err != nil {
		t.Fatalf("ListDueReminders: %v", err)
	}
	if len(due) != 1 || due[0].Reminder.ID != "01J0REM0000000000000000001" {
		t.Fatalf("expected 1 due reminder, got %+v", due)
	}

	// Atomic claim succeeds once, fails second time.
	won, err := st.ClaimReminder(acmeCtx, due[0].Reminder.ID, now)
	if err != nil || !won {
		t.Fatalf("first ClaimReminder: won=%v err=%v", won, err)
	}
	wonAgain, err := st.ClaimReminder(acmeCtx, due[0].Reminder.ID, now)
	if err != nil || wonAgain {
		t.Fatalf("second ClaimReminder should return false: won=%v err=%v", wonAgain, err)
	}

	// Cancelling event cancels remaining pending reminder while keeping fired row fired.
	v2 := int64(2)
	cancelled, _, err := st.CancelEvent(acmeCtx, ev.ID, &v2)
	if err != nil {
		t.Fatalf("CancelEvent: %v", err)
	}
	if cancelled.Status != storecal.StatusCancelled || cancelled.Version != 3 {
		t.Fatalf("unexpected cancelled event: %+v", cancelled)
	}
	rems, err := st.ListRemindersForEvent(acmeCtx, ev.ID)
	if err != nil {
		t.Fatalf("ListRemindersForEvent: %v", err)
	}
	if len(rems) != 2 || rems[0].Status != storecal.ReminderFired || rems[1].Status != storecal.ReminderCancelled {
		t.Fatalf("unexpected reminder statuses after cancel: %+v", rems)
	}

	// Mirrored MCP entry is read-only (409 on update and cancel).
	mcpEv, err := st.CreateEvent(acmeCtx, storecal.Event{
		ID:            "01J0CA10000000000000000002",
		BotID:         &botID,
		Kind:          storecal.KindEvent,
		Title:         "External Google Calendar invite",
		StartsAt:      now.Add(3 * time.Hour),
		Timezone:      "America/New_York",
		Status:        storecal.StatusScheduled,
		Source:        storecal.SourceMCP,
		CreatedByKind: storecal.ActorSystem,
		CreatedByID:   "mcp:gcal",
	})
	if err != nil {
		t.Fatalf("CreateEvent mcp: %v", err)
	}
	var roErr *storecal.ReadOnlyError
	if _, err := st.UpdateEvent(acmeCtx, mcpEv.ID, nil, func(e *storecal.Event) error { return nil }); !errors.As(err, &roErr) {
		t.Fatalf("expected ReadOnlyError on mcp update, got %v", err)
	}
	if _, _, err := st.CancelEvent(acmeCtx, mcpEv.ID, nil); !errors.As(err, &roErr) {
		t.Fatalf("expected ReadOnlyError on mcp cancel, got %v", err)
	}
}

func TestStore_BotTimezoneLookupAndProjections(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	st := openTestStore(t, clk)

	acmeAcct := "01J0000000000000000000ACME"
	acmeCtx := ports.WithAccount(context.Background(), acmeAcct)
	botID := "01J0SEED0000000000000B0T01"

	// Insert bot with timezone and one routine + schedule trigger.
	if err := st.DB().Exec(`
		INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, timezone)
		VALUES (?, ?, 'atlas', 'prompt', '{}', 'local', 'ask', 1, 1, ?, 'America/New_York')
	`, botID, acmeAcct, now).Error; err != nil {
		t.Fatalf("insert bot: %v", err)
	}
	if err := st.DB().Exec(`
		INSERT INTO routines (id, account_id, bot_id, name, instruction, model, enabled, remember_items, retry, version)
		VALUES ('01J0RTN0000000000000000001', ?, ?, 'Morning brief', 'Summarize inbox', '{}', 1, 0, 'none', 1)
	`, acmeAcct, botID).Error; err != nil {
		t.Fatalf("insert routine: %v", err)
	}
	if err := st.DB().Exec(`
		INSERT INTO routine_triggers (id, account_id, routine_id, kind, spec)
		VALUES ('01J0TRG0000000000000000001', ?, '01J0RTN0000000000000000001', 'schedule', '{"cron":"0 9 * * 1-5","tz":"America/New_York"}')
	`, acmeAcct).Error; err != nil {
		t.Fatalf("insert routine_trigger: %v", err)
	}
	deadline := now.Add(6 * time.Hour)
	if err := st.DB().Exec(`
		INSERT INTO assignments (id, account_id, root_id, depth, origin, requester, assignee, brief, mode, status, deadline)
		VALUES ('01J0ASN0000000000000000001', ?, '01J0ASN0000000000000000001', 0, 'chat', '{}', ?, 'Close Q4 deck', 'sync', 'running', ?)
	`, acmeAcct, `{"bot_id":"`+botID+`"}`, deadline).Error; err != nil {
		t.Fatalf("insert assignment: %v", err)
	}

	tz, err := st.LookupBotTimezone(acmeCtx, botID)
	if err != nil || tz != "America/New_York" {
		t.Fatalf("LookupBotTimezone: got (%q, %v)", tz, err)
	}
	exists, err := st.BotExists(acmeCtx, botID)
	if err != nil || !exists {
		t.Fatalf("BotExists acme: got (%v, %v)", exists, err)
	}
	otherExists, err := st.BotExists(ports.WithAccount(context.Background(), "01J0000000000000000000GLOB"), botID)
	if err != nil || otherExists {
		t.Fatalf("BotExists cross-tenant should be false: got (%v, %v)", otherExists, err)
	}

	projs, err := st.ListProjectedRoutines(acmeCtx, botID)
	if err != nil || len(projs) != 1 || projs[0].Name != "Morning brief" {
		t.Fatalf("ListProjectedRoutines: got (%+v, %v)", projs, err)
	}
	assigns, err := st.ListProjectedAssignments(acmeCtx, botID)
	if err != nil || len(assigns) != 1 || assigns[0].Brief != "Close Q4 deck" {
		t.Fatalf("ListProjectedAssignments: got (%+v, %v)", assigns, err)
	}
}

func TestSyncEventReminders_CrossTenantReturnsNotFound(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	st := openTestStore(t, fakes.NewFakeClock(now))
	acmeCtx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	globCtx := ports.WithAccount(context.Background(), "01J0000000000000000000GLOB")

	ev, err := st.CreateEvent(acmeCtx, storecal.Event{
		ID:            "01J0CA10000000000000000009",
		Kind:          storecal.KindEvent,
		Title:         "Acme private event",
		StartsAt:      now.Add(2 * time.Hour),
		Timezone:      "UTC",
		Status:        storecal.StatusScheduled,
		Source:        storecal.SourceNative,
		CreatedByKind: storecal.ActorUser,
		CreatedByID:   "01J00000000000000000ACME01",
	})
	if err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	if err := st.SyncEventReminders(acmeCtx, ev.ID, []storecal.Reminder{{
		ID:           "01J0REM0000000000000000009",
		OccurrenceAt: now.Add(2 * time.Hour),
		DueAt:        now.Add(time.Hour),
	}}); err != nil {
		t.Fatalf("acme SyncEventReminders: %v", err)
	}

	// Cross-tenant SyncEventReminders and EnsureEventReminders must fail with ports.ErrNotFound.
	if err := st.SyncEventReminders(globCtx, ev.ID, []storecal.Reminder{{
		ID:           "01J0REM0000000000000000099",
		OccurrenceAt: now.Add(2 * time.Hour),
		DueAt:        now.Add(time.Minute),
	}}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant SyncEventReminders: want ErrNotFound, got %v", err)
	}
	if err := st.EnsureEventReminders(globCtx, ev.ID, nil, []storecal.Reminder{{
		ID:           "01J0REM0000000000000000098",
		OccurrenceAt: now.Add(2 * time.Hour),
		DueAt:        now.Add(time.Minute),
	}}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant EnsureEventReminders: want ErrNotFound, got %v", err)
	}

	rems, err := st.ListRemindersForEvent(acmeCtx, ev.ID)
	if err != nil || len(rems) != 1 || rems[0].ID != "01J0REM0000000000000000009" {
		t.Fatalf("acme reminders mutated by cross-tenant call: %+v err=%v", rems, err)
	}
}

func TestListDueReminders_CancelledEventsDoNotStarveScheduled(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	st := openTestStore(t, fakes.NewFakeClock(now))
	acmeAcct := "01J0000000000000000000ACME"
	acmeCtx := ports.WithAccount(context.Background(), acmeAcct)

	// Insert 150 cancelled events whose pending reminders have earlier due_at than the scheduled event.
	for i := 0; i < 150; i++ {
		evID := fmt.Sprintf("01J0CA1CAN000000000000%04d", i)
		remID := fmt.Sprintf("01J0REMCAN000000000000%04d", i)
		starts := now.Add(-time.Hour)
		if _, err := st.CreateEvent(acmeCtx, storecal.Event{
			ID:            evID,
			Kind:          storecal.KindReminder,
			Title:         "Cancelled event",
			StartsAt:      starts,
			Timezone:      "UTC",
			Status:        storecal.StatusCancelled,
			Source:        storecal.SourceNative,
			CreatedByKind: storecal.ActorUser,
			CreatedByID:   "01J00000000000000000ACME01",
		}); err != nil {
			t.Fatalf("create cancelled event %d: %v", i, err)
		}
		if err := st.DB().Exec(`
			INSERT INTO calendar_reminders (id, account_id, event_id, occurrence_at, due_at, status)
			VALUES (?, ?, ?, ?, ?, 'pending')
		`, remID, acmeAcct, evID, starts, now.Add(-time.Duration(200-i)*time.Minute)).Error; err != nil {
			t.Fatalf("insert cancelled reminder %d: %v", i, err)
		}
	}

	// Insert 1 scheduled event with a later due_at (still <= now).
	schedID := "01J0CA1SCHED00000000000001"
	if _, err := st.CreateEvent(acmeCtx, storecal.Event{
		ID:            schedID,
		Kind:          storecal.KindReminder,
		Title:         "Active scheduled event",
		StartsAt:      now.Add(10 * time.Minute),
		Timezone:      "UTC",
		Status:        storecal.StatusScheduled,
		Source:        storecal.SourceNative,
		CreatedByKind: storecal.ActorUser,
		CreatedByID:   "01J00000000000000000ACME01",
	}); err != nil {
		t.Fatalf("create scheduled event: %v", err)
	}
	if err := st.SyncEventReminders(acmeCtx, schedID, []storecal.Reminder{{
		ID:           "01J0REMSCHED00000000000001",
		OccurrenceAt: now.Add(10 * time.Minute),
		DueAt:        now.Add(-time.Second),
	}}); err != nil {
		t.Fatalf("sync scheduled reminder: %v", err)
	}

	due, err := st.ListDueReminders(context.Background(), now, 100)
	if err != nil {
		t.Fatalf("ListDueReminders: %v", err)
	}
	if len(due) != 1 || due[0].Event.ID != schedID {
		t.Fatalf("want 1 scheduled due reminder (not starved by 150 cancelled rows), got %+v", due)
	}
}

func TestBotExists_SoftDeletedAndFailClosedOnMissingTable(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	st := openTestStore(t, fakes.NewFakeClock(now))
	acmeAcct := "01J0000000000000000000ACME"
	acmeCtx := ports.WithAccount(context.Background(), acmeAcct)
	botID := "01J0SEED0000000000000B0T99"

	if err := st.DB().Exec(`
		INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, deleted_at, timezone)
		VALUES (?, ?, 'deleted-bot', 'prompt', '{}', 'local', 'ask', 1, 1, ?, ?, 'America/Chicago')
	`, botID, acmeAcct, now, now).Error; err != nil {
		t.Fatalf("insert soft-deleted bot: %v", err)
	}

	exists, err := st.BotExists(acmeCtx, botID)
	if err != nil || exists {
		t.Fatalf("BotExists soft-deleted bot: got (%v, %v), want (false, nil)", exists, err)
	}
	tz, err := st.LookupBotTimezone(acmeCtx, botID)
	if err != nil || tz != "" {
		t.Fatalf("LookupBotTimezone soft-deleted bot: got (%q, %v), want (\"\", nil)", tz, err)
	}

	// Dropping bots table must cause BotExists to fail closed with an error (never return true).
	if err := st.DB().Exec(`DROP TABLE bots`).Error; err != nil {
		t.Fatalf("drop bots table: %v", err)
	}
	exists, err = st.BotExists(acmeCtx, botID)
	if err == nil || exists {
		t.Fatalf("BotExists with missing bots table: want (false, error), got (%v, %v)", exists, err)
	}
}

func TestStore_ReleaseReminder_EnsureEventReminders_CancelClearsWakeTrigger(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 123456789, time.UTC) // includes sub-microsecond nanos
	st := openTestStore(t, fakes.NewFakeClock(now))
	acmeCtx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	trigID := "01J0TRG0000000000000000099"

	ev, err := st.CreateEvent(acmeCtx, storecal.Event{
		ID:            "01J0CA10000000000000000055",
		Kind:          storecal.KindReminder,
		Title:         "Wake reminder",
		StartsAt:      now.Add(time.Hour),
		Timezone:      "UTC",
		Wake:          true,
		WakeTriggerID: &trigID,
		Status:        storecal.StatusScheduled,
		Source:        storecal.SourceNative,
		CreatedByKind: storecal.ActorUser,
		CreatedByID:   "01J00000000000000000ACME01",
	})
	if err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	if ev.StartsAt.Nanosecond()%1000 != 0 {
		t.Fatalf("StartsAt not truncated to microsecond: %v", ev.StartsAt)
	}

	rem := storecal.Reminder{
		ID:           "01J0REM0000000000000000055",
		OccurrenceAt: ev.StartsAt,
		DueAt:        now.Add(-time.Minute),
	}
	v1 := ev.Version
	if err := st.EnsureEventReminders(acmeCtx, ev.ID, &v1, []storecal.Reminder{rem}); err != nil {
		t.Fatalf("EnsureEventReminders first: %v", err)
	}
	// Duplicate call with ON CONFLICT DO NOTHING succeeds cleanly.
	if err := st.EnsureEventReminders(acmeCtx, ev.ID, &v1, []storecal.Reminder{rem}); err != nil {
		t.Fatalf("EnsureEventReminders duplicate: %v", err)
	}
	// Stale expectedVersion is a safe no-op and does not insert new reminders.
	staleVer := int64(99)
	if err := st.EnsureEventReminders(acmeCtx, ev.ID, &staleVer, []storecal.Reminder{{
		ID:           "01J0REM0000000000000000056",
		OccurrenceAt: ev.StartsAt.Add(24 * time.Hour),
		DueAt:        ev.StartsAt.Add(23 * time.Hour),
	}}); err != nil {
		t.Fatalf("EnsureEventReminders stale version: %v", err)
	}
	remsBefore, err := st.ListRemindersForEvent(acmeCtx, ev.ID)
	if err != nil || len(remsBefore) != 1 {
		t.Fatalf("stale EnsureEventReminders should not insert rows, got %+v err=%v", remsBefore, err)
	}

	won, err := st.ClaimReminder(acmeCtx, rem.ID, now)
	if err != nil || !won {
		t.Fatalf("ClaimReminder: won=%v err=%v", won, err)
	}
	origDue := storecal.NormalizeTS(rem.DueAt)
	requeued, err := st.ReleaseReminder(acmeCtx, rem.ID, now.Add(time.Minute), origDue.Add(15*time.Minute))
	if err != nil || !requeued {
		t.Fatalf("ReleaseReminder within grace: requeued=%v err=%v", requeued, err)
	}
	// DueAt remains immutable while NextAttemptAt is backed off to now+1m.
	remsAfterRelease, err := st.ListRemindersForEvent(acmeCtx, ev.ID)
	if err != nil || len(remsAfterRelease) != 1 ||
		!remsAfterRelease[0].DueAt.Equal(origDue) ||
		remsAfterRelease[0].NextAttemptAt == nil ||
		!remsAfterRelease[0].NextAttemptAt.Equal(storecal.NormalizeTS(now.Add(time.Minute))) {
		t.Fatalf("ReleaseReminder should keep due_at=%v immutable and set next_attempt_at=%v, got %+v err=%v",
			origDue, storecal.NormalizeTS(now.Add(time.Minute)), remsAfterRelease, err)
	}
	// SyncEventReminders & EnsureEventReminders during backoff must NOT create duplicates.
	if err := st.EnsureEventReminders(acmeCtx, ev.ID, &v1, []storecal.Reminder{{
		ID:           "01J0REM0000000000000000090",
		OccurrenceAt: rem.OccurrenceAt,
		DueAt:        rem.DueAt,
	}}); err != nil {
		t.Fatalf("EnsureEventReminders during backoff: %v", err)
	}
	if err := st.SyncEventReminders(acmeCtx, ev.ID, []storecal.Reminder{{
		ID:           "01J0REM0000000000000000091",
		OccurrenceAt: rem.OccurrenceAt,
		DueAt:        rem.DueAt,
	}}); err != nil {
		t.Fatalf("SyncEventReminders during backoff: %v", err)
	}
	remsNoDup, err := st.ListRemindersForEvent(acmeCtx, ev.ID)
	if err != nil || len(remsNoDup) != 1 {
		t.Fatalf("expected 1 deduplicated reminder row after Sync/Ensure during backoff, got %+v err=%v", remsNoDup, err)
	}
	// ListDueReminders skips backed-off row at now, includes it at now+1m.
	dueNow, err := st.ListDueReminders(acmeCtx, now, 10)
	if err != nil || len(dueNow) != 0 {
		t.Fatalf("ListDueReminders at now want 0 (backed off), got %+v err=%v", dueNow, err)
	}
	dueLater, err := st.ListDueReminders(acmeCtx, now.Add(time.Minute), 10)
	if err != nil || len(dueLater) != 1 || dueLater[0].Reminder.ID != rem.ID {
		t.Fatalf("ListDueReminders at now+1m want rem, got %+v err=%v", dueLater, err)
	}
	wonAgain, err := st.ClaimReminder(acmeCtx, rem.ID, now.Add(time.Minute))
	if err != nil || !wonAgain {
		t.Fatalf("ClaimReminder after ReleaseReminder: won=%v err=%v", wonAgain, err)
	}
	// Release past maxRetryAt expires terminally to cancelled instead of re-queueing forever.
	requeuedPast, err := st.ReleaseReminder(acmeCtx, rem.ID, origDue.Add(20*time.Minute), origDue.Add(15*time.Minute))
	if err != nil || requeuedPast {
		t.Fatalf("ReleaseReminder past grace want (false, nil), got (%v, %v)", requeuedPast, err)
	}
	remsExpired, err := st.ListRemindersForEvent(acmeCtx, ev.ID)
	if err != nil || len(remsExpired) != 1 || remsExpired[0].Status != storecal.ReminderCancelled {
		t.Fatalf("expired reminder want status=cancelled, got %+v err=%v", remsExpired, err)
	}

	cancelled, prevWake, err := st.CancelEvent(acmeCtx, ev.ID, nil)
	if err != nil {
		t.Fatalf("CancelEvent: %v", err)
	}
	if prevWake == nil || *prevWake != trigID {
		t.Fatalf("CancelEvent should atomically return prevWakeTriggerID=%q, got %v", trigID, prevWake)
	}
	if cancelled.WakeTriggerID != nil {
		t.Fatalf("CancelEvent should clear WakeTriggerID, got %q", *cancelled.WakeTriggerID)
	}
	// EnsureEventReminders on cancelled event is a safe no-op.
	if err := st.EnsureEventReminders(acmeCtx, ev.ID, nil, []storecal.Reminder{{
		ID:           "01J0REM0000000000000000057",
		OccurrenceAt: ev.StartsAt.Add(48 * time.Hour),
		DueAt:        ev.StartsAt.Add(47 * time.Hour),
	}}); err != nil {
		t.Fatalf("EnsureEventReminders on cancelled event: %v", err)
	}
	remsAfterCancel, err := st.ListRemindersForEvent(acmeCtx, ev.ID)
	if err != nil || len(remsAfterCancel) != 1 {
		t.Fatalf("EnsureEventReminders on cancelled event must not insert rows, got %+v err=%v", remsAfterCancel, err)
	}
	reloaded, err := st.GetEvent(acmeCtx, ev.ID)
	if err != nil || reloaded.WakeTriggerID != nil {
		t.Fatalf("reloaded event WakeTriggerID want nil, got %v err=%v", reloaded.WakeTriggerID, err)
	}
}
