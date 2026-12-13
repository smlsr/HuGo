package outbox

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultMaxBatchCount is the maximum number of events uploaded per sync
	// batch (docs/spec/DESIGN.md §6, docs/spec/DOMAIN-FLOWS.md F4).
	DefaultMaxBatchCount = eventlog.DefaultBatchCount // 500

	// DefaultMaxBatchBytes is the maximum serialized payload budget per sync
	// batch (1 MiB, docs/spec/DESIGN.md §6, docs/spec/DOMAIN-FLOWS.md F4).
	DefaultMaxBatchBytes = eventlog.DefaultBatchBytes // 1 << 20

	// DefaultBackoffMin is the lower bound of jittered error backoff.
	DefaultBackoffMin = 1 * time.Second

	// DefaultBackoffMax is the upper bound of jittered error backoff.
	DefaultBackoffMax = 60 * time.Second

	// DefaultPollInterval is the fallback wakeup cadence when waiting for new
	// local events on stores without push subscriptions.
	DefaultPollInterval = 500 * time.Millisecond

	// DefaultIOTimeout bounds individual frame encode/decode operations on a
	// net.Conn sync stream.
	DefaultIOTimeout = 30 * time.Second

	// LogEvent is the canonical structured slog event name for SYNC-OUTBOX.
	LogEvent = "tun.sync_outbox"

	// FrameTypeEvents is the outbound sync frame carrying a batch of bot events.
	FrameTypeEvents = "events"

	// FrameTypeAck is the cloud reply acknowledging the highest contiguous seq.
	FrameTypeAck = "ack"

	// FrameTypeError is an explicit cloud error reply on the sync stream.
	FrameTypeError = "error"
)

var (
	// ErrInvalidAck indicates the cloud returned an invalid or out-of-range ack_seq.
	ErrInvalidAck = errors.New("sync/outbox: invalid ack sequence")

	// ErrAckNotAdvanced indicates the cloud acknowledged a sequence number that
	// did not advance past the outbox's current watermark (e.g. gap or rejection).
	ErrAckNotAdvanced = errors.New("sync/outbox: ack sequence did not advance")

	// ErrUnexpectedFrame indicates the peer sent an unexpected sync frame type.
	ErrUnexpectedFrame = errors.New("sync/outbox: unexpected sync frame type")
)

// StreamError represents an explicit error frame returned by the cloud sync peer.
type StreamError struct {
	Code    string
	Message string
}

// Error implements error without leaking secrets.
func (e *StreamError) Error() string {
	if e == nil {
		return "sync/outbox: remote stream error"
	}
	code := strings.TrimSpace(e.Code)
	msg := telemetry.ScrubString(strings.TrimSpace(e.Message), false)
	if code != "" && msg != "" {
		return fmt.Sprintf("sync/outbox: remote error (%s): %s", code, msg)
	}
	if code != "" {
		return fmt.Sprintf("sync/outbox: remote error (%s)", code)
	}
	if msg != "" {
		return fmt.Sprintf("sync/outbox: remote error: %s", msg)
	}
	return "sync/outbox: remote stream error"
}

// SyncFrame is the newline-delimited JSON wire envelope exchanged over the
// bot-opened yamux sync stream (docs/spec/DESIGN.md §6).
type SyncFrame struct {
	Type      string              `json:"type"`
	DeviceID  string              `json:"device_id,omitempty"`
	AccountID string              `json:"account_id,omitempty"`
	BatchID   string              `json:"batch_id,omitempty"`
	Events    []gen.EventEnvelope `json:"events,omitempty"`
	AckSeq    int64               `json:"ack_seq,omitempty"`
	Code      string              `json:"code,omitempty"`
	Error     string              `json:"error,omitempty"`
}

// EventStore is the local bot event log contract consumed by Outbox.
// *eventlog.Log implements this interface directly.
type EventStore interface {
	EventsAfter(ctx context.Context, afterSeq int64, maxCount int, maxBytes int) ([]gen.EventEnvelope, error)
	MarkAcked(ctx context.Context, ackSeq int64) error
	AckedSeq(ctx context.Context) (int64, error)
}

// EventSubscriber is optionally implemented by EventStore (including
// *eventlog.Log) so Outbox wakes immediately when new events are committed.
type EventSubscriber interface {
	Subscribe(ctx context.Context, f eventlog.Filter) (*eventlog.Subscription, error)
}

// LagRecorder is optionally implemented by EventStore (including *eventlog.Log)
// to refresh hugo.sync.lag_seconds after acknowledgements.
type LagRecorder interface {
	RecordSyncLag(ctx context.Context) (float64, error)
}

// StreamOpener opens a new sync stream (e.g. via tunnel/client Session.OpenStream).
type StreamOpener func(ctx context.Context) (io.ReadWriteCloser, error)

// Config configures an Outbox pump.
type Config struct {
	// Store is the local event log backing the outbox (required).
	Store EventStore

	// AccountID optionally pins the tenant account ID when ctx does not carry one.
	AccountID string

	// DeviceID optionally stamps the publishing device ID on outbound SyncFrames.
	DeviceID string

	// BlobUploader optionally uploads referenced blobs to cloud signed URLs
	// strictly before the citing event batch is sent.
	BlobUploader *BlobUploader

	// MaxBatchCount caps events per outbound batch (default 500).
	MaxBatchCount int

	// MaxBatchBytes caps serialized bytes per outbound batch (default 1 MiB).
	MaxBatchBytes int

	// BackoffMin is the minimum jittered retry delay on error (default 1s).
	BackoffMin time.Duration

	// BackoffMax is the maximum jittered retry delay on error (default 60s).
	BackoffMax time.Duration

	// JitterRand optionally supplies a uniform [0, 1) generator for deterministic
	// backoff testing. Defaults to crypto/rand.
	JitterRand func() float64

	// PollInterval is the fallback wakeup interval while idle (default 500ms).
	PollInterval time.Duration

	// IOTimeout bounds individual net.Conn Read/Write calls (default 30s).
	IOTimeout time.Duration

	// Clock supplies time.Now and After for deterministic testing (default ports.RealClock{}).
	Clock ports.Clock

	// Telemetry supplies HUGO's OTel providers.
	Telemetry *telemetry.Providers

	// Tracer optionally overrides Telemetry.TracerProvider.
	Tracer trace.Tracer

	// Logger receives structured tun.sync_outbox records (never message content
	// or secret material).
	Logger *slog.Logger

	// OnBatchAcked is an optional observer invoked after each acknowledged batch.
	OnBatchAcked func(batchCount int, ackSeq int64)

	// OnError is an optional observer invoked when Run backs off after an error.
	OnError func(err error, attempt int, backoff time.Duration)
}

// Outbox pumps unacked local events from SQLite over the tunnel sync stream in
// bounded batches (500 events or 1 MiB), uploads referenced blobs first, marks
// acknowledged sequences durably, and backs off with jitter on errors.
type Outbox struct {
	store         EventStore
	accountID     string
	deviceID      string
	blobs         *BlobUploader
	maxBatchCount int
	maxBatchBytes int
	backoffMin    time.Duration
	backoffMax    time.Duration
	jitterRand    func() float64
	pollInterval  time.Duration
	ioTimeout     time.Duration
	clock         ports.Clock
	tracer        trace.Tracer
	logger        *slog.Logger
	onBatchAcked  func(batchCount int, ackSeq int64)
	onError       func(err error, attempt int, backoff time.Duration)

	notifyCh chan struct{}

	mu          sync.RWMutex
	acked       int64
	batchesSent atomic.Int64
	eventsSent  atomic.Int64
}

// New validates cfg and constructs an Outbox pump.
func New(cfg Config) (*Outbox, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: event store is required", ports.ErrInvalidInput)
	}

	maxCount := cfg.MaxBatchCount
	if maxCount <= 0 {
		maxCount = DefaultMaxBatchCount
	}
	maxBytes := cfg.MaxBatchBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBatchBytes
	}
	backoffMin := cfg.BackoffMin
	if backoffMin <= 0 {
		backoffMin = DefaultBackoffMin
	}
	backoffMax := cfg.BackoffMax
	if backoffMax <= 0 {
		backoffMax = DefaultBackoffMax
	}
	if backoffMax < backoffMin {
		backoffMax = backoffMin
	}
	jitterRand := cfg.JitterRand
	if jitterRand == nil {
		jitterRand = cryptoRandFloat64
	}
	pollInt := cfg.PollInterval
	if pollInt <= 0 {
		pollInt = DefaultPollInterval
	}
	ioTO := cfg.IOTimeout
	if ioTO <= 0 {
		ioTO = DefaultIOTimeout
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	var tracer trace.Tracer
	switch {
	case cfg.Tracer != nil:
		tracer = cfg.Tracer
	case cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil:
		tracer = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
	default:
		tracer = nooptrace.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}

	logger := cfg.Logger
	if logger == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		} else {
			logger = slog.New(slog.DiscardHandler)
		}
	}

	return &Outbox{
		store:         cfg.Store,
		accountID:     strings.TrimSpace(cfg.AccountID),
		deviceID:      strings.TrimSpace(cfg.DeviceID),
		blobs:         cfg.BlobUploader,
		maxBatchCount: maxCount,
		maxBatchBytes: maxBytes,
		backoffMin:    backoffMin,
		backoffMax:    backoffMax,
		jitterRand:    jitterRand,
		pollInterval:  pollInt,
		ioTimeout:     ioTO,
		clock:         clk,
		tracer:        tracer,
		logger:        logger,
		onBatchAcked:  cfg.OnBatchAcked,
		onError:       cfg.OnError,
		notifyCh:      make(chan struct{}, 1),
	}, nil
}

// Notify wakes an idle Pump immediately to check for newly appended events.
func (o *Outbox) Notify() {
	if o == nil {
		return
	}
	select {
	case o.notifyCh <- struct{}{}:
	default:
	}
}

// AckedSeq returns the highest sequence number acknowledged so far by this Outbox.
func (o *Outbox) AckedSeq() int64 {
	if o == nil {
		return 0
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.acked
}

// BatchesSent returns the total number of acknowledged batches sent by this Outbox.
func (o *Outbox) BatchesSent() int64 {
	if o == nil {
		return 0
	}
	return o.batchesSent.Load()
}

// EventsSent returns the total number of acknowledged events sent by this Outbox.
func (o *Outbox) EventsSent() int64 {
	if o == nil {
		return 0
	}
	return o.eventsSent.Load()
}

// Drain pumps all currently pending unacked events in bounded batches over
// stream until no unacked events remain, returning the latest acknowledged seq.
func (o *Outbox) Drain(ctx context.Context, stream io.ReadWriter) (int64, error) {
	if o == nil {
		return 0, fmt.Errorf("%w: outbox is nil", ports.ErrInvalidInput)
	}
	if stream == nil {
		return 0, fmt.Errorf("%w: sync stream is nil", ports.ErrInvalidInput)
	}
	ctx, accountID, err := o.resolveAccountCtx(ctx)
	if err != nil {
		return 0, err
	}

	acked, err := o.store.AckedSeq(ctx)
	if err != nil {
		return 0, fmt.Errorf("sync/outbox: load acked seq: %w", err)
	}
	o.setAcked(acked)

	enc := json.NewEncoder(stream)
	dec := json.NewDecoder(stream)

	for {
		if err := ctx.Err(); err != nil {
			return o.AckedSeq(), err
		}
		progressed, newAcked, err := o.sendNextBatch(ctx, accountID, stream, enc, dec, acked)
		if err != nil {
			return acked, err
		}
		if !progressed {
			return acked, nil
		}
		acked = newAcked
	}
}

// Pump continuously drains pending unacked events over stream and waits for
// new local events until ctx is cancelled or stream returns an error.
func (o *Outbox) Pump(ctx context.Context, stream io.ReadWriter) error {
	if o == nil {
		return fmt.Errorf("%w: outbox is nil", ports.ErrInvalidInput)
	}
	if stream == nil {
		return fmt.Errorf("%w: sync stream is nil", ports.ErrInvalidInput)
	}
	ctx, accountID, err := o.resolveAccountCtx(ctx)
	if err != nil {
		return err
	}

	acked, err := o.store.AckedSeq(ctx)
	if err != nil {
		return fmt.Errorf("sync/outbox: load acked seq: %w", err)
	}
	o.setAcked(acked)

	var sub *eventlog.Subscription
	if subber, ok := o.store.(EventSubscriber); ok {
		if s, subErr := subber.Subscribe(ctx, eventlog.Filter{SinceSeq: acked}); subErr == nil {
			sub = s
			defer func() {
				if sub != nil {
					_ = sub.Close()
				}
			}()
		}
	}

	enc := json.NewEncoder(stream)
	dec := json.NewDecoder(stream)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		progressed, newAcked, err := o.sendNextBatch(ctx, accountID, stream, enc, dec, acked)
		if err != nil {
			return err
		}
		if progressed {
			acked = newAcked
			continue
		}
		if err := o.waitForNew(ctx, &sub, acked); err != nil {
			return err
		}
	}
}

// Run maintains the outbox pump across stream drops and transient errors,
// opening a fresh stream via opener and applying jittered exponential backoff
// (`BackoffMin`..`BackoffMax`) on error until ctx is cancelled.
func (o *Outbox) Run(ctx context.Context, opener StreamOpener) error {
	if o == nil {
		return fmt.Errorf("%w: outbox is nil", ports.ErrInvalidInput)
	}
	if opener == nil {
		return fmt.Errorf("%w: stream opener is required", ports.ErrInvalidInput)
	}
	ctx, accountID, err := o.resolveAccountCtx(ctx)
	if err != nil {
		return err
	}

	attempt := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		beforeBatches := o.batchesSent.Load()
		stream, openErr := opener(ctx)
		var runErr error
		if openErr != nil {
			runErr = openErr
		} else {
			runErr = o.Pump(ctx, stream)
			_ = stream.Close()
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		if o.batchesSent.Load() > beforeBatches {
			attempt = 0
		}

		delay := BackoffDelay(attempt, o.backoffMin, o.backoffMax, o.jitterRand)
		o.logger.WarnContext(ctx, LogEvent,
			slog.String("account_id", accountID),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "backoff"),
			slog.Int("attempt", attempt+1),
			slog.Int64("backoff_ms", delay.Milliseconds()),
		)
		if o.onError != nil {
			o.onError(runErr, attempt+1, delay)
		}
		attempt++

		select {
		case <-o.clock.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type sessionDeviceIDKey struct{}

func withSessionDeviceID(ctx context.Context, deviceID string) context.Context {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sessionDeviceIDKey{}, id)
}

func sessionDeviceIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(sessionDeviceIDKey{}).(string)
	return strings.TrimSpace(id)
}

// RunOnSession runs the outbox loop over a connected tunnel/client.Session,
// opening a bot-initiated yamux stream for each attempt until ctx is cancelled.
// The authenticated session's DeviceID overrides local placeholder device IDs
// (such as eventlog.DefaultDeviceID) on outbound sync frames and envelopes.
func (o *Outbox) RunOnSession(ctx context.Context, sess *tunnelclient.Session) error {
	if sess == nil {
		return fmt.Errorf("%w: tunnel session is nil", ports.ErrInvalidInput)
	}
	info := sess.Info()
	if info.AccountID != "" {
		if _, hasAcct := ports.AccountFromContext(ctx); !hasAcct {
			ctx = ports.WithAccount(ctx, info.AccountID)
		}
	}
	if devID := strings.TrimSpace(info.DeviceID); devID != "" {
		ctx = withSessionDeviceID(ctx, devID)
	}
	return o.Run(ctx, func(openCtx context.Context) (io.ReadWriteCloser, error) {
		if err := openCtx.Err(); err != nil {
			return nil, err
		}
		return sess.OpenStream()
	})
}

func (o *Outbox) sendNextBatch(
	ctx context.Context,
	accountID string,
	stream io.ReadWriter,
	enc *json.Encoder,
	dec *json.Decoder,
	acked int64,
) (bool, int64, error) {
	batch, err := o.store.EventsAfter(ctx, acked, o.maxBatchCount, o.maxBatchBytes)
	if err != nil {
		return false, acked, fmt.Errorf("sync/outbox: read events after %d: %w", acked, err)
	}
	if len(batch) == 0 {
		return false, acked, nil
	}

	batch = boundBatch(batch, o.maxBatchCount, o.maxBatchBytes)

	batchCtx, span := o.tracer.Start(ctx, "sync.outbox.batch",
		trace.WithAttributes(attribute.Int("batch.events", len(batch))),
	)
	defer span.End()

	// Upload every referenced blob to its signed URL strictly BEFORE sending
	// the event batch that cites it.
	if o.blobs != nil {
		uploadedBlobs, blobErr := o.blobs.EnsureBatchBlobs(batchCtx, batch)
		if blobErr != nil {
			span.RecordError(blobErr)
			span.SetStatus(codes.Error, "blob_upload_failed")
			return false, acked, blobErr
		}
		if uploadedBlobs > 0 {
			span.SetAttributes(attribute.Int("batch.blobs_uploaded", uploadedBlobs))
		}
	}

	deviceID := o.effectiveDeviceID(batchCtx, batch)
	outEvents := make([]gen.EventEnvelope, len(batch))
	copy(outEvents, batch)
	if deviceID != "" && deviceID != eventlog.DefaultDeviceID {
		for i := range outEvents {
			evDev := strings.TrimSpace(outEvents[i].DeviceID)
			if evDev == "" || evDev == eventlog.DefaultDeviceID {
				outEvents[i].DeviceID = deviceID
			}
		}
	}

	maxSentSeq := outEvents[len(outEvents)-1].Seq
	frame := SyncFrame{
		Type:      FrameTypeEvents,
		DeviceID:  deviceID,
		AccountID: accountID,
		BatchID:   fmt.Sprintf("%s:%d-%d", deviceID, outEvents[0].Seq, maxSentSeq),
		Events:    outEvents,
	}

	if err := o.withStreamDeadline(batchCtx, stream, func() error {
		return enc.Encode(frame)
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "encode_failed")
		return false, acked, fmt.Errorf("sync/outbox: send batch: %w", err)
	}

	var ack SyncFrame
	if err := o.withStreamDeadline(batchCtx, stream, func() error {
		return dec.Decode(&ack)
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "decode_ack_failed")
		return false, acked, fmt.Errorf("sync/outbox: read ack: %w", err)
	}

	if ack.Type == FrameTypeError || strings.TrimSpace(ack.Error) != "" {
		sErr := &StreamError{Code: ack.Code, Message: ack.Error}
		span.RecordError(sErr)
		span.SetStatus(codes.Error, "remote_error")
		return false, acked, sErr
	}
	if ack.Type != "" && ack.Type != FrameTypeAck {
		uErr := fmt.Errorf("%w: got %q, want %q", ErrUnexpectedFrame, ack.Type, FrameTypeAck)
		span.RecordError(uErr)
		span.SetStatus(codes.Error, "unexpected_frame")
		return false, acked, uErr
	}
	if ack.AckSeq < 0 || ack.AckSeq > maxSentSeq {
		iErr := fmt.Errorf("%w: ack_seq=%d outside [0, %d]", ErrInvalidAck, ack.AckSeq, maxSentSeq)
		span.RecordError(iErr)
		span.SetStatus(codes.Error, "invalid_ack")
		return false, acked, iErr
	}
	if ack.AckSeq <= acked {
		nErr := fmt.Errorf("%w: ack_seq=%d did not advance past %d", ErrAckNotAdvanced, ack.AckSeq, acked)
		span.RecordError(nErr)
		span.SetStatus(codes.Error, "ack_not_advanced")
		return false, acked, nErr
	}

	if err := o.store.MarkAcked(batchCtx, ack.AckSeq); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "mark_acked_failed")
		return false, acked, fmt.Errorf("sync/outbox: mark acked up to %d: %w", ack.AckSeq, err)
	}

	ackedCount := 0
	for _, ev := range outEvents {
		if ev.Seq > acked && ev.Seq <= ack.AckSeq {
			ackedCount++
		}
	}

	o.setAcked(ack.AckSeq)
	o.batchesSent.Add(1)
	o.eventsSent.Add(int64(ackedCount))

	if rec, ok := o.store.(LagRecorder); ok {
		_, _ = rec.RecordSyncLag(context.WithoutCancel(batchCtx))
	}

	o.logger.InfoContext(batchCtx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", outEvents[0].BotID),
		slog.String("run_id", outEvents[0].RunID),
		slog.String("outcome", "batch_acked"),
		slog.Int("batch_size", ackedCount),
		slog.Int("sent_count", len(outEvents)),
		slog.Int64("ack_seq", ack.AckSeq),
	)

	if o.onBatchAcked != nil {
		o.onBatchAcked(ackedCount, ack.AckSeq)
	}
	return true, ack.AckSeq, nil
}

func (o *Outbox) effectiveDeviceID(ctx context.Context, batch []gen.EventEnvelope) string {
	if sessDev := sessionDeviceIDFromContext(ctx); sessDev != "" {
		return sessDev
	}
	if o.deviceID != "" {
		return o.deviceID
	}
	if len(batch) > 0 {
		return strings.TrimSpace(batch[0].DeviceID)
	}
	return ""
}

func (o *Outbox) withStreamDeadline(ctx context.Context, stream io.ReadWriter, fn func() error) error {
	conn, isConn := stream.(net.Conn)
	if !isConn {
		return fn()
	}

	if o.ioTimeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(o.ioTimeout))
		defer func() { _ = conn.SetDeadline(time.Time{}) }()
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	err := fn()
	close(done)
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (o *Outbox) waitForNew(ctx context.Context, sub **eventlog.Subscription, acked int64) error {
	if sub != nil && *sub != nil {
		ch := (*sub).Events()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-ch:
			if !ok {
				*sub = nil
				if subber, ok := o.store.(EventSubscriber); ok {
					if s, err := subber.Subscribe(ctx, eventlog.Filter{SinceSeq: acked}); err == nil {
						*sub = s
					}
				}
				return nil
			}
			// Drain any additional queued wakeups non-blockingly.
			for {
				select {
				case _, ok := <-ch:
					if !ok {
						*sub = nil
						return nil
					}
				default:
					return nil
				}
			}
		case <-o.notifyCh:
			return nil
		case <-o.clock.After(o.pollInterval):
			return nil
		}
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-o.notifyCh:
		return nil
	case <-o.clock.After(o.pollInterval):
		return nil
	}
}

func (o *Outbox) resolveAccountCtx(ctx context.Context) (context.Context, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if acct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(acct) != "" {
		if o.accountID != "" && acct != o.accountID {
			return ctx, "", fmt.Errorf("%w: outbox account mismatch", ports.ErrInvalidInput)
		}
		return ctx, acct, nil
	}
	if o.accountID != "" {
		return ports.WithAccount(ctx, o.accountID), o.accountID, nil
	}
	return ctx, "", ports.ErrMissingAccount
}

func (o *Outbox) setAcked(seq int64) {
	o.mu.Lock()
	if seq > o.acked {
		o.acked = seq
	}
	o.mu.Unlock()
}

// boundBatch defensively enforces maxCount and maxBytes even when backed by a
// custom EventStore implementation. Always keeps at least one event so a single
// oversized event never stalls the outbox.
func boundBatch(batch []gen.EventEnvelope, maxCount, maxBytes int) []gen.EventEnvelope {
	if len(batch) <= 1 {
		return batch
	}
	if maxCount > 0 && len(batch) > maxCount {
		batch = batch[:maxCount]
	}
	if maxBytes <= 0 {
		return batch
	}
	total := 0
	for i, env := range batch {
		encoded, err := json.Marshal(env)
		size := len(encoded)
		if err != nil {
			size = len(env.Data) + 128
		}
		if i > 0 && total+size > maxBytes {
			return batch[:i]
		}
		total += size
	}
	return batch
}

// BackoffDelay computes jittered exponential backoff strictly clamped to
// [minDelay, maxDelay] (1 s .. 60 s by default).
func BackoffDelay(attempt int, minDelay, maxDelay time.Duration, randFloat func() float64) time.Duration {
	if minDelay <= 0 {
		minDelay = DefaultBackoffMin
	}
	if maxDelay <= 0 {
		maxDelay = DefaultBackoffMax
	}
	if maxDelay < minDelay {
		maxDelay = minDelay
	}
	if attempt < 0 {
		attempt = 0
	}

	exp := minDelay
	for i := 0; i < attempt && exp < maxDelay; i++ {
		if exp > maxDelay/2 {
			exp = maxDelay
			break
		}
		exp *= 2
	}
	if exp > maxDelay {
		exp = maxDelay
	}

	r := 0.5
	if randFloat != nil {
		r = randFloat()
		if r < 0 {
			r = 0
		} else if r >= 1 {
			r = 0.999999999
		}
	}

	jittered := time.Duration(float64(exp) * (0.75 + 0.5*r))
	if jittered < minDelay {
		jittered = minDelay
	}
	if jittered > maxDelay {
		jittered = maxDelay
	}
	return jittered
}

func cryptoRandFloat64() float64 {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0.5
	}
	v := binary.BigEndian.Uint64(buf[:]) >> 11
	return float64(v) / (1 << 53)
}

// --- hugod composition-root wiring (cmd/hugod/wire.go) ---

var (
	wiredOutboxesMu sync.RWMutex
	wiredOutboxes   = make(map[*app.App]*Outbox)
)

// FromApp returns the Outbox wired onto hugod's App, or nil if unlinked.
func FromApp(a *app.App) *Outbox {
	if a == nil {
		return nil
	}
	wiredOutboxesMu.RLock()
	defer wiredOutboxesMu.RUnlock()
	return wiredOutboxes[a]
}

// Wire attaches the event outbox pump to hugod's App composition root
// (cmd/hugod/wire.go). When eventlog or tunnel/client is not active (e.g.
// unlinked local desktop mode), Wire returns nil cleanly.
func Wire(a *app.App) error {
	if a == nil {
		return nil
	}
	log := eventlog.FromApp(a)
	tc := tunnelclient.FromApp(a)
	if log == nil || tc == nil {
		return nil
	}

	var (
		blobUploader *BlobUploader
		localSource  LocalBlobSource
		ownedClients []interface{ CloseIdleConnections() }
	)
	if a.Blobs != nil {
		localSource = a.Blobs
	} else if dir := strings.TrimSpace(a.Config.DataDir); dir != "" {
		localSource = NewDirBlobSource(filepath.Join(dir, "blobs"))
	}

	cloudBaseURL, credential := resolveCloudSyncConfig(a)
	if localSource != nil && cloudBaseURL != "" {
		env := firstNonEmpty(a.Config.Env, os.Getenv("HUGO_ENV"))
		signerHTTP := newCloudHTTPClient(env, 30*time.Second)
		uploadHTTP := newCloudHTTPClient(env, DefaultBlobUploadTimeout)
		ownedClients = append(ownedClients, signerHTTP, uploadHTTP)

		signer, signerErr := NewHTTPSignedURLClient(cloudBaseURL, credential, signerHTTP)
		if signerErr != nil {
			signerHTTP.CloseIdleConnections()
			uploadHTTP.CloseIdleConnections()
			return fmt.Errorf("sync/outbox wire: signed URL client: %w", signerErr)
		}

		var tracer trace.Tracer
		if a.Telemetry != nil && a.Telemetry.TracerProvider != nil {
			tracer = a.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		bu, buErr := NewBlobUploader(BlobUploaderConfig{
			Local:      localSource,
			Signer:     signer,
			HTTPClient: uploadHTTP,
			Tracer:     tracer,
			Logger:     a.Logger,
		})
		if buErr != nil {
			signerHTTP.CloseIdleConnections()
			uploadHTTP.CloseIdleConnections()
			return fmt.Errorf("sync/outbox wire: blob uploader: %w", buErr)
		}
		blobUploader = bu
	}

	ob, err := New(Config{
		Store:        log,
		DeviceID:     strings.TrimSpace(tc.Status().DeviceID),
		BlobUploader: blobUploader,
		Clock:        a.Clock,
		Telemetry:    a.Telemetry,
		Logger:       a.Logger,
	})
	if err != nil {
		for _, cl := range ownedClients {
			cl.CloseIdleConnections()
		}
		return fmt.Errorf("sync/outbox wire: %w", err)
	}

	wiredOutboxesMu.Lock()
	wiredOutboxes[a] = ob
	wiredOutboxesMu.Unlock()

	tc.OnConnected(func(sessCtx context.Context, sess *tunnelclient.Session) {
		_ = ob.RunOnSession(sessCtx, sess)
	})

	a.AddCloseHook(func(_ context.Context) error {
		wiredOutboxesMu.Lock()
		delete(wiredOutboxes, a)
		wiredOutboxesMu.Unlock()
		for _, cl := range ownedClients {
			cl.CloseIdleConnections()
		}
		return nil
	})
	return nil
}
