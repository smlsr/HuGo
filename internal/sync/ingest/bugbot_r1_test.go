package ingest_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/routines"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestBugbot1_StaleFenceTombstoneAdvancesContiguousAckAndDeduplicatesReplay
// verifies Finding 1: stale-fence rejections persist a lightweight tombstone in
// device_events (without stale content or top-level run_id) so contiguous AckSeq
// advances past rejected seqs, restarts recompute the same AckSeq, replays are
// deduplicated with 0 duplicate run.interrupted events, and client-submitted
// tombstone types are rejected.
func TestBugbot1_StaleFenceTombstoneAdvancesContiguousAckAndDeduplicatesReplay(t *testing.T) {
	h := newTestHarness(t, false)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now()

	if err := h.db.Create(&bots.Run{
		ID:             testRunStale,
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConv1,
		Origin:         "chat",
		Status:         "running",
		Fence:          2,
		StartedAt:      now.Add(-time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed stale run: %v", err)
	}
	if err := h.db.Create(&devices.BotLease{
		BotID:     testBotAtlas,
		AccountID: testAcctAcme,
		DeviceID:  testDev1,
		Fence:     4,
		ExpiresAt: now.Add(time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed bot_lease: %v", err)
	}

	intSub, err := h.bus.Subscribe(ctx, string(gen.EventTypeRunInterrupted))
	if err != nil {
		t.Fatalf("subscribe run.interrupted: %v", err)
	}
	defer func() { _ = intSub.Unsubscribe() }()

	const secretStaleText = "SECRET_STALE_CONTENT_MUST_NOT_PERSIST"
	batch := []gen.EventEnvelope{
		{
			Type:           string(gen.EventTypeRunStarted),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            1,
			Fence:          4,
			At:             now,
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data:           mustMarshal(t, gen.RunStartedEvent{RunID: testRun1, Status: "running", Origin: "chat"}),
		},
		{
			Type:           string(gen.EventTypeMessageCreated),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            2,
			Fence:          2,
			At:             now.Add(time.Second),
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRunStale,
			Data: mustMarshal(t, gen.MessageCreatedEvent{
				ID:             testMsg2,
				Role:           "assistant",
				ConversationID: testConv1,
				RunID:          testRunStale,
				Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: secretStaleText}},
			}),
		},
		{
			Type:           string(gen.EventTypeMessageCreated),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            3,
			Fence:          4,
			At:             now.Add(2 * time.Second),
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          testRun1,
			Data: mustMarshal(t, gen.MessageCreatedEvent{
				ID:             testMsg1,
				Role:           "assistant",
				ConversationID: testConv1,
				RunID:          testRun1,
				Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "valid msg"}},
			}),
		},
	}

	res, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: batch})
	if err != nil {
		t.Fatalf("IngestBatch: %v", err)
	}
	if res.Accepted != 2 || len(res.Rejected) != 1 || res.AckSeq != 3 {
		t.Fatalf("batch result = %+v, want accepted=2 rejected=1 ack_seq=3", res)
	}
	if got := len(drainSub(intSub)); got != 1 {
		t.Fatalf("run.interrupted bus messages = %d, want 1", got)
	}

	// Verify tombstone row in device_events omits stale content and top-level run_id.
	var tomb devices.DeviceEvent
	if err := h.db.Where("device_id = ? AND seq = ?", testDev1, 2).Take(&tomb).Error; err != nil {
		t.Fatalf("load tombstone row: %v", err)
	}
	if tomb.Type != syncingest.EventTypeRejectedStaleFence {
		t.Fatalf("tombstone type = %q, want %q", tomb.Type, syncingest.EventTypeRejectedStaleFence)
	}
	if strings.Contains(string(tomb.Payload), secretStaleText) {
		t.Fatalf("tombstone payload leaked stale content: %s", string(tomb.Payload))
	}
	var rawObj map[string]any
	if err := json.Unmarshal(tomb.Payload, &rawObj); err != nil {
		t.Fatalf("unmarshal tombstone payload: %v", err)
	}
	if _, hasTopRunID := rawObj["run_id"]; hasTopRunID {
		t.Fatalf("tombstone payload must not include top-level run_id: %s", string(tomb.Payload))
	}

	// Replaying the stale seq=2 must return duplicate with AckSeq=3 and zero extra run.interrupted events.
	replayRes, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events:   []gen.EventEnvelope{batch[1]},
	})
	if err != nil {
		t.Fatalf("replay stale seq=2: %v", err)
	}
	if replayRes.Duplicates != 1 || len(replayRes.Rejected) != 0 || replayRes.AckSeq != 3 {
		t.Fatalf("replay result = %+v, want duplicates=1 rejected=0 ack_seq=3", replayRes)
	}
	if extra := drainSub(intSub); len(extra) != 0 {
		t.Fatalf("replay emitted %d extra run.interrupted events, want 0", len(extra))
	}

	// Fresh Ingestor (simulating restart with empty watermark cache) must still compute AckSeq=3.
	freshIng, err := syncingest.New(syncingest.Config{DB: h.db, Clock: h.clock})
	if err != nil {
		t.Fatalf("fresh syncingest.New: %v", err)
	}
	emptyRes, err := freshIng.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1})
	if err != nil {
		t.Fatalf("fresh empty IngestBatch: %v", err)
	}
	if emptyRes.AckSeq != 3 {
		t.Fatalf("restarted ingestor AckSeq = %d, want 3", emptyRes.AckSeq)
	}

	// Client-submitted internal tombstone type must be rejected as invalid input.
	_, err = h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{{
			Type:      syncingest.EventTypeRejectedStaleFence,
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       4,
			Fence:     4,
			At:        now,
			Data:      json.RawMessage(`{}`),
		}},
	})
	if !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("client tombstone event err = %v, want ErrInvalidInput", err)
	}
}

type failingUsageMeter struct {
	ports.UsageMeter
	recordErr error
	recordFn  func(ctx context.Context, rec ports.UsageRecord) (ports.UsageLedgerRecord, error)
}

func (f *failingUsageMeter) Record(ctx context.Context, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	if f.recordFn != nil {
		return f.recordFn(ctx, rec)
	}
	if f.recordErr != nil {
		return ports.UsageLedgerRecord{}, f.recordErr
	}
	return ports.UsageLedgerRecord{}, nil
}

type failingBus struct {
	ports.Bus
	publishErr error
	calls      atomic.Int64
}

func (b *failingBus) Publish(ctx context.Context, topic string, payload []byte) error {
	b.calls.Add(1)
	if b.publishErr != nil {
		return b.publishErr
	}
	return b.Bus.Publish(ctx, topic, payload)
}

// TestBugbot2_AtomicUsageMeteringRollbackAndSafePostCommitPublish verifies
// Finding 2: usage_ledger writes run atomically inside the IngestBatch SQL
// transaction (rolling back device_events, projections, and AckSeq on any
// metering failure with zero bus publication), and post-commit bus failures
// never fail an already-committed ack.
func TestBugbot2_AtomicUsageMeteringRollbackAndSafePostCommitPublish(t *testing.T) {
	t.Run("metering_failure_rolls_back_entire_batch_and_skips_bus", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		now := h.clock.Now()

		boom := errors.New("simulated metering failure")
		ing, err := syncingest.New(syncingest.Config{
			DB:         h.db,
			Bus:        h.bus,
			UsageMeter: &failingUsageMeter{recordErr: boom},
			Clock:      h.clock,
		})
		if err != nil {
			t.Fatalf("syncingest.New: %v", err)
		}

		sub, err := h.bus.Subscribe(ctx, string(gen.EventTypeRunStarted))
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		defer func() { _ = sub.Unsubscribe() }()

		_, err = ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:           string(gen.EventTypeRunStarted),
					AccountID:      testAcctAcme,
					DeviceID:       testDev1,
					Seq:            1,
					Fence:          1,
					At:             now,
					BotID:          testBotAtlas,
					ConversationID: testConv1,
					RunID:          testRun1,
					Data:           mustMarshal(t, gen.RunStartedEvent{RunID: testRun1, Status: "running", Origin: "chat"}),
				},
				{
					Type:      string(gen.EventTypeUsageRecorded),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        now.Add(time.Second),
					BotID:     testBotAtlas,
					RunID:     testRun1,
					Data: mustMarshal(t, map[string]any{
						"idempotency_key": "byok-rollback-1",
						"kind":            "llm",
						"hosted_by":       "byok",
						"provider":        "anthropic",
						"model":           "claude-sonnet-4-6",
						"input_tokens":    100,
						"output_tokens":   50,
					}),
				},
			},
		})
		if !errors.Is(err, boom) {
			t.Fatalf("IngestBatch err = %v, want %v", err, boom)
		}

		var devCnt, runCnt, ledgerCnt int64
		_ = h.db.Table("device_events").Where("account_id = ?", testAcctAcme).Count(&devCnt).Error
		_ = h.db.Table("runs").Where("account_id = ?", testAcctAcme).Count(&runCnt).Error
		_ = h.db.Table("usage_ledger").Where("account_id = ?", testAcctAcme).Count(&ledgerCnt).Error
		if devCnt != 0 || runCnt != 0 || ledgerCnt != 0 {
			t.Fatalf("transaction did not roll back: device_events=%d runs=%d usage_ledger=%d", devCnt, runCnt, ledgerCnt)
		}
		if got := len(drainSub(sub)); got != 0 {
			t.Fatalf("bus published %d events after rollback, want 0", got)
		}
		ackRes, err := ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1})
		if err != nil || ackRes.AckSeq != 0 {
			t.Fatalf("post-rollback empty ack = %+v err=%v, want ack_seq=0", ackRes, err)
		}
	})

	t.Run("sql_meter_unpriced_cloud_compute_rolls_back_batch", func(t *testing.T) {
		// withPrices=false -> missing compute:fly:standard in price_list -> ErrPriceNotFound inside tx!
		h := newTestHarness(t, false)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-unpriced",
			Provider:     "fly",
			Size:         "standard",
			State:        "running",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed fly computer: %v", err)
		}

		_, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        t0.Add(60 * time.Second),
				Data:      mustMarshal(t, map[string]any{"computer_id": testCompFly, "state": "stopped", "previous_state": "running", "provider": "fly"}),
			}},
		})
		if !errors.Is(err, ports.ErrPriceNotFound) {
			t.Fatalf("unpriced cloud compute err = %v, want ErrPriceNotFound", err)
		}
		var devCnt int64
		_ = h.db.Table("device_events").Where("account_id = ?", testAcctAcme).Count(&devCnt).Error
		if devCnt != 0 {
			t.Fatalf("device_events count = %d after ErrPriceNotFound rollback, want 0", devCnt)
		}
	})

	t.Run("post_commit_bus_failure_does_not_fail_ack", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		now := h.clock.Now()

		fb := &failingBus{Bus: h.bus, publishErr: errors.New("redis down")}
		ing, err := syncingest.New(syncingest.Config{
			DB:         h.db,
			Bus:        fb,
			UsageMeter: h.usageMeter,
			Clock:      h.clock,
			Logger:     telemetry.NewLogger("hugo-cloud-hub", telemetry.WithLogOutput(h.logBuf), telemetry.WithDisableOTelLogBridge()),
		})
		if err != nil {
			t.Fatalf("syncingest.New: %v", err)
		}

		res, err := ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:           string(gen.EventTypeRunStarted),
					AccountID:      testAcctAcme,
					DeviceID:       testDev1,
					Seq:            1,
					Fence:          1,
					At:             now,
					BotID:          testBotAtlas,
					ConversationID: testConv1,
					RunID:          testRun1,
					Data:           mustMarshal(t, gen.RunStartedEvent{RunID: testRun1, Status: "running", Origin: "chat"}),
				},
				{
					Type:      string(gen.EventTypeUsageRecorded),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       2,
					Fence:     1,
					At:        now.Add(time.Second),
					BotID:     testBotAtlas,
					RunID:     testRun1,
					Data: mustMarshal(t, map[string]any{
						"idempotency_key": "byok-post-commit-bus-fail",
						"kind":            "llm",
						"hosted_by":       "byok",
						"provider":        "anthropic",
						"model":           "claude-sonnet-4-6",
						"input_tokens":    500,
						"output_tokens":   200,
					}),
				},
			},
		})
		if err != nil {
			t.Fatalf("IngestBatch should succeed when post-commit bus fails, got err: %v", err)
		}
		if res.Accepted != 2 || res.AckSeq != 2 {
			t.Fatalf("res = %+v, want accepted=2 ack_seq=2", res)
		}
		if fb.calls.Load() == 0 {
			t.Fatalf("expected bus publish attempt after commit")
		}
		if !strings.Contains(h.logBuf.String(), "publish_error") {
			t.Fatalf("expected publish_error log entry, got:\n%s", h.logBuf.String())
		}
		var ledgerCnt int64
		_ = h.db.Table("usage_ledger").Where("account_id = ?", testAcctAcme).Count(&ledgerCnt).Error
		if ledgerCnt != 1 {
			t.Fatalf("usage_ledger count = %d, want 1", ledgerCnt)
		}
	})
}

type channelClock struct {
	mu   sync.RWMutex
	now  time.Time
	tick chan time.Time
}

func (c *channelClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

func (c *channelClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	c.tick <- t
}

func (c *channelClock) After(_ time.Duration) <-chan time.Time {
	return c.tick
}

// TestBugbot3_WireAppSchedulesPeriodicComputeHeartbeatRunner verifies Finding 3:
// WireApp registers the periodic compute heartbeat AddRoleRunner on RoleWorker
// and RoleAPI, sweeping running hugo_cloud computers across every active account
// via ports.WithAccount (and Postgres RLS app.account_id).
func TestBugbot3_WireAppSchedulesPeriodicComputeHeartbeatRunner(t *testing.T) {
	for _, role := range []app.Role{app.RoleWorker, app.RoleAPI} {
		t.Run(string(role), func(t *testing.T) {
			h := newTestHarness(t, true)
			t0 := h.clock.Now().Truncate(time.Second)

			// Seed running Fly computers in TWO distinct tenants (acme and beta).
			const compBeta = "01J000000000000000COMPBETA"
			for _, comp := range []computers.Computer{
				{
					ID:           testCompFly,
					AccountID:    testAcctAcme,
					Name:         "acme-fly",
					Provider:     "fly",
					Size:         "standard",
					State:        "running",
					Role:         "companion",
					LastActiveAt: &t0,
					CreatedAt:    t0,
				},
				{
					ID:           compBeta,
					AccountID:    testAcctBeta,
					Name:         "beta-fly",
					Provider:     "fly",
					Size:         "standard",
					State:        "running",
					Role:         "companion",
					LastActiveAt: &t0,
					CreatedAt:    t0,
				},
			} {
				if err := h.db.Create(&comp).Error; err != nil {
					t.Fatalf("seed computer %s: %v", comp.ID, err)
				}
			}

			clk := &channelClock{now: t0, tick: make(chan time.Time, 4)}
			noExportOpts := app.WithTelemetryOptions(
				telemetry.WithEndpoint("http://127.0.0.1:1"),
				telemetry.WithExportTimeout(50*time.Millisecond),
				telemetry.WithMetricInterval(time.Hour),
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithSetGlobal(false),
				telemetry.WithDisableRetry(),
			)
			cloudApp, err := app.New(context.Background(), app.Config{
				Role:            role,
				Env:             "test",
				ServiceName:     "hugo-cloud-" + string(role),
				ListenAddr:      "127.0.0.1:0",
				BaseURL:         "https://hugo.localtest.me",
				ShutdownTimeout: time.Second,
			}, noExportOpts, app.WithClock(clk), app.WithRegistrations(
				func(a *app.App) {
					a.Bus = h.bus
					a.Repos.Register("core.store", h.coreStore)
					a.Repos.Register("billing.meter", h.usageMeter)
				},
				syncingest.WireApp,
			))
			if err != nil {
				t.Fatalf("app.New(%s): %v", role, err)
			}
			defer func() { _ = cloudApp.Close(context.Background()) }()

			if raw, ok := cloudApp.Repos.Lookup(syncingest.RepoNameIngestor); !ok || raw == nil {
				t.Fatalf("WireApp did not register %s on %s", syncingest.RepoNameIngestor, role)
			}

			serveCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			serveErrCh := make(chan error, 1)
			go func() {
				serveErrCh <- cloudApp.Serve(serveCtx)
			}()

			// Trigger one 60-second heartbeat tick on the wired RoleRunner.
			clk.Advance(60 * time.Second)

			deadline := time.Now().Add(3 * time.Second)
			for {
				var acmeCnt, betaCnt int64
				_ = h.db.Table("usage_ledger").Where("account_id = ? AND kind = ? AND hosted_by = ?", testAcctAcme, "computer", "hugo_cloud").Count(&acmeCnt).Error
				_ = h.db.Table("usage_ledger").Where("account_id = ? AND kind = ? AND hosted_by = ?", testAcctBeta, "computer", "hugo_cloud").Count(&betaCnt).Error
				if acmeCnt == 1 && betaCnt == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("periodic compute runner on %s did not meter both tenants: acme=%d beta=%d", role, acmeCnt, betaCnt)
				}
				time.Sleep(15 * time.Millisecond)
			}

			cancel()
			select {
			case err := <-serveErrCh:
				if err != nil && !errors.Is(err, context.Canceled) {
					t.Fatalf("Serve(%s) exited with error: %v", role, err)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("Serve(%s) did not shut down cleanly", role)
			}
		})
	}
}

// TestBugbot4_ComputerStateWindowAccuracyAndIdlePreservation verifies all 3
// parts of Finding 4:
//
//	(a) ev.PreviousState is preserved when lifecycle.Manager already set DB state="stopped"
//	(b) waking from "stopped" (even with heartbeat=true) never bills the stopped period
//	(c) heartbeats and MeterRunningComputers never mutate computers.last_active_at,
//	    preserving EvaluateIdle's 15m timeout, AND wake bumping last_active_at while
//	    already running never drops unbilled runtime.
func TestBugbot4_ComputerStateWindowAccuracyAndIdlePreservation(t *testing.T) {
	t.Run("preserve_previous_state_when_db_already_stopped", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-race",
			Provider:     "fly",
			Size:         "standard",
			State:        "stopped", // lifecycle.Manager already updated DB to stopped
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Agent stop event carries previous_state="running" at t0+120s.
		_, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        t0.Add(120 * time.Second),
				Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
			}},
		})
		if err != nil {
			t.Fatalf("IngestBatch stop: %v", err)
		}

		var row meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND kind = ? AND computer_id = ?", testAcctAcme, "computer", testCompFly).Take(&row).Error; err != nil {
			t.Fatalf("expected final stop window to be billed: %v", err)
		}
		if row.Seconds == nil || *row.Seconds != 120 || row.BilledCostMicros != 3600 {
			t.Fatalf("stop billing = {secs:%v billed:%d}, want secs=120 billed=3600", row.Seconds, row.BilledCostMicros)
		}
	})

	t.Run("wake_from_stopped_never_bills_stopped_interval", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:           testCompFly,
			AccountID:    testAcctAcme,
			Name:         "fly-wake",
			Provider:     "fly",
			Size:         "standard",
			State:        "stopped",
			Role:         "companion",
			LastActiveAt: &t0,
			CreatedAt:    t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// Wake 2 hours later with heartbeat=true (both explicit previous_state="stopped" and omitted previous_state).
		_, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       1,
					Fence:     1,
					At:        t0.Add(2 * time.Hour),
					Data: mustMarshal(t, map[string]any{
						"computer_id":    testCompFly,
						"state":          "running",
						"previous_state": "stopped",
						"provider":       "fly",
						"heartbeat":      true,
					}),
				},
			},
		})
		if err != nil {
			t.Fatalf("IngestBatch wake: %v", err)
		}

		var cnt int64
		_ = h.db.Table("usage_ledger").Where("account_id = ? AND kind = ?", testAcctAcme, "computer").Count(&cnt).Error
		if cnt != 0 {
			t.Fatalf("wake from stopped billed %d rows, want 0", cnt)
		}

		// Also test omitted previous_state when DB state is stopped and heartbeat=true.
		if err := h.db.Model(&computers.Computer{}).Where("id = ?", testCompFly).Update("state", "stopped").Error; err != nil {
			t.Fatalf("reset stopped: %v", err)
		}
		_, err = h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       2,
				Fence:     1,
				At:        t0.Add(4 * time.Hour),
				Data: mustMarshal(t, map[string]any{
					"computer_id": testCompFly,
					"state":       "running",
					"provider":    "fly",
					"heartbeat":   true,
				}),
			}},
		})
		if err != nil {
			t.Fatalf("IngestBatch wake omitted prev: %v", err)
		}
		_ = h.db.Table("usage_ledger").Where("account_id = ? AND kind = ?", testAcctAcme, "computer").Count(&cnt).Error
		if cnt != 0 {
			t.Fatalf("wake with omitted prevState from DB stopped billed %d rows, want 0", cnt)
		}
	})

	t.Run("heartbeats_preserve_last_active_at_and_wake_bump_loses_zero_runtime", func(t *testing.T) {
		h := newTestHarness(t, true)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		t0 := h.clock.Now().Truncate(time.Second)

		if err := h.db.Create(&computers.Computer{
			ID:        testCompFly,
			AccountID: testAcctAcme,
			Name:      "fly-idle",
			Provider:  "fly",
			Size:      "standard",
			State:     "stopped",
			Role:      "companion",
			CreatedAt: t0,
		}).Error; err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		// 1. Start at t0 -> last_active_at becomes t0.
		_, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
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
		})
		if err != nil {
			t.Fatalf("start: %v", err)
		}

		// 2. Heartbeat at t0+60s -> bills 60s, MUST NOT advance last_active_at.
		_, err = h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeComputerState),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       2,
				Fence:     1,
				At:        t0.Add(60 * time.Second),
				Data:      mustMarshal(t, map[string]any{"computer_id": testCompFly, "state": "running", "provider": "fly", "heartbeat": true}),
			}},
		})
		if err != nil {
			t.Fatalf("heartbeat: %v", err)
		}
		var comp computers.Computer
		_ = h.db.Where("id = ?", testCompFly).Take(&comp).Error
		if comp.LastActiveAt == nil || !comp.LastActiveAt.UTC().Equal(t0) {
			t.Fatalf("heartbeat mutated last_active_at = %v, want untouched %v", comp.LastActiveAt, t0)
		}

		// 3. MeterRunningComputers at t0+120s -> bills [t0+60s, t0+120s), MUST NOT advance last_active_at.
		n, err := h.ing.MeterRunningComputers(ctx, t0.Add(120*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("MeterRunningComputers(t0+120s) = (%d, %v), want (1, nil)", n, err)
		}
		_ = h.db.Where("id = ?", testCompFly).Take(&comp).Error
		if comp.LastActiveAt == nil || !comp.LastActiveAt.UTC().Equal(t0) {
			t.Fatalf("MeterRunningComputers mutated last_active_at = %v, want untouched %v", comp.LastActiveAt, t0)
		}

		// 4. Simulate lifecycle.Manager.wake bumping last_active_at to t0+150s while already running.
		bumped := t0.Add(150 * time.Second)
		if err := h.db.Model(&computers.Computer{}).Where("id = ?", testCompFly).Update("last_active_at", bumped).Error; err != nil {
			t.Fatalf("bump last_active_at: %v", err)
		}
		// Next sweep at t0+180s must still bill FULL 60s [t0+120s, t0+180s) (no 30s gap lost!).
		n, err = h.ing.MeterRunningComputers(ctx, t0.Add(180*time.Second))
		if err != nil || n != 1 {
			t.Fatalf("MeterRunningComputers(t0+180s) = (%d, %v), want (1, nil)", n, err)
		}

		// 5. Stop at t0+210s (+30s), stay stopped 1h, wake at t0+1h+210s, heartbeat at t0+1h+270s (+60s).
		_, err = h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       3,
					Fence:     1,
					At:        t0.Add(210 * time.Second),
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "stopped", PreviousState: "running", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       4,
					Fence:     1,
					At:        t0.Add(time.Hour + 210*time.Second),
					Data:      mustMarshal(t, gen.ComputerStateEvent{ComputerID: testCompFly, State: "running", PreviousState: "stopped", Provider: "fly"}),
				},
				{
					Type:      string(gen.EventTypeComputerState),
					AccountID: testAcctAcme,
					DeviceID:  testDev1,
					Seq:       5,
					Fence:     1,
					At:        t0.Add(time.Hour + 270*time.Second),
					Data:      mustMarshal(t, map[string]any{"computer_id": testCompFly, "state": "running", "provider": "fly", "heartbeat": true}),
				},
			},
		})
		if err != nil {
			t.Fatalf("stop/wake/heartbeat sequence: %v", err)
		}

		var totalSecs int64
		if err := h.db.Table("usage_ledger").
			Select("COALESCE(SUM(seconds), 0)").
			Where("account_id = ? AND kind = ? AND computer_id = ?", testAcctAcme, "computer", testCompFly).
			Scan(&totalSecs).Error; err != nil {
			t.Fatalf("sum seconds: %v", err)
		}
		// 60 + 60 + 60 + 30 + 60 = 270s (never billing the 1h stopped gap, never losing the 30s bump).
		if totalSecs != 270 {
			t.Fatalf("total billed seconds = %d, want 270", totalSecs)
		}
	})
}

// TestBugbot5_BYOKFlyAndE2BCompanionsBilledZeroCloud verifies Finding 5:
// Fly and E2B companions marked via Role ("own_provider", "byok_companion") or
// Provider/ProviderRef ("own:", "byok:") are classified as HostedByBYOK with
// billed_cost_micros=0, zero cloud included-hours, and zero usage_budgets alerts/hard-stops.
func TestBugbot5_BYOKFlyAndE2BCompanionsBilledZeroCloud(t *testing.T) {
	h := newTestHarness(t, true)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	t0 := h.clock.Now().Truncate(time.Second)

	// Install an aggressive hard-stop budget ($0.000001) to prove BYOK compute never trips it.
	if _, err := h.usageMeter.Budgets().PutIfVersion(ctx, ports.UsageBudget{
		AccountID:          testAcctAcme,
		MonthlyLimitMicros: 1,
		AlertThresholdPct:  1,
		HardStopEnabled:    true,
	}, 0); err != nil {
		t.Fatalf("PutIfVersion budget: %v", err)
	}
	threshSub, err := h.bus.Subscribe(ctx, string(ports.BudgetEventThreshold))
	if err != nil {
		t.Fatalf("subscribe budget threshold: %v", err)
	}
	defer func() { _ = threshSub.Unsubscribe() }()
	exceedSub, err := h.bus.Subscribe(ctx, string(ports.BudgetEventExceeded))
	if err != nil {
		t.Fatalf("subscribe budget exceeded: %v", err)
	}
	defer func() { _ = exceedSub.Unsubscribe() }()

	byokRef := "byok:e2b-box-9"
	byokComps := []computers.Computer{
		{ID: "01J0000000000000000BYOKFL1", AccountID: testAcctAcme, Name: "own-fly-role", Provider: "fly", Size: "standard", State: "running", Role: "own_provider", LastActiveAt: &t0, CreatedAt: t0},
		{ID: "01J0000000000000000BYOKE21", AccountID: testAcctAcme, Name: "byok-e2b-role", Provider: "e2b", Size: "small", State: "running", Role: "byok_companion", LastActiveAt: &t0, CreatedAt: t0},
		{ID: "01J0000000000000000BYOKFL2", AccountID: testAcctAcme, Name: "own-fly-prov", Provider: "own:fly", Size: "standard", State: "running", Role: "companion", LastActiveAt: &t0, CreatedAt: t0},
		{ID: "01J0000000000000000BYOKE22", AccountID: testAcctAcme, Name: "byok-e2b-ref", Provider: "e2b", ProviderRef: &byokRef, Size: "small", State: "running", Role: "companion", LastActiveAt: &t0, CreatedAt: t0},
	}
	for _, c := range byokComps {
		if err := h.db.Create(&c).Error; err != nil {
			t.Fatalf("seed BYOK computer %s: %v", c.ID, err)
		}
	}

	swept, err := h.ing.MeterRunningComputers(ctx, t0.Add(60*time.Second))
	if err != nil {
		t.Fatalf("MeterRunningComputers: %v", err)
	}
	if swept != 4 {
		t.Fatalf("MeterRunningComputers swept = %d, want 4", swept)
	}

	// Send terminal stop events at t0+90s (attempting to claim plain provider="fly"/"e2b" in payload).
	var stopEvents []gen.EventEnvelope
	for i, c := range byokComps {
		stopEvents = append(stopEvents, gen.EventEnvelope{
			Type:      string(gen.EventTypeComputerState),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       int64(i + 1),
			Fence:     1,
			At:        t0.Add(90 * time.Second),
			Data: mustMarshal(t, gen.ComputerStateEvent{
				ComputerID:    c.ID,
				State:         "stopped",
				PreviousState: "running",
				Provider:      strings.TrimPrefix(c.Provider, "own:"),
			}),
		})
	}
	if _, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: stopEvents}); err != nil {
		t.Fatalf("IngestBatch BYOK stops: %v", err)
	}

	var rows []meter.UsageLedgerRow
	if err := h.db.Where("account_id = ? AND kind = ?", testAcctAcme, "computer").Find(&rows).Error; err != nil {
		t.Fatalf("query usage_ledger: %v", err)
	}
	if len(rows) != 8 {
		t.Fatalf("BYOK computer usage rows = %d, want 8 (4 heartbeat + 4 stop)", len(rows))
	}
	for _, r := range rows {
		if r.HostedBy != string(ports.HostedByBYOK) {
			t.Fatalf("BYOK companion row hosted_by = %q, want byok (row=%+v)", r.HostedBy, r)
		}
		if r.BilledCostMicros != 0 || r.MarkupMicros != 0 || r.CostMicros != 0 {
			t.Fatalf("BYOK companion incurred cloud billing: billed=%d markup=%d cost=%d", r.BilledCostMicros, r.MarkupMicros, r.CostMicros)
		}
		if r.EstimatedProviderCostMicros <= 0 {
			t.Fatalf("BYOK companion missing estimated_provider_cost_micros: %+v", r)
		}
	}

	var cloudCnt int64
	_ = h.db.Table("usage_ledger").Where("account_id = ? AND hosted_by = ?", testAcctAcme, string(ports.HostedByHugoCloud)).Count(&cloudCnt).Error
	if cloudCnt != 0 {
		t.Fatalf("cloud usage_ledger rows = %d, want 0", cloudCnt)
	}
	if len(drainSub(threshSub)) != 0 || len(drainSub(exceedSub)) != 0 {
		t.Fatalf("BYOK compute must never trigger usage_budgets threshold or exceeded events")
	}
}

// TestBugbot6_StaleFenceNeverClobbersTerminalRunsOrDuplicatesEvents verifies
// Finding 6: already-terminal runs ("done", "failed", "cancelled", "interrupted")
// are never clobbered by stale-fence events; multiple stale events for one
// running run in a single batch publish only ONE run.interrupted event; and
// missing runs without a valid tenant bot never emit run.interrupted.
func TestBugbot6_StaleFenceNeverClobbersTerminalRunsOrDuplicatesEvents(t *testing.T) {
	h := newTestHarness(t, false)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now()
	origEnded := now.Add(-30 * time.Second).UTC().Truncate(time.Microsecond)

	if err := h.db.Create(&devices.BotLease{
		BotID:     testBotAtlas,
		AccountID: testAcctAcme,
		DeviceID:  testDev1,
		Fence:     5,
		ExpiresAt: now.Add(time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed bot_lease: %v", err)
	}

	terminalCases := []struct {
		id     string
		status string
	}{
		{"01J0000000000000000RUNDONE", "done"},
		{"01J0000000000000000RUNFAIL", "failed"},
		{"01J0000000000000000RUNCANC", "cancelled"},
		{"01J0000000000000000RUNINTR", "interrupted"},
	}
	for _, tc := range terminalCases {
		end := origEnded
		if err := h.db.Create(&bots.Run{
			ID:             tc.id,
			AccountID:      testAcctAcme,
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			Origin:         "chat",
			Status:         tc.status,
			Fence:          2,
			StartedAt:      now.Add(-time.Minute),
			EndedAt:        &end,
		}).Error; err != nil {
			t.Fatalf("seed terminal run %s: %v", tc.id, err)
		}
	}

	intSub, err := h.bus.Subscribe(ctx, string(gen.EventTypeRunInterrupted))
	if err != nil {
		t.Fatalf("subscribe run.interrupted: %v", err)
	}
	defer func() { _ = intSub.Unsubscribe() }()

	// 1. Stale events targeting already-terminal runs must not clobber them or emit run.interrupted.
	var staleTerminalEvents []gen.EventEnvelope
	for i, tc := range terminalCases {
		staleTerminalEvents = append(staleTerminalEvents, gen.EventEnvelope{
			Type:           string(gen.EventTypeRunDelta),
			AccountID:      testAcctAcme,
			DeviceID:       testDev1,
			Seq:            int64(i + 1),
			Fence:          2,
			At:             now,
			BotID:          testBotAtlas,
			ConversationID: testConv1,
			RunID:          tc.id,
			Data:           mustMarshal(t, gen.RunDeltaEvent{RunID: tc.id, Status: "running"}),
		})
	}
	res1, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{DeviceID: testDev1, Events: staleTerminalEvents})
	if err != nil {
		t.Fatalf("IngestBatch stale terminal runs: %v", err)
	}
	if len(res1.Rejected) != 4 || len(res1.InterruptedRunIDs) != 0 || res1.AckSeq != 4 {
		t.Fatalf("res1 = %+v, want rejected=4 interrupted=0 ack_seq=4", res1)
	}
	if got := len(drainSub(intSub)); got != 0 {
		t.Fatalf("stale events for already-terminal runs emitted %d run.interrupted events, want 0", got)
	}
	for _, tc := range terminalCases {
		var r bots.Run
		if err := h.db.Where("id = ?", tc.id).Take(&r).Error; err != nil {
			t.Fatalf("load run %s: %v", tc.id, err)
		}
		if r.Status != tc.status || r.EndedAt == nil || !r.EndedAt.UTC().Equal(origEnded) {
			t.Fatalf("terminal run %s clobbered: status=%q ended_at=%v, want %q / %v", tc.id, r.Status, r.EndedAt, tc.status, origEnded)
		}
	}

	// 2. Three stale events for ONE active run in a single batch must emit exactly ONE run.interrupted.
	const activeRun = "01J0000000000000000RUNACTV"
	if err := h.db.Create(&bots.Run{
		ID:             activeRun,
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConv1,
		Origin:         "chat",
		Status:         "running",
		Fence:          2,
		StartedAt:      now.Add(-time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed active run: %v", err)
	}
	res2, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{Type: string(gen.EventTypeRunDelta), AccountID: testAcctAcme, DeviceID: testDev1, Seq: 5, Fence: 2, At: now, BotID: testBotAtlas, RunID: activeRun, Data: mustMarshal(t, gen.RunDeltaEvent{RunID: activeRun, Status: "running"})},
			{Type: string(gen.EventTypeRunDelta), AccountID: testAcctAcme, DeviceID: testDev1, Seq: 6, Fence: 2, At: now, BotID: testBotAtlas, RunID: activeRun, Data: mustMarshal(t, gen.RunDeltaEvent{RunID: activeRun, Status: "running"})},
			{Type: string(gen.EventTypeRunDelta), AccountID: testAcctAcme, DeviceID: testDev1, Seq: 7, Fence: 2, At: now, BotID: testBotAtlas, RunID: activeRun, Data: mustMarshal(t, gen.RunDeltaEvent{RunID: activeRun, Status: "running"})},
		},
	})
	if err != nil {
		t.Fatalf("IngestBatch multi-stale active run: %v", err)
	}
	if len(res2.InterruptedRunIDs) != 1 || res2.AckSeq != 7 {
		t.Fatalf("res2 = %+v, want 1 interrupted run and ack_seq=7", res2)
	}
	if got := len(drainSub(intSub)); got != 1 {
		t.Fatalf("3 stale events for same run emitted %d run.interrupted events, want 1", got)
	}

	// 3. Stale event for a missing run whose bot is NOT owned by acct (lease exists for missing/deleted bot)
	// must emit ZERO run.interrupted events and insert ZERO rows.
	const ghostBot = "01J000000000000000GHOSTBOT"
	const ghostRun = "01J000000000000000GHOSTRUN"
	if err := h.db.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
		t.Fatalf("disable fk for ghost lease setup: %v", err)
	}
	if err := h.db.Create(&devices.BotLease{
		BotID:     ghostBot,
		AccountID: testAcctAcme,
		DeviceID:  testDev1,
		Fence:     5,
		ExpiresAt: now.Add(time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed ghost bot lease: %v", err)
	}
	_ = h.db.Exec("PRAGMA foreign_keys = ON").Error

	res3, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{{
			Type:      string(gen.EventTypeRunDelta),
			AccountID: testAcctAcme,
			DeviceID:  testDev1,
			Seq:       8,
			Fence:     2,
			At:        now,
			BotID:     ghostBot,
			RunID:     ghostRun,
			Data:      mustMarshal(t, gen.RunDeltaEvent{RunID: ghostRun, Status: "running"}),
		}},
	})
	if err != nil {
		t.Fatalf("IngestBatch ghost bot stale event: %v", err)
	}
	if len(res3.Rejected) != 1 || len(res3.InterruptedRunIDs) != 0 || res3.AckSeq != 8 {
		t.Fatalf("res3 = %+v, want rejected=1 interrupted=0 ack_seq=8", res3)
	}
	if got := len(drainSub(intSub)); got != 0 {
		t.Fatalf("missing bot stale run emitted %d run.interrupted events, want 0", got)
	}
	var ghostCnt int64
	_ = h.db.Table("runs").Where("id = ?", ghostRun).Count(&ghostCnt).Error
	if ghostCnt != 0 {
		t.Fatalf("ghost run row inserted: count=%d, want 0", ghostCnt)
	}
}

// TestBugbot7_OutOfOrderGapBatchesMonotonicProjections verifies Finding 7:
// Terminal events arriving in a gap batch before creation events upsert minimal
// stub rows, and late-arriving creation events preserve terminal status while
// backfilling creation metadata (runs, approvals, routine_runs).
func TestBugbot7_OutOfOrderGapBatchesMonotonicProjections(t *testing.T) {
	h := newTestHarness(t, false)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now().UTC().Truncate(time.Microsecond)

	const (
		oooRun  = "01J0000000000000000OOORUN1"
		oooAppr = "01J0000000000000000OOOAPP1"
		oooFire = "fire-ooo-1"
		oooPau  = "fire-ooo-paused-1"
		oooCall = "01J0000000000000000OOOCAL1"
	)

	// Batch A (seqs 2, 4, 6, 8): terminal events arrive BEFORE creation events!
	resA, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:           string(gen.EventTypeRunFinished),
				AccountID:      testAcctAcme,
				DeviceID:       testDev1,
				Seq:            2,
				Fence:          1,
				At:             now.Add(10 * time.Second),
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          oooRun,
				Data: mustMarshal(t, gen.RunFinishedEvent{
					RunID:   oooRun,
					Status:  "done",
					EndedAt: now.Add(10 * time.Second).Format(time.RFC3339Nano),
				}),
			},
			{
				Type:      string(gen.EventTypeApprovalAnswered),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       4,
				Fence:     1,
				At:        now.Add(12 * time.Second),
				BotID:     testBotAtlas,
				RunID:     oooRun,
				Data: mustMarshal(t, gen.ApprovalAnsweredEvent{
					ID:         oooAppr,
					Answer:     "allow_once",
					AnsweredBy: "owner",
					AnsweredAt: now.Add(12 * time.Second).Format(time.RFC3339Nano),
				}),
			},
			{
				Type:      string(gen.EventTypeRoutineRunFinished),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       6,
				Fence:     1,
				At:        now.Add(15 * time.Second),
				BotID:     testBotAtlas,
				RunID:     oooRun,
				Data: mustMarshal(t, gen.RoutineRunFinishedEvent{
					FireID:    oooFire,
					RoutineID: testRoutine1,
					Status:    "done",
				}),
			},
			{
				Type:      string(gen.EventTypeRoutinePaused),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       8,
				Fence:     1,
				At:        now.Add(18 * time.Second),
				BotID:     testBotAtlas,
				Data: mustMarshal(t, gen.RoutinePausedEvent{
					FireID:    oooPau,
					RoutineID: testRoutine1,
					Status:    "paused",
				}),
			},
		},
	})
	if err != nil {
		t.Fatalf("Batch A (terminal before create): %v", err)
	}
	if resA.Accepted != 4 || resA.AckSeq != 0 {
		t.Fatalf("Batch A result = %+v, want accepted=4 ack_seq=0 (gap at seq 1)", resA)
	}

	// Verify stub terminal rows were materialized immediately.
	var run bots.Run
	if err := h.db.Where("id = ?", oooRun).Take(&run).Error; err != nil || run.Status != "done" || run.EndedAt == nil {
		t.Fatalf("stub run = %+v err=%v, want status=done ended_at!=nil", run, err)
	}
	var appr approvals.Approval
	if err := h.db.Where("id = ?", oooAppr).Take(&appr).Error; err != nil || appr.Status != approvals.ApprovalStatusAnswered {
		t.Fatalf("stub approval = %+v err=%v, want status=answered", appr, err)
	}
	var rtnFin, rtnPau routines.RoutineRun
	if err := h.db.Where("fire_id = ?", oooFire).Take(&rtnFin).Error; err != nil || rtnFin.Status != "done" {
		t.Fatalf("stub routine_run finished = %+v err=%v, want status=done", rtnFin, err)
	}
	if err := h.db.Where("fire_id = ?", oooPau).Take(&rtnPau).Error; err != nil || rtnPau.Status != "paused" {
		t.Fatalf("stub routine_run paused = %+v err=%v, want status=paused", rtnPau, err)
	}

	// Batch B (seqs 1, 3, 5, 7): late-arriving creation events fill the gaps!
	resB, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:           string(gen.EventTypeRunStarted),
				AccountID:      testAcctAcme,
				DeviceID:       testDev1,
				Seq:            1,
				Fence:          1,
				At:             now,
				BotID:          testBotAtlas,
				ConversationID: testConv1,
				RunID:          oooRun,
				Data: mustMarshal(t, gen.RunStartedEvent{
					RunID:     oooRun,
					Status:    "running",
					Origin:    "routine",
					StartedAt: now.Format(time.RFC3339Nano),
				}),
			},
			{
				Type:      string(gen.EventTypeApprovalRequested),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       3,
				Fence:     1,
				At:        now.Add(2 * time.Second),
				BotID:     testBotAtlas,
				RunID:     oooRun,
				Data: mustMarshal(t, gen.ApprovalRequestedEvent{
					ID:         oooAppr,
					ToolCallID: oooCall,
					Kind:       "shell",
					Summary:    "Run deploy command?",
				}),
			},
			{
				Type:      string(gen.EventTypeRoutineFired),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       5,
				Fence:     1,
				At:        now.Add(3 * time.Second),
				BotID:     testBotAtlas,
				RunID:     oooRun,
				Data: mustMarshal(t, gen.RoutineFiredEvent{
					FireID:      oooFire,
					RoutineID:   testRoutine1,
					TriggerID:   "01J000000000000000000TRIG1",
					ScheduledAt: now.Add(3 * time.Second).Format(time.RFC3339Nano),
					Status:      "running",
				}),
			},
			{
				Type:      string(gen.EventTypeRoutineFired),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       7,
				Fence:     1,
				At:        now.Add(4 * time.Second),
				BotID:     testBotAtlas,
				Data: mustMarshal(t, gen.RoutineFiredEvent{
					FireID:      oooPau,
					RoutineID:   testRoutine1,
					TriggerID:   "01J000000000000000000TRIG2",
					ScheduledAt: now.Add(4 * time.Second).Format(time.RFC3339Nano),
					Status:      "running",
				}),
			},
		},
	})
	if err != nil {
		t.Fatalf("Batch B (late creation events): %v", err)
	}
	if resB.Accepted != 4 || resB.AckSeq != 8 {
		t.Fatalf("Batch B result = %+v, want accepted=4 ack_seq=8", resB)
	}

	// Assert ALL terminal states were preserved AND creation metadata was backfilled.
	_ = h.db.Where("id = ?", oooRun).Take(&run).Error
	if run.Status != "done" || run.Origin != "routine" || !run.StartedAt.UTC().Equal(now) {
		t.Fatalf("run after late run.started = %+v, want status=done origin=routine started_at=%v", run, now)
	}
	_ = h.db.Where("id = ?", oooAppr).Take(&appr).Error
	if appr.Status != approvals.ApprovalStatusAnswered || appr.Answer == nil || *appr.Answer != "allow_once" || appr.Summary != "Run deploy command?" {
		t.Fatalf("approval after late approval.requested = %+v, want status=answered answer=allow_once summary backfilled", appr)
	}
	_ = h.db.Where("fire_id = ?", oooFire).Take(&rtnFin).Error
	if rtnFin.Status != "done" || strings.TrimSpace(rtnFin.TriggerID) != "01J000000000000000000TRIG1" {
		t.Fatalf("routine_run finished after late fired = %+v, want status=done trigger backfilled", rtnFin)
	}
	_ = h.db.Where("fire_id = ?", oooPau).Take(&rtnPau).Error
	if rtnPau.Status != "paused" || strings.TrimSpace(rtnPau.TriggerID) != "01J000000000000000000TRIG2" {
		t.Fatalf("routine_run paused after late fired = %+v, want status=paused trigger backfilled", rtnPau)
	}
}

// TestBugbot8_FenceEnforcedWhenEnvelopeOmitsBotID verifies Finding 8:
// Stale lease holders cannot bypass bot_leases fencing by omitting env.BotID —
// checkFenceTx resolves bot_id via runs, conversations, approvals, and routines.
func TestBugbot8_FenceEnforcedWhenEnvelopeOmitsBotID(t *testing.T) {
	h := newTestHarness(t, false)
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	now := h.clock.Now()

	if err := h.db.Create(&devices.BotLease{
		BotID:     testBotAtlas,
		AccountID: testAcctAcme,
		DeviceID:  testDev1,
		Fence:     5,
		ExpiresAt: now.Add(time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed bot_lease: %v", err)
	}
	if err := h.db.Create(&bots.Run{
		ID:             testRun1,
		AccountID:      testAcctAcme,
		BotID:          testBotAtlas,
		ConversationID: testConv1,
		Origin:         "chat",
		Status:         "running",
		Fence:          2,
		StartedAt:      now.Add(-time.Minute),
	}).Error; err != nil {
		t.Fatalf("seed run: %v", err)
	}
	const seededAppr = "01J0000000000000000APPRFN1"
	if err := h.db.Create(&approvals.Approval{
		ID:         seededAppr,
		AccountID:  testAcctAcme,
		RunID:      testRun1,
		ToolCallID: "01J0000000000000000CALLFN1",
		Kind:       "tool",
		Summary:    "open approval",
		Detail:     approvals.JSONBytes(`{}`),
		Status:     approvals.ApprovalStatusOpen,
		CreatedAt:  now,
	}).Error; err != nil {
		t.Fatalf("seed approval: %v", err)
	}

	// All 4 stale-fence events deliberately omit BotID on both envelope and data.
	res, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
		DeviceID: testDev1,
		Events: []gen.EventEnvelope{
			{
				Type:      string(gen.EventTypeMessageCreated),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     2,
				At:        now,
				Data: mustMarshal(t, gen.MessageCreatedEvent{
					ID:             testMsg1,
					Role:           "assistant",
					ConversationID: testConv1,
					Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "bypass attempt"}},
				}),
			},
			{
				Type:      string(gen.EventTypeRunFinished),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       2,
				Fence:     2,
				At:        now.Add(time.Second),
				Data:      mustMarshal(t, gen.RunFinishedEvent{RunID: testRun1, Status: "done"}),
			},
			{
				Type:      string(gen.EventTypeApprovalAnswered),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       3,
				Fence:     2,
				At:        now.Add(2 * time.Second),
				Data:      mustMarshal(t, gen.ApprovalAnsweredEvent{ID: seededAppr, Answer: "allow_always"}),
			},
			{
				Type:      string(gen.EventTypeRoutineFired),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       4,
				Fence:     2,
				At:        now.Add(3 * time.Second),
				Data:      mustMarshal(t, gen.RoutineFiredEvent{FireID: "fire-stale-no-bot", RoutineID: testRoutine1}),
			},
		},
	})
	if err != nil {
		t.Fatalf("IngestBatch omitted bot_id: %v", err)
	}
	if res.Accepted != 0 || len(res.Rejected) != 4 || res.AckSeq != 4 {
		t.Fatalf("res = %+v, want accepted=0 rejected=4 ack_seq=4", res)
	}
	for i, r := range res.Rejected {
		if r.Reason != syncingest.ReasonStaleFence || r.BotID != testBotAtlas || r.CurrentFence != 5 {
			t.Fatalf("rejected[%d] = %+v, want stale_fence bot=%s current=5", i, r, testBotAtlas)
		}
	}

	var msgCnt, rtnCnt int64
	_ = h.db.Table("messages").Where("account_id = ?", testAcctAcme).Count(&msgCnt).Error
	_ = h.db.Table("routine_runs").Where("account_id = ?", testAcctAcme).Count(&rtnCnt).Error
	if msgCnt != 0 || rtnCnt != 0 {
		t.Fatalf("stale events bypassing bot_id polluted tables: messages=%d routine_runs=%d", msgCnt, rtnCnt)
	}
	var appr approvals.Approval
	_ = h.db.Where("id = ?", seededAppr).Take(&appr).Error
	if appr.Status != approvals.ApprovalStatusOpen {
		t.Fatalf("stale approval.answered mutated approval status to %q, want open", appr.Status)
	}
	var run bots.Run
	_ = h.db.Where("id = ?", testRun1).Take(&run).Error
	if run.Status != "interrupted" {
		t.Fatalf("run status = %q, want interrupted (not done)", run.Status)
	}
}

// TestBugbot9_BYOKFallbackCostRecordedAtomicallyInTenantTx verifies Finding 9:
// BYOK fallback estimated_provider_cost_micros is written atomically inside the
// tenant-scoped transaction (never via an unscoped post-commit UPDATE), and any
// fallback update error rolls back the batch.
func TestBugbot9_BYOKFallbackCostRecordedAtomicallyInTenantTx(t *testing.T) {
	t.Run("sql_meter_writes_fallback_cost_in_single_tx_insert", func(t *testing.T) {
		h := newTestHarness(t, false) // empty price_list forces BYOK fallback estimate path
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		now := h.clock.Now()

		var updateOutsideTx atomic.Int64
		cbName := "bugbot9_check_no_unscoped_usage_update"
		if err := h.db.Callback().Update().Before("gorm:update").Register(cbName, func(tx *gorm.DB) {
			if tx.Statement != nil && tx.Statement.Table == "usage_ledger" {
				if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
					updateOutsideTx.Add(1)
				}
			}
		}); err != nil {
			t.Fatalf("register callback: %v", err)
		}
		t.Cleanup(func() { _ = h.db.Callback().Update().Remove(cbName) })

		res, err := h.ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeUsageRecorded),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        now,
				BotID:     testBotAtlas,
				RunID:     testRun1,
				Data: mustMarshal(t, map[string]any{
					"idempotency_key":                "byok-custom-model-fallback-1",
					"kind":                           "llm",
					"hosted_by":                      "byok",
					"provider":                       "custom-llm",
					"model":                          "unpriced-custom-v1",
					"input_tokens":                   1000,
					"output_tokens":                  500,
					"estimated_provider_cost_micros": 42000,
				}),
			}},
		})
		if err != nil || res.Accepted != 1 || res.AckSeq != 1 {
			t.Fatalf("IngestBatch BYOK fallback = %+v err=%v", res, err)
		}
		if updateOutsideTx.Load() != 0 {
			t.Fatalf("observed %d usage_ledger UPDATEs outside tx, want 0", updateOutsideTx.Load())
		}

		var row meter.UsageLedgerRow
		if err := h.db.Where("account_id = ? AND idempotency_key = ?", testAcctAcme, "byok-custom-model-fallback-1").Take(&row).Error; err != nil {
			t.Fatalf("load BYOK ledger row: %v", err)
		}
		if row.BilledCostMicros != 0 || row.EstimatedProviderCostMicros != 42000 {
			t.Fatalf("BYOK row = {billed:%d est:%d}, want billed=0 est=42000", row.BilledCostMicros, row.EstimatedProviderCostMicros)
		}
	})

	t.Run("custom_meter_fallback_update_checks_error_and_rolls_back", func(t *testing.T) {
		h := newTestHarness(t, false)
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		now := h.clock.Now()

		updateFail := errors.New("rls denied usage_ledger update")
		cbName := "bugbot9_fail_tx_usage_update"
		if err := h.db.Callback().Update().Before("gorm:update").Register(cbName, func(tx *gorm.DB) {
			if tx.Statement != nil && tx.Statement.Table == "usage_ledger" {
				if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
					t.Errorf("fallback UPDATE ran outside transaction")
				}
				_ = tx.AddError(updateFail)
			}
		}); err != nil {
			t.Fatalf("register callback: %v", err)
		}
		t.Cleanup(func() { _ = h.db.Callback().Update().Remove(cbName) })

		ing, err := syncingest.New(syncingest.Config{
			DB:    h.db,
			Clock: h.clock,
			UsageMeter: &failingUsageMeter{
				recordFn: func(_ context.Context, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
					return ports.UsageLedgerRecord{
						ID:                          "01J0000000000000000BYOKID1",
						AccountID:                   rec.AccountID,
						HostedBy:                    ports.HostedByBYOK,
						EstimatedProviderCostMicros: 0,
					}, nil
				},
			},
		})
		if err != nil {
			t.Fatalf("syncingest.New: %v", err)
		}

		_, err = ing.IngestBatch(ctx, syncingest.BatchRequest{
			DeviceID: testDev1,
			Events: []gen.EventEnvelope{{
				Type:      string(gen.EventTypeUsageRecorded),
				AccountID: testAcctAcme,
				DeviceID:  testDev1,
				Seq:       1,
				Fence:     1,
				At:        now,
				Data: mustMarshal(t, map[string]any{
					"idempotency_key":                "byok-custom-fail-1",
					"kind":                           "llm",
					"hosted_by":                      "byok",
					"provider":                       "custom-llm",
					"model":                          "unpriced-custom-v2",
					"input_tokens":                   100,
					"estimated_provider_cost_micros": 12345,
				}),
			}},
		})
		if !errors.Is(err, updateFail) {
			t.Fatalf("expected fallback UPDATE error to propagate, got: %v", err)
		}
		var devCnt int64
		_ = h.db.Table("device_events").Where("account_id = ?", testAcctAcme).Count(&devCnt).Error
		if devCnt != 0 {
			t.Fatalf("batch did not roll back on fallback update error: device_events=%d", devCnt)
		}
	})
}

type cancelOnSetReadDeadlineConn struct {
	net.Conn
	once   sync.Once
	cancel context.CancelFunc
}

func (c *cancelOnSetReadDeadlineConn) SetReadDeadline(t time.Time) error {
	c.once.Do(func() {
		// Simulate ctx canceling right as SetReadDeadline runs (exact Finding 10 race).
		c.cancel()
	})
	return c.Conn.SetReadDeadline(t)
}

// TestBugbot10_ServeStreamCancellationDoesNotWaitForReadTimeout verifies
// Finding 10: even when ctx cancels concurrently with SetReadDeadline(now+5m),
// ServeStream immediately detects ctx cancellation and exits without blocking
// for StreamReadTimeout.
func TestBugbot10_ServeStreamCancellationDoesNotWaitForReadTimeout(t *testing.T) {
	h := newTestHarness(t, false)
	ing, err := syncingest.New(syncingest.Config{
		DB:                h.db,
		Clock:             h.clock,
		StreamReadTimeout: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("syncingest.New: %v", err)
	}

	serverSide, clientSide := net.Pipe()
	defer func() { _ = clientSide.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wrapped := &cancelOnSetReadDeadlineConn{Conn: serverSide, cancel: cancel}

	done := make(chan error, 1)
	start := time.Now()
	go func() {
		done <- ing.ServeStream(ctx, testAcctAcme, testDev1, wrapped)
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ServeStream err = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("ServeStream took %v to exit on cancellation, want immediate exit", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("ServeStream hung waiting for 5m StreamReadTimeout after ctx cancel")
	}
}
