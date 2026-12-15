package ingest_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/computers"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestAC1_CR052_MeterRunningComputersBoundsStaleBackfillAndStepsPerSweep proves
// CR-052 P1: compute heartbeat metering never emits unbounded single-transaction
// backfills for stale running computers (both unanchored L == nil and stale open
// seeded L != nil ledger rows) and strictly bounds steps per sweep in both
// MeterRunningComputers and projectComputerStateTx.
func TestAC1_CR052_MeterRunningComputersBoundsStaleBackfillAndStepsPerSweep(t *testing.T) {
	t.Run("unanchored_stale_last_active_at_clamped_to_1h", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		createdAt := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
		staleActive := time.Date(2026, 1, 8, 11, 40, 0, 0, time.UTC)
		now := time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC)

		comp := computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "Research box",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &staleActive,
			CreatedAt:    createdAt,
		}
		if err := h.db.Create(&comp).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		emitted, err := h.ing.MeterRunningComputers(ctx, now)
		if err != nil {
			t.Fatalf("MeterRunningComputers(now): %v", err)
		}
		if emitted != syncingest.DefaultMaxComputeStepsPerSweep {
			t.Fatalf("emitted = %d, want %d (1h clamped backfill at 60s heartbeat)", emitted, syncingest.DefaultMaxComputeStepsPerSweep)
		}

		var rows []struct {
			At      time.Time `gorm:"column:at"`
			Seconds int64     `gorm:"column:seconds"`
			Billed  int64     `gorm:"column:billed_cost_micros"`
		}
		if err := h.db.Table("usage_ledger").
			Select("at, seconds, billed_cost_micros").
			Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Order("at ASC").
			Find(&rows).Error; err != nil {
			t.Fatalf("query usage_ledger: %v", err)
		}
		if len(rows) != 60 {
			t.Fatalf("usage_ledger count = %d, want 60", len(rows))
		}
		wantFirst := now.Add(-syncingest.DefaultMaxComputeBackfill)
		if !rows[0].At.UTC().Equal(wantFirst) {
			t.Fatalf("first row occurred_at = %s, want %s", rows[0].At.UTC(), wantFirst)
		}
		wantLast := now.Add(-60 * time.Second)
		if !rows[len(rows)-1].At.UTC().Equal(wantLast) {
			t.Fatalf("last row occurred_at = %s, want %s", rows[len(rows)-1].At.UTC(), wantLast)
		}

		// Clamp log must be INFO (never WARN) so clean-log verification stays zero-WARN.
		logs := h.logBuf.String()
		if !strings.Contains(logs, "compute metering cursor clamped to max backfill window") {
			t.Fatalf("expected structured clamp INFO log, got:\n%s", logs)
		}
		for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
			if strings.Contains(line, "compute metering cursor clamped") {
				var parsed map[string]any
				if err := json.Unmarshal([]byte(line), &parsed); err != nil {
					t.Fatalf("parse clamp log JSON: %v", err)
				}
				if lvl, _ := parsed["level"].(string); lvl != "INFO" {
					t.Fatalf("clamp log level = %q, want INFO", lvl)
				}
			}
		}

		// Subsequent sweep 60s later emits strictly 1 row with no further clamp.
		nextEmitted, err := h.ing.MeterRunningComputers(ctx, now.Add(60*time.Second))
		if err != nil {
			t.Fatalf("MeterRunningComputers(now+60s): %v", err)
		}
		if nextEmitted != 1 {
			t.Fatalf("nextEmitted = %d, want 1", nextEmitted)
		}
	})

	t.Run("stale_open_seeded_usage_ledger_cursor_clamped_and_preserves_budget", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		createdAt := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
		activeDock := time.Date(2026, 1, 8, 11, 58, 0, 0, time.UTC)
		activeFly := time.Date(2026, 1, 8, 11, 40, 0, 0, time.UTC)
		now := time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC)

		for _, comp := range []computers.Computer{
			{
				ID:           testCompDock,
				AccountID:    testAcctAcme,
				Name:         "Atlas box",
				Provider:     "docker",
				Size:         "local",
				State:        "running",
				Role:         "companion",
				LastActiveAt: &activeDock,
				CreatedAt:    createdAt,
			},
			{
				ID:           testCompFly,
				AccountID:    testAcctAcme,
				Name:         "Research box",
				Provider:     "fly",
				Size:         "standard",
				State:        "running",
				Role:         "companion",
				LastActiveAt: &activeFly,
				CreatedAt:    createdAt,
			},
		} {
			if err := h.db.Create(&comp).Error; err != nil {
				t.Fatalf("seed computer %s: %v", comp.ID, err)
			}
		}

		// Mirror seed/manifests/250-billing.yaml open compute usage_ledger rows
		// (VSG036 / VSG024: no transition:stop tag, ending in Jan 2026).
		if _, err := h.usageMeter.Record(ctx, ports.UsageRecord{
			AccountID:      testAcctAcme,
			IdempotencyKey: "seed-vsg036-dock",
			At:             time.Date(2026, 1, 7, 17, 0, 0, 0, time.UTC),
			Kind:           ports.UsageKindComputer,
			CallKind:       ports.CallKindResource,
			HostedBy:       ports.HostedByLocal,
			Provider:       "docker",
			Model:          "compute:docker:local",
			SKU:            "compute:docker:local",
			UnitKind:       ports.UsageUnitSecond,
			Quantity:       1800,
			Seconds:        1800,
			ComputerID:     testCompDock,
			Outcome:        ports.UsageOutcomeOK,
		}); err != nil {
			t.Fatalf("seed open docker usage row: %v", err)
		}
		if _, err := h.usageMeter.Record(ctx, ports.UsageRecord{
			AccountID:      testAcctAcme,
			IdempotencyKey: "seed-vsg024-fly",
			At:             time.Date(2026, 1, 2, 14, 0, 0, 0, time.UTC),
			Kind:           ports.UsageKindComputer,
			CallKind:       ports.CallKindResource,
			HostedBy:       ports.HostedByHugoCloud,
			Provider:       "fly",
			Model:          "compute:fly:standard",
			SKU:            "compute:fly:standard",
			UnitKind:       ports.UsageUnitSecond,
			Quantity:       1590,
			Seconds:        1590,
			ComputerID:     testCompFly,
			Outcome:        ports.UsageOutcomeOK,
		}); err != nil {
			t.Fatalf("seed open fly usage row: %v", err)
		}

		emitted, err := h.ing.MeterRunningComputers(ctx, now)
		if err != nil {
			t.Fatalf("MeterRunningComputers(seeded): %v", err)
		}
		if emitted != 120 {
			t.Fatalf("emitted = %d, want 120 (60 docker + 60 fly)", emitted)
		}

		var totalFlyCost int64
		if err := h.db.Table("usage_ledger").
			Select("COALESCE(SUM(billed_cost_micros), 0)").
			Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Scan(&totalFlyCost).Error; err != nil {
			t.Fatalf("sum fly billed_cost_micros: %v", err)
		}
		// 1h of fly:small plus the seeded 1590s must stay well under $1 (1_000_000 micros),
		// never exhausting Acme's $500 monthly budget.
		if totalFlyCost <= 0 || totalFlyCost >= 1_000_000 {
			t.Fatalf("totalFlyCost = %d micros, want bounded (0, 1_000_000)", totalFlyCost)
		}

		nextEmitted, err := h.ing.MeterRunningComputers(ctx, now.Add(60*time.Second))
		if err != nil {
			t.Fatalf("MeterRunningComputers(seeded+60s): %v", err)
		}
		if nextEmitted != 2 {
			t.Fatalf("nextEmitted = %d, want 2 (1 docker + 1 fly)", nextEmitted)
		}
	})

	t.Run("per_sweep_step_cap_bounds_each_transaction_and_catches_up_cleanly", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		logger := telemetry.NewLogger(
			"hugo-cloud-worker",
			telemetry.WithLogOutput(h.logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)
		boundedIng, err := syncingest.New(syncingest.Config{
			DB:                      h.db,
			Bus:                     h.bus,
			UsageMeter:              h.usageMeter,
			Clock:                   h.clock,
			Logger:                  logger,
			ComputeHeartbeat:        60 * time.Second,
			MaxComputeBackfill:      30 * time.Minute,
			MaxComputeStepsPerSweep: 10,
		})
		if err != nil {
			t.Fatalf("syncingest.New(bounded): %v", err)
		}

		createdAt := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
		staleActive := time.Date(2026, 1, 8, 11, 40, 0, 0, time.UTC)
		now := time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC)
		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-bounded",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &staleActive,
			CreatedAt:    createdAt,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Three sweeps of 10 steps cleanly cover the 30m backfill window; fourth emits 0.
		for sweep, want := range []int{10, 10, 10, 0} {
			got, err := boundedIng.MeterRunningComputers(ctx, now)
			if err != nil {
				t.Fatalf("sweep %d: %v", sweep+1, err)
			}
			if got != want {
				t.Fatalf("sweep %d emitted = %d, want %d", sweep+1, got, want)
			}
		}

		var totalRows int64
		if err := h.db.Table("usage_ledger").
			Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Count(&totalRows).Error; err != nil {
			t.Fatalf("count usage_ledger: %v", err)
		}
		if totalRows != 30 {
			t.Fatalf("totalRows = %d, want 30", totalRows)
		}
	})

	t.Run("implicit_running_heartbeat_event_bounded_in_projectComputerStateTx", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		createdAt := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
		staleActive := time.Date(2026, 1, 8, 11, 40, 0, 0, time.UTC)
		now := h.clock.Now().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-hb",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &staleActive,
			CreatedAt:    createdAt,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		_, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					DeviceID:  testDev1,
					AccountID: testAcctAcme,
					Seq:       1,
					Type:      string(gen.EventTypeComputerState),
					At:        now,
					Data: mustMarshal(t, map[string]any{
						"computer_id": testCompFly,
						"state":       "running",
						"provider":    "fly",
						"heartbeat":   true,
					}),
				},
			},
		})
		if err != nil {
			t.Fatalf("IngestBatch(stale heartbeat): %v", err)
		}

		var totalRows int64
		if err := h.db.Table("usage_ledger").
			Where("account_id = ? AND computer_id = ?", testAcctAcme, testCompFly).
			Count(&totalRows).Error; err != nil {
			t.Fatalf("count usage_ledger: %v", err)
		}
		if totalRows != int64(syncingest.DefaultMaxComputeStepsPerSweep) {
			t.Fatalf("totalRows = %d, want %d", totalRows, syncingest.DefaultMaxComputeStepsPerSweep)
		}
	})
}
