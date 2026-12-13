// Package collab defines the cross-lane ports for CR-018 (D-077..D-090): the
// prompt resolver, the pinned KV snapshot, the calendar window and local clock,
// task attachments, the inbound peer gate, and the agent address resolver.
//
// Each port is implemented by exactly one CR-018 lane and consumed by others,
// so lanes depend on these interfaces and test with pkg/ports/collab/fake
// instead of importing each other's packages. Every implementation MUST
// resolve the tenant with ports.RequireAccount(ctx) and return
// ports.ErrNotFound for another tenant's objects.
package collab

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrSlotLocked is returned when a lower scope tries to replace or disable a locked slot.
	ErrSlotLocked = errors.New("collab: prompt slot is locked below platform scope")
	// ErrUnknownSlot is returned for a slot id that is not in the catalog.
	ErrUnknownSlot = errors.New("collab: unknown prompt slot")
	// ErrPeerRefused is returned by PeerGate.Admit when the target's mode is deny_all
	// or the sender is blocked. Callers map it to one 403 refusal body.
	ErrPeerRefused = errors.New("collab: peer delivery refused")
)

// PromptPlacement is where a rendered slot goes in the model request.
type PromptPlacement string

const (
	PlacementSystemStable   PromptPlacement = "system_stable"
	PlacementSystemVolatile PromptPlacement = "system_volatile"
	PlacementUserPrefix     PromptPlacement = "user_prefix"
	PlacementUserSuffix     PromptPlacement = "user_suffix"
	PlacementSideSystem     PromptPlacement = "side_system"
	PlacementSideUser       PromptPlacement = "side_user"
)

// PromptScope names the run context a slot is resolved for. Empty ids are
// skipped during resolution.
type PromptScope struct {
	BotID     string
	ChannelID string
	BoardID   string
	RoutineID string
	TaskSlug  string
}

// PromptLayer is one override applied on top of the code default.
type PromptLayer struct {
	ScopeKind  string
	ScopeID    string
	OverrideID string
	Version    int64
	Mode       string
}

// RenderedSlot is one slot after resolution and rendering. Text never leaves
// the process in logs, events or audit rows; only SHA256 and Bytes do.
type RenderedSlot struct {
	SlotID    string
	Placement PromptPlacement
	Text      string
	SHA256    string
	Bytes     int
	Layers    []PromptLayer
	Truncated bool
}

// PromptResolver resolves and renders catalog slots. Implemented by
// CAP-AGENT-PIPELINE (PIPELINE-01/02); consumed by every side caller
// (autoreview, router, compaction, upkeep, autolearn, selector, computer).
//
// Untrusted variables MUST be rendered through the fence function; a value
// that reaches a template unfenced is printed fenced anyway.
type PromptResolver interface {
	Render(ctx context.Context, scope PromptScope, slotID string, vars map[string]any) (RenderedSlot, error)
}

// KVEntry is one pinned key rendered into ctx.kv.pinned.
type KVEntry struct {
	Namespace  string
	Key        string
	Value      []byte
	Version    int64
	Provenance string
}

// KVPinned is the frozen per-run snapshot taken at hydrate.
type KVPinned struct {
	Entries []KVEntry
	// SnapshotVersion is the highest entry version included; a transfer
	// carries it so the target resumes with the same snapshot.
	SnapshotVersion int64
	Truncated       bool
}

// KVSnapshot returns the pinned, untainted, unexpired entries visible to a
// run (bot, task and account namespaces) within maxBytes. Implemented by
// CAP-MEM-KV-CALENDAR (KVC-01); consumed by the hydrate stage and transfers.
type KVSnapshot interface {
	Pinned(ctx context.Context, botID, taskSlug string, maxBytes int) (KVPinned, error)
}

// TimezoneSource names which link of the timezone chain supplied
// LocalClock.Timezone (matches OpenAPI CalendarNow.timezone_source, D-079).
type TimezoneSource string

const (
	TimezoneSourceOverride    TimezoneSource = "override"
	TimezoneSourceTask        TimezoneSource = "task"
	TimezoneSourceBot         TimezoneSource = "bot"
	TimezoneSourceUserProfile TimezoneSource = "user_profile"
	TimezoneSourceAccount     TimezoneSource = "account"
	TimezoneSourceDefault     TimezoneSource = "default"
)

// LocalClock is what turn.clock renders.
type LocalClock struct {
	Now            time.Time
	Timezone       string
	TimezoneSource TimezoneSource
	UTCOffset      string
	Weekday        string
}

// CalendarItem is one native or projected entry rendered into turn.calendar.
type CalendarItem struct {
	ID       string
	Kind     string
	Title    string
	StartsAt time.Time
	EndsAt   *time.Time
	Source   string
	// Untrusted marks mirrored external entries; the renderer fences them.
	Untrusted bool
}

// CalendarWindow resolves the timezone chain and the upcoming agenda.
// Implemented by CAP-MEM-KV-CALENDAR (KVC-02); consumed by the hydrate stage.
type CalendarWindow interface {
	Clock(ctx context.Context, botID, taskSlug, userID string, at time.Time) (LocalClock, error)
	Upcoming(ctx context.Context, botID string, from time.Time, horizon time.Duration, limit int) ([]CalendarItem, error)
}

// AttachmentDirection is input for task inputs and output for produced files.
type AttachmentDirection string

const (
	AttachmentIn  AttachmentDirection = "input"
	AttachmentOut AttachmentDirection = "output"
)

// Attachment is a task attachment backed by a content-addressed blob.
type Attachment struct {
	ID         string
	RunID      string
	Direction  AttachmentDirection
	Role       string
	Source     string
	BlobSHA256 string
	Filename   string
	MimeType   string
	SizeBytes  int64
	Tainted    bool
}

// AttachRequest links an already uploaded blob to a run.
type AttachRequest struct {
	RunID      string
	Direction  AttachmentDirection
	Role       string
	Source     string
	BlobSHA256 string
	Filename   string
	MimeType   string
	SizeBytes  int64
	Tainted    bool
}

// AttachmentStore lists and links task attachments. Implemented by
// CAP-TASK-TRANSFER-ATTACH (XFER-01); consumed by hydrate, settle, DMs,
// boards and transfers.
type AttachmentStore interface {
	ListForRun(ctx context.Context, runID string, dir AttachmentDirection) ([]Attachment, error)
	Attach(ctx context.Context, req AttachRequest) (Attachment, error)
}

// Endpoint is a resolved agent address.
type Endpoint struct {
	Address     string
	AccountID   string
	BotID       string
	TaskSlug    string
	PeerCard    string
	InboundMode string
}

// AddressResolver resolves @handle, @handle/task and @account:handle[/task].
// Implemented by CAP-BOT-ROOMS (ROOMS-01); consumed by DMs, boards, delegation
// and ctx.directory. An unresolvable or hidden address returns ports.ErrNotFound.
type AddressResolver interface {
	Resolve(ctx context.Context, address string) (Endpoint, error)
	Directory(ctx context.Context, fromBotID string, maxBytes int) ([]Endpoint, error)
}

// PeerDelivery describes one inbound peer message before delivery.
type PeerDelivery struct {
	From    Endpoint
	To      Endpoint
	Channel string // direct_message, board or assignment
	Intent  string
	Preview string
	Hop     int
	// SenderUnattended is true when the sending run is unattended (30m approval
	// card expiry instead of 24h, D-086).
	SenderUnattended bool
}

// GateOutcome is the result of PeerGate.Admit.
type GateOutcome string

const (
	GateDelivered GateOutcome = "delivered"
	// GateHeld indicates the delivery is held pending owner approval. Callers map
	// GateHeld to HTTP 202 with PeerDelivery=pending_approval on DMs and to
	// BoardPostDelivery=held_peer_policy on board posts.
	GateHeld GateOutcome = "held_peer_policy"
)

// GateDecision tells the caller whether to deliver now or wait for the owner.
// Delivered content is always tainted.
type GateDecision struct {
	Outcome   GateOutcome
	RequestID string
	ExpiresAt *time.Time
}

// PeerGate applies the target bot's inbound peer mode, grants and loop guards
// inside the caller's delivery transaction. Implemented by CAP-BOT-ROOMS
// (ROOMS-02); consumed by DMs, board wakes and delegation. A refusal returns
// ErrPeerRefused after the refusal audit row is written.
type PeerGate interface {
	Admit(ctx context.Context, d PeerDelivery) (GateDecision, error)
}
