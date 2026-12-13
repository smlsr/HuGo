package run

import (
	"context"
	"time"
)

// StandingAttachments carries the rendered `turn.attachments` slot block for a
// routine's standing input attachments together with whether any attachment is
// tainted (untrusted).
type StandingAttachments struct {
	Text    string
	Tainted bool
}

// DeliveryTarget records one destination to which a routine run's summary was
// actually delivered.
type DeliveryTarget struct {
	Kind string
	ID   string
}

// RoutineOutputPrepare carries the scrubbed routine run reply and execution
// context to OutputHook before chat delivery so MEDIA: outputs and reply
// sentinels can be resolved without prematurely claiming delivery.
type RoutineOutputPrepare struct {
	AccountID      string
	BotID          string
	RoutineID      string
	FireID         string
	RunID          string
	CreatingChatID string
	ThreadID       string
	WorkspaceDir   string
	FinalReply     string
}

// RoutineOutputDecision describes the prepared reply sentinel, cleaned summary,
// and chat delivery suppression decision.
type RoutineOutputDecision struct {
	Sentinel             string
	CleanedSummary       string
	SuppressChatDelivery bool
}

// RoutineOutputRecord carries settled routine output metadata persisted AFTER
// chat reporting finishes so failed or unconfigured reporters never record a
// fabricated delivery.
type RoutineOutputRecord struct {
	AccountID       string
	RoutineID       string
	FireID          string
	RunID           string
	Sentinel        string
	OutputMessageID string
	Summary         string
	DeliveredTo     []DeliveryTarget
	CompletedAt     time.Time
}

// OutputHook integrates CR-018 standing input attachments, routine-fire context
// propagation for `attach_file`, `MEDIA:` reply output materialization, and
// settled `routine_runs` output recording (`reply_sentinel`, `output_*`, `delivered_to`).
type OutputHook interface {
	WithFireContext(ctx context.Context, routineID, fireID string) context.Context
	RenderStandingAttachments(ctx context.Context, routineID string, knownSecrets []string) (StandingAttachments, error)
	PrepareRoutineOutput(ctx context.Context, prep RoutineOutputPrepare) (RoutineOutputDecision, error)
	RecordRoutineOutput(ctx context.Context, rec RoutineOutputRecord) error
}
