// Package live implements browser live-view screencast relay, fenced human
// takeover with pointer/keyboard input forwarding, and multi-backend
// ports.LiveViewHandoff negotiation (Ticket: BRW-LIVE, CR-007).
package live

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the structured log event name emitted by BRW-LIVE.
	LogEvent = "brw.brw_live"

	// DefaultMaxFPS is the default screencast relay frame rate cap (10 fps).
	DefaultMaxFPS = 10

	// MaxAllowedFPS is the hard upper bound for relayed screencast frames per second.
	MaxAllowedFPS = 10

	// DefaultScreencastFormat is the default CDP Page.startScreencast image format.
	DefaultScreencastFormat = "jpeg"

	// DefaultScreencastQuality is the default JPEG compression quality [1..100].
	DefaultScreencastQuality = 75

	// DefaultMaxWidth is the default maximum screencast frame width in pixels.
	DefaultMaxWidth = 1280

	// DefaultMaxHeight is the default maximum screencast frame height in pixels.
	DefaultMaxHeight = 720

	// DefaultSubscriberBuffer is the per-viewer frame queue depth.
	DefaultSubscriberBuffer = 2

	// DefaultAckTimeout bounds a single CDP Page.screencastFrameAck call.
	DefaultAckTimeout = 2 * time.Second

	// DefaultStopTimeout bounds CDP Page.stopScreencast during shutdown.
	DefaultStopTimeout = 2 * time.Second

	defaultServiceName = "hugo-cloud"
	tracerScopeName    = "hugo.browser.live"
	meterScopeName     = "hugo.browser.live"
)

var (
	// ErrRelayClosed is returned when operating on a stopped ScreencastRelay.
	ErrRelayClosed = errors.New("live: screencast relay closed")

	// ErrRelayAlreadyRunning is returned if Start is called on an active relay.
	ErrRelayAlreadyRunning = errors.New("live: screencast relay already running")

	// ErrNilSource is returned when constructing a relay or adapter without a source.
	ErrNilSource = errors.New("live: screencast source is required")
)

// RawFrame is a single encoded frame produced by a ScreencastSource before
// rate limiting and fan-out.
type RawFrame struct {
	Data      []byte
	Format    string
	Width     int
	Height    int
	SessionID int64 // CDP screencast frame sessionId for Page.screencastFrameAck.
	At        time.Time
}

// ScreencastParams configures Page.startScreencast on a ScreencastSource.
type ScreencastParams struct {
	Format        string
	Quality       int
	MaxWidth      int
	MaxHeight     int
	EveryNthFrame int
}

// ScreencastSource abstracts the underlying CDP or hugo-boxd frame producer so
// ScreencastRelay can run over a live *session.Session, ports.BoxScreen, or a
// deterministic test double.
type ScreencastSource interface {
	Start(ctx context.Context, params ScreencastParams) (<-chan RawFrame, error)
	Ack(ctx context.Context, frameSessionID int64) error
	Stop(ctx context.Context) error
}

// CDPSource streams frames from a BRW-SESSION browser session using CDP
// Page.startScreencast, Page.screencastFrame, Page.screencastFrameAck, and
// Page.stopScreencast.
type CDPSource struct {
	sess *session.Session

	mu       sync.Mutex
	started  bool
	stopped  bool
	tabCtx   context.Context
	cancel   context.CancelFunc
	stopHook func() bool
	wg       sync.WaitGroup
}

// NewCDPSource wraps sess as a ScreencastSource.
func NewCDPSource(sess *session.Session) (*CDPSource, error) {
	if sess == nil {
		return nil, fmt.Errorf("%w: session is nil", ErrNilSource)
	}
	return &CDPSource{sess: sess}, nil
}

// Start subscribes to Page.screencastFrame events on the active tab and issues
// Page.startScreencast.
func (s *CDPSource) Start(ctx context.Context, params ScreencastParams) (<-chan RawFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.sess.Closed() {
		return nil, ports.ErrBrowserSessionClosed
	}

	s.mu.Lock()
	if s.started && !s.stopped {
		s.mu.Unlock()
		return nil, ErrRelayAlreadyRunning
	}
	tabCtx := s.sess.Context()
	if tabCtx == nil {
		s.mu.Unlock()
		return nil, ports.ErrBrowserSessionClosed
	}

	streamCtx, streamCancel := context.WithCancel(tabCtx)
	stopHook := context.AfterFunc(ctx, streamCancel)

	format := normalizeFormat(params.Format)
	cdpFormat := page.StartScreencastFormatJpeg
	if format == "png" {
		cdpFormat = page.StartScreencastFormatPng
	}
	quality := int64(clampQuality(params.Quality))
	maxWidth := int64(positiveOr(params.MaxWidth, DefaultMaxWidth))
	maxHeight := int64(positiveOr(params.MaxHeight, DefaultMaxHeight))
	everyNth := int64(positiveOr(params.EveryNthFrame, 1))

	// Subscribe before Page.startScreencast so initial paint frames are not lost.
	events := chromedp.Events(streamCtx, page.ScreencastFrame)

	startParams := page.StartScreencastParams{
		Format:        cdpFormat,
		MaxWidth:      maxWidth,
		MaxHeight:     maxHeight,
		EveryNthFrame: everyNth,
	}
	if cdpFormat == page.StartScreencastFormatJpeg {
		startParams.Quality = &quality
	}

	startCallCtx, startCallCancel := context.WithTimeout(streamCtx, 10*time.Second)
	_, err := chromedp.Call(startCallCtx, page.StartScreencast, startParams)
	startCallCancel()
	if err != nil {
		stopHook()
		streamCancel()
		s.mu.Unlock()
		return nil, fmt.Errorf("live: Page.startScreencast: %w", sanitizeErr(err))
	}

	out := make(chan RawFrame, 8)
	s.started = true
	s.stopped = false
	s.tabCtx = tabCtx
	s.cancel = streamCancel
	s.stopHook = stopHook
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		defer close(out)
		for ev, err := range events {
			if err != nil {
				return
			}
			w, h := int(maxWidth), int(maxHeight)
			if ev.Metadata != nil {
				if ev.Metadata.DeviceWidth > 0 {
					w = int(ev.Metadata.DeviceWidth)
				}
				if ev.Metadata.DeviceHeight > 0 {
					h = int(ev.Metadata.DeviceHeight)
				}
			}
			rf := RawFrame{
				Data:      append([]byte(nil), ev.Data...),
				Format:    format,
				Width:     w,
				Height:    h,
				SessionID: ev.SessionID,
				At:        time.Now().UTC(),
			}
			select {
			case out <- rf:
			case <-streamCtx.Done():
				return
			}
		}
	}()

	return out, nil
}

// Ack sends Page.screencastFrameAck so Chromium continues producing frames.
func (s *CDPSource) Ack(ctx context.Context, frameSessionID int64) error {
	if frameSessionID <= 0 {
		return nil
	}
	s.mu.Lock()
	tabCtx := s.tabCtx
	stopped := s.stopped
	s.mu.Unlock()
	if stopped || tabCtx == nil || s.sess.Closed() {
		return nil
	}
	callCtx, cancel := bindContext(tabCtx, ctx)
	defer cancel()
	if _, err := chromedp.Call(callCtx, page.ScreencastFrameAck, page.ScreencastFrameAckParams{
		SessionID: frameSessionID,
	}); err != nil {
		return sanitizeErr(err)
	}
	return nil
}

// Stop issues Page.stopScreencast, cancels the event iterator, and waits for
// the reader goroutine to exit.
func (s *CDPSource) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.started || s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	tabCtx := s.tabCtx
	cancel := s.cancel
	stopHook := s.stopHook
	s.mu.Unlock()

	var stopErr error
	if tabCtx != nil && !s.sess.Closed() {
		callCtx, callCancel := bindContext(tabCtx, ctx)
		if _, err := chromedp.Call(callCtx, page.StopScreencast, cdp.Empty{}); err != nil &&
			!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			stopErr = sanitizeErr(err)
		}
		callCancel()
	}

	if stopHook != nil {
		stopHook()
	}
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	return stopErr
}

// BoxScreenSource adapts ports.BoxScreen (BOX-SCREEN) to ScreencastSource.
type BoxScreenSource struct {
	screen       ports.BoxScreen
	boxSessionID string

	mu      sync.Mutex
	started bool
	stopped bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewBoxScreenSource wraps a hugo-boxd BoxScreen session as a ScreencastSource.
func NewBoxScreenSource(screen ports.BoxScreen, boxSessionID string) (*BoxScreenSource, error) {
	if screen == nil {
		return nil, fmt.Errorf("%w: box screen is nil", ErrNilSource)
	}
	if strings.TrimSpace(boxSessionID) == "" {
		return nil, fmt.Errorf("%w: box session id is required", ports.ErrInvalidInput)
	}
	return &BoxScreenSource{
		screen:       screen,
		boxSessionID: strings.TrimSpace(boxSessionID),
	}, nil
}

// Start streams frames from BoxScreen.Frames.
func (s *BoxScreenSource) Start(ctx context.Context, _ ScreencastParams) (<-chan RawFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.started && !s.stopped {
		s.mu.Unlock()
		return nil, ErrRelayAlreadyRunning
	}
	streamCtx, cancel := context.WithCancel(ctx)
	in := make(chan ports.ScreenFrame, 8)
	out := make(chan RawFrame, 8)
	s.started = true
	s.stopped = false
	s.cancel = cancel
	s.wg.Add(2)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		defer cancel()
		_ = s.screen.Frames(streamCtx, s.boxSessionID, in)
	}()

	go func() {
		defer s.wg.Done()
		defer close(out)
		for {
			select {
			case <-streamCtx.Done():
				return
			case f, ok := <-in:
				if !ok {
					return
				}
				rf := RawFrame{
					Data:   append([]byte(nil), f.Data...),
					Format: f.Format,
					Width:  f.Width,
					Height: f.Height,
					At:     f.At,
				}
				select {
				case out <- rf:
				case <-streamCtx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

// Ack is a no-op for BoxScreenSource because hugo-boxd streams frames without CDP acks.
func (s *BoxScreenSource) Ack(context.Context, int64) error { return nil }

// Stop terminates the BoxScreen frame subscription.
func (s *BoxScreenSource) Stop(context.Context) error {
	s.mu.Lock()
	if !s.started || s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	cancel := s.cancel
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	return nil
}

// ScreencastConfig configures a ScreencastRelay.
type ScreencastConfig struct {
	SessionID        string
	AccountID        string
	BotID            string
	RunID            string
	ComputerID       string
	MaxFPS           int
	Format           string
	Quality          int
	MaxWidth         int
	MaxHeight        int
	SubscriberBuffer int
	AckTimeout       time.Duration
	StopTimeout      time.Duration
	Clock            ports.Clock
	Meter            metric.Meter
	Tracer           trace.Tracer
	Logger           *slog.Logger
}

// ScreencastStats reports runtime counters for a ScreencastRelay.
type ScreencastStats struct {
	FramesReceived  uint64
	FramesRelayed   uint64
	FramesDropped   uint64
	SubscriberCount int
	Running         bool
}

type subscriber struct {
	id       uint64
	ch       chan ports.ScreenFrame
	stopHook func() bool
	closed   bool
}

// ScreencastRelay consumes frames from a ScreencastSource, enforces a frame
// rate cap of at most 10 fps with leading+trailing coalescing, records the
// hugo.browser.frames OTel counter, and fans out frames to concurrent viewers.
type ScreencastRelay struct {
	source        ScreencastSource
	cfg           ScreencastConfig
	maxFPS        int
	minInterval   time.Duration
	clock         ports.Clock
	tracer        trace.Tracer
	logger        *slog.Logger
	framesCounter telemetry.Int64Counter

	framesReceived atomic.Uint64
	framesRelayed  atomic.Uint64
	framesDropped  atomic.Uint64
	frameSeq       atomic.Uint64

	mu       sync.RWMutex
	running  bool
	closed   bool
	cancel   context.CancelFunc
	nextSub  uint64
	subs     map[uint64]*subscriber
	latest   ports.ScreenFrame
	hasFrame bool
	wg       sync.WaitGroup
}

// NewScreencastRelay creates a ScreencastRelay backed by source.
func NewScreencastRelay(source ScreencastSource, cfg ScreencastConfig) (*ScreencastRelay, error) {
	if source == nil {
		return nil, ErrNilSource
	}

	maxFPS := cfg.MaxFPS
	if maxFPS <= 0 {
		maxFPS = DefaultMaxFPS
	}
	if maxFPS > MaxAllowedFPS {
		maxFPS = MaxAllowedFPS
	}

	cfg.Format = normalizeFormat(cfg.Format)
	cfg.Quality = clampQuality(cfg.Quality)
	cfg.MaxWidth = positiveOr(cfg.MaxWidth, DefaultMaxWidth)
	cfg.MaxHeight = positiveOr(cfg.MaxHeight, DefaultMaxHeight)
	cfg.SubscriberBuffer = positiveOr(cfg.SubscriberBuffer, DefaultSubscriberBuffer)
	if cfg.AckTimeout <= 0 {
		cfg.AckTimeout = DefaultAckTimeout
	}
	if cfg.StopTimeout <= 0 {
		cfg.StopTimeout = DefaultStopTimeout
	}
	cfg.SessionID = strings.TrimSpace(cfg.SessionID)
	cfg.AccountID = strings.TrimSpace(cfg.AccountID)
	cfg.BotID = strings.TrimSpace(cfg.BotID)
	cfg.RunID = strings.TrimSpace(cfg.RunID)
	cfg.ComputerID = strings.TrimSpace(cfg.ComputerID)

	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	meter := cfg.Meter
	if meter == nil {
		meter = otel.Meter(meterScopeName)
	}
	framesCounter, err := telemetry.NewBrowserFrames(meter)
	if err != nil {
		return nil, fmt.Errorf("live: register %s counter: %w", telemetry.MetricBrowserFrames, err)
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer(tracerScopeName)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			defaultServiceName,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	return &ScreencastRelay{
		source:        source,
		cfg:           cfg,
		maxFPS:        maxFPS,
		minInterval:   time.Second / time.Duration(maxFPS),
		clock:         clock,
		tracer:        tracer,
		logger:        logger,
		framesCounter: framesCounter,
		subs:          make(map[uint64]*subscriber),
	}, nil
}

// NewScreencastRelayFromSession creates a ScreencastRelay bound to sess via CDPSource.
func NewScreencastRelayFromSession(sess *session.Session, cfg ScreencastConfig) (*ScreencastRelay, error) {
	src, err := NewCDPSource(sess)
	if err != nil {
		return nil, err
	}
	if cfg.SessionID == "" {
		cfg.SessionID = sess.ID()
	}
	if cfg.AccountID == "" {
		cfg.AccountID = sess.AccountID()
	}
	if cfg.BotID == "" {
		cfg.BotID = sess.BotID()
	}
	if cfg.RunID == "" {
		cfg.RunID = sess.RunID()
	}
	if cfg.ComputerID == "" {
		cfg.ComputerID = sess.ComputerID()
	}
	return NewScreencastRelay(src, cfg)
}

// MaxFPS returns the enforced maximum frame rate (always in [1, 10]).
func (r *ScreencastRelay) MaxFPS() int {
	return r.maxFPS
}

// Start begins streaming frames from the source and relaying them to subscribers.
func (r *ScreencastRelay) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkTenant(ctx); err != nil {
		return err
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	ctx, span := r.tracer.Start(ctx, "live.screencast.start",
		trace.WithAttributes(
			attribute.Int("live.max_fps", r.maxFPS),
			attribute.String("live.format", r.cfg.Format),
		),
	)
	defer span.End()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		span.RecordError(ErrRelayClosed)
		span.SetStatus(codes.Error, ErrRelayClosed.Error())
		return ErrRelayClosed
	}
	if r.running {
		r.mu.Unlock()
		span.RecordError(ErrRelayAlreadyRunning)
		span.SetStatus(codes.Error, ErrRelayAlreadyRunning.Error())
		return ErrRelayAlreadyRunning
	}

	// Keep the relay alive across short-lived start request contexts; Stop()
	// (or closure of the underlying browser session) owns cancellation.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	params := ScreencastParams{
		Format:        r.cfg.Format,
		Quality:       r.cfg.Quality,
		MaxWidth:      r.cfg.MaxWidth,
		MaxHeight:     r.cfg.MaxHeight,
		EveryNthFrame: 1,
	}
	rawCh, err := r.source.Start(runCtx, params)
	if err != nil {
		cancel()
		r.mu.Unlock()
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		r.logger.WarnContext(ctx, LogEvent,
			"account_id", r.cfg.AccountID,
			"bot_id", r.cfg.BotID,
			"run_id", r.cfg.RunID,
			"outcome", "screencast_start_failed",
		)
		return err
	}

	r.running = true
	r.cancel = cancel
	r.wg.Add(1)
	r.mu.Unlock()

	r.logger.InfoContext(ctx, LogEvent,
		"account_id", r.cfg.AccountID,
		"bot_id", r.cfg.BotID,
		"run_id", r.cfg.RunID,
		"outcome", "screencast_started",
		"max_fps", r.maxFPS,
		"format", r.cfg.Format,
	)

	go r.pump(runCtx, rawCh)
	return nil
}

// Subscribe attaches a live viewer to receive relayed frames. The returned
// cancel function is idempotent. Unsubscription also occurs automatically if
// ctx is canceled.
func (r *ScreencastRelay) Subscribe(ctx context.Context) (<-chan ports.ScreenFrame, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkTenant(ctx); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, ErrRelayClosed
	}
	r.nextSub++
	id := r.nextSub
	sub := &subscriber{
		id: id,
		ch: make(chan ports.ScreenFrame, r.cfg.SubscriberBuffer),
	}
	r.subs[id] = sub
	r.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			r.removeSubscriber(id)
		})
	}
	stopHook := context.AfterFunc(ctx, unsub)

	r.mu.Lock()
	if cur, ok := r.subs[id]; ok {
		cur.stopHook = stopHook
	} else {
		stopHook()
	}
	r.mu.Unlock()

	return sub.ch, unsub, nil
}

func (r *ScreencastRelay) removeSubscriber(id uint64) {
	r.mu.Lock()
	sub, ok := r.subs[id]
	if !ok {
		r.mu.Unlock()
		return
	}
	delete(r.subs, id)
	stopHook := sub.stopHook
	if !sub.closed {
		sub.closed = true
		close(sub.ch)
	}
	r.mu.Unlock()

	if stopHook != nil {
		stopHook()
	}
}

// Stop halts the screencast relay, calls Page.stopScreencast on the source,
// waits for the relay loop to exit, and closes all subscriber channels.
func (r *ScreencastRelay) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := r.tracer.Start(ctx, "live.screencast.stop")
	defer span.End()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	wasRunning := r.running
	cancel := r.cancel
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	stopCtx, stopCancel := context.WithTimeout(ctx, r.cfg.StopTimeout)
	defer stopCancel()

	var stopErr error
	if wasRunning {
		stopErr = r.source.Stop(stopCtx)
		r.wg.Wait()
	}
	r.closeAllSubscribers()

	r.logger.InfoContext(ctx, LogEvent,
		"account_id", r.cfg.AccountID,
		"bot_id", r.cfg.BotID,
		"run_id", r.cfg.RunID,
		"outcome", "screencast_stopped",
		"frames_relayed", r.framesRelayed.Load(),
		"frames_dropped", r.framesDropped.Load(),
	)
	if stopErr != nil {
		span.RecordError(stopErr)
		span.SetStatus(codes.Error, stopErr.Error())
	}
	return stopErr
}

// LatestFrame returns a defensive copy of the most recently relayed frame.
func (r *ScreencastRelay) LatestFrame() (ports.ScreenFrame, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.hasFrame {
		return ports.ScreenFrame{}, false
	}
	return cloneScreenFrame(r.latest), true
}

// BrowserFrameSource returns a callback matching internal/box/screen's
// BrowserFrameSource signature so hugo-boxd can pull the latest relayed frame.
func (r *ScreencastRelay) BrowserFrameSource() func(ctx context.Context, botID string) ([]byte, string, int, int, error) {
	return func(ctx context.Context, botID string) ([]byte, string, int, int, error) {
		if err := ctx.Err(); err != nil {
			return nil, "", 0, 0, err
		}
		if r.cfg.BotID != "" && botID != "" && botID != r.cfg.BotID {
			return nil, "", 0, 0, ports.ErrNotFound
		}
		frame, ok := r.LatestFrame()
		if !ok {
			return nil, "", 0, 0, ports.ErrNotFound
		}
		return frame.Data, frame.Format, frame.Width, frame.Height, nil
	}
}

// Stats returns a point-in-time snapshot of relay counters.
func (r *ScreencastRelay) Stats() ScreencastStats {
	r.mu.RLock()
	subCount := len(r.subs)
	running := r.running && !r.closed
	r.mu.RUnlock()
	return ScreencastStats{
		FramesReceived:  r.framesReceived.Load(),
		FramesRelayed:   r.framesRelayed.Load(),
		FramesDropped:   r.framesDropped.Load(),
		SubscriberCount: subCount,
		Running:         running,
	}
}

func (r *ScreencastRelay) pump(runCtx context.Context, rawCh <-chan RawFrame) {
	defer r.wg.Done()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
		r.closeAllSubscribers()
	}()

	var (
		lastEmit time.Time
		pending  *RawFrame
		flushCh  <-chan time.Time
	)

	for {
		select {
		case <-runCtx.Done():
			return
		case raw, ok := <-rawCh:
			if !ok {
				return
			}
			r.framesReceived.Add(1)

			// Always ACK CDP frames immediately so Chromium never stalls on
			// MaxFramesInFlight even when intermediate frames are coalesced.
			if raw.SessionID > 0 {
				ackCtx, ackCancel := context.WithTimeout(runCtx, r.cfg.AckTimeout)
				if err := r.source.Ack(ackCtx, raw.SessionID); err != nil &&
					!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
					r.logger.WarnContext(runCtx, LogEvent,
						"account_id", r.cfg.AccountID,
						"bot_id", r.cfg.BotID,
						"run_id", r.cfg.RunID,
						"outcome", "screencast_ack_failed",
					)
				}
				ackCancel()
			}

			if len(raw.Data) == 0 {
				continue
			}

			now := r.clock.Now().UTC()
			if lastEmit.IsZero() || now.Sub(lastEmit) >= r.minInterval {
				r.emit(runCtx, raw, now)
				lastEmit = now
				pending = nil
				flushCh = nil
				continue
			}

			// Within the rate-limit window: coalesce to the newest frame and
			// arm a single trailing-edge flush timer.
			cp := raw
			if pending != nil {
				r.framesDropped.Add(1)
			}
			pending = &cp
			if flushCh == nil {
				remaining := r.minInterval - now.Sub(lastEmit)
				if remaining < 0 {
					remaining = 0
				}
				flushCh = r.clock.After(remaining)
			}

		case <-flushCh:
			flushCh = nil
			if pending == nil {
				continue
			}
			now := r.clock.Now().UTC()
			if !lastEmit.IsZero() && now.Sub(lastEmit) < r.minInterval {
				flushCh = r.clock.After(r.minInterval - now.Sub(lastEmit))
				continue
			}
			frame := *pending
			pending = nil
			r.emit(runCtx, frame, now)
			lastEmit = now
		}
	}
}

func (r *ScreencastRelay) emit(ctx context.Context, raw RawFrame, now time.Time) {
	format := normalizeFormat(raw.Format)
	width := positiveOr(raw.Width, r.cfg.MaxWidth)
	height := positiveOr(raw.Height, r.cfg.MaxHeight)
	seq := r.frameSeq.Add(1)

	frame := ports.ScreenFrame{
		SessionID: r.cfg.SessionID,
		Format:    format,
		Width:     width,
		Height:    height,
		Data:      append([]byte(nil), raw.Data...),
		Seq:       seq,
		At:        now,
	}

	// Record hugo.browser.frames with zero attributes per docs/spec/OBSERVABILITY.md.
	r.framesCounter.Add(ctx, 1)
	r.framesRelayed.Add(1)

	r.mu.Lock()
	r.latest = cloneScreenFrame(frame)
	r.hasFrame = true
	for _, sub := range r.subs {
		if sub.closed {
			continue
		}
		deliverLatest(sub.ch, cloneScreenFrame(frame))
	}
	r.mu.Unlock()
}

func (r *ScreencastRelay) closeAllSubscribers() {
	r.mu.Lock()
	subs := make([]*subscriber, 0, len(r.subs))
	for id, sub := range r.subs {
		delete(r.subs, id)
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
		subs = append(subs, sub)
	}
	r.mu.Unlock()

	for _, sub := range subs {
		if sub.stopHook != nil {
			sub.stopHook()
		}
	}
}

func (r *ScreencastRelay) checkTenant(ctx context.Context) error {
	if r.cfg.AccountID == "" {
		return nil
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if acct != r.cfg.AccountID {
		return ports.ErrNotFound
	}
	return nil
}

func deliverLatest(ch chan ports.ScreenFrame, frame ports.ScreenFrame) {
	select {
	case ch <- frame:
		return
	default:
	}
	// Buffer full: evict oldest frame so a slow viewer never stalls the relay.
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- frame:
	default:
	}
}

func cloneScreenFrame(f ports.ScreenFrame) ports.ScreenFrame {
	cp := f
	if f.Data != nil {
		cp.Data = append([]byte(nil), f.Data...)
	}
	return cp
}

func normalizeFormat(f string) string {
	switch strings.ToLower(strings.TrimSpace(f)) {
	case "png":
		return "png"
	default:
		return DefaultScreencastFormat
	}
}

func clampQuality(q int) int {
	if q <= 0 {
		return DefaultScreencastQuality
	}
	if q > 100 {
		return 100
	}
	return q
}

func positiveOr(v, fallback int) int {
	if v > 0 {
		return v
	}
	return fallback
}

// bindContext returns a context that inherits target values (such as a chromedp
// target) from baseCtx and cancels when either baseCtx or boundCtx cancels.
func bindContext(baseCtx, boundCtx context.Context) (context.Context, context.CancelFunc) {
	if boundCtx == nil {
		return context.WithCancel(baseCtx)
	}
	var (
		derived context.Context
		cancel  context.CancelFunc
	)
	if dl, ok := boundCtx.Deadline(); ok {
		derived, cancel = context.WithDeadline(baseCtx, dl)
	} else {
		derived, cancel = context.WithCancel(baseCtx)
	}
	stop := context.AfterFunc(boundCtx, cancel)
	return derived, func() {
		stop()
		cancel()
	}
}

func sanitizeErr(err error) error {
	if err == nil {
		return nil
	}
	cleaned := telemetry.ScrubString(err.Error(), false)
	if cleaned == err.Error() {
		return err
	}
	return errors.New(cleaned)
}
