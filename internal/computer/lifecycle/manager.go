package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

const (
	// DefaultIdleTimeout is the inactivity duration (no active run and no active
	// screen viewer) after which a non-always_on computer sleeps automatically.
	DefaultIdleTimeout = 15 * time.Minute

	// EventTopicComputerState is the AsyncAPI event bus topic for computer state transitions.
	EventTopicComputerState = string(gen.EventTypeComputerState)

	lifecycleLogEvent = "box.prov_lifecycle"

	reasonWake        = "wake"
	reasonIdleTimeout = "idle_timeout"
	reasonStopped     = "stopped"
)

// Config configures a lifecycle Manager.
type Config struct {
	// Providers maps provider IDs (or any slice of providers) to their implementations.
	Providers []ports.Provider

	// Repo is the tenant-scoped computers store repository.
	Repo ports.ComputerRepo[computers.Computer]

	// Tx is an optional transaction runner used around repository state updates.
	Tx ports.Tx

	// Bus is an optional event bus used to publish computer.state EventEnvelopes.
	Bus ports.Bus

	// Clock controls timestamps and idle timers. Defaults to ports.RealClock.
	Clock ports.Clock

	// IdleTimeout overrides DefaultIdleTimeout when positive.
	IdleTimeout time.Duration

	// Meter provides the OTel meter used to register hugo.computer.state and
	// hugo.computer.wake.duration. Defaults to a noop meter.
	Meter metric.Meter

	// Logger receives structured box.prov_lifecycle logs. Defaults to slog.Default().
	Logger *slog.Logger
}

type computerActivity struct {
	accountID    string
	provider     string
	alwaysOn     bool
	state        ports.State
	activeRuns   map[string]struct{}
	activeViews  map[string]struct{}
	lastActiveAt time.Time
	idleSince    time.Time
	timerGen     uint64
	stopTimer    chan struct{}
}

type trackedMetricState struct {
	provider string
	state    ports.State
}

// Manager coordinates lazy wake-on-use, idle sleep after inactivity, state
// persistence, computer.state event publishing, and OTel lifecycle telemetry.
type Manager struct {
	providers   map[string]ports.Provider
	repo        ports.ComputerRepo[computers.Computer]
	tx          ports.Tx
	bus         ports.Bus
	clock       ports.Clock
	idleTimeout time.Duration
	logger      *slog.Logger

	stateGauge   telemetry.Int64Gauge
	wakeDuration telemetry.Float64Histogram

	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu         sync.Mutex
	closed     bool
	activities map[string]*computerActivity
	compLocks  map[string]*sync.Mutex

	metricsMu      sync.Mutex
	stateCounts    map[string]map[ports.State]int64
	lastKnownState map[string]trackedMetricState

	eventSeq atomic.Int64

	wg        sync.WaitGroup
	closeOnce sync.Once
}

// NewManager constructs a lifecycle Manager from cfg.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("lifecycle: repo is required: %w", ports.ErrInvalidInput)
	}
	providers := make(map[string]ports.Provider, len(cfg.Providers))
	for _, p := range cfg.Providers {
		if p == nil || p.ID() == "" {
			return nil, fmt.Errorf("lifecycle: provider must be non-nil with non-empty ID: %w", ports.ErrInvalidInput)
		}
		if _, dup := providers[p.ID()]; dup {
			return nil, fmt.Errorf("lifecycle: duplicate provider ID %q: %w", p.ID(), ports.ErrInvalidInput)
		}
		providers[p.ID()] = p
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	idleTimeout := cfg.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = DefaultIdleTimeout
	}
	meter := cfg.Meter
	if meter == nil {
		meter = noop.NewMeterProvider().Meter("hugo.computer.lifecycle")
	}
	stateGauge, err := telemetry.NewComputerState(meter)
	if err != nil {
		return nil, fmt.Errorf("lifecycle: create state gauge: %w", err)
	}
	wakeDuration, err := telemetry.NewComputerWakeDuration(meter)
	if err != nil {
		return nil, fmt.Errorf("lifecycle: create wake duration histogram: %w", err)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Manager{
		providers:      providers,
		repo:           cfg.Repo,
		tx:             cfg.Tx,
		bus:            cfg.Bus,
		clock:          clock,
		idleTimeout:    idleTimeout,
		logger:         logger,
		stateGauge:     stateGauge,
		wakeDuration:   wakeDuration,
		baseCtx:        baseCtx,
		baseCancel:     baseCancel,
		activities:     make(map[string]*computerActivity),
		compLocks:      make(map[string]*sync.Mutex),
		stateCounts:    make(map[string]map[ports.State]int64),
		lastKnownState: make(map[string]trackedMetricState),
	}, nil
}

// Close cancels all pending idle timers and waits for background timer goroutines to exit.
func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		for _, act := range m.activities {
			cancelIdleTimerLocked(act)
		}
		m.mu.Unlock()
		m.baseCancel()
		m.wg.Wait()
	})
	return nil
}

// Wake ensures the computer is running (lazy start / resume on first use), records
// wake duration metrics when transitioning from a non-running state, updates the
// computers repository, publishes a computer.state event, and returns its endpoint.
func (m *Manager) Wake(ctx context.Context, computerID string) (ports.Endpoint, error) {
	return m.wake(ctx, computerID, "", "")
}

// BeginRun wakes the computer if sleeping and marks runID active so the idle
// sleep timer cannot fire while the run is in progress.
func (m *Manager) BeginRun(ctx context.Context, computerID, runID string) (ports.Endpoint, error) {
	if runID == "" {
		return ports.Endpoint{}, fmt.Errorf("lifecycle: run_id is required: %w", ports.ErrInvalidInput)
	}
	return m.wake(ctx, computerID, runID, "")
}

// EndRun marks runID finished. When no active runs and no active screen viewers
// remain and the computer is not always_on, the 15-minute idle timer starts.
func (m *Manager) EndRun(ctx context.Context, computerID, runID string) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if computerID == "" || runID == "" {
		return fmt.Errorf("lifecycle: computer_id and run_id are required: %w", ports.ErrInvalidInput)
	}

	m.mu.Lock()
	act, ok := m.activities[computerID]
	if !ok || act.accountID != accountID {
		m.mu.Unlock()
		return ports.ErrNotFound
	}
	delete(act.activeRuns, runID)
	now := m.clock.Now().UTC()
	act.lastActiveAt = now
	m.maybeArmIdleTimerLocked(computerID, act, now)
	provider := act.provider
	state := act.state
	m.mu.Unlock()

	m.logLifecycle(ctx, accountID, "", runID, "run_ended",
		slog.String("provider", provider),
		slog.String("state", string(state)),
	)
	return nil
}

// ViewerOpened wakes the computer if sleeping and registers an active screen
// viewer session so the computer stays awake while someone is watching.
func (m *Manager) ViewerOpened(ctx context.Context, computerID, viewerID string) (ports.Endpoint, error) {
	if viewerID == "" {
		return ports.Endpoint{}, fmt.Errorf("lifecycle: viewer_id is required: %w", ports.ErrInvalidInput)
	}
	return m.wake(ctx, computerID, "", viewerID)
}

// ViewerClosed unregisters an active screen viewer session. When no active runs
// and no active viewers remain and the computer is not always_on, the idle timer starts.
func (m *Manager) ViewerClosed(ctx context.Context, computerID, viewerID string) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if computerID == "" || viewerID == "" {
		return fmt.Errorf("lifecycle: computer_id and viewer_id are required: %w", ports.ErrInvalidInput)
	}

	m.mu.Lock()
	act, ok := m.activities[computerID]
	if !ok || act.accountID != accountID {
		m.mu.Unlock()
		return ports.ErrNotFound
	}
	delete(act.activeViews, viewerID)
	now := m.clock.Now().UTC()
	act.lastActiveAt = now
	m.maybeArmIdleTimerLocked(computerID, act, now)
	provider := act.provider
	state := act.state
	m.mu.Unlock()

	m.logLifecycle(ctx, accountID, "", "", "viewer_closed",
		slog.String("provider", provider),
		slog.String("state", string(state)),
	)
	return nil
}

// Touch records activity on an already-running computer and resets its idle timer.
func (m *Manager) Touch(ctx context.Context, computerID string) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if computerID == "" {
		return fmt.Errorf("lifecycle: computer_id is required: %w", ports.ErrInvalidInput)
	}

	m.mu.Lock()
	act, ok := m.activities[computerID]
	if !ok || act.accountID != accountID {
		m.mu.Unlock()
		return ports.ErrNotFound
	}
	now := m.clock.Now().UTC()
	act.lastActiveAt = now
	if len(act.activeRuns) == 0 && len(act.activeViews) == 0 {
		m.maybeArmIdleTimerLocked(computerID, act, now)
	}
	m.mu.Unlock()
	return nil
}

// SetAlwaysOn updates a computer's always_on exemption in the store and immediately
// cancels or re-arms its idle sleep timer accordingly.
func (m *Manager) SetAlwaysOn(ctx context.Context, computerID string, alwaysOn bool) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if computerID == "" {
		return fmt.Errorf("lifecycle: computer_id is required: %w", ports.ErrInvalidInput)
	}

	compLock := m.computerLock(computerID)
	compLock.Lock()
	defer compLock.Unlock()

	comp, err := m.getOwnedComputer(ctx, accountID, computerID)
	if err != nil {
		return err
	}
	comp.AlwaysOn = alwaysOn
	if err := m.saveComputer(ctx, comp); err != nil {
		return err
	}

	m.mu.Lock()
	act := m.ensureActivityLocked(&comp, accountID, ports.State(comp.State))
	act.alwaysOn = alwaysOn
	if alwaysOn {
		cancelIdleTimerLocked(act)
		act.idleSince = time.Time{}
	} else {
		m.maybeArmIdleTimerLocked(computerID, act, m.clock.Now().UTC())
	}
	m.mu.Unlock()

	m.logLifecycle(ctx, accountID, "", "", "always_on_updated",
		slog.String("provider", comp.Provider),
		slog.Bool("always_on", alwaysOn),
	)
	return nil
}

// StopNow explicitly stops (or pauses per provider capability) a computer,
// persists its new state, updates metrics, and publishes a computer.state event.
func (m *Manager) StopNow(ctx context.Context, computerID, reason string) (ports.State, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if computerID == "" {
		return "", fmt.Errorf("lifecycle: computer_id is required: %w", ports.ErrInvalidInput)
	}
	if reason == "" {
		reason = reasonStopped
	}

	compLock := m.computerLock(computerID)
	compLock.Lock()
	defer compLock.Unlock()

	comp, err := m.getOwnedComputer(ctx, accountID, computerID)
	if err != nil {
		return "", err
	}
	return m.sleepComputerLocked(ctx, accountID, &comp, reason)
}

// EvaluateIdle synchronously checks whether computerID has exceeded IdleTimeout
// with no active runs, no active viewers, and always_on == false, putting it to
// sleep if eligible.
func (m *Manager) EvaluateIdle(ctx context.Context, computerID string) (bool, ports.State, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, "", err
	}
	if computerID == "" {
		return false, "", fmt.Errorf("lifecycle: computer_id is required: %w", ports.ErrInvalidInput)
	}

	compLock := m.computerLock(computerID)
	compLock.Lock()
	defer compLock.Unlock()

	comp, err := m.getOwnedComputer(ctx, accountID, computerID)
	if err != nil {
		return false, "", err
	}
	if comp.AlwaysOn || ports.State(comp.State) != ports.StateRunning {
		return false, ports.State(comp.State), nil
	}

	now := m.clock.Now().UTC()
	m.mu.Lock()
	act, ok := m.activities[computerID]
	if ok && (len(act.activeRuns) > 0 || len(act.activeViews) > 0) {
		m.mu.Unlock()
		return false, ports.StateRunning, nil
	}
	idleSince := now
	if ok && !act.idleSince.IsZero() {
		idleSince = act.idleSince
	} else if comp.LastActiveAt != nil {
		idleSince = comp.LastActiveAt.UTC()
	}
	m.mu.Unlock()

	if now.Sub(idleSince) < m.idleTimeout {
		return false, ports.StateRunning, nil
	}

	newState, err := m.sleepComputerLocked(ctx, accountID, &comp, reasonIdleTimeout)
	if err != nil {
		return false, ports.State(comp.State), err
	}
	return true, newState, nil
}

func (m *Manager) wake(ctx context.Context, computerID, runID, viewerID string) (ports.Endpoint, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Endpoint{}, err
	}
	if computerID == "" {
		return ports.Endpoint{}, fmt.Errorf("lifecycle: computer_id is required: %w", ports.ErrInvalidInput)
	}

	compLock := m.computerLock(computerID)
	compLock.Lock()
	defer compLock.Unlock()

	comp, err := m.getOwnedComputer(ctx, accountID, computerID)
	if err != nil {
		return ports.Endpoint{}, err
	}
	if ports.State(comp.State) == ports.StateGone {
		return ports.Endpoint{}, ports.ErrComputerNotFound
	}
	provider, ref, err := m.resolveProviderAndRef(&comp)
	if err != nil {
		return ports.Endpoint{}, err
	}

	curState, err := provider.State(ctx, ref)
	if err != nil {
		return ports.Endpoint{}, err
	}
	if curState == ports.StateGone {
		return ports.Endpoint{}, ports.ErrComputerNotFound
	}

	now := m.clock.Now().UTC()
	woken := false
	prevState := curState
	if curState != ports.StateRunning {
		wakeStart := m.clock.Now()
		if err := provider.Start(ctx, ref); err != nil {
			m.logLifecycle(ctx, accountID, "", runID, "wake_failed",
				slog.String("provider", comp.Provider),
				slog.String("previous_state", string(prevState)),
			)
			return ports.Endpoint{}, err
		}
		elapsed := m.clock.Now().Sub(wakeStart).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		m.wakeDuration.Record(ctx, elapsed, attribute.String("provider", comp.Provider))
		woken = true
		now = m.clock.Now().UTC()
	}

	endpoint, err := provider.Endpoint(ctx, ref)
	if err != nil {
		return ports.Endpoint{}, err
	}

	persistedPrev := ports.State(comp.State)
	comp.State = string(ports.StateRunning)
	comp.LastActiveAt = &now
	if err := m.saveComputer(ctx, comp); err != nil {
		return ports.Endpoint{}, err
	}

	m.recordStateMetric(ctx, comp.ID, comp.Provider, ports.StateRunning)

	// Publish the state event before registering runID/viewerID so a failed
	// publish never leaves an orphan active handle pinning the computer awake.
	if woken || persistedPrev != ports.StateRunning {
		if err := m.publishStateEvent(ctx, accountID, &comp, prevState, ports.StateRunning, reasonWake, now); err != nil {
			m.mu.Lock()
			act := m.ensureActivityLocked(&comp, accountID, ports.StateRunning)
			act.alwaysOn = comp.AlwaysOn
			act.state = ports.StateRunning
			act.lastActiveAt = now
			m.maybeArmIdleTimerLocked(computerID, act, now)
			m.mu.Unlock()
			return ports.Endpoint{}, err
		}
		m.logLifecycle(ctx, accountID, "", runID, "woken",
			slog.String("provider", comp.Provider),
			slog.String("previous_state", string(prevState)),
			slog.String("state", string(ports.StateRunning)),
		)
	} else {
		m.logLifecycle(ctx, accountID, "", runID, "already_running",
			slog.String("provider", comp.Provider),
			slog.String("state", string(ports.StateRunning)),
		)
	}

	m.mu.Lock()
	act := m.ensureActivityLocked(&comp, accountID, ports.StateRunning)
	act.alwaysOn = comp.AlwaysOn
	act.state = ports.StateRunning
	act.lastActiveAt = now
	if runID != "" {
		act.activeRuns[runID] = struct{}{}
	}
	if viewerID != "" {
		act.activeViews[viewerID] = struct{}{}
	}
	if len(act.activeRuns) > 0 || len(act.activeViews) > 0 || act.alwaysOn {
		cancelIdleTimerLocked(act)
		act.idleSince = time.Time{}
	} else {
		m.maybeArmIdleTimerLocked(computerID, act, now)
	}
	m.mu.Unlock()

	return endpoint, nil
}

func (m *Manager) handleIdleTimer(ctx context.Context, computerID, accountID string, gen uint64) error {
	compLock := m.computerLock(computerID)
	compLock.Lock()
	defer compLock.Unlock()

	now := m.clock.Now().UTC()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	act, ok := m.activities[computerID]
	if !ok || act.timerGen != gen || act.alwaysOn || act.state != ports.StateRunning ||
		len(act.activeRuns) > 0 || len(act.activeViews) > 0 {
		m.mu.Unlock()
		return nil
	}
	elapsed := now.Sub(act.idleSince)
	if !act.idleSince.IsZero() && elapsed < m.idleTimeout {
		m.armTimerForDurationLocked(computerID, act, m.idleTimeout-elapsed)
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	acctCtx := ports.WithAccount(ctx, accountID)
	comp, err := m.getOwnedComputer(acctCtx, accountID, computerID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		m.rearmIdleTimerAfterFailure(computerID)
		return err
	}
	if comp.AlwaysOn || ports.State(comp.State) != ports.StateRunning {
		return nil
	}

	if _, err = m.sleepComputerLocked(acctCtx, accountID, &comp, reasonIdleTimeout); err != nil {
		m.rearmIdleTimerAfterFailure(computerID)
		return err
	}
	return nil
}

func (m *Manager) rearmIdleTimerAfterFailure(computerID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	if act, ok := m.activities[computerID]; ok {
		m.maybeArmIdleTimerLocked(computerID, act, m.clock.Now().UTC())
	}
}

func (m *Manager) getOwnedComputer(ctx context.Context, accountID, computerID string) (computers.Computer, error) {
	comp, err := m.repo.Get(ctx, computerID)
	if err != nil {
		return computers.Computer{}, err
	}
	if comp.AccountID != "" && comp.AccountID != accountID {
		return computers.Computer{}, ports.ErrNotFound
	}
	return comp, nil
}

func (m *Manager) sleepComputerLocked(
	ctx context.Context,
	accountID string,
	comp *computers.Computer,
	reason string,
) (ports.State, error) {
	provider, ref, err := m.resolveProviderAndRef(comp)
	if err != nil {
		return "", err
	}

	prevState := ports.State(comp.State)
	if err := provider.Stop(ctx, ref); err != nil {
		m.logLifecycle(ctx, accountID, "", "", "sleep_failed",
			slog.String("provider", comp.Provider),
			slog.String("reason", reason),
		)
		return "", err
	}

	targetState := sleepStateForCapabilities(provider.Describe().Capabilities)
	if reported, stateErr := provider.State(ctx, ref); stateErr == nil &&
		(reported == ports.StatePaused || reported == ports.StateStopped) {
		targetState = reported
	}

	now := m.clock.Now().UTC()
	comp.State = string(targetState)
	if err := m.saveComputer(ctx, *comp); err != nil {
		return "", err
	}

	m.recordStateMetric(ctx, comp.ID, comp.Provider, targetState)

	m.mu.Lock()
	act := m.ensureActivityLocked(comp, accountID, targetState)
	act.state = targetState
	act.alwaysOn = comp.AlwaysOn
	cancelIdleTimerLocked(act)
	act.idleSince = time.Time{}
	m.mu.Unlock()

	if prevState != targetState {
		if err := m.publishStateEvent(ctx, accountID, comp, prevState, targetState, reason, now); err != nil {
			return "", err
		}
	}

	m.logLifecycle(ctx, accountID, "", "", "slept",
		slog.String("provider", comp.Provider),
		slog.String("previous_state", string(prevState)),
		slog.String("state", string(targetState)),
		slog.String("reason", reason),
	)
	return targetState, nil
}

func sleepStateForCapabilities(caps ports.Capabilities) ports.State {
	if caps.Pause {
		return ports.StatePaused
	}
	return ports.StateStopped
}

func (m *Manager) resolveProviderAndRef(comp *computers.Computer) (ports.Provider, ports.Ref, error) {
	provider, ok := m.providers[comp.Provider]
	if !ok {
		return nil, ports.Ref{}, fmt.Errorf("lifecycle: unknown provider %q: %w", comp.Provider, ports.ErrProviderUnavailable)
	}
	if comp.ProviderRef == nil || *comp.ProviderRef == "" {
		return nil, ports.Ref{}, fmt.Errorf("lifecycle: computer %q missing provider_ref: %w", comp.ID, ports.ErrInvalidInput)
	}
	region := ""
	if comp.Region != nil {
		region = *comp.Region
	}
	return provider, ports.Ref{
		Provider:    comp.Provider,
		ProviderRef: *comp.ProviderRef,
		Region:      region,
	}, nil
}

func (m *Manager) saveComputer(ctx context.Context, comp computers.Computer) error {
	if m.tx != nil {
		return m.tx.InTx(ctx, func(txCtx context.Context) error {
			return m.repo.Put(txCtx, comp)
		})
	}
	return m.repo.Put(ctx, comp)
}

func (m *Manager) publishStateEvent(
	ctx context.Context,
	accountID string,
	comp *computers.Computer,
	prevState, newState ports.State,
	reason string,
	at time.Time,
) error {
	if m.bus == nil {
		return nil
	}
	deviceID := comp.ID
	if comp.DeviceID != nil && *comp.DeviceID != "" {
		deviceID = *comp.DeviceID
	}
	env := gen.EventEnvelope{
		Type:      EventTopicComputerState,
		AccountID: accountID,
		DeviceID:  deviceID,
		Seq:       m.eventSeq.Add(1),
		Fence:     0,
		At:        at.UTC(),
	}
	ev := gen.ComputerStateEvent{
		ComputerID:    comp.ID,
		State:         string(newState),
		PreviousState: string(prevState),
		Provider:      comp.Provider,
		Reason:        reason,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return fmt.Errorf("lifecycle: encode computer.state event: %w", err)
	}
	if err := m.bus.Publish(ctx, EventTopicComputerState, payload); err != nil {
		return fmt.Errorf("lifecycle: publish computer.state event: %w", err)
	}
	return nil
}

func (m *Manager) recordStateMetric(ctx context.Context, computerID, provider string, newState ports.State) {
	m.metricsMu.Lock()
	defer m.metricsMu.Unlock()

	if prev, ok := m.lastKnownState[computerID]; ok {
		if prev.provider == provider && prev.state == newState {
			m.stateGauge.Record(ctx, m.stateCounts[provider][newState],
				attribute.String("provider", provider),
				attribute.String("state", string(newState)),
			)
			return
		}
		if prevCounts, exists := m.stateCounts[prev.provider]; exists {
			if prevCounts[prev.state] > 0 {
				prevCounts[prev.state]--
			}
			m.stateGauge.Record(ctx, prevCounts[prev.state],
				attribute.String("provider", prev.provider),
				attribute.String("state", string(prev.state)),
			)
		}
	}

	byState, exists := m.stateCounts[provider]
	if !exists {
		byState = make(map[ports.State]int64)
		m.stateCounts[provider] = byState
	}
	byState[newState]++
	m.lastKnownState[computerID] = trackedMetricState{provider: provider, state: newState}
	m.stateGauge.Record(ctx, byState[newState],
		attribute.String("provider", provider),
		attribute.String("state", string(newState)),
	)
}

func (m *Manager) computerLock(computerID string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, ok := m.compLocks[computerID]
	if !ok {
		lock = &sync.Mutex{}
		m.compLocks[computerID] = lock
	}
	return lock
}

func (m *Manager) ensureActivityLocked(comp *computers.Computer, accountID string, state ports.State) *computerActivity {
	act, ok := m.activities[comp.ID]
	if !ok {
		act = &computerActivity{
			accountID:   accountID,
			provider:    comp.Provider,
			alwaysOn:    comp.AlwaysOn,
			state:       state,
			activeRuns:  make(map[string]struct{}),
			activeViews: make(map[string]struct{}),
		}
		m.activities[comp.ID] = act
	}
	return act
}

func (m *Manager) maybeArmIdleTimerLocked(computerID string, act *computerActivity, now time.Time) {
	if m.closed || act.alwaysOn || act.state != ports.StateRunning ||
		len(act.activeRuns) > 0 || len(act.activeViews) > 0 {
		return
	}
	act.idleSince = now
	m.armTimerForDurationLocked(computerID, act, m.idleTimeout)
}

func (m *Manager) armTimerForDurationLocked(computerID string, act *computerActivity, d time.Duration) {
	if m.closed {
		return
	}
	cancelIdleTimerLocked(act)
	act.timerGen++
	gen := act.timerGen
	stopCh := make(chan struct{})
	act.stopTimer = stopCh
	accountID := act.accountID
	// Register the clock timer synchronously before releasing m.mu so fake clocks
	// always see the pending timer immediately after EndRun/ViewerClosed/Wake returns.
	afterCh := m.clock.After(d)

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		select {
		case <-afterCh:
			_ = m.handleIdleTimer(m.baseCtx, computerID, accountID, gen)
		case <-stopCh:
		case <-m.baseCtx.Done():
		}
	}()
}

func cancelIdleTimerLocked(act *computerActivity) {
	act.timerGen++
	if act.stopTimer != nil {
		close(act.stopTimer)
		act.stopTimer = nil
	}
}

func (m *Manager) logLifecycle(ctx context.Context, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	attrs := make([]any, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	m.logger.InfoContext(ctx, lifecycleLogEvent, attrs...)
}
