package ingest_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/store/computers"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func parseLedgerTags(t *testing.T, raw string) map[string]string {
	t.Helper()
	var m map[string]string
	if raw == "" || raw == "{}" {
		return map[string]string{}
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal usage_ledger.tags %q: %v", raw, err)
	}
	return m
}

func waitForLedgerTag(t *testing.T, h *testHarness, compID, key, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var row meter.UsageLedgerRow
		err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, compID).
			Order("at DESC, id DESC").Limit(1).Take(&row).Error
		if err == nil {
			tags := parseLedgerTags(t, row.Tags)
			if tags[key] == want {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	var row meter.UsageLedgerRow
	_ = h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, compID).
		Order("at DESC, id DESC").Limit(1).Take(&row).Error
	t.Fatalf("timed out waiting for usage_ledger.tags[%q]=%q (got tags=%s)", key, want, row.Tags)
}

// TestBugbotR4_1_StaleObservedWakeBeforeStopNeverBillsSleep verifies Round 4
// Finding 1 (HIGH):
//   - A stale bus wake or stale device running(prev=stopped) event whose
//     timestamp predates the durable stop_at tag on the latest stop row MUST
//     NOT stamp wake_at, MUST NOT flip computers.state back to running, and
//     MUST NOT cause subsequent sweeps to bill sleep time.
//   - A genuine post-stop wake after stop_at bills cleanly from the wake time.
func TestBugbotR4_1_StaleObservedWakeBeforeStopNeverBillsSleep(t *testing.T) {
	h := newTestHarness(t, true)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	t0 := h.clock.Now().UTC().Truncate(time.Second)

	if err := h.db.Create(&computers.Computer{
		ID:           testCompFly,
		AccountID:    testAcctAcme,
		Name:         "fly-r4-stale-wake",
		Provider:     "fly",
		Size:         "standard",
		State:        "running",
		Role:         "companion",
		LastActiveAt: &t0,
		CreatedAt:    t0,
	}).Error; err != nil {
		t.Fatalf("seed computer: %v", err)
	}

	// Open session L: [t0, t0+60s).
	if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
		t.Fatalf("initial sweep = (%d, %v), want (1, nil)", n, err)
	}

	// Stop at S = t0+90s bills [t0+60s, t0+90s) with stop_at = t0+90s.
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
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    testCompFly,
				State:         "stopped",
				PreviousState: "running",
				Provider:      "fly",
			}),
		}},
	}); err != nil {
		t.Fatalf("ingest stop at +90s: %v", err)
	}

	// Stale bus wake at W = t0+80s (< stop_at = t0+90s).
	if err := h.ing.ObserveComputerStateEvent(ctx, gen.EventEnvelope{
		Type:      string(gen.EventTypeComputerState),
		AccountID: testAcctAcme,
		At:        t0.Add(80 * time.Second),
		Data: mustMarshal(t, gen.ComputerStateEvent{
			ComputerID:    testCompFly,
			State:         "running",
			PreviousState: "stopped",
			Provider:      "fly",
			Reason:        "stale_bus_wake",
		}),
	}); err != nil {
		t.Fatalf("ObserveComputerStateEvent(stale wake): %v", err)
	}

	// Stale device running(prev=stopped) at t0+85s (< stop_at = t0+90s).
	if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       2,
			Fence:     1,
			At:        t0.Add(85 * time.Second),
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    testCompFly,
				State:         "running",
				PreviousState: "stopped",
				Provider:      "fly",
			}),
		}},
	}); err != nil {
		t.Fatalf("ingest stale running at +85s: %v", err)
	}

	// Verify no wake_at was stamped and computer remains stopped.
	var comp computers.Computer
	if err := h.db.Where("id = ?", testCompFly).Take(&comp).Error; err != nil {
		t.Fatalf("reload computer: %v", err)
	}
	if comp.State != "stopped" {
		t.Fatalf("computers.state = %q, want %q (stale pre-stop running must not flip state)", comp.State, "stopped")
	}

	var rows []meter.UsageLedgerRow
	if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
		Order("at ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query usage_ledger: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("usage_ledger rows = %d, want 2 (60s + 30s)", len(rows))
	}
	stopTags := parseLedgerTags(t, rows[1].Tags)
	if stopTags["transition"] != "stop" || stopTags["stop_at"] != stopAt.Format(time.RFC3339Nano) {
		t.Fatalf("stop row tags = %v, want transition=stop stop_at=%s", stopTags, stopAt.Format(time.RFC3339Nano))
	}
	if stopTags["wake_at"] != "" {
		t.Fatalf("stale pre-stop wake stamped wake_at=%q, want empty", stopTags["wake_at"])
	}

	// Sweep at +600s MUST bill 0.
	if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(600*time.Second)); err != nil || n != 0 {
		t.Fatalf("sweep at +600s = (%d, %v), want (0, nil)", n, err)
	}

	// Genuine DB wake at +700s -> sweep at +760s bills ONLY [t0+700s, t0+760s).
	wakeAt := t0.Add(700 * time.Second)
	if err := h.db.Model(&computers.Computer{}).
		Where("id = ?", testCompFly).
		Updates(map[string]any{"state": "running", "last_active_at": wakeAt}).Error; err != nil {
		t.Fatalf("db wake at +700s: %v", err)
	}
	if n, err := h.ing.MeterRunningComputers(ctx, wakeAt.Add(60*time.Second)); err != nil || n != 1 {
		t.Fatalf("post-wake sweep = (%d, %v), want (1, nil)", n, err)
	}

	rows = nil
	if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
		Order("at ASC").Find(&rows).Error; err != nil {
		t.Fatalf("reload usage_ledger: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("usage_ledger rows = %d, want 3", len(rows))
	}
	if !rows[2].At.UTC().Equal(wakeAt) || rows[2].Seconds == nil || *rows[2].Seconds != 60 {
		t.Fatalf("row[2] = (at=%v, secs=%v), want (at=%v, secs=60)", rows[2].At.UTC(), rows[2].Seconds, wakeAt)
	}
}

// TestBugbotR4_2_LedgerStopCursorUsesWindowEndNotStart verifies Round 4
// Finding 2 (HIGH):
//   - For legacy/seeded stop rows without stop_at, the stop boundary uses
//     window End (not At), so a bare running report inside [At, End) is
//     rejected and never bills or stamps wake_at.
//   - For stop rows carrying exact stop_at, a wake even 1ms before stop_at
//     is rejected, while a wake at stop_at qualifies.
func TestBugbotR4_2_LedgerStopCursorUsesWindowEndNotStart(t *testing.T) {
	t.Run("legacy_stop_row_rejects_bare_running_inside_window", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-r4-legacy-stop",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Legacy/seeded stop row [t0, t0+60s) without stop_at tag.
		secs60 := int64(60)
		idem := meter.ComputeIdempotencyKey(testCompFly, t0)
		sku := "compute:fly:standard"
		compID := testCompFly
		if err := h.db.Create(&meter.UsageLedgerRow{
			ID:              "01J00000000000000R4LEGACY1",
			AccountID:       testAcctAcme,
			At:              t0,
			Kind:            string(ports.UsageKindComputer),
			CallKind:        string(ports.CallKindResource),
			HostedBy:        string(ports.HostedByHugoCloud),
			Provider:        "fly",
			Model:           &sku,
			SKU:             &sku,
			UnitKind:        string(ports.UsageUnitSecond),
			Quantity:        secs60,
			Seconds:         &secs60,
			ComputerID:      &compID,
			IdempotencyKey:  &idem,
			Outcome:         string(ports.UsageOutcomeOK),
			RateCardVersion: "v1",
			Tags:            `{"transition":"stop"}`,
		}).Error; err != nil {
			t.Fatalf("seed legacy stop row: %v", err)
		}

		// Bare running report at t0+30s (after L.At=t0, before L.End=t0+60s).
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        t0.Add(30 * time.Second),
				Data: mustMarshal(t, gen.ComputerStateEvent{
					ComputerID: testCompFly,
					State:      "running",
					Provider:   "fly",
				}),
			}},
		}); err != nil {
			t.Fatalf("ingest bare running at +30s: %v", err)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("usage_ledger rows = %d, want 1 (bare running inside [At,End) must not bill)", len(rows))
		}
		if tags := parseLedgerTags(t, rows[0].Tags); tags["wake_at"] != "" {
			t.Fatalf("legacy stop row wake_at = %q, want empty", tags["wake_at"])
		}

		// Sweep at +180s with stale last_active_at = t0 MUST bill 0.
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(180*time.Second)); err != nil || n != 0 {
			t.Fatalf("sweep at +180s = (%d, %v), want (0, nil) — must not treat pre-End running as post-stop wake", n, err)
		}

		// A later legitimate post-stop bare running at t0+120s followed by
		// t0+180s MUST still recover without being shadowed by pre-stop t0+30s.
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
					Data: mustMarshal(t, gen.ComputerStateEvent{
						ComputerID: testCompFly,
						State:      "running",
						Provider:   "fly",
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
						ComputerID: testCompFly,
						State:      "running",
						Provider:   "fly",
					}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest post-stop bare running pair: %v", err)
		}

		rows = nil
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("reload usage_ledger: %v", err)
		}
		if len(rows) != 2 || !rows[1].At.UTC().Equal(t0.Add(120*time.Second)) {
			t.Fatalf("post-stop recovery rows = %d (last at=%v), want 2 with row[1].At=%v",
				len(rows), rows[len(rows)-1].At.UTC(), t0.Add(120*time.Second))
		}
	})

	t.Run("exact_stop_at_rejects_wake_1ms_before_stop", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-r4-exact-stop-at",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Open [t0, t0+60s), then stop at t0+90s -> stop_at = t0+90s.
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
				Data: mustMarshal(t, gen.ComputerStateEvent{
					ComputerID:    testCompFly,
					State:         "stopped",
					PreviousState: "running",
					Provider:      "fly",
				}),
			}},
		}); err != nil {
			t.Fatalf("ingest stop: %v", err)
		}

		// 1ms before stop_at: BOTH bus wake and device wake MUST be rejected.
		preWake := stopAt.Add(-time.Millisecond)
		if err := h.ing.ObserveComputerStateEvent(ctx, gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			At:        preWake,
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    testCompFly,
				State:         "running",
				PreviousState: "stopped",
				Provider:      "fly",
			}),
		}); err != nil {
			t.Fatalf("ObserveComputerStateEvent(-1ms): %v", err)
		}
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       2,
				Fence:     1,
				At:        preWake,
				Data: mustMarshal(t, gen.ComputerStateEvent{
					ComputerID:    testCompFly,
					State:         "running",
					PreviousState: "stopped",
					Provider:      "fly",
				}),
			}},
		}); err != nil {
			t.Fatalf("ingest device wake(-1ms): %v", err)
		}

		var row meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at DESC, id DESC").Limit(1).Take(&row).Error; err != nil {
			t.Fatalf("load stop row: %v", err)
		}
		if tags := parseLedgerTags(t, row.Tags); tags["wake_at"] != "" {
			t.Fatalf("wake 1ms before stop_at stamped wake_at=%q, want empty", tags["wake_at"])
		}
		var comp computers.Computer
		if err := h.db.Where("id = ?", testCompFly).Take(&comp).Error; err != nil {
			t.Fatalf("reload computer: %v", err)
		}
		if comp.State != "stopped" {
			t.Fatalf("computers.state = %q, want stopped", comp.State)
		}

		// Wake at exact stop_at qualifies and stamps wake_at.
		if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       3,
				Fence:     1,
				At:        stopAt,
				Data: mustMarshal(t, gen.ComputerStateEvent{
					ComputerID:    testCompFly,
					State:         "running",
					PreviousState: "stopped",
					Provider:      "fly",
				}),
			}},
		}); err != nil {
			t.Fatalf("ingest wake at exact stop_at: %v", err)
		}
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at DESC, id DESC").Limit(1).Take(&row).Error; err != nil {
			t.Fatalf("reload stop row: %v", err)
		}
		if tags := parseLedgerTags(t, row.Tags); tags["wake_at"] != stopAt.Format(time.RFC3339Nano) {
			t.Fatalf("exact stop_at wake_at = %q, want %q", tags["wake_at"], stopAt.Format(time.RFC3339Nano))
		}
	})
}

// TestBugbotR4_3_LifecycleBoundariesDurableAcrossRolesAndRestart verifies
// Round 4 Finding 3 (HIGH):
//   - Lifecycle stop/wake boundaries live in usage_ledger.tags (stop_at,
//     wake_at), NOT in process-local maps.
//   - A fresh Ingestor instance on the same DB with NO bus subscription and NO
//     heartbeat loop (modeling RoleHub or a restarted worker/API replica) reads
//     the durable stop_at/wake_at tags and bills ONLY the post-wake runtime.
func TestBugbotR4_3_LifecycleBoundariesDurableAcrossRolesAndRestart(t *testing.T) {
	t.Run("bus_stop_and_wake_survive_fresh_ingestor_and_hub_role", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx, cancel := context.WithCancel(ports.WithAccount(context.Background(), testAcctAcme))
		defer cancel()
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-r4-durable-bus",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Ingestor A (RoleWorker/RoleAPI) runs the heartbeat/bus subscriber loop.
		loopDone := make(chan error, 1)
		go func() {
			loopDone <- h.ing.RunComputeHeartbeatLoop(ctx)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for h.bus.SubscriberCount(string(gen.EventTypeComputerState)) == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if h.bus.SubscriberCount(string(gen.EventTypeComputerState)) == 0 {
			t.Fatalf("Ingestor A did not subscribe to %s", gen.EventTypeComputerState)
		}

		// Session 1: [t0, t0+60s).
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("session 1 sweep = (%d, %v), want (1, nil)", n, err)
		}

		// Bus stop at t0+75s (bills 15s tail with stop_at=t0+75s), then bus wake
		// at t0+30m (stamps wake_at=t0+30m).
		stopAt := t0.Add(75 * time.Second)
		wakeAt := t0.Add(30 * time.Minute)
		if err := h.bus.Publish(ctx, string(gen.EventTypeComputerState), mustMarshal(t, gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			At:        stopAt,
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    testCompFly,
				State:         "sleeping",
				PreviousState: "running",
				Provider:      "fly",
				Reason:        "idle_timeout",
			}),
		})); err != nil {
			t.Fatalf("publish bus stop: %v", err)
		}
		waitForLedgerTag(t, h, testCompFly, "stop_at", stopAt.Format(time.RFC3339Nano))

		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Updates(map[string]any{"state": "running", "last_active_at": wakeAt}).Error; err != nil {
			t.Fatalf("db update wake: %v", err)
		}
		if err := h.bus.Publish(ctx, string(gen.EventTypeComputerState), mustMarshal(t, gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			At:        wakeAt,
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    testCompFly,
				State:         "running",
				PreviousState: "sleeping",
				Provider:      "fly",
				Reason:        "wake",
			}),
		})); err != nil {
			t.Fatalf("publish bus wake: %v", err)
		}
		waitForLedgerTag(t, h, testCompFly, "wake_at", wakeAt.Format(time.RFC3339Nano))

		// Shut down Ingestor A completely (simulating pod restart / separate RoleHub).
		cancel()
		if err := <-loopDone; err != nil {
			t.Fatalf("Ingestor A loop exit err: %v", err)
		}

		// Verify SQL durability on usage_ledger.tags before creating Ingestor B:
		// wake transitions the row into transition="wake", clears stop_at, and
		// records wake_at (never leaving transition="stop" alongside wake_at).
		var latestRow meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at DESC, id DESC").Limit(1).Take(&latestRow).Error; err != nil {
			t.Fatalf("load stop row: %v", err)
		}
		tags := parseLedgerTags(t, latestRow.Tags)
		if tags["transition"] != "wake" ||
			tags["stop_at"] != "" ||
			tags["wake_at"] != wakeAt.Format(time.RFC3339Nano) {
			t.Fatalf("woken row tags = %v, want transition=wake stop_at=\"\" wake_at=%s",
				tags, wakeAt.Format(time.RFC3339Nano))
		}

		// Construct fresh Ingestor B (no loop, no bus, zero in-memory history).
		freshCtx := ports.WithAccount(context.Background(), testAcctAcme)
		ingB, err := syncingest.New(syncingest.Config{
			DB:               h.db,
			UsageMeter:       h.usageMeter,
			Clock:            h.clock,
			ComputeHeartbeat: 60 * time.Second,
		})
		if err != nil {
			t.Fatalf("syncingest.New(ingB): %v", err)
		}

		// RoleHub path: device heartbeat at wakeAt+60s on fresh Ingestor B
		// MUST bill ONLY [wakeAt, wakeAt+60s), never [stopAt, wakeAt).
		if _, err := ingB.IngestBatch(freshCtx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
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
			t.Fatalf("ingB IngestBatch(heartbeat): %v", err)
		}

		// Restarted worker path: sweep at wakeAt+120s bills [wakeAt+60s, wakeAt+120s).
		if n, err := ingB.MeterRunningComputers(freshCtx, wakeAt.Add(120*time.Second)); err != nil || n != 1 {
			t.Fatalf("ingB sweep = (%d, %v), want (1, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 4 {
			t.Fatalf("usage_ledger rows = %d, want 4 (60s + 15s + 60s + 60s)", len(rows))
		}
		wantStarts := []time.Time{t0, t0.Add(60 * time.Second), wakeAt, wakeAt.Add(60 * time.Second)}
		wantSecs := []int64{60, 15, 60, 60}
		for i, r := range rows {
			if !r.At.UTC().Equal(wantStarts[i]) {
				t.Fatalf("row[%d].At = %v, want %v", i, r.At.UTC(), wantStarts[i])
			}
			if r.Seconds == nil || *r.Seconds != wantSecs[i] {
				t.Fatalf("row[%d].Seconds = %v, want %d", i, r.Seconds, wantSecs[i])
			}
		}
	})

	t.Run("db_only_stop_retagged_by_sweep_survives_restart", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-r4-durable-sweep-stop",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Ingestor A bills [t0, t0+60s).
		if n, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("session 1 sweep = (%d, %v), want (1, nil)", n, err)
		}

		// DB-only stop (no events). Ingestor A sweeps at t0+120s and durably
		// retags the open row to transition=stop, stop_at=t0+120s.
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Update("state", "stopped").Error; err != nil {
			t.Fatalf("db stop: %v", err)
		}
		sweepStopAt := t0.Add(120 * time.Second)
		if n, err := h.ing.MeterRunningComputers(ctx, sweepStopAt); err != nil || n != 0 {
			t.Fatalf("stop-observing sweep = (%d, %v), want (0, nil)", n, err)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("retag must not add extra ledger rows: got %d, want 1", len(rows))
		}
		tags := parseLedgerTags(t, rows[0].Tags)
		if tags["transition"] != "stop" || tags["stop_at"] != sweepStopAt.Format(time.RFC3339Nano) {
			t.Fatalf("retagged row tags = %v, want transition=stop stop_at=%s", tags, sweepStopAt.Format(time.RFC3339Nano))
		}

		// DB-only wake at t0+10m; fresh Ingestor B (restart) sweeps at t0+11m.
		wakeAt := t0.Add(10 * time.Minute)
		if err := h.db.Model(&computers.Computer{}).
			Where("id = ?", testCompFly).
			Updates(map[string]any{"state": "running", "last_active_at": wakeAt}).Error; err != nil {
			t.Fatalf("db wake: %v", err)
		}

		ingB, err := syncingest.New(syncingest.Config{
			DB:               h.db,
			UsageMeter:       h.usageMeter,
			Clock:            h.clock,
			ComputeHeartbeat: 60 * time.Second,
		})
		if err != nil {
			t.Fatalf("syncingest.New(ingB): %v", err)
		}
		if n, err := ingB.MeterRunningComputers(ctx, wakeAt.Add(60*time.Second)); err != nil || n != 1 {
			t.Fatalf("ingB post-wake sweep = (%d, %v), want (1, nil)", n, err)
		}

		rows = nil
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("reload usage_ledger: %v", err)
		}
		if len(rows) != 2 || !rows[1].At.UTC().Equal(wakeAt) {
			t.Fatalf("post-restart rows = %d (row[1].At=%v), want 2 with row[1].At=%v",
				len(rows), rows[len(rows)-1].At.UTC(), wakeAt)
		}
	})
}

// TestBugbotR4_4_BareRunningWithoutComputerRowMeters verifies Round 4
// Finding 4 (MEDIUM):
//   - Bare running events (previous_state="") with NO computers row anchor
//     via device_events and meter full running windows plus stop tails cleanly.
//   - Concurrent sweep + bus stop on one computer serialize safely without
//     over-billing past the true runtime.
func TestBugbotR4_4_BareRunningWithoutComputerRowMeters(t *testing.T) {
	t.Run("orphan_bare_running_and_stop_meters_full_session", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)
		orphanCompID := "01J00000000000000R4ORPHAN1"

		// Confirm no computers row exists.
		var compCount int64
		if err := h.db.Table("computers").Where("id = ?", orphanCompID).Count(&compCount).Error; err != nil {
			t.Fatalf("count computers: %v", err)
		}
		if compCount != 0 {
			t.Fatalf("precondition failed: computers row exists")
		}

		// Bare running at t0, bare running at t0+60s, bare stopped at t0+75s.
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
					Data: mustMarshal(t, gen.ComputerStateEvent{
						ComputerID: orphanCompID,
						State:      "running",
						Provider:   "fly",
					}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        t0.Add(60 * time.Second),
					Data: mustMarshal(t, gen.ComputerStateEvent{
						ComputerID: orphanCompID,
						State:      "running",
						Provider:   "fly",
					}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        t0.Add(75 * time.Second),
					Data: mustMarshal(t, gen.ComputerStateEvent{
						ComputerID: orphanCompID,
						State:      "stopped",
						Provider:   "fly",
					}),
				},
			},
		}); err != nil {
			t.Fatalf("ingest bare orphan session: %v", err)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, orphanCompID).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("usage_ledger rows = %d, want 2 (60s + 15s)", len(rows))
		}
		if !rows[0].At.UTC().Equal(t0) || rows[0].Seconds == nil || *rows[0].Seconds != 60 {
			t.Fatalf("row[0] = (at=%v, secs=%v), want (at=%v, secs=60)", rows[0].At.UTC(), rows[0].Seconds, t0)
		}
		if !rows[1].At.UTC().Equal(t0.Add(60*time.Second)) || rows[1].Seconds == nil || *rows[1].Seconds != 15 {
			t.Fatalf("row[1] = (at=%v, secs=%v), want (at=%v, secs=15)", rows[1].At.UTC(), rows[1].Seconds, t0.Add(60*time.Second))
		}
		tags := parseLedgerTags(t, rows[1].Tags)
		if tags["transition"] != "stop" || tags["stop_at"] != t0.Add(75*time.Second).Format(time.RFC3339Nano) {
			t.Fatalf("row[1].tags = %v, want transition=stop stop_at=%s", tags, t0.Add(75*time.Second).Format(time.RFC3339Nano))
		}

		// Still zero rows in computers table.
		if err := h.db.Table("computers").Where("id = ?", orphanCompID).Count(&compCount).Error; err != nil {
			t.Fatalf("recount computers: %v", err)
		}
		if compCount != 0 {
			t.Fatalf("computers count = %d, want 0", compCount)
		}
	})

	t.Run("concurrent_sweep_and_bus_stop_never_overbills", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().UTC().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-r4-race",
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
			t.Fatalf("initial sweep = (%d, %v), want (1, nil)", n, err)
		}

		stopEnv := gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			At:        t0.Add(90 * time.Second),
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    testCompFly,
				State:         "stopped",
				PreviousState: "running",
				Provider:      "fly",
			}),
		}

		var (
			wg       sync.WaitGroup
			sweepErr error
			busErr   error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, sweepErr = h.ing.MeterRunningComputers(ctx, t0.Add(120*time.Second))
		}()
		go func() {
			defer wg.Done()
			busErr = h.ing.ObserveComputerStateEvent(ctx, stopEnv)
		}()
		wg.Wait()

		if sweepErr != nil {
			t.Fatalf("concurrent MeterRunningComputers err: %v", sweepErr)
		}
		if busErr != nil {
			t.Fatalf("concurrent ObserveComputerStateEvent err: %v", busErr)
		}

		var rows []meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		var totalSecs int64
		for _, r := range rows {
			if r.Seconds != nil {
				totalSecs += *r.Seconds
			}
		}
		if totalSecs != 90 && totalSecs != 120 {
			t.Fatalf("total billed seconds = %d (rows=%d), want serialized 90 or 120 (never overbilled 150)", totalSecs, len(rows))
		}
		latestTags := parseLedgerTags(t, rows[len(rows)-1].Tags)
		if latestTags["transition"] != "stop" {
			t.Fatalf("latest row transition = %q, want stop (tags=%v)", latestTags["transition"], latestTags)
		}
	})
}
