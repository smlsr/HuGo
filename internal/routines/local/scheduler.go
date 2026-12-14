// Package local implements hugod's local routine scheduler and reconnect fire
// reconciler (ticket RTN-SCHED-LOCAL; docs/spec/DESIGN.md §14,
// docs/spec/DOMAIN-FLOWS.md F8).
//
// Two schedulers, one run:
//   - Local-only triggers (local file, command, and local-MCP watches; local
//     app_event triggers) are evaluated by the local scheduler at all times.
//   - Clock triggers (`schedule` and `once`) are evaluated by the local
//     scheduler ONLY while hugo-cloud is unreachable. When the cloud is
//     reachable, clock triggers are deferred to the cloud scheduler.
//   - Both schedulers derive the exact same deterministic fire_id via
//     internal/routines/fire.FireID and claim it atomically through
//     ports.FireClaimer. On reconnect, local fire rows are uploaded/synced so
//     the cloud records the same fire_id and drops any pending copies.
package local

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/watch"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	syncoutbox "github.com/hugo-ai/hugo/internal/sync/outbox"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured slog event name for RTN-SCHED-LOCAL.
	LogEvent = "rtn.rtn_sched_local"

	// DefaultTickInterval bounds how long Run sleeps between evaluations when
	// no earlier clock fire is due.
	DefaultTickInterval = 15 * time.Second

	// DefaultMaxCatchUpPerEntry caps missed clock occurrences evaluated per
	// trigger in a single tick.
	DefaultMaxCatchUpPerEntry = cloud.DefaultMaxCatchUpPerEntry

	// EventTopicRoutineChanged is the bus topic signaling the local scheduler to
	// reload enabled routines after a create, update, pause, or delete.
	EventTopicRoutineChanged = cloud.EventTopicRoutineChanged

	// DefaultDeviceID is used when no cloud-linked device ID is configured.
	DefaultDeviceID = eventlog.DefaultDeviceID

	clockSkewWarnThreshold = time.Minute
)

var (
	// ErrNotOwnedLocally indicates a trigger belongs exclusively to the cloud
	// or browser extension and must not be fired by the local scheduler.
	ErrNotOwnedLocally = errors.New("routines/local: trigger is not owned by local scheduler")
)

// RunStore persists and atomically claims routine_runs rows keyed by fire_id.
// Satisfied by cloud.AdaptRunStore over *storeroutines.RoutineRunRepo.
type RunStore = cloud.RunStore

// RoutineSource lists all currently enabled routines (with their triggers) for
// the local scheduler.
type RoutineSource = cloud.RoutineSource

// RoutineSourceFunc adapts a plain function to RoutineSource.
type RoutineSourceFunc = cloud.RoutineSourceFunc

// TriggerOwnership classifies whether and when the local scheduler evaluates a
// routine trigger (docs/spec/DESIGN.md §14).
type TriggerOwnership string

const (
	// OwnershipNone means the local scheduler does not evaluate this trigger
	// (webhooks, email, page, URL watches, cloud/gateway MCP watches, SaaS app_event).
	OwnershipNone TriggerOwnership = "none"

	// OwnershipLocalAlways means the local scheduler evaluates this trigger
	// regardless of whether hugo-cloud is reachable (local file/command/MCP
	// watches, local app_event triggers).
	OwnershipLocalAlways TriggerOwnership = "local_always"

	// OwnershipOfflineClock means the local scheduler evaluates this clock
	// trigger (`schedule` or `once`) ONLY while hugo-cloud is unreachable.
	OwnershipOfflineClock TriggerOwnership = "offline_clock"
)

type appEventSpec struct {
	Owner     string `json:"owner,omitempty"`
	Placement string `json:"placement,omitempty"`
	Source    string `json:"source,omitempty"`
}

// ClassifyTrigger classifies tr into OwnershipLocalAlways, OwnershipOfflineClock,
// or OwnershipNone according to docs/spec/DESIGN.md §14.
func ClassifyTrigger(tr fire.Trigger) (TriggerOwnership, error) {
	if err := tr.Validate(); err != nil {
		return OwnershipNone, err
	}
	switch tr.Kind {
	case fire.TriggerSchedule, fire.TriggerOnce:
		return OwnershipOfflineClock, nil
	case fire.TriggerWatch:
		spec, err := watch.ParseSpec(tr.Spec)
		if err != nil {
			return OwnershipNone, err
		}
		if spec.EffectiveOwner() == watch.OwnerLocal {
			return OwnershipLocalAlways, nil
		}
		return OwnershipNone, nil
	case fire.TriggerAppEvent:
		if len(tr.Spec) == 0 {
			return OwnershipNone, nil
		}
		var spec appEventSpec
		if err := json.Unmarshal(tr.Spec, &spec); err != nil {
			return OwnershipNone, fmt.Errorf("%w: invalid app_event spec json", ports.ErrInvalidInput)
		}
		owner := strings.ToLower(strings.TrimSpace(spec.Owner))
		if owner == "local" {
			return OwnershipLocalAlways, nil
		}
		if owner == "cloud" {
			return OwnershipNone, nil
		}
		placement := strings.ToLower(strings.TrimSpace(spec.Placement))
		if placement == "local" || placement == "host" || placement == "computer" {
			return OwnershipLocalAlways, nil
		}
		source := strings.ToLower(strings.TrimSpace(spec.Source))
		if source == "local" || source == "local_mcp" {
			return OwnershipLocalAlways, nil
		}
		return OwnershipNone, nil
	default:
		return OwnershipNone, nil
	}
}

// IsLocalOnlyTrigger reports whether tr is owned exclusively by the local
// scheduler and therefore evaluated even when hugo-cloud is reachable.
func IsLocalOnlyTrigger(tr fire.Trigger) (bool, error) {
	ownership, err := ClassifyTrigger(tr)
	if err != nil {
		return false, err
	}
	return ownership == OwnershipLocalAlways, nil
}

// CloudReachability reports whether hugo-cloud is currently reachable from this
// device (for example over hugod's outbound yamux tunnel session).
type CloudReachability interface {
	CloudReachable() bool
}

// CloudReachabilityFunc adapts a function to CloudReachability.
type CloudReachabilityFunc func() bool

// CloudReachable invokes f().
func (f CloudReachabilityFunc) CloudReachable() bool {
	if f == nil {
		return false
	}
	return f()
}

// TunnelReachability adapts *tunnelclient.Client into a CloudReachability probe.
// A nil client (unlinked local desktop mode) is treated as cloud-unreachable so
// clock routines run locally offline.
func TunnelReachability(tc *tunnelclient.Client) CloudReachability {
	return CloudReachabilityFunc(func() bool {
		if tc == nil {
			return false
		}
		return tc.State() == tunnelclient.StateConnected && tc.ActiveSession() != nil
	})
}

// WatchEvaluator evaluates one local-owned watch trigger.
// *watch.Watcher satisfies this interface directly.
type WatchEvaluator interface {
	Check(ctx context.Context, routine fire.Routine, trigger fire.Trigger) (watch.CheckResult, error)
}

// ReminderTicker evaluates due calendar reminders during Scheduler.Tick
// (CAP-MEM-KV-CALENDAR-02, D-079). *calendar.Service satisfies this interface.
type ReminderTicker interface {
	TickReminders(ctx context.Context) error
}

// DispatchOutcome carries the execution result returned by a LocalDispatcher.
type DispatchOutcome struct {
	RunID    string
	Status   fire.RunStatus
	Duration time.Duration
	Error    string
}

// LocalDispatcher starts or executes a claimed routine fire locally on hugod.
type LocalDispatcher interface {
	DispatchLocal(ctx context.Context, claim fire.Claim, payload json.RawMessage) (DispatchOutcome, error)
}

// LocalDispatchFunc adapts an ordinary function to LocalDispatcher.
type LocalDispatchFunc func(ctx context.Context, claim fire.Claim, payload json.RawMessage) (DispatchOutcome, error)

// DispatchLocal invokes f(ctx, claim, payload).
func (f LocalDispatchFunc) DispatchLocal(ctx context.Context, claim fire.Claim, payload json.RawMessage) (DispatchOutcome, error) {
	if f == nil {
		return DispatchOutcome{}, fmt.Errorf("%w: local dispatcher function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, claim, payload)
}

// WrapFireDispatcher adapts a fire.Dispatcher into a LocalDispatcher that marks
// successful dispatches as fire.StatusDone.
func WrapFireDispatcher(d fire.Dispatcher) LocalDispatcher {
	if d == nil {
		return nil
	}
	return LocalDispatchFunc(func(ctx context.Context, claim fire.Claim, _ json.RawMessage) (DispatchOutcome, error) {
		if err := d.Dispatch(ctx, claim); err != nil {
			return DispatchOutcome{Status: fire.StatusFailed, Error: err.Error()}, err
		}
		return DispatchOutcome{Status: fire.StatusDone}, nil
	})
}

// TickResult describes the outcome for one evaluated trigger during Tick,
// FireClock, or FireLocalEvent.
type TickResult struct {
	FireID          string
	AccountID       string
	BotID           string
	RoutineID       string
	TriggerID       string
	TriggerKind     fire.TriggerKind
	ScheduledAt     time.Time
	Claimed         bool
	Fired           bool
	DeferredToCloud bool
	Outcome         string
	Status          fire.RunStatus
	Run             fire.RoutineRun
	Lateness        time.Duration
}

type entryKey struct {
	accountID string
	routineID string
	triggerID string
}

type clockEntry struct {
	key           entryKey
	specDigest    string
	routine       fire.Routine
	trigger       fire.Trigger
	cron          *cloud.CronSchedule
	onceAt        time.Time
	onceEvaluated bool
	watermark     time.Time
}

type localTriggerEntry struct {
	key     entryKey
	routine fire.Routine
	trigger fire.Trigger
}

// SchedulerConfig configures a local routine Scheduler.
type SchedulerConfig struct {
	// Source loads enabled routines and their triggers (required for Reload/Run).
	Source RoutineSource

	// Runs persists and atomically claims local routine_runs rows (required).
	Runs RunStore

	// Dispatcher executes claimed routine fires locally on the device (required).
	Dispatcher LocalDispatcher

	// Reachability reports whether hugo-cloud is currently reachable.
	// Defaults to always-unreachable (unlinked offline desktop mode).
	Reachability CloudReachability

	// Watcher optionally evaluates local-owned `watch` triggers (files, command,
	// local MCP) on every Tick regardless of cloud reachability.
	Watcher WatchEvaluator

	// ReminderTicker optionally processes due calendar reminders on every Tick.
	ReminderTicker ReminderTicker

	// Reconciler optionally records local fires to eventlog/outbox and uploads
	// them on reconnect so the cloud drops pending copies.
	Reconciler *Reconciler

	// DeviceID identifies the local device recorded on claimed RoutineRun rows.
	// Defaults to DefaultDeviceID.
	DeviceID string

	// TickInterval bounds the maximum idle sleep in Run (default 15s).
	TickInterval time.Duration

	// MaxCatchUpPerEntry caps missed clock occurrences evaluated per trigger
	// per Tick (default DefaultMaxCatchUpPerEntry).
	MaxCatchUpPerEntry int

	// Bus optionally subscribes to ReloadTopic to reload on routine changes.
	Bus ports.Bus

	// ReloadTopic overrides EventTopicRoutineChanged when non-empty.
	ReloadTopic string

	// Clock supplies evaluation timestamps and timers (default ports.RealClock{}).
	Clock ports.Clock

	// Telemetry optionally supplies HUGO's OpenTelemetry providers.
	Telemetry *telemetry.Providers

	// Meter optionally supplies OTel instruments (hugo.routine.fires,
	// hugo.routine.fire.lateness). Defaults to Telemetry.MeterProvider or noop.
	Meter metric.Meter

	// Logger receives secret-safe rtn.rtn_sched_local structured logs.
	// Defaults to Telemetry.Logger or slog.DiscardHandler.
	Logger *slog.Logger
}

// Scheduler evaluates local-only triggers at all times and evaluates clock
// triggers (`schedule` and `once`) ONLY while hugo-cloud is unreachable,
// claiming the exact same deterministic fire_id locally via internal/routines/fire.
type Scheduler struct {
	source             RoutineSource
	runs               RunStore
	reachability       CloudReachability
	watcher            WatchEvaluator
	reminderTicker     ReminderTicker
	reconciler         *Reconciler
	deviceID           string
	tickInterval       time.Duration
	maxCatchUpPerEntry int
	bus                ports.Bus
	reloadTopic        string
	clock              ports.Clock
	logger             *slog.Logger
	firesCounter       telemetry.Int64Counter
	latenessHist       telemetry.Float64Histogram
	workerJobs         telemetry.Int64Counter
	workerJobDuration  telemetry.Float64Histogram
	runtimeErrors      telemetry.Int64Counter

	mu           sync.Mutex
	dispatcher   LocalDispatcher
	clockEntries map[entryKey]*clockEntry
	localEntries map[entryKey]localTriggerEntry
	routines     map[string]fire.Routine // accountID + "|" + routineID
	reloadGen    uint64
	clockSkew    time.Duration
	hasClockSkew bool
	reloadCh     chan struct{}
}

// NewScheduler constructs a local routine Scheduler from cfg.
func NewScheduler(cfg SchedulerConfig) (*Scheduler, error) {
	if cfg.Runs == nil {
		return nil, fmt.Errorf("%w: local scheduler requires non-nil RunStore", ports.ErrInvalidInput)
	}
	if cfg.Dispatcher == nil {
		return nil, fmt.Errorf("%w: local scheduler requires non-nil LocalDispatcher", ports.ErrInvalidInput)
	}
	if fn, ok := cfg.Dispatcher.(LocalDispatchFunc); ok && fn == nil {
		return nil, fmt.Errorf("%w: local scheduler requires non-nil LocalDispatcher", ports.ErrInvalidInput)
	}

	reach := cfg.Reachability
	if reach == nil {
		reach = CloudReachabilityFunc(func() bool { return false })
	}
	deviceID := strings.TrimSpace(cfg.DeviceID)
	if deviceID == "" {
		deviceID = DefaultDeviceID
	}
	tickInterval := cfg.TickInterval
	if tickInterval <= 0 {
		tickInterval = DefaultTickInterval
	}
	maxCatchUp := cfg.MaxCatchUpPerEntry
	if maxCatchUp <= 0 {
		maxCatchUp = DefaultMaxCatchUpPerEntry
	}
	reloadTopic := strings.TrimSpace(cfg.ReloadTopic)
	if reloadTopic == "" {
		reloadTopic = EventTopicRoutineChanged
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		} else {
			logger = slog.New(slog.DiscardHandler)
		}
	}

	var firesCounter telemetry.Int64Counter
	var latenessHist telemetry.Float64Histogram
	var workerJobs telemetry.Int64Counter
	var workerJobDuration telemetry.Float64Histogram
	var runtimeErrors telemetry.Int64Counter
	switch {
	case cfg.Telemetry != nil && cfg.Telemetry.Instruments != nil:
		firesCounter = cfg.Telemetry.Instruments.RoutineFires
		latenessHist = cfg.Telemetry.Instruments.RoutineFireLateness
		workerJobs = cfg.Telemetry.Instruments.WorkerJobs
		workerJobDuration = cfg.Telemetry.Instruments.WorkerJobDuration
		runtimeErrors = cfg.Telemetry.Instruments.RuntimeErrors
	default:
		meter := cfg.Meter
		if meter == nil {
			if cfg.Telemetry != nil && cfg.Telemetry.MeterProvider != nil {
				meter = cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)
			} else {
				meter = noop.NewMeterProvider().Meter("hugo.routines.local")
			}
		}
		var err error
		firesCounter, err = telemetry.NewRoutineFires(meter)
		if err != nil {
			return nil, fmt.Errorf("routines/local: create hugo.routine.fires counter: %w", err)
		}
		latenessHist, err = telemetry.NewRoutineFireLateness(meter)
		if err != nil {
			return nil, fmt.Errorf("routines/local: create hugo.routine.fire.lateness histogram: %w", err)
		}
		workerJobs, _ = telemetry.NewWorkerJobs(meter)
		workerJobDuration, _ = telemetry.NewWorkerJobDuration(meter)
		runtimeErrors, _ = telemetry.NewRuntimeErrors(meter)
	}

	return &Scheduler{
		source:             cfg.Source,
		runs:               cfg.Runs,
		dispatcher:         cfg.Dispatcher,
		reachability:       reach,
		watcher:            normalizeWatcher(cfg.Watcher),
		reminderTicker:     normalizeReminderTicker(cfg.ReminderTicker),
		reconciler:         cfg.Reconciler,
		deviceID:           deviceID,
		tickInterval:       tickInterval,
		maxCatchUpPerEntry: maxCatchUp,
		bus:                cfg.Bus,
		reloadTopic:        reloadTopic,
		clock:              clk,
		logger:             logger,
		firesCounter:       firesCounter,
		latenessHist:       latenessHist,
		workerJobs:         workerJobs,
		workerJobDuration:  workerJobDuration,
		runtimeErrors:      runtimeErrors,
		clockEntries:       make(map[entryKey]*clockEntry),
		localEntries:       make(map[entryKey]localTriggerEntry),
		routines:           make(map[string]fire.Routine),
		reloadCh:           make(chan struct{}, 1),
	}, nil
}

// Reconciler returns the Reconciler attached to s, or nil if none was configured.
func (s *Scheduler) Reconciler() *Reconciler {
	if s == nil {
		return nil
	}
	return s.reconciler
}

// SetDispatcher replaces the LocalDispatcher invoked for claimed local fires
// in a concurrency-safe manner (for example wiring internal/routines/run.Executor
// onto a hugod Scheduler returned by FromApp).
func (s *Scheduler) SetDispatcher(d LocalDispatcher) error {
	if s == nil {
		return fmt.Errorf("%w: scheduler is nil", ports.ErrInvalidInput)
	}
	if d == nil {
		return fmt.Errorf("%w: local dispatcher must not be nil", ports.ErrInvalidInput)
	}
	if fn, ok := d.(LocalDispatchFunc); ok && fn == nil {
		return fmt.Errorf("%w: local dispatcher must not be nil", ports.ErrInvalidInput)
	}
	s.mu.Lock()
	s.dispatcher = d
	s.mu.Unlock()
	return nil
}

func (s *Scheduler) getDispatcher() LocalDispatcher {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dispatcher
}

// SetWatcher replaces the WatchEvaluator invoked for local watch triggers
// (`files`, `command`, local `mcp`) in a concurrency-safe manner. Passing nil
// (or a typed nil WatchEvaluator) disables local watch evaluation.
func (s *Scheduler) SetWatcher(w WatchEvaluator) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.watcher = normalizeWatcher(w)
	s.mu.Unlock()
}

// Watcher returns the currently configured WatchEvaluator, or nil if none is set.
func (s *Scheduler) Watcher() WatchEvaluator {
	return s.getWatcher()
}

func (s *Scheduler) getWatcher() WatchEvaluator {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.watcher
}

func normalizeWatcher(w WatchEvaluator) WatchEvaluator {
	if w == nil {
		return nil
	}
	rv := reflect.ValueOf(w)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		if rv.IsNil() {
			return nil
		}
	}
	return w
}

// SetReminderTicker attaches or replaces the calendar ReminderTicker evaluated
// during every Scheduler.Tick in a concurrency-safe manner.
func (s *Scheduler) SetReminderTicker(rt ReminderTicker) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.reminderTicker = normalizeReminderTicker(rt)
	s.mu.Unlock()
}

func (s *Scheduler) getReminderTicker() ReminderTicker {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reminderTicker
}

func normalizeReminderTicker(rt ReminderTicker) ReminderTicker {
	if rt == nil {
		return nil
	}
	rv := reflect.ValueOf(rt)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		if rv.IsNil() {
			return nil
		}
	}
	return rt
}

func (s *Scheduler) markLocalOrigin(ctx context.Context, botID, fireID string) {
	if s == nil || s.reconciler == nil {
		return
	}
	_ = s.reconciler.MarkLocalOrigin(ctx, botID, fireID)
}

// CloudReachable reports whether hugo-cloud is currently reachable according to
// the scheduler's CloudReachability probe.
func (s *Scheduler) CloudReachable() bool {
	if s == nil || s.reachability == nil {
		return false
	}
	return s.reachability.CloudReachable()
}

// NotifyRoutineChanged wakes a running Run loop to reload enabled routines.
func (s *Scheduler) NotifyRoutineChanged() {
	if s == nil {
		return
	}
	select {
	case s.reloadCh <- struct{}{}:
	default:
	}
}

// EntryCount returns the number of compiled clock trigger entries currently loaded.
func (s *Scheduler) EntryCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clockEntries)
}

// LocalTriggerCount returns the number of indexed local-only trigger entries.
func (s *Scheduler) LocalTriggerCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.localEntries)
}

// ObserveCloudTime compares the device clock against cloudNow at sync/connect
// time (DESIGN.md §14), recording the observed skew and logging a warning if
// drift reaches or exceeds one minute (the FireID truncation bucket).
func (s *Scheduler) ObserveCloudTime(cloudNow time.Time) time.Duration {
	if s == nil || cloudNow.IsZero() {
		return 0
	}
	localNow := s.clock.Now().UTC()
	skew := localNow.Sub(cloudNow.UTC())

	s.mu.Lock()
	s.clockSkew = skew
	s.hasClockSkew = true
	s.mu.Unlock()

	absSkew := skew
	if absSkew < 0 {
		absSkew = -absSkew
	}
	if absSkew >= clockSkewWarnThreshold {
		s.logger.Warn(LogEvent,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "clock_skew_detected"),
			slog.Int64("skew_ms", skew.Milliseconds()),
		)
	}
	return skew
}

// ClockSkew returns the last observed device-minus-cloud clock skew.
func (s *Scheduler) ClockSkew() time.Duration {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clockSkew
}

// Reload fetches all enabled routines from RoutineSource, compiles clock
// triggers (`schedule` and `once`) with IANA time zones, indexes local-only
// triggers (local watches and local app events), and preserves watermarks for
// unchanged clock trigger specs.
func (s *Scheduler) Reload(ctx context.Context) error {
	if s == nil || s.source == nil {
		return fmt.Errorf("%w: local scheduler requires non-nil RoutineSource to reload", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	routines, err := s.source.ListEnabledRoutines(ctx)
	if err != nil {
		return fmt.Errorf("routines/local: list enabled routines: %w", err)
	}

	nowMinute := s.clock.Now().UTC().Truncate(time.Minute)

	nextClock := make(map[entryKey]*clockEntry)
	nextLocal := make(map[entryKey]localTriggerEntry)
	nextRoutines := make(map[string]fire.Routine, len(routines))

	for _, raw := range routines {
		r := raw.Clone()
		r.ID = strings.TrimSpace(r.ID)
		r.AccountID = strings.TrimSpace(r.AccountID)
		r.BotID = strings.TrimSpace(r.BotID)

		if r.AccountID == "" || r.ID == "" || r.BotID == "" {
			s.logger.ErrorContext(ctx, LogEvent,
				slog.String("account_id", r.AccountID),
				slog.String("bot_id", r.BotID),
				slog.String("run_id", ""),
				slog.String("routine_id", r.ID),
				slog.String("outcome", "reload_skipped_invalid_routine"),
			)
			continue
		}
		if err := r.Validate(); err != nil {
			s.logger.ErrorContext(ctx, LogEvent,
				slog.String("account_id", r.AccountID),
				slog.String("bot_id", r.BotID),
				slog.String("run_id", ""),
				slog.String("routine_id", r.ID),
				slog.String("outcome", "reload_skipped_invalid_routine"),
			)
			continue
		}

		nextRoutines[routineMapKey(r.AccountID, r.ID)] = r
		if !r.Enabled {
			continue
		}

		for _, tr := range r.Triggers {
			tr = tr.Clone()
			tr.ID = strings.TrimSpace(tr.ID)
			if tr.RoutineID == "" {
				tr.RoutineID = r.ID
			}
			if tr.AccountID == "" {
				tr.AccountID = r.AccountID
			}

			ownership, ownErr := ClassifyTrigger(tr)
			if ownErr != nil {
				s.logger.ErrorContext(ctx, LogEvent,
					slog.String("account_id", r.AccountID),
					slog.String("bot_id", r.BotID),
					slog.String("run_id", ""),
					slog.String("routine_id", r.ID),
					slog.String("trigger_id", tr.ID),
					slog.String("trigger_kind", string(tr.Kind)),
					slog.String("outcome", "reload_skipped_invalid_trigger"),
				)
				continue
			}

			key := entryKey{
				accountID: r.AccountID,
				routineID: r.ID,
				triggerID: tr.ID,
			}

			switch ownership {
			case OwnershipLocalAlways:
				nextLocal[key] = localTriggerEntry{
					key:     key,
					routine: r,
					trigger: tr,
				}
			case OwnershipOfflineClock:
				digest := string(tr.Kind) + "|" + string(tr.Spec)
				entry := &clockEntry{
					key:        key,
					specDigest: digest,
					routine:    r,
					trigger:    tr,
					watermark:  nowMinute.Add(-time.Minute),
				}
				switch tr.Kind {
				case fire.TriggerSchedule:
					sched, parseErr := cloud.ParseScheduleSpec(tr.Spec)
					if parseErr != nil {
						s.logger.ErrorContext(ctx, LogEvent,
							slog.String("account_id", r.AccountID),
							slog.String("bot_id", r.BotID),
							slog.String("run_id", ""),
							slog.String("routine_id", r.ID),
							slog.String("trigger_id", tr.ID),
							slog.String("outcome", "bad_schedule"),
						)
						continue
					}
					entry.cron = sched
				case fire.TriggerOnce:
					at, parseErr := cloud.ParseOnceSpec(tr.Spec)
					if parseErr != nil {
						s.logger.ErrorContext(ctx, LogEvent,
							slog.String("account_id", r.AccountID),
							slog.String("bot_id", r.BotID),
							slog.String("run_id", ""),
							slog.String("routine_id", r.ID),
							slog.String("trigger_id", tr.ID),
							slog.String("outcome", "bad_once"),
						)
						continue
					}
					entry.onceAt = at
				}
				nextClock[key] = entry
			}
		}
	}

	s.mu.Lock()
	for key, entry := range nextClock {
		if prev, exists := s.clockEntries[key]; exists && prev.specDigest == entry.specDigest {
			entry.watermark = prev.watermark
			entry.onceEvaluated = prev.onceEvaluated
		}
	}
	s.clockEntries = nextClock
	s.localEntries = nextLocal
	s.routines = nextRoutines
	s.reloadGen++
	s.mu.Unlock()

	return nil
}

// Tick evaluates:
//  1. All local-only watch triggers (when Watcher is configured), ALWAYS —
//     whether hugo-cloud is reachable or unreachable.
//  2. All due clock triggers (`schedule` and `once`), ONLY while hugo-cloud is
//     unreachable. When hugo-cloud is reachable, clock triggers are never
//     claimed or dispatched locally; their watermarks advance so a later
//     disconnect does not retroactively double-fire minutes the cloud handled.
func (s *Scheduler) Tick(ctx context.Context) (tickResults []TickResult, tickErr error) {
	if s == nil || s.runs == nil || s.getDispatcher() == nil {
		return nil, fmt.Errorf("%w: local scheduler is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tickStart := s.clock.Now().UTC()
	defer func() {
		durMs := float64(s.clock.Now().UTC().Sub(tickStart).Microseconds()) / 1000.0
		if durMs < 0 {
			durMs = 0
		}
		outcome := "ok"
		if tickErr != nil {
			outcome = "error"
			s.runtimeErrors.Add(ctx, 1,
				attribute.String("component", "scheduler"),
				attribute.String("error_kind", "internal"),
			)
		}
		s.workerJobs.Add(ctx, 1,
			attribute.String("worker_kind", "local_scheduler"),
			attribute.String("outcome", outcome),
		)
		s.workerJobDuration.Record(ctx, durMs,
			attribute.String("worker_kind", "local_scheduler"),
			attribute.String("outcome", outcome),
		)
	}()

	now := s.clock.Now().UTC()
	nowMinute := now.Truncate(time.Minute)

	type dueClock struct {
		routine     fire.Routine
		trigger     fire.Trigger
		scheduledAt time.Time
	}

	var (
		watcher      WatchEvaluator
		localWatches []localTriggerEntry
		dueClocks    []dueClock
	)

	s.mu.Lock()
	watcher = s.watcher
	if watcher != nil {
		for _, le := range s.localEntries {
			if le.trigger.Kind == fire.TriggerWatch {
				localWatches = append(localWatches, localTriggerEntry{
					key:     le.key,
					routine: le.routine.Clone(),
					trigger: le.trigger.Clone(),
				})
			}
		}
	}
	for _, entry := range s.clockEntries {
		switch entry.trigger.Kind {
		case fire.TriggerSchedule:
			if entry.cron == nil {
				continue
			}
			cursor := entry.watermark
			count := 0
			for count < s.maxCatchUpPerEntry {
				next, ok := entry.cron.Next(cursor)
				if !ok || next.After(nowMinute) {
					break
				}
				dueClocks = append(dueClocks, dueClock{
					routine:     entry.routine.Clone(),
					trigger:     entry.trigger.Clone(),
					scheduledAt: next,
				})
				cursor = next
				count++
			}
			if count == s.maxCatchUpPerEntry && cursor.Before(nowMinute) {
				s.logger.WarnContext(ctx, LogEvent,
					slog.String("account_id", entry.routine.AccountID),
					slog.String("bot_id", entry.routine.BotID),
					slog.String("run_id", ""),
					slog.String("routine_id", entry.routine.ID),
					slog.String("trigger_id", entry.trigger.ID),
					slog.String("outcome", "catchup_capped"),
				)
				cursor = nowMinute
			}
			if cursor.After(entry.watermark) {
				entry.watermark = cursor
			}

		case fire.TriggerOnce:
			if entry.onceEvaluated || entry.onceAt.IsZero() || entry.onceAt.After(nowMinute) {
				continue
			}
			entry.onceEvaluated = true
			dueClocks = append(dueClocks, dueClock{
				routine:     entry.routine.Clone(),
				trigger:     entry.trigger.Clone(),
				scheduledAt: entry.onceAt,
			})
		}
	}
	s.mu.Unlock()

	results := make([]TickResult, 0, len(localWatches)+len(dueClocks))
	var errs []error

	// Step 1: Local-only watch triggers fire ALWAYS (online or offline).
	for _, lw := range localWatches {
		acctCtx := ports.WithAccount(ctx, lw.routine.AccountID)
		res, checkErr := watcher.Check(acctCtx, lw.routine, lw.trigger)
		if checkErr != nil {
			errs = append(errs, checkErr)
			if failErr := s.finalizeWatchFailure(acctCtx, lw, res); failErr != nil {
				errs = append(errs, failErr)
			}
			continue
		}
		if res.Fired {
			tickRes, finErr := s.finalizeWatchFire(acctCtx, lw, res)
			if finErr != nil {
				errs = append(errs, finErr)
			}
			results = append(results, tickRes)
		}
	}

	// Step 2: Clock triggers (`schedule` and `once`) fire ONLY while cloud is unreachable.
	for _, item := range dueClocks {
		acctCtx := ports.WithAccount(ctx, item.routine.AccountID)
		res, err := s.FireClock(acctCtx, item.routine, item.trigger, item.scheduledAt)
		if err != nil {
			errs = append(errs, err)
		}
		if res.FireID != "" || res.DeferredToCloud {
			results = append(results, res)
		}
	}

	// Step 3: Due calendar reminders fire with `run_mode.unattended = check_in`.
	if rt := s.getReminderTicker(); rt != nil {
		if remErr := rt.TickReminders(ctx); remErr != nil {
			errs = append(errs, remErr)
		}
	}

	return results, errors.Join(errs...)
}

// FireClock evaluates a single clock trigger (`schedule` or `once`) at
// scheduledAt. When hugo-cloud is reachable, FireClock neither claims nor
// dispatches the fire and returns DeferredToCloud=true (AC-2). When hugo-cloud
// is unreachable, FireClock computes the exact same deterministic fire_id via
// internal/routines/fire, claims it atomically, executes it locally (unless
// beyond its lateness window), and records it for reconnect reconciliation.
func (s *Scheduler) FireClock(
	ctx context.Context,
	routine fire.Routine,
	trigger fire.Trigger,
	scheduledAt time.Time,
) (TickResult, error) {
	if s == nil || s.runs == nil || s.getDispatcher() == nil {
		return TickResult{}, fmt.Errorf("%w: local scheduler is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return TickResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return TickResult{}, err
	}
	if err := routine.Validate(); err != nil {
		return TickResult{}, err
	}
	if err := trigger.Validate(); err != nil {
		return TickResult{}, err
	}
	if !trigger.Kind.IsClock() {
		return TickResult{}, fmt.Errorf("%w: trigger kind %q is not a clock trigger", ErrNotOwnedLocally, trigger.Kind)
	}
	if rAcct := strings.TrimSpace(routine.AccountID); rAcct != "" && rAcct != accountID {
		return TickResult{}, ports.ErrConflict
	}
	if tAcct := strings.TrimSpace(trigger.AccountID); tAcct != "" && tAcct != accountID {
		return TickResult{}, ports.ErrConflict
	}

	now := s.clock.Now().UTC()
	if scheduledAt.IsZero() {
		scheduledAt = now
	}
	schedMinute := scheduledAt.UTC().Truncate(time.Minute)
	fireID := fire.FireID(routine.ID, trigger.ID, schedMinute, "")

	// AC-2: Never fire clock triggers locally while hugo-cloud is reachable.
	if s.CloudReachable() {
		s.recordFireMetrics(ctx, "deferred_to_cloud", trigger.Kind, 0)
		s.logOutcome(ctx, accountID, routine.BotID, fire.RoutineRun{
			FireID:      fireID,
			AccountID:   accountID,
			RoutineID:   routine.ID,
			TriggerID:   trigger.ID,
			ScheduledAt: schedMinute,
		}, "deferred_to_cloud", trigger.Kind, 0)
		return TickResult{
			FireID:          fireID,
			AccountID:       accountID,
			BotID:           strings.TrimSpace(routine.BotID),
			RoutineID:       routine.ID,
			TriggerID:       trigger.ID,
			TriggerKind:     trigger.Kind,
			ScheduledAt:     schedMinute,
			Claimed:         false,
			Fired:           false,
			DeferredToCloud: true,
			Outcome:         "deferred_to_cloud",
		}, nil
	}

	window, err := cloud.LatenessWindowFromTrigger(trigger)
	if err != nil {
		return TickResult{}, err
	}
	eval, err := cloud.EvaluateLateness(trigger.Kind, schedMinute, now, window)
	if err != nil {
		return TickResult{}, err
	}

	return s.claimAndDispatch(ctx, accountID, routine, trigger, schedMinute, "", nil, eval, true)
}

// FireLocalEvent fires a local-only trigger (such as a local watch or local
// app_event) ALWAYS — regardless of whether hugo-cloud is reachable — claiming
// its deterministic fire_id via internal/routines/fire and recording it for
// cloud reconciliation. Returns ErrNotOwnedLocally for cloud-only or clock triggers.
func (s *Scheduler) FireLocalEvent(
	ctx context.Context,
	routine fire.Routine,
	trigger fire.Trigger,
	eventID string,
	payload json.RawMessage,
) (TickResult, error) {
	if s == nil || s.runs == nil || s.getDispatcher() == nil {
		return TickResult{}, fmt.Errorf("%w: local scheduler is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return TickResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return TickResult{}, err
	}
	if err := routine.Validate(); err != nil {
		return TickResult{}, err
	}
	ownership, err := ClassifyTrigger(trigger)
	if err != nil {
		return TickResult{}, err
	}
	if ownership != OwnershipLocalAlways {
		return TickResult{}, fmt.Errorf("%w: trigger %q (%s) has ownership %s", ErrNotOwnedLocally, trigger.ID, trigger.Kind, ownership)
	}
	if rAcct := strings.TrimSpace(routine.AccountID); rAcct != "" && rAcct != accountID {
		return TickResult{}, ports.ErrConflict
	}
	if tAcct := strings.TrimSpace(trigger.AccountID); tAcct != "" && tAcct != accountID {
		return TickResult{}, ports.ErrConflict
	}
	if len(payload) > 0 && !json.Valid(payload) {
		return TickResult{}, fmt.Errorf("%w: local trigger payload must be valid JSON", ports.ErrInvalidInput)
	}

	now := s.clock.Now().UTC()
	eval := cloud.LatenessEvaluation{
		ScheduledAt: now,
		EvaluatedAt: now,
	}
	return s.claimAndDispatch(ctx, accountID, routine, trigger, now, eventID, payload, eval, false)
}

func (s *Scheduler) claimAndDispatch(
	ctx context.Context,
	accountID string,
	routine fire.Routine,
	trigger fire.Trigger,
	scheduledAt time.Time,
	eventID string,
	payload json.RawMessage,
	eval cloud.LatenessEvaluation,
	isClock bool,
) (TickResult, error) {
	initialStatus := fire.StatusFired
	if eval.TooLate {
		initialStatus = fire.StatusSkippedLate
	}

	var (
		dispatchOutcome DispatchOutcome
		dispatchErr     error
	)

	disp := s.getDispatcher()
	if disp == nil {
		return TickResult{}, fmt.Errorf("%w: local scheduler dispatcher is nil", ports.ErrInvalidInput)
	}

	firer, err := fire.New(
		s.runs,
		fire.DispatchFunc(func(callCtx context.Context, claim fire.Claim) error {
			s.markLocalOrigin(callCtx, routine.BotID, claim.FireID)
			if eval.TooLate {
				return nil
			}
			dispatchOutcome, dispatchErr = disp.DispatchLocal(callCtx, claim, slices.Clone(payload))
			return dispatchErr
		}),
		fire.WithClock(s.clock),
		fire.WithLogger(s.logger),
		fire.WithInitialStatus(initialStatus),
	)
	if err != nil {
		return TickResult{}, err
	}

	fireRes, err := firer.Fire(ctx, fire.Request{
		Routine:       routine,
		Trigger:       trigger,
		ScheduledAt:   scheduledAt,
		EventID:       eventID,
		InitialStatus: initialStatus,
		DeviceID:      s.deviceID,
	})
	if !fireRes.Claimed {
		if err != nil {
			s.recordFireMetrics(ctx, "error", trigger.Kind, eval.Lateness)
			s.logOutcome(ctx, accountID, routine.BotID, fireRes.Run, "claim_error", trigger.Kind, eval.Lateness)
			return TickResult{
				FireID:      fireRes.FireID,
				AccountID:   accountID,
				BotID:       strings.TrimSpace(routine.BotID),
				RoutineID:   routine.ID,
				TriggerID:   trigger.ID,
				TriggerKind: trigger.Kind,
				ScheduledAt: scheduledAt,
				Claimed:     false,
				Fired:       false,
				Outcome:     "claim_error",
				Run:         fireRes.Run,
				Lateness:    eval.Lateness,
			}, err
		}
		s.recordFireMetrics(ctx, "duplicate", trigger.Kind, eval.Lateness)
		s.logOutcome(ctx, accountID, routine.BotID, fireRes.Run, "duplicate", trigger.Kind, eval.Lateness)
		return TickResult{
			FireID:      fireRes.FireID,
			AccountID:   accountID,
			BotID:       strings.TrimSpace(routine.BotID),
			RoutineID:   routine.ID,
			TriggerID:   trigger.ID,
			TriggerKind: trigger.Kind,
			ScheduledAt: scheduledAt,
			Claimed:     false,
			Fired:       false,
			Outcome:     "duplicate",
			Status:      fireRes.Run.Status,
			Run:         fireRes.Run,
			Lateness:    eval.Lateness,
		}, nil
	}

	updated := fireRes.Run.Clone()
	updated.AccountID = accountID
	devCopy := s.deviceID
	updated.DeviceID = &devCopy
	if sanitizedRunID := sanitizeOptionalULID(dispatchOutcome.RunID); sanitizedRunID != nil {
		updated.RunID = sanitizedRunID
	}

	var outcome string
	var fired bool
	switch {
	case eval.TooLate:
		updated.Status = fire.StatusSkippedLate
		outcome = "skipped_late"
		fired = false
	case dispatchErr != nil:
		updated.Status = fire.StatusFailed
		outcome = "dispatch_error"
		fired = false
	default:
		if dispatchOutcome.Status != "" && dispatchOutcome.Status.Valid() {
			updated.Status = dispatchOutcome.Status
		} else {
			updated.Status = fire.StatusDone
		}
		fired = true
		switch {
		case isClock && eval.Late:
			outcome = "fired_offline_late"
		case isClock:
			outcome = "fired_offline"
		default:
			outcome = "fired_local"
		}
	}

	var postErrs []error
	if dispatchErr != nil {
		postErrs = append(postErrs, dispatchErr)
	}
	if putErr := s.runs.Put(ctx, updated); putErr != nil {
		postErrs = append(postErrs, putErr)
	}
	if s.reconciler != nil {
		if recErr := s.reconciler.RecordLocalFire(ctx, routine.BotID, updated); recErr != nil {
			postErrs = append(postErrs, recErr)
		}
	}

	s.recordFireMetrics(ctx, outcome, trigger.Kind, eval.Lateness)
	s.logOutcome(ctx, accountID, routine.BotID, updated, outcome, trigger.Kind, eval.Lateness)

	return TickResult{
		FireID:      updated.FireID,
		AccountID:   accountID,
		BotID:       strings.TrimSpace(routine.BotID),
		RoutineID:   updated.RoutineID,
		TriggerID:   updated.TriggerID,
		TriggerKind: trigger.Kind,
		ScheduledAt: updated.ScheduledAt,
		Claimed:     true,
		Fired:       fired,
		Outcome:     outcome,
		Status:      updated.Status,
		Run:         updated,
		Lateness:    eval.Lateness,
	}, errors.Join(postErrs...)
}

// finalizeWatchFire reloads and persists the authoritative post-dispatch
// RoutineRun after a local watch trigger fires, ensuring stale pending status
// or missing device/account/run metadata is resolved before RecordLocalFire.
func (s *Scheduler) finalizeWatchFire(ctx context.Context, lw localTriggerEntry, res watch.CheckResult) (TickResult, error) {
	fireID := strings.TrimSpace(res.FireID)
	if fireID == "" {
		fireID = strings.TrimSpace(res.FireResult.FireID)
	}
	if fireID == "" {
		fireID = strings.TrimSpace(res.FireResult.Run.FireID)
	}

	var (
		runRec       fire.RoutineRun
		needsPersist bool
	)

	if fireID != "" && s.runs != nil {
		stored, getErr := s.runs.Get(ctx, fireID)
		switch {
		case getErr == nil:
			runRec = stored.Clone()
			// Inherit valid post-dispatch metadata from CheckResult.FireResult.Run if
			// the watcher populated it without writing back to the store.
			if runRec.RunID == nil && res.FireResult.Run.RunID != nil {
				if sanitized := sanitizeULIDPtr(res.FireResult.Run.RunID); sanitized != nil {
					runRec.RunID = sanitized
					needsPersist = true
				}
			}
			if (runRec.Status == "" || runRec.Status == fire.StatusPending) &&
				res.FireResult.Run.Status != "" &&
				res.FireResult.Run.Status != fire.StatusPending &&
				res.FireResult.Run.Status.Valid() {
				runRec.Status = res.FireResult.Run.Status
				needsPersist = true
			}
		case errors.Is(getErr, ports.ErrNotFound):
			runRec = res.FireResult.Run.Clone()
			needsPersist = true
		default:
			runRec = res.FireResult.Run.Clone()
		}
	} else {
		runRec = res.FireResult.Run.Clone()
	}

	if runRec.FireID == "" && fireID != "" {
		runRec.FireID = fireID
		needsPersist = true
	}
	if runRec.AccountID == "" {
		runRec.AccountID = lw.routine.AccountID
		needsPersist = true
	}
	if runRec.RoutineID == "" {
		runRec.RoutineID = lw.routine.ID
		needsPersist = true
	}
	if runRec.TriggerID == "" {
		runRec.TriggerID = lw.trigger.ID
		needsPersist = true
	}
	if runRec.ScheduledAt.IsZero() {
		runRec.ScheduledAt = s.clock.Now().UTC()
		needsPersist = true
	}
	if runRec.CreatedAt.IsZero() {
		runRec.CreatedAt = s.clock.Now().UTC()
		needsPersist = true
	}
	if runRec.DeviceID == nil || strings.TrimSpace(*runRec.DeviceID) == "" {
		dev := s.deviceID
		runRec.DeviceID = &dev
		needsPersist = true
	}
	if sanitizedRunID := sanitizeULIDPtr(runRec.RunID); !strPtrEqual(runRec.RunID, sanitizedRunID) {
		runRec.RunID = sanitizedRunID
		needsPersist = true
	}
	if runRec.Status == "" || runRec.Status == fire.StatusPending || !runRec.Status.Valid() {
		runRec.Status = fire.StatusFired
		needsPersist = true
	}

	var postErrs []error
	if needsPersist && runRec.FireID != "" && s.runs != nil {
		if putErr := s.runs.Put(ctx, runRec); putErr != nil {
			postErrs = append(postErrs, putErr)
		}
	}
	if s.reconciler != nil && runRec.FireID != "" {
		if recErr := s.reconciler.RecordLocalFire(ctx, lw.routine.BotID, runRec); recErr != nil {
			postErrs = append(postErrs, recErr)
		}
	}

	s.logOutcome(ctx, lw.routine.AccountID, lw.routine.BotID, runRec, "fired_local_watch", fire.TriggerWatch, 0)
	return TickResult{
		FireID:      runRec.FireID,
		AccountID:   lw.routine.AccountID,
		BotID:       lw.routine.BotID,
		RoutineID:   lw.routine.ID,
		TriggerID:   lw.trigger.ID,
		TriggerKind: fire.TriggerWatch,
		ScheduledAt: runRec.ScheduledAt,
		Claimed:     res.FireResult.Claimed,
		Fired:       true,
		Outcome:     "fired_local_watch",
		Status:      runRec.Status,
		Run:         runRec,
	}, errors.Join(postErrs...)
}

// finalizeWatchFailure persists a terminal failed status when a watch check
// claimed a fire_id before its dispatcher failed, preventing stale pending rows.
func (s *Scheduler) finalizeWatchFailure(ctx context.Context, lw localTriggerEntry, res watch.CheckResult) error {
	if !res.FireResult.Claimed {
		return nil
	}
	fireID := strings.TrimSpace(res.FireID)
	if fireID == "" {
		fireID = strings.TrimSpace(res.FireResult.FireID)
	}
	if fireID == "" {
		fireID = strings.TrimSpace(res.FireResult.Run.FireID)
	}
	if fireID == "" {
		return nil
	}

	var (
		runRec       fire.RoutineRun
		needsPersist bool
	)
	if s.runs != nil {
		stored, getErr := s.runs.Get(ctx, fireID)
		if getErr == nil {
			runRec = stored.Clone()
		} else {
			runRec = res.FireResult.Run.Clone()
			needsPersist = true
		}
	} else {
		runRec = res.FireResult.Run.Clone()
	}

	if runRec.FireID == "" {
		runRec.FireID = fireID
		needsPersist = true
	}
	if runRec.AccountID == "" {
		runRec.AccountID = lw.routine.AccountID
		needsPersist = true
	}
	if runRec.RoutineID == "" {
		runRec.RoutineID = lw.routine.ID
		needsPersist = true
	}
	if runRec.TriggerID == "" {
		runRec.TriggerID = lw.trigger.ID
		needsPersist = true
	}
	if runRec.ScheduledAt.IsZero() {
		runRec.ScheduledAt = s.clock.Now().UTC()
		needsPersist = true
	}
	if runRec.CreatedAt.IsZero() {
		runRec.CreatedAt = s.clock.Now().UTC()
		needsPersist = true
	}
	if runRec.DeviceID == nil || strings.TrimSpace(*runRec.DeviceID) == "" {
		dev := s.deviceID
		runRec.DeviceID = &dev
		needsPersist = true
	}
	if sanitizedRunID := sanitizeULIDPtr(runRec.RunID); !strPtrEqual(runRec.RunID, sanitizedRunID) {
		runRec.RunID = sanitizedRunID
		needsPersist = true
	}
	if !runRec.Status.IsTerminal() {
		runRec.Status = fire.StatusFailed
		needsPersist = true
	}

	var errs []error
	if needsPersist && s.runs != nil {
		if putErr := s.runs.Put(ctx, runRec); putErr != nil {
			errs = append(errs, putErr)
		}
	}
	if s.reconciler != nil {
		if recErr := s.reconciler.RecordLocalFire(ctx, lw.routine.BotID, runRec); recErr != nil {
			errs = append(errs, recErr)
		}
	}
	return errors.Join(errs...)
}

// newWatchDispatcher bridges internal/routines/watch fires into the Scheduler's
// active LocalDispatcher (resolved dynamically under mutex so late SetDispatcher
// overrides apply immediately) and persists post-dispatch RoutineRun state.
func (s *Scheduler) newWatchDispatcher() watch.Dispatcher {
	return watch.DispatchFunc(func(ctx context.Context, ev watch.FireEvent) error {
		accountID := strings.TrimSpace(ev.Claim.AccountID)
		if accountID == "" {
			accountID = strings.TrimSpace(ev.Claim.Routine.AccountID)
		}
		callCtx := ctx
		if accountID != "" {
			callCtx = ports.WithAccount(ctx, accountID)
		}
		fireID := strings.TrimSpace(ev.Claim.FireID)
		s.markLocalOrigin(callCtx, ev.Claim.Routine.BotID, fireID)

		disp := s.getDispatcher()
		if disp == nil {
			return fmt.Errorf("%w: local scheduler dispatcher is nil", ports.ErrInvalidInput)
		}

		var payload json.RawMessage
		if b, err := json.Marshal(ev.Change); err == nil {
			payload = b
		}
		outcome, dispatchErr := disp.DispatchLocal(callCtx, ev.Claim, payload)

		if fireID != "" && s.runs != nil {
			updated, err := s.runs.Get(callCtx, fireID)
			if err != nil {
				updated = fire.RoutineRun{
					FireID:      fireID,
					AccountID:   accountID,
					RoutineID:   ev.Claim.Routine.ID,
					TriggerID:   ev.Claim.Trigger.ID,
					ScheduledAt: ev.Claim.ScheduledAt.UTC(),
					CreatedAt:   s.clock.Now().UTC(),
				}
			}
			if updated.FireID == "" {
				updated.FireID = fireID
			}
			if updated.AccountID == "" {
				updated.AccountID = accountID
			}
			if updated.RoutineID == "" {
				updated.RoutineID = ev.Claim.Routine.ID
			}
			if updated.TriggerID == "" {
				updated.TriggerID = ev.Claim.Trigger.ID
			}
			if updated.ScheduledAt.IsZero() {
				updated.ScheduledAt = ev.Claim.ScheduledAt.UTC()
			}
			if updated.CreatedAt.IsZero() {
				updated.CreatedAt = s.clock.Now().UTC()
			}
			devCopy := s.deviceID
			updated.DeviceID = &devCopy
			if sanitizedRunID := sanitizeOptionalULID(outcome.RunID); sanitizedRunID != nil {
				updated.RunID = sanitizedRunID
			}
			switch {
			case dispatchErr != nil:
				updated.Status = fire.StatusFailed
			case outcome.Status != "" && outcome.Status.Valid():
				updated.Status = outcome.Status
			default:
				updated.Status = fire.StatusDone
			}
			if putErr := s.runs.Put(callCtx, updated); putErr != nil && dispatchErr == nil {
				return putErr
			}
		}

		return dispatchErr
	})
}

func strPtrEqual(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// Run runs the local scheduler loop until ctx is canceled:
//   - performs an initial Reload and Tick,
//   - subscribes to ReloadTopic on Bus (when configured) to reload immediately
//     on routine changes,
//   - wakes at the earliest next due clock fire (bounded by TickInterval).
func (s *Scheduler) Run(ctx context.Context) error {
	if s == nil || s.source == nil || s.runs == nil || s.getDispatcher() == nil {
		return fmt.Errorf("%w: local scheduler is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if err := s.Reload(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}

	var (
		sub   ports.Subscription
		busCh <-chan ports.BusMessage
	)
	if s.bus != nil {
		var err error
		sub, err = s.bus.Subscribe(ctx, s.reloadTopic)
		if err != nil {
			return fmt.Errorf("routines/local: subscribe %q: %w", s.reloadTopic, err)
		}
		defer func() { _ = sub.Unsubscribe() }()
		busCh = sub.Messages()
	}

	_, _ = s.Tick(ctx)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		wait := s.nextWaitDuration()
		timerCh := s.clock.After(wait)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timerCh:
			_, _ = s.Tick(ctx)
		case <-s.reloadCh:
			if err := s.Reload(ctx); err == nil {
				_, _ = s.Tick(ctx)
			}
		case _, ok := <-busCh:
			if !ok {
				busCh = nil
				continue
			}
			if err := s.Reload(ctx); err == nil {
				_, _ = s.Tick(ctx)
			}
		}
	}
}

func (s *Scheduler) nextWaitDuration() time.Duration {
	now := s.clock.Now().UTC()
	wait := s.tickInterval

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, entry := range s.clockEntries {
		var next time.Time
		var ok bool
		switch entry.trigger.Kind {
		case fire.TriggerSchedule:
			if entry.cron != nil {
				next, ok = entry.cron.Next(entry.watermark)
			}
		case fire.TriggerOnce:
			if !entry.onceEvaluated && !entry.onceAt.IsZero() {
				next, ok = entry.onceAt, true
			}
		}
		if !ok {
			continue
		}
		d := next.Sub(now)
		if d <= 0 {
			return time.Millisecond
		}
		if d < wait {
			wait = d
		}
	}
	return wait
}

func (s *Scheduler) recordFireMetrics(
	ctx context.Context,
	result string,
	kind fire.TriggerKind,
	lateness time.Duration,
) {
	triggerKind := string(kind)
	if triggerKind == "" {
		triggerKind = string(fire.TriggerSchedule)
	}
	// Cardinality budget: ONLY bounded low-cardinality attributes (zero entity IDs).
	s.firesCounter.Add(ctx, 1,
		attribute.String("result", result),
		attribute.String("trigger_kind", triggerKind),
	)
	if result == "fired_offline" || result == "fired_offline_late" || result == "skipped_late" {
		secs := lateness.Seconds()
		if secs < 0 {
			secs = 0
		}
		s.latenessHist.Record(ctx, secs,
			attribute.String("trigger_kind", triggerKind),
		)
	}
}

func (s *Scheduler) logOutcome(
	ctx context.Context,
	accountID, botID string,
	run fire.RoutineRun,
	outcome string,
	triggerKind fire.TriggerKind,
	lateness time.Duration,
) {
	if s == nil || s.logger == nil {
		return
	}
	runID := ""
	if run.RunID != nil {
		runID = *run.RunID
	}
	attrs := []any{
		slog.String("account_id", accountID),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", runID),
		slog.String("routine_id", run.RoutineID),
		slog.String("trigger_id", run.TriggerID),
		slog.String("fire_id", run.FireID),
		slog.String("outcome", outcome),
	}
	if triggerKind != "" {
		attrs = append(attrs, slog.String("trigger_kind", string(triggerKind)))
	}
	if lateness > 0 {
		attrs = append(attrs, slog.Float64("lateness_s", lateness.Seconds()))
	}
	s.logger.InfoContext(ctx, LogEvent, attrs...)
}

func routineMapKey(accountID, routineID string) string {
	return accountID + "|" + routineID
}

// --- hugod composition-root wiring (cmd/hugod/wire.go) ---

var (
	wiredSchedulersMu sync.RWMutex
	wiredSchedulers   = make(map[*app.App]*Scheduler)
)

// FromApp returns the local routine Scheduler wired onto hugod's App, or nil.
func FromApp(a *app.App) *Scheduler {
	if a == nil {
		return nil
	}
	wiredSchedulersMu.RLock()
	defer wiredSchedulersMu.RUnlock()
	return wiredSchedulers[a]
}

// Wire attaches the local routine Scheduler and reconnect Reconciler to hugod's
// App composition root (cmd/hugod/wire.go). When SQLite is disabled (e.g.
// SkipSQLite in route-only tests), Wire returns nil cleanly.
func Wire(a *app.App) error {
	if a == nil || a.Store == nil {
		return nil
	}
	sqlDB := a.Store.DB()
	if sqlDB == nil {
		return nil
	}

	baseLogger := a.Logger
	if baseLogger == nil {
		baseLogger = slog.New(slog.DiscardHandler)
	}

	routineStore, err := storeroutines.New(
		storeroutines.DialectSQLite,
		sqlDB,
		storeroutines.WithLogger(baseLogger),
	)
	if err != nil {
		return fmt.Errorf("routines/local wire: init routine store: %w", err)
	}

	runStore, err := cloud.AdaptRunStore(
		routineStore.Runs(),
		func(r fire.RoutineRun) storeroutines.RoutineRun {
			return storeroutines.RoutineRun{
				FireID:      r.FireID,
				AccountID:   r.AccountID,
				RoutineID:   r.RoutineID,
				TriggerID:   r.TriggerID,
				ScheduledAt: r.ScheduledAt,
				Status:      string(r.Status),
				RunID:       cloneStrPtr(r.RunID),
				DeviceID:    cloneStrPtr(r.DeviceID),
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
				RunID:       cloneStrPtr(row.RunID),
				DeviceID:    cloneStrPtr(row.DeviceID),
				CreatedAt:   row.CreatedAt,
			}
		},
	)
	if err != nil {
		return fmt.Errorf("routines/local wire: adapt routine run store: %w", err)
	}

	tc := tunnelclient.FromApp(a)
	el := eventlog.FromApp(a)
	ob := syncoutbox.FromApp(a)

	deviceID := DefaultDeviceID
	if tc != nil {
		if id := strings.TrimSpace(tc.Status().DeviceID); id != "" {
			deviceID = id
		}
	}

	source := newSQLiteRoutineSource(sqlDB, routineStore)

	var evAppender EventAppender
	if el != nil {
		evAppender = el
	}
	var obNotifier OutboxNotifier
	if ob != nil {
		obNotifier = ob
	}

	rec, err := NewReconciler(ReconcilerConfig{
		Runs:           runStore,
		Events:         evAppender,
		Outbox:         obNotifier,
		DB:             sqlDB,
		EventsSharesDB: el != nil,
		DeviceID:       deviceID,
		Clock:          a.Clock,
		Logger:         baseLogger,
		BotLookup: func(ctx context.Context, routineID string) string {
			r, getErr := routineStore.Routines().Get(ctx, routineID)
			if getErr != nil {
				return ""
			}
			return r.BotID
		},
	})
	if err != nil {
		return fmt.Errorf("routines/local wire: init reconciler: %w", err)
	}

	// Default dispatcher marks claimed local fires as fired so the local run
	// store and outbox record the deterministic fire_id until an executor hook
	// handles execution.
	defaultDispatch := LocalDispatchFunc(func(_ context.Context, _ fire.Claim, _ json.RawMessage) (DispatchOutcome, error) {
		return DispatchOutcome{Status: fire.StatusFired}, nil
	})

	sched, err := NewScheduler(SchedulerConfig{
		Source:       source,
		Runs:         runStore,
		Dispatcher:   defaultDispatch,
		Reachability: TunnelReachability(tc),
		Reconciler:   rec,
		DeviceID:     deviceID,
		Bus:          a.Bus,
		Clock:        a.Clock,
		Telemetry:    a.Telemetry,
		Logger:       baseLogger,
	})
	if err != nil {
		return fmt.Errorf("routines/local wire: init scheduler: %w", err)
	}

	var watchMeter metric.Meter
	var watchTracer trace.Tracer
	if a.Telemetry != nil {
		if a.Telemetry.MeterProvider != nil {
			watchMeter = a.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)
		}
		if a.Telemetry.TracerProvider != nil {
			watchTracer = a.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
	}
	if watchMeter == nil {
		watchMeter = noop.NewMeterProvider().Meter("hugo.routines.local")
	}
	if watchTracer == nil {
		watchTracer = tracenoop.NewTracerProvider().Tracer("hugo.routines.local")
	}

	localWatcher, err := watch.New(watch.Config{
		Claimer:       runStore,
		Dispatcher:    sched.newWatchDispatcher(),
		Box:           newLocalHostBox(a.Config.DataDir),
		Secrets:       a.Secrets,
		Owner:         watch.OwnerLocal,
		InitialStatus: fire.StatusFired,
		Clock:         a.Clock,
		Meter:         watchMeter,
		Tracer:        watchTracer,
		Logger:        baseLogger,
	})
	if err != nil {
		return fmt.Errorf("routines/local wire: init local watcher: %w", err)
	}
	sched.SetWatcher(localWatcher)

	if tc != nil {
		tc.OnConnected(func(sessCtx context.Context, sess *tunnelclient.Session) {
			if sess == nil {
				return
			}
			info := sess.Info()
			sched.ObserveCloudTime(info.ConnectedAt)
			if acct := strings.TrimSpace(info.AccountID); acct != "" {
				_, _ = rec.Reconcile(ports.WithAccount(sessCtx, acct))
				return
			}
			for _, acct := range listDistinctRunAccounts(sessCtx, sqlDB) {
				_, _ = rec.Reconcile(ports.WithAccount(sessCtx, acct))
			}
		})
	}

	wiredSchedulersMu.Lock()
	wiredSchedulers[a] = sched
	wiredSchedulersMu.Unlock()

	runCtx, runCancel := context.WithCancel(context.Background())
	var (
		startMu sync.Mutex
		started bool
		closed  bool
		wg      sync.WaitGroup
	)
	startScheduler := func() {
		startMu.Lock()
		if started || closed {
			startMu.Unlock()
			return
		}
		started = true
		wg.Add(1)
		startMu.Unlock()
		go func() {
			defer wg.Done()
			_ = sched.Run(runCtx)
		}()
	}

	if a.Router() != nil {
		// Wire was called after app.New finished; start immediately.
		startScheduler()
	} else {
		// Defer starting sched.Run until app.New finishes running all
		// cmd/hugod/wire.go registrars (so downstream registrars can attach
		// SetDispatcher / SetWatcher before the initial Reload + Tick runs)
		// and emits its final "inf.inf_hugod_skeleton" initialized log.
		a.Logger = slog.New(&schedulerReadyHandler{
			next:      baseLogger.Handler(),
			triggered: &atomic.Bool{},
			onReady:   startScheduler,
		})
	}

	a.AddCloseHook(func(_ context.Context) error {
		startMu.Lock()
		closed = true
		runCancel()
		startMu.Unlock()
		wg.Wait()
		wiredSchedulersMu.Lock()
		delete(wiredSchedulers, a)
		wiredSchedulersMu.Unlock()
		return nil
	})

	return nil
}

type sqliteRoutineSource struct {
	db    *sql.DB
	store *storeroutines.Store
}

func newSQLiteRoutineSource(db *sql.DB, store *storeroutines.Store) *sqliteRoutineSource {
	return &sqliteRoutineSource{db: db, store: store}
}

func (s *sqliteRoutineSource) ListEnabledRoutines(ctx context.Context) ([]fire.Routine, error) {
	if s == nil || s.db == nil || s.store == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT account_id FROM routines WHERE enabled = 1 ORDER BY account_id ASC`)
	if err != nil {
		return nil, err
	}
	var accounts []string
	for rows.Next() {
		var acct string
		if scanErr := rows.Scan(&acct); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		if trimmed := strings.TrimSpace(acct); trimmed != "" {
			accounts = append(accounts, trimmed)
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var out []fire.Routine
	for _, acct := range accounts {
		acctCtx := ports.WithAccount(ctx, acct)
		rRows, err := s.store.Routines().ListEnabled(acctCtx)
		if err != nil {
			return nil, err
		}
		for _, r := range rRows {
			tRows, err := s.store.Triggers().ListByRoutine(acctCtx, r.ID)
			if err != nil {
				return nil, err
			}
			triggers := make([]fire.Trigger, len(tRows))
			for i, tr := range tRows {
				triggers[i] = fire.Trigger{
					ID:        tr.ID,
					AccountID: tr.AccountID,
					RoutineID: tr.RoutineID,
					Kind:      fire.TriggerKind(tr.Kind),
					Spec:      json.RawMessage(tr.Spec.Clone()),
				}
			}
			out = append(out, fire.Routine{
				ID:            r.ID,
				AccountID:     r.AccountID,
				BotID:         r.BotID,
				Name:          r.Name,
				Instruction:   r.Instruction,
				Model:         json.RawMessage(r.Model.Clone()),
				Enabled:       r.Enabled,
				RememberItems: r.RememberItems,
				Retry:         r.Retry,
				Version:       r.Version,
				Triggers:      triggers,
			})
		}
	}
	return out, nil
}

func listDistinctRunAccounts(ctx context.Context, db *sql.DB) []string {
	if db == nil {
		return nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT account_id FROM local_routine_fires
		UNION
		SELECT account_id FROM routine_runs
		ORDER BY account_id ASC`)
	if err != nil {
		rows, err = db.QueryContext(ctx, `SELECT DISTINCT account_id FROM routine_runs ORDER BY account_id ASC`)
		if err != nil {
			return nil
		}
	}
	defer func() { _ = rows.Close() }()
	var accounts []string
	for rows.Next() {
		var acct string
		if err := rows.Scan(&acct); err == nil {
			if trimmed := strings.TrimSpace(acct); trimmed != "" {
				accounts = append(accounts, trimmed)
			}
		}
	}
	return accounts
}

// schedulerReadyHandler intercepts hugod's final startup log ("inf.inf_hugod_skeleton"
// with outcome="initialized"), which app.New emits strictly after every cmd/hugod/wire.go
// registrar has run and app.router has been built, and starts sched.Run exactly once.
type schedulerReadyHandler struct {
	next      slog.Handler
	triggered *atomic.Bool
	onReady   func()
}

func (h *schedulerReadyHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if h == nil {
		return false
	}
	if !h.triggered.Load() && level >= slog.LevelInfo {
		return true
	}
	if h.next == nil {
		return false
	}
	return h.next.Enabled(ctx, level)
}

func (h *schedulerReadyHandler) Handle(ctx context.Context, r slog.Record) error {
	var err error
	if h.next != nil && h.next.Enabled(ctx, r.Level) {
		err = h.next.Handle(ctx, r)
	}
	if !h.triggered.Load() && r.Message == "inf.inf_hugod_skeleton" {
		initialized := false
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "outcome" && a.Value.String() == "initialized" {
				initialized = true
				return false
			}
			return true
		})
		if initialized && h.triggered.CompareAndSwap(false, true) && h.onReady != nil {
			h.onReady()
		}
	}
	return err
}

func (h *schedulerReadyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	var next slog.Handler
	if h.next != nil {
		next = h.next.WithAttrs(attrs)
	}
	return &schedulerReadyHandler{
		next:      next,
		triggered: h.triggered,
		onReady:   h.onReady,
	}
}

func (h *schedulerReadyHandler) WithGroup(name string) slog.Handler {
	var next slog.Handler
	if h.next != nil {
		next = h.next.WithGroup(name)
	}
	return &schedulerReadyHandler{
		next:      next,
		triggered: h.triggered,
		onReady:   h.onReady,
	}
}

// localHostBox provides a DataDir-confined ports.Box implementation for wired
// hugod local watch triggers (`files` and `command` watches). Paths inside
// ports.BoxHomeDir ("/home/hugo") map to the configured root directory and are
// confined with os.OpenRoot and symlink containment checks.
type localHostBox struct {
	rootDir string
	files   *localHostBoxFiles
}

func newLocalHostBox(dataDir string) ports.Box {
	cleaned := strings.TrimSpace(dataDir)
	if cleaned == "" {
		return nil
	}
	absRoot, err := filepath.Abs(cleaned)
	if err != nil {
		return nil
	}
	b := &localHostBox{rootDir: absRoot}
	b.files = &localHostBoxFiles{rootDir: absRoot}
	return b
}

func (b *localHostBox) Files() ports.BoxFiles {
	if b == nil {
		return nil
	}
	return b.files
}

func (b *localHostBox) Browser() ports.BoxBrowser { return nil }
func (b *localHostBox) Screen() ports.BoxScreen   { return nil }

func (b *localHostBox) Input(_ context.Context, _ ports.InputRequest) (*ports.InputResult, error) {
	return nil, ports.ErrBoxForbidden
}

func (b *localHostBox) Health(_ context.Context) (*ports.BoxHealth, error) {
	return nil, ports.ErrBoxForbidden
}

func (b *localHostBox) Exec(ctx context.Context, req ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if out != nil {
		defer close(out)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(req.Argv) == 0 || strings.TrimSpace(req.Argv[0]) == "" {
		return nil, fmt.Errorf("%w: argv[0] is required", ports.ErrInvalidInput)
	}

	relCwd, _, err := resolveLocalBoxPath(req.Cwd)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(b.rootDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ports.ErrBoxFileNotFound
		}
		return nil, err
	}
	defer func() { _ = root.Close() }()

	st, err := root.Stat(relCwd)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ports.ErrBoxFileNotFound
		}
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%w: cwd is not a directory", ports.ErrInvalidInput)
	}

	evalRoot, err := filepath.EvalSymlinks(b.rootDir)
	if err != nil {
		return nil, err
	}
	hostCwd := filepath.Join(b.rootDir, filepath.FromSlash(relCwd))
	evalCwd, err := filepath.EvalSymlinks(hostCwd)
	if err != nil {
		return nil, err
	}
	if evalCwd != evalRoot && !strings.HasPrefix(evalCwd, evalRoot+string(filepath.Separator)) {
		return nil, ports.ErrPathEscape
	}

	execCtx := ctx
	var cancel context.CancelFunc
	if req.TimeoutMs > 0 {
		execCtx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutMs)*time.Millisecond)
		defer cancel()
	}

	// #nosec G204 -- command watch argv is explicitly configured in routine_triggers.spec and confined to evalCwd under DataDir.
	cmd := exec.CommandContext(execCtx, req.Argv[0], req.Argv[1:]...)
	cmd.Dir = evalCwd
	if len(req.Env) > 0 {
		env := os.Environ()
		keys := make([]string, 0, len(req.Env))
		for k := range req.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env = append(env, k+"="+req.Env[k])
		}
		cmd.Env = env
	}
	if len(req.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(req.Stdin)
	}

	budget := &localExecOutputBudget{
		remaining: ports.ExecMaxOutputBytes,
		out:       out,
	}
	cmd.Stdout = &localExecStreamWriter{stream: ports.ExecStreamStdout, budget: budget}
	cmd.Stderr = &localExecStreamWriter{stream: ports.ExecStreamStderr, budget: budget}

	runErr := cmd.Run()
	timedOut := req.TimeoutMs > 0 && errors.Is(execCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
	if runErr == nil {
		return &ports.ExecResult{
			ExitCode:  0,
			TimedOut:  false,
			Truncated: budget.isTruncated(),
		}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return &ports.ExecResult{
			ExitCode:  exitErr.ExitCode(),
			TimedOut:  timedOut,
			Truncated: budget.isTruncated(),
		}, nil
	}
	if timedOut {
		return &ports.ExecResult{
			ExitCode:  -1,
			TimedOut:  true,
			Truncated: budget.isTruncated(),
		}, nil
	}
	return nil, runErr
}

type localExecOutputBudget struct {
	mu        sync.Mutex
	remaining int
	truncated bool
	out       chan<- ports.ExecChunk
}

func (b *localExecOutputBudget) write(stream string, p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining <= 0 {
		b.truncated = true
		return n, nil
	}
	chunk := p
	if len(chunk) > b.remaining {
		chunk = chunk[:b.remaining]
		b.truncated = true
	}
	b.remaining -= len(chunk)
	if b.out != nil {
		cp := make([]byte, len(chunk))
		copy(cp, chunk)
		b.out <- ports.ExecChunk{Stream: stream, Data: cp}
	}
	return n, nil
}

func (b *localExecOutputBudget) isTruncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

type localExecStreamWriter struct {
	stream string
	budget *localExecOutputBudget
}

func (w *localExecStreamWriter) Write(p []byte) (int, error) {
	return w.budget.write(w.stream, p)
}

type localHostBoxFiles struct {
	rootDir string
}

func (f *localHostBoxFiles) Read(_ context.Context, _ ports.FileReadRequest) (*ports.FileReadResult, error) {
	return nil, ports.ErrBoxForbidden
}

func (f *localHostBoxFiles) Write(_ context.Context, _ ports.FileWriteRequest) (*ports.FileWriteResult, error) {
	return nil, ports.ErrBoxForbidden
}

func (f *localHostBoxFiles) Stat(_ context.Context, _ ports.FileStatRequest) (*ports.FileStatResult, error) {
	return nil, ports.ErrBoxForbidden
}

func (f *localHostBoxFiles) Delete(_ context.Context, _ ports.FileDeleteRequest) (*ports.FileDeleteResult, error) {
	return nil, ports.ErrBoxForbidden
}

func (f *localHostBoxFiles) Watch(_ context.Context, _ ports.FileWatchRequest, out chan<- ports.FileWatchEvent) error {
	if out != nil {
		close(out)
	}
	return ports.ErrBoxForbidden
}

func (f *localHostBoxFiles) List(ctx context.Context, req ports.FileListRequest) (*ports.FileListResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rel, boxDir, err := resolveLocalBoxPath(req.Path)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(f.rootDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ports.ErrBoxFileNotFound
		}
		return nil, err
	}
	defer func() { _ = root.Close() }()

	st, err := root.Stat(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ports.ErrBoxFileNotFound
		}
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%w: path is not a directory", ports.ErrInvalidInput)
	}

	rootFS := root.FS()
	entries := make([]ports.FileEntry, 0)
	if req.Recursive {
		walkErr := fs.WalkDir(rootFS, rel, func(p string, d fs.DirEntry, wErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if wErr != nil {
				return wErr
			}
			if p == rel {
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return infoErr
			}
			entryPath := path.Join(ports.BoxHomeDir, p)
			entries = append(entries, ports.FileEntry{
				Name:    d.Name(),
				Path:    entryPath,
				IsDir:   d.IsDir(),
				Size:    info.Size(),
				Mode:    uint32(info.Mode().Perm()),
				ModTime: info.ModTime().UTC(),
			})
			return nil
		})
		if walkErr != nil {
			return nil, walkErr
		}
	} else {
		dirEntries, readErr := fs.ReadDir(rootFS, rel)
		if readErr != nil {
			return nil, readErr
		}
		for _, d := range dirEntries {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return nil, infoErr
			}
			entries = append(entries, ports.FileEntry{
				Name:    d.Name(),
				Path:    path.Join(boxDir, d.Name()),
				IsDir:   d.IsDir(),
				Size:    info.Size(),
				Mode:    uint32(info.Mode().Perm()),
				ModTime: info.ModTime().UTC(),
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	return &ports.FileListResult{
		Path:    boxDir,
		Entries: entries,
	}, nil
}

// resolveLocalBoxPath maps a box path (empty, relative, or inside BoxHomeDir)
// to a cleaned os.OpenRoot-relative slash path and normalized BoxHomeDir path.
func resolveLocalBoxPath(raw string) (rel string, boxPath string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ".", ports.BoxHomeDir, nil
	}
	if strings.ContainsRune(trimmed, '\x00') || strings.ContainsRune(trimmed, '\\') {
		return "", "", ports.ErrPathEscape
	}
	if strings.HasPrefix(trimmed, "/") {
		cleaned := path.Clean(trimmed)
		if cleaned == ports.BoxHomeDir {
			return ".", ports.BoxHomeDir, nil
		}
		prefix := ports.BoxHomeDir + "/"
		if !strings.HasPrefix(cleaned, prefix) {
			return "", "", ports.ErrPathEscape
		}
		return strings.TrimPrefix(cleaned, prefix), cleaned, nil
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." {
		return ".", ports.BoxHomeDir, nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", "", ports.ErrPathEscape
	}
	return cleaned, path.Join(ports.BoxHomeDir, cleaned), nil
}
