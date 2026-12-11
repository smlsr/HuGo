package ports

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Remote transport sentinel errors returned by Commands, Appliers, and Forwarder.
var (
	// ErrBotOffline indicates that no live tunnel session is currently connected
	// for the target device. Callers map this to HTTP 503 bot_offline for live
	// operations or fall back to queuing a command with HTTP 202 queued.
	ErrBotOffline = errors.New("ports: bot offline")

	// ErrUnknownCommand indicates that no CommandApplier has been registered on
	// the bot for the command's Type.
	ErrUnknownCommand = errors.New("ports: unknown command type")
)

// CommandStatus represents the lifecycle state of a cloud-to-bot command.
type CommandStatus string

const (
	// CommandStatusPending indicates the command is durably queued awaiting delivery.
	CommandStatusPending CommandStatus = "pending"

	// CommandStatusDelivered indicates the command was sent to the bot and awaits an acknowledgement.
	CommandStatusDelivered CommandStatus = "delivered"

	// CommandStatusApplied indicates the bot applied the command successfully.
	CommandStatusApplied CommandStatus = "applied"

	// CommandStatusRejected indicates the command could not apply (for example,
	// its target was deleted). Rejected commands are final and never retried.
	CommandStatusRejected CommandStatus = "rejected"
)

// Command is one entry in the ordered per-device cloud-to-bot command log.
type Command struct {
	// DeviceID identifies the target bot device.
	DeviceID string

	// CSeq is the strictly monotonic per-device sequence number starting at 1.
	CSeq int64

	// AccountID is the tenant account owning the device and command.
	AccountID string

	// Type identifies the command handler registered via Appliers.Register.
	Type string

	// Payload carries the JSON-encoded command arguments.
	Payload json.RawMessage

	// Status tracks delivery and execution progress.
	Status CommandStatus

	// Result carries the JSON-encoded acknowledgement payload once applied or rejected.
	Result json.RawMessage

	// CreatedAt is the UTC timestamp when the command was enqueued.
	CreatedAt time.Time
}

// Commands is the cloud-side command log port for queuing ordered mutations to
// a bot device. Enqueue requires an account ID in ctx (via WithAccount),
// assigns the next monotonic per-device CSeq, and returns the created Command.
type Commands interface {
	Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (Command, error)
}

// CommandResult is the acknowledgement returned by a bot-side CommandApplier.
// Setting Rejected to true with a non-empty Reason records a final rejection
// that the inbox never retries.
type CommandResult struct {
	Rejected bool
	Reason   string
	Data     json.RawMessage
}

// CommandApplier executes one command type on the bot side. Returning a non-nil
// error indicates a transient failure eligible for retry; returning
// CommandResult{Rejected: true, Reason: ...} with a nil error marks the command
// permanently rejected.
type CommandApplier func(ctx context.Context, cmd Command) (CommandResult, error)

// Appliers is the bot-side registry that maps command types to their appliers.
// Register returns ErrInvalidInput for an empty cmdType or nil applier, and
// ErrConflict if cmdType is already registered.
type Appliers interface {
	Register(cmdType string, applier CommandApplier) error
}

// Forwarder proxies a live HTTP request (including SSE or WebSocket upgrades)
// from hugo-cloud to a connected bot device over its tunnel session.
//
// When the target device has no active session, Forward MUST return
// ErrBotOffline without writing to w so callers can respond with 503
// bot_offline or enqueue a command and respond with 202 queued.
type Forwarder interface {
	Forward(w http.ResponseWriter, r *http.Request, deviceID string) error
}
