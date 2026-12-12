package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func strPtr(s string) *string { return &s }

func newComputerRepo() *fakes.MemoryRepo[computers.Computer] {
	return fakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
}

func seedComputer(
	t *testing.T,
	ctx context.Context,
	repo ports.ComputerRepo[computers.Computer],
	provider ports.Provider,
	accountID, compID string,
	alwaysOn bool,
	initialStopped bool,
) (*computers.Computer, ports.Ref) {
	t.Helper()
	labels := map[string]string{
		LabelManaged:    "true",
		LabelAccountID:  accountID,
		LabelComputerID: compID,
	}
	if alwaysOn {
		labels["always_on"] = "true"
	}
	ref, err := provider.Create(ctx, ports.Spec{
		Size:   ports.ComputerSizeStandard,
		Region: "local",
		Labels: labels,
	})
	if err != nil {
		t.Fatalf("provider.Create: %v", err)
	}
	state := ports.StateRunning
	if initialStopped {
		if err := provider.Stop(ctx, *ref); err != nil {
			t.Fatalf("provider.Stop: %v", err)
		}
		gotState, err := provider.State(ctx, *ref)
		if err != nil {
			t.Fatalf("provider.State: %v", err)
		}
		state = gotState
	}
	now := time.Now().UTC()
	comp := computers.Computer{
		ID:           compID,
		AccountID:    accountID,
		Name:         compID,
		Provider:     ref.Provider,
		ProviderRef:  strPtr(ref.ProviderRef),
		Size:         string(ports.ComputerSizeStandard),
		Region:       strPtr(ref.Region),
		State:        string(state),
		Role:         "dedicated",
		AlwaysOn:     alwaysOn,
		LastActiveAt: &now,
		CreatedAt:    now,
	}
	if err := repo.Put(ctx, comp); err != nil {
		t.Fatalf("repo.Put: %v", err)
	}
	return &comp, *ref
}

func waitForStateEvent(t *testing.T, sub ports.Subscription, timeout time.Duration) (gen.EventEnvelope, gen.ComputerStateEvent) {
	t.Helper()
	select {
	case msg := <-sub.Messages():
		var env gen.EventEnvelope
		if err := json.Unmarshal(msg.Payload, &env); err != nil {
			t.Fatalf("unmarshal EventEnvelope: %v", err)
		}
		decoded, err := env.DecodeData()
		if err != nil {
			t.Fatalf("DecodeData: %v", err)
		}
		ev, ok := decoded.(*gen.ComputerStateEvent)
		if !ok {
			t.Fatalf("expected *gen.ComputerStateEvent, got %T", decoded)
		}
		return env, *ev
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for computer.state event after %s", timeout)
		return gen.EventEnvelope{}, gen.ComputerStateEvent{}
	}
}

func assertNoEvent(t *testing.T, sub ports.Subscription, wait time.Duration) {
	t.Helper()
	select {
	case msg := <-sub.Messages():
		t.Fatalf("expected no computer.state event, got %s", string(msg.Payload))
	case <-time.After(wait):
	}
}

// TestAC1_IdleSleepAfter15MinStopsComputerAndPublishesStateEvent covers AC-1:
// Given no run and no viewer for 15 minutes, when the timer fires, then the
// computer is stopped (or paused per capability) and its computer.state event
// is published. Also verifies always_on exemption and lazy wake on next use.
func TestAC1_IdleSleepAfter15MinStopsComputerAndPublishesStateEvent(t *testing.T) {
	t.Run("stop capability sleeps after 15m idle and wakes on next use", func(t *testing.T) {
		start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
		clock := fake.NewClock(start)
		// Disable fake provider's built-in idle timer so lifecycle.Manager owns sleep scheduling.
		provider := fake.NewProvider(
			fake.WithClock(clock),
			fake.WithIdleTimeout(0),
			fake.WithCapabilities(ports.Capabilities{
				Pause:             false,
				PersistentDisk:    true,
				BillsWhileRunning: true,
				Desktop:           true,
			}),
		)
		repo := newComputerRepo()
		bus := fakes.NewMemoryBus(clock)
		sub, err := bus.Subscribe(context.Background(), EventTopicComputerState)
		if err != nil {
			t.Fatalf("bus.Subscribe: %v", err)
		}
		defer func() { _ = sub.Unsubscribe() }()

		mgr, err := NewManager(Config{
			Providers: []ports.Provider{provider},
			Repo:      repo,
			Bus:       bus,
			Clock:     clock,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		ctx := ports.WithAccount(context.Background(), "acct-acme")
		comp, ref := seedComputer(t, ctx, repo, provider, "acct-acme", "comp-atlas-1", false, true)

		// Lazy wake on first use via BeginRun.
		ep, err := mgr.BeginRun(ctx, comp.ID, "run-1")
		if err != nil {
			t.Fatalf("BeginRun: %v", err)
		}
		if ep.URL == "" {
			t.Fatalf("expected non-empty endpoint URL on wake")
		}
		env, ev := waitForStateEvent(t, sub, time.Second)
		if env.AccountID != "acct-acme" || env.Type != EventTopicComputerState {
			t.Fatalf("unexpected wake envelope: %+v", env)
		}
		if ev.ComputerID != comp.ID || ev.State != string(ports.StateRunning) || ev.PreviousState != string(ports.StateStopped) || ev.Reason != reasonWake {
			t.Fatalf("unexpected wake event: %+v", ev)
		}

		// Open a screen viewer as well.
		if _, err := mgr.ViewerOpened(ctx, comp.ID, "viewer-owner"); err != nil {
			t.Fatalf("ViewerOpened: %v", err)
		}

		// Active run + viewer keep the computer running past 15m.
		clock.Advance(30 * time.Minute)
		if st, _ := provider.State(ctx, ref); st != ports.StateRunning {
			t.Fatalf("expected running while run and viewer active, got %s", st)
		}

		// Ending the run while a viewer is still open must NOT sleep the computer.
		if err := mgr.EndRun(ctx, comp.ID, "run-1"); err != nil {
			t.Fatalf("EndRun: %v", err)
		}
		clock.Advance(20 * time.Minute)
		if st, _ := provider.State(ctx, ref); st != ports.StateRunning {
			t.Fatalf("expected running while viewer remains open, got %s", st)
		}

		// Closing the last viewer starts the 15-minute idle timer.
		if err := mgr.ViewerClosed(ctx, comp.ID, "viewer-owner"); err != nil {
			t.Fatalf("ViewerClosed: %v", err)
		}

		// 14m59s idle: must still be running.
		clock.Advance(14*time.Minute + 59*time.Second)
		assertNoEvent(t, sub, 25*time.Millisecond)
		if st, _ := provider.State(ctx, ref); st != ports.StateRunning {
			t.Fatalf("expected running at 14m59s idle, got %s", st)
		}

		// Final second hits 15m00s idle: timer fires, computer stops, state event published.
		clock.Advance(time.Second)
		env, ev = waitForStateEvent(t, sub, time.Second)
		if env.AccountID != "acct-acme" || env.Type != EventTopicComputerState {
			t.Fatalf("unexpected sleep envelope: %+v", env)
		}
		if ev.ComputerID != comp.ID || ev.State != string(ports.StateStopped) || ev.PreviousState != string(ports.StateRunning) || ev.Reason != reasonIdleTimeout {
			t.Fatalf("unexpected sleep event: %+v", ev)
		}
		if st, _ := provider.State(ctx, ref); st != ports.StateStopped {
			t.Fatalf("expected provider state stopped, got %s", st)
		}
		stored, err := repo.Get(ctx, comp.ID)
		if err != nil {
			t.Fatalf("repo.Get: %v", err)
		}
		if stored.State != string(ports.StateStopped) {
			t.Fatalf("expected persisted state stopped, got %s", stored.State)
		}

		// Next use wakes it lazily again (coalescing concurrent wakes).
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, wErr := mgr.Wake(ctx, comp.ID)
				errs <- wErr
			}()
		}
		wg.Wait()
		close(errs)
		for wErr := range errs {
			if wErr != nil {
				t.Fatalf("concurrent Wake failed: %v", wErr)
			}
		}
		_, wakeAgain := waitForStateEvent(t, sub, time.Second)
		if wakeAgain.State != string(ports.StateRunning) {
			t.Fatalf("expected running after lazy re-wake, got %+v", wakeAgain)
		}
	})

	t.Run("pause capability pauses instead of stopping on idle timeout", func(t *testing.T) {
		clock := fake.NewClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		provider := fake.NewProvider(
			fake.WithClock(clock),
			fake.WithIdleTimeout(0),
			fake.WithCapabilities(ports.Capabilities{
				Pause:             true,
				PersistentDisk:    true,
				BillsWhileRunning: true,
				Desktop:           true,
			}),
		)
		repo := newComputerRepo()
		bus := fakes.NewMemoryBus(clock)
		sub, err := bus.Subscribe(context.Background(), EventTopicComputerState)
		if err != nil {
			t.Fatalf("bus.Subscribe: %v", err)
		}
		defer func() { _ = sub.Unsubscribe() }()

		mgr, err := NewManager(Config{
			Providers: []ports.Provider{provider},
			Repo:      repo,
			Bus:       bus,
			Clock:     clock,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		ctx := ports.WithAccount(context.Background(), "acct-acme")
		comp, ref := seedComputer(t, ctx, repo, provider, "acct-acme", "comp-e2b-1", false, false)

		if _, err := mgr.Wake(ctx, comp.ID); err != nil {
			t.Fatalf("Wake: %v", err)
		}

		clock.Advance(DefaultIdleTimeout)
		_, ev := waitForStateEvent(t, sub, time.Second)
		if ev.State != string(ports.StatePaused) || ev.Reason != reasonIdleTimeout {
			t.Fatalf("expected paused event for pause-capable provider, got %+v", ev)
		}
		if st, _ := provider.State(ctx, ref); st != ports.StatePaused {
			t.Fatalf("expected provider state paused, got %s", st)
		}
	})

	t.Run("always_on exempts computer from idle sleep until disabled", func(t *testing.T) {
		clock := fake.NewClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
		provider := fake.NewProvider(fake.WithClock(clock), fake.WithIdleTimeout(0))
		repo := newComputerRepo()
		bus := fakes.NewMemoryBus(clock)
		sub, err := bus.Subscribe(context.Background(), EventTopicComputerState)
		if err != nil {
			t.Fatalf("bus.Subscribe: %v", err)
		}
		defer func() { _ = sub.Unsubscribe() }()

		mgr, err := NewManager(Config{
			Providers: []ports.Provider{provider},
			Repo:      repo,
			Bus:       bus,
			Clock:     clock,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		ctx := ports.WithAccount(context.Background(), "acct-acme")
		comp, ref := seedComputer(t, ctx, repo, provider, "acct-acme", "comp-always-on", true, false)

		if _, err := mgr.Wake(ctx, comp.ID); err != nil {
			t.Fatalf("Wake: %v", err)
		}
		clock.Advance(2 * time.Hour)
		assertNoEvent(t, sub, 25*time.Millisecond)
		if st, _ := provider.State(ctx, ref); st != ports.StateRunning {
			t.Fatalf("expected always_on computer to stay running, got %s", st)
		}

		// Disabling always_on arms the 15-minute idle timer immediately.
		if err := mgr.SetAlwaysOn(ctx, comp.ID, false); err != nil {
			t.Fatalf("SetAlwaysOn: %v", err)
		}
		clock.Advance(DefaultIdleTimeout)
		_, ev := waitForStateEvent(t, sub, time.Second)
		if ev.State != string(ports.StateStopped) {
			t.Fatalf("expected stopped after disabling always_on, got %+v", ev)
		}
	})

	t.Run("tenant isolation rejects missing or foreign account", func(t *testing.T) {
		clock := fake.NewClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		provider := fake.NewProvider(fake.WithClock(clock), fake.WithIdleTimeout(0))
		repo := newComputerRepo()
		mgr, err := NewManager(Config{Providers: []ports.Provider{provider}, Repo: repo, Clock: clock})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		acmeCtx := ports.WithAccount(context.Background(), "acct-acme")
		otherCtx := ports.WithAccount(context.Background(), "acct-other")
		comp, _ := seedComputer(t, acmeCtx, repo, provider, "acct-acme", "comp-tenant-1", false, true)

		if _, err := mgr.Wake(context.Background(), comp.ID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("expected ErrMissingAccount, got %v", err)
		}
		if _, err := mgr.Wake(otherCtx, comp.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for cross-tenant wake, got %v", err)
		}
	})

	t.Run("Touch resets idle timer and EvaluateIdle/StopNow work synchronously", func(t *testing.T) {
		clock := fake.NewClock(time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC))
		provider := fake.NewProvider(fake.WithClock(clock), fake.WithIdleTimeout(0))
		repo := newComputerRepo()
		tx := fakes.NewMemoryTx()
		mgr, err := NewManager(Config{
			Providers: []ports.Provider{provider},
			Repo:      repo,
			Tx:        tx,
			Clock:     clock,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		ctx := ports.WithAccount(context.Background(), "acct-acme")
		comp, ref := seedComputer(t, ctx, repo, provider, "acct-acme", "comp-touch-1", false, true)
		if _, err := mgr.Wake(ctx, comp.ID); err != nil {
			t.Fatalf("Wake: %v", err)
		}

		// Touch at 10m resets the 15m idle window.
		clock.Advance(10 * time.Minute)
		if err := mgr.Touch(ctx, comp.ID); err != nil {
			t.Fatalf("Touch: %v", err)
		}
		clock.Advance(10 * time.Minute)
		slept, st, err := mgr.EvaluateIdle(ctx, comp.ID)
		if err != nil || slept || st != ports.StateRunning {
			t.Fatalf("expected still running 10m after Touch, got slept=%v st=%s err=%v", slept, st, err)
		}

		// Explicit StopNow stops immediately.
		stoppedState, err := mgr.StopNow(ctx, comp.ID, "operator_stop")
		if err != nil || stoppedState != ports.StateStopped {
			t.Fatalf("StopNow: state=%s err=%v", stoppedState, err)
		}
		if cur, _ := provider.State(ctx, ref); cur != ports.StateStopped {
			t.Fatalf("expected provider stopped, got %s", cur)
		}
	})
}

// TestAC2_LeaseHeldWhenPersonControlsAndWaitsForHandBack covers AC-2:
// Given a person holds the control lease (takeover or teach), when the bot
// tries to act, then it gets lease_held and waits for hand-back.
func TestAC2_LeaseHeldWhenPersonControlsAndWaitsForHandBack(t *testing.T) {
	start := time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)
	clock := fake.NewClock(start)
	lm := NewLeaseManager(LeaseConfig{Clock: clock})
	ctx := ports.WithAccount(context.Background(), "acct-acme")

	// 1. Bot acquires initial control lease -> fence 1.
	botLease, err := lm.Acquire(ctx, LeaseRequest{
		ComputerID: "comp-atlas-1",
		BotID:      "bot-atlas",
		Holder:     "bot-atlas",
		Kind:       LeaseKindBot,
	})
	if err != nil {
		t.Fatalf("bot Acquire: %v", err)
	}
	if botLease.Fence != 1 || botLease.Kind != LeaseKindBot {
		t.Fatalf("expected bot fence=1, got %+v", botLease)
	}
	if _, err := lm.ValidateForBot(ctx, "comp-atlas-1", "bot-atlas", botLease.Fence); err != nil {
		t.Fatalf("ValidateForBot should pass while bot holds lease: %v", err)
	}

	// 2. Person takes over -> preempts bot with monotonic fence 2.
	personLease, err := lm.Takeover(ctx, "comp-atlas-1", "bot-atlas", "owner@acme.test", DefaultLeaseTTL)
	if err != nil {
		t.Fatalf("Takeover: %v", err)
	}
	if personLease.Fence != 2 || personLease.Kind != LeaseKindTakeover {
		t.Fatalf("expected takeover fence=2, got %+v", personLease)
	}

	// 3. Bot tries to act with its old fence -> gets lease_held.
	_, err = lm.ValidateForBot(ctx, "comp-atlas-1", "bot-atlas", botLease.Fence)
	if !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("expected ErrLeaseHeld when bot tries to act during takeover, got %v", err)
	}
	var heldErr *LeaseHeldError
	if !errors.As(err, &heldErr) || heldErr.Code() != "lease_held" || !strings.Contains(err.Error(), "lease_held") {
		t.Fatalf("expected LeaseHeldError with code lease_held, got %v", err)
	}

	// 4. Bot tries to acquire (even with Force: true) -> still refused with lease_held.
	_, err = lm.Acquire(ctx, LeaseRequest{
		ComputerID: "comp-atlas-1",
		BotID:      "bot-atlas",
		Holder:     "bot-atlas",
		Kind:       LeaseKindBot,
		Force:      true,
	})
	if !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("expected ErrLeaseHeld on bot Acquire during takeover, got %v", err)
	}

	// 5. Bot waits for hand-back in background while person works and renews lease.
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- lm.WaitForHandBack(ctx, "comp-atlas-1", "bot-atlas")
	}()

	// Advance 15s and renew person's lease; bot must still be waiting.
	time.Sleep(10 * time.Millisecond)
	clock.Advance(DefaultLeaseRenewInterval)
	renewed, err := lm.Renew(ctx, "comp-atlas-1", "bot-atlas", personLease.Fence, DefaultLeaseTTL)
	if err != nil {
		t.Fatalf("person Renew: %v", err)
	}
	if renewed.Fence != personLease.Fence {
		t.Fatalf("renew must preserve fence %d, got %d", personLease.Fence, renewed.Fence)
	}
	select {
	case err := <-waitDone:
		t.Fatalf("bot should still be waiting before hand-back, got %v", err)
	case <-time.After(25 * time.Millisecond):
	}

	// Stale bot release attempt is rejected with ErrStaleFence / ErrBoxLeaseLost.
	if err := lm.Release(ctx, "comp-atlas-1", "bot-atlas", botLease.Fence); !errors.Is(err, ports.ErrBoxLeaseLost) {
		t.Fatalf("expected ErrBoxLeaseLost on stale release, got %v", err)
	}

	// 6. Person hands control back -> waiting bot unblocks immediately and acquires fence 3.
	if err := lm.HandBack(ctx, "comp-atlas-1", "bot-atlas", personLease.Fence); err != nil {
		t.Fatalf("HandBack: %v", err)
	}
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("WaitForHandBack returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for bot to wake on hand-back")
	}

	resumedBot, err := lm.Acquire(ctx, LeaseRequest{
		ComputerID: "comp-atlas-1",
		BotID:      "bot-atlas",
		Holder:     "bot-atlas",
		Kind:       LeaseKindBot,
	})
	if err != nil {
		t.Fatalf("bot re-Acquire after hand-back: %v", err)
	}
	if resumedBot.Fence != 3 {
		t.Fatalf("expected monotonic fence 3 after hand-back, got %d", resumedBot.Fence)
	}

	// 7. Teach session also blocks bot with lease_held, and TTL expiry unblocks waiter.
	teachLease, err := lm.StartTeach(ctx, "comp-atlas-1", "bot-atlas", "owner@acme.test", DefaultLeaseTTL)
	if err != nil {
		t.Fatalf("StartTeach: %v", err)
	}
	if teachLease.Fence != 4 || teachLease.Kind != LeaseKindTeach {
		t.Fatalf("expected teach fence=4, got %+v", teachLease)
	}
	if _, err := lm.ValidateForBot(ctx, "comp-atlas-1", "bot-atlas", resumedBot.Fence); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("expected ErrLeaseHeld during teach session, got %v", err)
	}

	// Another person cannot silently steal teach lease without Force: true.
	if _, err := lm.Takeover(ctx, "comp-atlas-1", "bot-atlas", "other@acme.test", DefaultLeaseTTL); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("expected ErrLeaseHeld when second person lacks Force, got %v", err)
	}
	// Validate, ToScreenLease, and Force human preemption.
	if valid, err := lm.Validate(ctx, "comp-atlas-1", "bot-atlas", teachLease.Fence); err != nil || valid.ToScreenLease().Kind != "teach" {
		t.Fatalf("Validate/ToScreenLease failed: valid=%+v err=%v", valid, err)
	}
	forcedLease, err := lm.Acquire(ctx, LeaseRequest{
		ComputerID: "comp-atlas-1",
		BotID:      "bot-atlas",
		Holder:     "admin@acme.test",
		Kind:       LeaseKindTakeover,
		Force:      true,
	})
	if err != nil || forcedLease.Fence != 5 {
		t.Fatalf("expected Force human takeover with fence=5, got %+v err=%v", forcedLease, err)
	}
	if _, err := lm.Validate(ctx, "comp-atlas-1", "bot-atlas", teachLease.Fence); !errors.Is(err, ports.ErrBoxLeaseLost) {
		t.Fatalf("expected stale fence after Force preemption, got %v", err)
	}
	if cur, ok, err := lm.Current(ctx, "comp-atlas-1", "bot-atlas"); err != nil || !ok || cur.Fence != 5 {
		t.Fatalf("expected Current fence=5, got cur=%+v ok=%v err=%v", cur, ok, err)
	}

	// WaitForHandBack also unblocks automatically when person lease expires (45s).
	expireDone := make(chan error, 1)
	go func() {
		expireDone <- lm.WaitForHandBack(ctx, "comp-atlas-1", "bot-atlas")
	}()
	deadline := time.Now().Add(time.Second)
	for clock.PendingTimers() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	clock.Advance(DefaultLeaseTTL)
	select {
	case err := <-expireDone:
		if err != nil {
			t.Fatalf("WaitForHandBack after expiry: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for WaitForHandBack on lease expiry")
	}

	// Missing account returns ErrMissingAccount.
	if _, _, err := lm.Current(context.Background(), "comp-atlas-1", "bot-atlas"); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("expected ErrMissingAccount, got %v", err)
	}
}

type wakeDelayProvider struct {
	ports.Provider
	clock *fake.Clock
	delay time.Duration
}

func (p *wakeDelayProvider) Start(ctx context.Context, ref ports.Ref) error {
	p.clock.Advance(p.delay)
	return p.Provider.Start(ctx, ref)
}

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

// TestAC3_OTelMetricsRecordedWithServiceVersion covers AC-3:
// Verifies hugo.computer.state and hugo.computer.wake.duration are exported with
// service.version equal to buildinfo.FullVersion() (make version), allowed
// attributes only (no entity IDs), and validates collector JSONL output against
// scripts/stack/otel_assert.py.
func TestAC3_OTelMetricsRecordedWithServiceVersion(t *testing.T) {
	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	var logBuf syncBuffer
	var warnBuf syncBuffer

	tel, err := telemetry.Setup(ctx, "hugo-boxd",
		telemetry.WithEndpoint(""),
		telemetry.WithDisableRetry(),
		telemetry.WithWarningWriter(&warnBuf),
		telemetry.WithEnvironment("local"),
		telemetry.WithMetricReader(reader),
		telemetry.WithLogWriter(&logBuf),
		telemetry.WithSetGlobal(false),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	defer func() { _ = tel.Shutdown(ctx) }()

	clock := fake.NewClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	baseProvider := fake.NewProvider(fake.WithClock(clock), fake.WithIdleTimeout(0))
	delayedProvider := &wakeDelayProvider{
		Provider: baseProvider,
		clock:    clock,
		delay:    1250 * time.Millisecond,
	}
	repo := newComputerRepo()
	bus := fakes.NewMemoryBus(clock)
	sub, err := bus.Subscribe(ctx, EventTopicComputerState)
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	mgr, err := NewManager(Config{
		Providers: []ports.Provider{delayedProvider},
		Repo:      repo,
		Bus:       bus,
		Clock:     clock,
		Meter:     tel.MeterProvider.Meter("hugo.computer.lifecycle"),
		Logger:    tel.Logger,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	acctCtx := ports.WithAccount(ctx, "acct-acme")
	comp, _ := seedComputer(t, acctCtx, repo, delayedProvider, "acct-acme", "comp-otel-1", false, true)

	// One full lifecycle pass: wake (1.25s) -> end run -> idle sleep (15m).
	if _, err := mgr.BeginRun(acctCtx, comp.ID, "run-otel-1"); err != nil {
		t.Fatalf("BeginRun: %v", err)
	}
	_, _ = waitForStateEvent(t, sub, time.Second)

	if err := mgr.EndRun(acctCtx, comp.ID, "run-otel-1"); err != nil {
		t.Fatalf("EndRun: %v", err)
	}
	clock.Advance(DefaultIdleTimeout)
	_, sleepEv := waitForStateEvent(t, sub, time.Second)
	if sleepEv.State != string(ports.StateStopped) {
		t.Fatalf("expected stopped event, got %+v", sleepEv)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("mgr.Close: %v", err)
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
	if resAttrs["service.name"] != "hugo-boxd" {
		t.Fatalf("expected resource service.name=hugo-boxd, got %q", resAttrs["service.name"])
	}
	if resAttrs["service.version"] != expectedVersion {
		t.Fatalf("expected resource service.version=%q, got %q", expectedVersion, resAttrs["service.version"])
	}

	forbiddenIDs := map[string]bool{
		"account_id": true, "bot_id": true, "computer_id": true,
		"run_id": true, "user_id": true, "device_id": true,
	}

	var foundState, foundWake bool
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case "hugo.computer.state":
				foundState = true
				if m.Unit != "1" {
					t.Fatalf("hugo.computer.state unit=%q, want 1", m.Unit)
				}
				gauge, ok := m.Data.(metricdata.Gauge[int64])
				if !ok || len(gauge.DataPoints) == 0 {
					t.Fatalf("hugo.computer.state expected non-empty Int64 Gauge, got %T", m.Data)
				}
				for _, dp := range gauge.DataPoints {
					checkMetricAttrs(t, m.Name, dp.Attributes, map[string]bool{"provider": true, "state": true}, forbiddenIDs)
				}
			case "hugo.computer.wake.duration":
				foundWake = true
				if m.Unit != "s" {
					t.Fatalf("hugo.computer.wake.duration unit=%q, want s", m.Unit)
				}
				hist, ok := m.Data.(metricdata.Histogram[float64])
				if !ok || len(hist.DataPoints) == 0 {
					t.Fatalf("hugo.computer.wake.duration expected non-empty Float64 Histogram, got %T", m.Data)
				}
				dp := hist.DataPoints[0]
				if dp.Count != 1 || dp.Sum < 1.24 || dp.Sum > 1.26 {
					t.Fatalf("expected 1 wake sample of 1.25s, got count=%d sum=%v", dp.Count, dp.Sum)
				}
				checkMetricAttrs(t, m.Name, dp.Attributes, map[string]bool{"provider": true}, forbiddenIDs)
			}
		}
	}
	if !foundState {
		t.Fatalf("missing required metric hugo.computer.state")
	}
	if !foundWake {
		t.Fatalf("missing required metric hugo.computer.wake.duration")
	}

	// Verify structured log event box.prov_lifecycle carries required fields.
	var sawLifecycleLog bool
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if rec["msg"] == lifecycleLogEvent {
			sawLifecycleLog = true
			for _, field := range []string{"ts", "level", "service", "version", "commit", "account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := rec[field]; !ok {
					t.Fatalf("box.prov_lifecycle log missing field %q: %s", field, line)
				}
			}
		}
	}
	if !sawLifecycleLog {
		t.Fatalf("expected at least one %q structured log record", lifecycleLogEvent)
	}

	// Also validate the emitted metrics through the repo's scripts/stack/otel_assert.py.
	verifyWithOtelAssert(t, &rm, expectedVersion)
}

func checkMetricAttrs(t *testing.T, metricName string, set attribute.Set, allowed, forbidden map[string]bool) {
	t.Helper()
	iter := set.Iter()
	for iter.Next() {
		k := string(iter.Attribute().Key)
		if forbidden[k] {
			t.Fatalf("metric %s carries forbidden ID attribute %q", metricName, k)
		}
		if !allowed[k] {
			t.Fatalf("metric %s carries unexpected attribute %q", metricName, k)
		}
	}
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
		t.Skipf("otel_assert.py not found at %s", assertScript)
	}
	pythonBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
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
		"--require", "hugo.computer.state",
		"--require", "hugo.computer.wake.duration",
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
			item := map[string]any{
				"name": m.Name,
				"unit": m.Unit,
			}
			switch d := m.Data.(type) {
			case metricdata.Gauge[int64]:
				dps := make([]map[string]any, 0, len(d.DataPoints))
				for _, dp := range d.DataPoints {
					dps = append(dps, map[string]any{
						"asInt":      fmt.Sprintf("%d", dp.Value),
						"attributes": encodeAttrs(dp.Attributes.ToSlice()),
					})
				}
				item["gauge"] = map[string]any{"dataPoints": dps}
			case metricdata.Histogram[float64]:
				dps := make([]map[string]any, 0, len(d.DataPoints))
				for _, dp := range d.DataPoints {
					dps = append(dps, map[string]any{
						"count":      fmt.Sprintf("%d", dp.Count),
						"sum":        dp.Sum,
						"attributes": encodeAttrs(dp.Attributes.ToSlice()),
					})
				}
				item["histogram"] = map[string]any{"dataPoints": dps}
			}
			metrics = append(metrics, item)
		}
		scopeMetrics = append(scopeMetrics, map[string]any{
			"scope":   map[string]any{"name": sm.Scope.Name},
			"metrics": metrics,
		})
	}

	payload := map[string]any{
		"resourceMetrics": []map[string]any{
			{
				"resource":     map[string]any{"attributes": encodeAttrs(rm.Resource.Attributes())},
				"scopeMetrics": scopeMetrics,
			},
		},
	}
	b, _ := json.Marshal(payload)
	return b
}

type nonListerProvider struct {
	id string
}

func (p nonListerProvider) ID() string { return p.id }
func (p nonListerProvider) Describe() ports.ProviderDescriptor {
	return ports.ProviderDescriptor{ID: p.id}
}
func (p nonListerProvider) Create(context.Context, ports.Spec) (*ports.Ref, error) { return nil, nil }
func (p nonListerProvider) Start(context.Context, ports.Ref) error                 { return nil }
func (p nonListerProvider) Stop(context.Context, ports.Ref) error                  { return nil }
func (p nonListerProvider) Destroy(context.Context, ports.Ref) error               { return nil }
func (p nonListerProvider) State(context.Context, ports.Ref) (ports.State, error) {
	return ports.StateRunning, nil
}
func (p nonListerProvider) Endpoint(context.Context, ports.Ref) (ports.Endpoint, error) {
	return ports.Endpoint{}, nil
}

type flakyLookup struct {
	inner    ComputerLookup
	failNext atomic.Bool
}

func (f *flakyLookup) Exists(ctx context.Context, m ports.MachineInfo) (bool, error) {
	if f.failNext.Load() {
		return false, errors.New("transient database timeout")
	}
	return f.inner.Exists(ctx, m)
}

// TestAC4_OrphanCleanupSweepAndLifecycleInvariants covers AC-4 and Deliverable 3:
// Hourly cleanup sweep lists provider machines by label, protects live machines
// and transient lookup errors, waits 24 hours after a missing computers row,
// destroys persistent orphans, and shuts down cleanly under -race.
func TestAC4_OrphanCleanupSweepAndLifecycleInvariants(t *testing.T) {
	t.Run("24h orphan grace period, live preservation, reappearing row, and transient error safety", func(t *testing.T) {
		clock := fake.NewClock(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC))
		provider := fake.NewProvider(fake.WithClock(clock), fake.WithIdleTimeout(0))
		repo := newComputerRepo()
		ctx := ports.WithAccount(context.Background(), "acct-acme")

		// 1. Live machine with matching computers row.
		liveComp, liveRef := seedComputer(t, ctx, repo, provider, "acct-acme", "comp-live", false, false)

		// 2. Orphan machine (hugo.managed=true, no computers row).
		orphanRef, err := provider.Create(ctx, ports.Spec{
			Size:   ports.ComputerSizeSmall,
			Region: "local",
			Labels: map[string]string{
				LabelManaged:    "true",
				LabelAccountID:  "acct-acme",
				LabelComputerID: "comp-deleted",
			},
		})
		if err != nil {
			t.Fatalf("create orphan: %v", err)
		}

		// 3. Machine whose row will appear before 24h (simulating create race).
		recoverRef, err := provider.Create(ctx, ports.Spec{
			Size:   ports.ComputerSizeSmall,
			Region: "local",
			Labels: map[string]string{
				LabelManaged:    "true",
				LabelAccountID:  "acct-acme",
				LabelComputerID: "comp-recover",
			},
		})
		if err != nil {
			t.Fatalf("create recover machine: %v", err)
		}

		// 4. Unmanaged machine without hugo.managed=true label (must never be touched).
		unmanagedRef, err := provider.Create(ctx, ports.Spec{
			Size:   ports.ComputerSizeSmall,
			Region: "local",
			Labels: map[string]string{"owner": "ops"},
		})
		if err != nil {
			t.Fatalf("create unmanaged: %v", err)
		}

		lookup := &flakyLookup{inner: NewRepoComputerLookup(repo)}
		sweeper, err := NewSweeper(SweepConfig{
			Providers: []ports.Provider{provider, nonListerProvider{id: "noop-no-lister"}},
			Lookup:    lookup,
			Clock:     clock,
		})
		if err != nil {
			t.Fatalf("NewSweeper: %v", err)
		}

		// First sweep at T=0: tracks both orphans, skips non-lister provider, destroys nothing.
		r0 := sweeper.SweepOnce(context.Background())
		if r0.Checked != 3 || r0.Live != 1 || r0.OrphansTracked != 2 || r0.Destroyed != 0 || r0.ProvidersSkipped != 1 {
			t.Fatalf("unexpected T=0 sweep report: %+v", r0)
		}

		// At T=12h, comp-recover gets its DB row persisted -> must be spared.
		clock.Advance(12 * time.Hour)
		now := clock.Now().UTC()
		if err := repo.Put(ctx, computers.Computer{
			ID:          "comp-recover",
			AccountID:   "acct-acme",
			Name:        "comp-recover",
			Provider:    recoverRef.Provider,
			ProviderRef: strPtr(recoverRef.ProviderRef),
			Size:        string(ports.ComputerSizeSmall),
			Region:      strPtr(recoverRef.Region),
			State:       string(ports.StateRunning),
			Role:        "dedicated",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("repo.Put recover: %v", err)
		}

		// At T=23h59m, orphan is still inside 24h grace window -> NOT destroyed.
		clock.Advance(11*time.Hour + 59*time.Minute)
		r1 := sweeper.SweepOnce(context.Background())
		if r1.Live != 2 || r1.OrphansPending != 1 || r1.Destroyed != 0 {
			t.Fatalf("unexpected T=23h59m sweep report: %+v", r1)
		}

		// At T=24h00m with a transient DB error -> MUST NOT destroy anything!
		clock.Advance(time.Minute)
		lookup.failNext.Store(true)
		rErr := sweeper.SweepOnce(context.Background())
		if rErr.Destroyed != 0 || len(rErr.Errors) == 0 {
			t.Fatalf("expected 0 destroyed and lookup errors on transient failure, got %+v", rErr)
		}
		lookup.failNext.Store(false)

		// Now DB recovers at T=24h00m -> orphan is destroyed; live, recovered, and unmanaged stay intact.
		r2 := sweeper.SweepOnce(context.Background())
		if r2.Destroyed != 1 || len(r2.DestroyedRefs) != 1 || r2.DestroyedRefs[0].ProviderRef != orphanRef.ProviderRef {
			t.Fatalf("expected orphan destroyed at 24h, got %+v", r2)
		}
		if st, err := provider.State(ctx, *orphanRef); err == nil && st != ports.StateGone {
			t.Fatalf("expected orphan to be gone, got state=%s err=%v", st, err)
		} else if err != nil && !errors.Is(err, ports.ErrComputerNotFound) {
			t.Fatalf("expected orphan gone or ErrComputerNotFound, got err=%v", err)
		}
		if st, err := provider.State(ctx, liveRef); err != nil || st != ports.StateRunning {
			t.Fatalf("expected live machine running, got st=%s err=%v", st, err)
		}
		if st, err := provider.State(ctx, *recoverRef); err != nil || st != ports.StateRunning {
			t.Fatalf("expected recovered machine running, got st=%s err=%v", st, err)
		}
		if st, err := provider.State(ctx, *unmanagedRef); err != nil || st != ports.StateRunning {
			t.Fatalf("expected unmanaged machine running, got st=%s err=%v", st, err)
		}

		// Deleting liveComp's row after 30 days must still wait a full 24h before destroying!
		clock.Advance(30 * 24 * time.Hour)
		if err := repo.Delete(ctx, liveComp.ID); err != nil {
			t.Fatalf("repo.Delete: %v", err)
		}
		rDel0 := sweeper.SweepOnce(context.Background())
		if rDel0.OrphansTracked != 1 || rDel0.Destroyed != 0 {
			t.Fatalf("expected freshly deleted 30-day-old machine to start 24h grace window, got %+v", rDel0)
		}
		clock.Advance(24 * time.Hour)
		rDel1 := sweeper.SweepOnce(context.Background())
		if rDel1.Destroyed != 1 || rDel1.DestroyedRefs[0].ProviderRef != liveRef.ProviderRef {
			t.Fatalf("expected deleted machine destroyed after 24h grace, got %+v", rDel1)
		}
	})

	t.Run("hourly Run loop destroys orphan after 24 hourly ticks and cancels cleanly", func(t *testing.T) {
		clock := fake.NewClock(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC))
		provider := fake.NewProvider(fake.WithClock(clock), fake.WithIdleTimeout(0))
		repo := newComputerRepo()
		ctx := ports.WithAccount(context.Background(), "acct-acme")

		orphanRef, err := provider.Create(ctx, ports.Spec{
			Size:   ports.ComputerSizeSmall,
			Region: "local",
			Labels: map[string]string{
				LabelManaged:   "true",
				LabelAccountID: "acct-acme",
			},
		})
		if err != nil {
			t.Fatalf("create orphan: %v", err)
		}

		sweeps := make(chan SweepReport, 32)
		sweeper, err := NewSweeper(SweepConfig{
			Providers: []ports.Provider{provider},
			Repo:      repo,
			Clock:     clock,
			OnSweep: func(r SweepReport) {
				sweeps <- r
			},
		})
		if err != nil {
			t.Fatalf("NewSweeper: %v", err)
		}

		runCtx, cancel := context.WithCancel(context.Background())
		runDone := make(chan error, 1)
		go func() {
			runDone <- sweeper.Run(runCtx)
		}()

		// Initial sweep at T=0 tracks the orphan.
		initial := <-sweeps
		if initial.OrphansTracked != 1 || initial.Destroyed != 0 {
			t.Fatalf("unexpected initial sweep: %+v", initial)
		}

		// Advance 23 hourly ticks: still pending.
		for hour := 1; hour <= 23; hour++ {
			clock.Advance(DefaultSweepInterval)
			rep := <-sweeps
			if rep.Destroyed != 0 {
				t.Fatalf("hour %d: unexpected early destroy: %+v", hour, rep)
			}
		}

		// Hour 24 tick destroys the orphan.
		clock.Advance(DefaultSweepInterval)
		rep24 := <-sweeps
		if rep24.Destroyed != 1 || len(rep24.DestroyedRefs) != 1 || rep24.DestroyedRefs[0].ProviderRef != orphanRef.ProviderRef {
			t.Fatalf("hour 24: expected orphan destroyed, got %+v", rep24)
		}

		cancel()
		select {
		case err := <-runDone:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled on shutdown, got %v", err)
			}
		case <-time.After(time.Second):
			t.Fatalf("Sweeper.Run did not exit promptly after cancel")
		}
	})

	t.Run("constructor input validation rejects nil repos and duplicate provider IDs", func(t *testing.T) {
		p1 := fake.NewProvider()
		p2 := fake.NewProvider()
		if _, err := NewManager(Config{}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for nil repo, got %v", err)
		}
		if _, err := NewManager(Config{Repo: newComputerRepo(), Providers: []ports.Provider{p1, p2}}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for duplicate provider IDs, got %v", err)
		}
		if _, err := NewSweeper(SweepConfig{}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for nil lookup/repo, got %v", err)
		}
		if _, err := NewSweeper(SweepConfig{Repo: newComputerRepo(), Providers: []ports.Provider{p1, p2}}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for duplicate sweeper provider IDs, got %v", err)
		}
	})
}
