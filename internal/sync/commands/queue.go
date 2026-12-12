package commands

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// RepoNameQueue is the repository registry key used by WireCloud on
	// hugo-cloud's App.Repos.
	RepoNameQueue = "sync.commands.queue"
)

// CommandStore is the cloud-side durable storage contract used by Queue.
// Production wires DeviceCommandStore (wrapping internal/store/devices); tests
// may use either DeviceCommandStore or MemoryStore.
type CommandStore interface {
	Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error)
	GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error)
	UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error)
	ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error)
}

// DeviceCommandStore adapts *devices.CommandRepo to CommandStore without
// leaking GORM into internal/sync/commands.
type DeviceCommandStore struct {
	repo *devices.CommandRepo
}

// NewDeviceCommandStore wraps a DB-DEVICES CommandRepo.
func NewDeviceCommandStore(repo *devices.CommandRepo) *DeviceCommandStore {
	return &DeviceCommandStore{repo: repo}
}

func (s *DeviceCommandStore) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if s == nil || s.repo == nil {
		return ports.Command{}, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	cmd, err := s.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

func (s *DeviceCommandStore) GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	if s == nil || s.repo == nil {
		return ports.Command{}, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	cmd, err := s.repo.GetByCSeq(ctx, deviceID, cseq)
	if err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

func (s *DeviceCommandStore) UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error) {
	if s == nil || s.repo == nil {
		return ports.Command{}, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	var resPtr *devices.JSONB
	if len(result) > 0 {
		jb := devices.JSONB(cloneRawMessage(result))
		resPtr = &jb
	}
	cmd, err := s.repo.UpdateStatus(ctx, deviceID, cseq, string(status), resPtr)
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			return ports.Command{}, fmt.Errorf("%w: %v", ErrCommandFinal, err)
		}
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

func (s *DeviceCommandStore) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("%w: device command repo is nil", ports.ErrInvalidInput)
	}
	rows, err := s.repo.ListUnacked(ctx, deviceID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ports.Command, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ToPortCommand())
	}
	return out, nil
}

type deviceKey struct {
	accountID string
	deviceID  string
}

// MemoryStore is a thread-safe, tenant-isolated in-memory CommandStore that
// enforces the same monotonic cseq allocation and terminal-status invariants as
// DeviceCommandStore.
type MemoryStore struct {
	mu    sync.RWMutex
	clock ports.Clock
	seqs  map[deviceKey]int64
	cmds  map[deviceKey][]ports.Command
}

// NewMemoryStore constructs an in-memory CommandStore.
func NewMemoryStore(clock ports.Clock) *MemoryStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryStore{
		clock: clock,
		seqs:  make(map[deviceKey]int64),
		cmds:  make(map[deviceKey][]ports.Command),
	}
}

func (m *MemoryStore) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	cmdType = strings.TrimSpace(cmdType)
	if deviceID == "" || cmdType == "" {
		return ports.Command{}, fmt.Errorf("%w: device_id and command type are required", ports.ErrInvalidInput)
	}
	normPayload, err := normalizeJSONPayload(payload)
	if err != nil {
		return ports.Command{}, err
	}

	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seqs[key]++
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      m.seqs[key],
		AccountID: accountID,
		Type:      cmdType,
		Payload:   normPayload,
		Status:    ports.CommandStatusPending,
		CreatedAt: m.clock.Now().UTC(),
	}
	m.cmds[key] = append(m.cmds[key], clonePortCommand(cmd))
	return clonePortCommand(cmd), nil
}

func (m *MemoryStore) GetByCSeq(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || cseq <= 0 {
		return ports.Command{}, fmt.Errorf("%w: device_id and positive cseq are required", ports.ErrInvalidInput)
	}
	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, cmd := range m.cmds[key] {
		if cmd.CSeq == cseq {
			return clonePortCommand(cmd), nil
		}
	}
	return ports.Command{}, ports.ErrNotFound
}

func (m *MemoryStore) UpdateStatus(ctx context.Context, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) (ports.Command, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || cseq <= 0 {
		return ports.Command{}, fmt.Errorf("%w: device_id and positive cseq are required", ports.ErrInvalidInput)
	}
	switch status {
	case ports.CommandStatusPending, ports.CommandStatusDelivered, ports.CommandStatusApplied, ports.CommandStatusRejected:
	default:
		return ports.Command{}, fmt.Errorf("%w: invalid command status %q", ports.ErrInvalidInput, status)
	}

	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.cmds[key]
	for i := range list {
		if list[i].CSeq != cseq {
			continue
		}
		cur := list[i].Status
		if isTerminalStatus(cur) {
			return ports.Command{}, ErrCommandFinal
		}
		if cur == ports.CommandStatusDelivered && status == ports.CommandStatusPending {
			return ports.Command{}, fmt.Errorf("%w: cannot transition delivered command back to pending", ports.ErrConflict)
		}
		list[i].Status = status
		if len(result) > 0 {
			list[i].Result = cloneRawMessage(result)
		}
		m.cmds[key] = list
		return clonePortCommand(list[i]), nil
	}
	return ports.Command{}, ports.ErrNotFound
}

func (m *MemoryStore) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	if limit <= 0 || limit > ports.MaxPageLimit {
		limit = DefaultDrainBatchSize
	}

	key := deviceKey{accountID: accountID, deviceID: deviceID}
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.cmds[key]
	out := make([]ports.Command, 0, len(list))
	for _, cmd := range list {
		if cmd.Status == ports.CommandStatusPending || cmd.Status == ports.CommandStatusDelivered {
			out = append(out, clonePortCommand(cmd))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CSeq < out[j].CSeq })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func clonePortCommand(c ports.Command) ports.Command {
	c.Payload = cloneRawMessage(c.Payload)
	c.Result = cloneRawMessage(c.Result)
	return c
}

// QueueConfig configures a cloud-side command Queue.
type QueueConfig struct {
	Store          CommandStore
	Bus            ports.Bus
	Clock          ports.Clock
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
	DrainBatchSize int
	MaxFrameBytes  int64
	// OnAck is an optional callback invoked after a command transitions to
	// applied or rejected. It is not called for idempotent duplicate acks.
	OnAck func(ctx context.Context, cmd ports.Command, ack CommandAck)
}

type activeDeviceStream struct {
	cancel context.CancelFunc
	notify chan struct{}
}

// Queue is the cloud-side command queue implementing ports.Commands. It assigns
// per-device monotonic cseq values, drains unacked commands over connected sync
// streams in ascending cseq order, and enforces that applied and rejected
// terminal states are final and never retried.
type Queue struct {
	store          CommandStore
	bus            ports.Bus
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer
	drainBatchSize int
	maxFrameBytes  int64
	onAck          func(ctx context.Context, cmd ports.Command, ack CommandAck)

	mu      sync.Mutex
	streams map[deviceKey]*activeDeviceStream
}

var _ ports.Commands = (*Queue)(nil)

// NewQueue constructs a cloud-side command Queue.
func NewQueue(cfg QueueConfig) (*Queue, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: queue store is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = tracenoop.NewTracerProvider()
	}
	batchSize := cfg.DrainBatchSize
	if batchSize <= 0 || batchSize > ports.MaxPageLimit {
		batchSize = DefaultDrainBatchSize
	}
	maxFrame := cfg.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrameBytes
	}

	return &Queue{
		store:          cfg.Store,
		bus:            cfg.Bus,
		clock:          clk,
		logger:         logger,
		tracer:         tp.Tracer("hugo/internal/sync/commands/queue"),
		drainBatchSize: batchSize,
		maxFrameBytes:  maxFrame,
		onAck:          cfg.OnAck,
		streams:        make(map[deviceKey]*activeDeviceStream),
	}, nil
}

// Enqueue persists a new pending command for deviceID with the next monotonic
// per-device cseq and wakes any active sync stream for that device.
func (q *Queue) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	cmdType = strings.TrimSpace(cmdType)
	if deviceID == "" || cmdType == "" {
		return ports.Command{}, fmt.Errorf("%w: device_id and command type are required", ports.ErrInvalidInput)
	}
	normPayload, err := normalizeJSONPayload(payload)
	if err != nil {
		return ports.Command{}, err
	}

	ctx, span := q.tracer.Start(ctx, "sync.commands.enqueue",
		trace.WithAttributes(attribute.String("command.type", cmdType)))
	defer span.End()

	cmd, err := q.store.Enqueue(ctx, deviceID, cmdType, normPayload)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "enqueue failed")
		logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, cmdType, "enqueue_error")
		return ports.Command{}, err
	}

	q.notifyDevice(accountID, deviceID)
	q.publishEnqueuedHint(ctx, EnqueuedHint{
		AccountID: accountID,
		DeviceID:  deviceID,
		CSeq:      cmd.CSeq,
	})

	logCommandEvent(ctx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, cmd.CSeq, cmd.Type, "enqueued")
	return cmd, nil
}

// Get fetches a single command by (deviceID, cseq) within the caller's tenant.
func (q *Queue) Get(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return q.store.GetByCSeq(ctx, strings.TrimSpace(deviceID), cseq)
}

// ListUnacked returns all pending or delivered commands for deviceID ordered by
// ascending cseq. Applied and rejected commands are never returned.
func (q *Queue) ListUnacked(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 || limit > ports.MaxPageLimit {
		limit = q.drainBatchSize
	}
	return q.store.ListUnacked(ctx, strings.TrimSpace(deviceID), limit)
}

// HasActiveStream reports whether a sync stream is currently registered for
// (accountID, deviceID).
func (q *Queue) HasActiveStream(accountID, deviceID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.streams[deviceKey{accountID: accountID, deviceID: deviceID}]
	return ok
}

// HandleAck processes one bot acknowledgment for (accountID, deviceID).
//
// Invariants enforced:
//   - Only terminal statuses (applied, rejected) are accepted.
//   - Rejected commands MUST carry a non-empty reason and are final.
//   - Duplicate acks with the same terminal status are idempotent no-ops.
//   - Conflicting acks against an already terminal command return ErrCommandFinal.
func (q *Queue) HandleAck(ctx context.Context, accountID, deviceID string, ack CommandAck) (ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" {
		return ports.Command{}, ports.ErrMissingAccount
	}
	if deviceID == "" || ack.CSeq <= 0 {
		return ports.Command{}, fmt.Errorf("%w: device_id and positive cseq are required", ports.ErrInvalidInput)
	}
	if ack.DeviceID != "" && strings.TrimSpace(ack.DeviceID) != deviceID {
		return ports.Command{}, fmt.Errorf("%w: ack device_id mismatch", ports.ErrInvalidInput)
	}
	if ack.AccountID != "" && strings.TrimSpace(ack.AccountID) != accountID {
		return ports.Command{}, fmt.Errorf("%w: ack account_id mismatch", ports.ErrInvalidInput)
	}
	if !isTerminalStatus(ack.Status) {
		return ports.Command{}, fmt.Errorf("%w: ack status must be applied or rejected", ports.ErrInvalidInput)
	}
	reason := strings.TrimSpace(ack.Reason)
	if ack.Status == ports.CommandStatusRejected && reason == "" {
		return ports.Command{}, fmt.Errorf("%w: rejected command ack requires a reason", ports.ErrInvalidInput)
	}
	data, err := normalizeOptionalJSON(ack.Data)
	if err != nil {
		return ports.Command{}, err
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	acctCtx, span := q.tracer.Start(acctCtx, "sync.commands.ack",
		trace.WithAttributes(attribute.String("command.status", string(ack.Status))))
	defer span.End()

	existing, err := q.store.GetByCSeq(acctCtx, deviceID, ack.CSeq)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "ack lookup failed")
		return ports.Command{}, err
	}

	if isTerminalStatus(existing.Status) {
		if existing.Status == ack.Status {
			logCommandEvent(acctCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, existing.CSeq, existing.Type, "ack_duplicate")
			return existing, nil
		}
		logCommandEvent(acctCtx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, existing.CSeq, existing.Type, "ack_conflict_final")
		return ports.Command{}, ErrCommandFinal
	}

	appliedAt := ack.AppliedAt.UTC()
	if appliedAt.IsZero() {
		appliedAt = q.clock.Now().UTC()
	}
	resultDoc := CommandResultPayload{
		Status:    ack.Status,
		Reason:    reason,
		Data:      data,
		AppliedAt: appliedAt,
	}
	resultBytes, err := json.Marshal(resultDoc)
	if err != nil {
		return ports.Command{}, fmt.Errorf("sync/commands: marshal command result: %w", err)
	}

	updated, err := q.store.UpdateStatus(acctCtx, deviceID, ack.CSeq, ack.Status, resultBytes)
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			// Handle concurrent duplicate ack cleanly while keeping conflicting
			// terminal transitions strictly rejected.
			reRead, getErr := q.store.GetByCSeq(acctCtx, deviceID, ack.CSeq)
			if getErr == nil && isTerminalStatus(reRead.Status) {
				if reRead.Status == ack.Status {
					logCommandEvent(acctCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, reRead.CSeq, reRead.Type, "ack_duplicate")
					return reRead, nil
				}
				return ports.Command{}, ErrCommandFinal
			}
			return ports.Command{}, ErrCommandFinal
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "ack persist failed")
		return ports.Command{}, err
	}

	outcome := "acked_applied"
	if ack.Status == ports.CommandStatusRejected {
		outcome = "acked_rejected"
	}
	logCommandEvent(acctCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, updated.CSeq, updated.Type, outcome)

	if q.onAck != nil {
		q.onAck(acctCtx, updated, CommandAck{
			DeviceID:  deviceID,
			AccountID: accountID,
			CSeq:      ack.CSeq,
			Status:    ack.Status,
			Reason:    reason,
			Data:      data,
			AppliedAt: appliedAt,
		})
	}

	// Trigger another drain pass in case more than DrainBatchSize commands were
	// queued and earlier items just became terminal.
	q.notifyDevice(accountID, deviceID)
	return updated, nil
}

// HandleSyncStream satisfies tunnelhub.SyncStreamHandler. It owns closing
// stream when delivery terminates.
func (q *Queue) HandleSyncStream(ctx context.Context, sess *tunnelhub.Session, stream net.Conn) {
	if stream == nil {
		return
	}
	defer func() { _ = stream.Close() }()
	if sess == nil {
		return
	}
	_ = q.ServeStream(ctx, sess.AccountID(), sess.DeviceID(), stream)
}

// ServeStream serves one authenticated bot command stream until ctx cancels,
// the peer disconnects, or a newer stream supersedes it for the same device.
func (q *Queue) ServeStream(ctx context.Context, accountID, deviceID string, stream io.ReadWriter) error {
	if ctx == nil {
		ctx = context.Background()
	}
	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" {
		return ports.ErrMissingAccount
	}
	if deviceID == "" || stream == nil {
		return fmt.Errorf("%w: device_id and stream are required", ports.ErrInvalidInput)
	}

	streamCtx, cancel := context.WithCancel(ports.WithAccount(ctx, accountID))
	defer cancel()

	// Ensure blocked stream Reads unblock when streamCtx cancels.
	closer, hasCloser := stream.(io.Closer)
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	if hasCloser {
		go func() {
			defer close(watchDone)
			select {
			case <-streamCtx.Done():
				_ = closer.Close()
			case <-stopWatch:
			}
		}()
	} else {
		close(watchDone)
	}
	defer func() {
		close(stopWatch)
		<-watchDone
	}()

	ds := &activeDeviceStream{
		cancel: cancel,
		notify: make(chan struct{}, 1),
	}
	key := deviceKey{accountID: accountID, deviceID: deviceID}

	q.mu.Lock()
	if prev, exists := q.streams[key]; exists && prev != nil {
		prev.cancel()
	}
	q.streams[key] = ds
	q.mu.Unlock()

	defer func() {
		q.mu.Lock()
		if cur, ok := q.streams[key]; ok && cur == ds {
			delete(q.streams, key)
		}
		q.mu.Unlock()
	}()

	logCommandEvent(streamCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, 0, "", "stream_connected")

	writerDone := make(chan error, 1)
	go func() {
		writerDone <- q.runStreamWriter(streamCtx, accountID, deviceID, stream, ds.notify)
	}()

	readErr := q.runStreamReader(streamCtx, accountID, deviceID, stream)
	cancel()
	writeErr := <-writerDone

	logCommandEvent(streamCtx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, 0, "", "stream_closed")

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if writeErr != nil && !errors.Is(writeErr, context.Canceled) && !errors.Is(writeErr, io.EOF) && !errors.Is(writeErr, net.ErrClosed) {
		return writeErr
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, context.Canceled) && !errors.Is(readErr, net.ErrClosed) {
		return readErr
	}
	return nil
}

func (q *Queue) runStreamWriter(
	ctx context.Context,
	accountID, deviceID string,
	w io.Writer,
	notify <-chan struct{},
) error {
	var sentUpTo int64

	drain := func() error {
		for ctx.Err() == nil {
			unacked, err := q.store.ListUnacked(ctx, deviceID, q.drainBatchSize)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "drain_list_error")
				return err
			}

			sentInPass := 0
			for _, cmd := range unacked {
				if cmd.CSeq <= sentUpTo {
					continue
				}
				// Defensive guard: never deliver or retry terminal commands.
				if isTerminalStatus(cmd.Status) {
					sentUpTo = cmd.CSeq
					continue
				}
				if cmd.Status == ports.CommandStatusPending {
					updated, uErr := q.store.UpdateStatus(ctx, deviceID, cmd.CSeq, ports.CommandStatusDelivered, nil)
					if uErr != nil {
						if errors.Is(uErr, ports.ErrConflict) {
							// Finalized concurrently (e.g., already acked).
							sentUpTo = cmd.CSeq
							continue
						}
						return uErr
					}
					cmd = updated
				}
				frame := StreamFrame{
					Type:    FrameTypeCommand,
					Command: commandToWire(cmd),
				}
				if err := encodeFrame(w, frame, q.maxFrameBytes); err != nil {
					return err
				}
				sentUpTo = cmd.CSeq
				sentInPass++
				logCommandEvent(ctx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, cmd.CSeq, cmd.Type, "delivered")
			}

			if len(unacked) < q.drainBatchSize || sentInPass == 0 {
				return nil
			}
		}
		return ctx.Err()
	}

	if err := drain(); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-notify:
			if err := drain(); err != nil {
				return err
			}
		}
	}
}

func (q *Queue) runStreamReader(ctx context.Context, accountID, deviceID string, r io.Reader) error {
	br := bufio.NewReader(r)
	for {
		frame, err := decodeFrame(br, q.maxFrameBytes)
		if err != nil {
			return err
		}
		switch frame.Type {
		case FrameTypeHello:
			logCommandEvent(ctx, q.logger, slog.LevelInfo, accountID, "", "", deviceID, frame.LastCSeq, "", "stream_hello")
		case FrameTypeAck:
			if frame.Ack == nil {
				logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "ack_missing_payload")
				continue
			}
			if _, ackErr := q.HandleAck(ctx, accountID, deviceID, *frame.Ack); ackErr != nil {
				logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, frame.Ack.CSeq, "", "ack_invalid")
			}
		default:
			logCommandEvent(ctx, q.logger, slog.LevelWarn, accountID, "", "", deviceID, 0, "", "stream_unknown_frame")
		}
	}
}

// Run subscribes to BusTopicCommandEnqueued so commands enqueued on API
// replicas immediately wake active device streams hosted on Hub replicas.
func (q *Queue) Run(ctx context.Context) error {
	if q == nil || q.bus == nil {
		if ctx != nil {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	sub, err := q.bus.Subscribe(ctx, BusTopicCommandEnqueued)
	if err != nil {
		return err
	}
	defer func() { _ = sub.Unsubscribe() }()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, ok := <-sub.Messages():
			if !ok {
				return nil
			}
			var hint EnqueuedHint
			if err := json.Unmarshal(msg.Payload, &hint); err != nil {
				continue
			}
			if hint.AccountID != "" && hint.DeviceID != "" {
				q.notifyDevice(hint.AccountID, hint.DeviceID)
			}
		}
	}
}

func (q *Queue) notifyDevice(accountID, deviceID string) {
	q.mu.Lock()
	ds := q.streams[deviceKey{accountID: accountID, deviceID: deviceID}]
	q.mu.Unlock()
	if ds == nil {
		return
	}
	select {
	case ds.notify <- struct{}{}:
	default:
	}
}

func (q *Queue) publishEnqueuedHint(ctx context.Context, hint EnqueuedHint) {
	if q.bus == nil {
		return
	}
	raw, err := json.Marshal(hint)
	if err != nil {
		return
	}
	if err := q.bus.Publish(ctx, BusTopicCommandEnqueued, raw); err != nil {
		logCommandEvent(ctx, q.logger, slog.LevelWarn, hint.AccountID, "", "", hint.DeviceID, hint.CSeq, "", "bus_notify_error")
	}
}

// QueueFromApp returns the *Queue registered on a cloud App, or nil if absent.
func QueueFromApp(a *app.App) *Queue {
	if a == nil || a.Repos == nil {
		return nil
	}
	raw, ok := a.Repos.Lookup(RepoNameQueue)
	if !ok {
		return nil
	}
	q, _ := raw.(*Queue)
	return q
}

// WireCloud wires the cloud command queue into hugo-cloud's composition root.
// It resolves the durable DB-DEVICES CommandRepo without performing eager DB
// I/O, installs a.Commands when unset, and attaches HandleSyncStream + Run on
// RoleHub.
func WireCloud(a *app.App) {
	if a == nil {
		return
	}

	var store CommandStore
	if a.Repos != nil {
		if rawDev, ok := a.Repos.Lookup("devices.store"); ok {
			if ds, ok := rawDev.(*devices.Store); ok && ds != nil && ds.Commands != nil {
				store = NewDeviceCommandStore(ds.Commands)
			}
		}
		if store == nil {
			if rawCore, ok := a.Repos.Lookup("core.store"); ok {
				if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
					dialect := devices.DialectPostgres
					if cs.Dialect() == corestore.DialectSQLite {
						dialect = devices.DialectSQLite
					}
					if ds, err := devices.NewStore(cs.DB(), dialect, devices.WithClock(a.Clock), devices.WithLogger(a.Logger)); err == nil && ds.Commands != nil {
						store = NewDeviceCommandStore(ds.Commands)
						a.Repos.Register("devices.store", ds)
					}
				}
			}
		}
	}
	if store == nil {
		store = NewMemoryStore(a.Clock)
	}

	var tp trace.TracerProvider
	if a.Telemetry != nil {
		tp = a.Telemetry.TracerProvider
	}

	q, err := NewQueue(QueueConfig{
		Store:          store,
		Bus:            a.Bus,
		Clock:          a.Clock,
		Logger:         a.Logger,
		TracerProvider: tp,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("sync/commands: wire cloud failed", slog.Any("error", err))
		}
		return
	}

	if a.Repos != nil {
		a.Repos.Register(RepoNameQueue, q)
	}
	if a.Commands == nil {
		a.Commands = q
	}

	if a.Config.Role == app.RoleHub {
		if a.Repos != nil {
			if rawHub, ok := a.Repos.Lookup(tunnelhub.RepoNameHub); ok {
				if hub, ok := rawHub.(*tunnelhub.Hub); ok && hub != nil {
					hub.SetSyncStreamHandler(q.HandleSyncStream)
				}
			}
		}
		a.AddRoleRunner(app.RoleHub, q.Run)
	}
}
