package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/store/computers"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcctAcme   = "01J0ACCT00000000000000ACME"
	testAcctGlobex = "01J0ACCT0000000000000GLOBX"
	testBotAtlas   = "01J0BOT00000000000000ATLAS"
	testBotNova    = "01J0BOT000000000000000NOVA"
	testHostDev    = "01J0DEV000000000000000HOST"
	testCompDev    = "01J0DEV000000000000000COMP"
	testCompID     = "01J0CMP0000000000000000001"
	testRoutineID  = "01J0ROUT000000000000000001"
	testRoutineID2 = "01J0ROUT000000000000000002"
	testTriggerID  = "01J0TRIG000000000000000001"
	testTriggerID2 = "01J0TRIG000000000000000002"
)

// Compile-time check proving *lifecycle.Manager satisfies CompanionWaker directly.
var _ CompanionWaker = (*lifecycle.Manager)(nil)

// memoryRunStore implements RunStore over pkg/ports/core/fakes for unit tests.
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

type fakeComputerProvider struct {
	mu         sync.Mutex
	id         string
	states     map[string]ports.State
	startCalls int
	endpoint   ports.Endpoint
}

func newFakeComputerProvider(id string) *fakeComputerProvider {
	return &fakeComputerProvider{
		id:     id,
		states: make(map[string]ports.State),
		endpoint: ports.Endpoint{
			URL: "https://comp-1.fake.local",
		},
	}
}

func (p *fakeComputerProvider) ID() string { return p.id }

func (p *fakeComputerProvider) Describe() ports.ProviderDescriptor {
	return ports.ProviderDescriptor{
		ID:           p.id,
		Label:        "Fake Provider",
		Capabilities: ports.Capabilities{Pause: true},
	}
}

func (p *fakeComputerProvider) Create(_ context.Context, spec ports.Spec) (*ports.Ref, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ref := &ports.Ref{Provider: p.id, ProviderRef: "ref-" + spec.ComputerID, Region: spec.Region}
	p.states[ref.ProviderRef] = ports.StateRunning
	return ref, nil
}

func (p *fakeComputerProvider) Start(_ context.Context, ref ports.Ref) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startCalls++
	p.states[ref.ProviderRef] = ports.StateRunning
	return nil
}

func (p *fakeComputerProvider) Stop(_ context.Context, ref ports.Ref) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.states[ref.ProviderRef] = ports.StatePaused
	return nil
}

func (p *fakeComputerProvider) Destroy(_ context.Context, ref ports.Ref) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.states[ref.ProviderRef] = ports.StateGone
	return nil
}

func (p *fakeComputerProvider) State(_ context.Context, ref ports.Ref) (ports.State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.states[ref.ProviderRef]
	if !ok {
		return ports.StateGone, nil
	}
	return st, nil
}

func (p *fakeComputerProvider) Endpoint(_ context.Context, _ ports.Ref) (ports.Endpoint, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.endpoint, nil
}

func (p *fakeComputerProvider) StartCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.startCalls
}

func decodeRoutineFireCommand(t *testing.T, cmd ports.Command) RoutineFireCommand {
	t.Helper()
	var out RoutineFireCommand
	if err := json.Unmarshal(cmd.Payload, &out); err != nil {
		t.Fatalf("unmarshal routine.fire payload: %v", err)
	}
	return out
}

// TestAC1_WeekdayScheduleEnqueuesRoutineFireForLeaseHolder verifies RTN-SCHED-CLOUD AC-1:
// Given a weekday 08:00 America/New_York routine, when the fake clock passes it,
// then one `routine.fire` command is enqueued for the lease holder.
// Also exercises IANA DST transitions, sleeping companion wake via lifecycle.Manager,
// leader election across replicas, and bus-driven reload on routine change.
func TestAC1_WeekdayScheduleEnqueuesRoutineFireForLeaseHolder(t *testing.T) {
	t.Run("Weekday0800NewYorkFiresViaRunLoopAndSkipsWeekend", func(t *testing.T) {
		ny, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Fatalf("load America/New_York: %v", err)
		}

		// Start Friday 2026-12-11 08:05 EST (after Friday's 08:00 fire).
		// Saturday 12-12 and Sunday 12-13 must NOT fire; Monday 12-14 08:00 EST (13:00 UTC) MUST fire once.
		start := time.Date(2026, 12, 11, 8, 5, 0, 0, ny)
		clock := fakes.NewFakeClock(start)
		runs := newMemoryRunStore()
		cmds := fakes.NewMemoryCommands(clock)
		bus := fakes.NewMemoryBus(clock)

		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)
		firedSub, err := bus.Subscribe(acmeCtx, EventTopicRoutineFired)
		if err != nil {
			t.Fatalf("subscribe routine.fired: %v", err)
		}
		defer func() { _ = firedSub.Unsubscribe() }()

		routine := fire.Routine{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Name:      "morning-brief",
			Enabled:   true,
			Version:   1,
			Triggers: []fire.Trigger{{
				ID:        testTriggerID,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID,
				Kind:      fire.TriggerSchedule,
				Spec:      json.RawMessage(`{"cron":"0 8 * * 1-5","tz":"America/New_York"}`),
			}},
		}

		leases := LeaseResolverFunc(func(_ context.Context, botID string) (LeaseHolder, error) {
			if botID != testBotAtlas {
				return LeaseHolder{}, ErrNoLeaseHolder
			}
			return LeaseHolder{
				BotID:      testBotAtlas,
				AccountID:  testAcctAcme,
				DeviceID:   testHostDev,
				Fence:      7,
				ExpiresAt:  clock.Now().Add(time.Minute),
				DeviceKind: "host",
				Reachable:  true,
			}, nil
		})

		disp, err := NewDispatcher(DispatcherConfig{
			Runs:     runs,
			Leases:   leases,
			Commands: cmds,
			Bus:      bus,
			Clock:    clock,
		})
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}

		sched, err := NewScheduler(SchedulerConfig{
			Source: RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Dispatcher:          disp,
			Clock:               clock,
			Bus:                 bus,
			LeaderRenewInterval: time.Hour,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}

		runCtx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- sched.Run(runCtx)
		}()

		waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer waitCancel()
		if err := clock.WaitForWaiters(waitCtx, 1); err != nil {
			t.Fatalf("scheduler never registered clock waiter: %v", err)
		}

		// Saturday and Sunday 08:00 America/New_York must enqueue zero commands.
		clock.Set(time.Date(2026, 12, 12, 8, 5, 0, 0, ny))
		if err := clock.WaitForWaiters(waitCtx, 1); err != nil {
			t.Fatalf("waiter after Saturday advance: %v", err)
		}
		clock.Set(time.Date(2026, 12, 13, 8, 5, 0, 0, ny))
		if err := clock.WaitForWaiters(waitCtx, 1); err != nil {
			t.Fatalf("waiter after Sunday advance: %v", err)
		}
		if got := cmds.List(testAcctAcme, testHostDev); len(got) != 0 {
			t.Fatalf("weekend commands: want 0, got %d", len(got))
		}

		// Monday 2026-12-14 08:00 America/New_York (13:00 UTC) must enqueue exactly one routine.fire command.
		mon0800 := time.Date(2026, 12, 14, 8, 0, 0, 0, ny)
		clock.Set(mon0800)

		var firedMsg ports.BusMessage
		select {
		case firedMsg = <-firedSub.Messages():
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for routine.fired event on Monday 08:00 America/New_York")
		}

		// Advance 30s within the same minute -> must NOT enqueue a second command.
		clock.Advance(30 * time.Second)
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("sched.Run exited with unexpected error: %v", err)
		}

		enqueued := cmds.List(testAcctAcme, testHostDev)
		if len(enqueued) != 1 {
			t.Fatalf("enqueued commands for lease holder: want 1, got %d", len(enqueued))
		}
		cmd := enqueued[0]
		if cmd.Type != CommandTypeRoutineFire {
			t.Fatalf("command type: want %q, got %q", CommandTypeRoutineFire, cmd.Type)
		}
		if cmd.DeviceID != testHostDev {
			t.Fatalf("command device_id: want %q, got %q", testHostDev, cmd.DeviceID)
		}

		wantFireID := fire.FireID(testRoutineID, testTriggerID, mon0800, "")
		payload := decodeRoutineFireCommand(t, cmd)
		if payload.FireID != wantFireID {
			t.Fatalf("command fire_id: want %q, got %q", wantFireID, payload.FireID)
		}
		if payload.RoutineID != testRoutineID || payload.TriggerID != testTriggerID || payload.BotID != testBotAtlas {
			t.Fatalf("command ids mismatch: %+v", payload)
		}
		if payload.Fence != 7 {
			t.Fatalf("command fence: want 7, got %d", payload.Fence)
		}
		if payload.Late {
			t.Fatalf("on-time fire should have Late=false, got %+v", payload)
		}
		if !payload.ScheduledAt.Equal(mon0800.UTC()) {
			t.Fatalf("scheduled_at: want %s, got %s", mon0800.UTC(), payload.ScheduledAt)
		}

		storedRun, err := runs.Get(acmeCtx, wantFireID)
		if err != nil {
			t.Fatalf("runs.Get: %v", err)
		}
		if storedRun.Status != fire.StatusDispatched {
			t.Fatalf("routine_runs status: want %q, got %q", fire.StatusDispatched, storedRun.Status)
		}
		if storedRun.DeviceID == nil || *storedRun.DeviceID != testHostDev {
			t.Fatalf("routine_runs device_id: want %q, got %v", testHostDev, storedRun.DeviceID)
		}

		env, ev, err := gen.DecodeEventEnvelope(firedMsg.Payload)
		if err != nil {
			t.Fatalf("DecodeEventEnvelope(routine.fired): %v", err)
		}
		if env.Type != EventTopicRoutineFired || env.AccountID != testAcctAcme || env.Fence != 7 {
			t.Fatalf("unexpected routine.fired envelope: %+v", env)
		}
		firedEv, ok := ev.(*gen.RoutineFiredEvent)
		if !ok || firedEv.FireID != wantFireID || firedEv.Status != string(fire.StatusDispatched) {
			t.Fatalf("unexpected routine.fired payload: %#v", ev)
		}
	})

	t.Run("WakesSleepingCompanionViaLifecycleManagerBeforeEnqueue", func(t *testing.T) {
		clock := fakes.NewFakeClock(time.Date(2026, 12, 14, 12, 59, 0, 0, time.UTC))
		runs := newMemoryRunStore()
		cmds := fakes.NewMemoryCommands(clock)
		bus := fakes.NewMemoryBus(clock)

		provider := newFakeComputerProvider("fly")
		providerRef := "fly-mach-001"
		provider.states[providerRef] = ports.StatePaused

		compRepo := fakes.NewMemoryRepo[computers.Computer](
			func(c computers.Computer) string { return c.ID },
		)
		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)
		compDevID := testCompDev
		if err := compRepo.Put(acmeCtx, computers.Computer{
			ID:          testCompID,
			AccountID:   testAcctAcme,
			Name:        "atlas-companion",
			Provider:    "fly",
			ProviderRef: &providerRef,
			Size:        "small",
			State:       string(ports.StatePaused),
			Role:        "companion",
			DeviceID:    &compDevID,
		}); err != nil {
			t.Fatalf("seed computer: %v", err)
		}

		mgr, err := lifecycle.NewManager(lifecycle.Config{
			Providers: []ports.Provider{provider},
			Repo:      compRepo,
			Bus:       bus,
			Clock:     clock,
		})
		if err != nil {
			t.Fatalf("lifecycle.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		var order []string
		waker := CompanionWakerFunc(func(ctx context.Context, computerID string) (ports.Endpoint, error) {
			order = append(order, "wake:"+computerID)
			return mgr.Wake(ctx, computerID)
		})
		enqWrapper := commandsRecorder{
			inner: cmds,
			onEnqueue: func(deviceID, cmdType string) {
				order = append(order, "enqueue:"+deviceID+":"+cmdType)
			},
		}

		disp, err := NewDispatcher(DispatcherConfig{
			Runs:     runs,
			Commands: enqWrapper,
			Waker:    waker,
			Bus:      bus,
			Clock:    clock,
			Leases: LeaseResolverFunc(func(_ context.Context, _ string) (LeaseHolder, error) {
				return LeaseHolder{
					BotID:      testBotAtlas,
					AccountID:  testAcctAcme,
					DeviceID:   testCompDev,
					Fence:      3,
					ExpiresAt:  clock.Now().Add(time.Minute),
					DeviceKind: "companion",
					ComputerID: testCompID,
					Reachable:  true,
					Sleeping:   true,
				}, nil
			}),
		})
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}

		res, err := disp.Fire(acmeCtx, DispatchRequest{
			Routine: fire.Routine{
				ID:        testRoutineID,
				AccountID: testAcctAcme,
				BotID:     testBotAtlas,
				Enabled:   true,
			},
			Trigger: fire.Trigger{
				ID:        testTriggerID,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID,
				Kind:      fire.TriggerSchedule,
			},
			ScheduledAt: time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("disp.Fire: %v", err)
		}
		if !res.Claimed || !res.Dispatched || !res.WokeCompanion {
			t.Fatalf("expected Claimed=true Dispatched=true WokeCompanion=true, got %+v", res)
		}
		if provider.StartCount() != 1 {
			t.Fatalf("provider.Start calls: want 1, got %d", provider.StartCount())
		}
		if !slices.Equal(order, []string{"wake:" + testCompID, "enqueue:" + testCompDev + ":routine.fire"}) {
			t.Fatalf("wake must precede enqueue: got %v", order)
		}
		updatedComp, err := compRepo.Get(acmeCtx, testCompID)
		if err != nil {
			t.Fatalf("compRepo.Get: %v", err)
		}
		if updatedComp.State != string(ports.StateRunning) {
			t.Fatalf("companion state after wake: want running, got %q", updatedComp.State)
		}
	})

	t.Run("LeaderElectionAndReloadOnRoutineChange", func(t *testing.T) {
		clock := fakes.NewFakeClock(time.Date(2026, 12, 14, 12, 55, 0, 0, time.UTC))
		elector := NewMemoryLeaderElector(clock)
		runs := newMemoryRunStore()
		cmds := fakes.NewMemoryCommands(clock)
		bus := fakes.NewMemoryBus(clock)

		var srcMu sync.Mutex
		activeRoutines := []fire.Routine{{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        testTriggerID,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID,
				Kind:      fire.TriggerSchedule,
				Spec:      json.RawMessage(`{"cron":"0 13 * * *","tz":"UTC"}`),
			}},
		}}
		source := RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
			srcMu.Lock()
			defer srcMu.Unlock()
			return slices.Clone(activeRoutines), nil
		})
		leases := LeaseResolverFunc(func(_ context.Context, _ string) (LeaseHolder, error) {
			return LeaseHolder{
				BotID:     testBotAtlas,
				AccountID: testAcctAcme,
				DeviceID:  testHostDev,
				Fence:     1,
				Reachable: true,
			}, nil
		})
		disp, err := NewDispatcher(DispatcherConfig{
			Runs:     runs,
			Leases:   leases,
			Commands: cmds,
			Clock:    clock,
		})
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}

		s1, err := NewScheduler(SchedulerConfig{
			Source:     source,
			Dispatcher: disp,
			Elector:    elector,
			HolderID:   "replica-1",
			LeaderTTL:  30 * time.Second,
			Clock:      clock,
			Bus:        bus,
		})
		if err != nil {
			t.Fatalf("NewScheduler s1: %v", err)
		}
		s2, err := NewScheduler(SchedulerConfig{
			Source:     source,
			Dispatcher: disp,
			Elector:    elector,
			HolderID:   "replica-2",
			LeaderTTL:  30 * time.Second,
			Clock:      clock,
			Bus:        bus,
		})
		if err != nil {
			t.Fatalf("NewScheduler s2: %v", err)
		}

		ctx := context.Background()
		if err := s1.Reload(ctx); err != nil {
			t.Fatalf("s1.Reload: %v", err)
		}
		if err := s2.Reload(ctx); err != nil {
			t.Fatalf("s2.Reload: %v", err)
		}

		// replica-1 acquires leadership; replica-2 stays standby.
		if _, err := s1.Tick(ctx); err != nil {
			t.Fatalf("s1.Tick: %v", err)
		}
		if _, err := s2.Tick(ctx); err != nil {
			t.Fatalf("s2.Tick: %v", err)
		}
		if !s1.IsLeader() || s2.IsLeader() || elector.Holder() != "replica-1" {
			t.Fatalf("unexpected leadership: s1=%v s2=%v holder=%q", s1.IsLeader(), s2.IsLeader(), elector.Holder())
		}

		// Advance past 13:00 UTC -> replica-2 still standby (fires nothing); replica-1 fires once.
		clock.Set(time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC))
		// Renew replica-1 lease right before replica-2 ticks (simulate heartbeat).
		if _, err := s1.Tick(ctx); err != nil {
			t.Fatalf("s1.Tick 13:00: %v", err)
		}
		if res2, err := s2.Tick(ctx); err != nil || len(res2) != 0 {
			t.Fatalf("standby replica-2 should not fire: res=%+v err=%v", res2, err)
		}
		if got := cmds.List(testAcctAcme, testHostDev); len(got) != 1 {
			t.Fatalf("commands after 13:00: want 1, got %d", len(got))
		}

		// Let replica-1's leadership lease expire (35s > 30s TTL) -> replica-2 takes over.
		// Even though replica-2's watermark was 12:55, ClaimFire deduplicates 13:00 (still 1 command total).
		clock.Advance(35 * time.Second)
		if _, err := s2.Tick(ctx); err != nil {
			t.Fatalf("s2.Tick takeover: %v", err)
		}
		if !s2.IsLeader() || elector.Holder() != "replica-2" {
			t.Fatalf("expected replica-2 takeover, got s2=%v holder=%q", s2.IsLeader(), elector.Holder())
		}
		if got := cmds.List(testAcctAcme, testHostDev); len(got) != 1 {
			t.Fatalf("takeover must not duplicate 13:00 fire: want 1, got %d", len(got))
		}

		// Live reload on routine change via ports.Bus: replace schedule with a `once` trigger at 13:10 UTC.
		runCtx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- s2.Run(runCtx) }()

		waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer waitCancel()
		if err := clock.WaitForWaiters(waitCtx, 1); err != nil {
			t.Fatalf("s2.Run waiter: %v", err)
		}

		srcMu.Lock()
		activeRoutines = []fire.Routine{{
			ID:        testRoutineID2,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        testTriggerID2,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID2,
				Kind:      fire.TriggerOnce,
				Spec:      json.RawMessage(`{"at":"2026-12-14T13:10:00Z"}`),
			}},
		}}
		srcMu.Unlock()

		if err := bus.Publish(ctx, EventTopicRoutineChanged, []byte(`{"routine_id":"`+testRoutineID2+`"}`)); err != nil {
			t.Fatalf("bus.Publish routine.changed: %v", err)
		}

		// Advance clock to 13:10 UTC -> newly reloaded `once` trigger fires.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if s2.EntryCount() == 1 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		clock.Set(time.Date(2026, 12, 14, 13, 10, 0, 0, time.UTC))

		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if len(cmds.List(testAcctAcme, testHostDev)) == 2 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		<-done

		allCmds := cmds.List(testAcctAcme, testHostDev)
		if len(allCmds) != 2 {
			t.Fatalf("commands after reload + once fire: want 2, got %d", len(allCmds))
		}
		oncePayload := decodeRoutineFireCommand(t, allCmds[1])
		if oncePayload.RoutineID != testRoutineID2 || oncePayload.TriggerKind != fire.TriggerOnce {
			t.Fatalf("unexpected reloaded once command: %+v", oncePayload)
		}
	})

	t.Run("IANATimeZonesDSTAndFractionalOffsets", func(t *testing.T) {
		ny, _ := time.LoadLocation("America/New_York")

		// Summer EDT (UTC-4): 08:00 America/New_York on Monday 2026-07-06 == 12:00 UTC.
		sched, err := ParseScheduleSpec(json.RawMessage(`{"cron":"0 8 * * 1-5","tz":"America/New_York"}`))
		if err != nil {
			t.Fatalf("ParseScheduleSpec NY: %v", err)
		}
		nextSummer, ok := sched.Next(time.Date(2026, 7, 6, 11, 55, 0, 0, time.UTC))
		if !ok || !nextSummer.Equal(time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC)) {
			t.Fatalf("summer EDT fire: want 2026-07-06T12:00:00Z, got %v (ok=%v)", nextSummer, ok)
		}

		// DST Fall-Back on Sunday 2026-11-01 in America/New_York: 01:30 repeats (05:30Z EDT & 06:30Z EST).
		// Must fire ONCE at 05:30Z and skip 06:30Z.
		fallbackSched, err := ParseScheduleSpec(json.RawMessage(`{"cron":"30 1 * * *","tz":"America/New_York"}`))
		if err != nil {
			t.Fatalf("ParseScheduleSpec fallback: %v", err)
		}
		first, ok := fallbackSched.Next(time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC))
		if !ok || !first.Equal(time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)) {
			t.Fatalf("fall-back first fire: want 05:30Z, got %v (ok=%v)", first, ok)
		}
		second, ok := fallbackSched.Next(first)
		wantNextDay := time.Date(2026, 11, 2, 1, 30, 0, 0, ny).UTC()
		if !ok || !second.Equal(wantNextDay) {
			t.Fatalf("fall-back must skip repeated 06:30Z and jump to next day %s, got %v", wantNextDay, second)
		}

		// Month boundary check: 15 0 1 3 * starting Feb 28 23:30 UTC must land on Mar 1 00:15 UTC.
		marSched, err := ParseScheduleSpec(json.RawMessage(`{"cron":"15 0 1 3 *","tz":"UTC"}`))
		if err != nil {
			t.Fatalf("ParseScheduleSpec march: %v", err)
		}
		marHit, ok := marSched.Next(time.Date(2026, 2, 28, 23, 30, 0, 0, time.UTC))
		if !ok || !marHit.Equal(time.Date(2026, 3, 1, 0, 15, 0, 0, time.UTC)) {
			t.Fatalf("month boundary: want 2026-03-01T00:15:00Z, got %v (ok=%v)", marHit, ok)
		}

		// Fractional-hour TZ: Asia/Kathmandu (+05:45), 08:00 local == 02:15 UTC.
		ktmSched, err := ParseScheduleSpec(json.RawMessage(`{"cron":"0 8 * * *","tz":"Asia/Kathmandu"}`))
		if err != nil {
			t.Fatalf("ParseScheduleSpec Kathmandu: %v", err)
		}
		ktmHit, ok := ktmSched.Next(time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC))
		if !ok || !ktmHit.Equal(time.Date(2026, 12, 14, 2, 15, 0, 0, time.UTC)) {
			t.Fatalf("Asia/Kathmandu 08:00: want 02:15Z, got %v (ok=%v)", ktmHit, ok)
		}
	})
}

// TestAC2_UnreachableBeyondWindowRecordedSkippedLateAndReported verifies RTN-SCHED-CLOUD AC-2
// and deliverable 4 (fake clock: fire, offline then late within window, beyond window):
//   - Offline 30m (within 1h schedule window) -> reconnect dispatches late.
//   - Offline 2h (beyond 1h schedule window) -> reconnect records `skipped_late`,
//     reports it (Bus + LateReporter), and does NOT enqueue/run.
//   - `once` trigger 24h window: offline 12h runs late; offline 25h is `skipped_late`.
func TestAC2_UnreachableBeyondWindowRecordedSkippedLateAndReported(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")

	t.Run("ScheduleOfflineBeyondOneHourWindowRecordedSkippedLateAndReported", func(t *testing.T) {
		clock := fakes.NewFakeClock(time.Date(2026, 12, 14, 7, 55, 0, 0, ny))
		runs := newMemoryRunStore()
		cmds := fakes.NewMemoryCommands(clock)
		bus := fakes.NewMemoryBus(clock)

		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)
		finSub, err := bus.Subscribe(acmeCtx, EventTopicRoutineRunFinished)
		if err != nil {
			t.Fatalf("subscribe routine.run.finished: %v", err)
		}
		defer func() { _ = finSub.Unsubscribe() }()

		var reachable atomic.Bool
		reachable.Store(false)

		var reports []SkippedLateReport
		disp, err := NewDispatcher(DispatcherConfig{
			Runs:     runs,
			Commands: cmds,
			Bus:      bus,
			Clock:    clock,
			Leases: LeaseResolverFunc(func(_ context.Context, _ string) (LeaseHolder, error) {
				if !reachable.Load() {
					return LeaseHolder{}, ErrNoLeaseHolder
				}
				return LeaseHolder{
					BotID:     testBotAtlas,
					AccountID: testAcctAcme,
					DeviceID:  testHostDev,
					Fence:     4,
					Reachable: true,
				}, nil
			}),
			LateReporter: LateReporterFunc(func(_ context.Context, r SkippedLateReport) error {
				reports = append(reports, r)
				return nil
			}),
		})
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}

		routine := fire.Routine{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Name:      "morning-brief",
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        testTriggerID,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID,
				Kind:      fire.TriggerSchedule,
				Spec:      json.RawMessage(`{"cron":"0 8 * * 1-5","tz":"America/New_York"}`),
			}},
		}

		sched, err := NewScheduler(SchedulerConfig{
			Source: RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Dispatcher: disp,
			Clock:      clock,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}
		if err := sched.Reload(context.Background()); err != nil {
			t.Fatalf("Reload: %v", err)
		}

		// 08:00 America/New_York passes while no device is reachable -> fire stays pending.
		scheduledAt := time.Date(2026, 12, 14, 8, 0, 0, 0, ny)
		clock.Set(scheduledAt)
		tickRes, err := sched.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick at 08:00: %v", err)
		}
		if len(tickRes) != 1 || tickRes[0].Status != fire.StatusPending || tickRes[0].Dispatched {
			t.Fatalf("offline fire should stay pending: got %+v", tickRes)
		}
		if got := cmds.List(testAcctAcme, testHostDev); len(got) != 0 {
			t.Fatalf("offline fire must enqueue 0 commands: got %d", len(got))
		}

		// Two hours pass with no device reachable, then device reconnects at 10:00 America/New_York.
		clock.Advance(2 * time.Hour)
		reachable.Store(true)

		recRes, err := sched.HandleDeviceReconnect(acmeCtx, testBotAtlas)
		if err != nil {
			t.Fatalf("HandleDeviceReconnect: %v", err)
		}
		if len(recRes) != 1 {
			t.Fatalf("reconcile results: want 1, got %d", len(recRes))
		}
		if recRes[0].Status != fire.StatusSkippedLate || recRes[0].Dispatched || !recRes[0].Reported {
			t.Fatalf("beyond-window reconnect: want skipped_late + reported + !dispatched, got %+v", recRes[0])
		}
		if got := cmds.List(testAcctAcme, testHostDev); len(got) != 0 {
			t.Fatalf("skipped_late must NOT enqueue routine.fire: got %d commands", len(got))
		}

		wantFireID := fire.FireID(testRoutineID, testTriggerID, scheduledAt, "")
		stored, err := runs.Get(acmeCtx, wantFireID)
		if err != nil {
			t.Fatalf("runs.Get: %v", err)
		}
		if stored.Status != fire.StatusSkippedLate {
			t.Fatalf("stored routine_runs status: want %q, got %q", fire.StatusSkippedLate, stored.Status)
		}

		if len(reports) != 1 {
			t.Fatalf("LateReporter calls: want 1, got %d", len(reports))
		}
		if reports[0].FireID != wantFireID || reports[0].Lateness != 2*time.Hour || reports[0].Window != time.Hour {
			t.Fatalf("unexpected SkippedLateReport: %+v", reports[0])
		}

		select {
		case msg := <-finSub.Messages():
			env, ev, err := gen.DecodeEventEnvelope(msg.Payload)
			if err != nil {
				t.Fatalf("DecodeEventEnvelope: %v", err)
			}
			fin, ok := ev.(*gen.RoutineRunFinishedEvent)
			if !ok || env.Type != EventTopicRoutineRunFinished || fin.Status != string(fire.StatusSkippedLate) || fin.FireID != wantFireID {
				t.Fatalf("unexpected skipped_late event: env=%+v ev=%#v", env, ev)
			}
		case <-time.After(time.Second):
			t.Fatal("expected routine.run.finished skipped_late event on Bus")
		}

		// Reconnecting again is idempotent (already terminal skipped_late).
		recAgain, err := sched.HandleDeviceReconnect(acmeCtx, testBotAtlas)
		if err != nil || len(recAgain) != 0 {
			t.Fatalf("second reconnect should be no-op: res=%+v err=%v", recAgain, err)
		}
	})

	t.Run("ScheduleOfflineThenLateWithinWindowRunsOnReconnect", func(t *testing.T) {
		clock := fakes.NewFakeClock(time.Date(2026, 12, 14, 7, 55, 0, 0, ny))
		runs := newMemoryRunStore()
		cmds := fakes.NewMemoryCommands(clock)
		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)

		var reachable atomic.Bool
		reachable.Store(false)

		disp, err := NewDispatcher(DispatcherConfig{
			Runs:     runs,
			Commands: cmds,
			Clock:    clock,
			Leases: LeaseResolverFunc(func(_ context.Context, _ string) (LeaseHolder, error) {
				if !reachable.Load() {
					return LeaseHolder{}, ErrNoLeaseHolder
				}
				return LeaseHolder{
					BotID:     testBotAtlas,
					AccountID: testAcctAcme,
					DeviceID:  testHostDev,
					Fence:     9,
					Reachable: true,
				}, nil
			}),
		})
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}

		routine := fire.Routine{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        testTriggerID,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID,
				Kind:      fire.TriggerSchedule,
				Spec:      json.RawMessage(`{"cron":"0 8 * * 1-5","tz":"America/New_York"}`),
			}},
		}
		sched, err := NewScheduler(SchedulerConfig{
			Source: RoutineSourceFunc(func(_ context.Context) ([]fire.Routine, error) {
				return []fire.Routine{routine}, nil
			}),
			Dispatcher: disp,
			Clock:      clock,
		})
		if err != nil {
			t.Fatalf("NewScheduler: %v", err)
		}
		if err := sched.Reload(context.Background()); err != nil {
			t.Fatalf("Reload: %v", err)
		}

		// Fire at 08:00 while offline -> stays pending.
		scheduledAt := time.Date(2026, 12, 14, 8, 0, 0, 0, ny)
		clock.Set(scheduledAt)
		if _, err := sched.Tick(context.Background()); err != nil {
			t.Fatalf("Tick: %v", err)
		}

		// Reconnect 30 minutes later (within 1h schedule window) -> runs late!
		clock.Advance(30 * time.Minute)
		reachable.Store(true)

		recRes, err := sched.HandleDeviceReconnect(acmeCtx, testBotAtlas)
		if err != nil {
			t.Fatalf("HandleDeviceReconnect: %v", err)
		}
		if len(recRes) != 1 || !recRes[0].Dispatched || recRes[0].Status != fire.StatusDispatched {
			t.Fatalf("within-window reconnect: want Dispatched, got %+v", recRes)
		}

		enqueued := cmds.List(testAcctAcme, testHostDev)
		if len(enqueued) != 1 {
			t.Fatalf("commands after within-window reconnect: want 1, got %d", len(enqueued))
		}
		payload := decodeRoutineFireCommand(t, enqueued[0])
		if !payload.Late || payload.LatenessSeconds != 1800 {
			t.Fatalf("expected Late=true LatenessSeconds=1800, got %+v", payload)
		}
	})

	t.Run("OnceTrigger24HourWindowWithinAndBeyond", func(t *testing.T) {
		base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
		clock := fakes.NewFakeClock(base.Add(-5 * time.Minute))
		runs := newMemoryRunStore()
		cmds := fakes.NewMemoryCommands(clock)
		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)

		var reachable atomic.Bool
		var skipped []SkippedLateReport
		disp, err := NewDispatcher(DispatcherConfig{
			Runs:     runs,
			Commands: cmds,
			Clock:    clock,
			Leases: LeaseResolverFunc(func(_ context.Context, _ string) (LeaseHolder, error) {
				if !reachable.Load() {
					return LeaseHolder{}, ErrNoLeaseHolder
				}
				return LeaseHolder{
					BotID:     testBotAtlas,
					AccountID: testAcctAcme,
					DeviceID:  testHostDev,
					Fence:     2,
					Reachable: true,
				}, nil
			}),
			LateReporter: LateReporterFunc(func(_ context.Context, r SkippedLateReport) error {
				skipped = append(skipped, r)
				return nil
			}),
		})
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}

		r1 := fire.Routine{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        testTriggerID,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID,
				Kind:      fire.TriggerOnce,
				Spec:      json.RawMessage(`{"at":"2026-12-14T10:00:00Z"}`),
			}},
		}
		r2 := fire.Routine{
			ID:        testRoutineID2,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        testTriggerID2,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID2,
				Kind:      fire.TriggerOnce,
				Spec:      json.RawMessage(`{"at":"2026-12-14T10:00:00Z"}`),
			}},
		}

		// Claim r1 offline at 10:00Z, reconnect 12h later (within 24h) -> dispatched late.
		clock.Set(base)
		if _, err := disp.Fire(acmeCtx, DispatchRequest{Routine: r1, Trigger: r1.Triggers[0], ScheduledAt: base}); err != nil {
			t.Fatalf("r1 offline fire: %v", err)
		}
		clock.Advance(12 * time.Hour)
		reachable.Store(true)
		lookup := RoutineLookupFunc(func(_ context.Context, id string) (fire.Routine, bool, error) {
			if id == r1.ID {
				return r1, true, nil
			}
			if id == r2.ID {
				return r2, true, nil
			}
			return fire.Routine{}, false, nil
		})
		res1, err := disp.ReconcilePending(acmeCtx, testBotAtlas, lookup)
		if err != nil || len(res1) != 1 || !res1[0].Dispatched {
			t.Fatalf("once 12h late should dispatch: res=%+v err=%v", res1, err)
		}

		// Direct catch-up for r2 at +25h (beyond 24h) -> skipped_late, not dispatched.
		clock.Set(base.Add(25 * time.Hour))
		res2, err := disp.Fire(acmeCtx, DispatchRequest{Routine: r2, Trigger: r2.Triggers[0], ScheduledAt: base})
		if err != nil {
			t.Fatalf("r2 beyond-24h fire: %v", err)
		}
		if res2.Status != fire.StatusSkippedLate || res2.Dispatched || !res2.Reported {
			t.Fatalf("once 25h late should be skipped_late: got %+v", res2)
		}
		if len(skipped) != 1 || skipped[0].Window != 24*time.Hour {
			t.Fatalf("expected 1 once skipped_late report with 24h window, got %+v", skipped)
		}
		if got := cmds.List(testAcctAcme, testHostDev); len(got) != 1 {
			t.Fatalf("only r1 should be enqueued: want 1, got %d", len(got))
		}
	})
}

// TestAC3_OTelRoutineFireMetricsWithServiceVersion verifies RTN-SCHED-CLOUD AC-3:
// After one pass of the flow, OTel exports `hugo.routine.fires` (counter, 1) and
// `hugo.routine.fire.lateness` (histogram, s) with `service.version` equal to
// buildinfo.FullVersion() (`make version`) and zero entity IDs in metric labels.
func TestAC3_OTelRoutineFireMetricsWithServiceVersion(t *testing.T) {
	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	providers, err := telemetry.Setup(
		ctx,
		"hugo-cloud-scheduler",
		telemetry.WithEnvironment("local"),
		telemetry.WithMetricReader(reader),
		telemetry.WithLogWriter(&bytes.Buffer{}),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	defer func() { _ = providers.Shutdown(ctx) }()

	base := time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC)
	clock := fakes.NewFakeClock(base)
	runs := newMemoryRunStore()
	cmds := fakes.NewMemoryCommands(clock)
	acmeCtx := ports.WithAccount(ctx, testAcctAcme)

	disp, err := NewDispatcher(DispatcherConfig{
		Runs:     runs,
		Commands: cmds,
		Clock:    clock,
		Meter:    providers.MeterProvider.Meter("hugo.routines.cloud"),
		Logger:   providers.Logger,
		Leases: LeaseResolverFunc(func(_ context.Context, _ string) (LeaseHolder, error) {
			return LeaseHolder{
				BotID:     testBotAtlas,
				AccountID: testAcctAcme,
				DeviceID:  testHostDev,
				Fence:     1,
				Reachable: true,
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	routine := fire.Routine{
		ID:        testRoutineID,
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		Name:      "morning-brief",
		Enabled:   true,
	}
	schedTrig := fire.Trigger{
		ID:        testTriggerID,
		AccountID: testAcctAcme,
		RoutineID: testRoutineID,
		Kind:      fire.TriggerSchedule,
	}

	// 1. On-time dispatch (0s lateness).
	if _, err := disp.Fire(acmeCtx, DispatchRequest{
		Routine:     routine,
		Trigger:     schedTrig,
		ScheduledAt: base,
	}); err != nil {
		t.Fatalf("on-time Fire: %v", err)
	}

	// 2. Late within window (10m = 600s).
	clock.Set(base.Add(70 * time.Minute))
	if _, err := disp.Fire(acmeCtx, DispatchRequest{
		Routine:     routine,
		Trigger:     schedTrig,
		ScheduledAt: base.Add(60 * time.Minute),
	}); err != nil {
		t.Fatalf("late Fire: %v", err)
	}

	// 3. Beyond window (2h = 7200s -> skipped_late).
	clock.Set(base.Add(4 * time.Hour))
	if _, err := disp.Fire(acmeCtx, DispatchRequest{
		Routine:     routine,
		Trigger:     schedTrig,
		ScheduledAt: base.Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("skipped_late Fire: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}

	// Verify resource service.name and service.version == make version (buildinfo.FullVersion()).
	var gotService, gotVersion string
	for _, kv := range rm.Resource.Attributes() {
		switch kv.Key {
		case "service.name":
			gotService = kv.Value.AsString()
		case "service.version":
			gotVersion = kv.Value.AsString()
		}
	}
	if gotService != "hugo-cloud-scheduler" {
		t.Fatalf("resource service.name: want hugo-cloud-scheduler, got %q", gotService)
	}
	if gotVersion != buildinfo.FullVersion() {
		t.Fatalf("resource service.version: want %q, got %q", buildinfo.FullVersion(), gotVersion)
	}

	forbidden := map[attribute.Key]bool{
		"account_id": true, "user_id": true, "bot_id": true,
		"run_id": true, "conversation_id": true, "device_id": true,
	}

	var sawFires, sawLateness bool
	fireResults := make(map[string]int64)
	var latenessCount uint64

	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case telemetry.MetricRoutineFires:
				sawFires = true
				if m.Unit != "1" {
					t.Errorf("hugo.routine.fires unit: want 1, got %q", m.Unit)
				}
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("hugo.routine.fires data type: got %T", m.Data)
				}
				for _, dp := range sum.DataPoints {
					var resAttr, kindAttr string
					for _, kv := range dp.Attributes.ToSlice() {
						if forbidden[kv.Key] {
							t.Errorf("forbidden entity ID attribute %q on %s", kv.Key, m.Name)
						}
						if kv.Key == "result" {
							resAttr = kv.Value.AsString()
						}
						if kv.Key == "trigger_kind" {
							kindAttr = kv.Value.AsString()
						}
					}
					if kindAttr != string(fire.TriggerSchedule) {
						t.Errorf("unexpected trigger_kind %q", kindAttr)
					}
					fireResults[resAttr] += dp.Value
				}
			case telemetry.MetricRoutineFireLateness:
				sawLateness = true
				if m.Unit != "s" {
					t.Errorf("hugo.routine.fire.lateness unit: want s, got %q", m.Unit)
				}
				hist, ok := m.Data.(metricdata.Histogram[float64])
				if !ok {
					t.Fatalf("hugo.routine.fire.lateness data type: got %T", m.Data)
				}
				for _, dp := range hist.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if forbidden[kv.Key] {
							t.Errorf("forbidden entity ID attribute %q on %s", kv.Key, m.Name)
						}
					}
					latenessCount += dp.Count
				}
			}
		}
	}

	if !sawFires {
		t.Fatalf("missing metric %s", telemetry.MetricRoutineFires)
	}
	if !sawLateness {
		t.Fatalf("missing metric %s", telemetry.MetricRoutineFireLateness)
	}
	for _, wantRes := range []string{"dispatched", "dispatched_late", "skipped_late"} {
		if fireResults[wantRes] != 1 {
			t.Errorf("hugo.routine.fires{result=%q}: want 1, got %d", wantRes, fireResults[wantRes])
		}
	}
	if latenessCount != 3 {
		t.Errorf("hugo.routine.fire.lateness observations: want 3, got %d", latenessCount)
	}
}

// TestAC4_CloudSchedulerProcessHealthAndFleetRegistryParity verifies RTN-SCHED-CLOUD AC-4:
// `hugo-cloud-scheduler` serves /healthz with X-Hugo-Version and X-Hugo-Commit,
// has a fleet-registry row (`health-row-hugo-cloud-scheduler`), and reports
// status UP (`ok`) with version parity MATCH when probed by fleet.Prober.
func TestAC4_CloudSchedulerProcessHealthAndFleetRegistryParity(t *testing.T) {
	ctx := context.Background()

	// Boot the real hugo-cloud scheduler role HTTP handler.
	schedApp, err := app.New(ctx, app.Config{
		Role:        app.RoleScheduler,
		ServiceName: fleet.ServiceCloudScheduler,
		Env:         "local",
	}, app.WithTelemetryOptions(
		telemetry.WithMetricReader(sdkmetric.NewManualReader()),
		telemetry.WithLogWriter(&bytes.Buffer{}),
	))
	if err != nil {
		t.Fatalf("app.New(RoleScheduler): %v", err)
	}
	defer func() { _ = schedApp.Close(ctx) }()

	schedSrv := httptest.NewServer(schedApp.Router)
	defer schedSrv.Close()

	// 1. Direct /healthz check: 200, X-Hugo-Version, X-Hugo-Commit, Cache-Control: no-store.
	resp, err := http.Get(schedSrv.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status: want 200, got %d", resp.StatusCode)
	}
	if gotVer := resp.Header.Get(buildinfo.HeaderVersion); gotVer != buildinfo.FullVersion() {
		t.Fatalf("X-Hugo-Version: want %q, got %q", buildinfo.FullVersion(), gotVer)
	}
	if gotCommit := resp.Header.Get(buildinfo.HeaderCommit); gotCommit != buildinfo.ShortHash() {
		t.Fatalf("X-Hugo-Commit: want %q, got %q", buildinfo.ShortHash(), gotCommit)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(strings.ToLower(cc), "no-store") {
		t.Fatalf("Cache-Control: want no-store, got %q", cc)
	}

	// 2. Verify fleet registry contains hugo-cloud-scheduler and prober reports UP + parity MATCH.
	reg, err := fleet.NewRegistry(fleet.RegistryConfig{
		Env: "local",
		EndpointOverrides: map[string]string{
			fleet.ServiceCloudScheduler: schedSrv.URL,
		},
	})
	if err != nil {
		t.Fatalf("fleet.NewRegistry: %v", err)
	}

	prober := fleet.NewProber(reg, fleet.WithHTTPClient(schedSrv.Client()))
	defer func() { _ = prober.Close(ctx) }()

	report, err := prober.ProbeAll(ctx)
	if err != nil {
		t.Fatalf("prober.ProbeAll: %v", err)
	}

	var found *gen.FleetServiceRow
	for i := range report.Services {
		if report.Services[i].Service == fleet.ServiceCloudScheduler {
			found = &report.Services[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("fleet report missing %q row", fleet.ServiceCloudScheduler)
	}
	if found.Status != fleet.StatusOK {
		t.Fatalf("hugo-cloud-scheduler status: want %q (UP), got %q", fleet.StatusOK, found.Status)
	}
	if !found.VersionMatch {
		t.Fatalf("hugo-cloud-scheduler version parity: want MATCH (VersionMatch=true), got false (version=%q)", found.Version)
	}
	if found.Version != buildinfo.FullVersion() {
		t.Fatalf("hugo-cloud-scheduler reported version: want %q, got %q", buildinfo.FullVersion(), found.Version)
	}
}

// TestAC5_ManualRunNowMorningBriefShowsOneDoneRun verifies RTN-SCHED-CLOUD AC-5:
// Seeded org `acme`, bot `atlas`, routine `morning-brief` run-now fires one
// manual run through the cloud dispatcher, enqueues `routine.fire` for the
// lease holder, and records one run reaching status `done`.
func TestAC5_ManualRunNowMorningBriefShowsOneDoneRun(t *testing.T) {
	now := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	clock := fakes.NewFakeClock(now)
	runs := newMemoryRunStore()
	cmds := fakes.NewMemoryCommands(clock)
	acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)

	disp, err := NewDispatcher(DispatcherConfig{
		Runs:     runs,
		Commands: cmds,
		Clock:    clock,
		Leases: LeaseResolverFunc(func(_ context.Context, botID string) (LeaseHolder, error) {
			if botID != testBotAtlas {
				return LeaseHolder{}, ErrNoLeaseHolder
			}
			return LeaseHolder{
				BotID:     testBotAtlas,
				AccountID: testAcctAcme,
				DeviceID:  testHostDev,
				Fence:     11,
				Reachable: true,
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	morningBrief := fire.Routine{
		ID:        testRoutineID,
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		Name:      "morning-brief",
		Enabled:   true,
	}
	manualTrigger := fire.Trigger{
		ID:        testTriggerID,
		AccountID: testAcctAcme,
		RoutineID: testRoutineID,
		Kind:      fire.TriggerManual,
	}

	res, err := disp.Fire(acmeCtx, DispatchRequest{
		Routine:     morningBrief,
		Trigger:     manualTrigger,
		ScheduledAt: now,
		EventID:     "run-now-001",
	})
	if err != nil {
		t.Fatalf("manual run-now Fire: %v", err)
	}
	if !res.Claimed || !res.Dispatched || res.Status != fire.StatusDispatched {
		t.Fatalf("run-now result: want Claimed+Dispatched, got %+v", res)
	}

	// Simulate bot execution completing the routine run -> status transitions to `done`.
	runID := "01J0RUN0000000000000000001"
	completed := res.Run.Clone()
	completed.Status = fire.StatusDone
	completed.RunID = &runID
	if err := runs.Put(acmeCtx, completed); err != nil {
		t.Fatalf("runs.Put(done): %v", err)
	}

	page, err := runs.List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"routine_id": morningBrief.ID},
	})
	if err != nil {
		t.Fatalf("runs.List: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Status != fire.StatusDone {
		t.Fatalf("morning-brief runs: want 1 run with status done, got %+v", page.Items)
	}
}

// TestAC6_TenantIsolationPresetsAdaptersAndSecretRedaction verifies RTN-SCHED-CLOUD AC-6:
//   - Tenant isolation (missing account, cross-tenant conflict, cross-tenant pending isolation)
//   - Cron presets (hourly, daily, weekdays, weekly, monthly, last_day including leap year),
//     named months/DOW, CRON_TZ, invalid specs
//   - Secret-safe rtn.rtn_sched_cloud structured logs
//   - AdaptRunStore generic adapter and race-safe concurrent ticks/reconnects
func TestAC6_TenantIsolationPresetsAdaptersAndSecretRedaction(t *testing.T) {
	t.Run("TenantIsolationAndSecretSafeLogs", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		clock := fakes.NewFakeClock(time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC))
		runs := newMemoryRunStore()
		cmds := fakes.NewMemoryCommands(clock)

		disp, err := NewDispatcher(DispatcherConfig{
			Runs:     runs,
			Commands: cmds,
			Clock:    clock,
			Logger:   logger,
			Leases: LeaseResolverFunc(func(ctx context.Context, _ string) (LeaseHolder, error) {
				acct, _ := ports.RequireAccount(ctx)
				return LeaseHolder{
					BotID:     testBotAtlas,
					AccountID: acct,
					DeviceID:  testHostDev,
					Fence:     1,
					Reachable: true,
				}, nil
			}),
		})
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}

		secretInstruction := "NEVER_LOG_SECRET_INSTRUCTION_XYZ"
		secretPayload := `{"api_token":"NEVER_LOG_BEARER_TOKEN_999"}`
		routine := fire.Routine{
			ID:          testRoutineID,
			AccountID:   testAcctAcme,
			BotID:       testBotAtlas,
			Instruction: secretInstruction,
			Enabled:     true,
		}
		trig := fire.Trigger{
			ID:        testTriggerID,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      fire.TriggerSchedule,
			Spec:      json.RawMessage(`{"cron":"0 13 * * *","tz":"UTC"}`),
		}

		// Missing account fails closed with ErrMissingAccount.
		if _, err := disp.Fire(context.Background(), DispatchRequest{Routine: routine, Trigger: trig}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing account: want ErrMissingAccount, got %v", err)
		}

		// Cross-tenant routine rejected with ErrConflict.
		globexCtx := ports.WithAccount(context.Background(), testAcctGlobex)
		if _, err := disp.Fire(globexCtx, DispatchRequest{Routine: routine, Trigger: trig}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("cross-tenant routine: want ErrConflict, got %v", err)
		}

		// Valid acme dispatch succeeds and emits secret-safe rtn.rtn_sched_cloud log.
		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)
		if _, err := disp.Fire(acmeCtx, DispatchRequest{
			Routine:     routine,
			Trigger:     trig,
			ScheduledAt: clock.Now(),
			Payload:     json.RawMessage(secretPayload),
		}); err != nil {
			t.Fatalf("acme Fire: %v", err)
		}

		logs := logBuf.String()
		for _, forbidden := range []string{secretInstruction, "NEVER_LOG_BEARER_TOKEN_999"} {
			if strings.Contains(logs, forbidden) {
				t.Fatalf("log leaked forbidden secret %q:\n%s", forbidden, logs)
			}
		}
		if !strings.Contains(logs, `"msg":"rtn.rtn_sched_cloud"`) ||
			!strings.Contains(logs, `"account_id":"`+testAcctAcme+`"`) ||
			!strings.Contains(logs, `"bot_id":"`+testBotAtlas+`"`) ||
			!strings.Contains(logs, `"outcome":"dispatched"`) {
			t.Fatalf("missing required rtn.rtn_sched_cloud fields:\n%s", logs)
		}
	})

	t.Run("PresetsNamedFieldsAndValidation", func(t *testing.T) {
		cases := []struct {
			name string
			spec string
			from time.Time
			want time.Time
		}{
			{
				name: "hourly",
				spec: `{"preset":"hourly","tz":"UTC"}`,
				from: time.Date(2026, 12, 14, 10, 15, 0, 0, time.UTC),
				want: time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC),
			},
			{
				name: "daily_with_hour_minute",
				spec: `{"preset":"daily","hour":8,"minute":30,"tz":"UTC"}`,
				from: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
				want: time.Date(2026, 12, 15, 8, 30, 0, 0, time.UTC),
			},
			{
				name: "weekdays",
				spec: `{"preset":"weekdays","hour":8,"tz":"UTC"}`,
				from: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC), // Fri -> Mon
				want: time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC),
			},
			{
				name: "weekly",
				spec: `{"preset":"weekly","tz":"UTC"}`,
				from: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), // Mon -> Sun
				want: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
			},
			{
				name: "monthly",
				spec: `{"preset":"monthly","tz":"UTC"}`,
				from: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
				want: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			{
				name: "last_day_leap_year_feb",
				spec: `{"preset":"last day","tz":"UTC"}`,
				from: time.Date(2028, 2, 1, 0, 0, 0, 0, time.UTC),
				want: time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC),
			},
			{
				name: "last_day_non_leap_feb",
				spec: `{"preset":"last_day","tz":"UTC"}`,
				from: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
				want: time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC),
			},
			{
				name: "named_months_and_dow_sunday_7",
				spec: `{"cron":"CRON_TZ=UTC 0 9 * DEC SUN"}`,
				from: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC), // Sat -> Sun Dec 13
				want: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s, err := ParseScheduleSpec(json.RawMessage(tc.spec))
				if err != nil {
					t.Fatalf("ParseScheduleSpec(%s): %v", tc.spec, err)
				}
				got, ok := s.Next(tc.from)
				if !ok || !got.Equal(tc.want) {
					t.Fatalf("Next(%s): want %s, got %s (ok=%v)", tc.from, tc.want, got, ok)
				}
			})
		}

		// Invalid specs return ErrInvalidInput.
		invalidSpecs := []string{
			`{}`,
			`{"cron":"* * *"}`,
			`{"cron":"0 8 * * 1-5","tz":"Mars/Olympus_Mons"}`,
			`{"cron":"*/0 * * * *"}`,
			`{"cron":"5-1 * * * *"}`,
			`{"preset":"every_blue_moon"}`,
			`{"preset":"daily","hour":25}`,
		}
		for _, bad := range invalidSpecs {
			if _, err := ParseScheduleSpec(json.RawMessage(bad)); !errors.Is(err, ports.ErrInvalidInput) {
				t.Errorf("ParseScheduleSpec(%s): want ErrInvalidInput, got %v", bad, err)
			}
		}

		// Impossible calendar date (Feb 31) terminates cleanly with ok=false.
		impossible, err := ParseCron("0 0 31 2 *", time.UTC)
		if err != nil {
			t.Fatalf("ParseCron Feb 31: %v", err)
		}
		if _, ok := impossible.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
			t.Fatal("Feb 31 must never match")
		}
	})

	t.Run("AdaptRunStoreAndConcurrentReconnectRace", func(t *testing.T) {
		// Verify AdaptRunStore works cleanly with store/routines.RoutineRun model shape.
		storeRepo := newStoreRowFake()
		adapted, err := AdaptRunStore(
			storeRepo,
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
			func(r storeroutines.RoutineRun) fire.RoutineRun {
				return fire.RoutineRun{
					FireID:      r.FireID,
					AccountID:   r.AccountID,
					RoutineID:   r.RoutineID,
					TriggerID:   r.TriggerID,
					ScheduledAt: r.ScheduledAt,
					Status:      fire.RunStatus(r.Status),
					RunID:       r.RunID,
					DeviceID:    r.DeviceID,
					CreatedAt:   r.CreatedAt,
				}
			},
		)
		if err != nil {
			t.Fatalf("AdaptRunStore: %v", err)
		}

		clock := fakes.NewFakeClock(time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC))
		cmds := fakes.NewMemoryCommands(clock)
		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)

		var reachable atomic.Bool
		disp, err := NewDispatcher(DispatcherConfig{
			Runs:     adapted,
			Commands: cmds,
			Clock:    clock,
			Leases: LeaseResolverFunc(func(_ context.Context, _ string) (LeaseHolder, error) {
				if !reachable.Load() {
					return LeaseHolder{}, ErrNoLeaseHolder
				}
				return LeaseHolder{
					BotID:     testBotAtlas,
					AccountID: testAcctAcme,
					DeviceID:  testHostDev,
					Fence:     5,
					Reachable: true,
				}, nil
			}),
		})
		if err != nil {
			t.Fatalf("NewDispatcher: %v", err)
		}

		routine := fire.Routine{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        testTriggerID,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID,
				Kind:      fire.TriggerSchedule,
			}},
		}
		if _, err := disp.Fire(acmeCtx, DispatchRequest{
			Routine:     routine,
			Trigger:     routine.Triggers[0],
			ScheduledAt: clock.Now(),
		}); err != nil {
			t.Fatalf("offline Fire: %v", err)
		}

		// Reconnect 10m later with 16 concurrent reconnect notifications -> exactly 1 command enqueued!
		clock.Advance(10 * time.Minute)
		reachable.Store(true)
		lookup := RoutineLookupFunc(func(_ context.Context, id string) (fire.Routine, bool, error) {
			if id == routine.ID {
				return routine, true, nil
			}
			return fire.Routine{}, false, nil
		})

		const workers = 16
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func() {
				defer wg.Done()
				<-start
				_, _ = disp.ReconcilePending(acmeCtx, testBotAtlas, lookup)
			}()
		}
		close(start)
		wg.Wait()

		if got := cmds.List(testAcctAcme, testHostDev); len(got) != 1 {
			t.Fatalf("concurrent reconnects must enqueue exactly 1 command: got %d", len(got))
		}
	})
}

type commandsRecorder struct {
	inner     ports.Commands
	onEnqueue func(deviceID, cmdType string)
}

func (r commandsRecorder) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if r.onEnqueue != nil {
		r.onEnqueue(deviceID, cmdType)
	}
	return r.inner.Enqueue(ctx, deviceID, cmdType, payload)
}

type storeRowFake struct {
	mu   sync.Mutex
	repo *fakes.MemoryRepo[storeroutines.RoutineRun]
}

func newStoreRowFake() *storeRowFake {
	return &storeRowFake{
		repo: fakes.NewMemoryRepo[storeroutines.RoutineRun](
			func(r storeroutines.RoutineRun) string { return r.FireID },
			fakes.WithFilterMatch(func(r storeroutines.RoutineRun, key, val string) bool {
				if key == "status" {
					return r.Status == val
				}
				return true
			}),
		),
	}
}

func (s *storeRowFake) ClaimFire(ctx context.Context, run storeroutines.RoutineRun) (bool, error) {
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

func (s *storeRowFake) Get(ctx context.Context, id string) (storeroutines.RoutineRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repo.Get(ctx, id)
}

func (s *storeRowFake) List(ctx context.Context, opts ports.ListOpts) (ports.Page[storeroutines.RoutineRun], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repo.List(ctx, opts)
}

func (s *storeRowFake) Put(ctx context.Context, item storeroutines.RoutineRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repo.Put(ctx, item)
}

func (s *storeRowFake) Delete(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repo.Delete(ctx, id)
}
