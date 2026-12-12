package commands_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/sync/commands"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAccountA = "01H0000000000000000000ACTA"
	testAccountB = "01H0000000000000000000ACTB"
	testDevice1  = "01H0000000000000000000DEV1"
	testDevice2  = "01H0000000000000000000DEV2"
)

// connectPipe runs Queue.ServeStream and Inbox.RunStream over a synchronous
// full-duplex net.Pipe() until cancel is called, returning a stop function that
// cleanly terminates both sides and waits for goroutine exit.
func connectPipe(
	t *testing.T,
	queue *commands.Queue,
	inbox *commands.Inbox,
	accountID, deviceID string,
) (stop func()) {
	t.Helper()
	cloudConn, botConn := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = queue.ServeStream(ctx, accountID, deviceID, cloudConn)
		_ = cloudConn.Close()
	}()
	go func() {
		defer wg.Done()
		_ = inbox.RunStream(ctx, accountID, deviceID, botConn)
		_ = botConn.Close()
	}()

	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			_ = cloudConn.Close()
			_ = botConn.Close()
			wg.Wait()
		})
	}
	t.Cleanup(stop)
	return stop
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, desc)
}

func openTestDevicesStore(t *testing.T) (*devices.Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "cloud_commands.db")
	sqlDB, err := devices.OpenSQLiteDB(ctx, dbFile)
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("migrate Up: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}
	gormDB, err := devices.OpenGORM(sqlDB, devices.DialectSQLite)
	if err != nil {
		t.Fatalf("OpenGORM: %v", err)
	}
	st, err := devices.NewStore(gormDB, devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	return st, sqlDB
}

func seedDevice(t *testing.T, st *devices.Store, accountID, deviceID string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	err := st.Devices.Put(ctx, devices.Device{
		ID:        deviceID,
		AccountID: accountID,
		Name:      "test-device",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatalf("seed device %s: %v", deviceID, err)
	}
}

// TestAC1_OfflineQueueThenDrainInCSeqOrderAndAckOnce verifies AC-1:
// Given three commands queued while offline, when the bot reconnects, then
// they apply in cseq order and each is acked once.
func TestAC1_OfflineQueueThenDrainInCSeqOrderAndAckOnce(t *testing.T) {
	t.Parallel()

	clk := fakes.NewFakeClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)
	ctx := ports.WithAccount(context.Background(), testAccountA)

	var (
		ackMu     sync.Mutex
		ackCounts = make(map[int64]int)
		ackOrder  []int64
	)
	store := commands.NewMemoryStore(clk)
	queue, err := commands.NewQueue(commands.QueueConfig{
		Store: store,
		Bus:   bus,
		Clock: clk,
		OnAck: func(_ context.Context, cmd ports.Command, ack commands.CommandAck) {
			ackMu.Lock()
			defer ackMu.Unlock()
			ackCounts[cmd.CSeq]++
			ackOrder = append(ackOrder, cmd.CSeq)
		},
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}

	// Queue three commands while the bot is offline.
	c1, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{"step":1}`))
	if err != nil {
		t.Fatalf("Enqueue 1: %v", err)
	}
	c2, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{"step":2}`))
	if err != nil {
		t.Fatalf("Enqueue 2: %v", err)
	}
	c3, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{"step":3}`))
	if err != nil {
		t.Fatalf("Enqueue 3: %v", err)
	}

	if c1.CSeq != 1 || c2.CSeq != 2 || c3.CSeq != 3 {
		t.Fatalf("expected cseq 1,2,3; got %d,%d,%d", c1.CSeq, c2.CSeq, c3.CSeq)
	}
	unacked, err := queue.ListUnacked(ctx, testDevice1, 10)
	if err != nil || len(unacked) != 3 {
		t.Fatalf("expected 3 pending commands while offline, got %d (err=%v)", len(unacked), err)
	}

	// Prepare bot registry, inbox, and result event bus subscription.
	reg := commands.NewRegistry()
	var (
		applyMu      sync.Mutex
		appliedOrder []int64
		appliedSteps []int
	)
	if err := reg.Register("bot.update", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var p struct {
			Step int `json:"step"`
		}
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return ports.CommandResult{Rejected: true, Reason: "bad payload"}, nil
		}
		applyMu.Lock()
		appliedOrder = append(appliedOrder, cmd.CSeq)
		appliedSteps = append(appliedSteps, p.Step)
		applyMu.Unlock()
		return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	resultSub, err := bus.Subscribe(context.Background(), commands.BusTopicCommandResult)
	if err != nil {
		t.Fatalf("bus Subscribe: %v", err)
	}
	t.Cleanup(func() { _ = resultSub.Unsubscribe() })

	inboxStore := commands.NewMemoryInboxStore()
	inbox, err := commands.NewInbox(commands.InboxConfig{
		Registry: reg,
		Store:    inboxStore,
		Recorder: commands.NewMultiResultRecorder(inboxStore, commands.NewBusResultRecorder(bus)),
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewInbox: %v", err)
	}

	// Bot reconnects and drains the three offline commands.
	stop := connectPipe(t, queue, inbox, testAccountA, testDevice1)

	waitForCondition(t, 3*time.Second, "all 3 commands acked on cloud", func() bool {
		ackMu.Lock()
		defer ackMu.Unlock()
		return len(ackOrder) == 3
	})

	applyMu.Lock()
	gotApplyOrder := append([]int64(nil), appliedOrder...)
	gotSteps := append([]int(nil), appliedSteps...)
	applyMu.Unlock()

	if len(gotApplyOrder) != 3 || gotApplyOrder[0] != 1 || gotApplyOrder[1] != 2 || gotApplyOrder[2] != 3 {
		t.Fatalf("expected apply cseq order [1 2 3], got %v", gotApplyOrder)
	}
	if gotSteps[0] != 1 || gotSteps[1] != 2 || gotSteps[2] != 3 {
		t.Fatalf("expected applied step order [1 2 3], got %v", gotSteps)
	}

	ackMu.Lock()
	for _, seq := range []int64{1, 2, 3} {
		if ackCounts[seq] != 1 {
			t.Errorf("expected cseq %d to be acked exactly once, got %d", seq, ackCounts[seq])
		}
	}
	ackMu.Unlock()

	// Verify cloud store shows all 3 applied and zero unacked.
	for _, seq := range []int64{1, 2, 3} {
		got, err := queue.Get(ctx, testDevice1, seq)
		if err != nil {
			t.Fatalf("queue.Get(%d): %v", seq, err)
		}
		if got.Status != ports.CommandStatusApplied {
			t.Fatalf("cseq %d expected applied, got %s", seq, got.Status)
		}
	}
	unacked, err = queue.ListUnacked(ctx, testDevice1, 10)
	if err != nil || len(unacked) != 0 {
		t.Fatalf("expected 0 unacked after drain, got %d (err=%v)", len(unacked), err)
	}

	// Verify all 3 result events were recorded locally and published on the bus.
	events := inboxStore.ResultEvents()
	if len(events) != 3 {
		t.Fatalf("expected 3 recorded result events, got %d", len(events))
	}
	for i, ev := range events {
		if ev.CSeq != int64(i+1) || ev.Status != ports.CommandStatusApplied {
			t.Fatalf("result event[%d] mismatch: %+v", i, ev)
		}
		select {
		case msg := <-resultSub.Messages():
			var busEv commands.CommandResultEvent
			if err := json.Unmarshal(msg.Payload, &busEv); err != nil {
				t.Fatalf("unmarshal bus result event: %v", err)
			}
			if busEv.CSeq != int64(i+1) || busEv.Status != ports.CommandStatusApplied {
				t.Fatalf("bus result event[%d] mismatch: %+v", i, busEv)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for bus result event %d", i+1)
		}
	}

	// Live enqueue while connected drains immediately.
	c4, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{"step":4}`))
	if err != nil {
		t.Fatalf("Enqueue 4: %v", err)
	}
	if c4.CSeq != 4 {
		t.Fatalf("expected cseq 4, got %d", c4.CSeq)
	}
	waitForCondition(t, 3*time.Second, "live cseq 4 acked", func() bool {
		ackMu.Lock()
		defer ackMu.Unlock()
		return ackCounts[4] == 1
	})

	stop()

	// Reconnect a second time: no already-acked commands are re-delivered or re-applied.
	stop2 := connectPipe(t, queue, inbox, testAccountA, testDevice1)
	time.Sleep(100 * time.Millisecond)
	stop2()

	applyMu.Lock()
	if len(appliedOrder) != 4 {
		t.Fatalf("expected no re-application after reconnect; got %v", appliedOrder)
	}
	applyMu.Unlock()
	ackMu.Lock()
	if len(ackOrder) != 4 {
		t.Fatalf("expected no duplicate acks after reconnect; got %v", ackOrder)
	}
	ackMu.Unlock()
}

// TestAC2_DeletedRoutineRejectedAndNeverRetried verifies AC-2:
// Given a command for a deleted routine, when applied, then it is acked
// rejected with a reason and never retried.
func TestAC2_DeletedRoutineRejectedAndNeverRetried(t *testing.T) {
	t.Parallel()

	clk := fakes.NewFakeClock(time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC))
	ctx := ports.WithAccount(context.Background(), testAccountA)

	var (
		ackMu     sync.Mutex
		ackCounts = make(map[int64]int)
	)
	queue, err := commands.NewQueue(commands.QueueConfig{
		Store: commands.NewMemoryStore(clk),
		Clock: clk,
		OnAck: func(_ context.Context, cmd ports.Command, _ commands.CommandAck) {
			ackMu.Lock()
			defer ackMu.Unlock()
			ackCounts[cmd.CSeq]++
		},
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}

	// Local bot state has rt_live, while rt_deleted has been deleted.
	routines := map[string]bool{"rt_live": true}
	var deletedCalls atomic.Int32

	reg := commands.NewRegistry()
	if err := reg.Register("routine.update", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var p struct {
			RoutineID string `json:"routine_id"`
		}
		if err := json.Unmarshal(cmd.Payload, &p); err != nil {
			return ports.CommandResult{Rejected: true, Reason: "malformed payload"}, nil
		}
		if !routines[p.RoutineID] {
			deletedCalls.Add(1)
			return ports.CommandResult{
				Rejected: true,
				Reason:   "routine deleted: " + p.RoutineID,
			}, nil
		}
		return ports.CommandResult{Data: json.RawMessage(`{"updated":true}`)}, nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	inboxStore := commands.NewMemoryInboxStore()
	inbox, err := commands.NewInbox(commands.InboxConfig{
		Registry: reg,
		Store:    inboxStore,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewInbox: %v", err)
	}

	// Enqueue: cseq 1 (live), cseq 2 (deleted routine), cseq 3 (live), cseq 4 (unknown type).
	if _, err := queue.Enqueue(ctx, testDevice1, "routine.update", json.RawMessage(`{"routine_id":"rt_live"}`)); err != nil {
		t.Fatalf("Enqueue 1: %v", err)
	}
	if _, err := queue.Enqueue(ctx, testDevice1, "routine.update", json.RawMessage(`{"routine_id":"rt_deleted"}`)); err != nil {
		t.Fatalf("Enqueue 2: %v", err)
	}
	if _, err := queue.Enqueue(ctx, testDevice1, "routine.update", json.RawMessage(`{"routine_id":"rt_live"}`)); err != nil {
		t.Fatalf("Enqueue 3: %v", err)
	}
	if _, err := queue.Enqueue(ctx, testDevice1, "routine.nonexistent_op", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("Enqueue 4: %v", err)
	}

	stop1 := connectPipe(t, queue, inbox, testAccountA, testDevice1)
	waitForCondition(t, 3*time.Second, "all 4 commands terminal on cloud", func() bool {
		ackMu.Lock()
		defer ackMu.Unlock()
		return len(ackCounts) == 4
	})
	stop1()

	// Verify cseq 2 is rejected with reason and preserved in commands.result.
	got2, err := queue.Get(ctx, testDevice1, 2)
	if err != nil {
		t.Fatalf("queue.Get(2): %v", err)
	}
	if got2.Status != ports.CommandStatusRejected {
		t.Fatalf("cseq 2 expected rejected, got %s", got2.Status)
	}
	var res2 commands.CommandResultPayload
	if err := json.Unmarshal(got2.Result, &res2); err != nil {
		t.Fatalf("unmarshal cseq 2 result: %v", err)
	}
	if res2.Status != ports.CommandStatusRejected || res2.Reason != "routine deleted: rt_deleted" {
		t.Fatalf("unexpected cseq 2 result payload: %+v", res2)
	}

	// Verify cseq 3 still applied (rejection at cseq 2 did not block later commands)
	// and cseq 4 (unregistered command type) was also permanently rejected.
	got3, err := queue.Get(ctx, testDevice1, 3)
	if err != nil || got3.Status != ports.CommandStatusApplied {
		t.Fatalf("cseq 3 expected applied, got %+v (err=%v)", got3, err)
	}
	got4, err := queue.Get(ctx, testDevice1, 4)
	if err != nil || got4.Status != ports.CommandStatusRejected {
		t.Fatalf("cseq 4 expected rejected, got %+v (err=%v)", got4, err)
	}

	// Verify zero unacked commands remain on the cloud.
	unacked, err := queue.ListUnacked(ctx, testDevice1, 10)
	if err != nil || len(unacked) != 0 {
		t.Fatalf("expected 0 unacked commands, got %d (err=%v)", len(unacked), err)
	}

	// Reconnect a second time: rejected command must NEVER be retried.
	stop2 := connectPipe(t, queue, inbox, testAccountA, testDevice1)
	time.Sleep(100 * time.Millisecond)
	stop2()

	if calls := deletedCalls.Load(); calls != 1 {
		t.Fatalf("expected deleted-routine applier to run exactly once and never retry; ran %d times", calls)
	}

	// Rejected is strictly final: attempting to transition rejected -> applied fails with ErrCommandFinal / ErrConflict.
	_, err = queue.HandleAck(ctx, testAccountA, testDevice1, commands.CommandAck{
		DeviceID: testDevice1,
		CSeq:     2,
		Status:   ports.CommandStatusApplied,
	})
	if !errors.Is(err, commands.ErrCommandFinal) || !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("expected ErrCommandFinal/ErrConflict when overriding rejected command, got %v", err)
	}

	// Duplicate rejected ack with same status is idempotent and does not fire OnAck again.
	dupCmd, err := queue.HandleAck(ctx, testAccountA, testDevice1, commands.CommandAck{
		DeviceID: testDevice1,
		CSeq:     2,
		Status:   ports.CommandStatusRejected,
		Reason:   "routine deleted: rt_deleted",
	})
	if err != nil || dupCmd.Status != ports.CommandStatusRejected {
		t.Fatalf("expected idempotent duplicate rejected ack, got cmd=%+v err=%v", dupCmd, err)
	}
	ackMu.Lock()
	if ackCounts[2] != 1 {
		t.Fatalf("expected OnAck count for cseq 2 to remain 1 after duplicate ack, got %d", ackCounts[2])
	}
	ackMu.Unlock()

	// Rejected ack without a reason is refused.
	if _, err := queue.Enqueue(ctx, testDevice1, "routine.update", json.RawMessage(`{"routine_id":"rt_deleted"}`)); err != nil {
		t.Fatalf("Enqueue 5: %v", err)
	}
	_, err = queue.HandleAck(ctx, testAccountA, testDevice1, commands.CommandAck{
		DeviceID: testDevice1,
		CSeq:     5,
		Status:   ports.CommandStatusRejected,
		Reason:   "   ",
	})
	if !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for rejected ack without reason, got %v", err)
	}

	// Result event on bot recorded the rejection reason.
	events := inboxStore.ResultEvents()
	if len(events) != 4 || events[1].CSeq != 2 || events[1].Status != ports.CommandStatusRejected || events[1].Reason != "routine deleted: rt_deleted" {
		t.Fatalf("expected bot result event for rejected cseq 2, got %+v", events)
	}
}

// TestAC3_RestartMidApplyConformanceAndWiring verifies AC-3 and Deliverable 4:
// restart mid-apply recovery with persistent SQLite stores, pkg/ports
// conformance suites, real DB-DEVICES CommandRepo integration, yamux stream
// delivery, cross-replica bus wakeups, WireCloud/WireBot wiring, and secret-free
// structured logging.
func TestAC3_RestartMidApplyConformanceAndWiring(t *testing.T) {
	t.Parallel()

	t.Run("RestartMidApply_CrashDuringApply", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		clk := fakes.NewFakeClock(time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC))

		// Cloud queue backed by real DB-DEVICES SQLite store.
		devStore, _ := openTestDevicesStore(t)
		seedDevice(t, devStore, testAccountA, testDevice1)
		queue, err := commands.NewQueue(commands.QueueConfig{
			Store: commands.NewDeviceCommandStore(devStore.Commands),
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}

		for i := 1; i <= 3; i++ {
			payload, _ := json.Marshal(map[string]int{"op": i})
			if _, err := queue.Enqueue(ctx, testDevice1, "config.patch", payload); err != nil {
				t.Fatalf("Enqueue %d: %v", i, err)
			}
		}

		// Persistent on-disk SQLite DB for the bot inbox.
		inboxDBPath := filepath.Join(t.TempDir(), "bot_inbox.db")
		openInboxDB := func() *sql.DB {
			db, err := devices.OpenSQLiteDB(context.Background(), inboxDBPath)
			if err != nil {
				t.Fatalf("OpenSQLiteDB(%s): %v", inboxDBPath, err)
			}
			return db
		}

		// Instance 1: applies cseq 1, then crashes mid-apply on cseq 2 (cancels
		// context & returns transient error while command_inbox has cseq 2 in
		// delivered non-terminal state).
		db1 := openInboxDB()
		sqlStore1, err := commands.NewSQLiteInboxStore(context.Background(), db1)
		if err != nil {
			t.Fatalf("NewSQLiteInboxStore 1: %v", err)
		}

		var (
			mu          sync.Mutex
			invocations = make(map[int64]int)
			crashed     = make(chan struct{}, 1)
		)
		reg1 := commands.NewRegistry()
		if err := reg1.Register("config.patch", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
			mu.Lock()
			invocations[cmd.CSeq]++
			mu.Unlock()
			if cmd.CSeq == 2 {
				select {
				case crashed <- struct{}{}:
				default:
				}
				return ports.CommandResult{}, errors.New("simulated mid-apply crash")
			}
			return ports.CommandResult{Data: json.RawMessage(`{"applied":true}`)}, nil
		}); err != nil {
			t.Fatalf("Register 1: %v", err)
		}

		inbox1, err := commands.NewInbox(commands.InboxConfig{
			Registry:            reg1,
			Store:               sqlStore1,
			Clock:               clk,
			RetryBackoffMin:     5 * time.Millisecond,
			RetryBackoffMax:     10 * time.Millisecond,
			MaxTransientRetries: 1,
		})
		if err != nil {
			t.Fatalf("NewInbox 1: %v", err)
		}

		stop1 := connectPipe(t, queue, inbox1, testAccountA, testDevice1)
		select {
		case <-crashed:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for simulated crash on cseq 2")
		}
		// Give cseq 1 ack a moment to land, then kill instance 1 and close its SQLite handle.
		waitForCondition(t, 2*time.Second, "cseq 1 acked before crash", func() bool {
			got, gErr := queue.Get(ctx, testDevice1, 1)
			return gErr == nil && got.Status == ports.CommandStatusApplied
		})
		stop1()
		if err := db1.Close(); err != nil {
			t.Fatalf("close db1: %v", err)
		}

		// Verify cseq 2 is still unacked on cloud.
		unacked, err := queue.ListUnacked(ctx, testDevice1, 10)
		if err != nil || len(unacked) != 2 || unacked[0].CSeq != 2 || unacked[1].CSeq != 3 {
			t.Fatalf("expected unacked [2, 3] after crash, got %+v (err=%v)", unacked, err)
		}

		// Instance 2 (restarted hugod process opening the SAME SQLite file):
		db2 := openInboxDB()
		t.Cleanup(func() { _ = db2.Close() })
		sqlStore2, err := commands.NewSQLiteInboxStore(context.Background(), db2)
		if err != nil {
			t.Fatalf("NewSQLiteInboxStore 2: %v", err)
		}

		reg2 := commands.NewRegistry()
		var appliedAfterRestart []int64
		if err := reg2.Register("config.patch", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
			mu.Lock()
			invocations[cmd.CSeq]++
			appliedAfterRestart = append(appliedAfterRestart, cmd.CSeq)
			mu.Unlock()
			return ports.CommandResult{Data: json.RawMessage(`{"applied":true}`)}, nil
		}); err != nil {
			t.Fatalf("Register 2: %v", err)
		}

		inbox2, err := commands.NewInbox(commands.InboxConfig{
			Registry: reg2,
			Store:    sqlStore2,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewInbox 2: %v", err)
		}

		stop2 := connectPipe(t, queue, inbox2, testAccountA, testDevice1)
		waitForCondition(t, 3*time.Second, "all 3 commands applied after restart", func() bool {
			rem, lErr := queue.ListUnacked(ctx, testDevice1, 10)
			return lErr == nil && len(rem) == 0
		})
		stop2()

		mu.Lock()
		gotCSeq1Count := invocations[1]
		gotRestartOrder := append([]int64(nil), appliedAfterRestart...)
		mu.Unlock()

		if gotCSeq1Count != 1 {
			t.Fatalf("cseq 1 must never be re-applied after restart; ran %d times", gotCSeq1Count)
		}
		if len(gotRestartOrder) != 2 || gotRestartOrder[0] != 2 || gotRestartOrder[1] != 3 {
			t.Fatalf("expected restart to resume with [2 3], got %v", gotRestartOrder)
		}

		// Verify SQLite result events contain exactly [1, 2, 3] without duplicates.
		evs, err := sqlStore2.ListResultEvents(context.Background(), testAccountA, testDevice1)
		if err != nil {
			t.Fatalf("ListResultEvents: %v", err)
		}
		if len(evs) != 3 || evs[0].CSeq != 1 || evs[1].CSeq != 2 || evs[2].CSeq != 3 {
			t.Fatalf("expected 3 deduplicated SQLite result events [1,2,3], got %+v", evs)
		}
	})

	t.Run("RestartMidApply_CrashAfterCommitBeforeAck", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		clk := fakes.NewFakeClock(time.Date(2026, 6, 1, 15, 0, 0, 0, time.UTC))

		queue, err := commands.NewQueue(commands.QueueConfig{
			Store: commands.NewMemoryStore(clk),
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}
		c1, _ := queue.Enqueue(ctx, testDevice1, "bot.restart", json.RawMessage(`{"n":1}`))
		c2, _ := queue.Enqueue(ctx, testDevice1, "bot.restart", json.RawMessage(`{"n":2}`))

		inboxDBPath := filepath.Join(t.TempDir(), "bot_crash_before_ack.db")
		db1, err := devices.OpenSQLiteDB(context.Background(), inboxDBPath)
		if err != nil {
			t.Fatalf("OpenSQLiteDB: %v", err)
		}
		sqlStore1, err := commands.NewSQLiteInboxStore(context.Background(), db1)
		if err != nil {
			t.Fatalf("NewSQLiteInboxStore: %v", err)
		}

		var cseq1Runs atomic.Int32
		reg := commands.NewRegistry()
		if err := reg.Register("bot.restart", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
			if cmd.CSeq == 1 {
				cseq1Runs.Add(1)
			}
			return ports.CommandResult{Data: json.RawMessage(`{"done":true}`)}, nil
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}

		inbox1, err := commands.NewInbox(commands.InboxConfig{
			Registry: reg,
			Store:    sqlStore1,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewInbox 1: %v", err)
		}

		// Simulate applying cseq 1 locally and committing to SQLite, then crashing
		// before the ack ever reaches the cloud queue (cloud still has cseq 1 pending).
		if _, err := inbox1.Apply(ctx, c1); err != nil {
			t.Fatalf("inbox1.Apply(c1): %v", err)
		}
		_ = db1.Close()

		// Restart bot on the same SQLite DB and reconnect to cloud (which re-delivers c1 & c2).
		db2, err := devices.OpenSQLiteDB(context.Background(), inboxDBPath)
		if err != nil {
			t.Fatalf("OpenSQLiteDB 2: %v", err)
		}
		t.Cleanup(func() { _ = db2.Close() })
		sqlStore2, err := commands.NewSQLiteInboxStore(context.Background(), db2)
		if err != nil {
			t.Fatalf("NewSQLiteInboxStore 2: %v", err)
		}
		inbox2, err := commands.NewInbox(commands.InboxConfig{
			Registry: reg,
			Store:    sqlStore2,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewInbox 2: %v", err)
		}

		stop := connectPipe(t, queue, inbox2, testAccountA, testDevice1)
		waitForCondition(t, 3*time.Second, "c1 replayed ack and c2 applied", func() bool {
			g1, e1 := queue.Get(ctx, testDevice1, c1.CSeq)
			g2, e2 := queue.Get(ctx, testDevice1, c2.CSeq)
			return e1 == nil && e2 == nil && g1.Status == ports.CommandStatusApplied && g2.Status == ports.CommandStatusApplied
		})
		stop()

		if runs := cseq1Runs.Load(); runs != 1 {
			t.Fatalf("cseq 1 applier must not re-run when replaying ack after restart; ran %d times", runs)
		}
	})

	t.Run("RestartMidApply_CrashBeforeResultEventRecorded", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		inboxStore := commands.NewMemoryInboxStore()

		var (
			applierRuns  atomic.Int32
			recorderRuns atomic.Int32
			failOnce     atomic.Bool
		)
		failOnce.Store(true)

		reg := commands.NewRegistry()
		_ = reg.Register("policy.sync", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
			applierRuns.Add(1)
			return ports.CommandResult{Data: json.RawMessage(`{"v":1}`)}, nil
		})

		inbox, err := commands.NewInbox(commands.InboxConfig{
			Registry: reg,
			Store:    inboxStore,
			Recorder: commands.ResultRecorderFunc(func(ctx context.Context, ev commands.CommandResultEvent) error {
				recorderRuns.Add(1)
				if failOnce.Swap(false) {
					return errors.New("transient event log write failure")
				}
				return inboxStore.RecordCommandResult(ctx, ev)
			}),
		})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		cmd := ports.Command{
			AccountID: testAccountA,
			DeviceID:  testDevice1,
			CSeq:      1,
			Type:      "policy.sync",
			Payload:   json.RawMessage(`{}`),
		}
		if _, err := inbox.Apply(ctx, cmd); err == nil {
			t.Fatal("expected transient error on first result event record failure")
		}
		// Retry: applier MUST NOT run a second time, and result event records cleanly.
		ack, err := inbox.Apply(ctx, cmd)
		if err != nil {
			t.Fatalf("retry inbox.Apply: %v", err)
		}
		if ack.Status != ports.CommandStatusApplied {
			t.Fatalf("expected applied ack on retry, got %+v", ack)
		}
		if applierRuns.Load() != 1 {
			t.Fatalf("expected applier to run exactly once, got %d", applierRuns.Load())
		}
		if recorderRuns.Load() != 2 {
			t.Fatalf("expected recorder to retry once (2 calls), got %d", recorderRuns.Load())
		}
		if len(inboxStore.ResultEvents()) != 1 {
			t.Fatalf("expected 1 recorded result event, got %d", len(inboxStore.ResultEvents()))
		}
	})

	t.Run("PortsConformance", func(t *testing.T) {
		t.Parallel()
		conformance.RunCommandsSuite(t, func(t *testing.T) ports.Commands {
			t.Helper()
			q, err := commands.NewQueue(commands.QueueConfig{
				Store: commands.NewMemoryStore(nil),
			})
			if err != nil {
				t.Fatalf("NewQueue: %v", err)
			}
			return q
		})
		conformance.RunAppliersSuite(t, func(t *testing.T) ports.Appliers {
			t.Helper()
			return commands.NewRegistry()
		})
	})

	t.Run("YamuxMultiplexedStream", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		queue, err := commands.NewQueue(commands.QueueConfig{
			Store: commands.NewMemoryStore(nil),
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}
		reg := commands.NewRegistry()
		_ = reg.Register("mcp.reload", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
			return ports.CommandResult{Data: json.RawMessage(`{"reloaded":true}`)}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		for i := 0; i < 3; i++ {
			if _, err := queue.Enqueue(ctx, testDevice1, "mcp.reload", json.RawMessage(`{}`)); err != nil {
				t.Fatalf("Enqueue %d: %v", i, err)
			}
		}

		// Match DESIGN §6 polarity: bot is yamux.Server opening the sync stream,
		// cloud hub is yamux.Client accepting the sync stream.
		cloudRaw, botRaw := net.Pipe()
		ymxCfg := yamux.DefaultConfig()
		ymxCfg.LogOutput = io.Discard

		hubMux, err := yamux.Client(cloudRaw, ymxCfg)
		if err != nil {
			t.Fatalf("yamux.Client: %v", err)
		}
		botMux, err := yamux.Server(botRaw, ymxCfg)
		if err != nil {
			t.Fatalf("yamux.Server: %v", err)
		}
		t.Cleanup(func() {
			_ = botMux.Close()
			_ = hubMux.Close()
		})

		streamCtx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			s, aErr := hubMux.AcceptStream()
			if aErr != nil {
				return
			}
			defer func() { _ = s.Close() }()
			_ = queue.ServeStream(streamCtx, testAccountA, testDevice1, s)
		}()
		go func() {
			defer wg.Done()
			s, oErr := botMux.OpenStream()
			if oErr != nil {
				return
			}
			defer func() { _ = s.Close() }()
			_ = inbox.RunStream(streamCtx, testAccountA, testDevice1, s)
		}()

		waitForCondition(t, 3*time.Second, "yamux stream drained all 3 commands", func() bool {
			rem, lErr := queue.ListUnacked(ctx, testDevice1, 10)
			return lErr == nil && len(rem) == 0
		})
		cancel()
		_ = botMux.Close()
		_ = hubMux.Close()
		wg.Wait()
	})

	t.Run("CrossReplicaBusWakeup", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		sharedStore := commands.NewMemoryStore(nil)
		sharedBus := fakes.NewMemoryBus(nil)

		apiQueue, err := commands.NewQueue(commands.QueueConfig{
			Store: sharedStore,
			Bus:   sharedBus,
		})
		if err != nil {
			t.Fatalf("NewQueue api: %v", err)
		}
		hubQueue, err := commands.NewQueue(commands.QueueConfig{
			Store: sharedStore,
			Bus:   sharedBus,
		})
		if err != nil {
			t.Fatalf("NewQueue hub: %v", err)
		}

		runCtx, runCancel := context.WithCancel(context.Background())
		runDone := make(chan struct{})
		go func() {
			defer close(runDone)
			_ = hubQueue.Run(runCtx)
		}()
		t.Cleanup(func() {
			runCancel()
			<-runDone
		})
		// Give hubQueue.Run a moment to subscribe on the in-memory bus.
		time.Sleep(25 * time.Millisecond)

		reg := commands.NewRegistry()
		_ = reg.Register("run.cancel", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
			return ports.CommandResult{}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		stop := connectPipe(t, hubQueue, inbox, testAccountA, testDevice1)
		waitForCondition(t, 2*time.Second, "hub stream registered", func() bool {
			return hubQueue.HasActiveStream(testAccountA, testDevice1)
		})

		// Enqueue on the separate API replica; Hub replica receives wakeup via bus.
		if _, err := apiQueue.Enqueue(ctx, testDevice1, "run.cancel", json.RawMessage(`{"run_id":"run_1"}`)); err != nil {
			t.Fatalf("apiQueue.Enqueue: %v", err)
		}
		waitForCondition(t, 3*time.Second, "cross-replica command acked", func() bool {
			got, gErr := apiQueue.Get(ctx, testDevice1, 1)
			return gErr == nil && got.Status == ports.CommandStatusApplied
		})
		stop()
	})

	t.Run("WireCloudAndWireBot", func(t *testing.T) {
		t.Parallel()
		noExportOpts := cloudapp.WithTelemetryOptions(
			telemetry.WithEndpoint("http://127.0.0.1:1"),
			telemetry.WithExportTimeout(50*time.Millisecond),
			telemetry.WithMetricInterval(time.Hour),
			telemetry.WithLogWriter(io.Discard),
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithSetGlobal(false),
			telemetry.WithDisableRetry(),
		)

		// Cloud API role wiring.
		apiApp, err := cloudapp.New(
			context.Background(),
			cloudapp.Config{
				Role:        cloudapp.RoleAPI,
				ServiceName: "hugo-cloud-api-test",
				ListenAddr:  "127.0.0.1:0",
			},
			noExportOpts,
			cloudapp.WithRegistrations(
				func(a *cloudapp.App) {
					a.Bus = fakes.NewMemoryBus(nil)
					a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
				},
				commands.WireCloud,
			),
		)
		if err != nil {
			t.Fatalf("cloudapp.New(api): %v", err)
		}
		t.Cleanup(func() { _ = apiApp.Close(context.Background()) })
		if commands.QueueFromApp(apiApp) == nil || apiApp.Commands == nil {
			t.Fatal("expected apiApp command queue wiring")
		}

		// Cloud Hub role wiring (with tunnelhub.WireApp first, matching cmd/hugo-cloud/wire.go).
		hubApp, err := cloudapp.New(
			context.Background(),
			cloudapp.Config{
				Role:        cloudapp.RoleHub,
				ServiceName: "hugo-cloud-hub-test",
				ListenAddr:  "127.0.0.1:0",
			},
			noExportOpts,
			cloudapp.WithRegistrations(
				func(a *cloudapp.App) {
					a.Bus = fakes.NewMemoryBus(nil)
					a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
				},
				tunnelhub.WireApp,
				commands.WireCloud,
			),
		)
		if err != nil {
			t.Fatalf("cloudapp.New(hub): %v", err)
		}
		t.Cleanup(func() { _ = hubApp.Close(context.Background()) })

		if commands.QueueFromApp(hubApp) == nil {
			t.Fatal("expected QueueFromApp(hubApp) to be non-nil")
		}
		if hubApp.Commands == nil {
			t.Fatal("expected hubApp.Commands to be wired")
		}

		// Bot wiring (with tunnelclient.Wire first, matching cmd/hugod/wire.go).
		bApp, err := botapp.New(context.Background(), botapp.Config{
			DataDir:          t.TempDir(),
			ListenAddr:       "127.0.0.1:0",
			DisableTelemetry: true,
			Bus:              fakes.NewMemoryBus(nil),
			Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
			Registrars:       []func(*botapp.App) error{tunnelclient.Wire, commands.WireBot},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		if commands.InboxFromApp(bApp) == nil || commands.RegistryFromApp(bApp) == nil {
			t.Fatal("expected InboxFromApp and RegistryFromApp to be wired")
		}
		if bApp.Appliers == nil {
			t.Fatal("expected bApp.Appliers to be wired")
		}
		if err := bApp.Close(context.Background()); err != nil {
			t.Fatalf("bApp.Close: %v", err)
		}
		if commands.InboxFromApp(bApp) != nil {
			t.Fatal("expected InboxFromApp to be cleaned up on Close")
		}
	})

	t.Run("StructuredLogsHaveNoSecrets", func(t *testing.T) {
		t.Parallel()
		const secretSentinel = "sk-live-super-secret-token-99999"
		var logBuf bytes.Buffer
		var logMu sync.Mutex
		logger := slog.New(slog.NewJSONHandler(&lockedWriter{mu: &logMu, w: &logBuf}, nil))

		ctx := ports.WithAccount(context.Background(), testAccountA)
		queue, err := commands.NewQueue(commands.QueueConfig{
			Store:  commands.NewMemoryStore(nil),
			Logger: logger,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}
		reg := commands.NewRegistry()
		_ = reg.Register("secret.rotate", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
			return ports.CommandResult{Data: json.RawMessage(`{"rotated":true}`)}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{
			Registry: reg,
			Logger:   logger,
		})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		if _, err := queue.Enqueue(ctx, testDevice1, "secret.rotate", json.RawMessage(`{"api_key":"`+secretSentinel+`"}`)); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		stop := connectPipe(t, queue, inbox, testAccountA, testDevice1)
		waitForCondition(t, 3*time.Second, "secret command applied", func() bool {
			got, gErr := queue.Get(ctx, testDevice1, 1)
			return gErr == nil && got.Status == ports.CommandStatusApplied
		})
		stop()

		logMu.Lock()
		logged := logBuf.String()
		logMu.Unlock()

		if strings.Contains(logged, secretSentinel) {
			t.Fatalf("structured logs leaked secret payload: %s", logged)
		}
		if !strings.Contains(logged, `"msg":"`+commands.LogEvent+`"`) {
			t.Fatalf("expected structured log event %q, got: %s", commands.LogEvent, logged)
		}
		for _, field := range []string{`"account_id"`, `"bot_id"`, `"run_id"`, `"outcome"`} {
			if !strings.Contains(logged, field) {
				t.Fatalf("expected structured log field %s in: %s", field, logged)
			}
		}
	})

	t.Run("OutOfOrderAndTenantIsolation", func(t *testing.T) {
		t.Parallel()
		ctxA := ports.WithAccount(context.Background(), testAccountA)
		ctxB := ports.WithAccount(context.Background(), testAccountB)

		queue, err := commands.NewQueue(commands.QueueConfig{
			Store: commands.NewMemoryStore(nil),
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}
		if _, err := queue.Enqueue(ctxA, testDevice1, "bot.update", json.RawMessage(`{}`)); err != nil {
			t.Fatalf("Enqueue A: %v", err)
		}

		// Tenant B cannot see or ack Tenant A's command.
		if _, err := queue.Get(ctxB, testDevice1, 1); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for cross-tenant Get, got %v", err)
		}
		if _, err := queue.HandleAck(ctxB, testAccountB, testDevice1, commands.CommandAck{
			DeviceID: testDevice1,
			CSeq:     1,
			Status:   ports.CommandStatusApplied,
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for cross-tenant HandleAck, got %v", err)
		}
		// Mismatched wire device_id is refused.
		if _, err := queue.HandleAck(ctxA, testAccountA, testDevice1, commands.CommandAck{
			DeviceID: testDevice2,
			CSeq:     1,
			Status:   ports.CommandStatusApplied,
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for mismatched ack device_id, got %v", err)
		}

		// Inbox refuses out-of-order cseq and cross-account mismatch.
		reg := commands.NewRegistry()
		_ = reg.Register("bot.update", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
			return ports.CommandResult{}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}
		if _, err := inbox.Apply(ctxA, ports.Command{
			AccountID: testAccountA,
			DeviceID:  testDevice1,
			CSeq:      2, // cseq 1 not applied yet
			Type:      "bot.update",
			Payload:   json.RawMessage(`{}`),
		}); !errors.Is(err, commands.ErrOutOfOrder) {
			t.Fatalf("expected ErrOutOfOrder for skipped cseq, got %v", err)
		}
		if _, err := inbox.Apply(ctxA, ports.Command{
			AccountID: testAccountB,
			DeviceID:  testDevice1,
			CSeq:      1,
			Type:      "bot.update",
			Payload:   json.RawMessage(`{}`),
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for mismatched context/command account_id, got %v", err)
		}
	})
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (lw *lockedWriter) Write(p []byte) (int, error) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	return lw.w.Write(p)
}
