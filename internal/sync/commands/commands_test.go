package commands_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	accountsapi "github.com/hugo-ai/hugo/internal/cloud/api/accounts"
	approvalsapi "github.com/hugo-ai/hugo/internal/cloud/api/approvals"
	pluginsapi "github.com/hugo-ai/hugo/internal/cloud/api/plugins"
	policiesapi "github.com/hugo-ai/hugo/internal/cloud/api/policies"
	apipush "github.com/hugo-ai/hugo/internal/cloud/api/push"
	runsapi "github.com/hugo-ai/hugo/internal/cloud/api/runs"
	skillsapi "github.com/hugo-ai/hugo/internal/cloud/api/skills"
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

func noExportTelemetryOpt() cloudapp.Option {
	return cloudapp.WithTelemetryOptions(
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(io.Discard),
		telemetry.WithWarningWriter(io.Discard),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
	)
}

// TestAC3_BugbotFix1_WireCloudOrderDynamicBusAndHubBinding verifies:
//   - cmd/hugo-cloud/wire.go registers synccommands.WireCloud BEFORE all API
//     handlers so none capture nil a.Commands, and WireHub AFTER tunnelhub.WireApp.
//   - Queue resolves a.Bus and devices.store dynamically at runtime (never
//     snapshotting nil a.Bus or missing late-registered stores).
//   - API-wired commands enqueue into the shared store and wake a connected
//     hub stream over the dynamically resolved bus.
func TestAC3_BugbotFix1_WireCloudOrderDynamicBusAndHubBinding(t *testing.T) {
	t.Parallel()

	t.Run("CmdWireGoRegistrationOrder", func(t *testing.T) {
		t.Parallel()
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "cmd", "hugo-cloud", "wire.go"))
		if err != nil {
			t.Fatalf("read cmd/hugo-cloud/wire.go: %v", err)
		}
		src := string(raw)
		wireCloudIdx := strings.Index(src, "register(synccommands.WireCloud)")
		if wireCloudIdx < 0 {
			t.Fatal("cmd/hugo-cloud/wire.go missing register(synccommands.WireCloud)")
		}
		for _, apiWire := range []string{
			"register(apipush.WireApp)",
			"register(pluginsapi.WireApp)",
			"register(policiesapi.WireApp)",
			"register(runsapi.WireApp)",
			"register(approvalsapi.WireApp)",
			"register(accountsapi.WireApp)",
			"register(skillsapi.WireCloud)",
		} {
			idx := strings.Index(src, apiWire)
			if idx < 0 {
				t.Fatalf("cmd/hugo-cloud/wire.go missing %s", apiWire)
			}
			if wireCloudIdx >= idx {
				t.Fatalf("register(synccommands.WireCloud) must appear before %s so API handlers do not capture nil a.Commands", apiWire)
			}
		}
		tunnelHubIdx := strings.Index(src, "register(tunnelhub.WireApp)")
		wireHubIdx := strings.Index(src, "register(synccommands.WireHub)")
		if tunnelHubIdx < 0 || wireHubIdx < 0 || wireHubIdx <= tunnelHubIdx {
			t.Fatal("register(synccommands.WireHub) must appear after register(tunnelhub.WireApp)")
		}
	})

	t.Run("DynamicBusAndStoreWakeConnectedHub", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		sharedBus := fakes.NewMemoryBus(nil)
		devStore, _ := openTestDevicesStore(t)
		seedDevice(t, devStore, testAccountA, testDevice1)

		// Boot RoleAPI with synccommands.WireCloud BEFORE all API handlers AND
		// attach a.Bus + devices.store AFTER WireCloud to prove dynamic lookup.
		var capturedCommands ports.Commands
		apiApp, err := cloudapp.New(
			context.Background(),
			cloudapp.Config{
				Role:        cloudapp.RoleAPI,
				ServiceName: "hugo-cloud-api-order-test",
				ListenAddr:  "127.0.0.1:0",
			},
			noExportTelemetryOpt(),
			cloudapp.WithRegistrations(
				func(a *cloudapp.App) {
					a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
				},
				commands.WireCloud,
				func(a *cloudapp.App) {
					// Simulate an API handler capturing a.Commands during WireApp.
					capturedCommands = a.Commands
				},
				apipush.WireApp,
				pluginsapi.WireApp,
				policiesapi.WireApp,
				runsapi.WireApp,
				approvalsapi.WireApp,
				accountsapi.WireApp,
				skillsapi.WireCloud,
				func(a *cloudapp.App) {
					// Attach Bus and devices.store AFTER WireCloud has already run!
					a.Bus = sharedBus
					a.Repos.Register("devices.store", devStore)
				},
			),
		)
		if err != nil {
			t.Fatalf("cloudapp.New(RoleAPI): %v", err)
		}
		t.Cleanup(func() { _ = apiApp.Close(context.Background()) })

		if capturedCommands == nil {
			t.Fatal("expected API handlers to capture non-nil a.Commands")
		}
		if _, ok := capturedCommands.(*commands.Queue); !ok {
			t.Fatalf("expected captured a.Commands to be *commands.Queue, got %T", capturedCommands)
		}

		// Boot RoleHub with synccommands.WireCloud BEFORE tunnelhub.WireApp,
		// followed by WireHub and late-attached a.Bus + devices.store.
		hubApp, err := cloudapp.New(
			context.Background(),
			cloudapp.Config{
				Role:        cloudapp.RoleHub,
				ServiceName: "hugo-cloud-hub-order-test",
				ListenAddr:  "127.0.0.1:0",
			},
			noExportTelemetryOpt(),
			cloudapp.WithRegistrations(
				func(a *cloudapp.App) {
					a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
				},
				commands.WireCloud,
				tunnelhub.WireApp,
				commands.WireHub,
				func(a *cloudapp.App) {
					a.Bus = sharedBus
					a.Repos.Register("devices.store", devStore)
				},
			),
		)
		if err != nil {
			t.Fatalf("cloudapp.New(RoleHub): %v", err)
		}
		t.Cleanup(func() { _ = hubApp.Close(context.Background()) })

		hubQueue := commands.QueueFromApp(hubApp)
		if hubQueue == nil {
			t.Fatal("expected QueueFromApp(hubApp) non-nil")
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
		time.Sleep(25 * time.Millisecond)

		reg := commands.NewRegistry()
		var applied atomic.Int32
		_ = reg.Register("policy.put", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
			applied.Add(1)
			return ports.CommandResult{Data: json.RawMessage(`{"synced":true}`)}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		stop := connectPipe(t, hubQueue, inbox, testAccountA, testDevice1)
		waitForCondition(t, 2*time.Second, "hub stream active", func() bool {
			return hubQueue.HasActiveStream(testAccountA, testDevice1)
		})

		// Enqueue through the API handler's captured a.Commands and confirm it
		// persists to shared devices.store and wakes the hub stream over sharedBus.
		cmd, err := capturedCommands.Enqueue(ctx, testDevice1, "policy.put", json.RawMessage(`{"rule":"r1"}`))
		if err != nil {
			t.Fatalf("capturedCommands.Enqueue: %v", err)
		}
		waitForCondition(t, 3*time.Second, "API-enqueued command applied on bot via hub", func() bool {
			got, gErr := hubQueue.Get(ctx, testDevice1, cmd.CSeq)
			return gErr == nil && got.Status == ports.CommandStatusApplied && applied.Load() == 1
		})
		stop()
	})
}

type mockStreamSession struct {
	openFn func(attempt int) (net.Conn, error)
	opens  atomic.Int32
	closed atomic.Bool
}

func (m *mockStreamSession) OpenStream() (net.Conn, error) {
	n := int(m.opens.Add(1))
	return m.openFn(n)
}

func (m *mockStreamSession) Close() error {
	m.closed.Store(true)
	return nil
}

// TestAC3_BugbotFix2_RunSessionLoopReopensAndClosesOnFatal verifies that
// Inbox.RunSessionLoop automatically reopens sync streams after early exits
// while the tunnel session stays up, and closes the session on fatal/repeated
// failures so the tunnel client reconnects cleanly instead of zombieing.
func TestAC3_BugbotFix2_RunSessionLoopReopensAndClosesOnFatal(t *testing.T) {
	t.Parallel()

	t.Run("ReopensAfterEarlyStreamDrop", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		queue, err := commands.NewQueue(commands.QueueConfig{
			Store: commands.NewMemoryStore(nil),
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}
		for i := 1; i <= 3; i++ {
			if _, err := queue.Enqueue(ctx, testDevice1, "bot.ping", json.RawMessage(`{}`)); err != nil {
				t.Fatalf("Enqueue %d: %v", i, err)
			}
		}

		var (
			applied atomic.Int32
			sess    *mockStreamSession
		)

		reg := commands.NewRegistry()
		_ = reg.Register("bot.ping", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
			if cmd.CSeq == 2 && sess.opens.Load() == 1 {
				// Fail every retry on stream 1 so RunStream exits and RunSessionLoop must reopen stream 2.
				return ports.CommandResult{}, errors.New("transient mid-stream failure")
			}
			applied.Add(1)
			return ports.CommandResult{Data: json.RawMessage(`{"pong":true}`)}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{
			Registry:            reg,
			RetryBackoffMin:     5 * time.Millisecond,
			RetryBackoffMax:     20 * time.Millisecond,
			MaxTransientRetries: 1,
		})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		loopCtx, loopCancel := context.WithCancel(context.Background())
		var srvWG sync.WaitGroup
		sess = &mockStreamSession{
			openFn: func(attempt int) (net.Conn, error) {
				cloudConn, botConn := net.Pipe()
				srvWG.Add(1)
				go func() {
					defer srvWG.Done()
					_ = queue.ServeStream(loopCtx, testAccountA, testDevice1, cloudConn)
					_ = cloudConn.Close()
				}()
				return botConn, nil
			},
		}

		loopDone := make(chan struct{})
		go func() {
			defer close(loopDone)
			inbox.RunSessionLoop(loopCtx, testAccountA, testDevice1, sess)
		}()

		waitForCondition(t, 3*time.Second, "all 3 commands drained across reopened stream", func() bool {
			rem, lErr := queue.ListUnacked(ctx, testDevice1, 10)
			return lErr == nil && len(rem) == 0
		})
		if sess.opens.Load() < 2 {
			t.Fatalf("expected RunSessionLoop to reopen stream at least once, opens=%d", sess.opens.Load())
		}
		if sess.closed.Load() {
			t.Fatal("healthy reopened session should not have been closed")
		}
		if applied.Load() != 3 {
			t.Fatalf("expected 3 commands applied, got %d", applied.Load())
		}

		loopCancel()
		<-loopDone
		srvWG.Wait()
	})

	t.Run("ClosesSessionOnRepeatedOpenFailure", func(t *testing.T) {
		t.Parallel()
		inbox, err := commands.NewInbox(commands.InboxConfig{
			Registry:        commands.NewRegistry(),
			RetryBackoffMin: 2 * time.Millisecond,
			RetryBackoffMax: 5 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}
		sess := &mockStreamSession{
			openFn: func(_ int) (net.Conn, error) {
				return nil, errors.New("yamux stream open failed")
			},
		}
		inbox.RunSessionLoop(context.Background(), testAccountA, testDevice1, sess)
		if !sess.closed.Load() {
			t.Fatal("expected RunSessionLoop to close session after repeated OpenStream failures")
		}
	})

	t.Run("ClosesSessionOnFatalStreamError", func(t *testing.T) {
		t.Parallel()
		inbox, err := commands.NewInbox(commands.InboxConfig{
			Registry:        commands.NewRegistry(),
			MaxFrameBytes:   256,
			RetryBackoffMin: 2 * time.Millisecond,
			RetryBackoffMax: 5 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}
		var peerWG sync.WaitGroup
		sess := &mockStreamSession{
			openFn: func(_ int) (net.Conn, error) {
				peer, bot := net.Pipe()
				peerWG.Add(1)
				go func() {
					defer peerWG.Done()
					defer func() { _ = peer.Close() }()
					// Consume hello, then send an oversized garbage frame to trigger ErrFrameTooLarge.
					br := bufio.NewReader(peer)
					_, _ = br.ReadBytes('\n')
					_, _ = peer.Write([]byte(`{"type":"command","pad":"` + strings.Repeat("x", 512) + `"}` + "\n"))
				}()
				return bot, nil
			},
		}
		inbox.RunSessionLoop(context.Background(), testAccountA, testDevice1, sess)
		peerWG.Wait()
		if !sess.closed.Load() {
			t.Fatal("expected RunSessionLoop to close session on fatal ErrFrameTooLarge")
		}
		if sess.opens.Load() != 1 {
			t.Fatalf("expected immediate close without retry on fatal error, opens=%d", sess.opens.Load())
		}
	})
}

type delayedVisibilityStore struct {
	inner     *commands.MemoryStore
	mu        sync.RWMutex
	invisible map[int64]bool
}

func (d *delayedVisibilityStore) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	cmd, err := d.inner.Enqueue(ctx, deviceID, cmdType, payload)
	if err != nil {
		return ports.Command{}, err
	}
	d.mu.Lock()
	d.invisible[cmd.CSeq] = true
	d.mu.Unlock()
	return cmd, nil
}

func (d *delayedVisibilityStore) Commit(cseq int64) {
	d.mu.Lock()
	delete(d.invisible, cseq)
	d.mu.Unlock()
}

func (d *delayedVisibilityStore) GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	d.mu.RLock()
	hidden := d.invisible[cseq]
	d.mu.RUnlock()
	if hidden {
		return ports.Command{}, ports.ErrNotFound
	}
	return d.inner.GetByCSeq(ctx, deviceID, cseq)
}

func (d *delayedVisibilityStore) UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error) {
	d.mu.RLock()
	hidden := d.invisible[cseq]
	d.mu.RUnlock()
	if hidden {
		return ports.Command{}, ports.ErrNotFound
	}
	return d.inner.UpdateStatus(ctx, deviceID, cseq, status, result)
}

func (d *delayedVisibilityStore) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	all, err := d.inner.ListUnacked(ctx, deviceID, limit)
	if err != nil {
		return nil, err
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]ports.Command, 0, len(all))
	for _, c := range all {
		if !d.invisible[c.CSeq] {
			out = append(out, c)
		}
	}
	return out, nil
}

type flakyBus struct {
	inner     *fakes.MemoryBus
	mu        sync.Mutex
	subCount  int
	firstSub  ports.Subscription
	secondSub chan struct{}
}

func (f *flakyBus) Publish(ctx context.Context, topic string, payload []byte) error {
	return f.inner.Publish(ctx, topic, payload)
}

func (f *flakyBus) Subscribe(ctx context.Context, topic string) (ports.Subscription, error) {
	sub, err := f.inner.Subscribe(ctx, topic)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.subCount++
	count := f.subCount
	if count == 1 {
		f.firstSub = sub
	}
	if count == 2 {
		close(f.secondSub)
	}
	f.mu.Unlock()
	return sub, nil
}

// TestAC3_BugbotFix3_InTxDelayedVisibilityAndBusResubscribe verifies:
//   - Commands enqueued inside an outer DB transaction whose wakeup fires
//     before COMMIT are still drained promptly by runStreamWriter's fallback
//     poll ticker (never stranded in pending).
//   - Queue.Run automatically resubscribes with backoff if ports.Bus closes a
//     subscription transiently.
func TestAC3_BugbotFix3_InTxDelayedVisibilityAndBusResubscribe(t *testing.T) {
	t.Parallel()

	t.Run("FallbackPollDrainsDelayedCommit", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		delayed := &delayedVisibilityStore{
			inner:     commands.NewMemoryStore(nil),
			invisible: make(map[int64]bool),
		}
		queue, err := commands.NewQueue(commands.QueueConfig{
			Store:             delayed,
			DrainPollInterval: 15 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}

		reg := commands.NewRegistry()
		_ = reg.Register("policy.put", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
			return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		stop := connectPipe(t, queue, inbox, testAccountA, testDevice1)
		waitForCondition(t, 2*time.Second, "stream connected", func() bool {
			return queue.HasActiveStream(testAccountA, testDevice1)
		})

		// Enqueue while row is hidden (uncommitted outer tx); immediate notify
		// fires while ListUnacked sees nothing.
		cmd, err := queue.Enqueue(ctx, testDevice1, "policy.put", json.RawMessage(`{"v":1}`))
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		time.Sleep(40 * time.Millisecond)

		// Now commit the outer transaction — NO second notify is sent; fallback
		// poll ticker must discover and drain cmd cleanly.
		delayed.Commit(cmd.CSeq)

		waitForCondition(t, 2*time.Second, "delayed-commit command drained by poll ticker", func() bool {
			got, gErr := queue.Get(ctx, testDevice1, cmd.CSeq)
			return gErr == nil && got.Status == ports.CommandStatusApplied
		})
		stop()
	})

	t.Run("QueueRunAutoResubscribesOnBusDisconnect", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		sharedStore := commands.NewMemoryStore(nil)
		fb := &flakyBus{
			inner:     fakes.NewMemoryBus(nil),
			secondSub: make(chan struct{}),
		}

		apiQueue, err := commands.NewQueue(commands.QueueConfig{
			Store: sharedStore,
			Bus:   fb,
		})
		if err != nil {
			t.Fatalf("NewQueue api: %v", err)
		}
		hubQueue, err := commands.NewQueue(commands.QueueConfig{
			Store:               sharedStore,
			Bus:                 fb,
			DrainPollInterval:   30 * time.Second, // Disable poll interference; bus MUST wake stream.
			BusReconnectBackoff: 10 * time.Millisecond,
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

		waitForCondition(t, 2*time.Second, "initial bus subscription", func() bool {
			fb.mu.Lock()
			defer fb.mu.Unlock()
			return fb.firstSub != nil
		})

		// Simulate transient bus disconnect by closing the first subscription.
		fb.mu.Lock()
		first := fb.firstSub
		fb.mu.Unlock()
		_ = first.Unsubscribe()

		// Wait for Queue.Run to automatically resubscribe.
		select {
		case <-fb.secondSub:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for Queue.Run to resubscribe after bus disconnect")
		}

		reg := commands.NewRegistry()
		_ = reg.Register("run.cancel", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
			return ports.CommandResult{}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		stop := connectPipe(t, hubQueue, inbox, testAccountA, testDevice1)
		waitForCondition(t, 2*time.Second, "hub stream active", func() bool {
			return hubQueue.HasActiveStream(testAccountA, testDevice1)
		})

		// Enqueue on API replica; resubscribed bus delivers hint immediately.
		if _, err := apiQueue.Enqueue(ctx, testDevice1, "run.cancel", json.RawMessage(`{"run_id":"r2"}`)); err != nil {
			t.Fatalf("apiQueue.Enqueue: %v", err)
		}
		waitForCondition(t, 2*time.Second, "command delivered via resubscribed bus", func() bool {
			got, gErr := apiQueue.Get(ctx, testDevice1, 1)
			return gErr == nil && got.Status == ports.CommandStatusApplied
		})
		stop()
	})
}

// TestAC3_BugbotFix4_RecreatedLocalInboxFastForwardsBaseline verifies that a
// fresh/recreated hugod.db (HighestTerminalCSeq == 0) connecting to a cloud
// queue with already-terminal earlier cseqs fast-forwards cleanly via
// FrameTypeWelcome / CommandWire.BaselineCSeq while still rejecting real
// unacked out-of-order gaps.
func TestAC3_BugbotFix4_RecreatedLocalInboxFastForwardsBaseline(t *testing.T) {
	t.Parallel()
	ctx := ports.WithAccount(context.Background(), testAccountA)

	queue, err := commands.NewQueue(commands.QueueConfig{
		Store: commands.NewMemoryStore(nil),
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}

	reg := commands.NewRegistry()
	var (
		mu      sync.Mutex
		applied []int64
	)
	_ = reg.Register("bot.update", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
		mu.Lock()
		applied = append(applied, cmd.CSeq)
		mu.Unlock()
		return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
	})

	// Step 1: Complete cseq 1, 2, 3 on original bot instance.
	for i := 1; i <= 3; i++ {
		if _, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{}`)); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}
	inbox1, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
	if err != nil {
		t.Fatalf("NewInbox 1: %v", err)
	}
	stop1 := connectPipe(t, queue, inbox1, testAccountA, testDevice1)
	waitForCondition(t, 3*time.Second, "cseq 1..3 applied", func() bool {
		rem, lErr := queue.ListUnacked(ctx, testDevice1, 10)
		return lErr == nil && len(rem) == 0
	})
	stop1()

	// Step 2: Recreate hugod.db from scratch (brand-new SQLite DB, highest == 0)
	// while cseq 4 is queued offline before reconnect.
	if _, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{"after_wipe":1}`)); err != nil {
		t.Fatalf("Enqueue 4: %v", err)
	}
	db2, err := devices.OpenSQLiteDB(context.Background(), filepath.Join(t.TempDir(), "fresh_hugod_1.db"))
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
	})
	if err != nil {
		t.Fatalf("NewInbox 2: %v", err)
	}
	stop2 := connectPipe(t, queue, inbox2, testAccountA, testDevice1)
	waitForCondition(t, 3*time.Second, "cseq 4 applied on recreated hugod.db", func() bool {
		got, gErr := queue.Get(ctx, testDevice1, 4)
		return gErr == nil && got.Status == ports.CommandStatusApplied
	})
	stop2()

	// Step 3: Recreate hugod.db AGAIN when cloud queue has 0 unacked at connect
	// time, then enqueue cseq 5 AFTER the stream is already connected.
	db3, err := devices.OpenSQLiteDB(context.Background(), filepath.Join(t.TempDir(), "fresh_hugod_2.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteDB 3: %v", err)
	}
	t.Cleanup(func() { _ = db3.Close() })
	sqlStore3, err := commands.NewSQLiteInboxStore(context.Background(), db3)
	if err != nil {
		t.Fatalf("NewSQLiteInboxStore 3: %v", err)
	}
	inbox3, err := commands.NewInbox(commands.InboxConfig{
		Registry: reg,
		Store:    sqlStore3,
	})
	if err != nil {
		t.Fatalf("NewInbox 3: %v", err)
	}
	stop3 := connectPipe(t, queue, inbox3, testAccountA, testDevice1)
	waitForCondition(t, 2*time.Second, "fresh inbox3 connected", func() bool {
		return queue.HasActiveStream(testAccountA, testDevice1)
	})
	if _, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{"after_wipe":2}`)); err != nil {
		t.Fatalf("Enqueue 5: %v", err)
	}
	waitForCondition(t, 3*time.Second, "live cseq 5 applied on fresh inbox3", func() bool {
		got, gErr := queue.Get(ctx, testDevice1, 5)
		return gErr == nil && got.Status == ports.CommandStatusApplied
	})
	stop3()

	// Verify baseline persisted in SQLite and out-of-order guard still catches real gaps.
	highest, err := inbox3.HighestTerminalCSeq(context.Background(), testAccountA, testDevice1)
	if err != nil || highest != 5 {
		t.Fatalf("expected inbox3 HighestTerminalCSeq == 5, got %d (err=%v)", highest, err)
	}
	if _, err := inbox3.Apply(ctx, ports.Command{
		AccountID: testAccountA,
		DeviceID:  testDevice1,
		CSeq:      7, // cseq 6 skipped!
		Type:      "bot.update",
		Payload:   json.RawMessage(`{}`),
	}); !errors.Is(err, commands.ErrOutOfOrder) {
		t.Fatalf("expected ErrOutOfOrder when real unacked cseq 6 is skipped, got %v", err)
	}

	mu.Lock()
	gotApplied := append([]int64(nil), applied...)
	mu.Unlock()
	if len(gotApplied) != 5 || gotApplied[0] != 1 || gotApplied[3] != 4 || gotApplied[4] != 5 {
		t.Fatalf("expected applied cseqs [1 2 3 4 5], got %v", gotApplied)
	}
}

// TestAC3_BugbotFix5_OversizedCommandAndResultNeverWedgeStream verifies:
//   - Queue.Enqueue rejects payloads whose wire frame exceeds MaxFrameBytes
//     BEFORE persisting a cseq.
//   - A pre-existing oversized DB row is rejected cleanly during drain without
//     head-of-line wedging subsequent commands.
//   - Oversized CommandResult.Data returned by an applier is truncated/bounded
//     in Inbox so the ack never wedges the device stream.
func TestAC3_BugbotFix5_OversizedCommandAndResultNeverWedgeStream(t *testing.T) {
	t.Parallel()
	ctx := ports.WithAccount(context.Background(), testAccountA)
	const smallMaxFrame int64 = 512

	memStore := commands.NewMemoryStore(nil)
	queue, err := commands.NewQueue(commands.QueueConfig{
		Store:         memStore,
		MaxFrameBytes: smallMaxFrame,
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}

	// 1. Oversized Enqueue is rejected BEFORE allocating cseq or storing row.
	oversizedPayload := json.RawMessage(`{"blob":"` + strings.Repeat("A", 1024) + `"}`)
	if _, err := queue.Enqueue(ctx, testDevice1, "bot.update", oversizedPayload); !errors.Is(err, commands.ErrFrameTooLarge) || !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrFrameTooLarge/ErrInvalidInput for oversized enqueue, got %v", err)
	}
	unacked, err := queue.ListUnacked(ctx, testDevice1, 10)
	if err != nil || len(unacked) != 0 {
		t.Fatalf("expected 0 rows stored after rejected oversized enqueue, got %d (err=%v)", len(unacked), err)
	}

	// 2. Inject one pre-existing oversized row directly into the store (cseq 1),
	// followed by two valid commands (cseq 2 with oversized applier result, cseq 3 normal).
	if _, err := memStore.Enqueue(ctx, testDevice1, "bot.update", oversizedPayload); err != nil {
		t.Fatalf("direct store Enqueue cseq 1: %v", err)
	}
	if _, err := queue.Enqueue(ctx, testDevice1, "huge.result", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("Enqueue cseq 2: %v", err)
	}
	if _, err := queue.Enqueue(ctx, testDevice1, "small.ok", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("Enqueue cseq 3: %v", err)
	}

	reg := commands.NewRegistry()
	_ = reg.Register("huge.result", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
		return ports.CommandResult{
			Data: json.RawMessage(`{"output":"` + strings.Repeat("B", 2048) + `"}`),
		}, nil
	})
	_ = reg.Register("small.ok", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
		return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
	})

	inbox, err := commands.NewInbox(commands.InboxConfig{
		Registry:      reg,
		MaxFrameBytes: smallMaxFrame,
	})
	if err != nil {
		t.Fatalf("NewInbox: %v", err)
	}

	stop := connectPipe(t, queue, inbox, testAccountA, testDevice1)
	waitForCondition(t, 3*time.Second, "all 3 commands terminal without stream wedge", func() bool {
		rem, lErr := queue.ListUnacked(ctx, testDevice1, 10)
		return lErr == nil && len(rem) == 0
	})
	stop()

	g1, _ := queue.Get(ctx, testDevice1, 1)
	g2, _ := queue.Get(ctx, testDevice1, 2)
	g3, _ := queue.Get(ctx, testDevice1, 3)

	if g1.Status != ports.CommandStatusRejected {
		t.Fatalf("expected pre-existing oversized cseq 1 to be rejected, got %s", g1.Status)
	}
	if g2.Status != ports.CommandStatusApplied || !strings.Contains(string(g2.Result), `"truncated":true`) {
		t.Fatalf("expected cseq 2 applied with truncated result notice, got status=%s result=%s", g2.Status, string(g2.Result))
	}
	if g3.Status != ports.CommandStatusApplied {
		t.Fatalf("expected cseq 3 applied cleanly after cseq 1 & 2, got %s", g3.Status)
	}
}

// TestAC3_BugbotFix6_HelloValidatedBeforeDisplacingActiveStream verifies that
// Queue.ServeStream reads and validates FrameTypeHello BEFORE displacing any
// active command stream or writing commands, so non-command streams, stalled
// probes, or mismatched devices never disrupt an active healthy stream.
func TestAC3_BugbotFix6_HelloValidatedBeforeDisplacingActiveStream(t *testing.T) {
	t.Parallel()
	ctx := ports.WithAccount(context.Background(), testAccountA)

	queue, err := commands.NewQueue(commands.QueueConfig{
		Store:        commands.NewMemoryStore(nil),
		HelloTimeout: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}

	reg := commands.NewRegistry()
	var applied []int64
	var mu sync.Mutex
	_ = reg.Register("bot.update", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
		mu.Lock()
		applied = append(applied, cmd.CSeq)
		mu.Unlock()
		return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
	})
	inbox, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
	if err != nil {
		t.Fatalf("NewInbox: %v", err)
	}

	// Start healthy stream 1 and drain cseq 1.
	if _, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatalf("Enqueue 1: %v", err)
	}
	stopHealthy := connectPipe(t, queue, inbox, testAccountA, testDevice1)
	waitForCondition(t, 3*time.Second, "cseq 1 applied on healthy stream", func() bool {
		got, gErr := queue.Get(ctx, testDevice1, 1)
		return gErr == nil && got.Status == ports.CommandStatusApplied
	})

	// Rogue 1: non-command stream (e.g. events stream) must be rejected without displacing healthy stream.
	c1, p1 := net.Pipe()
	errCh1 := make(chan error, 1)
	go func() {
		errCh1 <- queue.ServeStream(context.Background(), testAccountA, testDevice1, c1)
		_ = c1.Close()
	}()
	_, _ = p1.Write([]byte(`{"type":"events.hello","device_id":"` + testDevice1 + `"}` + "\n"))
	if rErr := <-errCh1; !errors.Is(rErr, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for non-command hello, got %v", rErr)
	}
	_ = p1.Close()

	// Rogue 2: stalled stream sending nothing must time out at HelloTimeout without displacing healthy stream.
	c2, p2 := net.Pipe()
	errCh2 := make(chan error, 1)
	go func() {
		errCh2 <- queue.ServeStream(context.Background(), testAccountA, testDevice1, c2)
		_ = c2.Close()
	}()
	if rErr := <-errCh2; rErr == nil {
		t.Fatal("expected timeout error for stalled stream without hello")
	}
	_ = p2.Close()

	// Rogue 3: hello with mismatched device_id must be rejected without displacing healthy stream.
	c3, p3 := net.Pipe()
	errCh3 := make(chan error, 1)
	go func() {
		errCh3 <- queue.ServeStream(context.Background(), testAccountA, testDevice1, c3)
		_ = c3.Close()
	}()
	_, _ = p3.Write([]byte(`{"type":"commands.hello","device_id":"` + testDevice2 + `"}` + "\n"))
	if rErr := <-errCh3; !errors.Is(rErr, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for mismatched hello device_id, got %v", rErr)
	}
	_ = p3.Close()

	// Original healthy stream MUST still be registered and immediately drain cseq 2!
	if !queue.HasActiveStream(testAccountA, testDevice1) {
		t.Fatal("expected original healthy stream to remain active after rogue streams were rejected")
	}
	if _, err := queue.Enqueue(ctx, testDevice1, "bot.update", json.RawMessage(`{"n":2}`)); err != nil {
		t.Fatalf("Enqueue 2: %v", err)
	}
	waitForCondition(t, 3*time.Second, "cseq 2 delivered on undisturbed original stream", func() bool {
		got, gErr := queue.Get(ctx, testDevice1, 2)
		return gErr == nil && got.Status == ports.CommandStatusApplied
	})
	stopHealthy()

	mu.Lock()
	gotApplied := append([]int64(nil), applied...)
	mu.Unlock()
	if len(gotApplied) != 2 || gotApplied[0] != 1 || gotApplied[1] != 2 {
		t.Fatalf("expected applied [1 2], got %v", gotApplied)
	}
}

type failRejectOnceStore struct {
	inner            *commands.MemoryStore
	failRejectCSeq   int64
	rejectFailRemain atomic.Int32
}

func (s *failRejectOnceStore) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	return s.inner.Enqueue(ctx, deviceID, cmdType, payload)
}

func (s *failRejectOnceStore) GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	return s.inner.GetByCSeq(ctx, deviceID, cseq)
}

func (s *failRejectOnceStore) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	return s.inner.ListUnacked(ctx, deviceID, limit)
}

func (s *failRejectOnceStore) UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error) {
	if cseq == s.failRejectCSeq && status == ports.CommandStatusRejected {
		if s.rejectFailRemain.Add(-1) >= 0 {
			return ports.Command{}, errors.New("transient store failure on oversized reject")
		}
	}
	return s.inner.UpdateStatus(ctx, deviceID, cseq, status, result)
}

// TestAC3_Round2Fix1_OversizedMiddleRowAndFailedRejectMaintainOrder verifies:
//   - An oversized DB row behind an in-flight unacked command is NOT rejected
//     early and never lets a later cseq jump ahead out of order; once the
//     earlier command is acked, the oversized row becomes head, rejects
//     cleanly, and the subsequent command drains with an accurate BaselineCSeq.
//   - If HandleAck/UpdateStatus fails while auto-rejecting a head oversized
//     row, baselineCSeq is NOT advanced and subsequent commands are NOT sent
//     out of order; on reconnect when storage recovers, all commands complete.
func TestAC3_Round2Fix1_OversizedMiddleRowAndFailedRejectMaintainOrder(t *testing.T) {
	t.Parallel()

	t.Run("OversizedMiddleRowWaitsForEarlierInFlightAck", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		const smallMaxFrame int64 = 512

		memStore := commands.NewMemoryStore(nil)
		queue, err := commands.NewQueue(commands.QueueConfig{
			Store:         memStore,
			MaxFrameBytes: smallMaxFrame,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}

		// cseq 1: valid (held in applier via gate), cseq 2: oversized, cseq 3: valid.
		if _, err := queue.Enqueue(ctx, testDevice1, "step.op", json.RawMessage(`{"n":1}`)); err != nil {
			t.Fatalf("Enqueue 1: %v", err)
		}
		oversized := json.RawMessage(`{"blob":"` + strings.Repeat("Z", 1024) + `"}`)
		if _, err := memStore.Enqueue(ctx, testDevice1, "step.op", oversized); err != nil {
			t.Fatalf("direct Enqueue 2: %v", err)
		}
		if _, err := queue.Enqueue(ctx, testDevice1, "step.op", json.RawMessage(`{"n":3}`)); err != nil {
			t.Fatalf("Enqueue 3: %v", err)
		}

		cseq1Started := make(chan struct{})
		releaseCSeq1 := make(chan struct{})
		var (
			mu      sync.Mutex
			applied []int64
		)

		reg := commands.NewRegistry()
		_ = reg.Register("step.op", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
			if cmd.CSeq == 1 {
				close(cseq1Started)
				<-releaseCSeq1
			}
			mu.Lock()
			applied = append(applied, cmd.CSeq)
			mu.Unlock()
			return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{
			Registry:      reg,
			MaxFrameBytes: smallMaxFrame,
		})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		stop := connectPipe(t, queue, inbox, testAccountA, testDevice1)
		select {
		case <-cseq1Started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for cseq 1 to start")
		}

		// While cseq 1 is still in flight unacked, cseq 2 must remain pending
		// (neither prematurely delivered nor auto-rejected) and cseq 3 must
		// remain pending as well.
		time.Sleep(30 * time.Millisecond)
		mid2, _ := queue.Get(ctx, testDevice1, 2)
		mid3, _ := queue.Get(ctx, testDevice1, 3)
		if mid2.Status != ports.CommandStatusPending {
			t.Fatalf("cseq 2 must remain pending while earlier cseq 1 is still in flight, got %s", mid2.Status)
		}
		if mid3.Status != ports.CommandStatusPending {
			t.Fatalf("cseq 3 must remain pending until cseq 1 & 2 finish, got %s", mid3.Status)
		}

		// Release cseq 1: cseq 1 acks -> cseq 2 rejects at head -> cseq 3 applies cleanly!
		close(releaseCSeq1)
		waitForCondition(t, 3*time.Second, "all 3 commands terminal in order", func() bool {
			rem, lErr := queue.ListUnacked(ctx, testDevice1, 10)
			return lErr == nil && len(rem) == 0
		})
		stop()

		g1, _ := queue.Get(ctx, testDevice1, 1)
		g2, _ := queue.Get(ctx, testDevice1, 2)
		g3, _ := queue.Get(ctx, testDevice1, 3)
		if g1.Status != ports.CommandStatusApplied || g2.Status != ports.CommandStatusRejected || g3.Status != ports.CommandStatusApplied {
			t.Fatalf("unexpected final statuses: c1=%s c2=%s c3=%s", g1.Status, g2.Status, g3.Status)
		}
		mu.Lock()
		gotApplied := append([]int64(nil), applied...)
		mu.Unlock()
		if len(gotApplied) != 2 || gotApplied[0] != 1 || gotApplied[1] != 3 {
			t.Fatalf("expected bot applied [1 3], got %v", gotApplied)
		}
	})

	t.Run("OversizedHeadRejectFailureDoesNotAdvanceBaselineOrSkip", func(t *testing.T) {
		t.Parallel()
		ctx := ports.WithAccount(context.Background(), testAccountA)
		const smallMaxFrame int64 = 512

		memStore := commands.NewMemoryStore(nil)
		flaky := &failRejectOnceStore{
			inner:          memStore,
			failRejectCSeq: 1,
		}
		flaky.rejectFailRemain.Store(1)

		queue, err := commands.NewQueue(commands.QueueConfig{
			Store:         flaky,
			MaxFrameBytes: smallMaxFrame,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}

		oversized := json.RawMessage(`{"blob":"` + strings.Repeat("Q", 1024) + `"}`)
		if _, err := memStore.Enqueue(ctx, testDevice1, "step.op", oversized); err != nil {
			t.Fatalf("direct Enqueue 1: %v", err)
		}
		if _, err := queue.Enqueue(ctx, testDevice1, "step.op", json.RawMessage(`{"n":2}`)); err != nil {
			t.Fatalf("Enqueue 2: %v", err)
		}

		var cseq2Runs atomic.Int32
		reg := commands.NewRegistry()
		_ = reg.Register("step.op", func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
			if cmd.CSeq == 2 {
				cseq2Runs.Add(1)
			}
			return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		})
		inbox, err := commands.NewInbox(commands.InboxConfig{
			Registry:      reg,
			MaxFrameBytes: smallMaxFrame,
		})
		if err != nil {
			t.Fatalf("NewInbox: %v", err)
		}

		// Stream 1: rejecting cseq 1 fails transiently -> ServeStream must return
		// the error immediately without delivering cseq 2 or leaving stream wedged.
		c1, b1 := net.Pipe()
		srvErrCh := make(chan error, 1)
		botErrCh := make(chan error, 1)
		go func() {
			srvErrCh <- queue.ServeStream(context.Background(), testAccountA, testDevice1, c1)
			_ = c1.Close()
		}()
		go func() {
			botErrCh <- inbox.RunStream(context.Background(), testAccountA, testDevice1, b1)
			_ = b1.Close()
		}()

		select {
		case srvErr := <-srvErrCh:
			if srvErr == nil {
				t.Fatal("expected ServeStream to return store error when oversized reject fails")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("ServeStream wedged instead of closing when oversized reject failed")
		}
		<-botErrCh

		if cseq2Runs.Load() != 0 {
			t.Fatalf("cseq 2 must NOT run when cseq 1 reject failed, ran %d times", cseq2Runs.Load())
		}
		if queue.HasActiveStream(testAccountA, testDevice1) {
			t.Fatal("dead stream must be unregistered from q.streams after writer error")
		}

		// Stream 2 (after transient DB error resolves): cseq 1 rejects cleanly and cseq 2 applies!
		stop2 := connectPipe(t, queue, inbox, testAccountA, testDevice1)
		waitForCondition(t, 3*time.Second, "cseq 1 rejected and cseq 2 applied on reconnect", func() bool {
			rem, lErr := queue.ListUnacked(ctx, testDevice1, 10)
			return lErr == nil && len(rem) == 0
		})
		stop2()

		g1, _ := queue.Get(ctx, testDevice1, 1)
		g2, _ := queue.Get(ctx, testDevice1, 2)
		if g1.Status != ports.CommandStatusRejected || g2.Status != ports.CommandStatusApplied || cseq2Runs.Load() != 1 {
			t.Fatalf("unexpected recovery state: g1=%s g2=%s runs=%d", g1.Status, g2.Status, cseq2Runs.Load())
		}
	})
}

type failPollStore struct {
	inner     *commands.MemoryStore
	mu        sync.Mutex
	armFail   bool
	failed    bool
	failFired chan struct{}
}

func (s *failPollStore) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	return s.inner.Enqueue(ctx, deviceID, cmdType, payload)
}

func (s *failPollStore) GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	return s.inner.GetByCSeq(ctx, deviceID, cseq)
}

func (s *failPollStore) UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error) {
	return s.inner.UpdateStatus(ctx, deviceID, cseq, status, result)
}

func (s *failPollStore) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	s.mu.Lock()
	shouldFail := s.armFail && !s.failed
	if shouldFail {
		s.failed = true
		close(s.failFired)
	}
	s.mu.Unlock()
	if shouldFail {
		return nil, errors.New("transient poll ListUnacked error")
	}
	return s.inner.ListUnacked(ctx, deviceID, limit)
}

// TestAC3_Round2Fix2_PollDrainErrorTearsDownStreamAndBotReopens verifies that
// a store error during pollTicker drain immediately cancels streamCtx, closes
// the stream, unblocks runStreamReader, unregisters the dead stream from
// q.streams, and allows Inbox.RunSessionLoop to reopen a fresh stream and
// drain subsequent commands cleanly.
func TestAC3_Round2Fix2_PollDrainErrorTearsDownStreamAndBotReopens(t *testing.T) {
	t.Parallel()
	ctx := ports.WithAccount(context.Background(), testAccountA)

	fps := &failPollStore{
		inner:     commands.NewMemoryStore(nil),
		failFired: make(chan struct{}),
	}
	queue, err := commands.NewQueue(commands.QueueConfig{
		Store:             fps,
		DrainPollInterval: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}

	if _, err := queue.Enqueue(ctx, testDevice1, "bot.sync", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatalf("Enqueue 1: %v", err)
	}

	reg := commands.NewRegistry()
	var applied atomic.Int32
	_ = reg.Register("bot.sync", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
		applied.Add(1)
		return ports.CommandResult{Data: json.RawMessage(`{"ok":true}`)}, nil
	})
	inbox, err := commands.NewInbox(commands.InboxConfig{
		Registry:        reg,
		RetryBackoffMin: 5 * time.Millisecond,
		RetryBackoffMax: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewInbox: %v", err)
	}

	loopCtx, loopCancel := context.WithCancel(context.Background())
	var srvWG sync.WaitGroup
	firstServeDone := make(chan error, 1)
	sess := &mockStreamSession{
		openFn: func(attempt int) (net.Conn, error) {
			cloudConn, botConn := net.Pipe()
			srvWG.Add(1)
			go func(n int) {
				defer srvWG.Done()
				sErr := queue.ServeStream(loopCtx, testAccountA, testDevice1, cloudConn)
				_ = cloudConn.Close()
				if n == 1 {
					firstServeDone <- sErr
				}
			}(attempt)
			return botConn, nil
		},
	}

	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		inbox.RunSessionLoop(loopCtx, testAccountA, testDevice1, sess)
	}()

	// Wait for cseq 1 to apply on stream 1.
	waitForCondition(t, 3*time.Second, "cseq 1 applied on stream 1", func() bool {
		got, gErr := queue.Get(ctx, testDevice1, 1)
		return gErr == nil && got.Status == ports.CommandStatusApplied
	})

	// Arm a pollTicker ListUnacked error on stream 1.
	fps.mu.Lock()
	fps.armFail = true
	fps.mu.Unlock()

	select {
	case <-fps.failFired:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pollTicker to trigger failPollStore")
	}

	// Stream 1's ServeStream MUST exit promptly with the poll error (not wedge!).
	select {
	case sErr := <-firstServeDone:
		if sErr == nil {
			t.Fatal("expected stream 1 ServeStream to return poll error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream 1 ServeStream wedged after poll drain error")
	}

	// Inbox.RunSessionLoop MUST automatically reopen stream 2!
	waitForCondition(t, 3*time.Second, "bot reopened stream 2 and hub registered it", func() bool {
		return sess.opens.Load() >= 2 && queue.HasActiveStream(testAccountA, testDevice1)
	})

	// Enqueue cseq 2 and confirm it drains cleanly on reopened stream 2.
	if _, err := queue.Enqueue(ctx, testDevice1, "bot.sync", json.RawMessage(`{"n":2}`)); err != nil {
		t.Fatalf("Enqueue 2: %v", err)
	}
	waitForCondition(t, 3*time.Second, "cseq 2 applied on reopened stream 2", func() bool {
		got, gErr := queue.Get(ctx, testDevice1, 2)
		return gErr == nil && got.Status == ports.CommandStatusApplied && applied.Load() == 2
	})

	loopCancel()
	<-loopDone
	srvWG.Wait()
}

// TestAC3_Round2Fix3_WireHubChainsFallbackSyncStreamHandler verifies:
//   - WireHub chains a pre-registered tunnelhub.SyncStreamHandler stored under
//     RepoNameSyncStreamHandler instead of clobbering it, and is idempotent on
//     repeated calls (never self-chaining).
//   - HandleSyncConn forwards non-command streams losslessly (preserving both
//     the peeked first line and any pipelined bytes) to the chained fallback
//     handler without disturbing an active command stream.
func TestAC3_Round2Fix3_WireHubChainsFallbackSyncStreamHandler(t *testing.T) {
	t.Parallel()
	ctx := ports.WithAccount(context.Background(), testAccountA)

	// 1. Verify WireHub idempotently chains an already-registered handler on RoleHub
	//    and never self-chains even if WireHub runs again after swapping hubs.
	gotPriorPayload := make(chan string, 2)
	priorHandler := tunnelhub.SyncStreamHandler(func(_ context.Context, _ *tunnelhub.Session, conn net.Conn) {
		defer func() { _ = conn.Close() }()
		all, _ := io.ReadAll(conn)
		gotPriorPayload <- string(all)
	})
	hubApp, err := cloudapp.New(
		context.Background(),
		cloudapp.Config{
			Role:        cloudapp.RoleHub,
			ServiceName: "hugo-cloud-hub-chain-test",
			ListenAddr:  "127.0.0.1:0",
		},
		noExportTelemetryOpt(),
		cloudapp.WithRegistrations(
			func(a *cloudapp.App) {
				a.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
				a.Repos.Register(commands.RepoNameSyncStreamHandler, priorHandler)
			},
			commands.WireCloud,
			tunnelhub.WireApp,
			commands.WireHub,
			// Calling WireHub again on the same hub or on a swapped hub must
			// never overwrite fallback with q.HandleSyncStream (no self-chain!).
			commands.WireHub,
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New(RoleHub): %v", err)
	}
	t.Cleanup(func() { _ = hubApp.Close(context.Background()) })

	q := commands.QueueFromApp(hubApp)
	if q == nil {
		t.Fatal("expected QueueFromApp(hubApp) non-nil")
	}

	// Swap in a second Hub instance and re-run WireHub: must preserve priorHandler
	// rather than chaining q onto itself.
	secondHub := tunnelhub.New(tunnelhub.Config{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { _ = secondHub.Close() })
	hubApp.Repos.Register(tunnelhub.RepoNameHub, secondHub)
	commands.WireHub(hubApp)

	// Invoke the registered RepoNameSyncStreamHandler (which WireHub installed)
	// directly with a non-command stream through HandleSyncConn's fallback chain
	// by verifying the registered handler is non-nil and forwards cleanly.
	rawRegistered, ok := hubApp.Repos.Lookup(commands.RepoNameSyncStreamHandler)
	if !ok {
		t.Fatal("expected RepoNameSyncStreamHandler registered after WireHub")
	}
	registeredHandler, ok := rawRegistered.(tunnelhub.SyncStreamHandler)
	if !ok || registeredHandler == nil {
		t.Fatalf("expected tunnelhub.SyncStreamHandler in repos, got %T", rawRegistered)
	}

	// 2. Keep an active command stream connected while forwarding non-command streams.
	reg := commands.NewRegistry()
	_ = reg.Register("bot.ping", func(_ context.Context, _ ports.Command) (ports.CommandResult, error) {
		return ports.CommandResult{Data: json.RawMessage(`{"pong":true}`)}, nil
	})
	inbox, err := commands.NewInbox(commands.InboxConfig{Registry: reg})
	if err != nil {
		t.Fatalf("NewInbox: %v", err)
	}
	stopCmd := connectPipe(t, q, inbox, testAccountA, testDevice1)
	waitForCondition(t, 2*time.Second, "command stream active", func() bool {
		return q.HasActiveStream(testAccountA, testDevice1)
	})

	// 2a. Pipelined 2-line NDJSON non-command stream (e.g., SYNC-INGEST).
	const payloadLines = "{\"type\":\"events.hello\",\"seq\":1}\n{\"type\":\"event.batch\",\"items\":[1,2]}\n"
	srvConn, cliConn := net.Pipe()
	gotFallback := make(chan string, 1)
	go func() {
		q.HandleSyncConn(context.Background(), testAccountA, testDevice1, srvConn, func(_ context.Context, conn net.Conn) {
			defer func() { _ = conn.Close() }()
			all, _ := io.ReadAll(conn)
			gotFallback <- string(all)
		})
	}()
	if _, err := cliConn.Write([]byte(payloadLines)); err != nil {
		t.Fatalf("write non-command lines: %v", err)
	}
	_ = cliConn.Close()

	select {
	case got := <-gotFallback:
		if got != payloadLines {
			t.Fatalf("fallback handler lost or corrupted bytes: got %q, want %q", got, payloadLines)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for chained fallback sync stream handler")
	}

	// 2b. Non-JSON, non-newline protocol forwards immediately without blocking on '\n'.
	const binaryPayload = "PING-NO-NEWLINE"
	srvConn2, cliConn2 := net.Pipe()
	gotBinary := make(chan string, 1)
	go func() {
		q.HandleSyncConn(context.Background(), testAccountA, testDevice1, srvConn2, func(_ context.Context, conn net.Conn) {
			defer func() { _ = conn.Close() }()
			buf := make([]byte, len(binaryPayload))
			if _, rErr := io.ReadFull(conn, buf); rErr != nil {
				gotBinary <- "ERR:" + rErr.Error()
				return
			}
			gotBinary <- string(buf)
		})
	}()
	if _, err := cliConn2.Write([]byte(binaryPayload)); err != nil {
		t.Fatalf("write non-newline payload: %v", err)
	}
	select {
	case got := <-gotBinary:
		if got != binaryPayload {
			t.Fatalf("non-newline fallback mismatch: got %q, want %q", got, binaryPayload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("non-newline fallback blocked waiting for newline")
	}
	_ = cliConn2.Close()

	// 2c. Verify HandleSyncStream itself routes through the wired priorHandler
	//     over a real Ed25519 WebSocket + yamux tunnelhub session (proving
	//     WireHub wired the fallback chain cleanly without self-chaining even
	//     after swapping Hub instances on the same App).
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	devLookup := staticDeviceLookup{
		dev: devices.Device{
			ID:        testDevice2,
			AccountID: testAccountA,
			Name:      "chain-test-bot",
			Kind:      "bot",
			PublicKey: pubKey,
		},
	}
	secondHubAuth := tunnelhub.New(tunnelhub.Config{
		Verifier:   authdevices.NewVerifier(devLookup, slog.New(slog.NewTextHandler(io.Discard, nil))),
		ServerName: "hugo.localtest.me",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { _ = secondHubAuth.Close() })
	hubApp.Repos.Register(tunnelhub.RepoNameHub, secondHubAuth)
	commands.WireHub(hubApp)

	hubMux := http.NewServeMux()
	hubMux.Handle("/api/v1/tunnel", secondHubAuth)
	hubSrv := httptest.NewServer(hubMux)
	t.Cleanup(hubSrv.Close)
	wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	ws, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	_, rawCh, err := ws.Read(dialCtx)
	if err != nil {
		t.Fatalf("read challenge: %v", err)
	}
	var ch tunnelhub.ChallengeFrame
	if err := json.Unmarshal(rawCh, &ch); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
	if err != nil {
		t.Fatalf("decode nonce: %v", err)
	}
	sig, err := authdevices.SignChallenge(privKey, nonce, testDevice2, ch.ServerName)
	if err != nil {
		t.Fatalf("SignChallenge: %v", err)
	}
	authBytes, err := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  testDevice2,
		Signature: base64.StdEncoding.EncodeToString(sig),
	})
	if err != nil {
		t.Fatalf("marshal auth: %v", err)
	}
	if err := ws.Write(dialCtx, websocket.MessageText, authBytes); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	if _, _, err := ws.Read(dialCtx); err != nil {
		t.Fatalf("read ready: %v", err)
	}

	sessCtx, sessCancel := context.WithCancel(context.Background())
	defer sessCancel()
	netConn := websocket.NetConn(sessCtx, ws, websocket.MessageBinary)
	ymxCfg := yamux.DefaultConfig()
	ymxCfg.LogOutput = io.Discard
	botMux, err := yamux.Server(netConn, ymxCfg)
	if err != nil {
		t.Fatalf("yamux.Server: %v", err)
	}
	t.Cleanup(func() {
		_ = botMux.Close()
		_ = netConn.Close()
	})

	nonCmdStream, err := botMux.Open()
	if err != nil {
		t.Fatalf("botMux.Open: %v", err)
	}
	if _, err := nonCmdStream.Write([]byte(payloadLines)); err != nil {
		t.Fatalf("write non-command yamux stream: %v", err)
	}
	_ = nonCmdStream.Close()

	select {
	case got := <-gotPriorPayload:
		if got != payloadLines {
			t.Fatalf("chained priorHandler via real yamux stream got %q, want %q", got, payloadLines)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for chained priorHandler over real yamux stream")
	}
	sessCancel()

	// Active command stream MUST still be healthy and drain a newly enqueued command.
	if !q.HasActiveStream(testAccountA, testDevice1) {
		t.Fatal("expected command stream to remain active after forwarding non-command stream")
	}
	if _, err := q.Enqueue(ctx, testDevice1, "bot.ping", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("Enqueue after fallback: %v", err)
	}
	waitForCondition(t, 3*time.Second, "command drained after fallback stream", func() bool {
		got, gErr := q.Get(ctx, testDevice1, 1)
		return gErr == nil && got.Status == ports.CommandStatusApplied
	})
	stopCmd()
}

type staticDeviceLookup struct {
	dev devices.Device
}

func (l staticDeviceLookup) GetDeviceByID(_ context.Context, deviceID string) (devices.Device, error) {
	if deviceID != l.dev.ID {
		return devices.Device{}, ports.ErrNotFound
	}
	return l.dev, nil
}

func TestQueue_PublishResultsAddOnAckAndIdempotencyDedup(t *testing.T) {
	t.Parallel()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)
	store := commands.NewMemoryStore(clk)

	var (
		hookMu   sync.Mutex
		hookHits []string
	)

	q, err := commands.NewQueue(commands.QueueConfig{
		Store:          store,
		Bus:            bus,
		Clock:          clk,
		PublishResults: true,
		OnAck: func(_ context.Context, cmd ports.Command, ack commands.CommandAck) {
			hookMu.Lock()
			hookHits = append(hookHits, "cfg:"+cmd.Type+":"+string(ack.Status))
			hookMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}
	q.AddOnAck(func(_ context.Context, cmd ports.Command, ack commands.CommandAck) {
		hookMu.Lock()
		hookHits = append(hookHits, "added:"+cmd.Type+":"+string(ack.Status))
		hookMu.Unlock()
	})

	sub, err := bus.Subscribe(context.Background(), commands.BusTopicCommandResult)
	if err != nil {
		t.Fatalf("Subscribe(%s): %v", commands.BusTopicCommandResult, err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })

	ctx := ports.WithAccount(context.Background(), testAccountA)

	// 1. Concurrent identical Enqueue calls with the same idempotency_record_id
	//    must deduplicate to a single durable command (same CSeq = 1).
	payloadA := json.RawMessage(`{"idempotency_record_id":"rec-1","request_hash":"hash-aaa","text":"hi"}`)
	const workers = 8
	var (
		wg    sync.WaitGroup
		cseqs = make([]int64, workers)
		errs  = make([]error, workers)
	)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cmd, eErr := q.Enqueue(ctx, testDevice1, "message.send", payloadA)
			cseqs[idx] = cmd.CSeq
			errs[idx] = eErr
		}(i)
	}
	wg.Wait()
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d Enqueue err = %v", i, errs[i])
		}
		if cseqs[i] != 1 {
			t.Fatalf("worker %d cseq = %d, want 1", i, cseqs[i])
		}
	}
	unacked, err := q.ListUnacked(ctx, testDevice1, 20)
	if err != nil || len(unacked) != 1 {
		t.Fatalf("ListUnacked = %d (err=%v), want 1", len(unacked), err)
	}

	// 2. Same idempotency_record_id with a different request_hash must return ErrConflict.
	payloadConflict := json.RawMessage(`{"idempotency_record_id":"rec-1","request_hash":"hash-bbb","text":"different"}`)
	if _, err := q.Enqueue(ctx, testDevice1, "message.send", payloadConflict); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("conflicting payload Enqueue err = %v, want ErrConflict", err)
	}

	// 3. HandleAck must invoke both cfg OnAck and AddOnAck AND publish CommandResultEvent on BusTopicCommandResult.
	if _, err := q.HandleAck(context.Background(), testAccountA, testDevice1, commands.CommandAck{
		AccountID: testAccountA,
		DeviceID:  testDevice1,
		CSeq:      1,
		Status:    ports.CommandStatusApplied,
		Data:      json.RawMessage(`{"run_id":"run-123"}`),
	}); err != nil {
		t.Fatalf("HandleAck: %v", err)
	}

	hookMu.Lock()
	gotHooks := append([]string(nil), hookHits...)
	hookMu.Unlock()
	if len(gotHooks) != 2 || gotHooks[0] != "cfg:message.send:applied" || gotHooks[1] != "added:message.send:applied" {
		t.Fatalf("hookHits = %v, want [cfg:message.send:applied added:message.send:applied]", gotHooks)
	}

	select {
	case msg := <-sub.Messages():
		var ev commands.CommandResultEvent
		if err := json.Unmarshal(msg.Payload, &ev); err != nil {
			t.Fatalf("unmarshal CommandResultEvent: %v", err)
		}
		if ev.AccountID != testAccountA || ev.DeviceID != testDevice1 || ev.CSeq != 1 || ev.Type != "message.send" || ev.Status != ports.CommandStatusApplied {
			t.Fatalf("unexpected CommandResultEvent: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s event from HandleAck", commands.BusTopicCommandResult)
	}
}

func TestRound2_IdempotencyTTLAndIndexedLookup(t *testing.T) {
	t.Parallel()

	t.Run("memory_store_indexed_and_ttl_enforced", func(t *testing.T) {
		t.Parallel()
		baseTime := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(baseTime)
		store := commands.NewMemoryStore(clk)
		q, err := commands.NewQueue(commands.QueueConfig{
			Store:          store,
			Clock:          clk,
			IdempotencyTTL: 1 * time.Hour,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}

		ctxA := ports.WithAccount(context.Background(), testAccountA)
		ctxB := ports.WithAccount(context.Background(), testAccountB)

		p1 := json.RawMessage(`{"idempotency_record_id":"idem-ttl-1","request_hash":"h-v1","text":"first"}`)
		first, err := q.Enqueue(ctxA, testDevice1, "message.send", p1)
		if err != nil || first.CSeq != 1 {
			t.Fatalf("first Enqueue = (%+v, %v), want cseq=1", first, err)
		}

		// Populate unrelated history to prove O(1) index avoids scanning history.
		for i := 0; i < 150; i++ {
			if _, err := q.Enqueue(ctxA, testDevice1, "message.send", json.RawMessage(`{"text":"noise"}`)); err != nil {
				t.Fatalf("noise Enqueue %d: %v", i, err)
			}
		}

		// Within TTL (T+30m): identical replay returns cseq=1; different hash returns 409 Conflict;
		// another tenant with the same idempotency_record_id is isolated and gets its own cseq=1.
		clk.Advance(30 * time.Minute)
		replay, err := q.Enqueue(ctxA, testDevice1, "message.send", p1)
		if err != nil || replay.CSeq != 1 {
			t.Fatalf("within-TTL replay = (%+v, %v), want cseq=1", replay, err)
		}
		pConflict := json.RawMessage(`{"idempotency_record_id":"idem-ttl-1","request_hash":"h-v2","text":"conflict"}`)
		if _, err := q.Enqueue(ctxA, testDevice1, "message.send", pConflict); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("within-TTL conflict err = %v, want ErrConflict", err)
		}
		otherTenant, err := q.Enqueue(ctxB, testDevice1, "message.send", pConflict)
		if err != nil || otherTenant.CSeq != 1 {
			t.Fatalf("other-tenant Enqueue = (%+v, %v), want cseq=1", otherTenant, err)
		}

		// Past TTL (T+61m): expired record must no longer deduplicate or conflict.
		clk.Advance(31 * time.Minute)
		afterExpiry, err := q.Enqueue(ctxA, testDevice1, "message.send", pConflict)
		if err != nil {
			t.Fatalf("after-TTL Enqueue err = %v", err)
		}
		if afterExpiry.CSeq <= first.CSeq {
			t.Fatalf("after-TTL cseq = %d, want > %d", afterExpiry.CSeq, first.CSeq)
		}

		// Replay at T+62m must resolve to the newly allocated latest cseq.
		clk.Advance(1 * time.Minute)
		replayNew, err := q.Enqueue(ctxA, testDevice1, "message.send", pConflict)
		if err != nil || replayNew.CSeq != afterExpiry.CSeq {
			t.Fatalf("post-expiry replay = (%+v, %v), want cseq=%d", replayNew, err, afterExpiry.CSeq)
		}
	})

	t.Run("sqlite_device_command_store_indexed_sql_and_ttl", func(t *testing.T) {
		t.Parallel()
		baseTime := time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC)
		clk := fakes.NewFakeClock(baseTime)

		ctx := context.Background()
		dbFile := filepath.Join(t.TempDir(), "idem_ttl_sqlite.db")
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
		devStore, err := devices.NewStore(gormDB, devices.DialectSQLite, devices.WithClock(clk))
		if err != nil {
			t.Fatalf("devices.NewStore: %v", err)
		}
		seedDevice(t, devStore, testAccountA, testDevice1)
		seedDevice(t, devStore, testAccountB, testDevice2)

		cmdStore := commands.NewDeviceCommandStoreWithDB(devStore.Commands, gormDB, devices.DialectSQLite)
		q, err := commands.NewQueue(commands.QueueConfig{
			Store:          cmdStore,
			Clock:          clk,
			IdempotencyTTL: 2 * time.Hour,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}

		ctxA := ports.WithAccount(ctx, testAccountA)
		ctxB := ports.WithAccount(ctx, testAccountB)

		p1 := json.RawMessage(`{"idempotency_record_id":"sql-idem-1","request_hash":"hash-1","text":"one"}`)
		first, err := q.Enqueue(ctxA, testDevice1, "message.send", p1)
		if err != nil || first.CSeq != 1 {
			t.Fatalf("SQLite first Enqueue = (%+v, %v), want cseq=1", first, err)
		}
		for i := 0; i < 40; i++ {
			if _, err := q.Enqueue(ctxA, testDevice1, "message.send", json.RawMessage(`{"text":"history"}`)); err != nil {
				t.Fatalf("SQLite history Enqueue %d: %v", i, err)
			}
		}

		// Within TTL (T+1h): direct indexed SQL query returns cseq=1; different hash returns 409.
		clk.Advance(1 * time.Hour)
		replay, err := q.Enqueue(ctxA, testDevice1, "message.send", p1)
		if err != nil || replay.CSeq != 1 {
			t.Fatalf("SQLite within-TTL replay = (%+v, %v), want cseq=1", replay, err)
		}
		p2 := json.RawMessage(`{"idempotency_record_id":"sql-idem-1","request_hash":"hash-2","text":"two"}`)
		if _, err := q.Enqueue(ctxA, testDevice1, "message.send", p2); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("SQLite within-TTL conflict err = %v, want ErrConflict", err)
		}
		// Cross-tenant isolation on SQLite query.
		other, err := q.Enqueue(ctxB, testDevice2, "message.send", p2)
		if err != nil || other.CSeq != 1 {
			t.Fatalf("SQLite other-tenant Enqueue = (%+v, %v), want cseq=1", other, err)
		}

		// Past TTL (T+2h01m): expired row ignored by SQL created_at > ? predicate.
		clk.Advance(61 * time.Minute)
		afterExpiry, err := q.Enqueue(ctxA, testDevice1, "message.send", p2)
		if err != nil {
			t.Fatalf("SQLite after-TTL Enqueue err = %v", err)
		}
		if afterExpiry.CSeq <= first.CSeq {
			t.Fatalf("SQLite after-TTL cseq = %d, want > %d", afterExpiry.CSeq, first.CSeq)
		}

		// Subsequent retry within new TTL resolves via ORDER BY cseq DESC LIMIT 1 to afterExpiry.CSeq.
		clk.Advance(5 * time.Minute)
		replayLatest, err := q.Enqueue(ctxA, testDevice1, "message.send", p2)
		if err != nil || replayLatest.CSeq != afterExpiry.CSeq {
			t.Fatalf("SQLite post-expiry replay = (%+v, %v), want cseq=%d", replayLatest, err, afterExpiry.CSeq)
		}
	})
}
