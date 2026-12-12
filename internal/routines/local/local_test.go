// Acceptance and unit tests for RTN-SCHED-LOCAL (Local scheduler and offline clock triggers).
package local_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/local"
	"github.com/hugo-ai/hugo/internal/routines/watch"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	syncoutbox "github.com/hugo-ai/hugo/internal/sync/outbox"
	"github.com/hugo-ai/hugo/pkg/ports"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcctAcme   = "01J0ACCT00000000000000ACME"
	testAcctGlobex = "01J0ACCT0000000000000GLOBX"
	testBotAtlas   = "01J0BOT00000000000000ATLAS"
	testDeviceID   = "01J0DEV000000000000000HOST"
	testRoutineID  = "01J0ROUT000000000000000001"
	testRoutineID2 = "01J0ROUT000000000000000002"
	testTriggerID  = "01J0TRIG000000000000000001"
	testTriggerID2 = "01J0TRIG000000000000000002"
	testTriggerID3 = "01J0TRIG000000000000000003"
)

// memoryRunStore implements local.RunStore (and cloud.RunStore) over pkg/ports/core/fakes.
type memoryRunStore struct {
	mu   sync.Mutex
	repo *fakes.MemoryRepo[fire.RoutineRun]
}

func newMemoryRunStore() *memoryRunStore {
	return &memoryRunStore{
		repo: fakes.NewMemoryRepo[fire.RoutineRun](
			func(r fire.RoutineRun) string { return r.FireID },
			fakes.WithClone(fire.RoutineRun.Clone),
			fakes.WithFilterMatch(func(r fire.RoutineRun, key, val string) bool {
				switch key {
				case "routine_id":
					return r.RoutineID == val
				case "trigger_id":
					return r.TriggerID == val
				case "status":
					return string(r.Status) == val
				case "device_id":
					return r.DeviceID != nil && *r.DeviceID == val
				default:
					return true
				}
			}),
		),
	}
}

func (s *memoryRunStore) ClaimFire(ctx context.Context, run fire.RoutineRun) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.repo.Get(ctx, run.FireID); err == nil {
		return false, nil
	} else if !errors.Is(err, ports.ErrNotFound) {
		return false, err
	}
	run.AccountID = acct
	if err := s.repo.Put(ctx, run); err != nil {
		return false, err
	}
	return true, nil
}

func (s *memoryRunStore) Get(ctx context.Context, fireID string) (fire.RoutineRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repo.Get(ctx, fireID)
}

func (s *memoryRunStore) List(ctx context.Context, opts ports.ListOpts) (ports.Page[fire.RoutineRun], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repo.List(ctx, opts)
}

func (s *memoryRunStore) Put(ctx context.Context, run fire.RoutineRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repo.Put(ctx, run)
}

func openTestEventLog(t *testing.T, clk ports.Clock) *eventlog.Log {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "local_sched_events.db")
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lg, err := eventlog.New(context.Background(), db, eventlog.Config{
		DeviceID: testDeviceID,
		Clock:    clk,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return lg
}

func makeScheduleRoutine(acctID, botID, routineID, triggerID, cronExpr, tz string) fire.Routine {
	spec := fmt.Sprintf(`{"cron":%q,"tz":%q}`, cronExpr, tz)
	return fire.Routine{
		ID:          routineID,
		AccountID:   acctID,
		BotID:       botID,
		Name:        "Morning summary",
		Instruction: "SENSITIVE_PROMPT_SECRET_TOKEN_XYZ summarize inbox",
		Enabled:     true,
		Retry:       "safe",
		Version:     1,
		Triggers: []fire.Trigger{
			{
				ID:        triggerID,
				AccountID: acctID,
				RoutineID: routineID,
				Kind:      fire.TriggerSchedule,
				Spec:      json.RawMessage(spec),
			},
		},
	}
}

func makeOnceRoutine(acctID, botID, routineID, triggerID, atRFC3339 string) fire.Routine {
	spec := fmt.Sprintf(`{"at":%q}`, atRFC3339)
	return fire.Routine{
		ID:          routineID,
		AccountID:   acctID,
		BotID:       botID,
		Name:        "One-shot reminder",
		Instruction: "check back on shipment",
		Enabled:     true,
		Retry:       "safe",
		Version:     1,
		Triggers: []fire.Trigger{
			{
				ID:        triggerID,
				AccountID: acctID,
				RoutineID: routineID,
				Kind:      fire.TriggerOnce,
				Spec:      json.RawMessage(spec),
			},
		},
	}
}

// TestAC1_OfflineClockFireThenReconnectYieldsOneRunAndCloudDispatchesNothing verifies AC-1:
// Given the cloud is unreachable at fire time, when the local scheduler fires and
// the bot later reconnects, then the cloud records the same fire id and dispatches nothing.
func TestAC1_OfflineClockFireThenReconnectYieldsOneRunAndCloudDispatchesNothing(t *testing.T) {
	t.Run("pending_cloud_copy_dropped_via_outbox_sync", func(t *testing.T) {
		fireAt := time.Date(2026, 6, 15, 8, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(fireAt)
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		routine := makeScheduleRoutine(testAcctAcme, testBotAtlas, testRoutineID, testTriggerID, "0 8 * * *", "UTC")
		wantFireID := fire.FireID(testRoutineID, testTriggerID, fireAt, "")

		// Bot-side infrastructure: local RunStore, SQLite eventlog, SYNC-OUTBOX, Reconciler, local Scheduler.
		localRuns := newMemoryRunStore()
		evLog := openTestEventLog(t, clk)
		ob, err := syncoutbox.New(syncoutbox.Config{
			Store:     evLog,
			AccountID: testAcctAcme,
			DeviceID:  testDeviceID,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("outbox.New: %v", err)
		}

		reconciler, err := local.NewReconciler(local.ReconcilerConfig{
			Runs:     localRuns,
			Events:   evLog,
			Outbox:   ob,
			DeviceID: testDeviceID,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewReconciler: %v", err)
		}

		var cloudOnline atomic.Bool
		cloudOnline.Store(false) // Cloud is unreachable at fire time.

		var localExecCount atomic.Int32
		localSched, err := local.NewScheduler(local.SchedulerConfig{
			Source: local.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Runs: localRuns,
			Dispatcher: local.LocalDispatchFunc(func(_ context.Context, claim fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
				if claim.FireID != wantFireID {
					t.Errorf("local claim FireID = %q, want %q", claim.FireID, wantFireID)
				}
				localExecCount.Add(1)
				return local.DispatchOutcome{
					RunID:  "01J0R0N0000000000000000001",
					Status: fire.StatusDone,
				}, nil
			}),
			Reachability: local.CloudReachabilityFunc(func() bool { return cloudOnline.Load() }),
			Reconciler:   reconciler,
			DeviceID:     testDeviceID,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("local.NewScheduler: %v", err)
		}

		// Cloud-side infrastructure: cloud RunStore, MemoryCommands, cloud Dispatcher & Scheduler.
		cloudRuns := newMemoryRunStore()
		cloudCmds := fakes.NewMemoryCommands(clk)
		cloudBus := fakes.NewMemoryBus(clk)

		cloudDisp, err := cloud.NewDispatcher(cloud.DispatcherConfig{
			Runs: cloudRuns,
			Leases: cloud.LeaseResolverFunc(func(_ context.Context, botID string) (cloud.LeaseHolder, error) {
				if !cloudOnline.Load() {
					return cloud.LeaseHolder{}, cloud.ErrNoLeaseHolder
				}
				return cloud.LeaseHolder{
					BotID:     botID,
					AccountID: testAcctAcme,
					DeviceID:  testDeviceID,
					Fence:     3,
					ExpiresAt: clk.Now().Add(time.Minute),
					Reachable: true,
				}, nil
			}),
			Commands: cloudCmds,
			Bus:      cloudBus,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("cloud.NewDispatcher: %v", err)
		}

		cloudSched, err := cloud.NewScheduler(cloud.SchedulerConfig{
			Source: cloud.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Dispatcher: cloudDisp,
			Clock:      clk,
		})
		if err != nil {
			t.Fatalf("cloud.NewScheduler: %v", err)
		}

		if err := localSched.Reload(context.Background()); err != nil {
			t.Fatalf("localSched.Reload: %v", err)
		}
		if err := cloudSched.Reload(context.Background()); err != nil {
			t.Fatalf("cloudSched.Reload: %v", err)
		}

		// --- Phase 1: Cloud is unreachable at 08:00 ---
		localRes, err := localSched.Tick(context.Background())
		if err != nil {
			t.Fatalf("localSched.Tick offline: %v", err)
		}
		if len(localRes) != 1 || !localRes[0].Claimed || !localRes[0].Fired {
			t.Fatalf("unexpected local offline tick result: %+v", localRes)
		}
		if localRes[0].FireID != wantFireID {
			t.Fatalf("local FireID = %q, want %q", localRes[0].FireID, wantFireID)
		}
		if got := localExecCount.Load(); got != 1 {
			t.Fatalf("local executions = %d, want 1", got)
		}

		// Meanwhile, cloud also ticked at 08:00 while bot was offline -> cloud wrote `pending`.
		cloudRes, err := cloudSched.Tick(context.Background())
		if err != nil {
			t.Fatalf("cloudSched.Tick while bot offline: %v", err)
		}
		if len(cloudRes) != 1 || cloudRes[0].FireID != wantFireID || cloudRes[0].Status != fire.StatusPending || cloudRes[0].Dispatched {
			t.Fatalf("expected cloud pending row for same fire_id, got %+v", cloudRes)
		}

		// Verify cloud has 0 dispatched commands while offline.
		if pendingCmds := cloudCmds.List(testAcctAcme, testDeviceID); len(pendingCmds) != 0 {
			t.Fatalf("expected 0 cloud commands while offline, got %d", len(pendingCmds))
		}

		// --- Phase 2: Bot reconnects 5 minutes later (within 1h lateness window) ---
		clk.Advance(5 * time.Minute)
		cloudOnline.Store(true)

		// Run reconnect reconcile + outbox Drain over a real net.Pipe() sync stream.
		if _, err := reconciler.Reconcile(acctCtx); err != nil {
			t.Fatalf("reconciler.Reconcile: %v", err)
		}

		botConn, cloudConn := net.Pipe()
		var (
			cloudRecRes local.CloudReconcileResult
			cloudRecErr error
			serverWG    sync.WaitGroup
		)
		serverWG.Add(1)
		go func() {
			defer serverWG.Done()
			defer func() { _ = cloudConn.Close() }()
			dec := json.NewDecoder(cloudConn)
			enc := json.NewEncoder(cloudConn)
			for {
				var frame syncoutbox.SyncFrame
				if err := dec.Decode(&frame); err != nil {
					return
				}
				res, recErr := local.ReconcileCloudEnvelopes(acctCtx, cloudRuns, frame.Events)
				if recErr != nil {
					cloudRecErr = recErr
					_ = enc.Encode(syncoutbox.SyncFrame{Type: syncoutbox.FrameTypeError, Error: recErr.Error()})
					return
				}
				cloudRecRes.Recorded += res.Recorded
				cloudRecRes.DroppedPending += res.DroppedPending
				cloudRecRes.Updated += res.Updated
				cloudRecRes.AlreadyRecorded += res.AlreadyRecorded
				cloudRecRes.FireIDs = append(cloudRecRes.FireIDs, res.FireIDs...)

				maxSeq := frame.Events[len(frame.Events)-1].Seq
				_ = enc.Encode(syncoutbox.SyncFrame{
					Type:   syncoutbox.FrameTypeAck,
					AckSeq: maxSeq,
				})
			}
		}()

		ackedSeq, err := ob.Drain(acctCtx, botConn)
		_ = botConn.Close()
		serverWG.Wait()
		if err != nil {
			t.Fatalf("outbox.Drain on reconnect: %v", err)
		}
		if cloudRecErr != nil {
			t.Fatalf("ReconcileCloudEnvelopes: %v", cloudRecErr)
		}
		if ackedSeq <= 0 {
			t.Fatalf("expected positive ackedSeq from outbox Drain, got %d", ackedSeq)
		}
		if cloudRecRes.DroppedPending != 1 {
			t.Fatalf("cloud DroppedPending = %d, want 1 (result=%+v)", cloudRecRes.DroppedPending, cloudRecRes)
		}

		// Verify cloud recorded the exact same fire_id with status=done and device_id=testDeviceID.
		cloudRow, err := cloudRuns.Get(acctCtx, wantFireID)
		if err != nil {
			t.Fatalf("cloudRuns.Get(%q): %v", wantFireID, err)
		}
		if cloudRow.Status != fire.StatusDone {
			t.Fatalf("cloud row status = %q, want %q", cloudRow.Status, fire.StatusDone)
		}
		if cloudRow.DeviceID == nil || *cloudRow.DeviceID != testDeviceID {
			t.Fatalf("cloud row device_id = %v, want %q", cloudRow.DeviceID, testDeviceID)
		}

		// Cloud reconnect handler runs after sync ingest -> MUST dispatch nothing!
		reconciledOnCloud, err := cloudSched.HandleDeviceReconnect(acctCtx, testBotAtlas)
		if err != nil {
			t.Fatalf("cloudSched.HandleDeviceReconnect: %v", err)
		}
		if len(reconciledOnCloud) != 0 {
			t.Fatalf("expected cloud HandleDeviceReconnect to dispatch nothing, got %+v", reconciledOnCloud)
		}
		cmds := cloudCmds.List(testAcctAcme, testDeviceID)
		if len(cmds) != 0 {
			t.Fatalf("expected 0 cloud routine.fire commands after reconnect, got %d: %+v", len(cmds), cmds)
		}
		if got := localExecCount.Load(); got != 1 {
			t.Fatalf("total runs = %d, want 1", got)
		}
	})

	t.Run("cloud_without_prior_row_records_fire_id_and_skips_catchup", func(t *testing.T) {
		fireAt := time.Date(2026, 6, 15, 9, 30, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(fireAt)
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		routine := makeOnceRoutine(testAcctAcme, testBotAtlas, testRoutineID2, testTriggerID2, fireAt.Format(time.RFC3339))
		wantFireID := fire.FireID(testRoutineID2, testTriggerID2, fireAt, "")

		localRuns := newMemoryRunStore()
		cloudRuns := newMemoryRunStore()
		cloudCmds := fakes.NewMemoryCommands(clk)

		reconciler, err := local.NewReconciler(local.ReconcilerConfig{
			Runs:     localRuns,
			Uploader: local.NewDirectCloudUploader(cloudRuns),
			DeviceID: testDeviceID,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewReconciler: %v", err)
		}

		var localExecCount atomic.Int32
		localSched, err := local.NewScheduler(local.SchedulerConfig{
			Source: local.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Runs: localRuns,
			Dispatcher: local.WrapFireDispatcher(fire.DispatchFunc(func(_ context.Context, claim fire.Claim) error {
				if claim.FireID != wantFireID {
					t.Errorf("local once FireID = %q, want %q", claim.FireID, wantFireID)
				}
				localExecCount.Add(1)
				return nil
			})),
			Reachability: local.CloudReachabilityFunc(func() bool { return false }),
			Reconciler:   reconciler,
			DeviceID:     testDeviceID,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("local.NewScheduler: %v", err)
		}
		if err := localSched.Reload(context.Background()); err != nil {
			t.Fatalf("localSched.Reload: %v", err)
		}

		// Local fires `once` trigger offline.
		res, err := localSched.Tick(context.Background())
		if err != nil {
			t.Fatalf("localSched.Tick: %v", err)
		}
		if len(res) != 1 || !res[0].Fired || res[0].FireID != wantFireID {
			t.Fatalf("unexpected local once tick result: %+v", res)
		}

		// Reconnect 10 minutes later: upload local fire rows to cloud (which had no row yet).
		clk.Advance(10 * time.Minute)
		recRes, err := reconciler.Reconcile(acctCtx)
		if err != nil {
			t.Fatalf("reconciler.Reconcile: %v", err)
		}
		if recRes.Uploaded != 1 || recRes.CloudResult.Recorded != 1 {
			t.Fatalf("unexpected reconcile result: %+v", recRes)
		}

		// Second reconnect reconcile is an idempotent no-op.
		recRes2, err := reconciler.Reconcile(acctCtx)
		if err != nil {
			t.Fatalf("second reconciler.Reconcile: %v", err)
		}
		if recRes2.Uploaded != 0 {
			t.Fatalf("expected idempotent second reconcile Uploaded=0, got %+v", recRes2)
		}

		// Cloud scheduler now comes up and evaluates the same `once` trigger (within 24h window).
		cloudDisp, err := cloud.NewDispatcher(cloud.DispatcherConfig{
			Runs: cloudRuns,
			Leases: cloud.LeaseResolverFunc(func(_ context.Context, botID string) (cloud.LeaseHolder, error) {
				return cloud.LeaseHolder{
					BotID:     botID,
					AccountID: testAcctAcme,
					DeviceID:  testDeviceID,
					Fence:     1,
					ExpiresAt: clk.Now().Add(time.Minute),
					Reachable: true,
				}, nil
			}),
			Commands: cloudCmds,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("cloud.NewDispatcher: %v", err)
		}
		cloudSched, err := cloud.NewScheduler(cloud.SchedulerConfig{
			Source: cloud.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Dispatcher: cloudDisp,
			Clock:      clk,
		})
		if err != nil {
			t.Fatalf("cloud.NewScheduler: %v", err)
		}
		if err := cloudSched.Reload(context.Background()); err != nil {
			t.Fatalf("cloudSched.Reload: %v", err)
		}

		cloudTickRes, err := cloudSched.Tick(context.Background())
		if err != nil {
			t.Fatalf("cloudSched.Tick: %v", err)
		}
		if len(cloudTickRes) != 1 || cloudTickRes[0].Claimed || cloudTickRes[0].Dispatched {
			t.Fatalf("expected cloud tick to skip already-recorded fire_id, got %+v", cloudTickRes)
		}
		if cmds := cloudCmds.List(testAcctAcme, testDeviceID); len(cmds) != 0 {
			t.Fatalf("expected 0 cloud commands, got %d", len(cmds))
		}
		if got := localExecCount.Load(); got != 1 {
			t.Fatalf("total runs = %d, want 1", got)
		}
	})
}

// TestAC2_CloudReachableDefersClockTriggerWhileLocalOnlyTriggersStillFire verifies AC-2:
// Given the cloud is reachable, when a clock trigger is due, then the local scheduler
// does not fire it (while local-only triggers still fire at all times).
func TestAC2_CloudReachableDefersClockTriggerWhileLocalOnlyTriggersStillFire(t *testing.T) {
	t.Run("clock_triggers_deferred_when_cloud_reachable_and_watermark_advances", func(t *testing.T) {
		fireAt := time.Date(2026, 6, 15, 8, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(fireAt)
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		schedRoutine := makeScheduleRoutine(testAcctAcme, testBotAtlas, testRoutineID, testTriggerID, "*/5 * * * *", "UTC")
		onceRoutine := makeOnceRoutine(testAcctAcme, testBotAtlas, testRoutineID2, testTriggerID2, fireAt.Format(time.RFC3339))

		localRuns := newMemoryRunStore()
		var cloudOnline atomic.Bool
		cloudOnline.Store(true) // Cloud IS reachable.

		var dispatches atomic.Int32
		sched, err := local.NewScheduler(local.SchedulerConfig{
			Source: local.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{schedRoutine, onceRoutine}, nil
			}),
			Runs: localRuns,
			Dispatcher: local.LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
				dispatches.Add(1)
				return local.DispatchOutcome{Status: fire.StatusDone}, nil
			}),
			Reachability: local.CloudReachabilityFunc(func() bool { return cloudOnline.Load() }),
			DeviceID:     testDeviceID,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}
		if err := sched.Reload(context.Background()); err != nil {
			t.Fatalf("Reload: %v", err)
		}
		if sched.EntryCount() != 2 {
			t.Fatalf("EntryCount = %d, want 2", sched.EntryCount())
		}

		// Tick at 08:00 while cloud is reachable -> local scheduler MUST NOT fire either clock trigger.
		results, err := sched.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick online: %v", err)
		}
		if len(results) != 2 {
			t.Fatalf("Tick results = %d, want 2 deferred results", len(results))
		}
		for _, r := range results {
			if r.Fired || r.Claimed || !r.DeferredToCloud || r.Outcome != "deferred_to_cloud" {
				t.Fatalf("expected deferred_to_cloud without claim/fire, got %+v", r)
			}
		}
		if dispatches.Load() != 0 {
			t.Fatalf("dispatches = %d, want 0 while cloud is reachable", dispatches.Load())
		}
		page, err := localRuns.List(acctCtx, ports.ListOpts{})
		if err != nil {
			t.Fatalf("localRuns.List: %v", err)
		}
		if len(page.Items) != 0 {
			t.Fatalf("expected 0 local routine_runs rows while cloud reachable, got %d", len(page.Items))
		}

		// Direct FireClock while cloud is reachable also defers without claiming or dispatching.
		directRes, err := sched.FireClock(acctCtx, schedRoutine, schedRoutine.Triggers[0], fireAt)
		if err != nil {
			t.Fatalf("FireClock online: %v", err)
		}
		if directRes.Fired || directRes.Claimed || !directRes.DeferredToCloud {
			t.Fatalf("expected direct FireClock online to defer, got %+v", directRes)
		}

		// Cloud goes offline at 08:01 -> 08:00 was already owned by cloud, so local does NOT double-fire 08:00.
		clk.Advance(time.Minute)
		cloudOnline.Store(false)
		res0801, err := sched.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick at 08:01 offline: %v", err)
		}
		if len(res0801) != 0 || dispatches.Load() != 0 {
			t.Fatalf("expected no retroactive fire of 08:00 at 08:01, got res=%+v dispatches=%d", res0801, dispatches.Load())
		}

		// At 08:05 while still offline -> next scheduled fire runs locally!
		clk.Advance(4 * time.Minute)
		res0805, err := sched.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick at 08:05 offline: %v", err)
		}
		if len(res0805) != 1 || !res0805[0].Fired || !res0805[0].Claimed {
			t.Fatalf("expected offline fire at 08:05, got %+v", res0805)
		}
		want0805 := fire.FireID(testRoutineID, testTriggerID, fireAt.Add(5*time.Minute), "")
		if res0805[0].FireID != want0805 {
			t.Fatalf("08:05 FireID = %q, want %q", res0805[0].FireID, want0805)
		}
		if dispatches.Load() != 1 {
			t.Fatalf("dispatches = %d, want 1", dispatches.Load())
		}
	})

	t.Run("local_only_watch_and_app_event_fire_even_when_cloud_reachable", func(t *testing.T) {
		now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(now)
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		localRuns := newMemoryRunStore()
		boxClock := computerfake.NewClock(now)
		box := computerfake.NewBox(computerfake.WithBoxClock(boxClock), computerfake.WithoutBuiltinExec())
		var changed atomic.Bool
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) > 0 && req.Argv[0] == "check-local" && !changed.Load()
		}, computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("v1-initial\n")}},
		})
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) > 0 && req.Argv[0] == "check-local" && changed.Load()
		}, computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("v2-changed\n")}},
		})

		var watchDispatches atomic.Int32
		watcher, err := watch.New(watch.Config{
			Claimer: localRuns,
			Dispatcher: watch.DispatchFunc(func(_ context.Context, _ watch.FireEvent) error {
				watchDispatches.Add(1)
				return nil
			}),
			Box:   box,
			Owner: watch.OwnerLocal,
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("watch.New: %v", err)
		}

		cmdWatchTrigger := fire.Trigger{
			ID:        testTriggerID,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      fire.TriggerWatch,
			Spec:      json.RawMessage(`{"source":"command","argv":["check-local"],"interval":"5m"}`),
		}
		urlWatchTrigger := fire.Trigger{
			ID:        testTriggerID2,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      fire.TriggerWatch,
			Spec:      json.RawMessage(`{"source":"url","url":"https://example.test/feed","interval":"5m"}`),
		}
		localAppTrigger := fire.Trigger{
			ID:        testTriggerID3,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      fire.TriggerAppEvent,
			Spec:      json.RawMessage(`{"owner":"local","source":"local_mcp"}`),
		}
		webhookTrigger := fire.Trigger{
			ID:        "01J0TRIG000000000000000004",
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      fire.TriggerWebhook,
			Spec:      json.RawMessage(`{}`),
		}

		// Verify trigger classification rules (DESIGN.md §14).
		for _, tc := range []struct {
			name string
			tr   fire.Trigger
			want local.TriggerOwnership
		}{
			{name: "command_watch", tr: cmdWatchTrigger, want: local.OwnershipLocalAlways},
			{name: "url_watch", tr: urlWatchTrigger, want: local.OwnershipNone},
			{name: "local_app_event", tr: localAppTrigger, want: local.OwnershipLocalAlways},
			{name: "webhook", tr: webhookTrigger, want: local.OwnershipNone},
		} {
			got, err := local.ClassifyTrigger(tc.tr)
			if err != nil {
				t.Fatalf("ClassifyTrigger(%s): %v", tc.name, err)
			}
			if got != tc.want {
				t.Fatalf("ClassifyTrigger(%s) = %q, want %q", tc.name, got, tc.want)
			}
		}

		routine := fire.Routine{
			ID:          testRoutineID,
			AccountID:   testAcctAcme,
			BotID:       testBotAtlas,
			Name:        "Local triggers",
			Instruction: "check local state",
			Enabled:     true,
			Version:     1,
			Triggers:    []fire.Trigger{cmdWatchTrigger, urlWatchTrigger, localAppTrigger, webhookTrigger},
		}

		var localEventDispatches atomic.Int32
		sched, err := local.NewScheduler(local.SchedulerConfig{
			Source: local.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Runs: localRuns,
			Dispatcher: local.LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
				localEventDispatches.Add(1)
				return local.DispatchOutcome{Status: fire.StatusDone}, nil
			}),
			// Cloud IS reachable the entire time!
			Reachability: local.CloudReachabilityFunc(func() bool { return true }),
			Watcher:      watcher,
			DeviceID:     testDeviceID,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}
		if err := sched.Reload(context.Background()); err != nil {
			t.Fatalf("Reload: %v", err)
		}
		if sched.LocalTriggerCount() != 2 {
			t.Fatalf("LocalTriggerCount = %d, want 2 (command watch + local app_event)", sched.LocalTriggerCount())
		}

		// Tick 1 establishes baseline snapshot for command watch (no change yet).
		if _, err := sched.Tick(context.Background()); err != nil {
			t.Fatalf("Tick 1 baseline: %v", err)
		}
		if watchDispatches.Load() != 0 {
			t.Fatalf("expected 0 watch dispatches on baseline, got %d", watchDispatches.Load())
		}

		// Output changes after 5m interval while cloud is STILL reachable -> local watch FIRES!
		clk.Advance(5 * time.Minute)
		changed.Store(true)
		res2, err := sched.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick 2 changed: %v", err)
		}
		if len(res2) != 1 || !res2[0].Fired || res2[0].TriggerKind != fire.TriggerWatch {
			t.Fatalf("expected local watch to fire while cloud reachable, got %+v", res2)
		}
		if watchDispatches.Load() != 1 {
			t.Fatalf("watchDispatches = %d, want 1", watchDispatches.Load())
		}

		// Local app_event fires even while cloud is reachable.
		evRes, err := sched.FireLocalEvent(acctCtx, routine, localAppTrigger, "evt-local-1", json.RawMessage(`{"kind":"file_created"}`))
		if err != nil {
			t.Fatalf("FireLocalEvent: %v", err)
		}
		if !evRes.Fired || !evRes.Claimed || localEventDispatches.Load() != 1 {
			t.Fatalf("expected local app_event to fire while cloud reachable, got %+v", evRes)
		}

		// Cloud-only triggers are refused by FireLocalEvent with ErrNotOwnedLocally.
		if _, err := sched.FireLocalEvent(acctCtx, routine, webhookTrigger, "wh-1", nil); !errors.Is(err, local.ErrNotOwnedLocally) {
			t.Fatalf("expected ErrNotOwnedLocally for webhook trigger, got %v", err)
		}
		if _, err := sched.FireLocalEvent(acctCtx, routine, urlWatchTrigger, "url-1", nil); !errors.Is(err, local.ErrNotOwnedLocally) {
			t.Fatalf("expected ErrNotOwnedLocally for URL watch trigger, got %v", err)
		}
	})
}

// TestAC3_TelemetrySecretSafetyConcurrencyAndHugodWiring verifies AC-3 and NFR-1:
// structured rtn.rtn_sched_local logs without secrets/prompt content, OTel metric
// cardinality hygiene, lateness skips, tenant isolation, race-free concurrency,
// and hugod Wire/FromApp integration over SQLite.
func TestAC3_TelemetrySecretSafetyConcurrencyAndHugodWiring(t *testing.T) {
	t.Run("structured_logs_otel_metrics_lateness_and_tenant_isolation", func(t *testing.T) {
		now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(now)
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

		localRuns := newMemoryRunStore()
		routine := makeScheduleRoutine(testAcctAcme, testBotAtlas, testRoutineID, testTriggerID, "0 10 * * *", "UTC")

		var dispatchCount atomic.Int32
		sched, err := local.NewScheduler(local.SchedulerConfig{
			Runs: localRuns,
			Dispatcher: local.LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
				dispatchCount.Add(1)
				return local.DispatchOutcome{
					RunID:  "01J0R0N0000000000000000002",
					Status: fire.StatusDone,
				}, nil
			}),
			Reachability: local.TunnelReachability(nil), // nil tunnel = unlinked offline desktop mode.
			DeviceID:     testDeviceID,
			Clock:        clk,
			Meter:        mp.Meter("hugo.routines.local.test"),
			Logger:       logger,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}
		if sched.CloudReachable() {
			t.Fatal("TunnelReachability(nil) must report unreachable")
		}

		// Fire on time offline.
		res, err := sched.FireClock(acctCtx, routine, routine.Triggers[0], now)
		if err != nil {
			t.Fatalf("FireClock on time: %v", err)
		}
		if !res.Fired || res.Status != fire.StatusDone {
			t.Fatalf("unexpected on-time FireClock result: %+v", res)
		}

		// Fire > 1h late offline -> marked skipped_late without calling dispatcher.
		tooLateAt := now.Add(-2 * time.Hour)
		lateRes, err := sched.FireClock(acctCtx, routine, routine.Triggers[0], tooLateAt)
		if err != nil {
			t.Fatalf("FireClock too late: %v", err)
		}
		if !lateRes.Claimed || lateRes.Fired || lateRes.Status != fire.StatusSkippedLate {
			t.Fatalf("expected skipped_late without dispatch, got %+v", lateRes)
		}
		if dispatchCount.Load() != 1 {
			t.Fatalf("dispatcher called %d times, want 1 (skipped_late must not execute)", dispatchCount.Load())
		}

		// Clock skew warning check (>= 1m skew).
		skew := sched.ObserveCloudTime(now.Add(-2 * time.Minute))
		if skew != 2*time.Minute || sched.ClockSkew() != 2*time.Minute {
			t.Fatalf("ClockSkew = %s, want 2m", skew)
		}

		// Missing account fails closed.
		if _, err := sched.FireClock(context.Background(), routine, routine.Triggers[0], now); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("expected ErrMissingAccount, got %v", err)
		}

		// Cross-tenant routine or synced envelope fails closed with ErrConflict.
		otherCtx := ports.WithAccount(context.Background(), testAcctGlobex)
		if _, err := sched.FireClock(otherCtx, routine, routine.Triggers[0], now); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ErrConflict for cross-tenant FireClock, got %v", err)
		}
		if _, err := local.ReconcileCloudFires(otherCtx, localRuns, []local.SyncFireRecord{
			{BotID: testBotAtlas, Run: res.Run},
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ErrConflict for cross-tenant ReconcileCloudFires, got %v", err)
		}

		// Verify structured rtn.rtn_sched_local logs contain required fields and zero prompt/secret leaks.
		rawLogs := logBuf.String()
		if strings.Contains(rawLogs, "SENSITIVE_PROMPT_SECRET_TOKEN_XYZ") {
			t.Fatalf("logs leaked routine instruction/secret content: %s", rawLogs)
		}
		foundEvent := false
		for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
			if line == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("unmarshal log line: %v", err)
			}
			if rec["msg"] != local.LogEvent {
				continue
			}
			foundEvent = true
			for _, field := range []string{"account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := rec[field]; !ok {
					t.Errorf("rtn.rtn_sched_local log missing field %q: %s", field, line)
				}
			}
		}
		if !foundEvent {
			t.Fatalf("expected at least one %q log line, got:\n%s", local.LogEvent, rawLogs)
		}

		// Verify OTel metrics carry ZERO entity IDs.
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		forbiddenKeys := map[string]bool{
			"account_id": true, "bot_id": true, "routine_id": true,
			"trigger_id": true, "fire_id": true, "run_id": true, "device_id": true,
		}
		sawFires := false
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name == "hugo.routine.fires" {
					sawFires = true
					sum, ok := m.Data.(metricdata.Sum[int64])
					if !ok {
						t.Fatalf("hugo.routine.fires unexpected data type %T", m.Data)
					}
					for _, dp := range sum.DataPoints {
						for _, kv := range dp.Attributes.ToSlice() {
							if forbiddenKeys[string(kv.Key)] {
								t.Fatalf("forbidden entity ID attribute %q on hugo.routine.fires", kv.Key)
							}
						}
					}
				}
			}
		}
		if !sawFires {
			t.Fatal("expected hugo.routine.fires metric to be recorded")
		}
	})

	t.Run("concurrent_offline_fires_and_reconcile_race_free_single_run", func(t *testing.T) {
		fireAt := time.Date(2026, 6, 15, 11, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(fireAt)
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

		localRuns := newMemoryRunStore()
		cloudRuns := newMemoryRunStore()
		evLog := openTestEventLog(t, clk)

		reconciler, err := local.NewReconciler(local.ReconcilerConfig{
			Runs:     localRuns,
			Events:   evLog,
			Uploader: local.NewDirectCloudUploader(cloudRuns),
			DeviceID: testDeviceID,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewReconciler: %v", err)
		}

		routine := makeScheduleRoutine(testAcctAcme, testBotAtlas, testRoutineID, testTriggerID, "0 11 * * *", "UTC")
		var execCount atomic.Int32
		sched, err := local.NewScheduler(local.SchedulerConfig{
			Runs: localRuns,
			Dispatcher: local.LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
				execCount.Add(1)
				return local.DispatchOutcome{Status: fire.StatusDone}, nil
			}),
			Reachability: local.CloudReachabilityFunc(func() bool { return false }),
			Reconciler:   reconciler,
			DeviceID:     testDeviceID,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}

		// Race 12 concurrent FireClock + Reconcile goroutines for the same scheduled minute.
		const workers = 12
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				if idx%2 == 0 {
					_, _ = sched.FireClock(acctCtx, routine, routine.Triggers[0], fireAt)
				} else {
					_, _ = reconciler.Reconcile(acctCtx)
				}
			}(i)
		}
		close(start)
		wg.Wait()

		// Final reconcile ensures cloud has the single fire_id.
		if _, err := reconciler.Reconcile(acctCtx); err != nil {
			t.Fatalf("final Reconcile: %v", err)
		}
		if got := execCount.Load(); got != 1 {
			t.Fatalf("concurrent executions = %d, want exactly 1", got)
		}
		wantFireID := fire.FireID(testRoutineID, testTriggerID, fireAt, "")
		if row, err := cloudRuns.Get(acctCtx, wantFireID); err != nil || row.Status != fire.StatusDone {
			t.Fatalf("cloud row = %+v (err=%v), want status=done for %q", row, err, wantFireID)
		}
	})

	t.Run("hugod_wire_sqlite_lifecycle", func(t *testing.T) {
		fireAt := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(fireAt)
		dataDir := t.TempDir()

		a, err := app.New(context.Background(), app.Config{
			DataDir:          dataDir,
			SQLiteDSN:        filepath.Join(dataDir, "hugod.db"),
			DisableTelemetry: true,
			Clock:            clk,
			Logger:           slog.New(slog.DiscardHandler),
			Registrars: []func(*app.App) error{
				eventlog.Wire,
				local.Wire,
			},
		})
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		defer func() {
			if closeErr := a.Close(context.Background()); closeErr != nil {
				t.Errorf("app.Close: %v", closeErr)
			}
		}()

		sched := local.FromApp(a)
		if sched == nil {
			t.Fatal("local.FromApp(a) = nil, want wired *local.Scheduler")
		}

		// Seed a bot, enabled routine, and schedule trigger into hugod's SQLite store.
		acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
		if err := a.Repos.Bots.Put(acctCtx, app.BotRecord{
			ID:           testBotAtlas,
			AccountID:    testAcctAcme,
			Name:         "Atlas",
			Instructions: "helpful bot",
			ModelsJSON:   "{}",
			Placement:    "local",
			ApprovalMode: "default",
			Version:      1,
			CreatedAt:    fireAt,
		}); err != nil {
			t.Fatalf("seed bot: %v", err)
		}

		rStore, err := storeroutines.New(storeroutines.DialectSQLite, a.Store.DB())
		if err != nil {
			t.Fatalf("storeroutines.New: %v", err)
		}
		if err := rStore.Routines().Put(acctCtx, storeroutines.Routine{
			ID:          testRoutineID,
			AccountID:   testAcctAcme,
			BotID:       testBotAtlas,
			Name:        "Noon check",
			Instruction: "check status",
			Enabled:     true,
			Retry:       "safe",
			Version:     1,
		}); err != nil {
			t.Fatalf("seed routine: %v", err)
		}
		if err := rStore.Triggers().Put(acctCtx, storeroutines.RoutineTrigger{
			ID:        testTriggerID,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      string(fire.TriggerSchedule),
			Spec:      storeroutines.JSONB(`{"cron":"0 12 * * *","tz":"UTC"}`),
		}); err != nil {
			t.Fatalf("seed trigger: %v", err)
		}

		if err := sched.Reload(context.Background()); err != nil {
			t.Fatalf("wired sched.Reload: %v", err)
		}
		results, err := sched.Tick(context.Background())
		if err != nil {
			t.Fatalf("wired sched.Tick: %v", err)
		}
		if len(results) != 1 || !results[0].Fired {
			t.Fatalf("expected 1 offline fire from wired hugod scheduler, got %+v", results)
		}

		wantFireID := fire.FireID(testRoutineID, testTriggerID, fireAt, "")
		if _, err := rStore.Runs().Get(acctCtx, wantFireID); err != nil {
			t.Fatalf("expected fire_id %q persisted in SQLite routine_runs: %v", wantFireID, err)
		}
		evLog := eventlog.FromApp(a)
		if evLog == nil {
			t.Fatal("eventlog.FromApp(a) = nil")
		}
		events, err := evLog.EventsAfter(acctCtx, 0, 50, 1<<20)
		if err != nil {
			t.Fatalf("eventlog.EventsAfter: %v", err)
		}
		if len(events) == 0 || events[0].Type != string(gen.EventTypeRoutineFired) {
			t.Fatalf("expected routine.fired event in hugod SQLite eventlog, got %+v", events)
		}
	})
}

func TestReconcileSplitBatchMonotonicStatusAndRetryOnTransientError(t *testing.T) {
	fireAt := time.Date(2026, 6, 15, 8, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fireAt)
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)

	cloudRuns := newMemoryRunStore()
	fireID := fire.FireID(testRoutineID, testTriggerID, fireAt, "")

	// Seed a pending cloud row.
	won, err := cloudRuns.ClaimFire(acctCtx, fire.RoutineRun{
		FireID:      fireID,
		AccountID:   testAcctAcme,
		RoutineID:   testRoutineID,
		TriggerID:   testTriggerID,
		ScheduledAt: fireAt,
		Status:      fire.StatusPending,
		CreatedAt:   fireAt,
	})
	if err != nil || !won {
		t.Fatalf("seed cloud pending row: won=%v err=%v", won, err)
	}

	// Batch 1: routine.fired drops pending -> status=fired.
	firedEnvBytes, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
		Type:      string(gen.EventTypeRoutineFired),
		AccountID: testAcctAcme,
		DeviceID:  testDeviceID,
		Seq:       1,
		At:        fireAt,
		BotID:     testBotAtlas,
	}, gen.RoutineFiredEvent{
		FireID:      fireID,
		RoutineID:   testRoutineID,
		TriggerID:   testTriggerID,
		ScheduledAt: fireAt.Format(time.RFC3339),
		Status:      string(fire.StatusFired),
	})
	if err != nil {
		t.Fatalf("encode routine.fired: %v", err)
	}
	var firedEnv gen.EventEnvelope
	if err := json.Unmarshal(firedEnvBytes, &firedEnv); err != nil {
		t.Fatalf("unmarshal routine.fired: %v", err)
	}

	res1, err := local.ReconcileCloudEnvelopes(acctCtx, cloudRuns, []gen.EventEnvelope{firedEnv})
	if err != nil {
		t.Fatalf("ReconcileCloudEnvelopes batch 1: %v", err)
	}
	if res1.DroppedPending != 1 {
		t.Fatalf("batch 1 DroppedPending = %d, want 1", res1.DroppedPending)
	}

	// Batch 2: standalone routine.run.finished advances fired -> done while preserving TriggerID.
	finEnvBytes, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
		Type:      string(gen.EventTypeRoutineRunFinished),
		AccountID: testAcctAcme,
		DeviceID:  testDeviceID,
		Seq:       2,
		At:        fireAt.Add(15 * time.Second),
		BotID:     testBotAtlas,
		RunID:     "01J0R0N0000000000000000003",
	}, gen.RoutineRunFinishedEvent{
		FireID:    fireID,
		RoutineID: testRoutineID,
		Status:    string(fire.StatusDone),
	})
	if err != nil {
		t.Fatalf("encode routine.run.finished: %v", err)
	}
	var finEnv gen.EventEnvelope
	if err := json.Unmarshal(finEnvBytes, &finEnv); err != nil {
		t.Fatalf("unmarshal routine.run.finished: %v", err)
	}

	res2, err := local.ReconcileCloudEnvelopes(acctCtx, cloudRuns, []gen.EventEnvelope{finEnv})
	if err != nil {
		t.Fatalf("ReconcileCloudEnvelopes batch 2: %v", err)
	}
	if res2.Updated != 1 {
		t.Fatalf("batch 2 Updated = %d, want 1 (res=%+v)", res2.Updated, res2)
	}
	row, err := cloudRuns.Get(acctCtx, fireID)
	if err != nil {
		t.Fatalf("cloudRuns.Get: %v", err)
	}
	if row.Status != fire.StatusDone || row.TriggerID != testTriggerID || row.RunID == nil || *row.RunID != "01J0R0N0000000000000000003" {
		t.Fatalf("unexpected merged cloud row: %+v", row)
	}

	// Batch 3: replayed routine.fired MUST NOT regress done -> fired.
	res3, err := local.ReconcileCloudEnvelopes(acctCtx, cloudRuns, []gen.EventEnvelope{firedEnv})
	if err != nil {
		t.Fatalf("ReconcileCloudEnvelopes batch 3: %v", err)
	}
	if res3.AlreadyRecorded != 1 || res3.Updated != 0 || res3.DroppedPending != 0 {
		t.Fatalf("batch 3 should be idempotent no-op, got %+v", res3)
	}
	rowAfter, _ := cloudRuns.Get(acctCtx, fireID)
	if rowAfter.Status != fire.StatusDone {
		t.Fatalf("status regressed from done to %q", rowAfter.Status)
	}

	// Verify bot-side Reconciler retries cleanly after transient uploader failure.
	localRuns := newMemoryRunStore()
	_, _ = localRuns.ClaimFire(acctCtx, fire.RoutineRun{
		FireID:      fireID,
		AccountID:   testAcctAcme,
		RoutineID:   testRoutineID,
		TriggerID:   testTriggerID,
		ScheduledAt: fireAt,
		Status:      fire.StatusDone,
		CreatedAt:   fireAt,
	})
	var attempts atomic.Int32
	rec, err := local.NewReconciler(local.ReconcilerConfig{
		Runs: localRuns,
		Uploader: local.CloudFireUploaderFunc(func(ctx context.Context, fires []local.SyncFireRecord) (local.CloudReconcileResult, error) {
			if attempts.Add(1) == 1 {
				return local.CloudReconcileResult{}, errors.New("transient tunnel reset")
			}
			return local.ReconcileCloudFires(ctx, cloudRuns, fires)
		}),
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewReconciler: %v", err)
	}
	if _, err := rec.Reconcile(acctCtx); err == nil {
		t.Fatal("expected first reconcile to return transient upload error")
	}
	retryRes, err := rec.Reconcile(acctCtx)
	if err != nil {
		t.Fatalf("second reconcile after transient error failed: %v", err)
	}
	if retryRes.Uploaded != 1 {
		t.Fatalf("retry Uploaded = %d, want 1", retryRes.Uploaded)
	}
}

func TestIANATimezoneFireIDParityAndRunLoopReload(t *testing.T) {
	// Monday 2026-06-15 08:00 America/New_York == 2026-06-15 12:00 UTC (EDT, UTC-4).
	nyLoc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	fireAt := time.Date(2026, 6, 15, 8, 0, 0, 0, nyLoc).UTC()
	clk := fakes.NewFakeClock(fireAt)

	routine := makeScheduleRoutine(testAcctAcme, testBotAtlas, testRoutineID, testTriggerID, "0 8 * * 1-5", "America/New_York")
	bus := fakes.NewMemoryBus(clk)
	localRuns := newMemoryRunStore()

	var enabled atomic.Bool
	enabled.Store(false)

	firedCh := make(chan string, 2)
	sched, err := local.NewScheduler(local.SchedulerConfig{
		Source: local.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
			if !enabled.Load() {
				return nil, nil
			}
			return []fire.Routine{routine}, nil
		}),
		Runs: localRuns,
		Dispatcher: local.LocalDispatchFunc(func(_ context.Context, claim fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
			firedCh <- claim.FireID
			return local.DispatchOutcome{Status: fire.StatusDone}, nil
		}),
		Reachability: local.CloudReachabilityFunc(func() bool { return false }),
		Bus:          bus,
		TickInterval: time.Hour,
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- sched.Run(ctx)
	}()

	// Wait briefly for initial Run subscription, then enable routine and publish reload event.
	time.Sleep(25 * time.Millisecond)
	enabled.Store(true)
	if err := bus.Publish(context.Background(), local.EventTopicRoutineChanged, []byte(`{"routine_id":"`+testRoutineID+`"}`)); err != nil {
		t.Fatalf("bus.Publish: %v", err)
	}

	select {
	case gotFireID := <-firedCh:
		wantFireID := fire.FireID(testRoutineID, testTriggerID, fireAt, "")
		if gotFireID != wantFireID {
			t.Fatalf("IANA timezone FireID = %q, want %q", gotFireID, wantFireID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run loop to reload and fire America/New_York routine")
	}

	cancel()
	select {
	case runErr := <-runDone:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("Run exit error = %v, want context.Canceled", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Scheduler.Run to stop")
	}
}

// =============================================================================
// Bugbot Round 1 Regression Tests (Findings 1–6)
// =============================================================================

// TestBugbotR1_1_RoutineFiredStatusAlwaysSchemaValid verifies Finding 1:
// gen.RoutineFiredEvent.Status ALWAYS uses a schema-valid RoutineFiredData.status
// enum value (pending | dispatched | fired | queued | running) and NEVER emits
// terminal statuses (done | failed | skipped_late | no_changes | coalesced |
// cancelled | skipped), which belong strictly in routine.run.finished.
func TestBugbotR1_1_RoutineFiredStatusAlwaysSchemaValid(t *testing.T) {
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	baseAt := time.Date(2026, 6, 15, 9, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(baseAt)

	evLog := openTestEventLog(t, clk)
	runs := newMemoryRunStore()
	rec, err := local.NewReconciler(local.ReconcilerConfig{
		Runs:     runs,
		Events:   evLog,
		DeviceID: testDeviceID,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewReconciler: %v", err)
	}

	validFiredEnum := map[string]bool{
		"pending":    true,
		"dispatched": true,
		"fired":      true,
		"queued":     true,
		"running":    true,
	}

	cases := []struct {
		name         string
		runStatus    fire.RunStatus
		wantFired    string
		wantFinished string // empty means no routine.run.finished expected
	}{
		{name: "done", runStatus: fire.StatusDone, wantFired: "fired", wantFinished: "done"},
		{name: "failed", runStatus: fire.StatusFailed, wantFired: "fired", wantFinished: "failed"},
		{name: "skipped_late", runStatus: fire.StatusSkippedLate, wantFired: "fired", wantFinished: "skipped_late"},
		{name: "no_changes", runStatus: fire.StatusNoChanges, wantFired: "fired", wantFinished: "no_changes"},
		{name: "coalesced", runStatus: fire.StatusCoalesced, wantFired: "fired", wantFinished: "coalesced"},
		{name: "cancelled", runStatus: fire.StatusCancelled, wantFired: "fired", wantFinished: "cancelled"},
		{name: "skipped", runStatus: fire.StatusSkipped, wantFired: "fired", wantFinished: "skipped"},
		{name: "fired", runStatus: fire.StatusFired, wantFired: "fired", wantFinished: ""},
		{name: "dispatched", runStatus: fire.StatusDispatched, wantFired: "dispatched", wantFinished: ""},
		{name: "queued", runStatus: fire.StatusQueued, wantFired: "queued", wantFinished: ""},
		{name: "running", runStatus: fire.StatusRunning, wantFired: "running", wantFinished: ""},
		{name: "pending", runStatus: fire.StatusPending, wantFired: "fired", wantFinished: ""},
	}

	dev := testDeviceID
	fireByCase := make(map[string]string, len(cases))
	for i, tc := range cases {
		at := baseAt.Add(time.Duration(i+1) * time.Minute)
		fid := fire.FireID(testRoutineID, testTriggerID, at, tc.name)
		fireByCase[fid] = tc.name
		run := fire.RoutineRun{
			FireID:      fid,
			AccountID:   testAcctAcme,
			RoutineID:   testRoutineID,
			TriggerID:   testTriggerID,
			ScheduledAt: at,
			Status:      tc.runStatus,
			DeviceID:    &dev,
			CreatedAt:   at,
		}
		if _, err := runs.ClaimFire(acctCtx, run); err != nil {
			t.Fatalf("ClaimFire(%s): %v", tc.name, err)
		}
		if err := rec.RecordLocalFire(acctCtx, testBotAtlas, run); err != nil {
			t.Fatalf("RecordLocalFire(%s): %v", tc.name, err)
		}
	}

	envs, err := evLog.EventsAfter(acctCtx, 0, 200, 1<<20)
	if err != nil {
		t.Fatalf("EventsAfter: %v", err)
	}

	gotFired := make(map[string]string)
	gotFinished := make(map[string]string)
	for _, env := range envs {
		decoded, decErr := env.DecodeData()
		if decErr != nil {
			t.Fatalf("DecodeData(%s): %v", env.Type, decErr)
		}
		switch ev := decoded.(type) {
		case *gen.RoutineFiredEvent:
			if !validFiredEnum[ev.Status] {
				t.Errorf("routine.fired for fire_id=%s emitted invalid RoutineFiredData.status=%q", ev.FireID, ev.Status)
			}
			gotFired[ev.FireID] = ev.Status
		case *gen.RoutineRunFinishedEvent:
			gotFinished[ev.FireID] = ev.Status
		}
	}

	for i, tc := range cases {
		at := baseAt.Add(time.Duration(i+1) * time.Minute)
		fid := fire.FireID(testRoutineID, testTriggerID, at, tc.name)
		if got := gotFired[fid]; got != tc.wantFired {
			t.Errorf("case %s: routine.fired status = %q, want %q", tc.name, got, tc.wantFired)
		}
		if got := gotFinished[fid]; got != tc.wantFinished {
			t.Errorf("case %s: routine.run.finished status = %q, want %q", tc.name, got, tc.wantFinished)
		}
	}
}

// TestBugbotR1_2_RestartReconcileDeduplicatesPersistently verifies Finding 2:
// Reconnect reconcile after a daemon restart (fresh Reconciler with empty in-memory
// maps over the same SQLite DB & eventlog) NEVER duplicates events for already-emitted
// local runs or cloud-dispatched runs, while still emitting newly completed transitions.
func TestBugbotR1_2_RestartReconcileDeduplicatesPersistently(t *testing.T) {
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	fireAt := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fireAt)

	t.Run("wired_hugod_sqlite_restart_and_cloud_origin_rows", func(t *testing.T) {
		dataDir := t.TempDir()
		dsn := filepath.Join(dataDir, "hugod.db")

		openApp := func() *app.App {
			t.Helper()
			a, err := app.New(context.Background(), app.Config{
				DataDir:          dataDir,
				SQLiteDSN:        dsn,
				DisableTelemetry: true,
				Clock:            clk,
				Logger:           slog.New(slog.DiscardHandler),
				Registrars: []func(*app.App) error{
					eventlog.Wire,
					syncoutbox.Wire,
					local.Wire,
				},
			})
			if err != nil {
				t.Fatalf("app.New: %v", err)
			}
			return a
		}

		// --- Boot 1: seed routine, fire one terminal run + one non-terminal run + cloud-dispatched rows ---
		app1 := openApp()
		if err := app1.Repos.Bots.Put(acctCtx, app.BotRecord{
			ID:           testBotAtlas,
			AccountID:    testAcctAcme,
			Name:         "Atlas",
			Instructions: "helpful bot",
			ModelsJSON:   "{}",
			Placement:    "local",
			ApprovalMode: "default",
			Version:      1,
			CreatedAt:    fireAt,
		}); err != nil {
			t.Fatalf("seed bot: %v", err)
		}
		rStore1, err := storeroutines.New(storeroutines.DialectSQLite, app1.Store.DB())
		if err != nil {
			t.Fatalf("storeroutines.New: %v", err)
		}
		if err := rStore1.Routines().Put(acctCtx, storeroutines.Routine{
			ID:          testRoutineID,
			AccountID:   testAcctAcme,
			BotID:       testBotAtlas,
			Name:        "Hourly check",
			Instruction: "check",
			Enabled:     true,
			Retry:       "safe",
			Version:     1,
		}); err != nil {
			t.Fatalf("seed routine: %v", err)
		}
		if err := rStore1.Triggers().Put(acctCtx, storeroutines.RoutineTrigger{
			ID:        testTriggerID,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      string(fire.TriggerSchedule),
			Spec:      storeroutines.JSONB(`{"cron":"0 10 * * *","tz":"UTC"}`),
		}); err != nil {
			t.Fatalf("seed trigger: %v", err)
		}

		sched1 := local.FromApp(app1)
		if sched1 == nil || sched1.Reconciler() == nil {
			t.Fatal("expected wired scheduler + reconciler on boot 1")
		}
		runULID := "01J0R0N0000000000000000010"
		if err := sched1.SetDispatcher(local.LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
			return local.DispatchOutcome{Status: fire.StatusDone, RunID: runULID}, nil
		})); err != nil {
			t.Fatalf("SetDispatcher: %v", err)
		}

		routine := fire.Routine{
			ID:          testRoutineID,
			AccountID:   testAcctAcme,
			BotID:       testBotAtlas,
			Name:        "Hourly check",
			Instruction: "check",
			Enabled:     true,
			Retry:       "safe",
			Version:     1,
		}
		trigger := fire.Trigger{
			ID:        testTriggerID,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      fire.TriggerSchedule,
			Spec:      json.RawMessage(`{"cron":"0 10 * * *","tz":"UTC"}`),
		}

		// Local fire 1 -> terminal done (emits routine.fired + routine.run.finished = 2 events).
		res1, err := sched1.FireClock(acctCtx, routine, trigger, fireAt)
		if err != nil || !res1.Fired {
			t.Fatalf("FireClock 1: res=%+v err=%v", res1, err)
		}

		// Local fire 2 -> non-terminal fired (emits routine.fired = 1 event).
		if err := sched1.SetDispatcher(local.LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
			return local.DispatchOutcome{Status: fire.StatusFired}, nil
		})); err != nil {
			t.Fatalf("SetDispatcher fired: %v", err)
		}
		fireAt2 := fireAt.Add(time.Hour)
		clk.Advance(time.Hour)
		res2, err := sched1.FireClock(acctCtx, routine, trigger, fireAt2)
		if err != nil || !res2.Fired {
			t.Fatalf("FireClock 2: res=%+v err=%v", res2, err)
		}

		// Insert two cloud-dispatched historical rows directly into routine_runs
		// (never originated locally -> not in local_routine_fires).
		cloudFire1 := fire.FireID(testRoutineID, testTriggerID, fireAt.Add(-24*time.Hour), "")
		cloudFire2 := fire.FireID(testRoutineID, testTriggerID, fireAt.Add(-48*time.Hour), "")
		otherDev := "01J0DEV00000000000000CL00D"
		if err := rStore1.Runs().Put(acctCtx, storeroutines.RoutineRun{
			FireID:      cloudFire1,
			AccountID:   testAcctAcme,
			RoutineID:   testRoutineID,
			TriggerID:   testTriggerID,
			ScheduledAt: fireAt.Add(-24 * time.Hour),
			Status:      string(fire.StatusDone),
			CreatedAt:   fireAt.Add(-24 * time.Hour),
		}); err != nil {
			t.Fatalf("seed cloud run 1: %v", err)
		}
		if err := rStore1.Runs().Put(acctCtx, storeroutines.RoutineRun{
			FireID:      cloudFire2,
			AccountID:   testAcctAcme,
			RoutineID:   testRoutineID,
			TriggerID:   testTriggerID,
			ScheduledAt: fireAt.Add(-48 * time.Hour),
			Status:      string(fire.StatusDone),
			DeviceID:    &otherDev,
			CreatedAt:   fireAt.Add(-48 * time.Hour),
		}); err != nil {
			t.Fatalf("seed cloud run 2: %v", err)
		}

		beforeRestart, err := eventlog.FromApp(app1).EventsAfter(acctCtx, 0, 100, 1<<20)
		if err != nil {
			t.Fatalf("EventsAfter boot 1: %v", err)
		}
		if len(beforeRestart) != 3 {
			t.Fatalf("boot 1 event count = %d, want 3 (2 for fire1 + 1 for fire2)", len(beforeRestart))
		}
		if err := app1.Close(context.Background()); err != nil {
			t.Fatalf("app1.Close: %v", err)
		}

		// --- Boot 2 (simulated daemon restart): brand-new Reconciler over same SQLite DB ---
		app2 := openApp()
		defer func() { _ = app2.Close(context.Background()) }()
		rec2 := local.FromApp(app2).Reconciler()

		// Concurrent reconnect reconciles under -race must emit ZERO duplicates.
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, rErr := rec2.Reconcile(acctCtx)
				if rErr != nil {
					errs <- rErr
					return
				}
				if res.EmittedToOutbox != 0 {
					errs <- fmt.Errorf("expected EmittedToOutbox=0 after restart, got %d", res.EmittedToOutbox)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for rErr := range errs {
			t.Fatal(rErr)
		}

		afterRestart, err := eventlog.FromApp(app2).EventsAfter(acctCtx, 0, 100, 1<<20)
		if err != nil {
			t.Fatalf("EventsAfter boot 2: %v", err)
		}
		if len(afterRestart) != len(beforeRestart) {
			t.Fatalf("restart duplicated events: got %d, want %d", len(afterRestart), len(beforeRestart))
		}

		// Now local fire 2 finishes asynchronously (fired -> done) on boot 2.
		// Reconcile must emit ONLY routine.run.finished (1 new event, NO duplicate routine.fired).
		rStore2, err := storeroutines.New(storeroutines.DialectSQLite, app2.Store.DB())
		if err != nil {
			t.Fatalf("storeroutines.New boot 2: %v", err)
		}
		row2, err := rStore2.Runs().Get(acctCtx, res2.FireID)
		if err != nil {
			t.Fatalf("get fire 2: %v", err)
		}
		row2.Status = string(fire.StatusDone)
		if err := rStore2.Runs().Put(acctCtx, row2); err != nil {
			t.Fatalf("update fire 2 to done: %v", err)
		}

		finRes, err := rec2.Reconcile(acctCtx)
		if err != nil {
			t.Fatalf("Reconcile after fire2 completion: %v", err)
		}
		if finRes.EmittedToOutbox != 1 {
			t.Fatalf("EmittedToOutbox = %d, want 1 (only routine.run.finished)", finRes.EmittedToOutbox)
		}

		afterFinish, err := eventlog.FromApp(app2).EventsAfter(acctCtx, 0, 100, 1<<20)
		if err != nil {
			t.Fatalf("EventsAfter fire2 completion: %v", err)
		}
		if len(afterFinish) != 4 {
			t.Fatalf("event count after fire2 completion = %d, want 4", len(afterFinish))
		}
		if afterFinish[3].Type != string(gen.EventTypeRoutineRunFinished) {
			t.Fatalf("4th event type = %q, want %q", afterFinish[3].Type, gen.EventTypeRoutineRunFinished)
		}

		// Reconcile again: fully terminal now -> 0 scanned, 0 emitted.
		finalRes, err := rec2.Reconcile(acctCtx)
		if err != nil {
			t.Fatalf("final Reconcile: %v", err)
		}
		if finalRes.Scanned != 0 || finalRes.EmittedToOutbox != 0 {
			t.Fatalf("expected 0 scanned and 0 emitted once terminal, got %+v", finalRes)
		}
	})

	t.Run("eventlog_lister_dedup_without_shared_db", func(t *testing.T) {
		evLog := openTestEventLog(t, clk)
		runs := newMemoryRunStore()
		dev := testDeviceID
		fid := fire.FireID(testRoutineID, testTriggerID, fireAt, "evl-restart")
		run := fire.RoutineRun{
			FireID:      fid,
			AccountID:   testAcctAcme,
			RoutineID:   testRoutineID,
			TriggerID:   testTriggerID,
			ScheduledAt: fireAt,
			Status:      fire.StatusDone,
			DeviceID:    &dev,
			CreatedAt:   fireAt,
		}
		if _, err := runs.ClaimFire(acctCtx, run); err != nil {
			t.Fatalf("ClaimFire: %v", err)
		}

		// Instance 1 emits routine.fired + routine.run.finished.
		rec1, err := local.NewReconciler(local.ReconcilerConfig{
			Runs:     runs,
			Events:   evLog,
			DeviceID: testDeviceID,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewReconciler 1: %v", err)
		}
		if err := rec1.RecordLocalFire(acctCtx, testBotAtlas, run); err != nil {
			t.Fatalf("RecordLocalFire: %v", err)
		}

		// Instance 2 (fresh in-memory maps, DB == nil) hydrates via EventLister.
		rec2, err := local.NewReconciler(local.ReconcilerConfig{
			Runs:     runs,
			Events:   evLog,
			DeviceID: testDeviceID,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewReconciler 2: %v", err)
		}
		res, err := rec2.Reconcile(acctCtx)
		if err != nil {
			t.Fatalf("rec2.Reconcile: %v", err)
		}
		if res.EmittedToOutbox != 0 {
			t.Fatalf("expected 0 duplicate events via EventLister, got %d", res.EmittedToOutbox)
		}
		envs, err := evLog.EventsAfter(acctCtx, 0, 50, 1<<20)
		if err != nil {
			t.Fatalf("EventsAfter: %v", err)
		}
		if len(envs) != 2 {
			t.Fatalf("total events = %d, want 2 (no duplicates)", len(envs))
		}
	})
}

type errNotFoundRunStore struct {
	local.RunStore
	missingRoutineID string
}

func (s *errNotFoundRunStore) ClaimFire(ctx context.Context, run fire.RoutineRun) (bool, error) {
	if run.RoutineID == s.missingRoutineID {
		return false, ports.ErrNotFound
	}
	return s.RunStore.ClaimFire(ctx, run)
}

func (s *errNotFoundRunStore) Put(ctx context.Context, run fire.RoutineRun) error {
	if run.RoutineID == s.missingRoutineID {
		return ports.ErrNotFound
	}
	return s.RunStore.Put(ctx, run)
}

// TestBugbotR1_3_CloudReconcileOrphansAndRunIDSanitization verifies Finding 3:
// Deleted/missing routines (FK miss or ErrNotFound) are skipped per-item as
// logged orphans rather than failing the entire SyncFrame batch, and non-ULID
// RunIDs (e.g. "run_<fire_id>") are omitted as nil while valid 26-char ULIDs
// are preserved so PostgreSQL char(26) never rejects sync batches.
func TestBugbotR1_3_CloudReconcileOrphansAndRunIDSanitization(t *testing.T) {
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	fireAt := time.Date(2026, 6, 15, 11, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fireAt)

	// Boot a real SQLite store with foreign keys enforced (mirrors Postgres FK on routine_runs.routine_id).
	dataDir := t.TempDir()
	a, err := app.New(context.Background(), app.Config{
		DataDir:          dataDir,
		SQLiteDSN:        filepath.Join(dataDir, "cloud.db"),
		DisableTelemetry: true,
		Clock:            clk,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer func() { _ = a.Close(context.Background()) }()

	if _, err := a.Store.DB().ExecContext(context.Background(), `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("enable foreign_keys: %v", err)
	}
	if err := a.Repos.Bots.Put(acctCtx, app.BotRecord{
		ID:           testBotAtlas,
		AccountID:    testAcctAcme,
		Name:         "Atlas",
		Instructions: "helpful bot",
		ModelsJSON:   "{}",
		Placement:    "cloud",
		ApprovalMode: "default",
		Version:      1,
		CreatedAt:    fireAt,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	rStore, err := storeroutines.New(storeroutines.DialectSQLite, a.Store.DB())
	if err != nil {
		t.Fatalf("storeroutines.New: %v", err)
	}
	// Seed ONLY testRoutineID; testRoutineID2 is intentionally absent (deleted routine).
	if err := rStore.Routines().Put(acctCtx, storeroutines.Routine{
		ID:          testRoutineID,
		AccountID:   testAcctAcme,
		BotID:       testBotAtlas,
		Name:        "Active routine",
		Instruction: "run",
		Enabled:     true,
		Retry:       "safe",
		Version:     1,
	}); err != nil {
		t.Fatalf("seed active routine: %v", err)
	}

	cloudRuns, err := cloud.AdaptRunStore(
		rStore.Runs(),
		func(r fire.RoutineRun) storeroutines.RoutineRun {
			return storeroutines.RoutineRun{
				FireID:      r.FireID,
				AccountID:   r.AccountID,
				RoutineID:   r.RoutineID,
				TriggerID:   r.TriggerID,
				ScheduledAt: r.ScheduledAt,
				Status:      string(r.Status),
				RunID:       r.RunID,
				DeviceID:    r.DeviceID,
				CreatedAt:   r.CreatedAt,
			}
		},
		func(row storeroutines.RoutineRun) fire.RoutineRun {
			return fire.RoutineRun{
				FireID:      row.FireID,
				AccountID:   row.AccountID,
				RoutineID:   row.RoutineID,
				TriggerID:   row.TriggerID,
				ScheduledAt: row.ScheduledAt,
				Status:      fire.RunStatus(row.Status),
				RunID:       row.RunID,
				DeviceID:    row.DeviceID,
				CreatedAt:   row.CreatedAt,
			}
		},
	)
	if err != nil {
		t.Fatalf("AdaptRunStore: %v", err)
	}

	deletedRoutineID := testRoutineID2
	orphanFireID := fire.FireID(deletedRoutineID, testTriggerID, fireAt, "orphan-env")
	longRunFireID := fire.FireID(testRoutineID, testTriggerID, fireAt, "long-run-id")
	validULIDFireID := fire.FireID(testRoutineID, testTriggerID, fireAt.Add(time.Minute), "valid-ulid")
	validULID := "01J0R0N0000000000000000099"

	encodeEnv := func(seq int64, runID string, evType gen.EventType, ev gen.HugoEvent) gen.EventEnvelope {
		t.Helper()
		b, encErr := gen.EncodeEventEnvelope(gen.EventEnvelope{
			Type:      string(evType),
			AccountID: testAcctAcme,
			DeviceID:  testDeviceID,
			Seq:       seq,
			At:        fireAt,
			BotID:     testBotAtlas,
			RunID:     runID,
		}, ev)
		if encErr != nil {
			t.Fatalf("EncodeEventEnvelope: %v", encErr)
		}
		var env gen.EventEnvelope
		if err := json.Unmarshal(b, &env); err != nil {
			t.Fatalf("Unmarshal envelope: %v", err)
		}
		return env
	}

	envelopes := []gen.EventEnvelope{
		// 1) Orphan event for deleted routine -> triggers FK violation, must be skipped!
		encodeEnv(1, validULID, gen.EventTypeRoutineFired, gen.RoutineFiredEvent{
			FireID:      orphanFireID,
			RoutineID:   deletedRoutineID,
			TriggerID:   testTriggerID,
			Status:      "fired",
			ScheduledAt: fireAt.Format(time.RFC3339),
		}),
		// 2) Valid routine with synthetic non-ULID "run_<fire_id>" (>26 chars) -> RunID must become nil!
		encodeEnv(2, "run_"+longRunFireID, gen.EventTypeRoutineFired, gen.RoutineFiredEvent{
			FireID:      longRunFireID,
			RoutineID:   testRoutineID,
			TriggerID:   testTriggerID,
			Status:      "fired",
			ScheduledAt: fireAt.Format(time.RFC3339),
		}),
		encodeEnv(3, "run_"+longRunFireID, gen.EventTypeRoutineRunFinished, gen.RoutineRunFinishedEvent{
			FireID:    longRunFireID,
			RoutineID: testRoutineID,
			Status:    "done",
		}),
		// 3) Valid routine with canonical 26-char Crockford Base32 ULID -> RunID must be preserved!
		encodeEnv(4, validULID, gen.EventTypeRoutineFired, gen.RoutineFiredEvent{
			FireID:      validULIDFireID,
			RoutineID:   testRoutineID,
			TriggerID:   testTriggerID,
			Status:      "fired",
			ScheduledAt: fireAt.Add(time.Minute).Format(time.RFC3339),
		}),
		encodeEnv(5, validULID, gen.EventTypeRoutineRunFinished, gen.RoutineRunFinishedEvent{
			FireID:    validULIDFireID,
			RoutineID: testRoutineID,
			Status:    "done",
		}),
	}

	envRes, err := local.ReconcileCloudEnvelopes(acctCtx, cloudRuns, envelopes)
	if err != nil {
		t.Fatalf("ReconcileCloudEnvelopes must not fail batch on orphan routine: %v", err)
	}
	if envRes.SkippedOrphans != 1 {
		t.Fatalf("SkippedOrphans = %d, want 1 (res=%+v)", envRes.SkippedOrphans, envRes)
	}
	if envRes.Recorded != 2 {
		t.Fatalf("Recorded = %d, want 2 (res=%+v)", envRes.Recorded, envRes)
	}

	gotLong, err := cloudRuns.Get(acctCtx, longRunFireID)
	if err != nil {
		t.Fatalf("Get(longRunFireID): %v", err)
	}
	if gotLong.Status != fire.StatusDone {
		t.Fatalf("longRunFireID status = %q, want done", gotLong.Status)
	}
	if gotLong.RunID != nil {
		t.Fatalf("expected non-ULID RunID to be omitted as nil, got %q", *gotLong.RunID)
	}

	gotValid, err := cloudRuns.Get(acctCtx, validULIDFireID)
	if err != nil {
		t.Fatalf("Get(validULIDFireID): %v", err)
	}
	if gotValid.RunID == nil || *gotValid.RunID != validULID {
		t.Fatalf("expected canonical ULID RunID %q preserved, got %v", validULID, gotValid.RunID)
	}

	// Verify ReconcileCloudFires directly also handles ports.ErrNotFound orphans + non-ULID RunIDs.
	memWrapped := &errNotFoundRunStore{
		RunStore:         newMemoryRunStore(),
		missingRoutineID: deletedRoutineID,
	}
	badRunID := "run_synthetic_non_ulid_1234567890"
	directFireID := fire.FireID(testRoutineID, testTriggerID, fireAt.Add(2*time.Minute), "direct")
	directRes, err := local.ReconcileCloudFires(acctCtx, memWrapped, []local.SyncFireRecord{
		{
			BotID: testBotAtlas,
			Run: fire.RoutineRun{
				FireID:      fire.FireID(deletedRoutineID, testTriggerID, fireAt, "not-found"),
				AccountID:   testAcctAcme,
				RoutineID:   deletedRoutineID,
				TriggerID:   testTriggerID,
				ScheduledAt: fireAt,
				Status:      fire.StatusDone,
			},
		},
		{
			BotID: testBotAtlas,
			Run: fire.RoutineRun{
				FireID:      directFireID,
				AccountID:   testAcctAcme,
				RoutineID:   testRoutineID,
				TriggerID:   testTriggerID,
				ScheduledAt: fireAt.Add(2 * time.Minute),
				Status:      fire.StatusDone,
				RunID:       &badRunID,
			},
		},
	})
	if err != nil {
		t.Fatalf("ReconcileCloudFires must skip ErrNotFound orphan without failing batch: %v", err)
	}
	if directRes.SkippedOrphans != 1 || directRes.Recorded != 1 {
		t.Fatalf("unexpected direct ReconcileCloudFires result: %+v", directRes)
	}
	gotDirect, err := memWrapped.Get(acctCtx, directFireID)
	if err != nil {
		t.Fatalf("memWrapped.Get: %v", err)
	}
	if gotDirect.RunID != nil {
		t.Fatalf("direct ReconcileCloudFires expected non-ULID RunID omitted as nil, got %q", *gotDirect.RunID)
	}
}

type stubWatchEvaluator struct {
	fn func(ctx context.Context, routine fire.Routine, trigger fire.Trigger) (watch.CheckResult, error)
}

func (s stubWatchEvaluator) Check(ctx context.Context, routine fire.Routine, trigger fire.Trigger) (watch.CheckResult, error) {
	return s.fn(ctx, routine, trigger)
}

// TestBugbotR1_4_WiredHugodExecutesLocalWatchTriggersAndSetWatcher verifies Finding 4:
// local.Wire attaches a live internal/routines/watch.Watcher so local `files` and
// `command` watch triggers execute in a wired hugod process, and SetWatcher allows
// swapping the watcher concurrency-safely.
func TestBugbotR1_4_WiredHugodExecutesLocalWatchTriggersAndSetWatcher(t *testing.T) {
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	baseAt := time.Date(2026, 6, 15, 13, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(baseAt)
	dataDir := t.TempDir()

	inboxDir := filepath.Join(dataDir, "inbox")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatalf("mkdir inbox: %v", err)
	}
	cmdFile := filepath.Join(dataDir, "state.txt")
	if err := os.WriteFile(cmdFile, []byte("v1\n"), 0o600); err != nil {
		t.Fatalf("write state.txt v1: %v", err)
	}

	a, err := app.New(context.Background(), app.Config{
		DataDir:          dataDir,
		SQLiteDSN:        filepath.Join(dataDir, "hugod.db"),
		DisableTelemetry: true,
		Clock:            clk,
		Logger:           slog.New(slog.DiscardHandler),
		Registrars: []func(*app.App) error{
			eventlog.Wire,
			syncoutbox.Wire,
			local.Wire,
		},
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer func() { _ = a.Close(context.Background()) }()

	sched := local.FromApp(a)
	if sched == nil {
		t.Fatal("local.FromApp(a) = nil")
	}
	if sched.Watcher() == nil {
		t.Fatal("expected local.Wire to attach a non-nil WatchEvaluator on Scheduler")
	}

	var (
		mu             sync.Mutex
		firedTriggers  = make(map[string]string) // triggerID -> fireID
		dispatchedDone = make(chan struct{}, 4)
	)
	watchULID := "01J0R0N0000000000000000044"
	if err := sched.SetDispatcher(local.LocalDispatchFunc(func(_ context.Context, claim fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
		mu.Lock()
		firedTriggers[claim.Trigger.ID] = claim.FireID
		mu.Unlock()
		select {
		case dispatchedDone <- struct{}{}:
		default:
		}
		return local.DispatchOutcome{Status: fire.StatusDone, RunID: watchULID}, nil
	})); err != nil {
		t.Fatalf("SetDispatcher: %v", err)
	}

	if err := a.Repos.Bots.Put(acctCtx, app.BotRecord{
		ID:           testBotAtlas,
		AccountID:    testAcctAcme,
		Name:         "Atlas",
		Instructions: "watch local files and commands",
		ModelsJSON:   "{}",
		Placement:    "local",
		ApprovalMode: "default",
		Version:      1,
		CreatedAt:    baseAt,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	rStore, err := storeroutines.New(storeroutines.DialectSQLite, a.Store.DB())
	if err != nil {
		t.Fatalf("storeroutines.New: %v", err)
	}
	if err := rStore.Routines().Put(acctCtx, storeroutines.Routine{
		ID:          testRoutineID,
		AccountID:   testAcctAcme,
		BotID:       testBotAtlas,
		Name:        "Local watchers",
		Instruction: "react to local file/command changes",
		Enabled:     true,
		Retry:       "safe",
		Version:     1,
	}); err != nil {
		t.Fatalf("seed routine: %v", err)
	}
	if err := rStore.Triggers().Put(acctCtx, storeroutines.RoutineTrigger{
		ID:        testTriggerID,
		AccountID: testAcctAcme,
		RoutineID: testRoutineID,
		Kind:      string(fire.TriggerWatch),
		Spec:      storeroutines.JSONB(`{"source":"files","path":"/home/hugo/inbox","interval":"5m"}`),
	}); err != nil {
		t.Fatalf("seed files trigger: %v", err)
	}
	if err := rStore.Triggers().Put(acctCtx, storeroutines.RoutineTrigger{
		ID:        testTriggerID2,
		AccountID: testAcctAcme,
		RoutineID: testRoutineID,
		Kind:      string(fire.TriggerWatch),
		Spec:      storeroutines.JSONB(`{"source":"command","argv":["/bin/sh","-c","cat state.txt"],"interval":"5m"}`),
	}); err != nil {
		t.Fatalf("seed command trigger: %v", err)
	}

	if err := sched.Reload(context.Background()); err != nil {
		t.Fatalf("sched.Reload: %v", err)
	}
	// Baseline tick while clock is frozen records initial hashes for both watches (0 fires).
	res1, err := sched.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick 1 baseline: %v", err)
	}
	if len(res1) != 0 {
		t.Fatalf("expected 0 fires on baseline tick, got %+v", res1)
	}

	// Mutate watched directory and watched command file, advance 5m, and wake the
	// wired hugod scheduler loop so BOTH local watches fire end-to-end.
	if err := os.WriteFile(filepath.Join(inboxDir, "invoice.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("write inbox/invoice.txt: %v", err)
	}
	if err := os.WriteFile(cmdFile, []byte("v2\n"), 0o600); err != nil {
		t.Fatalf("write state.txt v2: %v", err)
	}
	clk.Advance(5 * time.Minute)
	sched.NotifyRoutineChanged()

	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(firedTriggers)
		mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			mu.Lock()
			t.Fatalf("timed out waiting for wired hugod local watches (files + command) to fire; got %v", firedTriggers)
		}
		select {
		case <-dispatchedDone:
		case <-time.After(10 * time.Millisecond):
		}
	}

	// Verify both watch fires persisted post-dispatch StatusDone + RunID into SQLite.
	mu.Lock()
	snapshot := make(map[string]string, len(firedTriggers))
	for k, v := range firedTriggers {
		snapshot[k] = v
	}
	mu.Unlock()
	for _, trigID := range []string{testTriggerID, testTriggerID2} {
		fid := snapshot[trigID]
		if fid == "" {
			t.Fatalf("trigger %s did not fire", trigID)
		}
		rowDeadline := time.Now().Add(2 * time.Second)
		for {
			row, getErr := rStore.Runs().Get(acctCtx, fid)
			if getErr == nil && row.Status == string(fire.StatusDone) && row.RunID != nil && *row.RunID == watchULID {
				break
			}
			if time.Now().After(rowDeadline) {
				t.Fatalf("trigger %s fire %s persisted row = %+v (err=%v), want status=done run_id=%s", trigID, fid, row, getErr, watchULID)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// Verify SetWatcher replaces the watcher cleanly under -race.
	var customChecks atomic.Int32
	sched.SetWatcher(stubWatchEvaluator{
		fn: func(_ context.Context, routine fire.Routine, trigger fire.Trigger) (watch.CheckResult, error) {
			customChecks.Add(1)
			return watch.CheckResult{
				RoutineID: routine.ID,
				TriggerID: trigger.ID,
				Checked:   true,
			}, nil
		},
	})
	if _, err := sched.Tick(context.Background()); err != nil {
		t.Fatalf("Tick after SetWatcher: %v", err)
	}
	if customChecks.Load() < 2 {
		t.Fatalf("custom watcher Check calls = %d, want >= 2", customChecks.Load())
	}
}

// TestBugbotR1_5_WireDefersRunUntilRegistrarsAttachDispatcher verifies Finding 5:
// local.Wire does not start sched.Run mid-Wire; it starts only after all hugod
// registrars finish so a downstream registrar calling SetDispatcher intercepts
// the initial due tick before defaultDispatch can claim it.
func TestBugbotR1_5_WireDefersRunUntilRegistrarsAttachDispatcher(t *testing.T) {
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	fireAt := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fireAt)
	dataDir := t.TempDir()
	dsn := filepath.Join(dataDir, "hugod.db")

	// Pre-seed an already-due offline schedule routine before booting the real app.
	seedApp, err := app.New(context.Background(), app.Config{
		DataDir:          dataDir,
		SQLiteDSN:        dsn,
		DisableTelemetry: true,
		Clock:            clk,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("seed app.New: %v", err)
	}
	if err := seedApp.Repos.Bots.Put(acctCtx, app.BotRecord{
		ID:           testBotAtlas,
		AccountID:    testAcctAcme,
		Name:         "Atlas",
		Instructions: "startup due routine",
		ModelsJSON:   "{}",
		Placement:    "local",
		ApprovalMode: "default",
		Version:      1,
		CreatedAt:    fireAt,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	seedRStore, err := storeroutines.New(storeroutines.DialectSQLite, seedApp.Store.DB())
	if err != nil {
		t.Fatalf("storeroutines.New: %v", err)
	}
	if err := seedRStore.Routines().Put(acctCtx, storeroutines.Routine{
		ID:          testRoutineID,
		AccountID:   testAcctAcme,
		BotID:       testBotAtlas,
		Name:        "Already due at boot",
		Instruction: "run immediately",
		Enabled:     true,
		Retry:       "safe",
		Version:     1,
	}); err != nil {
		t.Fatalf("seed routine: %v", err)
	}
	if err := seedRStore.Triggers().Put(acctCtx, storeroutines.RoutineTrigger{
		ID:        testTriggerID,
		AccountID: testAcctAcme,
		RoutineID: testRoutineID,
		Kind:      string(fire.TriggerSchedule),
		Spec:      storeroutines.JSONB(`{"cron":"* * * * *","tz":"UTC"}`),
	}); err != nil {
		t.Fatalf("seed trigger: %v", err)
	}
	if err := seedApp.Close(context.Background()); err != nil {
		t.Fatalf("seedApp.Close: %v", err)
	}

	wantFireID := fire.FireID(testRoutineID, testTriggerID, fireAt, "")
	customRunULID := "01J0R0N0000000000000000055"
	dispatchedCh := make(chan string, 1)

	lateRegistrar := func(a *app.App) error {
		// Pause deliberately after local.Wire: if sched.Run had started mid-Wire,
		// defaultDispatch would already have claimed wantFireID during this window.
		time.Sleep(35 * time.Millisecond)

		rs, rsErr := storeroutines.New(storeroutines.DialectSQLite, a.Store.DB())
		if rsErr != nil {
			return rsErr
		}
		if _, getErr := rs.Runs().Get(acctCtx, wantFireID); !errors.Is(getErr, ports.ErrNotFound) {
			return fmt.Errorf("scheduler already fired %s before late registrar attached dispatcher (getErr=%v)", wantFireID, getErr)
		}
		return local.FromApp(a).SetDispatcher(local.LocalDispatchFunc(func(_ context.Context, claim fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
			select {
			case dispatchedCh <- claim.FireID:
			default:
			}
			return local.DispatchOutcome{Status: fire.StatusDone, RunID: customRunULID}, nil
		}))
	}

	a, err := app.New(context.Background(), app.Config{
		DataDir:          dataDir,
		SQLiteDSN:        dsn,
		DisableTelemetry: true,
		Clock:            clk,
		Logger:           slog.New(slog.DiscardHandler),
		Registrars: []func(*app.App) error{
			eventlog.Wire,
			syncoutbox.Wire,
			local.Wire,
			lateRegistrar,
		},
	})
	if err != nil {
		t.Fatalf("app.New with lateRegistrar: %v", err)
	}
	defer func() { _ = a.Close(context.Background()) }()

	select {
	case gotFireID := <-dispatchedCh:
		if gotFireID != wantFireID {
			t.Fatalf("dispatched fire_id = %q, want %q", gotFireID, wantFireID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for deferred sched.Run initial tick to invoke late-attached dispatcher")
	}

	// Verify persisted routine_runs row reflects the late-attached dispatcher (done + customRunULID).
	rStore, err := storeroutines.New(storeroutines.DialectSQLite, a.Store.DB())
	if err != nil {
		t.Fatalf("storeroutines.New: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		row, getErr := rStore.Runs().Get(acctCtx, wantFireID)
		if getErr == nil && row.Status == string(fire.StatusDone) && row.RunID != nil && *row.RunID == customRunULID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("persisted row never reached late dispatcher state: row=%+v err=%v", row, getErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Verify a failing registrar after local.Wire cleans up cleanly without starting sched.Run.
	failDir := t.TempDir()
	_, failErr := app.New(context.Background(), app.Config{
		DataDir:          failDir,
		SQLiteDSN:        filepath.Join(failDir, "fail.db"),
		DisableTelemetry: true,
		Clock:            clk,
		Logger:           slog.New(slog.DiscardHandler),
		Registrars: []func(*app.App) error{
			eventlog.Wire,
			local.Wire,
			func(_ *app.App) error { return errors.New("boom") },
		},
	})
	if failErr == nil {
		t.Fatal("expected app.New to fail when downstream registrar returns error")
	}
}

// TestBugbotR1_6_WatchFireReloadsAndPersistsPostDispatchMetadata verifies Finding 6:
// After s.watcher.Check fires a watch trigger, Scheduler.Tick reloads and persists
// the authoritative post-dispatch RoutineRun (Status, RunID, DeviceID) before calling
// RecordLocalFire, never leaving stale pending status on success or dispatch failure.
func TestBugbotR1_6_WatchFireReloadsAndPersistsPostDispatchMetadata(t *testing.T) {
	acctCtx := ports.WithAccount(context.Background(), testAcctAcme)
	baseAt := time.Date(2026, 6, 15, 15, 0, 0, 0, time.UTC)

	watchTrigger := fire.Trigger{
		ID:        testTriggerID,
		AccountID: testAcctAcme,
		RoutineID: testRoutineID,
		Kind:      fire.TriggerWatch,
		Spec:      json.RawMessage(`{"source":"command","argv":["check-watch"],"interval":"5m"}`),
	}
	routine := fire.Routine{
		ID:          testRoutineID,
		AccountID:   testAcctAcme,
		BotID:       testBotAtlas,
		Name:        "Watch metadata",
		Instruction: "check",
		Enabled:     true,
		Version:     1,
		Triggers:    []fire.Trigger{watchTrigger},
	}

	t.Run("reloads_post_dispatch_done_and_run_id_from_store", func(t *testing.T) {
		clk := fakes.NewFakeClock(baseAt)
		runs := newMemoryRunStore()
		evLog := openTestEventLog(t, clk)
		rec, err := local.NewReconciler(local.ReconcilerConfig{
			Runs:     runs,
			Events:   evLog,
			DeviceID: testDeviceID,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewReconciler: %v", err)
		}

		boxClock := computerfake.NewClock(baseAt)
		box := computerfake.NewBox(computerfake.WithBoxClock(boxClock), computerfake.WithoutBuiltinExec())
		var changed atomic.Bool
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) > 0 && req.Argv[0] == "check-watch" && !changed.Load()
		}, computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("baseline\n")}},
		})
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) > 0 && req.Argv[0] == "check-watch" && changed.Load()
		}, computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("changed\n")}},
		})

		wantRunULID := "01J0R0N0000000000000000066"
		watcher, err := watch.New(watch.Config{
			Claimer: runs,
			// watch.New defaults InitialStatus to StatusPending so res.FireResult.Run
			// carries stale pending, while this dispatcher writes post-dispatch StatusDone + RunID.
			Dispatcher: watch.DispatchFunc(func(ctx context.Context, ev watch.FireEvent) error {
				row, getErr := runs.Get(ctx, ev.Claim.FireID)
				if getErr != nil {
					return getErr
				}
				row.Status = fire.StatusDone
				rID := wantRunULID
				row.RunID = &rID
				return runs.Put(ctx, row)
			}),
			Box:   box,
			Owner: watch.OwnerLocal,
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("watch.New: %v", err)
		}

		sched, err := local.NewScheduler(local.SchedulerConfig{
			Source: local.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Runs: runs,
			Dispatcher: local.LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
				return local.DispatchOutcome{Status: fire.StatusDone}, nil
			}),
			Reachability: local.CloudReachabilityFunc(func() bool { return true }),
			Watcher:      watcher,
			Reconciler:   rec,
			DeviceID:     testDeviceID,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}
		if err := sched.Reload(context.Background()); err != nil {
			t.Fatalf("Reload: %v", err)
		}
		if _, err := sched.Tick(context.Background()); err != nil {
			t.Fatalf("Tick 1 baseline: %v", err)
		}

		clk.Advance(5 * time.Minute)
		changed.Store(true)
		res, err := sched.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick 2 changed: %v", err)
		}
		if len(res) != 1 || !res[0].Fired {
			t.Fatalf("expected 1 watch fire, got %+v", res)
		}
		if res[0].Status != fire.StatusDone {
			t.Fatalf("TickResult.Status = %q, want done (must not stay pending)", res[0].Status)
		}
		if res[0].Run.RunID == nil || *res[0].Run.RunID != wantRunULID {
			t.Fatalf("TickResult.Run.RunID = %v, want %q", res[0].Run.RunID, wantRunULID)
		}
		if res[0].Run.DeviceID == nil || *res[0].Run.DeviceID != testDeviceID {
			t.Fatalf("TickResult.Run.DeviceID = %v, want %q", res[0].Run.DeviceID, testDeviceID)
		}

		persisted, err := runs.Get(acctCtx, res[0].FireID)
		if err != nil {
			t.Fatalf("runs.Get: %v", err)
		}
		if persisted.Status != fire.StatusDone || persisted.DeviceID == nil || *persisted.DeviceID != testDeviceID || persisted.RunID == nil || *persisted.RunID != wantRunULID {
			t.Fatalf("persisted watch run missing post-dispatch fields: %+v", persisted)
		}

		envs, err := evLog.EventsAfter(acctCtx, 0, 20, 1<<20)
		if err != nil {
			t.Fatalf("EventsAfter: %v", err)
		}
		if len(envs) != 2 {
			t.Fatalf("event count = %d, want 2 (routine.fired + routine.run.finished)", len(envs))
		}
		firedDec, _ := envs[0].DecodeData()
		finDec, _ := envs[1].DecodeData()
		if fe, ok := firedDec.(*gen.RoutineFiredEvent); !ok || fe.Status != "fired" {
			t.Fatalf("expected routine.fired with status=fired, got %#v", firedDec)
		}
		if fne, ok := finDec.(*gen.RoutineRunFinishedEvent); !ok || fne.Status != "done" {
			t.Fatalf("expected routine.run.finished with status=done, got %#v", finDec)
		}
		if envs[1].RunID != wantRunULID {
			t.Fatalf("routine.run.finished envelope RunID = %q, want %q", envs[1].RunID, wantRunULID)
		}
	})

	t.Run("promotes_stale_pending_when_watcher_leaves_pending_and_persists_failed_on_error", func(t *testing.T) {
		clk := fakes.NewFakeClock(baseAt)
		runs := newMemoryRunStore()
		evLog := openTestEventLog(t, clk)
		rec, err := local.NewReconciler(local.ReconcilerConfig{
			Runs:     runs,
			Events:   evLog,
			DeviceID: testDeviceID,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewReconciler: %v", err)
		}

		boxClock := computerfake.NewClock(baseAt)
		box := computerfake.NewBox(computerfake.WithBoxClock(boxClock), computerfake.WithoutBuiltinExec())
		var step atomic.Int32
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) > 0 && req.Argv[0] == "check-watch" && step.Load() == 0
		}, computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("step-0\n")}},
		})
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) > 0 && req.Argv[0] == "check-watch" && step.Load() == 1
		}, computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("step-1\n")}},
		})
		box.ScriptExec(func(req ports.ExecRequest) bool {
			return len(req.Argv) > 0 && req.Argv[0] == "check-watch" && step.Load() == 2
		}, computerfake.ScriptedExec{
			ExitCode: 0,
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("step-2\n")}},
		})

		var failDispatch atomic.Bool
		watcher, err := watch.New(watch.Config{
			Claimer: runs,
			// Intentionally does NOT update runs row (leaves stale InitialStatus=pending).
			Dispatcher: watch.DispatchFunc(func(_ context.Context, _ watch.FireEvent) error {
				if failDispatch.Load() {
					return errors.New("executor crashed")
				}
				return nil
			}),
			Box:   box,
			Owner: watch.OwnerLocal,
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("watch.New: %v", err)
		}

		sched, err := local.NewScheduler(local.SchedulerConfig{
			Source: local.RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Runs: runs,
			Dispatcher: local.LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (local.DispatchOutcome, error) {
				return local.DispatchOutcome{Status: fire.StatusFired}, nil
			}),
			Reachability: local.CloudReachabilityFunc(func() bool { return true }),
			Watcher:      watcher,
			Reconciler:   rec,
			DeviceID:     testDeviceID,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}
		if err := sched.Reload(context.Background()); err != nil {
			t.Fatalf("Reload: %v", err)
		}
		// Baseline
		if _, err := sched.Tick(context.Background()); err != nil {
			t.Fatalf("baseline tick: %v", err)
		}

		// Step 1: watcher succeeds without updating pending row -> Scheduler promotes & persists fired + DeviceID.
		clk.Advance(5 * time.Minute)
		step.Store(1)
		res1, err := sched.Tick(context.Background())
		if err != nil {
			t.Fatalf("tick 1: %v", err)
		}
		if len(res1) != 1 || res1[0].Status != fire.StatusFired {
			t.Fatalf("expected stale pending promoted to fired, got %+v", res1)
		}
		row1, err := runs.Get(acctCtx, res1[0].FireID)
		if err != nil {
			t.Fatalf("runs.Get(row1): %v", err)
		}
		if row1.Status != fire.StatusFired || row1.DeviceID == nil || *row1.DeviceID != testDeviceID {
			t.Fatalf("persisted row1 still stale pending or missing DeviceID: %+v", row1)
		}

		// Step 2: watcher fails after ClaimFire -> Scheduler persists StatusFailed and records finished(failed).
		clk.Advance(5 * time.Minute)
		step.Store(2)
		failDispatch.Store(true)
		_, tickErr := sched.Tick(context.Background())
		if tickErr == nil {
			t.Fatal("expected tick error when watch dispatch fails")
		}
		page, err := runs.List(acctCtx, ports.ListOpts{Limit: 10})
		if err != nil {
			t.Fatalf("runs.List: %v", err)
		}
		foundFailed := false
		for _, r := range page.Items {
			if r.FireID == row1.FireID {
				continue
			}
			if r.Status != fire.StatusFailed || r.DeviceID == nil || *r.DeviceID != testDeviceID {
				t.Fatalf("failed watch claim left in unexpected state: %+v", r)
			}
			foundFailed = true
		}
		if !foundFailed {
			t.Fatal("expected failed watch fire row persisted with StatusFailed")
		}
	})
}
