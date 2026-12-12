package recorder

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

//go:embed recorder.js
var recorderJSTemplate string

const (
	// BindingName is the CDP Runtime binding added on the target tab.
	BindingName = "__hugoTeach"

	// DefaultMaxDuration is the maximum recording length (10 minutes, DESIGN §10.2).
	DefaultMaxDuration = 10 * time.Minute

	// DefaultFrameTimeout bounds best-effort pre-action screenshot capture.
	DefaultFrameTimeout = 2 * time.Second

	// DefaultMaxPayloadBytes bounds a single raw __hugoTeach wire payload.
	DefaultMaxPayloadBytes = 256 * 1024

	// DefaultMaxEvents caps total recorded events per teach session.
	DefaultMaxEvents = 10000

	// Status constants matching teach_recordings lifecycle (DOMAIN-FLOWS F6).
	StatusRecording = "recording"
	StatusCompiling = "compiling"
	StatusDrafted   = "drafted"
	StatusExpired   = "expired"

	// LogEvent is the canonical structured log event name for TCH-RECORDER.
	LogEvent = "tch.tch_recorder"

	recorderLogEvent = LogEvent
	serviceNameHugod = "hugod"
	maxIDLength      = 128
	ingestQueueCap   = 512
	stopCleanupGrace = 3 * time.Second
)

// StopReason identifies why a teach recording stopped.
type StopReason string

const (
	StopReasonManual          StopReason = "manual"
	StopReasonTimeLimit       StopReason = "time_limit"
	StopReasonContextCanceled StopReason = "context_canceled"
	StopReasonSessionClosed   StopReason = "session_closed"
)

var (
	// ErrAlreadyStarted indicates Start was called more than once on a Recorder.
	ErrAlreadyStarted = errors.New("recorder: already started")

	// ErrNotRecording indicates an operation requires an active recording.
	ErrNotRecording = errors.New("recorder: not recording")

	// ErrProtectedInputInactive indicates SendProtectedInput was called without
	// first enabling Protected Input mode.
	ErrProtectedInputInactive = errors.New("recorder: protected input mode is not active")

	// ErrLeaseRequired indicates acquiring the human teach lease failed so
	// recording could not start without guaranteeing the bot holds no lease.
	ErrLeaseRequired = errors.New("recorder: teach lease could not be acquired")
)

// Compile-time check that *lifecycle.LeaseManager satisfies LeaseController.
var _ LeaseController = (*lifecycle.LeaseManager)(nil)

// LeaseController enforces the single-controller fenced lease on a bot's
// computer so the bot holds no control lease while a person is recording
// (PROV-LIFECYCLE, TCH-RECORDER Deliverable 1).
type LeaseController interface {
	StartTeach(ctx context.Context, computerID, botID, holder string, ttl time.Duration) (lifecycle.Lease, error)
	Renew(ctx context.Context, computerID, botID string, fence uint64, ttl time.Duration) (lifecycle.Lease, error)
	Release(ctx context.Context, computerID, botID string, fence uint64) error
	Current(ctx context.Context, computerID, botID string) (lifecycle.Lease, bool, error)
}

// DraftSummary describes the draft skill artifact produced once a recording
// stops (manually or automatically at the 10-minute limit).
type DraftSummary struct {
	SessionID   string    `json:"session_id"`
	Goal        string    `json:"goal,omitempty"`
	EventsRef   string    `json:"events_ref,omitempty"`
	EventCount  int       `json:"event_count"`
	StepCount   int       `json:"step_count,omitempty"`
	SkillMD     string    `json:"skill_md,omitempty"`
	ReplayYAML  string    `json:"replay_yaml,omitempty"`
	StopReason  string    `json:"stop_reason"`
	GeneratedAt time.Time `json:"generated_at"`
}

// DraftProducer turns a finished recording into a draft skill (implemented by
// TCH-COMPILE in production and by fakes in unit tests).
type DraftProducer interface {
	ProduceDraft(ctx context.Context, res RecordingResult) (*DraftSummary, error)
}

// DraftProducerFunc adapts a plain function to DraftProducer.
type DraftProducerFunc func(ctx context.Context, res RecordingResult) (*DraftSummary, error)

// ProduceDraft invokes f(ctx, res).
func (f DraftProducerFunc) ProduceDraft(ctx context.Context, res RecordingResult) (*DraftSummary, error) {
	return f(ctx, res)
}

// RecordingResult is the finalized output returned by Stop or Wait.
type RecordingResult struct {
	SessionID      string        `json:"session_id"`
	AccountID      string        `json:"account_id"`
	BotID          string        `json:"bot_id"`
	ComputerID     string        `json:"computer_id,omitempty"`
	Goal           string        `json:"goal,omitempty"`
	Status         string        `json:"status"`
	StopReason     StopReason    `json:"stop_reason"`
	StartedAt      time.Time     `json:"started_at"`
	StoppedAt      time.Time     `json:"stopped_at"`
	Duration       time.Duration `json:"duration"`
	EventsPath     string        `json:"events_path,omitempty"`
	EventsRef      string        `json:"events_ref,omitempty"`
	EventCount     int           `json:"event_count"`
	SensitiveCount int           `json:"sensitive_count"`
	FrameCount     int           `json:"frame_count"`
	Events         []Event       `json:"events"`
	Draft          *DraftSummary `json:"draft,omitempty"`
	DraftErr       error         `json:"-"`
}

// Config configures a Teach Recorder.
type Config struct {
	// SessionID identifies this recording (generated when omitted).
	SessionID string

	// AccountID identifies the owning tenant. Resolved from ctx via
	// ports.RequireAccount when omitted; if both are set they must match.
	AccountID string

	// BotID identifies the bot whose browser is being recorded. Defaults to
	// sess.BotID() when omitted; if both are set they must match.
	BotID string

	// ComputerID identifies the companion computer hosting the browser.
	// Defaults to sess.ComputerID() when omitted.
	ComputerID string

	// Holder identifies the human controller acquiring the teach lease (for
	// example "owner@acme.test"). Defaults to "teach:<sessionID>".
	Holder string

	// Goal describes what the person is teaching the bot to do.
	Goal string

	// WorkDir is the recording directory where events.jsonl (and local frames
	// when Blobs is nil) are persisted. Confined via os.OpenRoot.
	WorkDir string

	// BaseDir is an optional workspace root; when WorkDir is empty and BaseDir
	// is set, the recording writes to <BaseDir>/recordings/<SessionID>.
	BaseDir string

	// Blobs optionally stores pre-action PNG frames and the finalized
	// events.jsonl blob under content-addressed SHA-256 keys.
	Blobs ports.Blobs

	// Repo optionally persists the teach_recordings metadata row across
	// recording -> compiling -> drafted transitions.
	Repo ports.TeachRecordingRepo[mcpskills.TeachRecording]

	// Leases optionally manages the computer's single-controller fenced lease.
	// When configured, Start acquires a human teach lease (preempting any bot
	// lease with fence+1), renews it until Stop, and releases it on Stop so the
	// bot holds no control lease while recording.
	Leases LeaseController

	// LeaseTTL overrides lifecycle.DefaultLeaseTTL (45 s).
	LeaseTTL time.Duration

	// LeaseRenewInterval overrides lifecycle.DefaultLeaseRenewInterval (15 s).
	LeaseRenewInterval time.Duration

	// MaxDuration bounds the recording length. Defaults to DefaultMaxDuration
	// (10 minutes) and is capped at DefaultMaxDuration.
	MaxDuration time.Duration

	// CaptureFrames enables pre-action PNG screenshot capture for non-sensitive
	// events (defaults to true when nil).
	CaptureFrames *bool

	// FrameTimeout bounds each best-effort Page.captureScreenshot call.
	// Defaults to DefaultFrameTimeout (2 s).
	FrameTimeout time.Duration

	// MaxPayloadBytes bounds each raw __hugoTeach wire payload.
	// Defaults to DefaultMaxPayloadBytes (256 KiB).
	MaxPayloadBytes int

	// MaxEvents caps total captured events per recording.
	// Defaults to DefaultMaxEvents (10,000).
	MaxEvents int

	// Redactor overrides the default Event redactor.
	Redactor *Redactor

	// Scrubber attaches an optional live ports.SecretScrubber to the Redactor.
	Scrubber ports.SecretScrubber

	// DraftProducer optionally compiles the finalized recording into a draft
	// skill on both manual Stop and automatic 10-minute Stop.
	DraftProducer DraftProducer

	// OnStopped is optionally invoked once finalization completes (useful when
	// the 10-minute timer stops the recording automatically).
	OnStopped func(RecordingResult)

	// Clock overrides wall time and timers (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger

	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
}

type ingestItemKind int

const (
	ingestBinding ingestItemKind = iota
	ingestFrameNavigated
	ingestSameDocNavigated
	ingestLoadFired
	ingestNote
	ingestBarrier
)

type ingestItem struct {
	kind      ingestItemKind
	payload   string
	url       string
	note      string
	at        time.Time
	barrierCh chan struct{}
}

// Recorder captures DOM-semantic browser demonstration events over CDP into
// events.jsonl with pre-action frames, secret redaction, Protected Input mode,
// single-controller human teach lease enforcement, and a hard 10-minute cap.
type Recorder struct {
	sessionID          string
	accountID          string
	botID              string
	computerID         string
	holder             string
	goal               string
	workDir            string
	baseDir            string
	blobs              ports.Blobs
	repo               ports.TeachRecordingRepo[mcpskills.TeachRecording]
	leases             LeaseController
	leaseTTL           time.Duration
	leaseRenewInterval time.Duration
	maxDuration        time.Duration
	captureFrames      bool
	frameTimeout       time.Duration
	maxPayloadBytes    int
	maxEvents          int
	redactor           *Redactor
	draftProducer      DraftProducer
	onStopped          func(RecordingResult)
	clock              ports.Clock
	logger             *slog.Logger
	tracer             trace.Tracer

	mu              sync.Mutex
	started         bool
	stopped         bool
	sess            *session.Session
	tabCtx          context.Context
	listenCancel    context.CancelFunc
	stopWatchCancel context.CancelFunc
	nonce           string
	controlToken    string
	scriptID        page.ScriptIdentifier
	mainFrameID     cdp.FrameID
	startedAt       time.Time
	lease           lifecycle.Lease
	hasLease        bool

	// File storage (confined via os.Root).
	dirRoot    *os.Root
	eventsFile *os.File
	eventsPath string

	// Event pipeline.
	ingestCh   chan ingestItem
	ingestDone chan struct{}
	workerWG   sync.WaitGroup

	// Captured state (accessed under eventsMu).
	eventsMu       sync.Mutex
	events         []Event
	lastNavURL     string
	currentURL     string
	sensitiveCount int
	frameCount     int

	// Cached pre-action frame (accessed under frameMu).
	frameMu     sync.Mutex
	cachedFrame string

	// Protected input state.
	protected         atomic.Bool
	protectedOpMu     sync.Mutex
	protectedKeysSent atomic.Int64

	// Stop / completion synchronization.
	stopOnce sync.Once
	doneCh   chan struct{}
	resultMu sync.Mutex
	result   RecordingResult
}

// New constructs a Teach Recorder from cfg without attaching to a browser yet.
func New(cfg Config) (*Recorder, error) {
	sessionID := strings.TrimSpace(cfg.SessionID)
	if sessionID == "" {
		sessionID = "tch_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	if err := validateSafeID("session_id", sessionID); err != nil {
		return nil, err
	}

	maxDuration := cfg.MaxDuration
	if maxDuration <= 0 || maxDuration > DefaultMaxDuration {
		maxDuration = DefaultMaxDuration
	}

	leaseTTL := cfg.LeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = lifecycle.DefaultLeaseTTL
	}
	leaseRenew := cfg.LeaseRenewInterval
	if leaseRenew <= 0 {
		leaseRenew = lifecycle.DefaultLeaseRenewInterval
	}
	if leaseRenew >= leaseTTL {
		leaseRenew = leaseTTL / 3
		if leaseRenew <= 0 {
			leaseRenew = time.Millisecond
		}
	}

	captureFrames := true
	if cfg.CaptureFrames != nil {
		captureFrames = *cfg.CaptureFrames
	}
	frameTimeout := cfg.FrameTimeout
	if frameTimeout <= 0 {
		frameTimeout = DefaultFrameTimeout
	}
	maxPayload := cfg.MaxPayloadBytes
	if maxPayload <= 0 {
		maxPayload = DefaultMaxPayloadBytes
	}
	maxEvents := cfg.MaxEvents
	if maxEvents <= 0 {
		maxEvents = DefaultMaxEvents
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	redactor := cfg.Redactor
	if redactor == nil {
		redactor = NewRedactor(cfg.Scrubber)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			serviceNameHugod,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer("hugo.teach.recorder")
	}

	return &Recorder{
		sessionID:          sessionID,
		accountID:          strings.TrimSpace(cfg.AccountID),
		botID:              strings.TrimSpace(cfg.BotID),
		computerID:         strings.TrimSpace(cfg.ComputerID),
		holder:             strings.TrimSpace(cfg.Holder),
		goal:               strings.TrimSpace(cfg.Goal),
		workDir:            strings.TrimSpace(cfg.WorkDir),
		baseDir:            strings.TrimSpace(cfg.BaseDir),
		blobs:              cfg.Blobs,
		repo:               cfg.Repo,
		leases:             cfg.Leases,
		leaseTTL:           leaseTTL,
		leaseRenewInterval: leaseRenew,
		maxDuration:        maxDuration,
		captureFrames:      captureFrames,
		frameTimeout:       frameTimeout,
		maxPayloadBytes:    maxPayload,
		maxEvents:          maxEvents,
		redactor:           redactor,
		draftProducer:      cfg.DraftProducer,
		onStopped:          cfg.OnStopped,
		clock:              clk,
		logger:             logger,
		tracer:             tracer,
		doneCh:             make(chan struct{}),
	}, nil
}

// SessionID returns this recording's unique identifier.
func (r *Recorder) SessionID() string { return r.sessionID }

// EventsPath returns the filesystem path of events.jsonl when local storage is
// configured (empty when recording in-memory / blob-only).
func (r *Recorder) EventsPath() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.eventsPath
}

// ActiveLease returns the human teach lease held by this recorder, if a
// LeaseController was configured and recording is active.
func (r *Recorder) ActiveLease() (lifecycle.Lease, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lease, r.hasLease
}

// Recording reports whether the recorder is currently active.
func (r *Recorder) Recording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started && !r.stopped
}

// Done returns a channel that closes once recording has stopped and final
// artifacts (events.jsonl, lease release, optional draft) are ready.
func (r *Recorder) Done() <-chan struct{} {
	return r.doneCh
}

// Wait blocks until the recording finishes (manually or via the 10-minute
// limit) or ctx is canceled, and returns the finalized RecordingResult.
func (r *Recorder) Wait(ctx context.Context) (RecordingResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-r.doneCh:
		r.resultMu.Lock()
		res := r.result
		r.resultMu.Unlock()
		return res, nil
	case <-ctx.Done():
		return RecordingResult{}, ctx.Err()
	}
}

// Start acquires a human teach control lease (ensuring the bot holds no lease
// while recording), attaches the __hugoTeach CDP binding and injected script on
// every new document (and the currently loaded document), starts event
// ingestion with pre-action frame capture, and arms the 10-minute session cap.
func (r *Recorder) Start(ctx context.Context, s *session.Session) error {
	if r == nil {
		return fmt.Errorf("recorder: receiver is nil: %w", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("recorder: browser session is required: %w", ports.ErrInvalidInput)
	}
	if s.Closed() {
		return ports.ErrBrowserSessionClosed
	}

	accountID, err := resolveAccount(ctx, r.accountID, s.AccountID())
	if err != nil {
		return err
	}
	botID, err := resolveBotID(r.botID, s.BotID())
	if err != nil {
		return err
	}
	computerID := r.computerID
	if computerID == "" {
		computerID = strings.TrimSpace(s.ComputerID())
	}
	if computerID == "" {
		computerID = "local"
	}
	holder := r.holder
	if holder == "" {
		holder = "teach:" + r.sessionID
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	acctCtx, span := r.tracer.Start(acctCtx, "teach.recorder.start",
		trace.WithAttributes(
			attribute.String("account_id", accountID),
			attribute.String("bot_id", botID),
			attribute.String("session_id", r.sessionID),
			attribute.String("computer_id", computerID),
		),
	)
	defer span.End()

	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return ErrAlreadyStarted
	}
	r.started = true
	r.accountID = accountID
	r.botID = botID
	r.computerID = computerID
	r.holder = holder
	r.sess = s
	r.mu.Unlock()

	var (
		acquiredLease lifecycle.Lease
		hasLease      bool
		dirRoot       *os.Root
		eventsFile    *os.File
		listenCancel  context.CancelFunc
		scriptID      page.ScriptIdentifier
		bindingAdded  bool
	)

	rollback := func(outcome string, cause error) error {
		if listenCancel != nil {
			listenCancel()
		}
		tabCtx := s.Context()
		if tabCtx != nil && !s.Closed() {
			cleanCtx, cancel := deriveCallCtx(tabCtx, context.Background(), stopCleanupGrace)
			if scriptID != "" {
				_, _ = chromedp.Call(cleanCtx, page.RemoveScriptToEvaluateOnNewDocument, page.RemoveScriptToEvaluateOnNewDocumentParams{
					Identifier: scriptID,
				})
			}
			if bindingAdded {
				_, _ = chromedp.Call(cleanCtx, runtime.RemoveBinding, runtime.RemoveBindingParams{
					Name: BindingName,
				})
			}
			cancel()
		}
		if eventsFile != nil {
			_ = eventsFile.Close()
		}
		if dirRoot != nil {
			_ = dirRoot.Close()
		}
		if hasLease && r.leases != nil {
			relCtx, relCancel := context.WithTimeout(ports.WithAccount(context.Background(), accountID), stopCleanupGrace)
			_ = r.leases.Release(relCtx, computerID, botID, acquiredLease.Fence)
			relCancel()
		}
		r.mu.Lock()
		r.started = false
		r.hasLease = false
		r.lease = lifecycle.Lease{}
		r.dirRoot = nil
		r.eventsFile = nil
		r.mu.Unlock()

		span.RecordError(sanitizeRecorderError(cause, r.redactor))
		span.SetStatus(codes.Error, outcome)
		r.logEvent(acctCtx, outcome)
		return cause
	}

	// 1. Acquire human teach lease BEFORE enabling capture so the bot holds no
	// control lease while recording.
	if r.leases != nil {
		lease, leaseErr := r.leases.StartTeach(acctCtx, computerID, botID, holder, r.leaseTTL)
		if leaseErr != nil {
			return rollback("lease_failed", fmt.Errorf("%w: %w", ErrLeaseRequired, leaseErr))
		}
		if lease.Kind != lifecycle.LeaseKindTeach {
			return rollback("lease_failed", fmt.Errorf("%w: unexpected lease kind %q", ErrLeaseRequired, lease.Kind))
		}
		acquiredLease = lease
		hasLease = true
	}

	// 2. Open confined recording directory and events.jsonl (if configured).
	var eventsPath string
	dirRoot, eventsFile, eventsPath, err = r.openStorage()
	if err != nil {
		return rollback("storage_failed", err)
	}

	// 3. Prepare independent per-session event nonce and control token.
	nonce, err := generateNonce()
	if err != nil {
		return rollback("nonce_failed", err)
	}
	controlToken, err := generateNonce()
	if err != nil {
		return rollback("control_token_failed", err)
	}
	injectedScript := buildRecorderScript(nonce, controlToken)

	tabCtx := s.Context()
	if tabCtx == nil {
		return rollback("no_tab_context", ports.ErrBrowserSessionClosed)
	}

	// 4. Register CDP event listener BEFORE adding the binding and script so no
	// event from the initial document or rapid user actions is ever missed.
	ingestCh := make(chan ingestItem, ingestQueueCap)
	ingestDone := make(chan struct{})
	lCtx, lCancel := context.WithCancel(tabCtx)
	listenCancel = lCancel

	if err := chromedp.Listen(lCtx, func(ev any) {
		r.onCDPEvent(ev, ingestCh)
	}); err != nil {
		return rollback("listen_failed", fmt.Errorf("recorder: listen CDP target: %w", sanitizeRecorderError(err, r.redactor)))
	}

	// 5. Add __hugoTeach binding, register script for every new document, and
	// evaluate on the currently loaded document.
	callCtx, callCancel := deriveCallCtx(tabCtx, acctCtx, 10*time.Second)
	defer callCancel()

	if _, err := chromedp.Call(callCtx, runtime.AddBinding, runtime.AddBindingParams{
		Name: BindingName,
	}); err != nil {
		return rollback("add_binding_failed", fmt.Errorf("recorder: add %s binding: %w", BindingName, sanitizeRecorderError(err, r.redactor)))
	}
	bindingAdded = true

	added, err := chromedp.Call(callCtx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
		Source: injectedScript,
	})
	if err != nil {
		return rollback("add_script_failed", fmt.Errorf("recorder: add document script: %w", sanitizeRecorderError(err, r.redactor)))
	}
	scriptID = added.Identifier

	// Evaluate on the already-open document too (non-enumerable boolean guard
	// in recorder.js prevents double-registration).
	evalRes, err := chromedp.Call(callCtx, runtime.Evaluate, runtime.EvaluateParams{
		Expression: injectedScript,
	})
	if err != nil {
		return rollback("eval_script_failed", fmt.Errorf("recorder: inject script into active document: %w", sanitizeRecorderError(err, r.redactor)))
	}
	if evalRes.ExceptionDetails != nil {
		return rollback("eval_script_exception", fmt.Errorf("recorder: script exception on active document: %s", evalRes.ExceptionDetails.Text))
	}

	// Discover current main frame and initial URL.
	var mainFrameID cdp.FrameID
	var initialURL string
	if ft, ftErr := chromedp.Call(callCtx, page.GetFrameTree, cdp.Empty{}); ftErr == nil && ft.FrameTree != nil && ft.FrameTree.Frame != nil {
		mainFrameID = ft.FrameTree.Frame.ID
		initialURL = ft.FrameTree.Frame.URL + ft.FrameTree.Frame.URLFragment
	} else if activeTab, ok := s.ActiveTab(); ok {
		initialURL = activeTab.URL
	}

	startedAt := r.clock.Now().UTC()

	// Persist initial teach_recordings row if Repo is configured.
	if r.repo != nil {
		rec := mcpskills.TeachRecording{
			ID:        r.sessionID,
			AccountID: accountID,
			BotID:     botID,
			Goal:      r.goal,
			Status:    StatusRecording,
			StartedAt: startedAt,
		}
		if err := r.repo.Put(acctCtx, rec); err != nil {
			return rollback("repo_put_failed", fmt.Errorf("recorder: persist teach_recordings start: %w", err))
		}
	}

	watchCtx, watchCancel := context.WithCancel(context.Background())

	r.mu.Lock()
	r.tabCtx = tabCtx
	r.listenCancel = listenCancel
	r.stopWatchCancel = watchCancel
	r.nonce = nonce
	r.controlToken = controlToken
	r.scriptID = scriptID
	r.mainFrameID = mainFrameID
	r.startedAt = startedAt
	r.lease = acquiredLease
	r.hasLease = hasLease
	r.dirRoot = dirRoot
	r.eventsFile = eventsFile
	r.eventsPath = eventsPath
	r.ingestCh = ingestCh
	r.ingestDone = ingestDone
	r.mu.Unlock()

	// Record initial non-blank URL and seed its pre-action frame only when
	// the tab already holds a real page (about:blank has no rendered surface).
	if isRecordableURL(initialURL) {
		r.enqueueItem(ingestCh, ingestItem{
			kind: ingestFrameNavigated,
			url:  initialURL,
			at:   startedAt,
		})
		if r.captureFrames {
			r.enqueueItem(ingestCh, ingestItem{
				kind: ingestLoadFired,
				at:   startedAt,
			})
		}
	}

	// Start event ingestion worker.
	r.workerWG.Add(1)
	go r.runIngestWorker(ingestCh, ingestDone)

	// Register the 10-minute timer synchronously BEFORE returning from Start so
	// deterministic FakeClock advances immediately after Start never race.
	limitCh := r.clock.After(r.maxDuration)
	detachedCh, _ := chromedp.Detached(tabCtx)

	r.workerWG.Add(1)
	go r.runLimitWatchdog(watchCtx, limitCh, detachedCh, tabCtx.Done())

	// Start periodic teach lease renewal when Leases is configured.
	if hasLease && r.leases != nil {
		renewCh := r.clock.After(r.leaseRenewInterval)
		r.workerWG.Add(1)
		go r.runLeaseRenewer(watchCtx, renewCh)
	}

	span.SetStatus(codes.Ok, "recording_started")
	r.logEvent(acctCtx, "started")
	return nil
}

// AddNote appends a human narration note event to the active recording after
// scrubbing secrets and attaching a pre-action frame.
func (r *Recorder) AddNote(ctx context.Context, note string) error {
	if r == nil {
		return fmt.Errorf("recorder: receiver is nil: %w", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(note)
	if trimmed == "" {
		return fmt.Errorf("recorder: note must not be empty: %w", ports.ErrInvalidInput)
	}

	r.mu.Lock()
	if !r.started || r.stopped {
		r.mu.Unlock()
		return ErrNotRecording
	}
	ch := r.ingestCh
	r.mu.Unlock()

	if !r.enqueueItem(ch, ingestItem{
		kind: ingestNote,
		note: trimmed,
		at:   r.clock.Now().UTC(),
	}) {
		return ErrNotRecording
	}
	r.drainIngestBarrier(ctx)
	return nil
}

// SnapshotEvents returns a copy of all events captured so far.
func (r *Recorder) SnapshotEvents() []Event {
	r.eventsMu.Lock()
	defer r.eventsMu.Unlock()
	out := make([]Event, len(r.events))
	copy(out, r.events)
	return out
}

// Stop manually stops the recording, flushes any pending page input and queued
// events into events.jsonl, cleans up the CDP binding/script, releases the
// teach lease, optionally produces a draft, and returns the RecordingResult.
//
// Calling Stop after the recording already stopped (including after an
// automatic 10-minute stop) is idempotent and returns the finalized result.
func (r *Recorder) Stop(ctx context.Context) (RecordingResult, error) {
	if r == nil {
		return RecordingResult{}, fmt.Errorf("recorder: receiver is nil: %w", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	started := r.started
	r.mu.Unlock()
	if !started {
		return RecordingResult{}, ErrNotRecording
	}
	return r.stopWithReason(ctx, StopReasonManual), nil
}

func (r *Recorder) stopWithReason(ctx context.Context, reason StopReason) RecordingResult {
	r.stopOnce.Do(func() {
		defer close(r.doneCh)

		if ctx == nil || ctx.Err() != nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
		}

		r.mu.Lock()
		accountID := r.accountID
		botID := r.botID
		computerID := r.computerID
		tabCtx := r.tabCtx
		listenCancel := r.listenCancel
		watchCancel := r.stopWatchCancel
		controlToken := r.controlToken
		scriptID := r.scriptID
		startedAt := r.startedAt
		lease := r.lease
		hasLease := r.hasLease
		ingestCh := r.ingestCh
		ingestDone := r.ingestDone
		eventsPath := r.eventsPath
		r.mu.Unlock()

		acctCtx := ports.WithAccount(ctx, accountID)
		acctCtx, span := r.tracer.Start(acctCtx, "teach.recorder.stop",
			trace.WithAttributes(
				attribute.String("account_id", accountID),
				attribute.String("bot_id", botID),
				attribute.String("session_id", r.sessionID),
				attribute.String("stop_reason", string(reason)),
			),
		)
		defer span.End()

		// 1. Stop timers/renewers first.
		if watchCancel != nil {
			watchCancel()
		}

		// 2. Ask recorder.js to flush any pending debounced text input and
		// stop emitting, then clean up CDP script + binding before unsubscribing.
		if tabCtx != nil && (r.sess == nil || !r.sess.Closed()) {
			cleanCtx, cleanCancel := deriveCallCtx(tabCtx, context.Background(), stopCleanupGrace)
			_ = callPageControl(cleanCtx, tabCtx, controlToken, "stop", nil)
			if scriptID != "" {
				_, _ = chromedp.Call(cleanCtx, page.RemoveScriptToEvaluateOnNewDocument, page.RemoveScriptToEvaluateOnNewDocumentParams{
					Identifier: scriptID,
				})
			}
			_, _ = chromedp.Call(cleanCtx, runtime.RemoveBinding, runtime.RemoveBindingParams{
				Name: BindingName,
			})
			cleanCancel()
		}

		// 3. Stop CDP listener, mark stopped, and drain all queued events.
		if listenCancel != nil {
			listenCancel()
		}
		r.mu.Lock()
		r.stopped = true
		r.mu.Unlock()

		if ingestDone != nil {
			close(ingestDone)
		}
		if ingestCh != nil {
			// Wait for the ingest worker and watchdog/renewer goroutines to exit.
			r.workerWG.Wait()
		}

		// 4. Release the human teach lease so the bot can resume control.
		if hasLease && r.leases != nil {
			relCtx, relCancel := context.WithTimeout(ports.WithAccount(context.Background(), accountID), stopCleanupGrace)
			relErr := r.leases.Release(relCtx, computerID, botID, lease.Fence)
			relCancel()
			if relErr != nil && !errors.Is(relErr, lifecycle.ErrStaleFence) {
				span.RecordError(sanitizeRecorderError(relErr, r.redactor))
			}
			r.mu.Lock()
			r.hasLease = false
			r.mu.Unlock()
		}

		// 5. Flush and close events.jsonl file handle.
		r.mu.Lock()
		ef := r.eventsFile
		r.eventsFile = nil
		dr := r.dirRoot
		r.dirRoot = nil
		r.mu.Unlock()
		if ef != nil {
			_ = ef.Sync()
			_ = ef.Close()
		}
		if dr != nil {
			_ = dr.Close()
		}

		stoppedAt := r.clock.Now().UTC()
		if stoppedAt.Before(startedAt) {
			stoppedAt = startedAt
		}

		r.eventsMu.Lock()
		eventsCopy := make([]Event, len(r.events))
		copy(eventsCopy, r.events)
		sensitiveCount := r.sensitiveCount
		frameCount := r.frameCount
		r.eventsMu.Unlock()

		// 6. Optionally upload finalized events.jsonl to ports.Blobs.
		var eventsRef string
		if r.blobs != nil {
			var buf bytes.Buffer
			if err := WriteEventsJSONL(&buf, eventsCopy); err == nil {
				if info, putErr := r.blobs.Put(acctCtx, bytes.NewReader(buf.Bytes()), "application/x-ndjson"); putErr == nil {
					eventsRef = info.SHA256
				} else {
					span.RecordError(sanitizeRecorderError(putErr, r.redactor))
				}
			}
		} else if eventsPath != "" {
			eventsRef = eventsPath
		}

		status := StatusCompiling
		if r.repo != nil {
			rec := mcpskills.TeachRecording{
				ID:        r.sessionID,
				AccountID: accountID,
				BotID:     botID,
				Goal:      r.goal,
				Status:    status,
				StartedAt: startedAt,
				StoppedAt: &stoppedAt,
			}
			if eventsRef != "" {
				refCopy := eventsRef
				rec.EventsRef = &refCopy
			}
			if err := r.repo.Put(acctCtx, rec); err != nil {
				span.RecordError(sanitizeRecorderError(err, r.redactor))
			}
		}

		res := RecordingResult{
			SessionID:      r.sessionID,
			AccountID:      accountID,
			BotID:          botID,
			ComputerID:     computerID,
			Goal:           r.goal,
			Status:         status,
			StopReason:     reason,
			StartedAt:      startedAt,
			StoppedAt:      stoppedAt,
			Duration:       stoppedAt.Sub(startedAt),
			EventsPath:     eventsPath,
			EventsRef:      eventsRef,
			EventCount:     len(eventsCopy),
			SensitiveCount: sensitiveCount,
			FrameCount:     frameCount,
			Events:         eventsCopy,
		}

		// 7. Produce draft automatically on stop — INCLUDING when the 10-minute
		// limit expires (TCH-RECORDER AC-3).
		if r.draftProducer != nil {
			draft, draftErr := r.draftProducer.ProduceDraft(acctCtx, res)
			if draftErr != nil {
				sanitized := sanitizeRecorderError(draftErr, r.redactor)
				res.DraftErr = sanitized
				span.RecordError(sanitized)
			} else if draft != nil {
				res.Draft = draft
				res.Status = StatusDrafted
				if r.repo != nil {
					rec := mcpskills.TeachRecording{
						ID:        r.sessionID,
						AccountID: accountID,
						BotID:     botID,
						Goal:      r.goal,
						Status:    StatusDrafted,
						StartedAt: startedAt,
						StoppedAt: &stoppedAt,
					}
					if eventsRef != "" {
						refCopy := eventsRef
						rec.EventsRef = &refCopy
					}
					_ = r.repo.Put(acctCtx, rec)
				}
			}
		}

		r.resultMu.Lock()
		r.result = res
		r.resultMu.Unlock()

		outcome := "stopped_" + string(reason)
		span.SetAttributes(
			attribute.Int("event_count", res.EventCount),
			attribute.Int("sensitive_count", res.SensitiveCount),
			attribute.Bool("draft_produced", res.Draft != nil),
		)
		span.SetStatus(codes.Ok, outcome)
		r.logEvent(acctCtx, outcome)

		if r.onStopped != nil {
			r.onStopped(res)
		}
	})

	<-r.doneCh
	r.resultMu.Lock()
	res := r.result
	r.resultMu.Unlock()
	return res
}

func (r *Recorder) runLimitWatchdog(watchCtx context.Context, limitCh <-chan time.Time, detachedCh, tabDone <-chan struct{}) {
	defer r.workerWG.Done()
	select {
	case <-limitCh:
		go func() {
			r.stopWithReason(context.Background(), StopReasonTimeLimit)
		}()
	case <-detachedCh:
		go func() {
			r.stopWithReason(context.Background(), StopReasonSessionClosed)
		}()
	case <-tabDone:
		go func() {
			r.stopWithReason(context.Background(), StopReasonSessionClosed)
		}()
	case <-watchCtx.Done():
	}
}

func (r *Recorder) runLeaseRenewer(watchCtx context.Context, renewCh <-chan time.Time) {
	defer r.workerWG.Done()
	for {
		select {
		case <-watchCtx.Done():
			return
		case <-renewCh:
			r.mu.Lock()
			if r.stopped || !r.hasLease {
				r.mu.Unlock()
				return
			}
			acctID := r.accountID
			compID := r.computerID
			botID := r.botID
			fence := r.lease.Fence
			r.mu.Unlock()

			renewCtx, cancel := context.WithTimeout(ports.WithAccount(watchCtx, acctID), stopCleanupGrace)
			updated, err := r.leases.Renew(renewCtx, compID, botID, fence, r.leaseTTL)
			cancel()
			if err == nil {
				r.mu.Lock()
				if r.hasLease && r.lease.Fence == fence {
					r.lease = updated
				}
				r.mu.Unlock()
			} else if errors.Is(err, lifecycle.ErrStaleFence) {
				// Lease was preempted or expired externally; stop renewing.
				return
			}
			renewCh = r.clock.After(r.leaseRenewInterval)
		}
	}
}

func (r *Recorder) onCDPEvent(ev any, ingestCh chan ingestItem) {
	switch e := ev.(type) {
	case *runtime.EventBindingCalled:
		if e == nil || e.Name != BindingName {
			return
		}
		if r.protected.Load() {
			return
		}
		if len(e.Payload) == 0 || len(e.Payload) > r.maxPayloadBytes {
			return
		}
		r.enqueueItem(ingestCh, ingestItem{
			kind:    ingestBinding,
			payload: e.Payload,
			at:      r.clock.Now().UTC(),
		})

	case *page.EventFrameNavigated:
		if e == nil || e.Frame == nil || e.Frame.ParentID != "" {
			return
		}
		r.mu.Lock()
		r.mainFrameID = e.Frame.ID
		r.mu.Unlock()
		fullURL := e.Frame.URL + e.Frame.URLFragment
		if !isRecordableURL(fullURL) {
			return
		}
		r.enqueueItem(ingestCh, ingestItem{
			kind: ingestFrameNavigated,
			url:  fullURL,
			at:   r.clock.Now().UTC(),
		})

	case *page.EventNavigatedWithinDocument:
		if e == nil || e.URL == "" {
			return
		}
		r.mu.Lock()
		mainID := r.mainFrameID
		r.mu.Unlock()
		if mainID != "" && e.FrameID != mainID {
			return
		}
		if !isRecordableURL(e.URL) {
			return
		}
		r.enqueueItem(ingestCh, ingestItem{
			kind: ingestSameDocNavigated,
			url:  e.URL,
			at:   r.clock.Now().UTC(),
		})

	case *page.EventLoadEventFired:
		if r.captureFrames && !r.protected.Load() {
			r.enqueueItem(ingestCh, ingestItem{
				kind: ingestLoadFired,
				at:   r.clock.Now().UTC(),
			})
		}
	}
}

func (r *Recorder) enqueueItem(ch chan ingestItem, item ingestItem) bool {
	if ch == nil {
		return false
	}
	select {
	case ch <- item:
		return true
	default:
		// Never block the chromedp target read loop.
		return false
	}
}

func (r *Recorder) drainIngestBarrier(ctx context.Context) {
	r.mu.Lock()
	ch := r.ingestCh
	done := r.ingestDone
	r.mu.Unlock()
	if ch == nil || done == nil {
		return
	}
	ack := make(chan struct{})
	select {
	case ch <- ingestItem{kind: ingestBarrier, barrierCh: ack}:
	case <-done:
		return
	case <-ctx.Done():
		return
	}
	select {
	case <-ack:
	case <-done:
	case <-ctx.Done():
	}
}

func (r *Recorder) runIngestWorker(ch chan ingestItem, done chan struct{}) {
	defer r.workerWG.Done()
	for {
		select {
		case item := <-ch:
			r.processIngestItem(item)
		case <-done:
			for {
				select {
				case item := <-ch:
					r.processIngestItem(item)
				default:
					return
				}
			}
		}
	}
}

func (r *Recorder) processIngestItem(item ingestItem) {
	switch item.kind {
	case ingestBarrier:
		if item.barrierCh != nil {
			close(item.barrierCh)
		}

	case ingestLoadFired:
		if r.captureFrames && !r.protected.Load() {
			r.refreshPreActionFrame()
		}

	case ingestFrameNavigated:
		r.recordNavigation(item.url, item.at)
		r.clearCachedFrame()

	case ingestSameDocNavigated:
		r.recordNavigation(item.url, item.at)
		if r.captureFrames && !r.protected.Load() {
			r.refreshPreActionFrame()
		}

	case ingestBinding:
		r.ingestBindingPayload(item.payload, item.at)

	case ingestNote:
		r.recordNote(item.note, item.at)
	}
}

func (r *Recorder) recordNavigation(rawURL string, at time.Time) {
	redacted := r.redactor.RedactURL(rawURL)
	if !isRecordableURL(redacted) {
		return
	}
	r.eventsMu.Lock()
	if r.lastNavURL == redacted {
		r.currentURL = redacted
		r.eventsMu.Unlock()
		return
	}
	r.lastNavURL = redacted
	r.currentURL = redacted
	r.eventsMu.Unlock()

	ev := Event{
		At:   at.UTC(),
		Kind: KindNavigate,
		URL:  redacted,
	}
	r.appendEvent(ev)
}

func (r *Recorder) recordNote(note string, at time.Time) {
	r.eventsMu.Lock()
	curURL := r.currentURL
	r.eventsMu.Unlock()

	ev := r.redactor.RedactEvent(Event{
		At:   at.UTC(),
		Kind: KindNote,
		URL:  curURL,
		Note: note,
	}, nil)
	if r.captureFrames && !ev.Sensitive && !r.protected.Load() {
		ev.Frame = r.obtainPreActionFrame()
	}
	r.appendEvent(ev)
}

func (r *Recorder) ingestBindingPayload(payload string, at time.Time) {
	if r.protected.Load() {
		return
	}

	// Wire format is "<nonce>\n<json>"; verify per-session closure nonce before
	// JSON decoding and fail closed when expectedNonce is empty.
	gotNonce, jsonBody, ok := strings.Cut(payload, "\n")
	r.mu.Lock()
	expectedNonce := r.nonce
	r.mu.Unlock()
	if !ok || expectedNonce == "" || subtle.ConstantTimeCompare([]byte(gotNonce), []byte(expectedNonce)) != 1 {
		return
	}

	var wire wireEvent
	if err := json.Unmarshal([]byte(jsonBody), &wire); err != nil {
		return
	}

	if !ValidEventKind(wire.Kind) {
		return
	}

	// Handle JS navigation events via the same deduplicating path as CDP nav.
	if wire.Kind == KindNavigate {
		r.recordNavigation(wire.URL, at)
		return
	}

	rawEv := Event{
		At:        at.UTC(),
		Kind:      wire.Kind,
		URL:       wire.URL,
		Target:    wire.Target,
		Value:     wire.Value,
		Key:       wire.Key,
		Sensitive: wire.Sensitive,
		Note:      wire.Note,
		X:         wire.X,
		Y:         wire.Y,
	}

	sanitized := r.redactor.RedactEvent(rawEv, wire.Meta)

	// Re-check protected mode right before writing (prevents any race across
	// concurrent EnableProtectedInput).
	if r.protected.Load() {
		return
	}

	if sanitized.Sensitive {
		// Never attach screenshots to sensitive events and invalidate cached
		// frames so unmasked secret inputs (OTP, card, token) are never captured.
		sanitized.Frame = ""
		r.clearCachedFrame()
	} else if r.captureFrames {
		sanitized.Frame = r.obtainPreActionFrame()
	}

	if sanitized.URL != "" {
		r.eventsMu.Lock()
		r.currentURL = sanitized.URL
		r.eventsMu.Unlock()
	}

	r.appendEvent(sanitized)

	// Refresh cached pre-action frame after non-sensitive actions so the next
	// action gets an up-to-date pre-action screenshot.
	if r.captureFrames && !sanitized.Sensitive && !r.protected.Load() {
		r.refreshPreActionFrame()
	}
}

func (r *Recorder) appendEvent(ev Event) {
	line, err := MarshalEventJSONL(ev)
	if err != nil {
		return
	}

	r.eventsMu.Lock()
	if len(r.events) >= r.maxEvents {
		r.eventsMu.Unlock()
		return
	}
	r.events = append(r.events, ev)
	if ev.Sensitive {
		r.sensitiveCount++
	}
	if ev.Frame != "" {
		r.frameCount++
	}
	r.eventsMu.Unlock()

	r.mu.Lock()
	ef := r.eventsFile
	r.mu.Unlock()
	if ef != nil {
		_, _ = ef.Write(line)
	}
}

func (r *Recorder) obtainPreActionFrame() string {
	r.frameMu.Lock()
	cached := r.cachedFrame
	r.frameMu.Unlock()
	if cached != "" {
		return cached
	}
	return r.captureAndStoreFrame()
}

func (r *Recorder) refreshPreActionFrame() {
	if frame := r.captureAndStoreFrame(); frame != "" {
		r.frameMu.Lock()
		if !r.protected.Load() {
			r.cachedFrame = frame
		}
		r.frameMu.Unlock()
	}
}

func (r *Recorder) clearCachedFrame() {
	r.frameMu.Lock()
	r.cachedFrame = ""
	r.frameMu.Unlock()
}

func (r *Recorder) captureAndStoreFrame() string {
	if r.protected.Load() {
		return ""
	}
	r.mu.Lock()
	tabCtx := r.tabCtx
	acctID := r.accountID
	dr := r.dirRoot
	stopped := r.stopped
	r.mu.Unlock()
	if stopped || tabCtx == nil {
		return ""
	}

	callCtx, cancel := deriveCallCtx(tabCtx, context.Background(), r.frameTimeout)
	defer cancel()

	res, err := chromedp.Call(callCtx, page.CaptureScreenshot, page.CaptureScreenshotParams{
		Format: page.CaptureScreenshotFormatPng,
	})
	if err != nil || len(res.Data) == 0 {
		return ""
	}
	pngBytes := res.Data
	if r.protected.Load() {
		return ""
	}

	if r.blobs != nil {
		putCtx, putCancel := context.WithTimeout(ports.WithAccount(context.Background(), acctID), r.frameTimeout)
		info, putErr := r.blobs.Put(putCtx, bytes.NewReader(pngBytes), "image/png")
		putCancel()
		if putErr == nil && info.SHA256 != "" {
			return info.SHA256
		}
	}

	sum := sha256.Sum256(pngBytes)
	hexSum := hex.EncodeToString(sum[:])
	rel := "frames/" + hexSum + ".png"
	if dr != nil {
		_ = dr.Mkdir("frames", 0o700)
		if f, openErr := dr.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); openErr == nil {
			_, _ = f.Write(pngBytes)
			_ = f.Close()
		}
	}
	return rel
}

func (r *Recorder) openStorage() (*os.Root, *os.File, string, error) {
	targetDir := r.workDir
	if targetDir == "" && r.baseDir != "" {
		targetDir = filepath.Join(r.baseDir, "recordings", r.sessionID)
	}
	if targetDir == "" {
		return nil, nil, "", nil
	}

	cleaned := filepath.Clean(targetDir)
	if err := os.MkdirAll(cleaned, 0o700); err != nil {
		return nil, nil, "", fmt.Errorf("recorder: create recording dir: %w", err)
	}
	root, err := os.OpenRoot(cleaned)
	if err != nil {
		return nil, nil, "", fmt.Errorf("recorder: open recording root: %w", err)
	}
	ef, err := root.OpenFile("events.jsonl", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = root.Close()
		return nil, nil, "", fmt.Errorf("recorder: open events.jsonl: %w", err)
	}
	return root, ef, filepath.Join(cleaned, "events.jsonl"), nil
}

func (r *Recorder) logEvent(ctx context.Context, outcome string, extra ...slog.Attr) {
	if r.logger == nil {
		return
	}
	r.mu.Lock()
	acctID := r.accountID
	botID := r.botID
	sessionID := r.sessionID
	r.mu.Unlock()

	attrs := make([]any, 0, 5+len(extra))
	attrs = append(attrs,
		slog.String("account_id", acctID),
		slog.String("bot_id", botID),
		slog.String("run_id", sessionID),
		slog.String("outcome", outcome),
		slog.String("session_id", sessionID),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	r.logger.InfoContext(ctx, recorderLogEvent, attrs...)
}

func buildRecorderScript(nonce, controlToken string) string {
	s := strings.ReplaceAll(recorderJSTemplate, "__HUGO_TEACH_NONCE__", nonce)
	return strings.ReplaceAll(s, "__HUGO_TEACH_CONTROL_TOKEN__", controlToken)
}

func generateNonce() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("recorder: generate nonce: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

func resolveAccount(ctx context.Context, configured, sessionAccount string) (string, error) {
	ctxAcct, hasCtx := ports.AccountFromContext(ctx)
	acct := strings.TrimSpace(configured)
	if acct == "" {
		if hasCtx {
			acct = ctxAcct
		} else {
			return "", ports.ErrMissingAccount
		}
	} else if hasCtx && ctxAcct != acct {
		return "", fmt.Errorf("recorder: account %q does not match context account: %w", acct, ports.ErrInvalidInput)
	}
	sessAcct := strings.TrimSpace(sessionAccount)
	if sessAcct != "" && sessAcct != acct {
		// Cross-tenant browser session lookup must return ErrNotFound (404).
		return "", ports.ErrNotFound
	}
	return acct, nil
}

func resolveBotID(configured, sessionBot string) (string, error) {
	bot := strings.TrimSpace(configured)
	sessBot := strings.TrimSpace(sessionBot)
	if bot == "" {
		bot = sessBot
	} else if sessBot != "" && bot != sessBot {
		return "", fmt.Errorf("recorder: bot_id %q does not match browser session bot %q: %w", bot, sessBot, ports.ErrInvalidInput)
	}
	if err := validateSafeID("bot_id", bot); err != nil {
		return "", err
	}
	return bot, nil
}

func validateSafeID(field, raw string) error {
	id := strings.TrimSpace(raw)
	if id == "" {
		return fmt.Errorf("recorder: %s is required: %w", field, ports.ErrInvalidInput)
	}
	if len(id) > maxIDLength {
		return fmt.Errorf("recorder: %s too long: %w", field, ports.ErrInvalidInput)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\\x00") {
		return fmt.Errorf("recorder: invalid %s path component: %w", field, ports.ErrPathEscape)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.'
		if !ok {
			return fmt.Errorf("recorder: %s contains invalid character: %w", field, ports.ErrInvalidInput)
		}
	}
	return nil
}

func isRecordableURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if lower == "about:blank" || strings.HasPrefix(lower, "about:") || strings.HasPrefix(lower, "chrome://") {
		return false
	}
	return true
}

func deriveCallCtx(tabCtx, callerCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	base := tabCtx
	if base == nil {
		base = context.Background()
	}
	var (
		callCtx context.Context
		cancel  context.CancelFunc
	)
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(base, timeout)
	} else {
		callCtx, cancel = context.WithCancel(base)
	}
	if callerCtx == nil || callerCtx == tabCtx {
		return callCtx, cancel
	}
	stop := context.AfterFunc(callerCtx, cancel)
	return callCtx, func() {
		stop()
		cancel()
	}
}
