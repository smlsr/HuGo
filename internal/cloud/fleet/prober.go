package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Status and version sentinel constants per docs/spec/VERSIONING.md V4 & V8.4.
const (
	VersionUnreachable = "unreachable"

	StatusOK       = "ok"
	StatusDegraded = "degraded"
	StatusDown     = "down"

	ModeLive        = "live"
	ModeMaintenance = "maintenance"

	// DefaultProbeTimeout is the per-target HTTP probe timeout (VER-020).
	DefaultProbeTimeout = 2500 * time.Millisecond

	// DefaultCacheTTL is the in-memory FleetReport cache duration per API instance (VER-020).
	DefaultCacheTTL = 5 * time.Second

	// DefaultHeartbeatFreshness is the maximum heartbeat age considered ok (VERSIONING.md V4).
	DefaultHeartbeatFreshness = 60 * time.Second

	// defaultMinMetricFlushInterval throttles asynchronous ForceFlush calls on
	// fleet probes well beyond the OTel collector batch timeout (1s) so repeated
	// /api/v1/healthz probes cannot merge duplicate TimeSeries points into one
	// Cloud Monitoring CreateTimeSeries RPC (CR-052, D-112).
	defaultMinMetricFlushInterval = 15 * time.Second

	maxHealthBodyBytes = 256 << 10 // 256 KiB cap on target /healthz response bodies
)

// ErrProberUnavailable indicates a total failure of the fleet prober (mapped to
// HTTP 503 FLEET_UNAVAILABLE by Handler).
var ErrProberUnavailable = errors.New("fleet health prober unavailable")

// BuildIdentity carries the build metadata of the responding API gateway.
type BuildIdentity struct {
	Service     string
	Version     string
	BaseVersion string
	Build       string
	Hash        string
	ShortHash   string
	BuildDate   string
	GoVersion   string
	StartedAt   time.Time
}

// CurrentBuildIdentity snapshots the running binary's linker-stamped buildinfo.
func CurrentBuildIdentity(serviceName string) BuildIdentity {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = ServiceCloudAPI
	}
	base := strings.TrimSpace(buildinfo.BaseVersion)
	if base == "" {
		base = "0.0.0"
	}
	buildNum := strings.TrimSpace(buildinfo.BuildNumber)
	if buildNum == "" {
		buildNum = "0"
	}
	return BuildIdentity{
		Service:     serviceName,
		Version:     buildinfo.FullVersion(),
		BaseVersion: base,
		Build:       buildNum,
		Hash:        buildinfo.Commit(),
		ShortHash:   buildinfo.ShortHash(),
		BuildDate:   buildinfo.Built(),
		GoVersion:   runtime.Version(),
		StartedAt:   buildinfo.StartedAt().UTC(),
	}
}

// HeartbeatAgent describes a non-probed remote daemon/companion (hugod,
// hugo-boxd) reported via last heartbeat and shown in report.Runnerd (D-V6).
type HeartbeatAgent struct {
	Service     string
	Program     string
	Module      string
	Kind        string
	Version     string
	BaseVersion string
	Build       string
	Hash        string
	ShortHash   string
	BuildDate   string
	Go          string
	StartedAt   string
	UptimeSec   string
	LastSeen    time.Time
}

// HeartbeatSource supplies remote daemon/companion heartbeats for report.Runnerd.
type HeartbeatSource interface {
	ListHeartbeats(ctx context.Context) ([]HeartbeatAgent, error)
}

// HeartbeatSourceFunc adapts a function to HeartbeatSource.
type HeartbeatSourceFunc func(ctx context.Context) ([]HeartbeatAgent, error)

// ListHeartbeats implements HeartbeatSource.
func (f HeartbeatSourceFunc) ListHeartbeats(ctx context.Context) ([]HeartbeatAgent, error) {
	return f(ctx)
}

// CorpusProvider supplies in-process corpus rows (e.g. computer-image or
// plugins-bundle) computed from manifests rather than HTTP /healthz probes.
type CorpusProvider interface {
	CorpusRows(ctx context.Context, refShort string) ([]gen.FleetServiceRow, error)
}

// MetricFlusher triggers an asynchronous metric flush after a fresh fleet probe
// so freshly recorded hugo.fleet.version_match gauges reach the collector promptly.
type MetricFlusher interface {
	ForceFlush(ctx context.Context) error
}

// ProberOption customizes a Prober.
type ProberOption func(*Prober)

// WithHTTPClient sets the HTTP client used to probe target /healthz endpoints.
func WithHTTPClient(c *http.Client) ProberOption {
	return func(p *Prober) {
		if c != nil {
			p.httpClient = c
		}
	}
}

// WithClock sets the ports.Clock used for cache expiry, timestamps, and heartbeats.
func WithClock(c ports.Clock) ProberOption {
	return func(p *Prober) {
		if c != nil {
			p.clock = c
		}
	}
}

// WithProbeTimeout sets the per-target HTTP probe timeout (defaults to 2500ms).
func WithProbeTimeout(d time.Duration) ProberOption {
	return func(p *Prober) {
		if d > 0 {
			p.probeTimeout = d
		}
	}
}

// WithCacheTTL sets the in-memory FleetReport cache duration (defaults to 5s).
func WithCacheTTL(d time.Duration) ProberOption {
	return func(p *Prober) {
		if d >= 0 {
			p.cacheTTL = d
		}
	}
}

// WithBuildIdentity overrides the gateway build identity snapshot (for tests).
func WithBuildIdentity(id BuildIdentity) ProberOption {
	return func(p *Prober) {
		p.identity = &id
	}
}

// WithMode sets the reported fleet mode ("live" or "maintenance").
func WithMode(mode string) ProberOption {
	return func(p *Prober) {
		if m := strings.TrimSpace(mode); m != "" {
			p.mode = m
		}
	}
}

// WithUpgradeWindow marks exported hugo.fleet.version_match datapoints with
// upgrade_window="true" when an orchestrated upgrade is in progress (VER-025).
func WithUpgradeWindow(fn func() bool) ProberOption {
	return func(p *Prober) {
		p.upgradeWindow = fn
	}
}

// WithVersionMatchGauge wires the cataloged hugo.fleet.version_match OTel gauge.
func WithVersionMatchGauge(g telemetry.Int64Gauge) ProberOption {
	return func(p *Prober) {
		p.versionMatchGauge = g
	}
}

// WithMetricFlusher wires an optional OTel MetricFlusher invoked asynchronously
// after fresh fleet probes.
func WithMetricFlusher(f MetricFlusher) ProberOption {
	return func(p *Prober) {
		p.metricFlusher = f
	}
}

// WithLogger sets the structured logger for inf.inf_fleet events.
func WithLogger(l *slog.Logger) ProberOption {
	return func(p *Prober) {
		if l != nil {
			p.logger = l
		}
	}
}

// WithHeartbeatSource registers a HeartbeatSource for report.Runnerd (D-V6).
func WithHeartbeatSource(src HeartbeatSource) ProberOption {
	return func(p *Prober) {
		p.heartbeats = src
	}
}

// WithCorpusProvider registers a CorpusProvider for manifest-backed rows.
func WithCorpusProvider(cp CorpusProvider) ProberOption {
	return func(p *Prober) {
		p.corpus = cp
	}
}

// WithSchemaVersionProvider configures the lookup for report.SchemaVersion.
func WithSchemaVersionProvider(fn func(context.Context) (string, error)) ProberOption {
	return func(p *Prober) {
		p.schemaVersionFn = fn
	}
}

// WithSkillsBundleVersionProvider configures the lookup for report.SkillsBundleVersion.
func WithSkillsBundleVersionProvider(fn func(context.Context) (string, error)) ProberOption {
	return func(p *Prober) {
		p.skillsBundleFn = fn
	}
}

// WithHeartbeatFreshness overrides the 60s heartbeat freshness window.
func WithHeartbeatFreshness(d time.Duration) ProberOption {
	return func(p *Prober) {
		if d > 0 {
			p.heartbeatFreshness = d
		}
	}
}

// Prober probes all configured fleet targets concurrently, caches the resulting
// FleetReport with singleflight deduplication, computes parity and rollups, and
// records the hugo.fleet.version_match gauge.
type Prober struct {
	registry           *Registry
	httpClient         *http.Client
	clock              ports.Clock
	probeTimeout       time.Duration
	cacheTTL           time.Duration
	heartbeatFreshness time.Duration
	mode               string
	identity           *BuildIdentity
	upgradeWindow      func() bool
	versionMatchGauge  telemetry.Int64Gauge
	metricFlusher      MetricFlusher
	logger             *slog.Logger
	heartbeats         HeartbeatSource
	corpus             CorpusProvider
	schemaVersionFn    func(context.Context) (string, error)
	skillsBundleFn     func(context.Context) (string, error)
	initErr            error

	// lifeCtx is canceled by Close so detached probes, schema lookups and
	// metric flushes abort on shutdown.
	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	mu        sync.Mutex
	cached    *gen.FleetReport
	cachedAt  time.Time
	inflight  *probeFlight
	lastFlush time.Time
	closed    bool

	flushing atomic.Bool
	// bgWG counts probe flights and metric flushes. Add is only called while
	// holding mu with closed == false, so it never races Close's Wait.
	bgWG sync.WaitGroup
}

type probeFlight struct {
	done     chan struct{}
	cancel   context.CancelFunc
	waiters  int
	canceled bool
	report   *gen.FleetReport
	err      error
}

// NewProber constructs a Prober for reg with the given options.
func NewProber(reg *Registry, opts ...ProberOption) *Prober {
	p := &Prober{
		registry: reg,
		httpClient: &http.Client{
			Transport: &http.Transport{
				MaxIdleConns:        32,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     30 * time.Second,
			},
			// Do not follow redirects across internal service boundaries.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		clock:              ports.RealClock{},
		probeTimeout:       DefaultProbeTimeout,
		cacheTTL:           DefaultCacheTTL,
		heartbeatFreshness: DefaultHeartbeatFreshness,
		mode:               ModeLive,
	}
	p.lifeCtx, p.lifeCancel = context.WithCancel(context.Background())
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

// NewUnavailableProber constructs a Prober that fails closed with
// ErrProberUnavailable (for example when FLEET_ENDPOINTS fails validation).
func NewUnavailableProber(err error) *Prober {
	if err == nil {
		err = ErrProberUnavailable
	}
	p := &Prober{
		clock:   ports.RealClock{},
		mode:    ModeLive,
		initErr: err,
	}
	p.lifeCtx, p.lifeCancel = context.WithCancel(context.Background())
	return p
}

// Close stops new background work, cancels in-flight probes, schema lookups and
// metric flushes, and waits for their goroutines to exit. ProbeAll calls after
// Close that miss the cache fail with ErrProberUnavailable.
func (p *Prober) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	if p.lifeCancel != nil {
		p.lifeCancel()
	}
	done := make(chan struct{})
	go func() {
		p.bgWG.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SelfReport builds an in-process FleetReport containing only the API gateway's
// own row without making any outbound network probes (plain GET /api/v1/healthz).
func (p *Prober) SelfReport(ctx context.Context) (*gen.FleetReport, error) {
	if p == nil {
		return nil, ErrProberUnavailable
	}
	if p.initErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrProberUnavailable, p.initErr)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	now := p.clock.Now().UTC()
	selfTarget := p.registry.SelfTarget()
	id := p.resolveIdentity(selfTarget.Service)
	selfRow := p.buildSelfRow(selfTarget, id, now)

	uptime := formatUptimeSec(now, id.StartedAt)
	started := id.StartedAt.UTC().Format(time.RFC3339)

	report := &gen.FleetReport{
		Status:      StatusOK,
		Service:     id.Service,
		Mode:        p.mode,
		CheckedAt:   now.Format(time.RFC3339),
		Version:     id.Version,
		BaseVersion: strPtrIfNotEmpty(id.BaseVersion),
		Build:       strPtrIfNotEmpty(id.Build),
		Hash:        strPtrIfNotEmpty(id.Hash),
		ShortHash:   strPtrIfNotEmpty(id.ShortHash),
		BuildDate:   strPtrIfNotEmpty(id.BuildDate),
		Go:          strPtrIfNotEmpty(id.GoVersion),
		StartedAt:   strPtrIfNotEmpty(started),
		UptimeSec:   strPtrIfNotEmpty(uptime),
		Services:    []gen.FleetServiceRow{selfRow},
		Runnerd:     []gen.FleetServiceRow{},
	}
	Rollup(report, map[string]bool{selfTarget.Service: true})
	p.recordMetrics(ctx, report)
	p.triggerAsyncFlush()
	return report, nil
}

// ProbeAll returns a FleetReport across all configured fleet targets using the
// 5s in-memory cache and singleflight deduplication (GET /api/v1/healthz?all=true).
// Concurrent callers share one in-flight probe; a probe canceled by all callers
// is never cached (VER-020).
func (p *Prober) ProbeAll(ctx context.Context) (*gen.FleetReport, error) {
	if p == nil || p.registry == nil {
		return nil, ErrProberUnavailable
	}
	if p.initErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrProberUnavailable, p.initErr)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()
	now := p.clock.Now().UTC()
	if p.cached != nil && p.cacheTTL > 0 && now.Sub(p.cachedAt) < p.cacheTTL {
		hit := cloneFleetReport(p.cached)
		p.mu.Unlock()
		return hit, nil
	}

	flight := p.inflight
	if flight == nil {
		if p.closed {
			p.mu.Unlock()
			return nil, ErrProberUnavailable
		}
		// The probe keeps the leader's context values (trace) but not its
		// cancellation, so one caller leaving never aborts the others; only
		// Close or every waiter leaving cancels it.
		probeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		stop := context.AfterFunc(p.lifecycle(), cancel)
		flight = &probeFlight{
			done:    make(chan struct{}),
			cancel:  func() { stop(); cancel() },
			waiters: 1,
		}
		p.inflight = flight
		p.bgWG.Add(1)
		go p.runFlight(probeCtx, flight)
	} else {
		flight.waiters++
	}
	p.mu.Unlock()

	select {
	case <-flight.done:
		if flight.err != nil {
			return nil, flight.err
		}
		if flight.report == nil {
			return nil, ErrProberUnavailable
		}
		return cloneFleetReport(flight.report), nil

	case <-ctx.Done():
		p.mu.Lock()
		flight.waiters--
		if flight.waiters <= 0 {
			select {
			case <-flight.done:
				// Already finished; nothing to cancel.
			default:
				flight.canceled = true
				flight.cancel()
				if p.inflight == flight {
					p.inflight = nil
				}
			}
		}
		p.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (p *Prober) runFlight(probeCtx context.Context, flight *probeFlight) {
	defer p.bgWG.Done()
	defer flight.cancel()

	report, err := p.executeProbe(probeCtx)

	p.mu.Lock()
	canceled := flight.canceled || probeCtx.Err() != nil
	if canceled {
		if err == nil {
			err = probeCtx.Err()
			if err == nil {
				err = context.Canceled
			}
		}
		flight.report = nil
		flight.err = err
	} else {
		flight.report = report
		flight.err = err
		if err == nil && report != nil && p.cacheTTL > 0 {
			p.cached = cloneFleetReport(report)
			p.cachedAt = p.clock.Now().UTC()
		}
	}
	if p.inflight == flight {
		p.inflight = nil
	}
	p.mu.Unlock()

	// Record metrics and structured log before closing flight.done so callers
	// observe a strict happens-before edge upon ProbeAll return.
	if !canceled && err == nil && report != nil {
		obsCtx := context.WithoutCancel(probeCtx)
		p.recordMetrics(obsCtx, report)
		p.logProbeOutcome(obsCtx, report)
		p.triggerAsyncFlush()
	}
	close(flight.done)
}

func (p *Prober) executeProbe(ctx context.Context) (*gen.FleetReport, error) {
	targets := p.registry.Targets()
	if len(targets) == 0 {
		return nil, ErrProberUnavailable
	}

	now := p.clock.Now().UTC()
	selfTarget := p.registry.SelfTarget()
	id := p.resolveIdentity(selfTarget.Service)

	type probeSlot struct {
		row     gen.FleetServiceRow
		include bool
	}
	slots := make([]probeSlot, len(targets))

	var wg sync.WaitGroup
	for i, target := range targets {
		if target.Self {
			slots[i] = probeSlot{
				row:     p.buildSelfRow(target, id, now),
				include: true,
			}
			continue
		}
		wg.Add(1)
		go func(idx int, t Target) {
			defer wg.Done()
			row, ok := p.probeTarget(ctx, t, id.Version, id.ShortHash)
			slots[idx] = probeSlot{row: row, include: ok}
		}(i, target)
	}

	// Probe optional auxiliary providers concurrently with service HTTP probes.
	var (
		runnerdRows  []gen.FleetServiceRow
		corpusRows   []gen.FleetServiceRow
		schemaVer    string
		skillsBundle string
	)

	if p.heartbeats != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hbCtx, cancel := context.WithTimeout(ctx, p.probeTimeout)
			defer cancel()
			agents, err := p.heartbeats.ListHeartbeats(hbCtx)
			if err != nil {
				return
			}
			runnerdRows = p.buildHeartbeatRows(agents, now, id.Version, id.ShortHash)
		}()
	}

	if p.corpus != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cCtx, cancel := context.WithTimeout(ctx, p.probeTimeout)
			defer cancel()
			rows, err := p.corpus.CorpusRows(cCtx, id.ShortHash)
			if err != nil {
				return
			}
			for j := range rows {
				rows[j].VersionMatch = VersionMatch(rows[j], id.Version, id.ShortHash)
			}
			corpusRows = rows
		}()
	}

	if p.schemaVersionFn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sCtx, cancel := context.WithTimeout(ctx, minDuration(p.probeTimeout, time.Second))
			defer cancel()
			if v, err := p.schemaVersionFn(sCtx); err == nil {
				schemaVer = strings.TrimSpace(v)
			}
		}()
	}

	if p.skillsBundleFn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sCtx, cancel := context.WithTimeout(ctx, minDuration(p.probeTimeout, time.Second))
			defer cancel()
			if v, err := p.skillsBundleFn(sCtx); err == nil {
				skillsBundle = strings.TrimSpace(v)
			}
		}()
	}

	wg.Wait()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	services := make([]gen.FleetServiceRow, 0, len(targets)+len(corpusRows))
	for _, s := range slots {
		if s.include {
			services = append(services, s.row)
		}
	}
	services = append(services, corpusRows...)

	if runnerdRows == nil {
		runnerdRows = []gen.FleetServiceRow{}
	}

	uptime := formatUptimeSec(now, id.StartedAt)
	started := id.StartedAt.UTC().Format(time.RFC3339)

	report := &gen.FleetReport{
		Status:              StatusOK,
		Service:             id.Service,
		Mode:                p.mode,
		CheckedAt:           now.Format(time.RFC3339),
		Version:             id.Version,
		BaseVersion:         strPtrIfNotEmpty(id.BaseVersion),
		Build:               strPtrIfNotEmpty(id.Build),
		Hash:                strPtrIfNotEmpty(id.Hash),
		ShortHash:           strPtrIfNotEmpty(id.ShortHash),
		BuildDate:           strPtrIfNotEmpty(id.BuildDate),
		Go:                  strPtrIfNotEmpty(id.GoVersion),
		StartedAt:           strPtrIfNotEmpty(started),
		UptimeSec:           strPtrIfNotEmpty(uptime),
		SchemaVersion:       strPtrIfNotEmpty(schemaVer),
		SkillsBundleVersion: strPtrIfNotEmpty(skillsBundle),
		Services:            services,
		Runnerd:             runnerdRows,
	}
	Rollup(report, p.registry.RequiredSet())
	return report, nil
}

func (p *Prober) probeTarget(ctx context.Context, target Target, refVer, refShort string) (gen.FleetServiceRow, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, p.probeTimeout)
	defer cancel()

	start := p.clock.Now()
	reqURL := ProbeURL(target.Endpoint)
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return failedRow(target, elapsedMs(p.clock.Now().Sub(start)), err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.httpClient.Do(req)
	latency := elapsedMs(p.clock.Now().Sub(start))
	if err != nil {
		return failedRow(target, latency, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return failedRow(target, latency, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode))
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHealthBodyBytes+1))
	if err != nil {
		return failedRow(target, latency, err)
	}
	if len(body) > maxHealthBodyBytes {
		return failedRow(target, latency, errors.New("health response exceeded size limit"))
	}

	var payload healthzPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return failedRow(target, latency, errors.New("invalid healthz JSON payload"))
	}

	status := strings.ToLower(strings.TrimSpace(payload.Status))
	if status == "" {
		status = StatusOK
	}
	if !IsUpStatus(status) {
		msg := strings.TrimSpace(payload.Message)
		if msg == "" {
			msg = "service reported status " + status
		}
		return failedRow(target, latency, errors.New(msg))
	}

	version := strings.TrimSpace(payload.Version)
	if version == "" {
		version = strings.TrimSpace(resp.Header.Get("X-Hugo-Version"))
	}
	if version == "" {
		return failedRow(target, latency, errors.New("missing version in healthz payload"))
	}

	hash := firstNonEmpty(payload.Hash, payload.Commit)
	shortHash := strings.TrimSpace(payload.ShortHash)
	if shortHash == "" {
		shortHash = strings.TrimSpace(resp.Header.Get("X-Hugo-Commit"))
	}
	if shortHash == "" {
		shortHash = deriveShortHash(hash, version)
	}

	buildDate := firstNonEmpty(payload.BuildDate, payload.BuildTime)
	runtimeInfo := firstNonEmpty(payload.Go, payload.Runtime)
	lat := latency

	row := gen.FleetServiceRow{
		Service:     target.Service,
		Program:     target.Program,
		Module:      target.Module,
		Kind:        target.Kind,
		Status:      StatusOK,
		Version:     version,
		BaseVersion: strPtrIfNotEmpty(payload.BaseVersion),
		Build:       strPtrIfNotEmpty(string(payload.Build)),
		Hash:        strPtrIfNotEmpty(hash),
		ShortHash:   strPtrIfNotEmpty(shortHash),
		BuildDate:   strPtrIfNotEmpty(buildDate),
		Go:          strPtrIfNotEmpty(runtimeInfo),
		StartedAt:   strPtrIfNotEmpty(payload.StartedAt),
		UptimeSec:   strPtrIfNotEmpty(string(payload.UptimeSec)),
		LatencyMs:   &lat,
	}
	row.VersionMatch = VersionMatch(row, refVer, refShort)
	return row, true
}

func failedRow(target Target, latency int, err error) (gen.FleetServiceRow, bool) {
	if target.Optional {
		return gen.FleetServiceRow{}, false
	}
	lat := latency
	msg := ""
	if err != nil {
		msg = app.ScrubError(err)
	}
	return gen.FleetServiceRow{
		Service:      target.Service,
		Program:      target.Program,
		Module:       target.Module,
		Kind:         target.Kind,
		Status:       StatusDown,
		Version:      VersionUnreachable,
		LatencyMs:    &lat,
		VersionMatch: false,
		Message:      strPtrIfNotEmpty(msg),
	}, true
}

func (p *Prober) buildSelfRow(target Target, id BuildIdentity, now time.Time) gen.FleetServiceRow {
	zero := 0
	uptime := formatUptimeSec(now, id.StartedAt)
	started := id.StartedAt.UTC().Format(time.RFC3339)
	return gen.FleetServiceRow{
		Service:      target.Service,
		Program:      target.Program,
		Module:       target.Module,
		Kind:         target.Kind,
		Status:       StatusOK,
		Version:      id.Version,
		BaseVersion:  strPtrIfNotEmpty(id.BaseVersion),
		Build:        strPtrIfNotEmpty(id.Build),
		Hash:         strPtrIfNotEmpty(id.Hash),
		ShortHash:    strPtrIfNotEmpty(id.ShortHash),
		BuildDate:    strPtrIfNotEmpty(id.BuildDate),
		Go:           strPtrIfNotEmpty(id.GoVersion),
		StartedAt:    strPtrIfNotEmpty(started),
		UptimeSec:    strPtrIfNotEmpty(uptime),
		LatencyMs:    &zero,
		VersionMatch: true,
	}
}

func (p *Prober) buildHeartbeatRows(agents []HeartbeatAgent, now time.Time, refVer, refShort string) []gen.FleetServiceRow {
	if len(agents) == 0 {
		return []gen.FleetServiceRow{}
	}
	rows := make([]gen.FleetServiceRow, 0, len(agents))
	for _, a := range agents {
		status := StatusDown
		if !a.LastSeen.IsZero() && now.Sub(a.LastSeen) < p.heartbeatFreshness {
			status = StatusOK
		}
		program := strings.TrimSpace(a.Program)
		if program == "" {
			program = "Clients"
		}
		module := strings.TrimSpace(a.Module)
		if module == "" {
			module = "AGENT"
		}
		kind := strings.TrimSpace(a.Kind)
		if kind == "" {
			kind = KindAgent
		}
		ver := strings.TrimSpace(a.Version)
		if ver == "" {
			ver = VersionUnreachable
		}
		shortHash := strings.TrimSpace(a.ShortHash)
		if shortHash == "" {
			shortHash = deriveShortHash(a.Hash, ver)
		}
		row := gen.FleetServiceRow{
			Service:     strings.TrimSpace(a.Service),
			Program:     program,
			Module:      module,
			Kind:        kind,
			Status:      status,
			Version:     ver,
			BaseVersion: strPtrIfNotEmpty(a.BaseVersion),
			Build:       strPtrIfNotEmpty(a.Build),
			Hash:        strPtrIfNotEmpty(a.Hash),
			ShortHash:   strPtrIfNotEmpty(shortHash),
			BuildDate:   strPtrIfNotEmpty(a.BuildDate),
			Go:          strPtrIfNotEmpty(a.Go),
			StartedAt:   strPtrIfNotEmpty(a.StartedAt),
			UptimeSec:   strPtrIfNotEmpty(a.UptimeSec),
		}
		row.VersionMatch = VersionMatch(row, refVer, refShort)
		rows = append(rows, row)
	}
	return rows
}

func (p *Prober) lifecycle() context.Context {
	if p.lifeCtx == nil {
		return context.Background()
	}
	return p.lifeCtx
}

func (p *Prober) resolveIdentity(defaultService string) BuildIdentity {
	if p.identity != nil {
		id := *p.identity
		if strings.TrimSpace(id.Service) == "" {
			id.Service = defaultService
		}
		return id
	}
	return CurrentBuildIdentity(defaultService)
}

func (p *Prober) recordMetrics(ctx context.Context, report *gen.FleetReport) {
	if report == nil {
		return
	}
	upgradeWin := false
	if p.upgradeWindow != nil {
		upgradeWin = p.upgradeWindow()
	}
	upgradeAttr := strconv.FormatBool(upgradeWin)

	for _, row := range report.Services {
		val := int64(0)
		if IsUpStatus(row.Status) && row.VersionMatch {
			val = 1
		}
		p.versionMatchGauge.Record(
			ctx,
			val,
			attribute.String("service", row.Service),
			attribute.String("upgrade_window", upgradeAttr),
		)
	}
}

func (p *Prober) triggerAsyncFlush() {
	if p.metricFlusher == nil {
		return
	}
	now := p.clock.Now().UTC()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	if !p.lastFlush.IsZero() && now.Sub(p.lastFlush) < defaultMinMetricFlushInterval {
		p.mu.Unlock()
		return
	}
	if !p.flushing.CompareAndSwap(false, true) {
		p.mu.Unlock()
		return
	}
	p.lastFlush = now
	p.bgWG.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.bgWG.Done()
		defer p.flushing.Store(false)
		flushCtx, cancel := context.WithTimeout(p.lifecycle(), 1500*time.Millisecond)
		defer cancel()
		_ = p.metricFlusher.ForceFlush(flushCtx)
	}()
}

func (p *Prober) logProbeOutcome(ctx context.Context, report *gen.FleetReport) {
	if p.logger == nil || report == nil {
		return
	}
	p.logger.InfoContext(
		ctx,
		"inf.inf_fleet",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", report.Status),
		slog.Int("total_services", report.TotalServices),
		slog.Int("up_services", report.UpServices),
		slog.Int("matched_services", report.MatchedServices),
		slog.Bool("all_up", report.AllUp),
		slog.Bool("all_version_match", report.AllVersionMatch),
	)
}

// IsUpStatus reports whether status indicates a healthy running service.
func IsUpStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case StatusOK, "up", "ready":
		return true
	default:
		return false
	}
}

// VersionMatch computes version parity for row against refVer and refShort
// per docs/spec/VERSIONING.md V4 (VER-022) and V8.4:
//   - Down, empty, unreachable, or literal "dev" rows never match.
//   - Corpus rows match when their recorded non-dev shortHash equals refShort.
//   - Service rows match on exact 5-part version equality, or on non-empty,
//     non-"—", non-"dev" shortHash parity.
func VersionMatch(row gen.FleetServiceRow, refVer, refShort string) bool {
	if !IsUpStatus(row.Status) {
		return false
	}
	ver := strings.TrimSpace(row.Version)
	if ver == "" || ver == VersionUnreachable || ver == "—" || strings.EqualFold(ver, "dev") {
		return false
	}
	refVer = strings.TrimSpace(refVer)
	refShort = strings.TrimSpace(refShort)

	short := ""
	if row.ShortHash != nil {
		short = strings.TrimSpace(*row.ShortHash)
	}
	if strings.EqualFold(row.Kind, KindCorpus) {
		return validParityShortHash(short) && validParityShortHash(refShort) && strings.EqualFold(short, refShort)
	}
	if refVer != "" && refVer != VersionUnreachable && refVer != "—" && !strings.EqualFold(refVer, "dev") && ver == refVer {
		return true
	}
	return validParityShortHash(short) && validParityShortHash(refShort) && strings.EqualFold(short, refShort)
}

func validParityShortHash(h string) bool {
	if h == "" || h == "—" || strings.EqualFold(h, "dev") || strings.EqualFold(h, "unknown") {
		return false
	}
	return true
}

// Rollup computes TotalServices, UpServices, MatchedServices, AllUp,
// AllVersionMatch, and Status over report.Services per VERSIONING.md V8.4.
// Heartbeat rows in report.Runnerd are intentionally excluded from rollups (D-V6).
func Rollup(report *gen.FleetReport, required map[string]bool) {
	if report == nil {
		return
	}
	if report.Services == nil {
		report.Services = []gen.FleetServiceRow{}
	}
	if report.Runnerd == nil {
		report.Runnerd = []gen.FleetServiceRow{}
	}

	report.TotalServices = len(report.Services)
	up := 0
	matched := 0
	upByService := make(map[string]bool, len(report.Services))

	for _, row := range report.Services {
		if IsUpStatus(row.Status) {
			up++
			upByService[row.Service] = true
			if row.VersionMatch {
				matched++
			}
		}
	}

	report.UpServices = up
	report.MatchedServices = matched

	allRequiredUp := true
	for svc, isReq := range required {
		if isReq && !upByService[svc] {
			allRequiredUp = false
			break
		}
	}

	report.AllUp = report.TotalServices > 0 && up == report.TotalServices && allRequiredUp
	report.AllVersionMatch = report.AllUp && matched == report.TotalServices
	if report.AllUp {
		report.Status = StatusOK
	} else {
		report.Status = StatusDegraded
	}
}

// cloneFleetReport returns a deep copy so concurrent callers and redaction
// never mutate a cached FleetReport.
func cloneFleetReport(in *gen.FleetReport) *gen.FleetReport {
	if in == nil {
		return nil
	}
	out := *in
	out.BaseVersion = cloneStrPtr(in.BaseVersion)
	out.Build = cloneStrPtr(in.Build)
	out.BuildDate = cloneStrPtr(in.BuildDate)
	out.Go = cloneStrPtr(in.Go)
	out.Hash = cloneStrPtr(in.Hash)
	out.SchemaVersion = cloneStrPtr(in.SchemaVersion)
	out.ShortHash = cloneStrPtr(in.ShortHash)
	out.SkillsBundleVersion = cloneStrPtr(in.SkillsBundleVersion)
	out.StartedAt = cloneStrPtr(in.StartedAt)
	out.UptimeSec = cloneStrPtr(in.UptimeSec)

	out.Services = cloneServiceRows(in.Services)
	out.Runnerd = cloneServiceRows(in.Runnerd)
	return &out
}

func cloneServiceRows(in []gen.FleetServiceRow) []gen.FleetServiceRow {
	if in == nil {
		return []gen.FleetServiceRow{}
	}
	out := make([]gen.FleetServiceRow, len(in))
	for i, r := range in {
		r.BaseVersion = cloneStrPtr(r.BaseVersion)
		r.Build = cloneStrPtr(r.Build)
		r.BuildDate = cloneStrPtr(r.BuildDate)
		r.Go = cloneStrPtr(r.Go)
		r.Hash = cloneStrPtr(r.Hash)
		r.LatencyMs = cloneIntPtr(r.LatencyMs)
		r.Message = cloneStrPtr(r.Message)
		r.ShortHash = cloneStrPtr(r.ShortHash)
		r.StartedAt = cloneStrPtr(r.StartedAt)
		r.UptimeSec = cloneStrPtr(r.UptimeSec)
		out[i] = r
	}
	return out
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func strPtrIfNotEmpty(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func deriveShortHash(hash, version string) string {
	h := strings.TrimSpace(hash)
	if h != "" && !strings.EqualFold(h, "unknown") && h != "—" && !strings.EqualFold(h, "dev") {
		if len(h) > 9 {
			h = h[:9]
		}
		return strings.ToLower(h)
	}
	parts := strings.Split(strings.TrimSpace(version), ".")
	if len(parts) == 5 && parts[4] != "" {
		return strings.ToLower(parts[4])
	}
	return ""
}

func formatUptimeSec(now, startedAt time.Time) string {
	if startedAt.IsZero() {
		return "0"
	}
	secs := int64(now.Sub(startedAt).Seconds())
	if secs < 0 {
		secs = 0
	}
	return strconv.FormatInt(secs, 10)
}

func elapsedMs(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(d.Milliseconds())
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// flexString unmarshals either a JSON string or a JSON number into a string so
// healthz payloads emitting numeric uptimeSec/build fields decode cleanly.
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(data, &num); err != nil {
		return err
	}
	*f = flexString(num.String())
	return nil
}

type healthzPayload struct {
	Status      string     `json:"status"`
	Service     string     `json:"service"`
	Version     string     `json:"version"`
	BaseVersion string     `json:"baseVersion"`
	Build       flexString `json:"build"`
	Hash        string     `json:"hash"`
	ShortHash   string     `json:"shortHash"`
	Commit      string     `json:"commit"`
	BuildDate   string     `json:"buildDate"`
	BuildTime   string     `json:"buildTime"`
	Go          string     `json:"go"`
	Runtime     string     `json:"runtime"`
	StartedAt   string     `json:"startedAt"`
	UptimeSec   flexString `json:"uptimeSec"`
	Message     string     `json:"message"`
}
