package router

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultFailureCooldown    = 15 * time.Second
	defaultUnhealthyThreshold = 3
	defaultHealthProbeTimeout = 5 * time.Second
)

type healthEntry struct {
	accountID           string
	backendID           string
	health              ports.BrowserBackendHealth
	consecutiveFailures int
	cooldownUntil       time.Time
}

type healthTracker struct {
	mu                 sync.RWMutex
	byAccountKind      map[string]*healthEntry
	byAccountID        map[string]*healthEntry
	unhealthyThreshold int
	defaultCooldown    time.Duration
}

func newHealthTracker(cooldown time.Duration) *healthTracker {
	if cooldown <= 0 {
		cooldown = defaultFailureCooldown
	}
	return &healthTracker{
		byAccountKind:      make(map[string]*healthEntry),
		byAccountID:        make(map[string]*healthEntry),
		unhealthyThreshold: defaultUnhealthyThreshold,
		defaultCooldown:    cooldown,
	}
}

func healthAccountIDKey(accountID, backendID string) string {
	return strings.TrimSpace(accountID) + "|" + strings.TrimSpace(backendID)
}

func healthAccountKindKey(accountID string, kind ports.BrowserBackendKind) string {
	return strings.TrimSpace(accountID) + "|" + string(kind)
}

// get returns the most specific health entry for (accountID, backendID, kind):
// 1) exact tenant-scoped backendID, 2) tenant-scoped kind, 3) process-global kind.
// Tenant-scoped failures NEVER leak into another tenant's lookup.
func (h *healthTracker) get(accountID, backendID string, kind ports.BrowserBackendKind) (healthEntry, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	acct := strings.TrimSpace(accountID)
	bid := strings.TrimSpace(backendID)
	if bid != "" {
		if e, ok := h.byAccountID[healthAccountIDKey(acct, bid)]; ok {
			return *e, true
		}
	}
	if e, ok := h.byAccountKind[healthAccountKindKey(acct, kind)]; ok {
		return *e, true
	}
	if acct != "" {
		if e, ok := h.byAccountKind[healthAccountKindKey("", kind)]; ok {
			return *e, true
		}
	}
	return healthEntry{}, false
}

// set records health scoped to (accountID, backendID, kind) and returns
// (previousState, transitioned).
func (h *healthTracker) set(accountID, backendID string, kind ports.BrowserBackendKind, health ports.BrowserBackendHealth, cooldownUntil time.Time) (ports.BrowserBackendHealthState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	acct := strings.TrimSpace(accountID)
	bid := strings.TrimSpace(backendID)

	if health.Kind == "" {
		health.Kind = kind
	}
	if !health.State.Valid() {
		health.State = ports.BrowserHealthUnknown
	}
	health.Message = telemetry.ScrubString(strings.TrimSpace(health.Message), false)

	var existing *healthEntry
	if bid != "" {
		existing = h.byAccountID[healthAccountIDKey(acct, bid)]
	} else {
		existing = h.byAccountKind[healthAccountKindKey(acct, kind)]
	}

	prevState := ports.BrowserHealthUnknown
	failures := 0
	if existing != nil {
		prevState = existing.health.State
		failures = existing.consecutiveFailures
	}

	switch health.State {
	case ports.BrowserHealthHealthy:
		failures = 0
		cooldownUntil = time.Time{}
	case ports.BrowserHealthDegraded, ports.BrowserHealthUnhealthy:
		if failures == 0 {
			failures = 1
		}
	}

	entry := &healthEntry{
		accountID:           acct,
		backendID:           bid,
		health:              health,
		consecutiveFailures: failures,
		cooldownUntil:       cooldownUntil,
	}
	if bid != "" {
		h.byAccountID[healthAccountIDKey(acct, bid)] = entry
	} else {
		h.byAccountKind[healthAccountKindKey(acct, kind)] = entry
	}
	return prevState, prevState != health.State
}

// recordFailure updates tenant-scoped failure state and cooldown after a backend
// Open/Health error, returning (updatedHealth, previousState, transitioned).
func (h *healthTracker) recordFailure(
	accountID string,
	backendID string,
	kind ports.BrowserBackendKind,
	now time.Time,
	retryAfter time.Duration,
	reason string,
) (ports.BrowserBackendHealth, ports.BrowserBackendHealthState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	acct := strings.TrimSpace(accountID)
	bid := strings.TrimSpace(backendID)

	var existing *healthEntry
	if bid != "" {
		existing = h.byAccountID[healthAccountIDKey(acct, bid)]
	} else {
		existing = h.byAccountKind[healthAccountKindKey(acct, kind)]
	}

	prevState := ports.BrowserHealthUnknown
	failures := 0
	if existing != nil {
		prevState = existing.health.State
		failures = existing.consecutiveFailures
	}

	failures++
	nextState := ports.BrowserHealthDegraded
	if failures >= h.unhealthyThreshold {
		nextState = ports.BrowserHealthUnhealthy
	}
	if reason == "disabled" {
		nextState = ports.BrowserHealthDisabled
	}

	cooldown := retryAfter
	if cooldown <= 0 {
		cooldown = h.defaultCooldown
	}
	health := ports.BrowserBackendHealth{
		Kind:      kind,
		State:     nextState,
		CheckedAt: now.UTC(),
		Message:   telemetry.ScrubString(reason, false),
	}
	entry := &healthEntry{
		accountID:           acct,
		backendID:           bid,
		health:              health,
		consecutiveFailures: failures,
		cooldownUntil:       now.UTC().Add(cooldown),
	}
	if bid != "" {
		h.byAccountID[healthAccountIDKey(acct, bid)] = entry
	} else {
		h.byAccountKind[healthAccountKindKey(acct, kind)] = entry
	}
	return health, prevState, prevState != nextState
}

func (h *healthTracker) isInCooldown(accountID, backendID string, kind ports.BrowserBackendKind, now time.Time) bool {
	e, ok := h.get(accountID, backendID, kind)
	if !ok {
		return false
	}
	return !e.cooldownUntil.IsZero() && now.Before(e.cooldownUntil)
}

// GetBackendHealth returns the latest tracked live health state for kind within
// the account scoped on ctx (or process-global health when ctx carries no account).
func (r *Router) GetBackendHealth(ctx context.Context, kind ports.BrowserBackendKind) (ports.BrowserBackendHealth, bool) {
	acct := ""
	if ctx != nil {
		acct, _ = ports.AccountFromContext(ctx)
	}
	e, ok := r.health.get(acct, "", kind)
	if !ok {
		return ports.BrowserBackendHealth{}, false
	}
	return e.health, true
}

// SetBackendHealth updates tracked health for (account, backendID, kind) and
// emits AsyncAPI browser.backend.health if the state transitioned.
func (r *Router) SetBackendHealth(ctx context.Context, backendID string, kind ports.BrowserBackendKind, health ports.BrowserBackendHealth) {
	if health.CheckedAt.IsZero() {
		health.CheckedAt = r.now()
	}
	acct := ""
	if ctx != nil {
		acct, _ = ports.AccountFromContext(ctx)
	}
	prev, transitioned := r.health.set(acct, backendID, kind, health, time.Time{})
	if transitioned {
		r.emitBackendHealthEvent(ctx, backendID, kind, health, prev)
	}
}

// ProbeHealth probes a single concrete BrowserBackend, updates tracked health,
// and emits browser.backend.health on state transitions.
func (r *Router) ProbeHealth(ctx context.Context, backendID string, backend ports.BrowserBackend) (ports.BrowserBackendHealth, error) {
	if backend == nil {
		return ports.BrowserBackendHealth{}, fmt.Errorf("%w: backend must not be nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	acct, _ := ports.AccountFromContext(ctx)
	kind := backend.Kind()

	probeCtx, span := r.tracer.Start(ctx, "browser.router.health_probe",
		trace.WithAttributes(attribute.String("backend_kind", string(kind))),
	)
	defer span.End()

	if _, hasDeadline := probeCtx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		probeCtx, cancel = context.WithTimeout(probeCtx, defaultHealthProbeTimeout)
		defer cancel()
	}

	start := r.now()
	health, err := backend.Health(probeCtx)
	latencyMS := r.now().Sub(start).Milliseconds()
	if latencyMS < 0 {
		latencyMS = 0
	}

	if err != nil {
		reason := classifyFailoverReason(err)
		retryAfter := extractRetryAfter(err)
		updated, prev, transitioned := r.health.recordFailure(acct, backendID, kind, r.now(), retryAfter, reason)
		updated.LatencyMS = latencyMS
		if transitioned {
			r.emitBackendHealthEvent(probeCtx, backendID, kind, updated, prev)
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, reason)
		r.logHealthProbe(probeCtx, backendID, kind, updated)
		return updated, err
	}

	if health.Kind == "" {
		health.Kind = kind
	}
	if health.CheckedAt.IsZero() {
		health.CheckedAt = r.now()
	}
	if health.LatencyMS == 0 {
		health.LatencyMS = latencyMS
	}
	health.Message = telemetry.ScrubString(strings.TrimSpace(health.Message), false)

	var cooldown time.Time
	if health.State == ports.BrowserHealthDegraded || health.State == ports.BrowserHealthUnhealthy {
		cooldown = r.now().Add(r.health.defaultCooldown)
	}
	prev, transitioned := r.health.set(acct, backendID, kind, health, cooldown)
	if transitioned {
		r.emitBackendHealthEvent(probeCtx, backendID, kind, health, prev)
	}
	span.SetAttributes(attribute.String("health", string(health.State)))
	r.logHealthProbe(probeCtx, backendID, kind, health)
	return health, nil
}

// ProbeAllHealth probes all registered backends and returns the collected
// health snapshots.
func (r *Router) ProbeAllHealth(ctx context.Context) ([]ports.BrowserBackendHealth, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.backendsMu.RLock()
	snapshot := make([]ports.BrowserBackend, 0, len(r.backends))
	for _, kind := range ports.AllBrowserBackendKinds() {
		if b, ok := r.backends[kind]; ok && b != nil {
			snapshot = append(snapshot, b)
		}
	}
	r.backendsMu.RUnlock()

	results := make([]ports.BrowserBackendHealth, 0, len(snapshot))
	for _, b := range snapshot {
		h, _ := r.ProbeHealth(ctx, "", b)
		results = append(results, h)
	}
	return results, nil
}

func (r *Router) emitBackendHealthEvent(
	ctx context.Context,
	backendID string,
	kind ports.BrowserBackendKind,
	health ports.BrowserBackendHealth,
	prev ports.BrowserBackendHealthState,
) {
	if r.bus == nil && r.eventSink == nil {
		return
	}
	acct := ""
	if ctx != nil {
		acct, _ = ports.AccountFromContext(ctx)
	}
	effectiveID := strings.TrimSpace(backendID)
	if effectiveID == "" {
		effectiveID = string(kind)
	}
	ev := gen.BrowserBackendHealthEvent{
		BackendID:      effectiveID,
		BackendKind:    string(kind),
		Health:         string(health.State),
		PreviousHealth: string(prev),
		Message:        telemetry.ScrubString(strings.TrimSpace(health.Message), false),
	}
	if health.LatencyMS > 0 {
		ms := health.LatencyMS
		ev.LatencyMs = &ms
	}
	r.publishEvent(ctx, EventTopicBackendHealth, acct, "", "", "", 0, ev)
}

func (r *Router) logHealthProbe(ctx context.Context, backendID string, kind ports.BrowserBackendKind, health ports.BrowserBackendHealth) {
	if r.logger == nil {
		return
	}
	acct := ""
	if ctx != nil {
		acct, _ = ports.AccountFromContext(ctx)
	}
	r.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("backend_id", backendID),
		slog.String("backend_kind", string(kind)),
		slog.String("health", string(health.State)),
		slog.Int64("latency_ms", health.LatencyMS),
		slog.String("outcome", "health_probe"),
	)
}
