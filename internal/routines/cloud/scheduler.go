package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultLeaderTTL is the default leadership lease duration for the cloud
	// routine scheduler across replicas.
	DefaultLeaderTTL = 30 * time.Second

	// DefaultLeaderRenewInterval is the default heartbeat interval for renewing
	// leadership and polling standby acquisition.
	DefaultLeaderRenewInterval = 10 * time.Second

	// DefaultMaxCatchUpPerEntry bounds how many missed occurrences one trigger
	// evaluates in a single tick after a large clock jump or outage.
	DefaultMaxCatchUpPerEntry = 1440

	maxCronSearchYears = 5
)

// LeaderElector coordinates single-leader scheduling across cloud scheduler
// replicas. Even during brief handover overlap, internal/routines/fire's
// atomic ClaimFire enforces at-most-once execution.
type LeaderElector interface {
	// Acquire attempts to acquire or renew leadership for holderID with ttl.
	// Returns (true, nil) if holderID holds the active leadership lease.
	Acquire(ctx context.Context, holderID string, ttl time.Duration) (bool, error)

	// Release voluntarily releases leadership held by holderID on shutdown.
	Release(ctx context.Context, holderID string) error
}

// AlwaysLeader is a single-node LeaderElector used when no multi-replica
// elector is configured.
type AlwaysLeader struct{}

// Acquire always grants leadership.
func (AlwaysLeader) Acquire(_ context.Context, _ string, _ time.Duration) (bool, error) {
	return true, nil
}

// Release is a no-op.
func (AlwaysLeader) Release(_ context.Context, _ string) error {
	return nil
}

// MemoryLeaderElector is a concurrency-safe, clock-aware LeaderElector suitable
// for multi-replica tests and local development.
type MemoryLeaderElector struct {
	clock     ports.Clock
	mu        sync.Mutex
	holder    string
	expiresAt time.Time
}

// NewMemoryLeaderElector constructs a MemoryLeaderElector backed by clock.
func NewMemoryLeaderElector(clock ports.Clock) *MemoryLeaderElector {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryLeaderElector{clock: clock}
}

// Acquire obtains or renews leadership for holderID for ttl.
func (e *MemoryLeaderElector) Acquire(ctx context.Context, holderID string, ttl time.Duration) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	id := strings.TrimSpace(holderID)
	if id == "" || ttl <= 0 {
		return false, fmt.Errorf("%w: holderID and positive ttl are required", ports.ErrInvalidInput)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.clock.Now().UTC()
	if e.holder == "" || e.holder == id || !now.Before(e.expiresAt) {
		e.holder = id
		e.expiresAt = now.Add(ttl)
		return true, nil
	}
	return false, nil
}

// Release relinquishes leadership if currently held by holderID.
func (e *MemoryLeaderElector) Release(_ context.Context, holderID string) error {
	id := strings.TrimSpace(holderID)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.holder == id {
		e.holder = ""
		e.expiresAt = time.Time{}
	}
	return nil
}

// Holder returns the current unexpired leader ID (or "" if none).
func (e *MemoryLeaderElector) Holder() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.holder == "" || !e.clock.Now().UTC().Before(e.expiresAt) {
		return ""
	}
	return e.holder
}

// RoutineSource lists all currently enabled routines (with their triggers)
// across accounts for the cloud scheduler.
type RoutineSource interface {
	ListEnabledRoutines(ctx context.Context) ([]fire.Routine, error)
}

// RoutineSourceFunc adapts a function to RoutineSource.
type RoutineSourceFunc func(ctx context.Context) ([]fire.Routine, error)

// ListEnabledRoutines invokes f(ctx).
func (f RoutineSourceFunc) ListEnabledRoutines(ctx context.Context) ([]fire.Routine, error) {
	if f == nil {
		return nil, nil
	}
	return f(ctx)
}

// ScheduleSpec is the JSON schema for `schedule` routine_triggers.spec.
type ScheduleSpec struct {
	Cron                  string `json:"cron,omitempty"`
	Preset                string `json:"preset,omitempty"`
	TZ                    string `json:"tz,omitempty"`
	Timezone              string `json:"timezone,omitempty"`
	Hour                  *int   `json:"hour,omitempty"`
	Minute                *int   `json:"minute,omitempty"`
	LatenessWindow        string `json:"lateness_window,omitempty"`
	LatenessWindowSeconds *int64 `json:"lateness_window_seconds,omitempty"`
}

// OnceSpec is the JSON schema for `once` routine_triggers.spec.
type OnceSpec struct {
	At                    string `json:"at,omitempty"`
	RunAt                 string `json:"run_at,omitempty"`
	TZ                    string `json:"tz,omitempty"`
	Timezone              string `json:"timezone,omitempty"`
	LatenessWindow        string `json:"lateness_window,omitempty"`
	LatenessWindowSeconds *int64 `json:"lateness_window_seconds,omitempty"`
}

// CronSchedule evaluates a 5-field cron expression or preset in an IANA time zone.
type CronSchedule struct {
	loc     *time.Location
	minutes [60]bool
	hours   [24]bool
	doms    [32]bool // 1..31
	months  [13]bool // 1..12
	dows    [7]bool  // 0=Sun..6=Sat
	domWild bool
	dowWild bool
	lastDay bool
}

// ParseScheduleSpec parses a `schedule` trigger spec into a CronSchedule with
// its resolved IANA time zone (defaulting to UTC when unset).
func ParseScheduleSpec(raw json.RawMessage) (*CronSchedule, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: schedule spec is required", ports.ErrInvalidInput)
	}
	var spec ScheduleSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("%w: invalid schedule spec json", ports.ErrInvalidInput)
	}

	tzName := strings.TrimSpace(spec.TZ)
	if tzName == "" {
		tzName = strings.TrimSpace(spec.Timezone)
	}

	cronExpr := strings.TrimSpace(spec.Cron)
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))

	// Support optional CRON_TZ=<zone> prefix in cron strings (DESIGN.md §14).
	if strings.HasPrefix(cronExpr, "CRON_TZ=") || strings.HasPrefix(cronExpr, "TZ=") {
		fields := strings.Fields(cronExpr)
		if len(fields) < 2 {
			return nil, fmt.Errorf("%w: incomplete CRON_TZ cron expression", ports.ErrInvalidInput)
		}
		_, prefixTZ, _ := strings.Cut(fields[0], "=")
		if tzName == "" {
			tzName = strings.TrimSpace(prefixTZ)
		}
		cronExpr = strings.Join(fields[1:], " ")
	}

	loc := time.UTC
	if tzName != "" {
		var err error
		loc, err = time.LoadLocation(tzName)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid IANA timezone %q", ports.ErrInvalidInput, tzName)
		}
	}

	if cronExpr == "" && preset == "" {
		return nil, fmt.Errorf("%w: schedule spec requires cron or preset", ports.ErrInvalidInput)
	}

	if preset == "" && strings.HasPrefix(cronExpr, "@") {
		preset = strings.ToLower(strings.TrimPrefix(cronExpr, "@"))
		cronExpr = ""
	}

	if preset != "" {
		return buildPresetSchedule(preset, loc, spec.Hour, spec.Minute)
	}
	return ParseCron(cronExpr, loc)
}

func buildPresetSchedule(preset string, loc *time.Location, hourOpt, minOpt *int) (*CronSchedule, error) {
	hour := 0
	minute := 0
	if hourOpt != nil {
		if *hourOpt < 0 || *hourOpt > 23 {
			return nil, fmt.Errorf("%w: preset hour must be 0..23", ports.ErrInvalidInput)
		}
		hour = *hourOpt
	}
	if minOpt != nil {
		if *minOpt < 0 || *minOpt > 59 {
			return nil, fmt.Errorf("%w: preset minute must be 0..59", ports.ErrInvalidInput)
		}
		minute = *minOpt
	}

	switch preset {
	case "hourly":
		return ParseCron(fmt.Sprintf("%d * * * *", minute), loc)
	case "daily":
		return ParseCron(fmt.Sprintf("%d %d * * *", minute, hour), loc)
	case "weekdays":
		return ParseCron(fmt.Sprintf("%d %d * * 1-5", minute, hour), loc)
	case "weekly":
		return ParseCron(fmt.Sprintf("%d %d * * 0", minute, hour), loc)
	case "monthly":
		return ParseCron(fmt.Sprintf("%d %d 1 * *", minute, hour), loc)
	case "last_day", "last day", "last-day":
		s := &CronSchedule{
			loc:     loc,
			domWild: false,
			dowWild: true,
			lastDay: true,
		}
		s.minutes[minute] = true
		s.hours[hour] = true
		for m := 1; m <= 12; m++ {
			s.months[m] = true
		}
		for d := 0; d < 7; d++ {
			s.dows[d] = true
		}
		return s, nil
	default:
		return nil, fmt.Errorf("%w: unsupported schedule preset %q", ports.ErrInvalidInput, preset)
	}
}

var monthNames = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4,
	"MAY": 5, "JUN": 6, "JUL": 7, "AUG": 8,
	"SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}

var dowNames = map[string]int{
	"SUN": 0, "MON": 1, "TUE": 2, "WED": 3,
	"THU": 4, "FRI": 5, "SAT": 6,
}

// ParseCron parses a standard 5-field cron expression (`min hour dom month dow`)
// evaluated in loc (defaults to UTC).
func ParseCron(expr string, loc *time.Location) (*CronSchedule, error) {
	if loc == nil {
		loc = time.UTC
	}
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, fmt.Errorf("%w: cron expression must have 5 fields", ports.ErrInvalidInput)
	}

	s := &CronSchedule{loc: loc}

	mins, _, err := parseCronField(fields[0], 0, 59, nil)
	if err != nil {
		return nil, err
	}
	for _, v := range mins {
		s.minutes[v] = true
	}

	hrs, _, err := parseCronField(fields[1], 0, 23, nil)
	if err != nil {
		return nil, err
	}
	for _, v := range hrs {
		s.hours[v] = true
	}

	doms, domWild, err := parseCronField(fields[2], 1, 31, nil)
	if err != nil {
		return nil, err
	}
	s.domWild = domWild
	for _, v := range doms {
		s.doms[v] = true
	}

	months, _, err := parseCronField(fields[3], 1, 12, monthNames)
	if err != nil {
		return nil, err
	}
	for _, v := range months {
		s.months[v] = true
	}

	dows, dowWild, err := parseCronField(fields[4], 0, 7, dowNames)
	if err != nil {
		return nil, err
	}
	s.dowWild = dowWild
	for _, v := range dows {
		if v == 7 {
			v = 0
		}
		s.dows[v] = true
	}

	return s, nil
}

func parseCronField(raw string, minVal, maxVal int, names map[string]int) ([]int, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false, fmt.Errorf("%w: empty cron field", ports.ErrInvalidInput)
	}
	isWild := raw == "*"
	seen := make([]bool, maxVal+1)

	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false, fmt.Errorf("%w: empty cron list item in %q", ports.ErrInvalidInput, raw)
		}

		base := part
		step := 1
		if strings.Contains(part, "/") {
			lhs, rhs, ok := strings.Cut(part, "/")
			if !ok || strings.Contains(rhs, "/") {
				return nil, false, fmt.Errorf("%w: malformed cron step %q", ports.ErrInvalidInput, part)
			}
			parsedStep, err := strconv.Atoi(strings.TrimSpace(rhs))
			if err != nil || parsedStep <= 0 {
				return nil, false, fmt.Errorf("%w: invalid cron step %q", ports.ErrInvalidInput, part)
			}
			base = strings.TrimSpace(lhs)
			step = parsedStep
		}

		var start, end int
		switch {
		case base == "*":
			start, end = minVal, maxVal
		case strings.Contains(base, "-"):
			lhs, rhs, ok := strings.Cut(base, "-")
			if !ok || strings.Contains(rhs, "-") {
				return nil, false, fmt.Errorf("%w: malformed cron range %q", ports.ErrInvalidInput, part)
			}
			var err error
			start, err = parseCronAtom(lhs, minVal, maxVal, names)
			if err != nil {
				return nil, false, err
			}
			end, err = parseCronAtom(rhs, minVal, maxVal, names)
			if err != nil {
				return nil, false, err
			}
			if start > end {
				return nil, false, fmt.Errorf("%w: reversed cron range %q", ports.ErrInvalidInput, part)
			}
		default:
			v, err := parseCronAtom(base, minVal, maxVal, names)
			if err != nil {
				return nil, false, err
			}
			start = v
			if strings.Contains(part, "/") {
				end = maxVal
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			seen[v] = true
		}
	}

	out := make([]int, 0, maxVal-minVal+1)
	for v := minVal; v <= maxVal; v++ {
		if seen[v] {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, false, fmt.Errorf("%w: cron field %q matched no values", ports.ErrInvalidInput, raw)
	}
	return out, isWild, nil
}

func parseCronAtom(tok string, minVal, maxVal int, names map[string]int) (int, error) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return 0, fmt.Errorf("%w: empty cron token", ports.ErrInvalidInput)
	}
	if names != nil {
		if v, ok := names[strings.ToUpper(tok)]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(tok)
	if err != nil || v < minVal || v > maxVal {
		return 0, fmt.Errorf("%w: cron value %q out of range [%d..%d]", ports.ErrInvalidInput, tok, minVal, maxVal)
	}
	return v, nil
}

// Location returns the IANA time zone used by this schedule.
func (c *CronSchedule) Location() *time.Location {
	if c == nil || c.loc == nil {
		return time.UTC
	}
	return c.loc
}

// Matches reports whether UTC instant t (truncated to the minute) matches c in
// c's IANA time zone, skipping repeated DST fall-back wall-clock minutes so a
// routine never double-fires when clocks turn back.
func (c *CronSchedule) Matches(t time.Time) bool {
	if c == nil {
		return false
	}
	u := t.UTC().Truncate(time.Minute)
	local := u.In(c.Location())
	if !c.matchesLocal(local) {
		return false
	}
	if isRepeatedDSTFallbackMinute(u, local, c.Location()) {
		return false
	}
	return true
}

func (c *CronSchedule) matchesLocal(local time.Time) bool {
	if !c.months[int(local.Month())] {
		return false
	}
	if !c.matchesDay(local) {
		return false
	}
	if !c.hours[local.Hour()] {
		return false
	}
	return c.minutes[local.Minute()]
}

func (c *CronSchedule) matchesDay(local time.Time) bool {
	if c.lastDay {
		return local.Day() == daysInMonth(local.Year(), local.Month())
	}
	domMatch := c.doms[local.Day()]
	dowMatch := c.dows[int(local.Weekday())]
	switch {
	case c.domWild && c.dowWild:
		return true
	case c.domWild:
		return dowMatch
	case c.dowWild:
		return domMatch
	default:
		// Standard Vixie cron: when both DOM and DOW are restricted, either match fires.
		return domMatch || dowMatch
	}
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// isRepeatedDSTFallbackMinute returns true when u maps to the second occurrence
// of a repeated local wall-clock minute during a DST fall-back transition.
func isRepeatedDSTFallbackMinute(u, local time.Time, loc *time.Location) bool {
	_, off := local.Zone()
	for _, delta := range []time.Duration{time.Hour, 30 * time.Minute} {
		prev := u.Add(-delta).In(loc)
		_, prevOff := prev.Zone()
		if prevOff != off &&
			prev.Year() == local.Year() &&
			prev.Month() == local.Month() &&
			prev.Day() == local.Day() &&
			prev.Hour() == local.Hour() &&
			prev.Minute() == local.Minute() {
			return true
		}
	}
	return false
}

// Next returns the earliest UTC minute strictly after after that matches c.
// Returns (time.Time{}, false) if no matching instant exists within 5 years
// (for example an impossible calendar date such as February 31).
func (c *CronSchedule) Next(after time.Time) (time.Time, bool) {
	if c == nil {
		return time.Time{}, false
	}
	loc := c.Location()
	t := after.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(maxCronSearchYears, 0, 0)

	for !t.After(limit) {
		local := t.In(loc)
		if !c.months[int(local.Month())] {
			switch {
			case local.Day() < 27:
				t = t.Add(12 * time.Hour)
			case local.Hour() < 22:
				t = t.Add(time.Hour)
			default:
				step := 30 - (local.Minute() % 30)
				t = t.Add(time.Duration(step) * time.Minute)
			}
			continue
		}
		if !c.matchesDay(local) {
			if local.Hour() < 22 {
				t = t.Add(time.Hour)
			} else {
				step := 30 - (local.Minute() % 30)
				t = t.Add(time.Duration(step) * time.Minute)
			}
			continue
		}
		if !c.hours[local.Hour()] {
			step := 30 - (local.Minute() % 30)
			t = t.Add(time.Duration(step) * time.Minute)
			continue
		}
		if c.minutes[local.Minute()] && !isRepeatedDSTFallbackMinute(t, local, loc) {
			return t, true
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}, false
}

// NextTimes returns up to n upcoming UTC fire times strictly after from.
func (c *CronSchedule) NextTimes(n int, from time.Time) []time.Time {
	if c == nil || n <= 0 {
		return nil
	}
	out := make([]time.Time, 0, n)
	cursor := from
	for len(out) < n {
		next, ok := c.Next(cursor)
		if !ok {
			break
		}
		out = append(out, next)
		cursor = next
	}
	return out
}

// ParseOnceSpec parses a `once` trigger spec into its UTC minute fire instant.
func ParseOnceSpec(raw json.RawMessage) (time.Time, error) {
	if len(raw) == 0 {
		return time.Time{}, fmt.Errorf("%w: once spec is required", ports.ErrInvalidInput)
	}
	var spec OnceSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return time.Time{}, fmt.Errorf("%w: invalid once spec json", ports.ErrInvalidInput)
	}

	rawAt := strings.TrimSpace(spec.At)
	if rawAt == "" {
		rawAt = strings.TrimSpace(spec.RunAt)
	}
	if rawAt == "" {
		return time.Time{}, fmt.Errorf("%w: once spec requires at timestamp", ports.ErrInvalidInput)
	}

	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, rawAt); err == nil {
			return parsed.UTC().Truncate(time.Minute), nil
		}
	}

	tzName := strings.TrimSpace(spec.TZ)
	if tzName == "" {
		tzName = strings.TrimSpace(spec.Timezone)
	}
	loc := time.UTC
	if tzName != "" {
		var err error
		loc, err = time.LoadLocation(tzName)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: invalid IANA timezone %q", ports.ErrInvalidInput, tzName)
		}
	}

	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if parsed, err := time.ParseInLocation(layout, rawAt, loc); err == nil {
			return parsed.UTC().Truncate(time.Minute), nil
		}
	}
	return time.Time{}, fmt.Errorf("%w: invalid once timestamp %q", ports.ErrInvalidInput, rawAt)
}

type entryKey struct {
	accountID string
	routineID string
	triggerID string
}

type scheduledEntry struct {
	key           entryKey
	specDigest    string
	routine       fire.Routine
	trigger       fire.Trigger
	cron          *CronSchedule
	onceAt        time.Time
	onceEvaluated bool
	watermark     time.Time
}

// SchedulerConfig configures the leader-elected cloud routine Scheduler.
type SchedulerConfig struct {
	// Source loads enabled routines and their triggers (required).
	Source RoutineSource

	// Dispatcher claims and dispatches due fires (required).
	Dispatcher *Dispatcher

	// Elector coordinates leadership across cloud scheduler replicas.
	// Defaults to AlwaysLeader{}.
	Elector LeaderElector

	// HolderID uniquely identifies this replica for leader election.
	// Defaults to "hugo-cloud-scheduler".
	HolderID string

	// LeaderTTL overrides DefaultLeaderTTL when positive.
	LeaderTTL time.Duration

	// LeaderRenewInterval overrides DefaultLeaderRenewInterval when positive.
	LeaderRenewInterval time.Duration

	// MaxCatchUpPerEntry caps missed occurrences evaluated per entry per tick.
	// Defaults to DefaultMaxCatchUpPerEntry.
	MaxCatchUpPerEntry int

	// Bus optionally subscribes to ReloadTopic to reload on routine changes.
	Bus ports.Bus

	// ReloadTopic overrides EventTopicRoutineChanged when non-empty.
	ReloadTopic string

	// Clock controls evaluation time and timers. Defaults to ports.RealClock.
	Clock ports.Clock

	// Logger receives secret-safe rtn.rtn_sched_cloud structured logs.
	// Defaults to slog.New(slog.DiscardHandler).
	Logger *slog.Logger

	// Instruments optionally records hugo.worker.jobs, hugo.worker.job.duration,
	// and hugo.runtime.errors for cloud scheduler ticks.
	Instruments *telemetry.Instruments
}

// Scheduler runs leader-elected cron and one-shot (`once`) evaluation over
// enabled routines with IANA time zones and reloads immediately on routine change.
type Scheduler struct {
	source              RoutineSource
	dispatcher          *Dispatcher
	elector             LeaderElector
	holderID            string
	leaderTTL           time.Duration
	leaderRenewInterval time.Duration
	maxCatchUpPerEntry  int
	bus                 ports.Bus
	reloadTopic         string
	clock               ports.Clock
	logger              *slog.Logger
	instruments         *telemetry.Instruments

	mu        sync.Mutex
	entries   map[entryKey]*scheduledEntry
	routines  map[string]fire.Routine // keyed by accountID + "|" + routineID
	isLeader  bool
	reloadGen uint64
	reloadCh  chan struct{}
}

// NewScheduler constructs a cloud routine Scheduler from cfg.
func NewScheduler(cfg SchedulerConfig) (*Scheduler, error) {
	if cfg.Source == nil {
		return nil, fmt.Errorf("%w: scheduler requires non-nil RoutineSource", ports.ErrInvalidInput)
	}
	if cfg.Dispatcher == nil {
		return nil, fmt.Errorf("%w: scheduler requires non-nil Dispatcher", ports.ErrInvalidInput)
	}

	elector := cfg.Elector
	if elector == nil {
		elector = AlwaysLeader{}
	}
	holderID := strings.TrimSpace(cfg.HolderID)
	if holderID == "" {
		holderID = serviceNameCloudScheduler
	}
	leaderTTL := cfg.LeaderTTL
	if leaderTTL <= 0 {
		leaderTTL = DefaultLeaderTTL
	}
	renewInterval := cfg.LeaderRenewInterval
	if renewInterval <= 0 {
		renewInterval = DefaultLeaderRenewInterval
	}
	maxCatchUp := cfg.MaxCatchUpPerEntry
	if maxCatchUp <= 0 {
		maxCatchUp = DefaultMaxCatchUpPerEntry
	}
	reloadTopic := strings.TrimSpace(cfg.ReloadTopic)
	if reloadTopic == "" {
		reloadTopic = EventTopicRoutineChanged
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Scheduler{
		source:              cfg.Source,
		dispatcher:          cfg.Dispatcher,
		elector:             elector,
		holderID:            holderID,
		leaderTTL:           leaderTTL,
		leaderRenewInterval: renewInterval,
		maxCatchUpPerEntry:  maxCatchUp,
		bus:                 cfg.Bus,
		reloadTopic:         reloadTopic,
		clock:               clock,
		logger:              logger,
		instruments:         cfg.Instruments,
		entries:             make(map[entryKey]*scheduledEntry),
		routines:            make(map[string]fire.Routine),
		reloadCh:            make(chan struct{}, 1),
	}, nil
}

// NotifyRoutineChanged signals a running Scheduler loop to reload enabled
// routines immediately. Safe to call from any goroutine.
func (s *Scheduler) NotifyRoutineChanged() {
	if s == nil {
		return
	}
	select {
	case s.reloadCh <- struct{}{}:
	default:
	}
}

// IsLeader reports whether this replica held leadership on its last tick.
func (s *Scheduler) IsLeader() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isLeader
}

// EntryCount returns the number of compiled clock trigger entries currently loaded.
func (s *Scheduler) EntryCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// Reload fetches all enabled routines from RoutineSource, compiles their
// `schedule` and `once` triggers with IANA time zones, and atomically replaces
// the active schedule table while preserving watermarks for unchanged triggers.
func (s *Scheduler) Reload(ctx context.Context) error {
	if s == nil || s.source == nil {
		return fmt.Errorf("%w: scheduler is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	routines, err := s.source.ListEnabledRoutines(ctx)
	if err != nil {
		return fmt.Errorf("routines/cloud: list enabled routines: %w", err)
	}

	nowMinute := s.clock.Now().UTC().Truncate(time.Minute)

	nextEntries := make(map[entryKey]*scheduledEntry)
	nextRoutines := make(map[string]fire.Routine, len(routines))

	for _, raw := range routines {
		r := raw.Clone()
		r.ID = strings.TrimSpace(r.ID)
		r.AccountID = strings.TrimSpace(r.AccountID)
		r.BotID = strings.TrimSpace(r.BotID)

		if r.AccountID == "" || r.ID == "" || r.BotID == "" {
			s.logger.ErrorContext(ctx, schedulerLogEvent,
				slog.String("account_id", r.AccountID),
				slog.String("bot_id", r.BotID),
				slog.String("run_id", ""),
				slog.String("routine_id", r.ID),
				slog.String("outcome", "reload_skipped_invalid_routine"),
			)
			continue
		}
		if err := r.Validate(); err != nil {
			s.logger.ErrorContext(ctx, schedulerLogEvent,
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
			if !tr.Kind.IsClock() {
				continue
			}

			key := entryKey{
				accountID: r.AccountID,
				routineID: r.ID,
				triggerID: tr.ID,
			}
			digest := string(tr.Kind) + "|" + string(tr.Spec)

			entry := &scheduledEntry{
				key:        key,
				specDigest: digest,
				routine:    r,
				trigger:    tr,
				watermark:  nowMinute.Add(-time.Minute),
			}

			switch tr.Kind {
			case fire.TriggerSchedule:
				sched, parseErr := ParseScheduleSpec(tr.Spec)
				if parseErr != nil {
					s.logger.ErrorContext(ctx, schedulerLogEvent,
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
				at, parseErr := ParseOnceSpec(tr.Spec)
				if parseErr != nil {
					s.logger.ErrorContext(ctx, schedulerLogEvent,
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

			nextEntries[key] = entry
		}
	}

	s.mu.Lock()
	for key, entry := range nextEntries {
		if prev, exists := s.entries[key]; exists && prev.specDigest == entry.specDigest {
			entry.watermark = prev.watermark
			entry.onceEvaluated = prev.onceEvaluated
		}
	}
	s.entries = nextEntries
	s.routines = nextRoutines
	s.reloadGen++
	s.mu.Unlock()

	return nil
}

// Tick acquires or renews leadership and evaluates every due `schedule` and
// `once` trigger up to clock.Now(). Non-leader replicas return (nil, nil)
// without claiming or dispatching any fire.
func (s *Scheduler) Tick(ctx context.Context) (tickResults []DispatchResult, tickErr error) {
	if s == nil || s.dispatcher == nil || s.elector == nil {
		return nil, fmt.Errorf("%w: scheduler is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tickStart := s.clock.Now().UTC()
	tickSkipped := false
	defer func() {
		if s.instruments == nil {
			return
		}
		durMs := float64(s.clock.Now().UTC().Sub(tickStart).Microseconds()) / 1000.0
		if durMs < 0 {
			durMs = 0
		}
		outcome := "ok"
		if tickErr != nil {
			outcome = "error"
			s.instruments.RuntimeErrors.Add(ctx, 1,
				attribute.String("component", "scheduler"),
				attribute.String("error_kind", "internal"),
			)
		} else if tickSkipped {
			outcome = "skipped"
		}
		s.instruments.WorkerJobs.Add(ctx, 1,
			attribute.String("worker_kind", "cloud_scheduler"),
			attribute.String("outcome", outcome),
		)
		s.instruments.WorkerJobDuration.Record(ctx, durMs,
			attribute.String("worker_kind", "cloud_scheduler"),
			attribute.String("outcome", outcome),
		)
	}()

	leader, err := s.elector.Acquire(ctx, s.holderID, s.leaderTTL)
	if err != nil {
		s.setLeader(false)
		return nil, fmt.Errorf("routines/cloud: leader election acquire: %w", err)
	}
	s.setLeader(leader)
	if !leader {
		tickSkipped = true
		return nil, nil
	}

	now := s.clock.Now().UTC()
	nowMinute := now.Truncate(time.Minute)

	type dueFire struct {
		key         entryKey
		routine     fire.Routine
		trigger     fire.Trigger
		scheduledAt time.Time
		isOnce      bool
	}

	var due []dueFire

	s.mu.Lock()
	for key, entry := range s.entries {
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
				due = append(due, dueFire{
					key:         key,
					routine:     entry.routine.Clone(),
					trigger:     entry.trigger.Clone(),
					scheduledAt: next,
				})
				cursor = next
				count++
			}
			if count == s.maxCatchUpPerEntry && cursor.Before(nowMinute) {
				s.logger.WarnContext(ctx, schedulerLogEvent,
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
			due = append(due, dueFire{
				key:         key,
				routine:     entry.routine.Clone(),
				trigger:     entry.trigger.Clone(),
				scheduledAt: entry.onceAt,
				isOnce:      true,
			})
		}
	}
	s.mu.Unlock()

	results := make([]DispatchResult, 0, len(due))
	var firstErr error
	for _, item := range due {
		acctCtx := ports.WithAccount(ctx, item.routine.AccountID)
		res, fireErr := s.dispatcher.Fire(acctCtx, DispatchRequest{
			Routine:     item.routine,
			Trigger:     item.trigger,
			ScheduledAt: item.scheduledAt,
		})
		if fireErr != nil {
			if firstErr == nil {
				firstErr = fireErr
			}
			continue
		}
		results = append(results, res)
	}
	return results, firstErr
}

// HandleDeviceReconnect reconciles pending routine fires for botID within the
// tenant account attached to ctx, using the scheduler's loaded routine table
// (reloading from RoutineSource if a routine is not cached).
func (s *Scheduler) HandleDeviceReconnect(ctx context.Context, botID string) ([]DispatchResult, error) {
	if s == nil || s.dispatcher == nil {
		return nil, fmt.Errorf("%w: scheduler is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	lookup := RoutineLookupFunc(func(callCtx context.Context, routineID string) (fire.Routine, bool, error) {
		s.mu.Lock()
		r, ok := s.routines[routineMapKey(accountID, routineID)]
		s.mu.Unlock()
		if ok {
			return r.Clone(), true, nil
		}
		if reloadErr := s.Reload(callCtx); reloadErr != nil {
			return fire.Routine{}, false, reloadErr
		}
		s.mu.Lock()
		r, ok = s.routines[routineMapKey(accountID, routineID)]
		s.mu.Unlock()
		if ok {
			return r.Clone(), true, nil
		}
		return fire.Routine{}, false, nil
	})

	return s.dispatcher.ReconcilePending(ctx, botID, lookup)
}

// Run runs the cloud scheduler loop until ctx is canceled:
//   - performs an initial Reload and Tick,
//   - subscribes to ReloadTopic on Bus (when configured) to reload immediately
//     on routine changes,
//   - wakes at the earliest next due trigger fire (bounded by LeaderRenewInterval),
//   - voluntarily releases leadership on graceful shutdown.
func (s *Scheduler) Run(ctx context.Context) error {
	if s == nil || s.source == nil || s.dispatcher == nil || s.elector == nil {
		return fmt.Errorf("%w: scheduler is not properly initialized", ports.ErrInvalidInput)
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
			return fmt.Errorf("routines/cloud: subscribe %q: %w", s.reloadTopic, err)
		}
		defer func() { _ = sub.Unsubscribe() }()
		busCh = sub.Messages()
	}

	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = s.elector.Release(releaseCtx, s.holderID)
		s.setLeader(false)
	}()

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
	wait := s.leaderRenewInterval

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.isLeader {
		return wait
	}

	for _, entry := range s.entries {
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

func (s *Scheduler) setLeader(v bool) {
	s.mu.Lock()
	s.isLeader = v
	s.mu.Unlock()
}

func routineMapKey(accountID, routineID string) string {
	return accountID + "|" + routineID
}
