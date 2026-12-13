package run

import (
	"context"
	"time"
)

// RoutineOutputSettle carries the finalized routine run context to OutputHook on settle.
type RoutineOutputSettle struct {
	AccountID       string
	BotID           string
	RoutineID       string
	FireID          string
	RunID           string
	CreatingChatID  string
	ThreadID        string
	WorkspaceDir    string
	FinalReply      string
	OutputMessageID string
	CompletedAt     time.Time
}

// RoutineOutputDecision describes the settled reply sentinel and delivery decision.
type RoutineOutputDecision struct {
	Sentinel             string
	CleanedSummary       string
	SuppressChatDelivery bool
}

// OutputHook integrates CR-018 standing input attachments, routine-fire context
// propagation for `attach_file`, `MEDIA:` reply output materialization, and
// settled `routine_runs` output recording (`reply_sentinel`, `output_*`, `delivered_to`).
type OutputHook interface {
	WithFireContext(ctx context.Context, routineID, fireID string) context.Context
	RenderStandingAttachments(ctx context.Context, routineID string, knownSecrets []string) (string, error)
	SettleRoutineOutput(ctx context.Context, settle RoutineOutputSettle) (RoutineOutputDecision, error)
}
