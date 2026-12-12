package lease_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAccountAcme  = "acct-acme"
	testAccountOther = "acct-other"
	testBotAtlas     = "bot-atlas"
	testDeviceHost   = "dev-host-laptop"
	testDeviceComp   = "dev-companion-box"
	testDevicePeer   = "dev-peer-desktop"
	testComputerID   = "cmp-companion-01"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type failingCommands struct {
	err error
}

func (f failingCommands) Enqueue(context.Context, string, string, json.RawMessage) (ports.Command, error) {
	return ports.Command{}, f.err
}

type fakeEnv struct {
	clock    *fakes.FakeClock
	tx       *fakes.MemoryTx
	repo     *fakes.MemoryRepo[devices.BotLease]
	devRepo  *fakes.MemoryRepo[devices.Device]
	commands *fakes.MemoryCommands
	bus      *fakes.MemoryBus
	mgr      *lease.Manager
}

func newFakeEnv(t *testing.T, extraCfg func(*lease.Config)) *fakeEnv {
	t.Helper()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	tx := fakes.NewMemoryTx()
	repo := fakes.NewMemoryRepo[devices.BotLease](
		func(l devices.BotLease) string { return l.BotID },
		fakes.WithTx[devices.BotLease](tx),
	)
	devRepo := fakes.NewMemoryRepo[devices.Device](
		func(d devices.Device) string { return d.ID },
		fakes.WithTx[devices.Device](tx),
	)
	commands := fakes.NewMemoryCommands(clock)
	bus := fakes.NewMemoryBus(clock)

	cfg := lease.Config{
		Repo:     repo,
		Tx:       tx,
		Commands: commands,
		Bus:      bus,
		Clock:    clock,
	}
	if extraCfg != nil {
		extraCfg(&cfg)
	}
	mgr, err := lease.NewManager(cfg)
	if err != nil {
		t.Fatalf("lease.NewManager: %v", err)
	}
	return &fakeEnv{
		clock:    clock,
		tx:       tx,
		repo:     repo,
		devRepo:  devRepo,
		commands: commands,
		bus:      bus,
		mgr:      mgr,
	}
}

func openSQLiteTestStore(t *testing.T, clock ports.Clock) *devices.Store {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "ha-lease.db")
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
		t.Fatalf("migrate.Up: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}

	gormDB, err := devices.OpenGORM(sqlDB, devices.DialectSQLite)
	if err != nil {
		t.Fatalf("OpenGORM: %v", err)
	}
	store, err := devices.NewStore(gormDB, devices.DialectSQLite, devices.WithClock(clock))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	return store
}

func seedSQLiteDevice(t *testing.T, store *devices.Store, accountID, deviceID, kind string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	if err := store.Devices.Put(ctx, devices.Device{
		ID:        deviceID,
		Name:      "device-" + deviceID,
		Kind:      kind,
		PublicKey: []byte("ed25519-pub-" + deviceID),
	}); err != nil {
		t.Fatalf("seed device %s: %v", deviceID, err)
	}
}

func waitBusEnvelope(t *testing.T, sub ports.Subscription) (gen.EventEnvelope, gen.HugoEvent) {
	t.Helper()
	select {
	case msg := <-sub.Messages():
		env, ev, err := gen.DecodeEventEnvelope(msg.Payload)
		if err != nil {
			t.Fatalf("DecodeEventEnvelope: %v (raw=%s)", err, string(msg.Payload))
		}
		return env, ev
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for bus event")
		return gen.EventEnvelope{}, nil
	}
}

func waitClockWaiters(t *testing.T, clock *fakes.FakeClock, n int) {
	t.Helper()
	wCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := clock.WaitForWaiters(wCtx, n); err != nil {
		t.Fatalf("WaitForWaiters(%d): %v", n, err)
	}
}

func decodeActivateCommand(t *testing.T, cmd ports.Command) gen.BotActivateEvent {
	t.Helper()
	if cmd.Type != lease.CommandTypeBotActivate {
		t.Fatalf("command type = %q, want %q", cmd.Type, lease.CommandTypeBotActivate)
	}
	var ev gen.BotActivateEvent
	if err := json.Unmarshal(cmd.Payload, &ev); err != nil {
		t.Fatalf("unmarshal bot.activate payload: %v", err)
	}
	return ev
}

// TestAC1_ExpiryTakeoverAndBotActivate verifies HA-LEASE AC-1:
// Given the host grants and renews every 15s and then stops renewing,
// when 45s pass without renewal, the companion holds the lease with fence + 1
// and receives a durable bot.activate command and bus events.
func TestAC1_ExpiryTakeoverAndBotActivate(t *testing.T) {
	env := newFakeEnv(t, nil)
	ctx := ports.WithAccount(context.Background(), testAccountAcme)

	if env.mgr.RenewInterval() != 15*time.Second {
		t.Fatalf("RenewInterval = %s, want 15s", env.mgr.RenewInterval())
	}
	if env.mgr.TTL() != 45*time.Second {
		t.Fatalf("TTL = %s, want 45s", env.mgr.TTL())
	}

	grantedSub, err := env.bus.Subscribe(ctx, lease.EventTopicLeaseGranted)
	if err != nil {
		t.Fatalf("subscribe lease.granted: %v", err)
	}
	defer func() { _ = grantedSub.Unsubscribe() }()

	activateSub, err := env.bus.Subscribe(ctx, lease.EventTopicBotActivate)
	if err != nil {
		t.Fatalf("subscribe bot.activate: %v", err)
	}
	defer func() { _ = activateSub.Unsubscribe() }()

	// Step 1: Host acquires the initial lease (fence=1, expires at T+45s).
	initial, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
	if err != nil {
		t.Fatalf("host Grant: %v", err)
	}
	if initial.Takeover {
		t.Fatalf("initial grant must not be marked takeover")
	}
	if initial.Lease.Fence != 1 || initial.Lease.DeviceID != testDeviceHost {
		t.Fatalf("initial lease = %+v, want device=%s fence=1", initial.Lease, testDeviceHost)
	}
	if !initial.Lease.ExpiresAt.Equal(env.clock.Now().Add(45 * time.Second)) {
		t.Fatalf("initial ExpiresAt = %s, want %s", initial.Lease.ExpiresAt, env.clock.Now().Add(45*time.Second))
	}
	if initial.ActivateCommand != nil {
		t.Fatalf("initial non-takeover grant should not enqueue bot.activate")
	}

	_, ev0 := waitBusEnvelope(t, grantedSub)
	lg0, ok := ev0.(*gen.LeaseGrantedEvent)
	if !ok || lg0.Fence != 1 || lg0.DeviceID != testDeviceHost {
		t.Fatalf("initial lease.granted event = %#v, want fence=1 device=%s", ev0, testDeviceHost)
	}

	// Step 2: Host renews over the tunnel every 15s (twice: at +15s and +30s) via RunRenewer.
	renewCtx, cancelRenew := context.WithCancel(ctx)
	renewDone := make(chan error, 1)
	go func() {
		renewDone <- env.mgr.RunRenewer(renewCtx, testBotAtlas, testDeviceHost, initial.Lease.Fence)
	}()

	waitClockWaiters(t, env.clock, 1)
	env.clock.Advance(15 * time.Second)
	waitClockWaiters(t, env.clock, 1)
	env.clock.Advance(15 * time.Second)
	waitClockWaiters(t, env.clock, 1)

	cur, active, err := env.mgr.Current(ctx, testBotAtlas)
	if err != nil || !active {
		t.Fatalf("expected active host lease after 2 renewals, got cur=%+v active=%v err=%v", cur, active, err)
	}
	if cur.Fence != 1 || !cur.ExpiresAt.Equal(env.clock.Now().Add(45*time.Second)) {
		t.Fatalf("after 2 renewals at +30s, lease=%+v want fence=1 expiresAt=%s", cur, env.clock.Now().Add(45*time.Second))
	}

	// Step 3: Host disconnects and stops renewing.
	cancelRenew()
	if err := <-renewDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("RunRenewer exit = %v, want context.Canceled", err)
	}

	// Start WatchFailover on the companion; verify it waits until 45s elapse.
	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()
	watchCh := make(chan lease.GrantResult, 1)
	watchErrCh := make(chan error, 1)
	go func() {
		res, wErr := env.mgr.WatchFailover(watchCtx, lease.FailoverCandidate{
			BotID:             testBotAtlas,
			CompanionDeviceID: testDeviceComp,
			ComputerID:        testComputerID,
		})
		if wErr != nil {
			watchErrCh <- wErr
			return
		}
		watchCh <- res
	}()

	// At 44s without renewal, host still owns the lease and companion cannot take over.
	// Wait for WatchFailover to arm its timer (there may still be 1 unconsumed waiter
	// from the canceled RunRenewer whose deadline is T+45s, so WaitForWaiters >= 2).
	waitClockWaiters(t, env.clock, 2)
	env.clock.Advance(44 * time.Second)

	if _, took, fErr := env.mgr.FailoverIfExpired(ctx, lease.FailoverCandidate{
		BotID:             testBotAtlas,
		CompanionDeviceID: testDeviceComp,
		ComputerID:        testComputerID,
	}); fErr != nil || took {
		t.Fatalf("FailoverIfExpired at 44s: took=%v err=%v, want false/nil", took, fErr)
	}
	select {
	case unexpected := <-watchCh:
		t.Fatalf("WatchFailover took over prematurely at 44s: %+v", unexpected)
	default:
	}

	// Step 4: Final 1s passes (total 45s since last renewal) -> companion takes over with fence + 1.
	env.clock.Advance(1 * time.Second)

	var takeover lease.GrantResult
	select {
	case takeover = <-watchCh:
	case wErr := <-watchErrCh:
		t.Fatalf("WatchFailover returned error: %v", wErr)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for WatchFailover takeover at 45s")
	}

	if !takeover.Takeover {
		t.Fatalf("expected Takeover=true")
	}
	if takeover.Reason != lease.TakeoverReasonExpiry {
		t.Fatalf("takeover Reason = %q, want %q", takeover.Reason, lease.TakeoverReasonExpiry)
	}
	if takeover.PreviousDeviceID != testDeviceHost {
		t.Fatalf("PreviousDeviceID = %q, want %q", takeover.PreviousDeviceID, testDeviceHost)
	}
	if takeover.Lease.DeviceID != testDeviceComp || takeover.Lease.Fence != 2 {
		t.Fatalf("takeover Lease = %+v, want device=%s fence=2", takeover.Lease, testDeviceComp)
	}
	if takeover.ActivateCommand == nil {
		t.Fatalf("expected ActivateCommand to be populated on takeover")
	}

	// Verify bot.activate command was durably enqueued to the companion.
	cmds := env.commands.List(testAccountAcme, testDeviceComp)
	if len(cmds) != 1 {
		t.Fatalf("expected 1 enqueued command for companion, got %d", len(cmds))
	}
	actCmd := decodeActivateCommand(t, cmds[0])
	if actCmd.BotID != testBotAtlas || actCmd.DeviceID != testDeviceComp || actCmd.Fence != 2 || actCmd.ComputerID != testComputerID || actCmd.Reason != lease.TakeoverReasonExpiry {
		t.Fatalf("bot.activate command payload = %+v, unexpected fields", actCmd)
	}

	// Verify canonical lease.granted and bot.activate envelopes on the bus.
	envLG, evLG := waitBusEnvelope(t, grantedSub)
	lg, ok := evLG.(*gen.LeaseGrantedEvent)
	if !ok || envLG.Fence != 2 || lg.Fence != 2 || lg.DeviceID != testDeviceComp || lg.PreviousDeviceID != testDeviceHost {
		t.Fatalf("takeover lease.granted = env:%+v ev:%#v", envLG, evLG)
	}
	envBA, evBA := waitBusEnvelope(t, activateSub)
	ba, ok := evBA.(*gen.BotActivateEvent)
	if !ok || envBA.Fence != 2 || ba.Fence != 2 || ba.DeviceID != testDeviceComp || ba.ComputerID != testComputerID || ba.Reason != lease.TakeoverReasonExpiry {
		t.Fatalf("takeover bot.activate = env:%+v ev:%#v", envBA, evBA)
	}
}

// TestAC2_HostReconnectRefusedUntilReleaseOrPin verifies HA-LEASE AC-2:
// Given the host reconnects while the companion holds an active lease,
// the host is refused (ErrLeaseHeld) and its stale fence is rejected
// (ErrStaleFence) until the companion releases or the user explicitly pins.
func TestAC2_HostReconnectRefusedUntilReleaseOrPin(t *testing.T) {
	env := newFakeEnv(t, nil)
	ctx := ports.WithAccount(context.Background(), testAccountAcme)

	// Host gets fence=1, stops renewing for 45s, companion takes over with fence=2.
	hostInitial, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
	if err != nil {
		t.Fatalf("initial host Grant: %v", err)
	}
	env.clock.Advance(45 * time.Second)
	compTakeover, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceComp, lease.GrantOptions{ComputerID: testComputerID})
	if err != nil {
		t.Fatalf("companion takeover Grant: %v", err)
	}
	if compTakeover.Lease.Fence != 2 || !compTakeover.Takeover {
		t.Fatalf("companion takeover = %+v, want fence=2 takeover=true", compTakeover)
	}

	// Host reconnects 10s later while companion actively holds fence=2.
	env.clock.Advance(10 * time.Second)

	// 1) Host asking for Grant MUST be refused without stealing the lease.
	_, err = env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
	if !errors.Is(err, lease.ErrLeaseHeld) || !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("reconnecting host Grant err = %v, want ErrLeaseHeld / ErrConflict", err)
	}
	var heldErr *lease.LeaseHeldError
	if !errors.As(err, &heldErr) || heldErr.HolderDeviceID != testDeviceComp || heldErr.Fence != 2 {
		t.Fatalf("LeaseHeldError = %#v, want holder=%s fence=2", heldErr, testDeviceComp)
	}

	// 2) Host attempting Renew or state write with its stale fence=1 MUST be rejected.
	_, err = env.mgr.Renew(ctx, testBotAtlas, testDeviceHost, hostInitial.Lease.Fence)
	if !errors.Is(err, lease.ErrStaleFence) || !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("host stale Renew err = %v, want ErrStaleFence", err)
	}
	_, err = env.mgr.ValidateFence(ctx, testBotAtlas, testDeviceHost, hostInitial.Lease.Fence)
	if !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("host stale ValidateFence err = %v, want ErrStaleFence", err)
	}

	// 3) Host attempting Release with stale fence=1 MUST also be rejected.
	if err := env.mgr.Release(ctx, testBotAtlas, testDeviceHost, hostInitial.Lease.Fence); !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("host stale Release err = %v, want ErrStaleFence", err)
	}

	// 4) Companion still holds fence=2 and can validate/renew normally.
	if _, err := env.mgr.ValidateFence(ctx, testBotAtlas, testDeviceComp, 2); err != nil {
		t.Fatalf("companion ValidateFence(2): %v", err)
	}
	renewedComp, err := env.mgr.Renew(ctx, testBotAtlas, testDeviceComp, 2)
	if err != nil || renewedComp.Fence != 2 {
		t.Fatalf("companion Renew(2): lease=%+v err=%v", renewedComp, err)
	}

	// 5) Companion voluntarily releases fence=2 -> host can now re-acquire with fence=3.
	if err := env.mgr.Release(ctx, testBotAtlas, testDeviceComp, 2); err != nil {
		t.Fatalf("companion Release(2): %v", err)
	}
	if _, active, err := env.mgr.Current(ctx, testBotAtlas); err != nil || active {
		t.Fatalf("after Release, Current should be inactive; active=%v err=%v", active, err)
	}
	if _, err := env.mgr.ValidateFence(ctx, testBotAtlas, testDeviceComp, 2); !errors.Is(err, lease.ErrLeaseExpired) || !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("companion ValidateFence after Release = %v, want ErrLeaseExpired/ErrStaleFence", err)
	}

	handBack, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
	if err != nil {
		t.Fatalf("host Grant after companion Release: %v", err)
	}
	if !handBack.Takeover || handBack.Reason != lease.TakeoverReasonRelease || handBack.Lease.Fence != 3 || handBack.PreviousDeviceID != testDeviceComp {
		t.Fatalf("host handBack = %+v, want takeover reason=release fence=3 prev=%s", handBack, testDeviceComp)
	}
	hostCmds := env.commands.List(testAccountAcme, testDeviceHost)
	if len(hostCmds) != 1 {
		t.Fatalf("expected 1 bot.activate command for host on hand-back, got %d", len(hostCmds))
	}
	if act := decodeActivateCommand(t, hostCmds[0]); act.Fence != 3 || act.Reason != lease.TakeoverReasonRelease {
		t.Fatalf("host hand-back command = %+v, want fence=3 reason=release", act)
	}

	// 6) Companion cannot grab back while host holds fence=3, UNLESS user explicitly pins.
	if _, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceComp); !errors.Is(err, lease.ErrLeaseHeld) {
		t.Fatalf("companion Grant while host active = %v, want ErrLeaseHeld", err)
	}
	pinComp, err := env.mgr.Pin(ctx, testBotAtlas, testDeviceComp, lease.GrantOptions{ComputerID: testComputerID})
	if err != nil {
		t.Fatalf("user Pin to companion: %v", err)
	}
	if !pinComp.Takeover || pinComp.Reason != lease.TakeoverReasonPin || pinComp.Lease.Fence != 4 || pinComp.PreviousDeviceID != testDeviceHost {
		t.Fatalf("pinComp = %+v, want takeover reason=pin fence=4 prev=%s", pinComp, testDeviceHost)
	}

	// User explicitly pins back to host while companion holds active fence=4 -> fence=5.
	pinHost, err := env.mgr.Pin(ctx, testBotAtlas, testDeviceHost)
	if err != nil {
		t.Fatalf("user Pin back to host: %v", err)
	}
	if !pinHost.Takeover || pinHost.Reason != lease.TakeoverReasonPin || pinHost.Lease.Fence != 5 || pinHost.PreviousDeviceID != testDeviceComp {
		t.Fatalf("pinHost = %+v, want takeover reason=pin fence=5 prev=%s", pinHost, testDeviceComp)
	}

	// Companion's superseded fence=4 is immediately rejected.
	if _, err := env.mgr.Renew(ctx, testBotAtlas, testDeviceComp, 4); !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("companion Renew with superseded fence=4: %v, want ErrStaleFence", err)
	}
	if _, err := env.mgr.ValidateFence(ctx, testBotAtlas, testDeviceComp, 4); !errors.Is(err, lease.ErrStaleFence) {
		t.Fatalf("companion ValidateFence with superseded fence=4: %v, want ErrStaleFence", err)
	}
}

// TestAC3_OtelLeaseTakeoversCounter verifies HA-LEASE AC-3:
// After running expiry, release, and pin takeovers, hugo.lease.takeovers is
// emitted with service.version == buildinfo.FullVersion() (make version),
// allowed attribute reason only (zero entity IDs), passes scripts/stack/otel_assert.py,
// and emits structured ha.ha_lease logs with real trace_id and span_id.
func TestAC3_OtelLeaseTakeoversCounter(t *testing.T) {
	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	spanExp := tracetest.NewInMemoryExporter()
	var logBuf syncBuffer
	var warnBuf syncBuffer

	tel, err := telemetry.Setup(ctx, "hugo-cloud-api",
		telemetry.WithEndpoint(""),
		telemetry.WithDisableRetry(),
		telemetry.WithWarningWriter(&warnBuf),
		telemetry.WithEnvironment("local"),
		telemetry.WithMetricReader(reader),
		telemetry.WithSpanExporter(spanExp),
		telemetry.WithLogWriter(&logBuf),
		telemetry.WithSetGlobal(false),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	defer func() { _ = tel.Shutdown(ctx) }()

	env := newFakeEnv(t, func(cfg *lease.Config) {
		cfg.Telemetry = tel
	})
	acctCtx := ports.WithAccount(ctx, testAccountAcme)

	// Run one full lifecycle covering expiry, release, and pin takeovers + one refusal.
	if _, err := env.mgr.Grant(acctCtx, testBotAtlas, testDeviceHost); err != nil {
		t.Fatalf("Grant host: %v", err)
	}
	env.clock.Advance(45 * time.Second)
	compRes, err := env.mgr.Grant(acctCtx, testBotAtlas, testDeviceComp, lease.GrantOptions{ComputerID: testComputerID})
	if err != nil {
		t.Fatalf("Grant companion expiry takeover: %v", err)
	}
	if _, err := env.mgr.Grant(acctCtx, testBotAtlas, testDeviceHost); !errors.Is(err, lease.ErrLeaseHeld) {
		t.Fatalf("expected ErrLeaseHeld on host reconnect, got %v", err)
	}
	if err := env.mgr.Release(acctCtx, testBotAtlas, testDeviceComp, compRes.Lease.Fence); err != nil {
		t.Fatalf("Release companion: %v", err)
	}
	if _, err := env.mgr.Grant(acctCtx, testBotAtlas, testDeviceHost); err != nil {
		t.Fatalf("Grant host release hand-back: %v", err)
	}
	if _, err := env.mgr.Pin(acctCtx, testBotAtlas, testDeviceComp, lease.GrantOptions{ComputerID: testComputerID}); err != nil {
		t.Fatalf("Pin companion: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}

	expectedVersion := buildinfo.FullVersion()
	resAttrs := map[string]string{}
	for _, kv := range rm.Resource.Attributes() {
		resAttrs[string(kv.Key)] = kv.Value.Emit()
	}
	if resAttrs["service.name"] != "hugo-cloud-api" {
		t.Fatalf("service.name = %q, want hugo-cloud-api", resAttrs["service.name"])
	}
	if resAttrs["service.version"] != expectedVersion {
		t.Fatalf("service.version = %q, want %q", resAttrs["service.version"], expectedVersion)
	}

	forbiddenIDs := map[string]bool{
		"account_id": true, "user_id": true, "bot_id": true,
		"run_id": true, "conversation_id": true, "device_id": true,
	}

	reasonCounts := map[string]int64{}
	var foundMetric bool
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricLeaseTakeovers {
				continue
			}
			foundMetric = true
			if m.Unit != "1" {
				t.Fatalf("metric %s unit = %q, want 1", m.Name, m.Unit)
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("metric %s expected monotonic Int64 Sum, got %T", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				iter := dp.Attributes.Iter()
				var reason string
				for iter.Next() {
					k := string(iter.Attribute().Key)
					if forbiddenIDs[k] {
						t.Fatalf("metric %s carries forbidden ID attribute %q", m.Name, k)
					}
					if k != "reason" {
						t.Fatalf("metric %s carries unexpected attribute %q", m.Name, k)
					}
					reason = iter.Attribute().Value.Emit()
				}
				reasonCounts[reason] += dp.Value
			}
		}
	}
	if !foundMetric {
		t.Fatalf("missing required counter %s", telemetry.MetricLeaseTakeovers)
	}
	for _, wantReason := range []string{lease.TakeoverReasonExpiry, lease.TakeoverReasonRelease, lease.TakeoverReasonPin} {
		if reasonCounts[wantReason] != 1 {
			t.Fatalf("hugo.lease.takeovers{reason=%q} = %d, want 1 (all=%v)", wantReason, reasonCounts[wantReason], reasonCounts)
		}
	}

	// Verify real spans were recorded by the OTel TracerProvider.
	if spans := spanExp.GetSpans(); len(spans) == 0 {
		t.Fatalf("expected OTel lease spans to be recorded")
	}

	// Verify structured ha.ha_lease log lines carry all required fields and trace correlation.
	var logCount int
	outcomes := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if rec["msg"] != "ha.ha_lease" {
			continue
		}
		logCount++
		for _, field := range []string{"ts", "level", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
			if _, ok := rec[field]; !ok {
				t.Fatalf("ha.ha_lease log missing field %q: %s", field, line)
			}
		}
		if tid, _ := rec["trace_id"].(string); len(tid) != 32 {
			t.Fatalf("ha.ha_lease log missing 32-hex trace_id: %s", line)
		}
		if sid, _ := rec["span_id"].(string); len(sid) != 16 {
			t.Fatalf("ha.ha_lease log missing 16-hex span_id: %s", line)
		}
		if rec["version"] != expectedVersion {
			t.Fatalf("ha.ha_lease log version = %v, want %q", rec["version"], expectedVersion)
		}
		if out, ok := rec["outcome"].(string); ok {
			outcomes[out] = true
		}
	}
	if logCount == 0 {
		t.Fatalf("expected ha.ha_lease structured log entries")
	}
	for _, want := range []string{"granted", "takeover_expiry", "refused_held", "released", "takeover_release", "takeover_pin"} {
		if !outcomes[want] {
			t.Fatalf("expected ha.ha_lease outcome %q in logs; saw %v", want, outcomes)
		}
	}

	// Validate OTLP file-exporter JSONL format against scripts/stack/otel_assert.py.
	verifyWithOtelAssert(t, &rm, expectedVersion)
}

// TestAC4_ConcurrencyFencingIsolationAndStoreIntegration verifies HA-LEASE AC-4:
// - Single-holder guarantee under concurrent Grant contenders (-race)
// - Strictly monotonic fencing across expiry, release, same-device re-acquire, and pin
// - Stale-fence write rejection, revoked device refusal, and tenant isolation
// - Transactional rollback when bot.activate enqueue fails
// - End-to-end integration with real SQLite devices.Store (BotLeaseRepo + CommandRepo + Tx)
func TestAC4_ConcurrencyFencingIsolationAndStoreIntegration(t *testing.T) {
	t.Run("concurrent_contenders_single_holder", func(t *testing.T) {
		env := newFakeEnv(t, nil)
		ctx := ports.WithAccount(context.Background(), testAccountAcme)

		const contenders = 16
		start := make(chan struct{})
		var (
			wg      sync.WaitGroup
			winners atomic.Int32
			held    atomic.Int32
			mu      sync.Mutex
			wonDev  string
		)
		for i := 0; i < contenders; i++ {
			devID := "dev-contender-" + string(rune('a'+i))
			wg.Add(1)
			go func(deviceID string) {
				defer wg.Done()
				<-start
				res, err := env.mgr.Grant(ctx, testBotAtlas, deviceID)
				if err == nil {
					winners.Add(1)
					mu.Lock()
					wonDev = res.Lease.DeviceID
					mu.Unlock()
					return
				}
				if errors.Is(err, lease.ErrLeaseHeld) {
					held.Add(1)
					return
				}
				t.Errorf("unexpected Grant error for %s: %v", deviceID, err)
			}(devID)
		}
		close(start)
		wg.Wait()

		if winners.Load() != 1 {
			t.Fatalf("expected exactly 1 winner on unclaimed bot, got %d", winners.Load())
		}
		if held.Load() != contenders-1 {
			t.Fatalf("expected %d ErrLeaseHeld losers, got %d", contenders-1, held.Load())
		}

		// Now expire the lease and race contenders again -> exactly 1 takeover with fence=2.
		env.clock.Advance(45 * time.Second)
		start2 := make(chan struct{})
		var winners2 atomic.Int32
		var winFence int64
		for i := 0; i < contenders; i++ {
			devID := "dev-contender-" + string(rune('a'+i))
			if devID == wonDev {
				continue
			}
			wg.Add(1)
			go func(deviceID string) {
				defer wg.Done()
				<-start2
				res, err := env.mgr.Grant(ctx, testBotAtlas, deviceID)
				if err == nil {
					winners2.Add(1)
					mu.Lock()
					winFence = res.Lease.Fence
					mu.Unlock()
					return
				}
				if !errors.Is(err, lease.ErrLeaseHeld) {
					t.Errorf("unexpected takeover error for %s: %v", deviceID, err)
				}
			}(devID)
		}
		close(start2)
		wg.Wait()

		if winners2.Load() != 1 || winFence != 2 {
			t.Fatalf("expected 1 expiry takeover winner with fence=2, got winners=%d fence=%d", winners2.Load(), winFence)
		}
	})

	t.Run("monotonic_fencing_and_stale_fence_rejection", func(t *testing.T) {
		env := newFakeEnv(t, nil)
		ctx := ports.WithAccount(context.Background(), testAccountAcme)

		// Missing account rejected.
		if _, err := env.mgr.Grant(context.Background(), testBotAtlas, testDeviceHost); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing account Grant err = %v, want ErrMissingAccount", err)
		}
		if _, err := env.mgr.ValidateFence(context.Background(), testBotAtlas, testDeviceHost, 1); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing account ValidateFence err = %v, want ErrMissingAccount", err)
		}

		// Non-positive fence rejected.
		if _, err := env.mgr.ValidateFence(ctx, testBotAtlas, testDeviceHost, 0); !errors.Is(err, lease.ErrStaleFence) {
			t.Fatalf("ValidateFence(0) = %v, want ErrStaleFence", err)
		}

		// Sequence: Grant(host)->1, active re-Grant(host)->1 (idempotent), expire,
		// re-Grant(host)->2 (strictly monotonic!), Release(host,2), Grant(host)->3,
		// Pin(comp)->4, Pin(comp) while active->4 (idempotent), expire, Pin(comp)->5.
		r1, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
		if err != nil || r1.Lease.Fence != 1 {
			t.Fatalf("r1 = %+v, err=%v", r1, err)
		}
		r1Same, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
		if err != nil || r1Same.Lease.Fence != 1 || r1Same.Takeover {
			t.Fatalf("idempotent active Grant = %+v, err=%v", r1Same, err)
		}

		env.clock.Advance(45 * time.Second)
		if _, err := env.mgr.ValidateFence(ctx, testBotAtlas, testDeviceHost, 1); !errors.Is(err, lease.ErrLeaseExpired) || !errors.Is(err, lease.ErrStaleFence) {
			t.Fatalf("ValidateFence after expiry = %v, want ErrLeaseExpired", err)
		}
		r2, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
		if err != nil || r2.Lease.Fence != 2 {
			t.Fatalf("same-device re-Grant after expiry = %+v, err=%v (want fence=2)", r2, err)
		}

		if err := env.mgr.Release(ctx, testBotAtlas, testDeviceHost, 2); err != nil {
			t.Fatalf("Release(2): %v", err)
		}
		r3, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
		if err != nil || r3.Lease.Fence != 3 {
			t.Fatalf("same-device re-Grant after release = %+v, err=%v (want fence=3)", r3, err)
		}

		r4, err := env.mgr.Pin(ctx, testBotAtlas, testDeviceComp)
		if err != nil || r4.Lease.Fence != 4 || !r4.Takeover {
			t.Fatalf("Pin(comp) = %+v, err=%v (want fence=4 takeover=true)", r4, err)
		}
		r4Idem, err := env.mgr.Pin(ctx, testBotAtlas, testDeviceComp)
		if err != nil || r4Idem.Lease.Fence != 4 || r4Idem.Takeover {
			t.Fatalf("idempotent Pin(comp) = %+v, err=%v", r4Idem, err)
		}

		env.clock.Advance(45 * time.Second)
		r5, err := env.mgr.Pin(ctx, testBotAtlas, testDeviceComp)
		if err != nil || r5.Lease.Fence != 5 {
			t.Fatalf("expired Pin(comp) = %+v, err=%v (want fence=5)", r5, err)
		}

		// Cross-tenant isolation: another account cannot read, validate, or renew acme's bot.
		otherCtx := ports.WithAccount(context.Background(), testAccountOther)
		if _, active, err := env.mgr.Current(otherCtx, testBotAtlas); err != nil || active {
			t.Fatalf("other tenant Current = active:%v err:%v, want false/nil", active, err)
		}
		if _, err := env.mgr.Get(otherCtx, testBotAtlas); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("other tenant Get = %v, want ErrNotFound", err)
		}
		if _, err := env.mgr.ValidateFence(otherCtx, testBotAtlas, testDeviceComp, 5); !errors.Is(err, lease.ErrStaleFence) {
			t.Fatalf("other tenant ValidateFence = %v, want ErrStaleFence", err)
		}
	})

	t.Run("sqlite_store_integration_revocation_and_tx_rollback", func(t *testing.T) {
		clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		store := openSQLiteTestStore(t, clock)
		seedSQLiteDevice(t, store, testAccountAcme, testDeviceHost, devices.DeviceKindDesktop)
		seedSQLiteDevice(t, store, testAccountAcme, testDeviceComp, devices.DeviceKindCompanion)
		seedSQLiteDevice(t, store, testAccountAcme, testDevicePeer, devices.DeviceKindDesktop)

		bus := fakes.NewMemoryBus(clock)
		mgr, err := lease.NewManager(lease.Config{
			Repo:     store.BotLeases,
			Tx:       store.Tx,
			Commands: lease.NewCommandAdapter(store.Commands),
			Devices:  store.Devices,
			Bus:      bus,
			Clock:    clock,
		})
		if err != nil {
			t.Fatalf("NewManager(sqlite): %v", err)
		}

		ctx := ports.WithAccount(context.Background(), testAccountAcme)

		// 1) Host grants fence=1 and renews at +15s.
		g1, err := mgr.Grant(ctx, testBotAtlas, testDeviceHost)
		if err != nil || g1.Lease.Fence != 1 {
			t.Fatalf("sqlite host Grant: res=%+v err=%v", g1, err)
		}
		clock.Advance(15 * time.Second)
		if _, err := mgr.Renew(ctx, testBotAtlas, testDeviceHost, 1); err != nil {
			t.Fatalf("sqlite host Renew: %v", err)
		}

		// 2) After 45s without renew, companion takes over via FailoverIfExpired -> fence=2 + durable SQLite bot.activate.
		clock.Advance(45 * time.Second)
		fRes, took, err := mgr.FailoverIfExpired(ctx, lease.FailoverCandidate{
			BotID:             testBotAtlas,
			CompanionDeviceID: testDeviceComp,
			ComputerID:        testComputerID,
		})
		if err != nil || !took || fRes.Lease.Fence != 2 || fRes.Reason != lease.TakeoverReasonExpiry {
			t.Fatalf("sqlite FailoverIfExpired: res=%+v took=%v err=%v", fRes, took, err)
		}

		// Confirm bot.activate command is persisted in SQLite commands table.
		pending, err := store.Commands.ListPending(ctx, testDeviceComp, 10)
		if err != nil || len(pending) != 1 {
			t.Fatalf("sqlite pending commands = %+v err=%v, want 1", pending, err)
		}
		if act := decodeActivateCommand(t, pending[0].ToPortCommand()); act.Fence != 2 || act.DeviceID != testDeviceComp || act.Reason != lease.TakeoverReasonExpiry {
			t.Fatalf("sqlite bot.activate = %+v", act)
		}

		// 3) Reconnecting host is refused while companion holds fence=2.
		if _, err := mgr.Grant(ctx, testBotAtlas, testDeviceHost); !errors.Is(err, lease.ErrLeaseHeld) {
			t.Fatalf("sqlite host reconnect Grant = %v, want ErrLeaseHeld", err)
		}

		// 4) Companion releases -> host acquires fence=3 (never resets to 1).
		if err := mgr.Release(ctx, testBotAtlas, testDeviceComp, 2); err != nil {
			t.Fatalf("sqlite companion Release: %v", err)
		}
		storedAfterRel, err := mgr.Get(ctx, testBotAtlas)
		if err != nil || !storedAfterRel.IsReleased() || storedAfterRel.Fence != 2 {
			t.Fatalf("sqlite Get after Release = %+v err=%v", storedAfterRel, err)
		}
		hb, err := mgr.Grant(ctx, testBotAtlas, testDeviceHost)
		if err != nil || hb.Lease.Fence != 3 || hb.Reason != lease.TakeoverReasonRelease || !hb.Takeover {
			t.Fatalf("sqlite host Grant after release = %+v err=%v", hb, err)
		}

		// 5) Revoked device cannot Grant, Renew, ValidateFence, or be Pinned.
		if err := store.Devices.Revoke(ctx, testDevicePeer, clock.Now()); err != nil {
			t.Fatalf("Revoke peer: %v", err)
		}
		if _, err := mgr.Pin(ctx, testBotAtlas, testDevicePeer); !errors.Is(err, lease.ErrDeviceRevoked) {
			t.Fatalf("Pin revoked device = %v, want ErrDeviceRevoked", err)
		}
		if err := store.Devices.Revoke(ctx, testDeviceHost, clock.Now()); err != nil {
			t.Fatalf("Revoke host: %v", err)
		}
		if _, err := mgr.Renew(ctx, testBotAtlas, testDeviceHost, 3); !errors.Is(err, lease.ErrDeviceRevoked) {
			t.Fatalf("Renew revoked host = %v, want ErrDeviceRevoked", err)
		}
		if _, err := mgr.ValidateFence(ctx, testBotAtlas, testDeviceHost, 3); !errors.Is(err, lease.ErrDeviceRevoked) {
			t.Fatalf("ValidateFence revoked host = %v, want ErrDeviceRevoked", err)
		}

		// 6) Transactional rollback: if Commands.Enqueue fails during Pin, bot_leases stays at fence=3 (host).
		boom := errors.New("command log unavailable")
		failingMgr, err := lease.NewManager(lease.Config{
			Repo:     store.BotLeases,
			Tx:       store.Tx,
			Commands: failingCommands{err: boom},
			Devices:  store.Devices,
			Clock:    clock,
		})
		if err != nil {
			t.Fatalf("NewManager(failing commands): %v", err)
		}
		if _, err := failingMgr.Pin(ctx, testBotAtlas, testDeviceComp); !errors.Is(err, boom) {
			t.Fatalf("Pin with failing Commands = %v, want %v", err, boom)
		}
		afterRollback, err := mgr.Get(ctx, testBotAtlas)
		if err != nil || afterRollback.DeviceID != testDeviceHost || afterRollback.Fence != 3 {
			t.Fatalf("expected bot_leases rollback to host/fence=3, got %+v err=%v", afterRollback, err)
		}

		// 7) Same-device re-acquire on SQLite after expiry strictly increments fence.
		clock.Advance(45 * time.Second)
		takeComp, err := mgr.Grant(ctx, testBotAtlas, testDeviceComp)
		if err != nil || takeComp.Lease.Fence != 4 {
			t.Fatalf("companion Grant after revoked host expiry = %+v err=%v", takeComp, err)
		}
		clock.Advance(45 * time.Second)
		sameCompAgain, err := mgr.Grant(ctx, testBotAtlas, testDeviceComp)
		if err != nil || sameCompAgain.Lease.Fence != 5 {
			t.Fatalf("same-device re-Grant on SQLite after expiry = %+v err=%v (want fence=5)", sameCompAgain, err)
		}
	})

	t.Run("watch_failover_rearms_on_renew_and_renewer_exits_on_pin", func(t *testing.T) {
		env := newFakeEnv(t, nil)
		ctx := ports.WithAccount(context.Background(), testAccountAcme)

		g1, err := env.mgr.Grant(ctx, testBotAtlas, testDeviceHost)
		if err != nil {
			t.Fatalf("Grant host: %v", err)
		}

		// Start WatchFailover while host is active and still renewing.
		watchCtx, cancelWatch := context.WithCancel(ctx)
		defer cancelWatch()
		watchResCh := make(chan lease.GrantResult, 1)
		watchErrCh := make(chan error, 1)
		go func() {
			res, wErr := env.mgr.WatchFailover(watchCtx, lease.FailoverCandidate{
				BotID:             testBotAtlas,
				CompanionDeviceID: testDeviceComp,
				ComputerID:        testComputerID,
			})
			if wErr != nil {
				watchErrCh <- wErr
				return
			}
			watchResCh <- res
		}()

		// WatchFailover arms timer at T+45s. Host renews at T+30s -> new expiry is T+75s.
		waitClockWaiters(t, env.clock, 1)
		env.clock.Advance(30 * time.Second)
		if _, err := env.mgr.Renew(ctx, testBotAtlas, testDeviceHost, g1.Lease.Fence); err != nil {
			t.Fatalf("host Renew at +30s: %v", err)
		}

		// Advance to T+45s (original deadline) -> WatchFailover MUST re-arm to T+75s, NOT take over!
		env.clock.Advance(15 * time.Second)
		waitClockWaiters(t, env.clock, 1)
		select {
		case res := <-watchResCh:
			t.Fatalf("WatchFailover took over prematurely after host renewed: %+v", res)
		default:
		}

		// Advance remaining 30s to T+75s without another renew -> takeover fires at fence=2.
		env.clock.Advance(30 * time.Second)
		select {
		case res := <-watchResCh:
			if !res.Takeover || res.Lease.Fence != 2 || res.Lease.DeviceID != testDeviceComp {
				t.Fatalf("re-armed WatchFailover res = %+v, want takeover fence=2 companion", res)
			}
		case wErr := <-watchErrCh:
			t.Fatalf("WatchFailover error: %v", wErr)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for re-armed WatchFailover")
		}

		// Start RunRenewer for companion (fence=2); user Pin to host must cause RunRenewer to stop with ErrStaleFence.
		renewErrCh := make(chan error, 1)
		go func() {
			renewErrCh <- env.mgr.RunRenewer(ctx, testBotAtlas, testDeviceComp, 2)
		}()
		waitClockWaiters(t, env.clock, 1)
		if _, err := env.mgr.Pin(ctx, testBotAtlas, testDeviceHost); err != nil {
			t.Fatalf("Pin to host: %v", err)
		}
		env.clock.Advance(15 * time.Second)
		select {
		case rErr := <-renewErrCh:
			if !errors.Is(rErr, lease.ErrStaleFence) {
				t.Fatalf("RunRenewer after Pin err = %v, want ErrStaleFence", rErr)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for RunRenewer to exit with ErrStaleFence")
		}
	})

	t.Run("config_and_error_validation", func(t *testing.T) {
		env := newFakeEnv(t, nil)
		if _, err := lease.NewManager(lease.Config{Commands: env.commands}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("missing Repo err = %v, want ErrInvalidInput", err)
		}
		if _, err := lease.NewManager(lease.Config{Repo: env.repo}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("missing Commands err = %v, want ErrInvalidInput", err)
		}
		if _, err := lease.NewManager(lease.Config{Repo: env.repo, Commands: env.commands, RenewInterval: 50 * time.Second, TTL: 45 * time.Second}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("RenewInterval >= TTL err = %v, want ErrInvalidInput", err)
		}
		if _, err := lease.NewManager(lease.Config{Repo: env.repo, Commands: env.commands, RenewInterval: -1 * time.Second}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("negative RenewInterval err = %v, want ErrInvalidInput", err)
		}
		if _, err := lease.NewManager(lease.Config{Repo: env.repo, Commands: env.commands, TTL: -1 * time.Second}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("negative TTL err = %v, want ErrInvalidInput", err)
		}

		// Verify structured error strings and error chains.
		held := &lease.LeaseHeldError{BotID: testBotAtlas, HolderDeviceID: testDeviceComp, Fence: 2, ExpiresAt: env.clock.Now()}
		if !errors.Is(held, lease.ErrLeaseHeld) || !strings.Contains(held.Error(), testDeviceComp) {
			t.Fatalf("LeaseHeldError = %q", held.Error())
		}
		stale := &lease.StaleFenceError{BotID: testBotAtlas, PresentedFence: 1, CurrentFence: 2, HolderDeviceID: testDeviceComp}
		if !errors.Is(stale, lease.ErrStaleFence) || !strings.Contains(stale.Error(), "presented fence 1") {
			t.Fatalf("StaleFenceError = %q", stale.Error())
		}
		expired := &lease.LeaseExpiredError{BotID: testBotAtlas, PresentedFence: 2, ExpiredAt: env.clock.Now()}
		if !errors.Is(expired, lease.ErrLeaseExpired) || !errors.Is(expired, lease.ErrStaleFence) || !strings.Contains(expired.Error(), "expired") {
			t.Fatalf("LeaseExpiredError = %q", expired.Error())
		}
	})
}

func verifyWithOtelAssert(t *testing.T, rm *metricdata.ResourceMetrics, expectedVersion string) {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	assertScript := filepath.Join(repoRoot, "scripts", "stack", "otel_assert.py")
	specPath := filepath.Join(repoRoot, "docs", "spec", "OBSERVABILITY.md")
	if _, err := os.Stat(assertScript); err != nil {
		t.Fatalf("otel_assert.py not found at %s", assertScript)
	}
	pythonBin, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 not installed: %v", err)
	}

	otelDir := t.TempDir()
	otlpJSON := encodeResourceMetricsAsOTLPJSON(rm)
	if err := os.WriteFile(filepath.Join(otelDir, "metrics.jsonl"), append(otlpJSON, '\n'), 0o600); err != nil {
		t.Fatalf("write metrics.jsonl: %v", err)
	}

	cmd := exec.Command(pythonBin, assertScript,
		"--dir", otelDir,
		"--spec", specPath,
		"--expected-version", expectedVersion,
		"--require", telemetry.MetricLeaseTakeovers,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("otel_assert.py failed: %v\noutput:\n%s", err, string(out))
	}
}

func encodeResourceMetricsAsOTLPJSON(rm *metricdata.ResourceMetrics) []byte {
	encodeAttrs := func(kvs []attribute.KeyValue) []map[string]any {
		out := make([]map[string]any, 0, len(kvs))
		for _, kv := range kvs {
			out = append(out, map[string]any{
				"key":   string(kv.Key),
				"value": map[string]any{"stringValue": kv.Value.Emit()},
			})
		}
		return out
	}

	scopeMetrics := make([]map[string]any, 0, len(rm.ScopeMetrics))
	for _, sm := range rm.ScopeMetrics {
		metrics := make([]map[string]any, 0, len(sm.Metrics))
		for _, m := range sm.Metrics {
			entry := map[string]any{
				"name":        m.Name,
				"description": m.Description,
				"unit":        m.Unit,
			}
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				dps := make([]map[string]any, 0, len(sum.DataPoints))
				for _, dp := range sum.DataPoints {
					dps = append(dps, map[string]any{
						"attributes": encodeAttrs(dp.Attributes.ToSlice()),
						"asInt":      dp.Value,
					})
				}
				entry["sum"] = map[string]any{
					"isMonotonic": sum.IsMonotonic,
					"dataPoints":  dps,
				}
			}
			metrics = append(metrics, entry)
		}
		scopeMetrics = append(scopeMetrics, map[string]any{
			"scope":   map[string]any{"name": sm.Scope.Name},
			"metrics": metrics,
		})
	}

	doc := map[string]any{
		"resourceMetrics": []map[string]any{
			{
				"resource": map[string]any{
					"attributes": encodeAttrs(rm.Resource.Attributes()),
				},
				"scopeMetrics": scopeMetrics,
			},
		},
	}
	b, _ := json.Marshal(doc)
	return b
}
