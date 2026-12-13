// Package commands implements the cloud-to-bot command queue, bot-side command
// inbox, and applier registry defined in DESIGN §6 and DOMAIN-FLOWS F4
// (ticket SYNC-COMMANDS).
package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the structured log event emitted by SYNC-COMMANDS per
	// docs/spec/OBSERVABILITY.md.
	LogEvent = "tun.sync_commands"

	// BusTopicCommandEnqueued carries secret-free wakeup hints from API replicas
	// to Hub replicas holding active device sync streams.
	BusTopicCommandEnqueued = "sync.command.enqueued"

	// BusTopicCommandResult carries secret-free command result events published
	// when a bot finishes applying or rejecting a command.
	BusTopicCommandResult = "sync.command.result"

	// Wire protocol frame types exchanged over the bot-initiated sync stream.
	FrameTypeHello   = "commands.hello"
	FrameTypeWelcome = "commands.welcome"
	FrameTypeCommand = "command"
	FrameTypeAck     = "command.ack"

	// DefaultMaxFrameBytes caps a single NDJSON frame on the sync stream (16 MiB,
	// matching the tunnel frame budget in DESIGN §6).
	DefaultMaxFrameBytes int64 = 16 << 20

	// DefaultDrainBatchSize is the maximum number of unacked commands fetched
	// per store query while draining to a connected device.
	DefaultDrainBatchSize = ports.MaxPageLimit

	// DefaultHelloTimeout bounds how long ServeStream waits for the initial
	// FrameTypeHello before rejecting the stream without disrupting any active
	// command stream for the device.
	DefaultHelloTimeout = 10 * time.Second

	// DefaultDrainPollInterval is the fallback poll cadence while a device
	// stream is connected so commands committed after an in-transaction Enqueue
	// wakeup or dropped bus hint are still drained promptly.
	DefaultDrainPollInterval = 500 * time.Millisecond

	// DefaultBusReconnectBackoff is the initial backoff used by Queue.Run when
	// resubscribing after a transient ports.Bus disconnect or nil bus.
	DefaultBusReconnectBackoff = 250 * time.Millisecond

	// DefaultRetryBackoffMin and DefaultRetryBackoffMax bound retry backoff on
	// transient bot applier errors and stream reopen attempts.
	DefaultRetryBackoffMin = 50 * time.Millisecond
	DefaultRetryBackoffMax = 5 * time.Second
)

var (
	// ErrCommandFinal indicates an attempted transition on a command whose
	// status is already terminal (applied or rejected).
	ErrCommandFinal = fmt.Errorf("%w: command status is final", ports.ErrConflict)

	// ErrOutOfOrder indicates a command arrived out of ascending cseq order.
	ErrOutOfOrder = fmt.Errorf("%w: command cseq out of order", ports.ErrConflict)

	// ErrFrameTooLarge indicates a sync-stream frame exceeded MaxFrameBytes.
	ErrFrameTooLarge = fmt.Errorf("%w: sync stream frame too large", ports.ErrInvalidInput)

	// ErrStreamClosed indicates the sync stream was closed cleanly or aborted.
	ErrStreamClosed = errors.New("sync/commands: stream closed")
)

// StreamFrame is one NDJSON message exchanged on the command sync stream
// between hugo-cloud (hub) and hugod (bot).
type StreamFrame struct {
	Type      string       `json:"type"`
	DeviceID  string       `json:"device_id,omitempty"`
	AccountID string       `json:"account_id,omitempty"`
	LastCSeq  int64        `json:"last_cseq,omitempty"`
	Command   *CommandWire `json:"command,omitempty"`
	Ack       *CommandAck  `json:"ack,omitempty"`
}

// CommandWire carries a single command from cloud queue to bot inbox.
// BaselineCSeq, when > 0, is the cloud's authoritative proof that every command
// with cseq <= BaselineCSeq is already terminal on the cloud so a fresh or
// recreated local inbox can fast-forward cleanly without skipping unacked work.
type CommandWire struct {
	DeviceID     string          `json:"device_id"`
	CSeq         int64           `json:"cseq"`
	AccountID    string          `json:"account_id"`
	Type         string          `json:"type"`
	Payload      json.RawMessage `json:"payload"`
	CreatedAt    time.Time       `json:"created_at"`
	BaselineCSeq int64           `json:"baseline_cseq,omitempty"`
}

// CommandAck carries a bot's terminal acknowledgment back to the cloud queue.
type CommandAck struct {
	DeviceID  string              `json:"device_id"`
	AccountID string              `json:"account_id,omitempty"`
	CSeq      int64               `json:"cseq"`
	Status    ports.CommandStatus `json:"status"`
	Reason    string              `json:"reason,omitempty"`
	Data      json.RawMessage     `json:"data,omitempty"`
	AppliedAt time.Time           `json:"applied_at,omitempty"`
}

// CommandResultPayload is the canonical JSON document stored in the cloud
// commands.result column once a command reaches a terminal state.
type CommandResultPayload struct {
	Status    ports.CommandStatus `json:"status"`
	Reason    string              `json:"reason,omitempty"`
	Data      json.RawMessage     `json:"data,omitempty"`
	AppliedAt time.Time           `json:"applied_at,omitempty"`
}

// CommandResultEvent is the secret-free result event recorded by the bot inbox
// when a command reaches applied or rejected.
type CommandResultEvent struct {
	AccountID string              `json:"account_id"`
	DeviceID  string              `json:"device_id"`
	CSeq      int64               `json:"cseq"`
	Type      string              `json:"type"`
	Status    ports.CommandStatus `json:"status"`
	Reason    string              `json:"reason,omitempty"`
	Data      json.RawMessage     `json:"data,omitempty"`
	AppliedAt time.Time           `json:"applied_at"`
}

// EnqueuedHint is a secret-free cross-replica wakeup hint published on
// BusTopicCommandEnqueued when a command is enqueued on an API replica.
type EnqueuedHint struct {
	AccountID string `json:"account_id"`
	DeviceID  string `json:"device_id"`
	CSeq      int64  `json:"cseq"`
}

// Registry is the bot-side command applier registry implementing
// ports.Appliers. Feature tickets register handlers during startup via
// Register(cmdType, applier).
type Registry struct {
	mu       sync.RWMutex
	appliers map[string]ports.CommandApplier
}

var _ ports.Appliers = (*Registry)(nil)

// NewRegistry creates an empty, thread-safe command applier registry.
func NewRegistry() *Registry {
	return &Registry{
		appliers: make(map[string]ports.CommandApplier),
	}
}

// Register binds a command type name to its applier function. Duplicate
// registrations return ports.ErrConflict; empty names or nil appliers return
// ports.ErrInvalidInput.
func (r *Registry) Register(cmdType string, applier ports.CommandApplier) error {
	if r == nil {
		return fmt.Errorf("%w: nil applier registry", ports.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(cmdType)
	if trimmed == "" || trimmed != cmdType {
		return fmt.Errorf("%w: command type must be non-empty without surrounding whitespace", ports.ErrInvalidInput)
	}
	if applier == nil {
		return fmt.Errorf("%w: applier is nil", ports.ErrInvalidInput)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.appliers[cmdType]; exists {
		return fmt.Errorf("%w: applier already registered for %q", ports.ErrConflict, cmdType)
	}
	r.appliers[cmdType] = applier
	return nil
}

// Lookup returns the registered applier for cmdType, if any.
func (r *Registry) Lookup(cmdType string) (ports.CommandApplier, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	fn, ok := r.appliers[cmdType]
	return fn, ok
}

// Has reports whether cmdType has a registered applier.
func (r *Registry) Has(cmdType string) bool {
	_, ok := r.Lookup(cmdType)
	return ok
}

// Types returns a sorted copy of all registered command type names.
func (r *Registry) Types() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.appliers))
	for k := range r.appliers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Apply invokes the applier registered for cmd.Type with a defensive copy of
// the command payload. Unregistered types return ports.ErrUnknownCommand.
func (r *Registry) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.CommandResult{}, err
	}
	fn, ok := r.Lookup(cmd.Type)
	if !ok {
		return ports.CommandResult{}, fmt.Errorf("%w: %s", ports.ErrUnknownCommand, cmd.Type)
	}
	cloned := cmd
	cloned.Payload = cloneRawMessage(cmd.Payload)
	cloned.Result = cloneRawMessage(cmd.Result)
	res, err := fn(ctx, cloned)
	if err != nil {
		return ports.CommandResult{}, err
	}
	res.Data = cloneRawMessage(res.Data)
	return res, nil
}

func isTerminalStatus(status ports.CommandStatus) bool {
	return status == ports.CommandStatusApplied || status == ports.CommandStatusRejected
}

func normalizeJSONPayload(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: command payload must be valid JSON", ports.ErrInvalidInput)
	}
	return cloneRawMessage(trimmed), nil
}

func normalizeOptionalJSON(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: command result data must be valid JSON", ports.ErrInvalidInput)
	}
	return cloneRawMessage(trimmed), nil
}

func cloneRawMessage(in json.RawMessage) json.RawMessage {
	if len(in) == 0 {
		return nil
	}
	out := make(json.RawMessage, len(in))
	copy(out, in)
	return out
}

func commandToWire(cmd ports.Command, baselineCSeq int64) *CommandWire {
	return &CommandWire{
		DeviceID:     cmd.DeviceID,
		CSeq:         cmd.CSeq,
		AccountID:    cmd.AccountID,
		Type:         cmd.Type,
		Payload:      cloneRawMessage(cmd.Payload),
		CreatedAt:    cmd.CreatedAt.UTC(),
		BaselineCSeq: baselineCSeq,
	}
}

func wireToCommand(w *CommandWire) ports.Command {
	if w == nil {
		return ports.Command{}
	}
	return ports.Command{
		DeviceID:  w.DeviceID,
		CSeq:      w.CSeq,
		AccountID: w.AccountID,
		Type:      w.Type,
		Payload:   cloneRawMessage(w.Payload),
		Status:    ports.CommandStatusDelivered,
		CreatedAt: w.CreatedAt.UTC(),
	}
}

func marshalFrameBytes(frame StreamFrame, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return nil, fmt.Errorf("sync/commands: marshal frame: %w", err)
	}
	if int64(len(raw)+1) > maxBytes {
		return nil, ErrFrameTooLarge
	}
	return raw, nil
}

func encodeFrame(w io.Writer, frame StreamFrame, maxBytes int64) error {
	raw, err := marshalFrameBytes(frame, maxBytes)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

// decodeFrame reads one newline-delimited JSON frame while bounding total
// memory consumed to maxBytes even when a peer sends an unterminated stream.
func decodeFrame(r *bufio.Reader, maxBytes int64) (StreamFrame, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	var buf bytes.Buffer
	for {
		chunk, err := r.ReadSlice('\n')
		if len(chunk) > 0 {
			if int64(buf.Len()+len(chunk)) > maxBytes {
				return StreamFrame{}, ErrFrameTooLarge
			}
			buf.Write(chunk)
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(bytes.TrimSpace(buf.Bytes())) == 0 {
				return StreamFrame{}, io.EOF
			}
			break
		}
		return StreamFrame{}, err
	}
	line := bytes.TrimSpace(buf.Bytes())
	if len(line) == 0 {
		return StreamFrame{}, fmt.Errorf("%w: empty frame", ports.ErrInvalidInput)
	}
	var frame StreamFrame
	if err := json.Unmarshal(line, &frame); err != nil {
		return StreamFrame{}, fmt.Errorf("%w: invalid frame json: %v", ports.ErrInvalidInput, err)
	}
	return frame, nil
}

// logCommandEvent emits the canonical tun.sync_commands structured log record
// without ever logging command payloads, tokens, secrets, or user content.
func logCommandEvent(
	ctx context.Context,
	logger *slog.Logger,
	level slog.Level,
	accountID, botID, runID, deviceID string,
	cseq int64,
	cmdType, outcome string,
	extra ...slog.Attr,
) {
	if logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 8+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
	if deviceID != "" {
		attrs = append(attrs, slog.String("device_id", deviceID))
	}
	if cseq > 0 {
		attrs = append(attrs, slog.Int64("cseq", cseq))
	}
	if cmdType != "" {
		attrs = append(attrs, slog.String("command_type", cmdType))
	}
	attrs = append(attrs, extra...)
	logger.LogAttrs(ctx, level, LogEvent, attrs...)
}
