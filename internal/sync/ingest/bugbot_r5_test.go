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

// TestBugbotR5_1_WakeTransitionNeverCoexistsWithStopAndFastStopCloses verifies
// Round 5 Finding 1 (HIGH):
//   - Stamping a post-stop wake sets transition="wake", wake_at=wakeAt, and
//     clears stop_at (never leaving transition="stop" alongside a live wake_at).
//   - A newer explicit wake while open advances wake_at; duplicates/older wakes
//     are ignored.
//   - closeComputeSessionTx closes a woken session even when stopAt <= L.End
//     (e.g., sub-second wake+stop inside a rounded 1s window), clearing wake_at
//     and stamping transition="stop", stop_at=stopAt, while still rejecting
//     stale stops predating wake_at.
//   - MeterRunningComputers closes non-running computers whose latest ledger
//     row is in transition="wake" (reopened) without adding extra rows.
func TestBugbotR5_1_WakeTransitionNeverCoexistsWithStopAndFastStopCloses(t *testing.T) {
	t.Run("wake_sets_transition_wake_and_fast_stop_before_ledger_end_closes_session", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-r5-wake-fast-stop",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Session 1: start at +200ms, stop at +600ms -> bills [200ms, 1200ms)
		// (1s sub-second floor; L.End = t0+1200ms, transition="stop", stop_at=t0+600ms).
		start1 := t0.Add(200 * time.Millisecond)
		stop1 := t0.Add(600 * time.Millisecond)
		wake1 := t0.Add(900 * time.Millisecond)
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
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        wake1,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest start1+stop1+wake1: %v", err)
		}

		// Assert transition="wake", wake_at=wake1, stop_at="" (never stop+wake_at together).
		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("usage_ledger rows = %d, want 1", len(rows))
		}
		tags := parseLedgerTags(t, rows[0].Tags)
		if tags["transition"] != "wake" || tags["stop_at"] != "" || tags["wake_at"] != wake1.Format(time.RFC3339Nano) {
			t.Fatalf("after wake1 tags = %v, want transition=wake stop_at=\"\" wake_at=%s", tags, wake1.Format(time.RFC3339Nano))
		}

		// Stale stop at +800ms (< wake1 = +900ms) MUST be ignored (keeps wake live).
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       4,
				Fence:     1,
				At:        t0.Add(800 * time.Millisecond),
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("ingest stale stop +800ms: %v", err)
		}
		var latest meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at DESC, id DESC").Limit(1).Take(&latest).Error; err != nil {
			t.Fatalf("reload latest row: %v", err)
		}
		tags = parseLedgerTags(t, latest.Tags)
		if tags["transition"] != "wake" || tags["wake_at"] != wake1.Format(time.RFC3339Nano) {
			t.Fatalf("stale stop clobbered wake tags: got %v", tags)
		}

		// Fast real stop at +1100ms (>= wake1 = +900ms, <= L.End = +1200ms) MUST
		// tag-close the ledger row (transition="stop", stop_at=+1100ms, wake_at="")
		// without adding an extra row.
		stop2 := t0.Add(1100 * time.Millisecond)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       5,
				Fence:     1,
				At:        stop2,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("ingest fast stop +1100ms: %v", err)
		}

		rows = nil
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("reload usage_ledger: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("fast stop before L.End added extra row: got %d, want 1", len(rows))
		}
		tags = parseLedgerTags(t, rows[0].Tags)
		if tags["transition"] != "stop" || tags["stop_at"] != stop2.Format(time.RFC3339Nano) || tags["wake_at"] != "" {
			t.Fatalf("after fast stop tags = %v, want transition=stop stop_at=%s wake_at=\"\"", tags, stop2.Format(time.RFC3339Nano))
		}

		// Sweep 10m later (even if computers.state were stuck running with stale
		// last_active_at=wake1 < stop2) MUST bill 0.
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Update("state", "running").Error; err != nil {
			t.Fatalf("simulate stuck running state: %v", err)
		}
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(10*time.Minute)); err != nil || n != 0 {
			t.Fatalf("sweep after fast stop = (%d, %v), want (0, nil)", n, err)
		}
	})

	t.Run("newer_explicit_wake_advances_wake_at_and_db_stop_closes_wake_row", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-r5-wake-advance-sweep-close",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Bill [t0, t0+60s), stop at t0+60s, wake1 at t0+120s, newer wake2 at t0+240s,
		// older wake at t0+180s (ignored).
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("initial sweep = (%d, %v), want (1, nil)", n, err)
		}
		wake1 := t0.Add(120 * time.Second)
		wake2 := t0.Add(240 * time.Second)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        t0.Add(60 * time.Second),
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        wake1,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        wake2,
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       4,
					Fence:     1,
					At:        t0.Add(180 * time.Second),
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest stop + wakes: %v", err)
		}

		var row meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at DESC, id DESC").Limit(1).Take(&row).Error; err != nil {
			t.Fatalf("load latest row: %v", err)
		}
		tags := parseLedgerTags(t, row.Tags)
		if tags["transition"] != "wake" || tags["stop_at"] != "" || tags["wake_at"] != wake2.Format(time.RFC3339Nano) {
			t.Fatalf("after wake2 tags = %v, want transition=wake stop_at=\"\" wake_at=%s", tags, wake2.Format(time.RFC3339Nano))
		}

		// DB-only stop: MeterRunningComputers at t0+300s MUST close the "wake" row.
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Update("state", "stopped").Error; err != nil {
			t.Fatalf("db stop: %v", err)
		}
		sweepStopAt := t0.Add(300 * time.Second)
		if n, err := h.ing.MeterRunningComputers(ctx, sweepStopAt); err != nil || n != 0 {
			t.Fatalf("sweep closing wake row = (%d, %v), want (0, nil)", n, err)
		}

		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at DESC, id DESC").Limit(1).Take(&row).Error; err != nil {
			t.Fatalf("reload closed row: %v", err)
		}
		tags = parseLedgerTags(t, row.Tags)
		if tags["transition"] != "stop" || tags["stop_at"] != sweepStopAt.Format(time.RFC3339Nano) || tags["wake_at"] != "" {
			t.Fatalf("after sweep close tags = %v, want transition=stop stop_at=%s wake_at=\"\"", tags, sweepStopAt.Format(time.RFC3339Nano))
		}
	})
}

// TestBugbotR5_2_InFlightHeartbeatNeverFlipsStoppedStateOrStampsWake verifies
// Round 5 Finding 2 (HIGH):
//   - In-flight heartbeats (heartbeat: true with empty/running previous_state,
//     or previous_state: "running") arriving after computers.state already
//     transitioned to sleeping/stopped MUST NOT flip computers.state back to
//     running, MUST NOT update computers.last_active_at, and MUST NOT stamp
//     wake_at.
//   - If an in-flight heartbeat carries an explicit pre-stop window ending
//     <= stopAt, it bills ONLY that bounded unbilled pre-stop interval while
//     keeping the session closed and computers.state untouched.
func TestBugbotR5_2_InFlightHeartbeatNeverFlipsStoppedStateOrStampsWake(t *testing.T) {
	t.Run("in_flight_heartbeat_and_running_prev_after_stop_do_not_reopen", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-r5-inflight-hb",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Bill [t0, t0+60s), then sleep at t0+90s (bills [60, 90) with stop_at=90, state="sleeping").
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("initial sweep = (%d, %v), want (1, nil)", n, err)
		}
		stopAt := t0.Add(90 * time.Second)
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        stopAt,
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "sleeping", PreviousState: "running", Provider: "fly"}),
			}},
		}); err != nil {
			t.Fatalf("ingest sleeping at +90s: %v", err)
		}

		// Late in-flight heartbeat (heartbeat: true, prev: "") at +120s AND
		// running-to-running event (prev: "running") at +180s.
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        t0.Add(120 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id": testCompFly,
						"state":       "running",
						"provider":    "fly",
						"heartbeat":   true,
					}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        t0.Add(180 * time.Second),
					Data: mustMarshal(t, gen.ComputerStateEvent{
						ComputerID:    testCompFly,
						State:         "running",
						PreviousState: "running",
						Provider:      "fly",
					}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest in-flight heartbeats: %v", err)
		}

		var comp computers.Computer
		if err := h.db.Where("id = ?", testCompFly).Take(&comp).Error; err != nil {
			t.Fatalf("reload computer: %v", err)
		}
		if comp.State != "sleeping" {
			t.Fatalf("computers.state = %q, want sleeping (in-flight heartbeat must not flip stopped state)", comp.State)
		}
		if comp.LastActiveAt == nil || !comp.LastActiveAt.UTC().Equal(t0) {
			t.Fatalf("computers.last_active_at = %v, want untouched %v", comp.LastActiveAt, t0)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("usage_ledger rows = %d, want 2 (60s + 30s)", len(rows))
		}
		tags := parseLedgerTags(t, rows[1].Tags)
		if tags["transition"] != "stop" || tags["stop_at"] != stopAt.Format(time.RFC3339Nano) || tags["wake_at"] != "" {
			t.Fatalf("stop row tags = %v, want transition=stop stop_at=%s wake_at=\"\"", tags, stopAt.Format(time.RFC3339Nano))
		}

		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(600*time.Second)); err != nil || n != 0 {
			t.Fatalf("sweep after in-flight heartbeats = (%d, %v), want (0, nil)", n, err)
		}
	})

	t.Run("in_flight_heartbeat_with_bounded_pre_stop_explicit_window_bills_closed", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-r5-inflight-prestop-window",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Bill [t0, t0+60s), then DB-only sleep + sweep at t0+90s (retags L with stop_at=t0+90s, L.End=t0+60s).
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("initial sweep = (%d, %v), want (1, nil)", n, err)
		}
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Update("state", "sleeping").Error; err != nil {
			t.Fatalf("db sleep: %v", err)
		}
		stopAt := t0.Add(90 * time.Second)
		if n, err := h.ing.MeterRunningComputers(ctx, stopAt); err != nil || n != 0 {
			t.Fatalf("stop sweep = (%d, %v), want (0, nil)", n, err)
		}

		// In-flight heartbeat carrying bounded pre-stop window [t0+60s, t0+80s)
		// (end <= stopAt) followed by an out-of-bounds post-stop window [t0+80s, t0+140s).
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        t0.Add(80 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id":  testCompFly,
						"state":        "running",
						"provider":     "fly",
						"heartbeat":    true,
						"window_start": t0.Add(60 * time.Second).Format(time.RFC3339),
						"window_end":   t0.Add(80 * time.Second).Format(time.RFC3339),
					}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        t0.Add(140 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id":  testCompFly,
						"state":        "running",
						"provider":     "fly",
						"heartbeat":    true,
						"window_start": t0.Add(80 * time.Second).Format(time.RFC3339),
						"window_end":   t0.Add(140 * time.Second).Format(time.RFC3339),
					}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest bounded pre-stop + rejected post-stop heartbeats: %v", err)
		}

		var comp computers.Computer
		if err := h.db.Where("id = ?", testCompFly).Take(&comp).Error; err != nil {
			t.Fatalf("reload computer: %v", err)
		}
		if comp.State != "sleeping" {
			t.Fatalf("computers.state = %q, want sleeping", comp.State)
		}
		if comp.LastActiveAt == nil || !comp.LastActiveAt.UTC().Equal(t0) {
			t.Fatalf("computers.last_active_at = %v, want untouched %v", comp.LastActiveAt, t0)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("usage_ledger rows = %d, want 2 (60s + 20s bounded pre-stop)", len(rows))
		}
		if !rows[1].At.UTC().Equal(t0.Add(60*time.Second)) || rows[1].Seconds == nil || *rows[1].Seconds != 20 {
			t.Fatalf("row[1] = (at=%v, secs=%v), want (at=%v, secs=20)", rows[1].At.UTC(), rows[1].Seconds, t0.Add(60*time.Second))
		}
		tags := parseLedgerTags(t, rows[1].Tags)
		if tags["transition"] != "stop" || tags["stop_at"] != stopAt.Format(time.RFC3339Nano) || tags["wake_at"] != "" {
			t.Fatalf("bounded pre-stop row must keep session closed: tags = %v", tags)
		}
	})
}

// TestBugbotR5_3_ExplicitWindowStartAndSecondsMeterAndClamp verifies Round 5
// Finding 3 (MEDIUM):
//   - Self-contained explicit window_start / seconds > 0 payloads on running
//     and stop events still meter even when sess.Cursor is zero (no computers
//     row, no prior ledger, no prior device_events).
//   - Overlapping explicit windows clamp start forward to
//     max(explicitStart, L.End, sess.Cursor) so already-settled intervals are
//     never double-billed.
func TestBugbotR5_3_ExplicitWindowStartAndSecondsMeterAndClamp(t *testing.T) {
	t.Run("self_contained_explicit_windows_meter_without_prior_anchor", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		compA := "01J00000000000000R5EXPLA01"
		compB := "01J00000000000000R5EXPLB02"
		compC := "01J00000000000000R5EXPLC03"

		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				// Running event with explicit window_start + window_end (no prior anchor).
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        t0.Add(45 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id":  compA,
						"state":        "running",
						"provider":     "fly",
						"window_start": t0.Format(time.RFC3339),
						"window_end":   t0.Add(45 * time.Second).Format(time.RFC3339),
					}),
				},
				// Stop event with explicit seconds > 0 only (no window_start, no prior anchor).
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        t0.Add(35 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id": compB,
						"state":       "stopped",
						"provider":    "fly",
						"seconds":     35,
					}),
				},
				// Stop event with explicit window_start + seconds (window_end omitted, At == window_start).
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        t0,
					Data: mustMarshal(t, map[string]any{
						"computer_id":  compC,
						"state":        "stopped",
						"provider":     "fly",
						"window_start": t0.Format(time.RFC3339),
						"seconds":      25,
					}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest self-contained explicit windows: %v", err)
		}

		for _, tc := range []struct {
			compID string
			wantS  int64
			wantTr string
		}{
			{compA, 45, "heartbeat"},
			{compB, 35, "stop"},
			{compC, 25, "stop"},
		} {
			var rows []meter.UsageLedgerRow
			if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, tc.compID).
				Order("at ASC").Find(&rows).Error; err != nil {
				t.Fatalf("query %s: %v", tc.compID, err)
			}
			if len(rows) != 1 || !rows[0].At.UTC().Equal(t0) || rows[0].Seconds == nil || *rows[0].Seconds != tc.wantS {
				t.Fatalf("%s rows = %+v, want 1 row at %v with %ds", tc.compID, rows, t0, tc.wantS)
			}
			if tags := parseLedgerTags(t, rows[0].Tags); tags["transition"] != tc.wantTr {
				t.Fatalf("%s transition = %q, want %q", tc.compID, tags["transition"], tc.wantTr)
			}
		}
	})

	t.Run("overlapping_explicit_windows_clamp_forward_to_prevent_double_billing", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)
		compD := "01J00000000000000R5EXPLD04"

		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				// Window 1: [t0, t0+30s) -> 30s.
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        t0.Add(30 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id":  compD,
						"state":        "running",
						"provider":     "fly",
						"window_start": t0.Format(time.RFC3339),
						"window_end":   t0.Add(30 * time.Second).Format(time.RFC3339),
					}),
				},
				// Window 2: overlapping [t0, t0+50s) with seconds=50 -> clamps to [t0+30s, t0+50s) = 20s.
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        t0.Add(50 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id":  compD,
						"state":        "running",
						"provider":     "fly",
						"window_start": t0.Format(time.RFC3339),
						"window_end":   t0.Add(50 * time.Second).Format(time.RFC3339),
						"seconds":      50,
					}),
				},
				// Window 3 (stop): overlapping [t0+20s, t0+70s) with seconds=50 -> clamps to [t0+50s, t0+70s) = 20s.
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        t0.Add(70 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id":  compD,
						"state":        "stopped",
						"provider":     "fly",
						"window_start": t0.Add(20 * time.Second).Format(time.RFC3339),
						"window_end":   t0.Add(70 * time.Second).Format(time.RFC3339),
						"seconds":      50,
					}),
				},
				// Replay of already-settled [t0+50s, t0+70s) on a new seq -> 0 extra rows.
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       4,
					Fence:     1,
					At:        t0.Add(70 * time.Second),
					Data: mustMarshal(t, map[string]any{
						"computer_id":  compD,
						"state":        "stopped",
						"provider":     "fly",
						"window_start": t0.Add(50 * time.Second).Format(time.RFC3339),
						"window_end":   t0.Add(70 * time.Second).Format(time.RFC3339),
					}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest overlapping explicit windows: %v", err)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, compD).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query compD usage_ledger: %v", err)
		}
		if len(rows) != 3 {
			t.Fatalf("usage_ledger rows = %d, want 3 (30s + 20s + 20s)", len(rows))
		}
		wantStarts := []time.Time{t0, t0.Add(30 * time.Second), t0.Add(50 * time.Second)}
		wantSecs := []int64{30, 20, 20}
		var totalSecs int64
		for i, r := range rows {
			if !r.At.UTC().Equal(wantStarts[i]) {
				t.Fatalf("row[%d].At = %v, want %v", i, r.At.UTC(), wantStarts[i])
			}
			if r.Seconds == nil || *r.Seconds != wantSecs[i] {
				t.Fatalf("row[%d].Seconds = %v, want %d", i, r.Seconds, wantSecs[i])
			}
			totalSecs += *r.Seconds
		}
		if totalSecs != 70 {
			t.Fatalf("total billed seconds = %d, want 70 (zero double-billing)", totalSecs)
		}
		if tags := parseLedgerTags(t, rows[2].Tags); tags["transition"] != "stop" || tags["stop_at"] != t0.Add(70*time.Second).Format(time.RFC3339Nano) {
			t.Fatalf("final stop tags = %v", tags)
		}
	})
}
