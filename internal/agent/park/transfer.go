package park

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// TransferBundleVersion identifies the wire format version of TransferBundle.
	TransferBundleVersion = 1

	// ErrorCodePromptPackMismatch is returned when an imported bundle's prompt_pack_sha
	// disagrees with the transfer record's pinned prompt_pack_sha.
	ErrorCodePromptPackMismatch = "prompt_pack_mismatch"
)

// DefaultNotMoved lists runtime state classes that NEVER move during host <-> companion
// task transfer (CR-018, D-080, docs/spec/DOMAIN-FLOWS.md F35).
var DefaultNotMoved = []string{
	"browser_sessions",
	"browser_profiles",
	"computer_sessions",
	"local_keychain_secrets",
}

var (
	// ErrOpenApprovalForTransfer indicates a run has an unanswered approval card
	// and cannot be transferred until the person answers it.
	ErrOpenApprovalForTransfer = fmt.Errorf("%w: cannot transfer run with open approval card", ports.ErrConflict)

	// ErrPromptPackMismatch indicates the target bundle's prompt_pack_sha does not
	// match the expected pinned prompt pack hash.
	ErrPromptPackMismatch = fmt.Errorf("%w: prompt_pack_sha mismatch", ports.ErrConflict)
)

// AttachmentRef records one content-addressed attachment carried in a TransferBundle.
type AttachmentRef struct {
	AttachmentID string `json:"attachment_id"`
	BlobSHA256   string `json:"blob_sha256"`
	Filename     string `json:"filename"`
	MimeType     string `json:"mime_type"`
	SizeBytes    int64  `json:"size_bytes"`
	Direction    string `json:"direction"`
	Role         string `json:"role"`
	Source       string `json:"source"`
	Tainted      bool   `json:"tainted"`
}

// WorkspaceFileEntry records one content-addressed file from the workspace manifest.
type WorkspaceFileEntry struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	Mode      string `json:"mode,omitempty"`
}

// TransferBundle is the JSON-serializable park snapshot uploaded to the blob store
// when moving a run between host and companion (CR-018, D-080). It NEVER contains
// raw secret values, browser profiles, or computer sessions.
type TransferBundle struct {
	Version           int                          `json:"version"`
	TransferID        string                       `json:"transfer_id"`
	RunID             string                       `json:"run_id"`
	AccountID         string                       `json:"account_id"`
	BotID             string                       `json:"bot_id"`
	ConversationID    string                       `json:"conversation_id"`
	SourceDeviceID    string                       `json:"source_device_id"`
	TargetDeviceID    string                       `json:"target_device_id"`
	Mode              string                       `json:"mode"`
	FromFence         int64                        `json:"from_fence"`
	PromptPackSHA     string                       `json:"prompt_pack_sha"`
	PinnedModels      registry.ModelRoles          `json:"pinned_models"`
	AuthType          string                       `json:"auth_type"`
	RoleAuthTypes     map[registry.RoleName]string `json:"role_auth_types,omitempty"`
	KVSnapshotVersion int64                        `json:"kv_snapshot_version"`
	Checkpoint        Checkpoint                   `json:"checkpoint"`
	Attachments       []AttachmentRef              `json:"attachments,omitempty"`
	WorkspaceManifest []WorkspaceFileEntry         `json:"workspace_manifest,omitempty"`
	NotMoved          []string                     `json:"not_moved"`
	ExportedAt        time.Time                    `json:"exported_at"`
}

// ExportTransferRequest supplies transfer metadata when exporting a run snapshot.
type ExportTransferRequest struct {
	TransferID        string
	RunID             string
	SourceDeviceID    string
	TargetDeviceID    string
	Mode              string
	FromFence         int64
	PromptPackSHA     string
	KVSnapshotVersion int64
	Attachments       []AttachmentRef
	WorkspaceManifest []WorkspaceFileEntry
	// Checkpoint optionally overrides loading from m.store when exporting a freshly
	// drained live run that has not yet been written to run_checkpoints.
	Checkpoint *Checkpoint
	// Secrets carries runtime-only secret values to scrub before serializing the bundle.
	Secrets []contextasm.NamedSecret
}

// ImportTransferRequest configures target-side validation and resumption of a TransferBundle.
type ImportTransferRequest struct {
	Bundle                TransferBundle
	ToFence               int64
	ExpectedPromptPackSHA string
	// TransferEnvelope is the locked harness-rendered `envelope.transfer` text injected
	// on the first resumed turn so the model and transcript know what moved and what did not.
	TransferEnvelope string
	// AutoRun controls whether the target immediately continues the agent loop after
	// validating pinned models and injecting the transfer envelope. When false, the
	// checkpoint is persisted locally at ToFence for explicit step-by-step resumption.
	AutoRun   bool
	Secrets   []contextasm.NamedSecret
	Workspace contextasm.WorkspaceWriter
	Compact   contextasm.CompactConfig
}

// ComputePromptPackSHA deterministically hashes a TurnContext snapshot's system prompt
// blocks and pinned model ref so source and target always verify an identical prompt pack.
func ComputePromptPackSHA(snap contextasm.Snapshot, pinned registry.ModelRoles) string {
	h := sha256.New()
	_, _ = h.Write([]byte("prompt_pack_v1\n"))
	_, _ = h.Write([]byte(pinned.Main.Engine + "/" + pinned.Main.Model + "\n"))
	for _, b := range snap.System {
		_, _ = h.Write([]byte(string(b.Kind) + ":" + b.Text + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ExportForTransfer loads (or validates) a run checkpoint, refuses if an approval card is open,
// pins prompt_pack_sha and model roles, strips runtime secrets, and encodes a TransferBundle.
func (m *Manager) ExportForTransfer(ctx context.Context, req ExportTransferRequest) (TransferBundle, []byte, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return TransferBundle{}, nil, err
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" && req.Checkpoint != nil {
		runID = strings.TrimSpace(req.Checkpoint.RunID)
	}
	if runID == "" {
		return TransferBundle{}, nil, fmt.Errorf("%w: run_id is required", ports.ErrInvalidInput)
	}

	var cp Checkpoint
	if req.Checkpoint != nil {
		cp = cloneCheckpoint(*req.Checkpoint)
		cp.AccountID = acct
		if cp.RunID == "" {
			cp.RunID = runID
		}
	} else {
		loaded, getErr := m.store.Get(ctx, runID)
		if getErr != nil {
			return TransferBundle{}, nil, getErr
		}
		cp = loaded
	}

	if cp.Status == loop.StatusWaitingApproval {
		return TransferBundle{}, nil, ErrOpenApprovalForTransfer
	}
	if isTerminalCheckpointState(cp.State) {
		return TransferBundle{}, nil, fmt.Errorf("%w: run %q is terminal (%s)", ports.ErrConflict, runID, cp.State)
	}

	promptPackSHA := strings.TrimSpace(req.PromptPackSHA)
	if promptPackSHA == "" {
		promptPackSHA = strings.TrimSpace(cp.PromptPackSHA)
	}
	if promptPackSHA == "" {
		promptPackSHA = ComputePromptPackSHA(cp.Context, cp.PinnedModels)
	}
	cp.PromptPackSHA = promptPackSHA

	fromFence := req.FromFence
	if fromFence <= 0 && cp.Fence != nil && *cp.Fence > 0 {
		fromFence = *cp.Fence
	}
	if fromFence <= 0 {
		fromFence = 1
	}

	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "checkpoint"
	}

	scrub := newSecretScrubber(req.Secrets)
	scrubCheckpointForTransfer(&cp, scrub)

	now := m.clock.Now().UTC()
	bundle := TransferBundle{
		Version:           TransferBundleVersion,
		TransferID:        strings.TrimSpace(req.TransferID),
		RunID:             cp.RunID,
		AccountID:         acct,
		BotID:             cp.BotID,
		ConversationID:    cp.ConversationID,
		SourceDeviceID:    strings.TrimSpace(req.SourceDeviceID),
		TargetDeviceID:    strings.TrimSpace(req.TargetDeviceID),
		Mode:              mode,
		FromFence:         fromFence,
		PromptPackSHA:     promptPackSHA,
		PinnedModels:      cloneModelRoles(cp.PinnedModels),
		AuthType:          cp.AuthType,
		RoleAuthTypes:     maps.Clone(cp.RoleAuthTypes),
		KVSnapshotVersion: req.KVSnapshotVersion,
		Checkpoint:        cp,
		Attachments:       slices.Clone(req.Attachments),
		WorkspaceManifest: slices.Clone(req.WorkspaceManifest),
		NotMoved:          slices.Clone(DefaultNotMoved),
		ExportedAt:        now,
	}

	raw, err := json.Marshal(bundle)
	if err != nil {
		return TransferBundle{}, nil, fmt.Errorf("park: marshal transfer bundle: %w", err)
	}
	return bundle, raw, nil
}

// ImportAndResumeFromTransfer validates a received TransferBundle on the target device,
// enforces strictly pinned models and prompt_pack_sha, injects the locked envelope.transfer
// line into the conversation transcript and TurnContext, updates the fencing token to
// ToFence, and either continues execution (AutoRun=true) or persists the transferred
// checkpoint locally (AutoRun=false).
func (m *Manager) ImportAndResumeFromTransfer(ctx context.Context, req ImportTransferRequest) (*Result, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	ctx = ports.WithAccount(ctx, acct)

	b := req.Bundle
	if b.Version != TransferBundleVersion {
		return nil, fmt.Errorf("%w: unsupported transfer bundle version %d", ports.ErrInvalidInput, b.Version)
	}
	if strings.TrimSpace(b.AccountID) != "" && strings.TrimSpace(b.AccountID) != acct {
		return nil, ports.ErrNotFound
	}
	if strings.TrimSpace(b.RunID) == "" || strings.TrimSpace(b.BotID) == "" || strings.TrimSpace(b.ConversationID) == "" {
		return nil, fmt.Errorf("%w: transfer bundle missing run_id, bot_id, or conversation_id", ports.ErrInvalidInput)
	}
	if req.ToFence <= b.FromFence {
		return nil, fmt.Errorf("%w: target fence %d must exceed source fence %d", ports.ErrConflict, req.ToFence, b.FromFence)
	}
	if wantSHA := strings.TrimSpace(req.ExpectedPromptPackSHA); wantSHA != "" && strings.TrimSpace(b.PromptPackSHA) != wantSHA {
		return nil, fmt.Errorf("%w: got %q, want %q", ErrPromptPackMismatch, b.PromptPackSHA, wantSHA)
	}

	cp := cloneCheckpoint(b.Checkpoint)
	cp.AccountID = acct
	cp.RunID = b.RunID
	cp.BotID = b.BotID
	cp.ConversationID = b.ConversationID
	cp.PromptPackSHA = b.PromptPackSHA
	cp.PinnedModels = cloneModelRoles(b.PinnedModels)
	if b.AuthType != "" {
		cp.AuthType = b.AuthType
	}
	if len(b.RoleAuthTypes) > 0 {
		cp.RoleAuthTypes = maps.Clone(b.RoleAuthTypes)
	}
	newFence := req.ToFence
	cp.Fence = &newFence

	if cp.Status == loop.StatusWaitingApproval {
		return nil, ErrOpenApprovalForTransfer
	}
	switch cp.Status {
	case "", loop.StatusRunning, StatusTransferring, loop.StatusWaitingUser:
	default:
		return nil, fmt.Errorf("%w: unsupported checkpoint status %q for transfer import", ports.ErrInvalidInput, cp.Status)
	}

	// Strictly verify pinned models and auth types before mutating target state.
	pinned, pinErr := m.resolvePinnedDriversStrict(ctx, cp)
	if pinErr != nil {
		return nil, pinErr
	}

	compactCfg := req.Compact
	if compactCfg.Workspace == nil && req.Workspace != nil {
		compactCfg.Workspace = req.Workspace
	}
	if compactCfg.UpkeepDriver == nil && pinned.upkeep != nil {
		compactCfg.UpkeepDriver = pinned.upkeep
		if compactCfg.UpkeepModel == "" {
			compactCfg.UpkeepModel = pinned.upkeepModel
		}
	}
	if compactCfg.ContextWindow <= 0 && pinned.contextWindow > 0 {
		compactCfg.ContextWindow = pinned.contextWindow
	}

	tc, err := contextasm.Restore(cp.Context, compactCfg, m.logger, req.Secrets...)
	if err != nil {
		return nil, fmt.Errorf("park: restore transferred context: %w", err)
	}

	scrub := newSecretScrubber(req.Secrets)
	envelope := scrub(strings.TrimSpace(req.TransferEnvelope))
	cp.Context = tc.Snapshot()
	cp.UpdatedAt = m.clock.Now().UTC()

	// Case 1: waiting_user preserves its original wait_id/pending_call/remaining_calls
	// and ignores AutoRun=true so the human answers the original wait prompt.
	// TransferEnvelope is deferred until Resume appends all tool_result blocks (#18).
	if cp.Status == loop.StatusWaitingUser {
		cp.TransferEnvelope = envelope
		cp.State = StateParked
		if err := m.store.Save(ctx, cp); err != nil {
			return nil, fmt.Errorf("park: save transferred waiting_user checkpoint: %w", err)
		}
		m.notifyStatus(ctx, cp.RunID, cp.Status, cp.Usage, nil)
		return &Result{
			RunID:      cp.RunID,
			Status:     cp.Status,
			WaitID:     cp.WaitID,
			WaitKind:   cp.WaitKind,
			Steps:      cp.StepsExecuted,
			Usage:      cp.Usage,
			Checkpoint: &cp,
		}, nil
	}

	// Case 2: running/transferring/empty normalizes to StatusTransferring (#17).
	cp.Status = StatusTransferring
	if !req.AutoRun {
		if tid := strings.TrimSpace(b.TransferID); tid != "" {
			cp.WaitID = fmt.Sprintf("xfer_%s_f%d", tid, newFence)
		} else {
			cp.WaitID = fmt.Sprintf("xfer_%s_f%d", cp.RunID, newFence)
		}
		cp.WaitKind = WaitKindTransfer
		cp.TransferEnvelope = envelope
		cp.State = StateParked
		if err := m.store.Save(ctx, cp); err != nil {
			return nil, fmt.Errorf("park: save transferred checkpoint: %w", err)
		}
		m.notifyStatus(ctx, cp.RunID, cp.Status, cp.Usage, nil)
		return &Result{
			RunID:      cp.RunID,
			Status:     cp.Status,
			WaitID:     cp.WaitID,
			WaitKind:   cp.WaitKind,
			Steps:      cp.StepsExecuted,
			Usage:      cp.Usage,
			Checkpoint: &cp,
		}, nil
	}

	ctx, rootSpan := m.tracer.Start(ctx, "run.transfer_resume",
		trace.WithAttributes(
			attribute.String("account_id", acct),
			attribute.String("bot_id", cp.BotID),
			attribute.String("run_id", cp.RunID),
			attribute.Int64("to_fence", newFence),
		),
	)
	defer rootSpan.End()

	state := &execState{
		runID:         cp.RunID,
		accountID:     acct,
		botID:         cp.BotID,
		convID:        cp.ConversationID,
		parentRunID:   cp.ParentRunID,
		origin:        normalizeOrigin(cp.Origin),
		policyMode:    normalizePolicyMode(cp.PolicyMode),
		fence:         &newFence,
		pinnedModels:  cloneModelRoles(cp.PinnedModels),
		authType:      cp.AuthType,
		roleAuthTypes: maps.Clone(cp.RoleAuthTypes),
		modelName:     firstNonEmpty(cp.PinnedModels.Main.Model, cp.Context.Model),
		stepsExecuted: cp.StepsExecuted,
		maxSteps:      cp.MaxSteps,
		usage:         cp.Usage,
		startedAt:     cp.StartedAt,
		scrub:         scrub,
	}
	if state.maxSteps <= 0 {
		state.maxSteps = m.maxSteps
	}

	if res, envErr := m.appendTransferEnvelope(ctx, rootSpan, state, tc, envelope); envErr != nil {
		return res, envErr
	}

	m.notifyStatus(ctx, cp.RunID, loop.StatusRunning, state.usage, nil)
	return m.runSteps(ctx, rootSpan, state, pinned.main, tc, cp.Step+1)
}

func (m *Manager) appendTransferEnvelope(
	ctx context.Context,
	rootSpan trace.Span,
	state *execState,
	tc *contextasm.TurnContext,
	rawEnvelope string,
) (*Result, error) {
	envelope := strings.TrimSpace(rawEnvelope)
	if envelope == "" {
		return nil, nil
	}
	scrubbed := envelope
	if state != nil && state.scrub != nil {
		scrubbed = state.scrub(envelope)
	}
	envMsg := ports.Message{
		Role: ports.RoleUser,
		Blocks: []ports.ContentBlock{
			{Kind: ports.BlockKindText, Text: scrubbed},
		},
	}
	if err := tc.Append(ctx, envMsg); err != nil {
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "context_append_failed", "context_append_failed", err.Error(), nil, fmt.Errorf("park: append transfer envelope: %w", err))
	}
	var fenceVal int64
	if state != nil && state.fence != nil {
		fenceVal = *state.fence
	}
	now := m.clock.Now().UTC()
	if status, code, errMsg, evErr := m.appendEventOrFail(ctx, state, gen.MessageCreatedEvent{
		ID:             fmt.Sprintf("%s-xfer-%d", state.runID, fenceVal),
		Role:           string(ports.RoleUser),
		Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: scrubbed}},
		ConversationID: state.convID,
		RunID:          state.runID,
		CreatedAt:      now.Format(time.RFC3339Nano),
	}); evErr != nil {
		return m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, evErr)
	}
	return nil, nil
}

// CloseTransferredSource marks a source device's local copy of runID closed
// (`StateInterrupted`) once ownership has moved to the target device at toFence.
// Returns nil if the source store already has no active checkpoint for runID,
// if the local checkpoint is already terminal, or if the local checkpoint already
// holds a fence >= toFence (stale/delayed close during a round-trip transfer).
func (m *Manager) CloseTransferredSource(ctx context.Context, runID, targetDeviceID string, toFence int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if toFence <= 0 {
		return fmt.Errorf("%w: target fence %d must be positive", ports.ErrInvalidInput, toFence)
	}
	cp, err := m.store.Get(ctx, runID)
	if errors.Is(err, ports.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if isTerminalCheckpointState(cp.State) {
		m.logger.InfoContext(ctx, "run.transfer_source_close_skipped",
			slog.String("account_id", acct),
			slog.String("bot_id", cp.BotID),
			slog.String("run_id", cp.RunID),
			slog.String("state", string(cp.State)),
			slog.String("reason", "already_terminal"),
			slog.Int64("to_fence", toFence),
		)
		return nil
	}
	if cp.Fence != nil && *cp.Fence >= toFence {
		m.logger.InfoContext(ctx, "run.transfer_source_close_skipped",
			slog.String("account_id", acct),
			slog.String("bot_id", cp.BotID),
			slog.String("run_id", cp.RunID),
			slog.Int64("checkpoint_fence", *cp.Fence),
			slog.Int64("to_fence", toFence),
			slog.String("reason", "stale_fence"),
		)
		return nil
	}
	res := &Result{
		RunID:     cp.RunID,
		Status:    loop.StatusInterrupted,
		Steps:     cp.StepsExecuted,
		Usage:     cp.Usage,
		ErrorCode: "transferred",
	}
	// Pass empty answeredWaitID so unanswered wait_ids are NOT archived in
	// run_checkpoint_waits; round-trip host -> companion -> host transfers
	// preserve the original wait_id without colliding (B4).
	if err := m.store.Complete(ctx, cp.RunID, "", fmt.Sprintf("transferred:%s:%d", targetDeviceID, toFence), loop.StatusInterrupted, res); err != nil {
		return err
	}
	m.notifyStatus(ctx, cp.RunID, loop.StatusInterrupted, cp.Usage, nil)
	m.logger.InfoContext(ctx, "run.transfer_source_closed",
		slog.String("account_id", acct),
		slog.String("bot_id", cp.BotID),
		slog.String("run_id", cp.RunID),
		slog.String("target_device_id", targetDeviceID),
		slog.Int64("to_fence", toFence),
	)
	return nil
}

// ResumeAfterTransferCancel returns a source-side checkpoint parked for transfer
// back to its resumable parked state when a transfer is cancelled before lease grant.
func (m *Manager) ResumeAfterTransferCancel(ctx context.Context, runID string) (Checkpoint, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Checkpoint{}, err
	}
	cp, err := m.store.Get(ctx, runID)
	if err != nil {
		return Checkpoint{}, err
	}
	if isTerminalCheckpointState(cp.State) {
		return Checkpoint{}, fmt.Errorf("%w: run %q cannot resume after transfer cancel (state=%s)", ports.ErrConflict, runID, cp.State)
	}
	cp.State = StateParked
	cp.UpdatedAt = m.clock.Now().UTC()
	if err := m.store.Save(ctx, cp); err != nil {
		return Checkpoint{}, err
	}
	status := cp.Status
	if status == "" {
		status = loop.StatusRunning
	}
	m.notifyStatus(ctx, cp.RunID, status, cp.Usage, nil)
	m.logger.InfoContext(ctx, "run.transfer_cancel_resumed",
		slog.String("account_id", acct),
		slog.String("bot_id", cp.BotID),
		slog.String("run_id", cp.RunID),
	)
	return cp, nil
}

func isTerminalCheckpointState(st CheckpointState) bool {
	switch st {
	case StateCancelled, StateDone, StateFailed, StateInterrupted:
		return true
	default:
		return false
	}
}

func scrubCheckpointForTransfer(cp *Checkpoint, scrub func(string) string) {
	if cp == nil || scrub == nil {
		return
	}
	cp.PendingSummary = scrub(cp.PendingSummary)
	cp.TransferEnvelope = scrub(cp.TransferEnvelope)
	if len(cp.WaitMetadata) > 0 {
		wm := make(map[string]string, len(cp.WaitMetadata))
		for k, v := range cp.WaitMetadata {
			wm[k] = scrub(v)
		}
		cp.WaitMetadata = wm
	}
	if cp.PendingDecision != nil {
		dec := *cp.PendingDecision
		dec.Reason = scrub(dec.Reason)
		cp.PendingDecision = &dec
	}
	cp.PendingCall = scrubToolCall(cp.PendingCall, scrub)
	if len(cp.RemainingCalls) > 0 {
		rem := make([]ports.ToolCall, len(cp.RemainingCalls))
		for i, c := range cp.RemainingCalls {
			rem[i] = scrubToolCall(c, scrub)
		}
		cp.RemainingCalls = rem
	}
	if len(cp.Context.Metadata) > 0 {
		md := make(map[string]string, len(cp.Context.Metadata))
		for k, v := range cp.Context.Metadata {
			md[k] = scrub(v)
		}
		cp.Context.Metadata = md
	}
	if len(cp.Context.System) > 0 {
		sys := make([]ports.ContentBlock, len(cp.Context.System))
		for i, blk := range cp.Context.System {
			sys[i] = scrubContentBlock(blk, scrub)
		}
		cp.Context.System = sys
	}
	if len(cp.Context.Messages) > 0 {
		msgs := make([]ports.Message, len(cp.Context.Messages))
		for i, msg := range cp.Context.Messages {
			mCopy := msg
			if len(msg.Blocks) > 0 {
				blks := make([]ports.ContentBlock, len(msg.Blocks))
				for j, blk := range msg.Blocks {
					blks[j] = scrubContentBlock(blk, scrub)
				}
				mCopy.Blocks = blks
			}
			msgs[i] = mCopy
		}
		cp.Context.Messages = msgs
	}
}

func scrubToolCall(tc ports.ToolCall, scrub func(string) string) ports.ToolCall {
	out := cloneToolCall(tc)
	if len(out.Arguments) > 0 {
		out.Arguments = scrubJSONRawMessage(out.Arguments, scrub)
	}
	return out
}

func scrubContentBlock(blk ports.ContentBlock, scrub func(string) string) ports.ContentBlock {
	out := blk
	out.Text = scrub(out.Text)
	out.URL = scrub(out.URL)
	out.CacheControl = scrub(out.CacheControl)
	if blk.ToolCall != nil {
		c := scrubToolCall(*blk.ToolCall, scrub)
		out.ToolCall = &c
	}
	if blk.ToolOutput != nil {
		to := *blk.ToolOutput
		to.Content = scrub(to.Content)
		out.ToolOutput = &to
	}
	if len(blk.Data) > 0 {
		if isTextBlockMediaType(blk.MediaType) {
			out.Data = []byte(scrub(string(blk.Data)))
		} else {
			out.Data = slices.Clone(blk.Data)
		}
	}
	return out
}

func isTextBlockMediaType(mt string) bool {
	lower := strings.ToLower(strings.TrimSpace(mt))
	if idx := strings.IndexByte(lower, ';'); idx >= 0 {
		lower = strings.TrimSpace(lower[:idx])
	}
	if strings.HasPrefix(lower, "text/") {
		return true
	}
	switch lower {
	case "application/json", "application/xml", "application/yaml", "application/x-yaml":
		return true
	default:
		return false
	}
}

func scrubJSONRawMessage(raw json.RawMessage, scrub func(string) string) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return json.RawMessage(scrub(string(raw)))
	}
	scrubbed := scrubJSONValue(decoded, scrub)
	encoded, err := json.Marshal(scrubbed)
	if err != nil {
		return json.RawMessage(scrub(string(raw)))
	}
	return json.RawMessage(encoded)
}

func scrubJSONValue(v any, scrub func(string) string) any {
	switch x := v.(type) {
	case string:
		return scrub(x)
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = scrubJSONValue(elem, scrub)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, elem := range x {
			cleanKey := scrub(k)
			if isSensitiveJSONKey(k) {
				out[cleanKey] = redactJSONLeaves(elem, scrub)
				continue
			}
			out[cleanKey] = scrubJSONValue(elem, scrub)
		}
		return out
	default:
		return v
	}
}

func redactJSONLeaves(v any, scrub func(string) string) any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = redactJSONLeaves(elem, scrub)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, elem := range x {
			cleanKey := k
			if scrub != nil {
				cleanKey = scrub(k)
			}
			out[cleanKey] = redactJSONLeaves(elem, scrub)
		}
		return out
	default:
		return telemetry.RedactedPlaceholder
	}
}

var nonSecretTokenKeys = map[string]struct{}{
	"max_tokens":            {},
	"max_output_tokens":     {},
	"max_input_tokens":      {},
	"input_tokens":          {},
	"output_tokens":         {},
	"total_tokens":          {},
	"prompt_tokens":         {},
	"completion_tokens":     {},
	"cached_tokens":         {},
	"cache_tokens":          {},
	"cache_read_tokens":     {},
	"cache_creation_tokens": {},
	"reasoning_tokens":      {},
	"token_count":           {},
	"token_limit":           {},
	"token_budget":          {},
	"tokens_used":           {},
}

func normalizeSensitiveKey(raw string) string {
	runes := []rune(strings.TrimSpace(raw))
	if len(runes) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(runes) + 4)
	prevUnderscore := true
	prevLower := false
	prevUpper := false
	prevDigit := false
	for i, r := range runes {
		nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
		switch {
		case unicode.IsUpper(r):
			if !prevUnderscore && (prevLower || prevDigit || (prevUpper && nextLower)) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			prevUnderscore = false
			prevLower = false
			prevUpper = true
			prevDigit = false
		case unicode.IsLower(r):
			b.WriteRune(r)
			prevUnderscore = false
			prevLower = true
			prevUpper = false
			prevDigit = false
		case unicode.IsDigit(r):
			b.WriteRune(r)
			prevUnderscore = false
			prevLower = false
			prevUpper = false
			prevDigit = true
		default:
			if !prevUnderscore {
				b.WriteByte('_')
				prevUnderscore = true
			}
			prevLower = false
			prevUpper = false
			prevDigit = false
		}
	}
	return strings.Trim(b.String(), "_")
}

func isSensitiveJSONKey(raw string) bool {
	norm := normalizeSensitiveKey(raw)
	if norm == "" {
		return false
	}
	if _, benign := nonSecretTokenKeys[norm]; benign {
		return false
	}
	switch norm {
	case "password", "passwords", "passwd", "passphrase", "pwd", "pin",
		"secret", "secrets", "client_secret", "webhook_secret", "shared_secret",
		"api_key", "apikey", "x_api_key", "xapi_key", "private_key", "signing_key",
		"encryption_key", "master_key", "kms_key", "admin_key", "access_key",
		"apns_key", "key_material", "authorization", "proxy_authorization",
		"credential", "credentials", "fcm_credentials", "cookie", "set_cookie",
		"x_bf_vk", "token", "tokens", "pkce_verifier", "code_verifier",
		"vapid_private", "bifrost_admin":
		return true
	}
	parts := strings.Split(norm, "_")
	for _, p := range parts {
		switch p {
		case "password", "passwords", "passwd", "passphrase", "pwd",
			"secret", "secrets", "apikey", "credential", "credentials",
			"authorization", "cookie", "cookies":
			return true
		}
	}
	if strings.HasSuffix(norm, "_token") || strings.HasSuffix(norm, "_tokens") ||
		strings.HasSuffix(norm, "_api_key") || strings.HasSuffix(norm, "_private_key") ||
		strings.HasSuffix(norm, "_signing_key") || strings.HasSuffix(norm, "_access_key") ||
		strings.HasSuffix(norm, "_secret_key") || strings.HasSuffix(norm, "_encryption_key") ||
		strings.HasSuffix(norm, "_master_key") || strings.HasSuffix(norm, "_kms_key") ||
		strings.HasSuffix(norm, "_admin_key") || strings.HasSuffix(norm, "_apns_key") {
		return true
	}
	return false
}
