package ingest_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/routines"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestBugbotR2_1_ComputeCursorNeverBillsAcrossStoppedIntervals verifies
// Round 2 Finding 1 (HIGH):
//   - DB-only stop+wake via lifecycle.Manager (no device_events, no usage_ledger
//     "stop" row) bounds the cursor forward to computers.last_active_at and
//     never bills the stopped interval.
//   - Zero-second stops on a heartbeat boundary or with slight clock skew
//     before latestBilled.End stop billing and do not charge across sleep.
//   - Wake events with previous_state != "running" and heartbeat: true are
//     recognized as start transitions by the lifecycle scanner.
//   - A usage_ledger "stop" row without a subsequent wake never falls through
//     to latestBilled.End.
func TestBugbotR2_1_ComputeCursorNeverBillsAcrossStoppedIntervals(t *testing.T) {
	t.Run("db_only_stop_and_wake_without_events_or_stop_row", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-db-lifecycle",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Session 1: 60s active runtime metered via periodic heartbeat.
		h.clock.Advance(60 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("session 1 MeterRunningComputers = (%d, %v), want (1, nil)", n, err)
		}

		// Companion stops in DB (lifecycle.Manager sleep — no device_events, no stop usage_ledger row)
		// and stays stopped for 2 hours while the periodic heartbeat loop runs.
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Update("state", "stopped").Error; err != nil {
			t.Fatalf("stop computer in db: %v", err)
		}
		h.clock.Advance(60 * time.Second)
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(120*time.Second)); err != nil || n != 0 {
			t.Fatalf("stopped sweep MeterRunningComputers = (%d, %v), want (0, nil)", n, err)
		}

		// Companion wakes 2 hours later via lifecycle.Manager.Wake() updating state + last_active_at.
		wakeAt := t0.Add(2*time.Hour + 60*time.Second)
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Updates(map[string]any{
				"state":          "running",
				"last_active_at": wakeAt,
			}).Error; err != nil {
			t.Fatalf("wake computer in db: %v", err)
		}

		// Session 2: 60s after wake -> must bill ONLY [wakeAt, wakeAt+60s), NEVER the 2h sleep!
		sweep2At := wakeAt.Add(60 * time.Second)
		h.clock.Advance(2 * time.Hour)
		n, err = h.ing.MeterRunningComputers(ctx, sweep2At)
		if err != nil || n != 1 {
			t.Fatalf("session 2 MeterRunningComputers = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		var totalSecs, totalBilled int64
		for _, r := range rows {
			if r.Seconds != nil {
				totalSecs += *r.Seconds
			}
			totalBilled += r.BilledCostMicros
		}
		if len(rows) != 2 || totalSecs != 120 || totalBilled != 120*30 {
			t.Fatalf("db-only stop+wake billed rows=%d secs=%d micros=%d, want 2 rows / 120s / 3600 micros",
				len(rows), totalSecs, totalBilled)
		}
		if !rows[1].At.UTC().Equal(wakeAt) {
			t.Fatalf("session 2 window start = %v, want %v", rows[1].At.UTC(), wakeAt)
		}
	})

	t.Run("zero_second_stop_with_clock_skew_and_short_stop_never_bills_sleep", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-skew-stop",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Start at t0.
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        t0,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("start: %v", err)
		}

		// Meter [t0, t0+60s).
		h.clock.Advance(60 * time.Second)
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("meter 60s = (%d, %v), want (1, nil)", n, err)
		}

		// Stop arrives at t0+58s (2s clock skew BEFORE latestBilled.End = t0+60s -> secs == 0!).
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       2,
				Fence:     1,
				At:        t0.Add(58 * time.Second),
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("skewed stop: %v", err)
		}

		// Wake 25s later (even < 60s hb!) via DB-only lifecycle.Manager.Wake() at t0+85s.
		wakeAt := t0.Add(85 * time.Second)
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Updates(map[string]any{
				"state":          "running",
				"last_active_at": wakeAt,
			}).Error; err != nil {
			t.Fatalf("db wake: %v", err)
		}

		// Sweep at wakeAt+60s = t0+145s -> must bill ONLY [t0+85s, t0+145s), never [t0+60s, t0+85s).
		h.clock.Advance(85 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, wakeAt.Add(60*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("post-skew-stop MeterRunningComputers = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 2 {
			t.Fatalf("usage_ledger rows = %d, want 2", len(rows))
		}
		if !rows[1].At.UTC().Equal(wakeAt) {
			t.Fatalf("second window start = %v, want %v (must not bill stopped [t0+60s, t0+85s))", rows[1].At.UTC(), wakeAt)
		}
	})

	t.Run("wake_event_with_heartbeat_true_and_previous_state_stopped", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-wake-hb-true",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Start at t0, bill 60s via MeterRunningComputers, stop on exact boundary t0+60s (secs == 0).
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        t0,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("start: %v", err)
		}
		h.clock.Advance(60 * time.Second)
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("meter 60s = (%d, %v), want (1, nil)", n, err)
		}

		// Exact boundary stop at t0+60s (0s), then wake at t0+90s carrying heartbeat=true AND previous_state="stopped".
		wakeAt := t0.Add(90 * time.Second)
		h.clock.Advance(30 * time.Second)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        t0.Add(60 * time.Second),
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        wakeAt,
					Data: mustMarshal(t, map[string]any{
						"computer_id":    testCompFly,
						"state":          "running",
						"previous_state": "stopped",
						"provider":       "fly",
						"heartbeat":      true,
					}),
				},
			},
		}); err != nil {
			t.Fatalf("stop + wake(heartbeat=true): %v", err)
		}

		// 60s after wake -> heartbeat at wakeAt+60s must bill ONLY [wakeAt, wakeAt+60s).
		h.clock.Advance(60 * time.Second)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       4,
				Fence:     1,
				At:        wakeAt.Add(60 * time.Second),
				Data: mustMarshal(t, map[string]any{
					"computer_id": testCompFly,
					"state":       "running",
					"provider":    "fly",
					"heartbeat":   true,
				}),
			}},
		}); err != nil {
			t.Fatalf("post-wake heartbeat: %v", err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		var totalSecs int64
		for _, r := range rows {
			if r.Seconds != nil {
				totalSecs += *r.Seconds
			}
		}
		if len(rows) != 2 || totalSecs != 120 {
			t.Fatalf("usage rows=%d totalSecs=%d, want 2 rows / 120s", len(rows), totalSecs)
		}
		if !rows[1].At.UTC().Equal(wakeAt) {
			t.Fatalf("post-wake window start = %v, want %v", rows[1].At.UTC(), wakeAt)
		}
	})

	t.Run("usage_ledger_stop_row_without_subsequent_wake_never_bills", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-stop-no-wake",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Record a prior "stop" row in usage_ledger ending at t0+60s while last_active_at remains t0.
		if _, err := h.usageMeter.Record(ctx, ports.UsageRecord{
			AccountID:      testAcctAcme,
			IdempotencyKey: meter.ComputeIdempotencyKey(testCompFly, t0),
			At:             t0,
			Kind:           ports.UsageKindComputer,
			CallKind:       ports.CallKindResource,
			HostedBy:       ports.HostedByHugoCloud,
			Provider:       "fly",
			Model:          "compute:fly:standard",
			SKU:            "compute:fly:standard",
			UnitKind:       ports.UsageUnitSecond,
			Quantity:       60,
			Seconds:        60,
			ComputerID:     testCompFly,
			Outcome:        ports.UsageOutcomeOK,
			Tags:           map[string]string{"transition": "stop"},
		}); err != nil {
			t.Fatalf("seed stop usage row: %v", err)
		}

		// MeterRunningComputers must NOT fall through to latestBilled.End when no wake happened after stop.
		h.clock.Advance(3 * time.Minute)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(3*time.Minute))
		if err != nil {
			t.Fatalf("MeterRunningComputers: %v", err)
		}
		if n != 0 {
			t.Fatalf("MeterRunningComputers emitted %d windows after stop with no wake, want 0", n)
		}
	})
}

// TestBugbotR2_2_RunningStateEventsEmitAlignedNonCollidingWindows verifies
// Round 2 Finding 2 (MEDIUM): implicit running->running events without
// WindowStart/Seconds slice strictly into complete ComputeHeartbeat windows
// (never rounding sub-second intervals up to 1s or emitting partial windows
// that collide with MeterRunningComputers on RFC3339 idempotency keys).
func TestBugbotR2_2_RunningStateEventsEmitAlignedNonCollidingWindows(t *testing.T) {
	h := newTestHarness(t, true)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	t0 := h.clock.Now().UTC().Truncate(time.Second)

	if err := h.db.Create(&computers.Computer{
		ID:        testCompFly,
		AccountID: testAcctAcme,
		Name:      "fly-aligned",
		Provider:  "fly",
		Size:      "standard",
		State:     "stopped",
		Role:      "companion",
		CreatedAt: t0,
	}).Error; err != nil {
		t.Fatalf("seed computer: %v", err)
	}

	// 1. Start at t0.
	if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       1,
			Fence:     1,
			At:        t0,
			Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
		}},
	}); err != nil {
		t.Fatalf("start: %v", err)
	}

	// 2. Burst of sub-second and partial-minute running->running events (< 60s hb).
	burstOffsets := []time.Duration{
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		15 * time.Second,
		45 * time.Second,
	}
	burstEvents := make([]gen.EventEnvelope, 0, len(burstOffsets))
	for i, off := range burstOffsets {
		burstEvents = append(burstEvents, gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       int64(2 + i),
			Fence:     1,
			At:        t0.Add(off),
			Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "running", Provider: "fly"}),
		})
	}
	if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events:   burstEvents,
	}); err != nil {
		t.Fatalf("sub-interval burst: %v", err)
	}

	var cnt int64
	_ = h.db.Table("usage_ledger").Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).Count(&cnt).Error
	if cnt != 0 {
		t.Fatalf("sub-interval running events created %d usage_ledger rows, want 0", cnt)
	}

	// 3. MeterRunningComputers at t0+60s emits the full 60s window [t0, t0+60s) with zero key collision.
	h.clock.Advance(60 * time.Second)
	n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second))
	if err != nil || n != 1 {
		t.Fatalf("MeterRunningComputers(t0+60s) = (%d, %v), want (1, nil)", n, err)
	}

	// 4. Implicit running->running event at t0+200s (140s past cursor t0+60s) slices into
	//    TWO complete 60s windows [t0+60s, t0+120s) and [t0+120s, t0+180s), leaving 20s remainder.
	h.clock.Advance(140 * time.Second)
	if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       10,
			Fence:     1,
			At:        t0.Add(200 * time.Second),
			Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "running", Provider: "fly"}),
		}},
	}); err != nil {
		t.Fatalf("multi-window heartbeat: %v", err)
	}

	// Repeating MeterRunningComputers at t0+200s must emit 0 duplicate/colliding windows.
	if n2, err := h.ing.MeterRunningComputers(ctx, t0.Add(200*time.Second)); err != nil || n2 != 0 {
		t.Fatalf("MeterRunningComputers(t0+200s) = (%d, %v), want (0, nil)", n2, err)
	}

	// 5. Terminal stop at t0+205s bills the exact 25s remainder [t0+180s, t0+205s).
	h.clock.Advance(5 * time.Second)
	if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       11,
			Fence:     1,
			At:        t0.Add(205 * time.Second),
			Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
		}},
	}); err != nil {
		t.Fatalf("terminal stop: %v", err)
	}

	var rows []meter.UsageLedgerRow
	_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
		Order("at ASC").Find(&rows).Error
	if len(rows) != 4 {
		t.Fatalf("usage_ledger rows = %d, want 4 (60s + 60s + 60s + 25s)", len(rows))
	}
	wantSecs := []int64{60, 60, 60, 25}
	var totalSecs int64
	for i, r := range rows {
		got := int64(0)
		if r.Seconds != nil {
			got = *r.Seconds
		}
		if got != wantSecs[i] {
			t.Fatalf("row[%d] seconds = %d, want %d", i, got, wantSecs[i])
		}
		totalSecs += got
	}
	if totalSecs != 205 {
		t.Fatalf("total billed seconds = %d, want 205", totalSecs)
	}
}

// TestBugbotR2_3_BoundedDeviceEventsScanForLifecycleCursor verifies
// Round 2 Finding 3 (MEDIUM): findLatestComputerLifecycleEventTx applies a
// received_at lower bound, breaks immediately once the latest matching
// lifecycle event is found on a descending page, and caps total pages scanned
// even when thousands of other computers' events exist.
func TestBugbotR2_3_BoundedDeviceEventsScanForLifecycleCursor(t *testing.T) {
	h := newTestHarness(t, true)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	t0 := h.clock.Now().UTC().Truncate(time.Second)

	if err := h.db.Create(&computers.Computer{
		ID:           testCompFly,
		AccountID:    testAcctAcme,
		Name:         "fly-bounded-scan",
		Provider:     "fly",
		Size:         "standard",
		State:        "running",
		Role:         "companion",
		LastActiveAt: &t0,
		CreatedAt:    t0,
	}).Error; err != nil {
		t.Fatalf("seed computer: %v", err)
	}

	// Record one prior usage window [t0+19m, t0+20m) so latestBilled.At = t0+19m.
	priorAt := t0.Add(19 * time.Minute)
	if _, err := h.usageMeter.Record(ctx, ports.UsageRecord{
		AccountID:      testAcctAcme,
		IdempotencyKey: meter.ComputeIdempotencyKey(testCompFly, priorAt),
		At:             priorAt,
		Kind:           ports.UsageKindComputer,
		CallKind:       ports.CallKindResource,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "fly",
		Model:          "compute:fly:standard",
		SKU:            "compute:fly:standard",
		UnitKind:       ports.UsageUnitSecond,
		Quantity:       60,
		Seconds:        60,
		ComputerID:     testCompFly,
		Outcome:        ports.UsageOutcomeOK,
		Tags:           map[string]string{"transition": "heartbeat"},
	}); err != nil {
		t.Fatalf("seed prior usage: %v", err)
	}

	// Seed 350 historical computer.state rows for another computer well before lowerBound,
	// plus 250 recent rows for another computer inside lowerBound, plus 1 newest start event
	// for testCompFly on page 1.
	otherCompID := "01J0000000000000000OTHER01"
	bulk := make([]devices.DeviceEvent, 0, 601)
	seq := int64(1)
	for i := 0; i < 350; i++ {
		at := t0.Add(-2*time.Hour + time.Duration(i)*time.Second)
		env := gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       seq,
			Fence:     1,
			At:        at,
			Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: otherCompID, State: "running", PreviousState: "stopped", Provider: "fly"}),
		}
		bulk = append(bulk, devices.DeviceEvent{
			DeviceID:   testDev1,
			Seq:        seq,
			AccountID:  testAcctAcme,
			Fence:      1,
			Type:       string(gen.EventTypeComputerState),
			Payload:    devices.JSONB(mustMarshal(t, env)),
			ReceivedAt: at,
		})
		seq++
	}
	for i := 0; i < 250; i++ {
		at := t0.Add(15*time.Minute + time.Duration(i)*time.Second)
		env := gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       seq,
			Fence:     1,
			At:        at,
			Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: otherCompID, State: "running", PreviousState: "stopped", Provider: "fly"}),
		}
		bulk = append(bulk, devices.DeviceEvent{
			DeviceID:   testDev1,
			Seq:        seq,
			AccountID:  testAcctAcme,
			Fence:      1,
			Type:       string(gen.EventTypeComputerState),
			Payload:    devices.JSONB(mustMarshal(t, env)),
			ReceivedAt: at,
		})
		seq++
	}
	// Latest event on page 1 belongs to testCompFly (start at t0+20m10s).
	latestStart := t0.Add(20*time.Minute + 10*time.Second)
	envLatest := gen.EventEnvelope{
		Type:      string(gen.EventTypeComputerState),
		AccountID: testAcctAcme,
		DeviceID:  testDev1,
		Seq:       seq,
		Fence:     1,
		At:        latestStart,
		Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
	}
	bulk = append(bulk, devices.DeviceEvent{
		DeviceID:   testDev1,
		Seq:        seq,
		AccountID:  testAcctAcme,
		Fence:      1,
		Type:       string(gen.EventTypeComputerState),
		Payload:    devices.JSONB(mustMarshal(t, envLatest)),
		ReceivedAt: latestStart,
	})
	if err := h.db.CreateInBatches(&bulk, 100).Error; err != nil {
		t.Fatalf("seed bulk device_events: %v", err)
	}

	// Instrument GORM SELECT queries on device_events to verify early break + lower bound.
	var devEventQueries atomic.Int64
	var sawReceivedAtBound atomic.Bool
	if err := h.db.Callback().Query().After("gorm:query").Register("test:count_device_events_queries", func(tx *gorm.DB) {
		if tx.Statement == nil {
			return
		}
		sqlStr := strings.ToLower(tx.Statement.SQL.String())
		if strings.Contains(sqlStr, "device_events") {
			devEventQueries.Add(1)
			if strings.Contains(sqlStr, "received_at >=") {
				sawReceivedAtBound.Store(true)
			}
		}
	}); err != nil {
		t.Fatalf("register gorm query callback: %v", err)
	}
	defer func() { _ = h.db.Callback().Query().Remove("test:count_device_events_queries") }()

	// Sweep at latestStart+60s: match is on page 1 -> MUST execute ONLY 1 device_events query!
	h.clock.Advance(21*time.Minute + 10*time.Second)
	n, err := h.ing.MeterRunningComputers(ctx, latestStart.Add(60*time.Second))
	if err != nil || n != 1 {
		t.Fatalf("MeterRunningComputers = (%d, %v), want (1, nil)", n, err)
	}
	if q := devEventQueries.Load(); q != 1 {
		t.Fatalf("device_events queries = %d, want 1 (early break on first matching page)", q)
	}
	if !sawReceivedAtBound.Load() {
		t.Fatalf("expected SQL query on device_events to include received_at >= lower bound")
	}

	// Second check: add 1,300 more recent events for otherCompID and meter a computer
	// with zero lifecycle events -> scan MUST remain strictly capped (<= 10 pages).
	unmatchedComp := "01J0000000000000000NOCOMP1"
	compCreated := latestStart
	if err := h.db.Create(&computers.Computer{
		ID:           unmatchedComp,
		AccountID:    testAcctAcme,
		Name:         "fly-no-events",
		Provider:     "fly",
		Size:         "standard",
		State:        "running",
		Role:         "companion",
		LastActiveAt: &compCreated,
		CreatedAt:    compCreated,
	}).Error; err != nil {
		t.Fatalf("seed unmatched computer: %v", err)
	}

	extra := make([]devices.DeviceEvent, 0, 1300)
	for i := 0; i < 1300; i++ {
		seq++
		at := latestStart.Add(time.Duration(i+1) * time.Millisecond)
		env := gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       seq,
			Fence:     1,
			At:        at,
			Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: otherCompID, State: "running", PreviousState: "running", Provider: "fly"}),
		}
		extra = append(extra, devices.DeviceEvent{
			DeviceID:   testDev1,
			Seq:        seq,
			AccountID:  testAcctAcme,
			Fence:      1,
			Type:       string(gen.EventTypeComputerState),
			Payload:    devices.JSONB(mustMarshal(t, env)),
			ReceivedAt: at,
		})
	}
	if err := h.db.CreateInBatches(&extra, 200).Error; err != nil {
		t.Fatalf("seed extra device_events: %v", err)
	}

	// Stop testCompFly so only unmatchedComp is scanned.
	_ = h.db.Model(&computers.Computer{}).Where("id = ?", testCompFly).Update("state", "stopped").Error
	devEventQueries.Store(0)

	if n, err := h.ing.MeterRunningComputers(ctx, latestStart.Add(60*time.Second)); err != nil || n != 1 {
		t.Fatalf("MeterRunningComputers(unmatchedComp) = (%d, %v), want (1, nil)", n, err)
	}
	if q := devEventQueries.Load(); q > 10 {
		t.Fatalf("unbounded scan detected: device_events queries = %d, want <= 10", q)
	}
}

// TestBugbotR2_4_RoutineProjectionPreservesAllTerminalRunStatuses verifies
// Round 2 Finding 4 (MEDIUM): out-of-order routine.fired and routine.paused
// events NEVER overwrite terminal routine_runs statuses including
// no_changes, coalesced, skipped_late, done, failed, cancelled, skipped, and
// interrupted.
func TestBugbotR2_4_RoutineProjectionPreservesAllTerminalRunStatuses(t *testing.T) {
	h := newTestHarness(t, true)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	t0 := h.clock.Now().UTC().Truncate(time.Second)

	rtnID := "01J0000000000000000RTNR201"
	if err := h.db.Create(&routines.Routine{
		ID:            rtnID,
		AccountID:     testAcctAcme,
		BotID:         testBotAtlas,
		Name:          "r2-terminal-routine",
		Instruction:   "check status",
		Enabled:       true,
		RememberItems: true,
		Retry:         "none",
		Version:       1,
	}).Error; err != nil {
		t.Fatalf("seed routine: %v", err)
	}

	// Verify every canonical fire.RunStatus terminal value plus "interrupted".
	terminalStatuses := []string{
		string(fire.StatusNoChanges),
		string(fire.StatusCoalesced),
		string(fire.StatusSkippedLate),
		string(fire.StatusDone),
		string(fire.StatusFailed),
		string(fire.StatusCancelled),
		string(fire.StatusSkipped),
		"interrupted",
	}

	seq := int64(1)
	for i, termStatus := range terminalStatuses {
		fireID := fmt.Sprintf("fire-r2-%02d-%s", i, termStatus)
		triggerID := fmt.Sprintf("01J0000000000000000TRG%04d", i)
		schedAt := t0.Add(time.Duration(i) * time.Minute)

		// Batch 1 (gap batch): routine.run.finished arrives BEFORE routine.fired.
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeRoutineRunFinished),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       seq + 1,
				Fence:     1,
				At:        schedAt.Add(15 * time.Second),
				BotID:     testBotAtlas,
				Data: mustMarshal(t, gen.RoutineRunFinishedEvent{
					FireID:    fireID,
					RoutineID: rtnID,
					Status:    termStatus,
				}),
			}},
		}); err != nil {
			t.Fatalf("[%s] ingest routine.run.finished: %v", termStatus, err)
		}

		// Batch 2: late routine.fired (status=running) AND routine.paused (status=paused).
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeRoutineFired),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       seq,
					Fence:     1,
					At:        schedAt,
					BotID:     testBotAtlas,
					Data: mustMarshal(t, gen.RoutineFiredEvent{
						FireID:      fireID,
						RoutineID:   rtnID,
						TriggerID:   triggerID,
						ScheduledAt: schedAt.Format(time.RFC3339),
						Status:      "running",
					}),
				},
				{
					Type:      string(gen.EventTypeRoutinePaused),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       seq + 2,
					Fence:     1,
					At:        schedAt.Add(20 * time.Second),
					BotID:     testBotAtlas,
					Data: mustMarshal(t, gen.RoutinePausedEvent{
						FireID:    fireID,
						RoutineID: rtnID,
						Status:    "paused",
					}),
				},
			},
		}); err != nil {
			t.Fatalf("[%s] ingest late routine.fired + routine.paused: %v", termStatus, err)
		}

		var got routines.RoutineRun
		if err := h.db.Where("fire_id = ? AND account_id = ?", fireID, testAcctAcme).Take(&got).Error; err != nil {
			t.Fatalf("[%s] load routine_run: %v", termStatus, err)
		}
		if got.Status != termStatus {
			t.Fatalf("[%s] routine_runs.status = %q after late routine.fired/paused, want preserved %q",
				termStatus, got.Status, termStatus)
		}
		if strings.TrimRight(got.TriggerID, " ") != triggerID {
			t.Fatalf("[%s] trigger_id = %q, want backfilled %q", termStatus, got.TriggerID, triggerID)
		}
		seq += 3
	}
}
