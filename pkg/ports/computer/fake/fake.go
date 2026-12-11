// Package fake provides in-memory test doubles for ports.Provider and ports.Box,
// including a BoxHomeDir-confined virtual filesystem, scripted Exec responses,
// browser/screen/input fakes, and a deterministic fake clock for idle timers.
package fake

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultBoxVersion             = "0.0.0-fake"
	defaultBrowserThrottle        = 10 * time.Minute
	defaultLeaseTTL               = 5 * time.Minute
	defaultDiskTotalBytes         = 20 * 1024 * 1024 * 1024
	defaultMemTotalBytes          = 8 * 1024 * 1024 * 1024
	defaultMemUsedBytes           = 512 * 1024 * 1024
	maxSymlinkHops                = 32
	defaultScreenWidth            = 1280
	defaultScreenHeight           = 800
	defaultFileMode        uint32 = 0o644
	defaultDirMode         uint32 = 0o755
)

// Timer is a cancellable timer scheduled on a fake Clock.
type Timer struct {
	clock   *Clock
	id      uint64
	stopped *atomic.Bool
}

// Stop prevents the Timer from firing if it has not already fired.
// It returns true if the timer was active and removed.
func (t *Timer) Stop() bool {
	if t == nil || t.clock == nil || t.stopped == nil {
		return false
	}
	if !t.stopped.CompareAndSwap(false, true) {
		return false
	}
	return t.clock.removeTimer(t.id)
}

type clockTimer struct {
	id       uint64
	deadline time.Time
	ch       chan time.Time
	fn       func()
	stopped  *atomic.Bool
}

// Clock is a thread-safe deterministic clock for testing idle sleep timers,
// lease expiration, and restart throttling without wall-clock sleeps.
// Its Now and After methods structurally satisfy ports.Clock.
type Clock struct {
	mu     sync.Mutex
	now    time.Time
	nextID uint64
	timers []*clockTimer
}

// NewClock returns a Clock initialized to start (or 2026-01-01T00:00:00Z if start is zero).
func NewClock(start time.Time) *Clock {
	if start.IsZero() {
		start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return &Clock{now: start.UTC()}
}

// Now returns the clock's current simulated timestamp.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After returns a channel that receives the simulated timestamp once d elapses on c.
// If d <= 0, the returned channel is already populated.
func (c *Clock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if d <= 0 {
		ch <- c.now
		return ch
	}
	c.nextID++
	c.timers = append(c.timers, &clockTimer{
		id:       c.nextID,
		deadline: c.now.Add(d),
		ch:       ch,
	})
	return ch
}

// AfterFunc schedules fn to run synchronously when c advances to or past now+d.
// If d <= 0, fn is invoked immediately on the caller's goroutine.
func (c *Clock) AfterFunc(d time.Duration, fn func()) *Timer {
	if d <= 0 {
		if fn != nil {
			fn()
		}
		return &Timer{}
	}
	stopped := &atomic.Bool{}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.timers = append(c.timers, &clockTimer{
		id:       id,
		deadline: c.now.Add(d),
		fn:       fn,
		stopped:  stopped,
	})
	c.mu.Unlock()
	return &Timer{clock: c, id: id, stopped: stopped}
}

// Advance moves the clock forward by d and fires all timers whose deadline is <= the new time.
func (c *Clock) Advance(d time.Duration) time.Time {
	if d < 0 {
		return c.Now()
	}
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	c.Set(target)
	return target
}

// Set sets the clock to t and fires all timers whose deadline is <= t in chronological order,
// advancing Now to each timer's deadline before invoking its callback so cancelled timers never fire.
func (c *Clock) Set(t time.Time) {
	t = t.UTC()
	for {
		c.mu.Lock()
		bestIdx := -1
		for i, tm := range c.timers {
			if tm.deadline.After(t) {
				continue
			}
			if bestIdx == -1 ||
				tm.deadline.Before(c.timers[bestIdx].deadline) ||
				(tm.deadline.Equal(c.timers[bestIdx].deadline) && tm.id < c.timers[bestIdx].id) {
				bestIdx = i
			}
		}
		if bestIdx == -1 {
			if t.After(c.now) {
				c.now = t
			}
			c.mu.Unlock()
			return
		}
		tm := c.timers[bestIdx]
		c.timers = append(c.timers[:bestIdx], c.timers[bestIdx+1:]...)
		if tm.deadline.After(c.now) {
			c.now = tm.deadline
		}
		fireAt := c.now
		c.mu.Unlock()

		if tm.stopped != nil && tm.stopped.Load() {
			continue
		}
		if tm.ch != nil {
			select {
			case tm.ch <- fireAt:
			default:
			}
		}
		if tm.fn != nil {
			tm.fn()
		}
	}
}

// PendingTimers returns the number of scheduled timers that have not yet fired or been stopped.
func (c *Clock) PendingTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

func (c *Clock) removeTimer(id uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, tm := range c.timers {
		if tm.id == id {
			c.timers = append(c.timers[:i], c.timers[i+1:]...)
			return true
		}
	}
	return false
}

// ProviderOption configures a fake Provider.
type ProviderOption func(*Provider)

// WithClock configures the deterministic Clock used by a Provider and its Box instances.
func WithClock(clock *Clock) ProviderOption {
	return func(p *Provider) {
		if clock != nil {
			p.clock = clock
		}
	}
}

// WithCapabilities overrides the Provider's reported Capabilities.
func WithCapabilities(caps ports.Capabilities) ProviderOption {
	return func(p *Provider) {
		p.caps = caps
	}
}

// WithIdleTimeout configures automatic idle sleep after d with no activity and no open screen viewers.
func WithIdleTimeout(d time.Duration) ProviderOption {
	return func(p *Provider) {
		p.idleTimeout = d
	}
}

// WithProviderVersion sets the version reported by fake Box.Health for machines created by this Provider.
func WithProviderVersion(version string) ProviderOption {
	return func(p *Provider) {
		if version != "" {
			p.version = version
		}
	}
}

type machine struct {
	ref          ports.Ref
	spec         ports.Spec
	state        ports.State
	createdAt    time.Time
	lastActiveAt time.Time
	alwaysOn     bool
	idleTimer    *Timer
	box          *Box
}

// Provider is an in-memory ports.Provider and ports.ProviderLister double with persistent
// per-machine virtual filesystems and fake-clock idle sleep timers.
type Provider struct {
	mu          sync.Mutex
	clock       *Clock
	caps        ports.Capabilities
	idleTimeout time.Duration
	version     string
	seq         uint64
	unavailable bool
	rateLimited bool
	machines    map[string]*machine
	destroyed   map[string]bool
}

var (
	_ ports.Provider       = (*Provider)(nil)
	_ ports.ProviderLister = (*Provider)(nil)
)

// NewProvider returns a ready-to-use in-memory computer Provider double.
func NewProvider(opts ...ProviderOption) *Provider {
	p := &Provider{
		clock: NewClock(time.Time{}),
		caps: ports.Capabilities{
			Pause:             false,
			PersistentDisk:    true,
			BillsWhileRunning: false,
			Desktop:           true,
		},
		version:   defaultBoxVersion,
		machines:  make(map[string]*machine),
		destroyed: make(map[string]bool),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

// Clock returns the deterministic Clock used by this Provider and its boxes.
func (p *Provider) Clock() *Clock {
	return p.clock
}

// SetAvailable toggles whether the Provider returns ports.ErrProviderUnavailable.
func (p *Provider) SetAvailable(available bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unavailable = !available
}

// SetRateLimited toggles whether Create returns ports.ErrProviderRateLimited.
func (p *Provider) SetRateLimited(limited bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rateLimited = limited
}

// ID returns "fake".
func (p *Provider) ID() string {
	return "fake"
}

// Describe returns static metadata and capabilities for the fake Provider.
func (p *Provider) Describe() ports.ProviderDescriptor {
	p.mu.Lock()
	caps := p.caps
	p.mu.Unlock()
	return ports.ProviderDescriptor{
		ID:    p.ID(),
		Label: "Fake Computer Provider",
		Sizes: []ports.ComputerSize{
			ports.ComputerSizeSmall,
			ports.ComputerSizeStandard,
			ports.ComputerSizeLarge,
		},
		Regions:      []string{"local", "us-east"},
		Capabilities: caps,
	}
}

// Create allocates a virtual machine with its own persistent Box filesystem and starts it.
func (p *Provider) Create(ctx context.Context, spec ports.Spec) (*ports.Ref, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unavailable {
		return nil, ports.ErrProviderUnavailable
	}
	if p.rateLimited {
		return nil, ports.ErrProviderRateLimited
	}
	p.seq++
	refID := fmt.Sprintf("fake-%d", p.seq)
	region := spec.Region
	if region == "" {
		region = "local"
	}
	ref := ports.Ref{
		Provider:    p.ID(),
		ProviderRef: refID,
		Region:      region,
	}
	now := p.clock.Now()
	specCopy := spec
	specCopy.Labels = cloneStringMap(spec.Labels)

	m := &machine{
		ref:          ref,
		spec:         specCopy,
		state:        ports.StateRunning,
		createdAt:    now,
		lastActiveAt: now,
		alwaysOn:     specCopy.Labels["always_on"] == "true",
	}
	m.box = NewBox(
		WithBoxClock(p.clock),
		WithBoxVersion(p.version),
		withActivityHook(func() { p.touch(refID) }),
		withRunningCheck(func() error { return p.ensureRunning(refID) }),
	)
	p.machines[refID] = m
	p.armIdleTimerLocked(m)
	refOut := ref
	return &refOut, nil
}

// Start resumes a stopped or paused machine without clearing its virtual filesystem.
func (p *Provider) Start(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unavailable {
		return ports.ErrProviderUnavailable
	}
	m, ok := p.machines[ref.ProviderRef]
	if !ok {
		return ports.ErrComputerNotFound
	}
	m.state = ports.StateRunning
	m.lastActiveAt = p.clock.Now()
	p.armIdleTimerLocked(m)
	return nil
}

// Stop halts (or pauses if Capabilities.Pause is true) a machine while keeping its disk intact.
func (p *Provider) Stop(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unavailable {
		return ports.ErrProviderUnavailable
	}
	m, ok := p.machines[ref.ProviderRef]
	if !ok {
		return ports.ErrComputerNotFound
	}
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	if p.caps.Pause {
		m.state = ports.StatePaused
	} else {
		m.state = ports.StateStopped
		m.box.stopVolatile()
	}
	return nil
}

// Destroy permanently deletes a machine and its virtual filesystem so State reports StateGone.
func (p *Provider) Destroy(ctx context.Context, ref ports.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unavailable {
		return ports.ErrProviderUnavailable
	}
	m, ok := p.machines[ref.ProviderRef]
	if !ok {
		if p.destroyed[ref.ProviderRef] {
			return nil
		}
		return ports.ErrComputerNotFound
	}
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	m.box.reset()
	delete(p.machines, ref.ProviderRef)
	p.destroyed[ref.ProviderRef] = true
	return nil
}

// State reports the machine's current lifecycle state without starting or mutating it.
func (p *Provider) State(ctx context.Context, ref ports.Ref) (ports.State, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unavailable {
		return "", ports.ErrProviderUnavailable
	}
	if m, ok := p.machines[ref.ProviderRef]; ok {
		return m.state, nil
	}
	if p.destroyed[ref.ProviderRef] {
		return ports.StateGone, nil
	}
	return ports.StateGone, ports.ErrComputerNotFound
}

// Endpoint returns the fake hugo-boxd WebSocket endpoint for a running machine.
func (p *Provider) Endpoint(ctx context.Context, ref ports.Ref) (ports.Endpoint, error) {
	if err := ctx.Err(); err != nil {
		return ports.Endpoint{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unavailable {
		return ports.Endpoint{}, ports.ErrProviderUnavailable
	}
	m, ok := p.machines[ref.ProviderRef]
	if !ok {
		return ports.Endpoint{}, ports.ErrComputerNotFound
	}
	if m.state != ports.StateRunning {
		return ports.Endpoint{}, ports.ErrComputerNotRunning
	}
	return ports.Endpoint{
		URL: "ws://fake.local/box/" + ref.ProviderRef,
		Headers: map[string]string{
			"X-Hugo-Fake-Ref": ref.ProviderRef,
		},
	}, nil
}

// List returns all active (non-destroyed) machines matching every key/value pair in labels.
func (p *Provider) List(ctx context.Context, labels map[string]string) ([]ports.MachineInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unavailable {
		return nil, ports.ErrProviderUnavailable
	}
	var out []ports.MachineInfo
	for _, m := range p.machines {
		if !labelsMatch(m.spec.Labels, labels) {
			continue
		}
		out = append(out, ports.MachineInfo{
			Ref:       m.ref,
			State:     m.state,
			Labels:    cloneStringMap(m.spec.Labels),
			CreatedAt: m.createdAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Ref.ProviderRef < out[j].Ref.ProviderRef
	})
	return out, nil
}

// Box returns the fake Box backing a provisioned machine so tests can configure scripts,
// symlinks, or dial the machine directly.
func (p *Provider) Box(ref ports.Ref) (*Box, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.machines[ref.ProviderRef]
	if !ok {
		return nil, ports.ErrComputerNotFound
	}
	return m.box, nil
}

// Dial connects to the fake Box for a running machine, matching conformance.DialFunc.
func (p *Provider) Dial(ctx context.Context, ref ports.Ref, _ ports.Endpoint) (ports.Box, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.machines[ref.ProviderRef]
	if !ok {
		return nil, ports.ErrComputerNotFound
	}
	if m.state != ports.StateRunning {
		return nil, ports.ErrComputerNotRunning
	}
	return m.box, nil
}

func (p *Provider) ensureRunning(refID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.machines[refID]
	if !ok {
		return ports.ErrComputerNotFound
	}
	if m.state != ports.StateRunning {
		return ports.ErrComputerNotRunning
	}
	return nil
}

func (p *Provider) touch(refID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.machines[refID]
	if !ok || m.state != ports.StateRunning {
		return
	}
	m.lastActiveAt = p.clock.Now()
	p.armIdleTimerLocked(m)
}

func (p *Provider) armIdleTimerLocked(m *machine) {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	if p.idleTimeout <= 0 || m.alwaysOn || m.state != ports.StateRunning {
		return
	}
	refID := m.ref.ProviderRef
	timeout := p.idleTimeout
	m.idleTimer = p.clock.AfterFunc(timeout, func() {
		p.handleIdleTimeout(refID)
	})
}

func (p *Provider) handleIdleTimeout(refID string) {
	p.mu.Lock()
	m, ok := p.machines[refID]
	if !ok || m.state != ports.StateRunning || m.alwaysOn {
		p.mu.Unlock()
		return
	}
	box := m.box
	caps := p.caps
	timeout := p.idleTimeout
	p.mu.Unlock()

	if box.ActiveScreenSessions() > 0 {
		p.mu.Lock()
		if cur, exists := p.machines[refID]; exists && cur.state == ports.StateRunning {
			cur.lastActiveAt = p.clock.Now()
			p.armIdleTimerLocked(cur)
		}
		p.mu.Unlock()
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok = p.machines[refID]
	if !ok || m.state != ports.StateRunning || m.alwaysOn {
		return
	}
	if p.clock.Now().Sub(m.lastActiveAt) < timeout {
		p.armIdleTimerLocked(m)
		return
	}
	m.idleTimer = nil
	if caps.Pause {
		m.state = ports.StatePaused
	} else {
		m.state = ports.StateStopped
		m.box.stopVolatile()
	}
}

// ExecMatcher reports whether a scripted Exec rule matches an incoming ports.ExecRequest.
type ExecMatcher func(req ports.ExecRequest) bool

// MatchCommand matches requests whose argv[0] equals cmd.
func MatchCommand(cmd string) ExecMatcher {
	return func(req ports.ExecRequest) bool {
		return len(req.Argv) > 0 && req.Argv[0] == cmd
	}
}

// MatchArgv matches requests whose argv slice equals argv element-for-element.
func MatchArgv(argv ...string) ExecMatcher {
	expected := append([]string(nil), argv...)
	return func(req ports.ExecRequest) bool {
		if len(req.Argv) != len(expected) {
			return false
		}
		for i := range expected {
			if req.Argv[i] != expected[i] {
				return false
			}
		}
		return true
	}
}

// ScriptedExec defines a scripted response for Box.Exec.
type ScriptedExec struct {
	// Chunks are emitted in order to the Exec output channel.
	Chunks []ports.ExecChunk
	// ExitCode is returned in ExecResult.ExitCode.
	ExitCode int
	// TimedOut forces ExecResult.TimedOut when true.
	TimedOut bool
	// Delay waits on the fake Clock before emitting chunks; may trigger TimeoutMs.
	Delay time.Duration
	// Err returns a transport/daemon error instead of an ExecResult.
	Err error
	// Once consumes the script after its first match when true.
	Once bool
}

type execScriptEntry struct {
	match  ExecMatcher
	script ScriptedExec
}

// BoxOption configures a fake Box.
type BoxOption func(*Box)

// WithBoxClock configures the deterministic Clock used by a Box.
func WithBoxClock(clock *Clock) BoxOption {
	return func(b *Box) {
		if clock != nil {
			b.clock = clock
		}
	}
}

// WithBoxVersion configures the version returned by Box.Health.
func WithBoxVersion(version string) BoxOption {
	return func(b *Box) {
		if version != "" {
			b.version = version
		}
	}
}

// WithBoxPublicKey configures the base64 public key reported by Box.Health.
func WithBoxPublicKey(key string) BoxOption {
	return func(b *Box) {
		b.publicKey = key
	}
}

// WithoutBuiltinExec disables default built-in commands (echo, pwd, whoami, cat, true, false).
func WithoutBuiltinExec() BoxOption {
	return func(b *Box) {
		b.disableBuiltins = true
	}
}

func withActivityHook(fn func()) BoxOption {
	return func(b *Box) {
		b.onActivity = fn
	}
}

func withRunningCheck(fn func() error) BoxOption {
	return func(b *Box) {
		b.checkRunning = fn
	}
}

type vfsFile struct {
	data    []byte
	mode    uint32
	modTime time.Time
}

type vfsSymlink struct {
	target  string
	modTime time.Time
}

type fileWatcher struct {
	id        uint64
	root      string
	recursive bool
	ch        chan ports.FileWatchEvent
}

type browserRecord struct {
	info        ports.BrowserSessionInfo
	lastRestart time.Time
}

type screenSessionRecord struct {
	session ports.ScreenSession
	revoked bool
	frameCh chan ports.ScreenFrame
	done    chan struct{}
}

// Box is an in-memory ports.Box double with a BoxHomeDir-confined virtual filesystem,
// scripted Exec support, per-bot Chromium sessions, screen/lease/input enforcement, and health reporting.
type Box struct {
	mu              sync.Mutex
	clock           *Clock
	startedAt       time.Time
	version         string
	commit          string
	publicKey       string
	disableBuiltins bool
	onActivity      func()
	checkRunning    func() error

	files       map[string]*vfsFile
	dirs        map[string]time.Time
	symlinks    map[string]vfsSymlink
	watchers    map[uint64]*fileWatcher
	nextWatchID uint64

	execScripts []*execScriptEntry
	execHistory []ports.ExecRequest

	browsers map[string]*browserRecord
	nextPID  int

	screenSessions map[string]*screenSessionRecord
	leases         map[string]ports.ScreenLease
	nextFence      uint64
	nextSessionID  uint64
	inputHistory   []ports.InputRequest
}

var _ ports.Box = (*Box)(nil)

// NewBox constructs a standalone fake Box rooted at ports.BoxHomeDir.
func NewBox(opts ...BoxOption) *Box {
	b := &Box{
		clock:          NewClock(time.Time{}),
		version:        defaultBoxVersion,
		commit:         "fake000",
		publicKey:      "ZmFrZS1lZDI1NTE5LXB1YmxpYy1rZXk=",
		files:          make(map[string]*vfsFile),
		dirs:           make(map[string]time.Time),
		symlinks:       make(map[string]vfsSymlink),
		watchers:       make(map[uint64]*fileWatcher),
		browsers:       make(map[string]*browserRecord),
		nextPID:        1000,
		screenSessions: make(map[string]*screenSessionRecord),
		leases:         make(map[string]ports.ScreenLease),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	b.startedAt = b.clock.Now()
	b.dirs[ports.BoxHomeDir] = b.startedAt
	return b
}

// stopVolatile clears volatile runtime state (screen sessions, leases, browsers) on a non-pause
// stop or idle halt while keeping persistent VFS contents under BoxHomeDir intact.
func (b *Box) stopVolatile() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.screenSessions {
		if !s.revoked {
			s.revoked = true
			close(s.done)
		}
	}
	b.browsers = make(map[string]*browserRecord)
	b.screenSessions = make(map[string]*screenSessionRecord)
	b.leases = make(map[string]ports.ScreenLease)
}

func (b *Box) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.screenSessions {
		if !s.revoked {
			s.revoked = true
			close(s.done)
		}
	}
	b.files = make(map[string]*vfsFile)
	b.dirs = map[string]time.Time{ports.BoxHomeDir: b.clock.Now()}
	b.symlinks = make(map[string]vfsSymlink)
	b.browsers = make(map[string]*browserRecord)
	b.screenSessions = make(map[string]*screenSessionRecord)
	b.leases = make(map[string]ports.ScreenLease)
}

func (b *Box) ensureRunning() error {
	if b.checkRunning != nil {
		return b.checkRunning()
	}
	return nil
}

func (b *Box) recordActivity() {
	if b.onActivity != nil {
		b.onActivity()
	}
}

// ScriptExec registers a scripted Exec handler evaluated in registration order.
func (b *Box) ScriptExec(match ExecMatcher, script ScriptedExec) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.execScripts = append(b.execScripts, &execScriptEntry{
		match:  match,
		script: script,
	})
}

// ExecHistory returns a copy of every ExecRequest received by this Box.
func (b *Box) ExecHistory() []ports.ExecRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ports.ExecRequest, len(b.execHistory))
	for i, r := range b.execHistory {
		out[i] = cloneExecRequest(r)
	}
	return out
}

// InputHistory returns a copy of every accepted InputRequest received by this Box.
func (b *Box) InputHistory() []ports.InputRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ports.InputRequest, len(b.inputHistory))
	copy(out, b.inputHistory)
	return out
}

// AddSymlink inserts a virtual symlink at linkPath (inside BoxHomeDir) pointing to target.
// Targets outside BoxHomeDir are allowed to be configured here so tests can exercise ErrPathEscape.
func (b *Box) AddSymlink(linkPath, target string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	cleaned, err := b.resolvePathFollowLocked(linkPath, false, false)
	if err != nil {
		return err
	}
	b.ensureParentDirsLocked(cleaned)
	b.symlinks[cleaned] = vfsSymlink{
		target:  target,
		modTime: b.clock.Now(),
	}
	return nil
}

// ActiveScreenSessions returns the count of open, non-revoked screen sessions.
func (b *Box) ActiveScreenSessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	count := 0
	for _, s := range b.screenSessions {
		if !s.revoked {
			count++
		}
	}
	return count
}

// EmitFrame pushes a synthetic ScreenFrame to an open screen session.
func (b *Box) EmitFrame(frame ports.ScreenFrame) error {
	b.mu.Lock()
	rec, ok := b.screenSessions[frame.SessionID]
	if !ok || rec.revoked {
		b.mu.Unlock()
		return ports.ErrBoxForbidden
	}
	ch := rec.frameCh
	if frame.At.IsZero() {
		frame.At = b.clock.Now()
	}
	b.mu.Unlock()
	select {
	case ch <- frame:
		return nil
	default:
		return nil
	}
}

// Exec executes a scripted or built-in command inside the fake Box.
// When out is non-nil, Exec streams chunks in order and closes out before returning.
func (b *Box) Exec(ctx context.Context, req ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := b.ensureRunning(); err != nil {
		return nil, err
	}
	if len(req.Argv) == 0 || req.Argv[0] == "" {
		return nil, errors.New("fake: exec argv[0] is required")
	}

	b.mu.Lock()
	cwd := ports.BoxHomeDir
	if req.Cwd != "" {
		resolved, err := b.resolvePathLocked(req.Cwd, true)
		if err != nil {
			b.mu.Unlock()
			return nil, err
		}
		cwd = resolved
	}
	b.execHistory = append(b.execHistory, cloneExecRequest(req))

	var matched *ScriptedExec
	for i, entry := range b.execScripts {
		if entry.match != nil && entry.match(req) {
			cp := entry.script
			matched = &cp
			if entry.script.Once {
				b.execScripts = append(b.execScripts[:i], b.execScripts[i+1:]...)
			}
			break
		}
	}
	disableBuiltins := b.disableBuiltins
	b.mu.Unlock()

	b.recordActivity()

	if matched != nil {
		if matched.Err != nil {
			return nil, matched.Err
		}
		if matched.Delay > 0 {
			waitDur := matched.Delay
			willTimeout := false
			if req.TimeoutMs > 0 {
				timeout := time.Duration(req.TimeoutMs) * time.Millisecond
				if timeout <= matched.Delay {
					waitDur = timeout
					willTimeout = true
				}
			}
			doneCh := make(chan struct{})
			tm := b.clock.AfterFunc(waitDur, func() {
				close(doneCh)
			})
			defer tm.Stop()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-doneCh:
				if willTimeout {
					return &ports.ExecResult{ExitCode: -1, TimedOut: true}, nil
				}
			}
		}
		truncated, err := emitExecChunks(ctx, matched.Chunks, out)
		if err != nil {
			return nil, err
		}
		return &ports.ExecResult{
			ExitCode:  matched.ExitCode,
			TimedOut:  matched.TimedOut,
			Truncated: truncated,
		}, nil
	}

	if disableBuiltins {
		return &ports.ExecResult{ExitCode: 127}, nil
	}

	chunks, exitCode, err := b.runBuiltinExec(req, cwd)
	if err != nil {
		return nil, err
	}
	truncated, err := emitExecChunks(ctx, chunks, out)
	if err != nil {
		return nil, err
	}
	return &ports.ExecResult{ExitCode: exitCode, Truncated: truncated}, nil
}

func (b *Box) runBuiltinExec(req ports.ExecRequest, cwd string) ([]ports.ExecChunk, int, error) {
	cmd := req.Argv[0]
	args := req.Argv[1:]
	switch cmd {
	case "echo":
		return []ports.ExecChunk{{
			Stream: ports.ExecStreamStdout,
			Data:   []byte(strings.Join(args, " ") + "\n"),
		}}, 0, nil
	case "pwd":
		return []ports.ExecChunk{{
			Stream: ports.ExecStreamStdout,
			Data:   []byte(cwd + "\n"),
		}}, 0, nil
	case "whoami":
		return []ports.ExecChunk{{
			Stream: ports.ExecStreamStdout,
			Data:   []byte("hugo\n"),
		}}, 0, nil
	case "true":
		return nil, 0, nil
	case "false":
		return nil, 1, nil
	case "cat":
		if len(args) == 0 {
			return []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: append([]byte(nil), req.Stdin...)}}, 0, nil
		}
		var chunks []ports.ExecChunk
		for _, p := range args {
			target := p
			if !strings.HasPrefix(target, "/") {
				target = cwd + "/" + target
			}
			b.mu.Lock()
			resolved, err := b.resolvePathLocked(target, false)
			if err != nil {
				b.mu.Unlock()
				return nil, 1, err
			}
			f, ok := b.files[resolved]
			var data []byte
			if ok {
				data = append([]byte(nil), f.data...)
			}
			b.mu.Unlock()
			if !ok {
				chunks = append(chunks, ports.ExecChunk{
					Stream: ports.ExecStreamStderr,
					Data:   []byte(fmt.Sprintf("cat: %s: No such file or directory\n", p)),
				})
				return chunks, 1, nil
			}
			chunks = append(chunks, ports.ExecChunk{
				Stream: ports.ExecStreamStdout,
				Data:   data,
			})
		}
		return chunks, 0, nil
	default:
		return []ports.ExecChunk{{
			Stream: ports.ExecStreamStderr,
			Data:   []byte(fmt.Sprintf("fake: command not found: %s\n", cmd)),
		}}, 127, nil
	}
}

func emitExecChunks(ctx context.Context, chunks []ports.ExecChunk, out chan<- ports.ExecChunk) (bool, error) {
	total := 0
	truncated := false
	for _, ch := range chunks {
		data := append([]byte(nil), ch.Data...)
		if total+len(data) > ports.ExecMaxOutputBytes {
			remaining := ports.ExecMaxOutputBytes - total
			if remaining > 0 {
				data = data[:remaining]
			} else {
				data = nil
			}
			truncated = true
		}
		total += len(data)
		if out != nil && len(data) > 0 {
			stream := ch.Stream
			if stream == "" {
				stream = ports.ExecStreamStdout
			}
			select {
			case <-ctx.Done():
				return truncated, ctx.Err()
			case out <- ports.ExecChunk{Stream: stream, Data: data}:
			}
		}
		if truncated {
			break
		}
	}
	return truncated, nil
}

// Files returns the home-confined virtual filesystem client.
func (b *Box) Files() ports.BoxFiles {
	return &boxFiles{box: b}
}

// Browser returns the per-bot Chromium/CDP fake service.
func (b *Box) Browser() ports.BoxBrowser {
	return &boxBrowser{box: b}
}

// Screen returns the screen streaming and fenced control-lease fake service.
func (b *Box) Screen() ports.BoxScreen {
	return &boxScreen{box: b}
}

// Input validates session capability and lease fencing before recording pointer/keyboard input.
func (b *Box) Input(ctx context.Context, req ports.InputRequest) (*ports.InputResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := b.ensureRunning(); err != nil {
		return nil, err
	}
	b.mu.Lock()

	if req.SessionID != "" {
		rec, ok := b.screenSessions[req.SessionID]
		if !ok || rec.revoked || rec.session.Capability != ports.ScreenCapabilityControl || rec.session.BotID != req.BotID {
			b.mu.Unlock()
			return nil, ports.ErrBoxForbidden
		}
	}

	lease, ok := b.leases[req.BotID]
	now := b.clock.Now()
	if !ok || lease.Fence == 0 || req.Fence != lease.Fence || !lease.ExpiresAt.After(now) {
		b.mu.Unlock()
		return nil, ports.ErrBoxLeaseLost
	}

	b.inputHistory = append(b.inputHistory, req)
	b.mu.Unlock()

	b.recordActivity()
	return &ports.InputResult{
		Accepted: true,
		Fence:    req.Fence,
	}, nil
}

// Health returns version, uptime, resource statistics, and per-bot Chrome liveness.
func (b *Box) Health(ctx context.Context) (*ports.BoxHealth, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := b.ensureRunning(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock.Now()
	uptime := int64(now.Sub(b.startedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}
	var usedDisk uint64
	for _, f := range b.files {
		usedDisk += uint64(len(f.data))
	}
	freeDisk := uint64(defaultDiskTotalBytes)
	if usedDisk < freeDisk {
		freeDisk -= usedDisk
	} else {
		freeDisk = 0
	}
	chromeByBot := make(map[string]bool, len(b.browsers))
	chromeAlive := false
	for botID, rec := range b.browsers {
		chromeByBot[botID] = rec.info.Alive
		if rec.info.Alive {
			chromeAlive = true
		}
	}
	return &ports.BoxHealth{
		Version:        b.version,
		Commit:         b.commit,
		PublicKey:      b.publicKey,
		UptimeSeconds:  uptime,
		DiskTotalBytes: defaultDiskTotalBytes,
		DiskFreeBytes:  freeDisk,
		MemTotalBytes:  defaultMemTotalBytes,
		MemUsedBytes:   defaultMemUsedBytes,
		ChromeAlive:    chromeAlive,
		ChromeByBot:    chromeByBot,
		CheckedAt:      now,
	}, nil
}

type boxFiles struct {
	box *Box
}

func (f *boxFiles) Read(ctx context.Context, req ports.FileReadRequest) (*ports.FileReadResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.box.ensureRunning(); err != nil {
		return nil, err
	}
	f.box.mu.Lock()
	resolved, err := f.box.resolvePathLocked(req.Path, false)
	if err != nil {
		f.box.mu.Unlock()
		return nil, err
	}
	vf, ok := f.box.files[resolved]
	if !ok {
		f.box.mu.Unlock()
		return nil, ports.ErrBoxFileNotFound
	}
	total := int64(len(vf.data))
	start := req.Offset
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	end := total
	if req.Limit > 0 && start+req.Limit < end {
		end = start + req.Limit
	}
	if end-start > ports.BoxMaxFileBytes {
		f.box.mu.Unlock()
		return nil, ports.ErrBoxFileTooLarge
	}
	data := append([]byte(nil), vf.data[start:end]...)
	eof := end >= total
	f.box.mu.Unlock()

	f.box.recordActivity()
	return &ports.FileReadResult{
		Path: resolved,
		Data: data,
		Size: total,
		EOF:  eof,
	}, nil
}

func (f *boxFiles) Write(ctx context.Context, req ports.FileWriteRequest) (*ports.FileWriteResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.box.ensureRunning(); err != nil {
		return nil, err
	}
	if int64(len(req.Data)) > ports.BoxMaxFileBytes {
		return nil, ports.ErrBoxFileTooLarge
	}
	f.box.mu.Lock()
	resolved, err := f.box.resolvePathLocked(req.Path, false)
	if err != nil {
		f.box.mu.Unlock()
		return nil, err
	}
	if resolved == ports.BoxHomeDir {
		f.box.mu.Unlock()
		return nil, ports.ErrPathEscape
	}
	if _, isDir := f.box.dirs[resolved]; isDir {
		f.box.mu.Unlock()
		return nil, ports.ErrBoxIsDir
	}
	if f.box.hasFileAncestorLocked(resolved) {
		f.box.mu.Unlock()
		return nil, ports.ErrBoxNotDir
	}
	parent := path.Dir(resolved)
	if req.CreateParents {
		f.box.ensureParentDirsLocked(resolved)
	} else if _, ok := f.box.dirs[parent]; !ok {
		f.box.mu.Unlock()
		return nil, ports.ErrBoxFileNotFound
	}
	_, existed := f.box.files[resolved]
	now := f.box.clock.Now()
	mode := req.Mode
	if mode == 0 {
		mode = defaultFileMode
	}
	f.box.files[resolved] = &vfsFile{
		data:    append([]byte(nil), req.Data...),
		mode:    mode,
		modTime: now,
	}
	op := "create"
	if existed {
		op = "write"
	}
	f.box.notifyWatchersLocked(ports.FileWatchEvent{
		Op:   op,
		Path: resolved,
		At:   now,
	})
	f.box.mu.Unlock()

	f.box.recordActivity()
	return &ports.FileWriteResult{
		Path:         resolved,
		BytesWritten: int64(len(req.Data)),
		ModTime:      now,
	}, nil
}

func (f *boxFiles) List(ctx context.Context, req ports.FileListRequest) (*ports.FileListResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.box.ensureRunning(); err != nil {
		return nil, err
	}
	f.box.mu.Lock()
	target := req.Path
	if target == "" {
		target = ports.BoxHomeDir
	}
	resolved, err := f.box.resolvePathLocked(target, true)
	if err != nil {
		f.box.mu.Unlock()
		return nil, err
	}
	if _, ok := f.box.dirs[resolved]; !ok {
		f.box.mu.Unlock()
		return nil, ports.ErrBoxFileNotFound
	}
	prefix := resolved + "/"
	var entries []ports.FileEntry
	for dirPath, modTime := range f.box.dirs {
		if dirPath == resolved || !strings.HasPrefix(dirPath, prefix) {
			continue
		}
		rel := strings.TrimPrefix(dirPath, prefix)
		if !req.Recursive && strings.Contains(rel, "/") {
			continue
		}
		entries = append(entries, ports.FileEntry{
			Name:    path.Base(dirPath),
			Path:    dirPath,
			IsDir:   true,
			Mode:    defaultDirMode,
			ModTime: modTime,
		})
	}
	for filePath, vf := range f.box.files {
		if !strings.HasPrefix(filePath, prefix) {
			continue
		}
		rel := strings.TrimPrefix(filePath, prefix)
		if !req.Recursive && strings.Contains(rel, "/") {
			continue
		}
		entries = append(entries, ports.FileEntry{
			Name:    path.Base(filePath),
			Path:    filePath,
			IsDir:   false,
			Size:    int64(len(vf.data)),
			Mode:    vf.mode,
			ModTime: vf.modTime,
		})
	}
	for linkPath, sym := range f.box.symlinks {
		if !strings.HasPrefix(linkPath, prefix) {
			continue
		}
		rel := strings.TrimPrefix(linkPath, prefix)
		if !req.Recursive && strings.Contains(rel, "/") {
			continue
		}
		entries = append(entries, ports.FileEntry{
			Name:    path.Base(linkPath),
			Path:    linkPath,
			IsDir:   false,
			Size:    int64(len(sym.target)),
			Mode:    0o777,
			ModTime: sym.modTime,
		})
	}
	f.box.mu.Unlock()

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	f.box.recordActivity()
	return &ports.FileListResult{
		Path:    resolved,
		Entries: entries,
	}, nil
}

func (f *boxFiles) Stat(ctx context.Context, req ports.FileStatRequest) (*ports.FileStatResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.box.ensureRunning(); err != nil {
		return nil, err
	}
	f.box.mu.Lock()
	resolved, err := f.box.resolvePathLocked(req.Path, true)
	if err != nil {
		f.box.mu.Unlock()
		return nil, err
	}
	if vf, ok := f.box.files[resolved]; ok {
		entry := ports.FileEntry{
			Name:    path.Base(resolved),
			Path:    resolved,
			IsDir:   false,
			Size:    int64(len(vf.data)),
			Mode:    vf.mode,
			ModTime: vf.modTime,
		}
		f.box.mu.Unlock()
		f.box.recordActivity()
		return &ports.FileStatResult{Entry: entry}, nil
	}
	if modTime, ok := f.box.dirs[resolved]; ok {
		entry := ports.FileEntry{
			Name:    path.Base(resolved),
			Path:    resolved,
			IsDir:   true,
			Mode:    defaultDirMode,
			ModTime: modTime,
		}
		f.box.mu.Unlock()
		f.box.recordActivity()
		return &ports.FileStatResult{Entry: entry}, nil
	}
	f.box.mu.Unlock()
	return nil, ports.ErrBoxFileNotFound
}

func (f *boxFiles) Delete(ctx context.Context, req ports.FileDeleteRequest) (*ports.FileDeleteResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.box.ensureRunning(); err != nil {
		return nil, err
	}
	f.box.mu.Lock()
	resolved, err := f.box.resolvePathFollowLocked(req.Path, false, false)
	if err != nil {
		f.box.mu.Unlock()
		return nil, err
	}
	if resolved == ports.BoxHomeDir {
		f.box.mu.Unlock()
		return nil, ports.ErrPathEscape
	}
	now := f.box.clock.Now()
	deleted := false
	if _, ok := f.box.symlinks[resolved]; ok {
		delete(f.box.symlinks, resolved)
		deleted = true
	} else if _, ok := f.box.files[resolved]; ok {
		delete(f.box.files, resolved)
		deleted = true
	} else if _, ok := f.box.dirs[resolved]; ok {
		prefix := resolved + "/"
		if !req.Recursive {
			if f.box.dirHasChildrenLocked(prefix) {
				f.box.mu.Unlock()
				return nil, ports.ErrBoxDirNotEmpty
			}
		} else {
			for p := range f.box.files {
				if strings.HasPrefix(p, prefix) {
					delete(f.box.files, p)
				}
			}
			for d := range f.box.dirs {
				if strings.HasPrefix(d, prefix) {
					delete(f.box.dirs, d)
				}
			}
			for l := range f.box.symlinks {
				if strings.HasPrefix(l, prefix) {
					delete(f.box.symlinks, l)
				}
			}
		}
		delete(f.box.dirs, resolved)
		deleted = true
	}
	if deleted {
		f.box.notifyWatchersLocked(ports.FileWatchEvent{
			Op:   "remove",
			Path: resolved,
			At:   now,
		})
	}
	f.box.mu.Unlock()

	f.box.recordActivity()
	return &ports.FileDeleteResult{
		Path:    resolved,
		Deleted: deleted,
	}, nil
}

func (b *Box) dirHasChildrenLocked(prefix string) bool {
	for p := range b.files {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	for d := range b.dirs {
		if strings.HasPrefix(d, prefix) {
			return true
		}
	}
	for l := range b.symlinks {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

func (f *boxFiles) Watch(ctx context.Context, req ports.FileWatchRequest, out chan<- ports.FileWatchEvent) error {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := f.box.ensureRunning(); err != nil {
		return err
	}
	f.box.mu.Lock()
	target := req.Path
	if target == "" {
		target = ports.BoxHomeDir
	}
	resolved, err := f.box.resolvePathLocked(target, true)
	if err != nil {
		f.box.mu.Unlock()
		return err
	}
	f.box.nextWatchID++
	id := f.box.nextWatchID
	ch := make(chan ports.FileWatchEvent, 32)
	f.box.watchers[id] = &fileWatcher{
		id:        id,
		root:      resolved,
		recursive: req.Recursive,
		ch:        ch,
	}
	f.box.mu.Unlock()

	defer func() {
		f.box.mu.Lock()
		delete(f.box.watchers, id)
		f.box.mu.Unlock()
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-ch:
			if out != nil {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case out <- ev:
				}
			}
		}
	}
}

func (b *Box) notifyWatchersLocked(ev ports.FileWatchEvent) {
	for _, w := range b.watchers {
		if !watchMatches(w.root, w.recursive, ev.Path) {
			continue
		}
		select {
		case w.ch <- ev:
		default:
		}
	}
}

func watchMatches(root string, recursive bool, target string) bool {
	if target == root {
		return true
	}
	prefix := root + "/"
	if !strings.HasPrefix(target, prefix) {
		return false
	}
	if recursive {
		return true
	}
	rel := strings.TrimPrefix(target, prefix)
	return !strings.Contains(rel, "/")
}

func (b *Box) hasFileAncestorLocked(target string) bool {
	dir := path.Dir(target)
	for strings.HasPrefix(dir, ports.BoxHomeDir) && dir != ports.BoxHomeDir {
		if _, isFile := b.files[dir]; isFile {
			return true
		}
		dir = path.Dir(dir)
	}
	return false
}

func (b *Box) ensureParentDirsLocked(filePath string) {
	now := b.clock.Now()
	dir := path.Dir(filePath)
	for strings.HasPrefix(dir, ports.BoxHomeDir) {
		if _, ok := b.dirs[dir]; !ok {
			b.dirs[dir] = now
		}
		if dir == ports.BoxHomeDir {
			break
		}
		dir = path.Dir(dir)
	}
}

func (b *Box) resolvePathLocked(raw string, allowHomeRoot bool) (string, error) {
	return b.resolvePathFollowLocked(raw, allowHomeRoot, true)
}

// resolvePathFollowLocked walks path components step-by-step from BoxHomeDir (like an OS VFS),
// evaluating "." and ".." against the already-resolved prefix and expanding symlinks in place.
// Any intermediate or final attempt to walk outside BoxHomeDir returns ports.ErrPathEscape.
func (b *Box) resolvePathFollowLocked(raw string, allowHomeRoot bool, followFinalSymlink bool) (string, error) {
	if strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", ports.ErrPathEscape
	}
	if raw == "" {
		if allowHomeRoot {
			return ports.BoxHomeDir, nil
		}
		return "", ports.ErrPathEscape
	}

	var relRaw string
	if strings.HasPrefix(raw, "/") {
		switch {
		case raw == ports.BoxHomeDir:
			relRaw = ""
		case strings.HasPrefix(raw, ports.BoxHomeDir+"/"):
			relRaw = strings.TrimPrefix(raw, ports.BoxHomeDir+"/")
		default:
			return "", ports.ErrPathEscape
		}
	} else {
		relRaw = raw
	}

	queue := splitNonEmptySegments(relRaw)
	resolved := make([]string, 0, len(queue))
	hops := 0

	for len(queue) > 0 {
		seg := queue[0]
		queue = queue[1:]
		if seg == "." {
			continue
		}
		if seg == ".." {
			if len(resolved) == 0 {
				return "", ports.ErrPathEscape
			}
			resolved = resolved[:len(resolved)-1]
			continue
		}

		nextPath := joinUnderHome(resolved, seg)
		isFinal := len(queue) == 0
		if sym, isLink := b.symlinks[nextPath]; isLink && (followFinalSymlink || !isFinal) {
			target := sym.target
			hops++
			if hops > maxSymlinkHops {
				return "", ports.ErrPathEscape
			}
			if strings.ContainsRune(target, '\x00') || strings.ContainsRune(target, '\\') {
				return "", ports.ErrPathEscape
			}
			var targetSegs []string
			if strings.HasPrefix(target, "/") {
				switch {
				case target == ports.BoxHomeDir:
					resolved = resolved[:0]
				case strings.HasPrefix(target, ports.BoxHomeDir+"/"):
					resolved = resolved[:0]
					targetSegs = splitNonEmptySegments(strings.TrimPrefix(target, ports.BoxHomeDir+"/"))
				default:
					return "", ports.ErrPathEscape
				}
			} else {
				targetSegs = splitNonEmptySegments(target)
			}
			nextQueue := make([]string, 0, len(targetSegs)+len(queue))
			nextQueue = append(nextQueue, targetSegs...)
			nextQueue = append(nextQueue, queue...)
			queue = nextQueue
			continue
		}
		if !isFinal {
			if _, isFile := b.files[nextPath]; isFile {
				return "", ports.ErrBoxNotDir
			}
		}

		resolved = append(resolved, seg)
	}

	if len(resolved) == 0 {
		if !allowHomeRoot {
			return "", ports.ErrPathEscape
		}
		return ports.BoxHomeDir, nil
	}
	return ports.BoxHomeDir + "/" + strings.Join(resolved, "/"), nil
}

func splitNonEmptySegments(p string) []string {
	if p == "" {
		return nil
	}
	parts := strings.Split(p, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func joinUnderHome(prefix []string, seg string) string {
	if len(prefix) == 0 {
		return ports.BoxHomeDir + "/" + seg
	}
	return ports.BoxHomeDir + "/" + strings.Join(prefix, "/") + "/" + seg
}

type boxBrowser struct {
	box *Box
}

func (br *boxBrowser) Ensure(ctx context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := br.box.ensureRunning(); err != nil {
		return nil, err
	}
	if req.BotID == "" {
		return nil, errors.New("fake: browser bot_id is required")
	}
	br.box.mu.Lock()
	if rec, ok := br.box.browsers[req.BotID]; ok && rec.info.Alive {
		info := rec.info
		br.box.mu.Unlock()
		br.box.recordActivity()
		return &info, nil
	}
	profileDir := req.ProfileDir
	if profileDir == "" {
		profileDir = path.Join(ports.BoxHomeDir, ".chrome", "profiles", req.BotID)
	} else {
		resolved, err := br.box.resolvePathLocked(profileDir, false)
		if err != nil {
			br.box.mu.Unlock()
			return nil, err
		}
		profileDir = resolved
	}
	br.box.nextPID++
	now := br.box.clock.Now()
	info := ports.BrowserSessionInfo{
		BotID:       req.BotID,
		ProfileDir:  profileDir,
		CDPEndpoint: fmt.Sprintf("ws://fake.local/cdp/%s", req.BotID),
		PID:         br.box.nextPID,
		Alive:       true,
		StartedAt:   now,
	}
	br.box.browsers[req.BotID] = &browserRecord{info: info}
	br.box.mu.Unlock()
	br.box.recordActivity()
	return &info, nil
}

func (br *boxBrowser) Restart(ctx context.Context, req ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := br.box.ensureRunning(); err != nil {
		return nil, err
	}
	if req.BotID == "" {
		return nil, errors.New("fake: browser bot_id is required")
	}
	br.box.mu.Lock()
	now := br.box.clock.Now()
	rec, ok := br.box.browsers[req.BotID]
	if !ok {
		br.box.nextPID++
		info := ports.BrowserSessionInfo{
			BotID:        req.BotID,
			ProfileDir:   path.Join(ports.BoxHomeDir, ".chrome", "profiles", req.BotID),
			CDPEndpoint:  fmt.Sprintf("ws://fake.local/cdp/%s", req.BotID),
			PID:          br.box.nextPID,
			Alive:        true,
			StartedAt:    now,
			RestartCount: 1,
		}
		br.box.browsers[req.BotID] = &browserRecord{info: info, lastRestart: now}
		br.box.mu.Unlock()
		br.box.recordActivity()
		return &ports.BrowserRestartResult{
			Session:   info,
			Restarted: true,
		}, nil
	}
	if !rec.lastRestart.IsZero() && now.Sub(rec.lastRestart) < defaultBrowserThrottle {
		res := &ports.BrowserRestartResult{
			Session:   rec.info,
			Restarted: false,
			Throttled: true,
		}
		br.box.mu.Unlock()
		br.box.recordActivity()
		return res, nil
	}
	br.box.nextPID++
	rec.info.PID = br.box.nextPID
	rec.info.Alive = true
	rec.info.StartedAt = now
	rec.info.RestartCount++
	rec.lastRestart = now
	res := &ports.BrowserRestartResult{
		Session:   rec.info,
		Restarted: true,
	}
	br.box.mu.Unlock()
	br.box.recordActivity()
	return res, nil
}

func (br *boxBrowser) Status(ctx context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := br.box.ensureRunning(); err != nil {
		return nil, err
	}
	br.box.mu.Lock()
	defer br.box.mu.Unlock()
	rec, ok := br.box.browsers[req.BotID]
	if !ok {
		return &ports.BrowserSessionInfo{
			BotID: req.BotID,
			Alive: false,
		}, nil
	}
	info := rec.info
	return &info, nil
}

type boxScreen struct {
	box *Box
}

func (s *boxScreen) Open(ctx context.Context, req ports.ScreenOpenRequest) (*ports.ScreenSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.box.ensureRunning(); err != nil {
		return nil, err
	}
	s.box.mu.Lock()
	s.box.nextSessionID++
	id := fmt.Sprintf("scr-%d", s.box.nextSessionID)
	mode := req.Mode
	if mode == "" {
		mode = ports.ScreenModeBrowser
	}
	capVal := req.Capability
	if capVal == "" {
		capVal = ports.ScreenCapabilityView
	}
	sess := ports.ScreenSession{
		SessionID:  id,
		BotID:      req.BotID,
		Display:    ":1",
		Mode:       mode,
		Capability: capVal,
		Token:      fmt.Sprintf("fake-screen-token-%d", s.box.nextSessionID),
		StreamURL:  fmt.Sprintf("ws://fake.local/screen/%s", id),
		Width:      defaultScreenWidth,
		Height:     defaultScreenHeight,
	}
	s.box.screenSessions[id] = &screenSessionRecord{
		session: sess,
		frameCh: make(chan ports.ScreenFrame, 16),
		done:    make(chan struct{}),
	}
	s.box.mu.Unlock()
	s.box.recordActivity()
	return &sess, nil
}

func (s *boxScreen) Frames(ctx context.Context, sessionID string, out chan<- ports.ScreenFrame) error {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.box.ensureRunning(); err != nil {
		return err
	}
	s.box.mu.Lock()
	rec, ok := s.box.screenSessions[sessionID]
	if !ok || rec.revoked {
		s.box.mu.Unlock()
		return ports.ErrBoxForbidden
	}
	frameCh := rec.frameCh
	done := rec.done
	s.box.mu.Unlock()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return nil
		case frame := <-frameCh:
			if out != nil {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-done:
					return nil
				case out <- frame:
				}
			}
		}
	}
}

func (s *boxScreen) AcquireLease(ctx context.Context, req ports.ScreenLeaseRequest) (*ports.ScreenLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.box.ensureRunning(); err != nil {
		return nil, err
	}
	s.box.mu.Lock()
	s.box.nextFence++
	ttl := defaultLeaseTTL
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}
	lease := ports.ScreenLease{
		BotID:     req.BotID,
		Holder:    req.Holder,
		Kind:      req.Kind,
		Fence:     s.box.nextFence,
		ExpiresAt: s.box.clock.Now().Add(ttl),
	}
	s.box.leases[req.BotID] = lease
	s.box.mu.Unlock()
	s.box.recordActivity()
	return &lease, nil
}

func (s *boxScreen) ReleaseLease(ctx context.Context, req ports.ScreenReleaseLeaseRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.box.ensureRunning(); err != nil {
		return err
	}
	s.box.mu.Lock()
	lease, ok := s.box.leases[req.BotID]
	if !ok || lease.Fence != req.Fence {
		s.box.mu.Unlock()
		return ports.ErrBoxLeaseLost
	}
	delete(s.box.leases, req.BotID)
	s.box.mu.Unlock()
	s.box.recordActivity()
	return nil
}

func (s *boxScreen) Revoke(ctx context.Context, req ports.ScreenRevokeRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.box.ensureRunning(); err != nil {
		return err
	}
	s.box.mu.Lock()
	rec, ok := s.box.screenSessions[req.SessionID]
	if ok && !rec.revoked {
		rec.revoked = true
		close(rec.done)
	}
	s.box.mu.Unlock()
	if ok {
		s.box.recordActivity()
	}
	return nil
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneExecRequest(req ports.ExecRequest) ports.ExecRequest {
	return ports.ExecRequest{
		Argv:      append([]string(nil), req.Argv...),
		Cwd:       req.Cwd,
		Env:       cloneStringMap(req.Env),
		TimeoutMs: req.TimeoutMs,
		Stdin:     append([]byte(nil), req.Stdin...),
	}
}

func labelsMatch(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}
