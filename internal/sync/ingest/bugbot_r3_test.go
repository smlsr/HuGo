package ingest_test

import (
	"context"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/store/computers"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestBugbotR3_1_RunningLastActiveAtTouchNeverDropsRuntime verifies Round 3
// Finding 1 (HIGH):
//   - lifecycle.Manager.BeginRun, ViewerOpened, and Wake update
//     computers.last_active_at even while the computer is already running;
//     the billing cursor MUST NEVER advance to last_active_at across continuous
//     running time (even when last_active_at >= base + ComputeHeartbeat).
//   - Recreated computers with comp.CreatedAt > base still advance safely.
//   - True DB-only stop -> wake transitions observed via ports.Bus
//     computer.state events or an intermediate MeterRunningComputers sweep
//     never bill the stopped interval (even if an early sub-heartbeat sweep
//     runs right after wake).
func TestBugbotR3_1_RunningLastActiveAtTouchNeverDropsRuntime(t *testing.T) {
	t.Run("beginrun_viewer_wake_touch_past_base_plus_hb_preserves_all_runtime", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-active-touch",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Initial 60s window [t0, t0+60s).
		h.clock.Advance(60 * time.Second)
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("initial sweep = (%d, %v), want (1, nil)", n, err)
		}

		// Computer stays continuously running. BeginRun / ViewerOpened / Wake
		// touches computers.last_active_at to t0+135s (> base+hb = t0+120s)
		// before an unaligned global sweep arrives at t0+180s.
		touchAt := t0.Add(135 * time.Second)
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Update("last_active_at", touchAt).Error; err != nil {
			t.Fatalf("touch last_active_at: %v", err)
		}

		h.clock.Advance(120 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(180*time.Second))
		if err != nil || n != 2 {
			t.Fatalf("post-touch sweep = (%d, %v), want (2, nil) — must not drop [t0+60s, t0+135s)", n, err)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 3 {
			t.Fatalf("usage_ledger rows = %d, want 3 (60s + 60s + 60s)", len(rows))
		}
		wantStarts := []time.Time{t0, t0.Add(60 * time.Second), t0.Add(120 * time.Second)}
		var totalSecs int64
		for i, r := range rows {
			if !r.At.UTC().Equal(wantStarts[i]) {
				t.Fatalf("row[%d].At = %v, want %v", i, r.At.UTC(), wantStarts[i])
			}
			if r.Seconds != nil {
				totalSecs += *r.Seconds
			}
		}
		if totalSecs != 180 {
			t.Fatalf("total billed seconds = %d, want 180", totalSecs)
		}
	})

	t.Run("start_event_plus_last_active_at_touch_past_hb_preserves_runtime", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-start-touch",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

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
			t.Fatalf("start event: %v", err)
		}

		// BeginRun / ViewerOpened touches last_active_at at t0+90s (> t0+60s) before first sweep at t0+120s.
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Update("last_active_at", t0.Add(90*time.Second)).Error; err != nil {
			t.Fatalf("touch last_active_at: %v", err)
		}

		h.clock.Advance(120 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(120*time.Second))
		if err != nil || n != 2 {
			t.Fatalf("sweep = (%d, %v), want (2, nil) covering [t0, t0+60s) and [t0+60s, t0+120s)", n, err)
		}
	})

	t.Run("recreated_computer_created_at_after_base_bounds_cursor", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		recreatedAt := t0.Add(10 * time.Minute)
		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-recreated",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &recreatedAt,
			CreatedAt:    recreatedAt,
		}).Error; err != nil {
			t.Fatalf("seed recreated computer: %v", err)
		}

		// Prior usage window from an earlier incarnation [t0, t0+60s).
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
			Tags:           map[string]string{"transition": "heartbeat"},
		}); err != nil {
			t.Fatalf("seed prior usage: %v", err)
		}

		h.clock.Advance(11 * time.Minute)
		n, err := h.ing.MeterRunningComputers(ctx, recreatedAt.Add(60*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("sweep recreated = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 2 || !rows[1].At.UTC().Equal(recreatedAt) {
			t.Fatalf("recreated rows = %d, second start = %v, want 2 rows starting at %v", len(rows), rows[len(rows)-1].At.UTC(), recreatedAt)
		}
	})

	t.Run("lifecycle_manager_bus_stop_and_wake_without_intermediate_sweep", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx, cancel := context.WithCancel(ports.WithAccount(context.Background(), testAcctAcme))
		defer cancel()
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-bus-lifecycle",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		loopDone := make(chan error, 1)
		go func() {
			loopDone <- h.ing.RunComputeHeartbeatLoop(ctx)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for h.bus.SubscriberCount(string(gen.EventTypeComputerState)) == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if h.bus.SubscriberCount(string(gen.EventTypeComputerState)) == 0 {
			t.Fatalf("RunComputeHeartbeatLoop did not subscribe to %s", gen.EventTypeComputerState)
		}

		// Session 1: [t0, t0+60s).
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("session 1 sweep = (%d, %v), want (1, nil)", n, err)
		}

		// lifecycle.Manager sleeps at t0+60s and wakes at t0+2h+60s, publishing
		// computer.state on ports.Bus with NO intermediate MeterRunningComputers sweep.
		stopAt := t0.Add(60 * time.Second)
		wakeAt := t0.Add(2*time.Hour + 60*time.Second)
		if err := h.bus.Publish(ctx, string(gen.EventTypeComputerState), mustMarshal(t, gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			At:        stopAt,
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    testCompFly,
				State:         "stopped",
				PreviousState: "running",
				Provider:      "fly",
				Reason:        "idle_timeout",
			}),
		})); err != nil {
			t.Fatalf("publish stop on bus: %v", err)
		}
		if err := h.bus.Publish(ctx, string(gen.EventTypeComputerState), mustMarshal(t, gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			At:        wakeAt,
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    testCompFly,
				State:         "running",
				PreviousState: "stopped",
				Provider:      "fly",
				Reason:        "wake",
			}),
		})); err != nil {
			t.Fatalf("publish wake on bus: %v", err)
		}
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Updates(map[string]any{"state": "running", "last_active_at": wakeAt}).Error; err != nil {
			t.Fatalf("update computer wake in db: %v", err)
		}

		// Wait briefly for the bus subscriber goroutine to observe both events.
		time.Sleep(25 * time.Millisecond)

		n, err := h.ing.MeterRunningComputers(ctx, wakeAt.Add(60*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("session 2 sweep = (%d, %v), want (1, nil)", n, err)
		}

		cancel()
		if err := <-loopDone; err != nil {
			t.Fatalf("RunComputeHeartbeatLoop exit err: %v", err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 2 || !rows[1].At.UTC().Equal(wakeAt) {
			t.Fatalf("bus stop+wake billed %d rows (second start=%v), want 2 rows with second start=%v",
				len(rows), rows[len(rows)-1].At.UTC(), wakeAt)
		}
	})

	t.Run("observed_db_stop_persists_across_early_sub_hb_sweep_after_wake", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-early-post-wake",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("session 1 = (%d, %v), want (1, nil)", n, err)
		}

		// Stop observed by sweep at t0+120s.
		_ = h.db.Model(&computers.Computer{}).Where("id = ?", testCompFly).Update("state", "stopped").Error
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(120*time.Second)); err != nil || n != 0 {
			t.Fatalf("stopped sweep = (%d, %v), want (0, nil)", n, err)
		}

		// Wake at t0+2h, early sweep 20s later (< 60s hb) bills 0 and MUST retain stop observation.
		wakeAt := t0.Add(2 * time.Hour)
		_ = h.db.Model(&computers.Computer{}).Where("id = ?", testCompFly).
			Updates(map[string]any{"state": "running", "last_active_at": wakeAt}).Error
		if n, err := h.ing.MeterRunningComputers(ctx, wakeAt.Add(20*time.Second)); err != nil || n != 0 {
			t.Fatalf("early post-wake sweep = (%d, %v), want (0, nil)", n, err)
		}

		// Sweep at wakeAt+60s bills ONLY [wakeAt, wakeAt+60s).
		if n, err := h.ing.MeterRunningComputers(ctx, wakeAt.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("full post-wake sweep = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 2 || !rows[1].At.UTC().Equal(wakeAt) {
			t.Fatalf("rows=%d secondStart=%v, want 2 rows starting at %v", len(rows), rows[len(rows)-1].At.UTC(), wakeAt)
		}
	})
}

// TestBugbotR3_2_PostStopWakeCursorHandlesSubSecondStopClockSkewAndNilComp
// verifies Round 3 Finding 2 (MEDIUM):
//   - A wake falling within the 1s rounded-up window of a sub-second stop
//     (latestBilled.At < wakeAt < latestBilled.End) does NOT return a zero
//     cursor; it clamps the billing start to max(wakeAt, latestBilled.End) so
//     already-billed seconds are never double-billed and post-wake runtime is
//     never lost.
//   - Minor clock skew (< 1s) before latestBilled.End on a multi-second stop
//     similarly clamps cleanly to latestBilled.End.
//   - Explicit computer.state start/running/stop events with comp == nil
//     resolve cleanly from the event timestamps.
func TestBugbotR3_2_PostStopWakeCursorHandlesSubSecondStopClockSkewAndNilComp(t *testing.T) {
	t.Run("wake_within_1s_of_subsecond_rounded_stop", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-subsec-stop",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Start at t0+200ms, stop 400ms later at t0+600ms -> rounds up to 1s:
		// latestBilled.At = t0+200ms, latestBilled.End = t0+1200ms (transition="stop").
		start1 := t0.Add(200 * time.Millisecond)
		stop1 := t0.Add(600 * time.Millisecond)
		wake2 := t0.Add(900 * time.Millisecond) // strictly between stop1 (600ms) and rounded End (1200ms)!
		wantCursor := t0.Add(1200 * time.Millisecond)

		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        start1,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        stop1,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
				},
			},
		}); err != nil {
			t.Fatalf("sub-second start+stop: %v", err)
		}

		// Wake via DB (lifecycle.Manager.Wake) at t0+900ms — inside the rounded [200ms, 1200ms] stop window.
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Updates(map[string]any{"state": "running", "last_active_at": wake2}).Error; err != nil {
			t.Fatalf("db wake: %v", err)
		}

		// Sweep at t0+62s -> must bill [t0+1200ms, t0+61200ms) (60s), NEVER return zero cursor!
		h.clock.Advance(62 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(62*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("post-subsecond-stop sweep = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 2 {
			t.Fatalf("usage_ledger rows = %d, want 2 (1s sub-sec stop + 60s post-wake)", len(rows))
		}
		if !rows[1].At.UTC().Equal(wantCursor) {
			t.Fatalf("post-wake window start = %v, want clamped %v (latestBilled.End)", rows[1].At.UTC(), wantCursor)
		}
		if rows[1].Seconds == nil || *rows[1].Seconds != 60 {
			t.Fatalf("post-wake seconds = %v, want 60", rows[1].Seconds)
		}
	})

	t.Run("wake_within_1s_of_ledger_stop_row_without_device_events", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		start1 := t0.Add(200 * time.Millisecond)
		wake2 := t0.Add(900 * time.Millisecond)
		wantCursor := t0.Add(1200 * time.Millisecond)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-ledger-subsec-stop",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &wake2,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Seed only a 1s sub-second "stop" row in usage_ledger [t0+200ms, t0+1200ms).
		if _, err := h.usageMeter.Record(ctx, ports.UsageRecord{
			AccountID:      testAcctAcme,
			IdempotencyKey: meter.ComputeIdempotencyKey(testCompFly, start1),
			At:             start1,
			Kind:           ports.UsageKindComputer,
			CallKind:       ports.CallKindResource,
			HostedBy:       ports.HostedByHugoCloud,
			Provider:       "fly",
			Model:          "compute:fly:standard",
			SKU:            "compute:fly:standard",
			UnitKind:       ports.UsageUnitSecond,
			Quantity:       1,
			Seconds:        1,
			ComputerID:     testCompFly,
			Outcome:        ports.UsageOutcomeOK,
			Tags:           map[string]string{"transition": "stop"},
		}); err != nil {
			t.Fatalf("seed stop row: %v", err)
		}

		h.clock.Advance(62 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(62*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("sweep after ledger sub-second stop = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 2 || !rows[1].At.UTC().Equal(wantCursor) {
			t.Fatalf("rows=%d secondStart=%v, want 2 rows with second start %v", len(rows), rows[len(rows)-1].At.UTC(), wantCursor)
		}
	})

	t.Run("wake_with_minor_clock_skew_before_multi_second_stop_end", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		wakeSkew := t0.Add(59*time.Second + 500*time.Millisecond) // 500ms clock skew before latestBilled.End = t0+60s
		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-skew-wake",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &wakeSkew,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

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
			t.Fatalf("seed stop row: %v", err)
		}

		h.clock.Advance(120 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(120*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("skewed wake sweep = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 2 || !rows[1].At.UTC().Equal(t0.Add(60*time.Second)) {
			t.Fatalf("rows=%d secondStart=%v, want clamped %v", len(rows), rows[len(rows)-1].At.UTC(), t0.Add(60*time.Second))
		}
	})

	t.Run("comp_nil_explicit_computer_state_subsecond_stop_then_wake", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		// Intentionally DO NOT create a row in computers (comp == nil path!).
		orphanComp := "01J0000000000000000ORPHAN1"
		start1 := t0.Add(200 * time.Millisecond)
		stop1 := t0.Add(600 * time.Millisecond)
		wake2 := t0.Add(900 * time.Millisecond)
		hb2 := t0.Add(62 * time.Second)
		stop2 := t0.Add(75 * time.Second)
		wantPostWakeStart := t0.Add(1200 * time.Millisecond)

		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        start1,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: orphanComp, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        stop1,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: orphanComp, State: "stopped", PreviousState: "running", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        wake2,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: orphanComp, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
			},
		}); err != nil {
			t.Fatalf("orphan start/stop/wake: %v", err)
		}

		// Bare running event at t0+62s (no previous_state, comp == nil) -> bills [t0+1200ms, t0+61200ms).
		h.clock.Advance(62 * time.Second)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       4,
				Fence:     1,
				At:        hb2,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: orphanComp, State: "running", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("orphan post-wake running event: %v", err)
		}

		// Terminal stop at t0+75s (comp == nil) -> bills remainder [t0+61200ms, t0+75000ms) = 13s.
		h.clock.Advance(13 * time.Second)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       5,
				Fence:     1,
				At:        stop2,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: orphanComp, State: "stopped", PreviousState: "running", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("orphan final stop: %v", err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, orphanComp).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 3 {
			t.Fatalf("orphan usage_ledger rows = %d, want 3 (1s + 60s + 13s)", len(rows))
		}
		if !rows[1].At.UTC().Equal(wantPostWakeStart) {
			t.Fatalf("orphan post-wake start = %v, want %v", rows[1].At.UTC(), wantPostWakeStart)
		}
		wantSecs := []int64{1, 60, 13}
		for i, r := range rows {
			got := int64(0)
			if r.Seconds != nil {
				got = *r.Seconds
			}
			if got != wantSecs[i] {
				t.Fatalf("orphan row[%d] seconds = %d, want %d", i, got, wantSecs[i])
			}
		}
	})

	t.Run("prior_start_event_before_ledger_stop_falls_back_to_post_stop_db_wake", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-prior-start-ledger-stop",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Session 1 start/stop/start in device_events, then a ledger-only stop row for Session 2.
		s2Start := t0.Add(5 * time.Minute)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        t0,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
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
					At:        s2Start,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
			},
		}); err != nil {
			t.Fatalf("seed session 1+2 events: %v", err)
		}

		// Ledger stop row closes Session 2 [t0+5m, t0+6m) with no device_events stop.
		if _, err := h.usageMeter.Record(ctx, ports.UsageRecord{
			AccountID:      testAcctAcme,
			IdempotencyKey: meter.ComputeIdempotencyKey(testCompFly, s2Start),
			At:             s2Start,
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
			t.Fatalf("seed session 2 ledger stop: %v", err)
		}

		// Without any post-stop wake (last_active_at still s2Start), sweep MUST emit 0.
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(8*time.Minute)); err != nil || n != 0 {
			t.Fatalf("pre-wake sweep = (%d, %v), want (0, nil)", n, err)
		}

		// Now DB wakes at t0+10m -> must fall back to compActive (t0+10m) and bill [t0+10m, t0+11m).
		wake3 := t0.Add(10 * time.Minute)
		_ = h.db.Model(&computers.Computer{}).Where("id = ?", testCompFly).
			Updates(map[string]any{"state": "running", "last_active_at": wake3}).Error
		if n, err := h.ing.MeterRunningComputers(ctx, wake3.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("post-db-wake sweep = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 3 || !rows[2].At.UTC().Equal(wake3) {
			t.Fatalf("rows=%d lastStart=%v, want 3 rows with last start %v", len(rows), rows[len(rows)-1].At.UTC(), wake3)
		}
	})
}

// TestBugbotR3_3_BareRunningStateEventPreservesDeferredCursor verifies Round 3
// Finding 3 (MEDIUM):
//   - Standard gen.ComputerStateEvent (no heartbeat field, empty previous_state)
//     on an already-running computer MUST NOT be classified as "start" or advance
//     the billing cursor past deferred sub-ComputeHeartbeat runtime.
//   - The FIRST bare state="running" event after a non-running state IS
//     classified as "start", while subsequent bare "running" events preserve the
//     deferred cursor.
func TestBugbotR3_3_BareRunningStateEventPreservesDeferredCursor(t *testing.T) {
	t.Run("bare_running_events_while_already_running_preserve_deferred_runtime", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-bare-running",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Start at t0, then emit two standard gen.ComputerStateEvent{State: "running"}
		// events with empty PreviousState at t0+25s and t0+45s (< 60s hb).
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        t0,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        t0.Add(25 * time.Second),
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        t0.Add(45 * time.Second),
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", Provider: "fly"}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest start + bare running events: %v", err)
		}

		// Sweep at t0+60s MUST bill [t0, t0+60s) — bare running events at +25s/+45s must not reset cursor!
		h.clock.Advance(60 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("MeterRunningComputers(t0+60s) = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 1 || !rows[0].At.UTC().Equal(t0) {
			t.Fatalf("usage rows=%d start=%v, want 1 row starting at %v", len(rows), rows[0].At.UTC(), t0)
		}
		if rows[0].Seconds == nil || *rows[0].Seconds != 60 {
			t.Fatalf("usage seconds=%v, want 60", rows[0].Seconds)
		}
	})

	t.Run("first_bare_running_after_stop_starts_session_and_second_preserves_cursor", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-bare-after-stop",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Session 1: start at t0, bill [t0, t0+60s), stop on exact boundary t0+60s (secs == 0).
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
			t.Fatalf("start 1: %v", err)
		}
		h.clock.Advance(60 * time.Second)
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("session 1 sweep = (%d, %v), want (1, nil)", n, err)
		}

		// Stop at t0+60s, then FIRST bare running at t0+120s (wake!), then SECOND bare running at t0+145s (25s < hb).
		wake2 := t0.Add(120 * time.Second)
		h.clock.Advance(85 * time.Second)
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
					At:        wake2,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       4,
					Fence:     1,
					At:        wake2.Add(25 * time.Second),
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", Provider: "fly"}),
				},
			},
		}); err != nil {
			t.Fatalf("stop + bare wake + bare running: %v", err)
		}

		// Sweep at wake2+60s = t0+180s MUST bill [t0+120s, t0+180s) (60s):
		// neither billing stopped [t0+60s, t0+120s) nor dropping deferred [t0+120s, t0+145s).
		h.clock.Advance(35 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, wake2.Add(60*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("session 2 sweep = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 2 || !rows[1].At.UTC().Equal(wake2) {
			t.Fatalf("rows=%d secondStart=%v, want 2 rows with second start=%v", len(rows), rows[len(rows)-1].At.UTC(), wake2)
		}
	})

	t.Run("bare_running_on_already_running_db_computer_without_prior_events", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-db-running-bare",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Bare state="running" event arrives at t0+30s with no preceding stop event.
		h.clock.Advance(30 * time.Second)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        t0.Add(30 * time.Second),
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("ingest bare running: %v", err)
		}

		// Sweep at t0+60s MUST bill [t0, t0+60s) (not jump to t0+30s!).
		h.clock.Advance(30 * time.Second)
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("sweep = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error
		if len(rows) != 1 || !rows[0].At.UTC().Equal(t0) {
			t.Fatalf("rows=%d start=%v, want 1 row starting at %v", len(rows), rows[0].At.UTC(), t0)
		}
	})
}
