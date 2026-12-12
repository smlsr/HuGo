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
					RunID:  "01J0RUN00000000000000LOCAL",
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
					RunID:  "01J0RUN0000000000000000AC3",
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
		RunID:     "01J0RUN00000000000000SPLIT",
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
	if row.Status != fire.StatusDone || row.TriggerID != testTriggerID || row.RunID == nil || *row.RunID != "01J0RUN00000000000000SPLIT" {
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
