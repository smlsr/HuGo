package skills

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	skillfiles "github.com/hugo-ai/hugo/internal/skills/files"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// FilePutCommandPayload is the cloud-to-bot command payload for `skill.file.put`.
type FilePutCommandPayload struct {
	SkillID     string `json:"skill_id"`
	Path        string `json:"path"`
	ContentB64  string `json:"content_base64"`
	ContentType string `json:"content_type,omitempty"`
	Executable  bool   `json:"executable,omitempty"`
	Author      string `json:"author,omitempty"`
	Revision    int    `json:"revision,omitempty"`
	Digest      string `json:"digest,omitempty"`
}

// FileDeleteCommandPayload is the cloud-to-bot command payload for `skill.file.delete`.
type FileDeleteCommandPayload struct {
	SkillID  string `json:"skill_id"`
	Path     string `json:"path"`
	Author   string `json:"author,omitempty"`
	Revision int    `json:"revision,omitempty"`
	Digest   string `json:"digest,omitempty"`
}

// ScriptApproveCommandPayload is the cloud-to-bot command payload for `skill.script.approve`.
type ScriptApproveCommandPayload struct {
	ApprovalID   string    `json:"approval_id"`
	SkillID      string    `json:"skill_id"`
	ScriptPath   string    `json:"script_path"`
	ScriptSHA256 string    `json:"script_sha256"`
	Runtime      string    `json:"runtime"`
	ApprovedBy   string    `json:"approved_by"`
	ApprovedAt   time.Time `json:"approved_at"`
}

// ScriptRevokeCommandPayload is the cloud-to-bot command payload for `skill.script.revoke`.
type ScriptRevokeCommandPayload struct {
	ApprovalID string    `json:"approval_id"`
	SkillID    string    `json:"skill_id"`
	RevokedAt  time.Time `json:"revoked_at"`
	RevokedBy  string    `json:"revoked_by,omitempty"`
}

// BotAttachCommandPayload is the cloud-to-bot command payload for `skill.bot.attach`.
type BotAttachCommandPayload struct {
	BotID   string `json:"bot_id"`
	SkillID string `json:"skill_id"`
	GrantID string `json:"grant_id,omitempty"`
	Author  string `json:"author,omitempty"`
}

// BotDetachCommandPayload is the cloud-to-bot command payload for `skill.bot.detach`.
type BotDetachCommandPayload struct {
	BotID   string `json:"bot_id"`
	SkillID string `json:"skill_id"`
	Author  string `json:"author,omitempty"`
}

// NewLocalHandler constructs a bot-side local HTTP handler (hugod) serving all
// 17 skills operations directly against local repositories without cloud
// command enqueueing or tunnel forwarding.
func NewLocalHandler(cfg Config) (*Handler, error) {
	cfg.LocalMode = true
	return New(cfg)
}

// RegisterAppliers registers all 10 bot-side skills command appliers onto
// appliers: skill.create, skill.update, skill.delete, skill.rollback (via
// internal/skills/store) plus CR-003 skill.file.put, skill.file.delete,
// skill.script.approve, skill.script.revoke, skill.bot.attach, and
// skill.bot.detach.
func RegisterAppliers(appliers ports.Appliers, h *Handler) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	if h == nil || h.store == nil {
		return fmt.Errorf("%w: skills handler is required", ports.ErrInvalidInput)
	}

	if err := skillstore.RegisterAppliers(appliers, h.store); err != nil {
		return fmt.Errorf("skills api: register core skill appliers: %w", err)
	}

	if err := appliers.Register(CmdSkillFilePut, h.applyFilePutCommand); err != nil {
		return err
	}
	if err := appliers.Register(CmdSkillFileDelete, h.applyFileDeleteCommand); err != nil {
		return err
	}
	if err := appliers.Register(CmdSkillScriptApprove, h.applyScriptApproveCommand); err != nil {
		return err
	}
	if err := appliers.Register(CmdSkillScriptRevoke, h.applyScriptRevokeCommand); err != nil {
		return err
	}
	if err := appliers.Register(CmdSkillBotAttach, h.applyBotAttachCommand); err != nil {
		return err
	}
	if err := appliers.Register(CmdSkillBotDetach, h.applyBotDetachCommand); err != nil {
		return err
	}
	return nil
}

func (h *Handler) commandContext(ctx context.Context, cmd ports.Command) (context.Context, string, error) {
	acct := strings.TrimSpace(cmd.AccountID)
	if acct == "" {
		if fromCtx, ok := ports.AccountFromContext(ctx); ok {
			acct = strings.TrimSpace(fromCtx)
		}
	}
	if acct == "" {
		return ctx, "", fmt.Errorf("%w: command account_id is required", ports.ErrInvalidInput)
	}
	return ports.WithAccount(ctx, acct), acct, nil
}

func commandIdempotencyKey(cmd ports.Command) string {
	if cmd.CSeq > 0 {
		return fmt.Sprintf("cmd:%s:%d", cmd.DeviceID, cmd.CSeq)
	}
	return ""
}

func (h *Handler) applyFilePutCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := h.commandContext(ctx, cmd)
	if err != nil {
		return rejectedCommandResult(err), nil
	}

	var p FilePutCommandPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		h.logOp(ctx, acct, "", "applier_invalid_payload")
		return rejectedCommandResult(fmt.Errorf("invalid %s payload: %w", CmdSkillFilePut, err)), nil
	}

	cleanPath, err := skillfiles.ValidatePath(strings.TrimSpace(p.Path))
	if err != nil {
		h.logOp(ctx, acct, "", "applier_validation_error")
		return rejectedCommandResult(err), nil
	}
	data, err := base64.StdEncoding.DecodeString(p.ContentB64)
	if err != nil {
		h.logOp(ctx, acct, "", "applier_validation_error")
		return rejectedCommandResult(fmt.Errorf("invalid content_base64: %w", err)), nil
	}

	wantSum := sha256.Sum256(data)
	wantHex := hex.EncodeToString(wantSum[:])

	const maxCASAttempts = 3
	var botID string
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		sk, err := h.getOwnedSkill(ctx, acct, p.SkillID)
		if err != nil {
			h.logOp(ctx, acct, "", outcomeFromErr(err))
			return commandOutcomeForErr(err)
		}
		botID = derefString(sk.BotID)

		// Idempotent replay check: if the exact same file bytes already exist at
		// the skill's current revision, succeed without creating a duplicate bump.
		if existing, gErr := h.readSkillBundleFile(ctx, sk, sk.Revision, cleanPath); gErr == nil {
			if strings.EqualFold(existing.Meta.SHA256, wantHex) && existing.Meta.Executable == p.Executable {
				h.logOp(ctx, acct, botID, "ok")
				return okCommandResult(map[string]any{
					"skill_id": sk.ID,
					"path":     cleanPath,
					"revision": sk.Revision,
					"digest":   sk.Digest,
				}), nil
			}
		}

		updated, _, err := h.putBundleFile(ctx, sk, bundleFilePutArgs{
			Path:           cleanPath,
			Content:        data,
			ContentType:    p.ContentType,
			Executable:     p.Executable,
			BaseRevision:   sk.Revision,
			Author:         nonEmpty(p.Author, "sync"),
			IdempotencyKey: commandIdempotencyKey(cmd),
		})
		if err != nil {
			if errors.Is(err, ports.ErrConflict) && attempt+1 < maxCASAttempts {
				continue
			}
			h.logOp(ctx, acct, botID, outcomeFromErr(err))
			return commandOutcomeForErr(err)
		}

		h.logOp(ctx, acct, botID, "ok")
		return okCommandResult(map[string]any{
			"skill_id": updated.ID,
			"path":     cleanPath,
			"revision": updated.Revision,
			"digest":   updated.Digest,
		}), nil
	}
	return ports.CommandResult{}, ports.ErrConflict
}

func (h *Handler) applyFileDeleteCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := h.commandContext(ctx, cmd)
	if err != nil {
		return rejectedCommandResult(err), nil
	}

	var p FileDeleteCommandPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		h.logOp(ctx, acct, "", "applier_invalid_payload")
		return rejectedCommandResult(fmt.Errorf("invalid %s payload: %w", CmdSkillFileDelete, err)), nil
	}

	cleanPath, err := skillfiles.ValidatePath(strings.TrimSpace(p.Path))
	if err != nil || cleanPath == "SKILL.md" {
		h.logOp(ctx, acct, "", "applier_validation_error")
		return rejectedCommandResult(fmt.Errorf("invalid delete path %q", p.Path)), nil
	}

	const maxCASAttempts = 3
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		sk, err := h.getOwnedSkill(ctx, acct, p.SkillID)
		if err != nil {
			h.logOp(ctx, acct, "", outcomeFromErr(err))
			return commandOutcomeForErr(err)
		}
		botID := derefString(sk.BotID)

		updated, err := h.deleteBundleFile(ctx, sk, cleanPath, sk.Revision, nonEmpty(p.Author, "sync"), commandIdempotencyKey(cmd))
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				// Idempotent replay: file is already absent from the bundle.
				h.logOp(ctx, acct, botID, "ok")
				return okCommandResult(map[string]any{
					"skill_id": sk.ID,
					"path":     cleanPath,
					"revision": sk.Revision,
					"digest":   sk.Digest,
				}), nil
			}
			if errors.Is(err, ports.ErrConflict) && attempt+1 < maxCASAttempts {
				continue
			}
			h.logOp(ctx, acct, botID, outcomeFromErr(err))
			return commandOutcomeForErr(err)
		}

		h.logOp(ctx, acct, botID, "ok")
		return okCommandResult(map[string]any{
			"skill_id": updated.ID,
			"path":     cleanPath,
			"revision": updated.Revision,
			"digest":   updated.Digest,
		}), nil
	}
	return ports.CommandResult{}, ports.ErrConflict
}

func (h *Handler) applyScriptApproveCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := h.commandContext(ctx, cmd)
	if err != nil {
		return rejectedCommandResult(err), nil
	}
	if h.scriptApprovals == nil {
		return ports.CommandResult{}, errors.New("script approvals store unavailable")
	}

	var p ScriptApproveCommandPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		h.logOp(ctx, acct, "", "applier_invalid_payload")
		return rejectedCommandResult(fmt.Errorf("invalid %s payload: %w", CmdSkillScriptApprove, err)), nil
	}

	rt := ports.SkillScriptRuntime(strings.ToLower(strings.TrimSpace(p.Runtime)))
	if !rt.Valid() {
		return rejectedCommandResult(fmt.Errorf("invalid runtime %q", p.Runtime)), nil
	}
	approvedAt := p.ApprovedAt
	if approvedAt.IsZero() {
		approvedAt = h.clock.Now().UTC()
	}

	approval := ports.SkillScriptApproval{
		ID:           nonEmpty(p.ApprovalID, h.newID()),
		AccountID:    acct,
		SkillID:      p.SkillID,
		ScriptPath:   p.ScriptPath,
		ScriptSHA256: strings.ToLower(strings.TrimSpace(p.ScriptSHA256)),
		Runtime:      rt,
		ApprovedBy:   nonEmpty(p.ApprovedBy, "00000000000000000000000000"),
		ApprovedAt:   approvedAt.UTC(),
	}
	if err := h.scriptApprovals.Record(ctx, approval); err != nil {
		h.logOp(ctx, acct, "", outcomeFromErr(err))
		return commandOutcomeForErr(err)
	}

	h.logOp(ctx, acct, "", "ok")
	return okCommandResult(map[string]any{
		"approval_id":   approval.ID,
		"skill_id":      approval.SkillID,
		"script_path":   approval.ScriptPath,
		"script_sha256": approval.ScriptSHA256,
	}), nil
}

func (h *Handler) applyScriptRevokeCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := h.commandContext(ctx, cmd)
	if err != nil {
		return rejectedCommandResult(err), nil
	}
	if h.scriptApprovals == nil {
		return ports.CommandResult{}, errors.New("script approvals store unavailable")
	}

	var p ScriptRevokeCommandPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		h.logOp(ctx, acct, "", "applier_invalid_payload")
		return rejectedCommandResult(fmt.Errorf("invalid %s payload: %w", CmdSkillScriptRevoke, err)), nil
	}

	revokedAt := p.RevokedAt
	if revokedAt.IsZero() {
		revokedAt = h.clock.Now().UTC()
	}
	if err := h.scriptApprovals.Revoke(ctx, p.ApprovalID, revokedAt.UTC()); err != nil && !errors.Is(err, ports.ErrNotFound) {
		h.logOp(ctx, acct, "", outcomeFromErr(err))
		return commandOutcomeForErr(err)
	}

	h.logOp(ctx, acct, "", "ok")
	return okCommandResult(map[string]any{
		"approval_id": p.ApprovalID,
		"skill_id":    p.SkillID,
		"revoked":     true,
	}), nil
}

func (h *Handler) applyBotAttachCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := h.commandContext(ctx, cmd)
	if err != nil {
		return rejectedCommandResult(err), nil
	}
	if h.filesMgr == nil || h.grants == nil {
		return ports.CommandResult{}, errors.New("bot skill grants store unavailable")
	}

	var p BotAttachCommandPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		h.logOp(ctx, acct, "", "applier_invalid_payload")
		return rejectedCommandResult(fmt.Errorf("invalid %s payload: %w", CmdSkillBotAttach, err)), nil
	}

	grant, err := h.filesMgr.AttachBotSkill(ctx, p.BotID, p.SkillID)
	if err != nil {
		h.logOp(ctx, acct, p.BotID, outcomeFromErr(err))
		return commandOutcomeForErr(err)
	}

	h.logOp(ctx, acct, p.BotID, "ok")
	return okCommandResult(map[string]any{
		"bot_id":   p.BotID,
		"skill_id": p.SkillID,
		"grant_id": grant.ID,
		"attached": true,
	}), nil
}

func (h *Handler) applyBotDetachCommand(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, err := h.commandContext(ctx, cmd)
	if err != nil {
		return rejectedCommandResult(err), nil
	}
	if h.filesMgr == nil || h.grants == nil {
		return ports.CommandResult{}, errors.New("bot skill grants store unavailable")
	}

	var p BotDetachCommandPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		h.logOp(ctx, acct, "", "applier_invalid_payload")
		return rejectedCommandResult(fmt.Errorf("invalid %s payload: %w", CmdSkillBotDetach, err)), nil
	}

	if err := h.filesMgr.DetachBotSkill(ctx, p.BotID, p.SkillID); err != nil {
		h.logOp(ctx, acct, p.BotID, outcomeFromErr(err))
		return commandOutcomeForErr(err)
	}

	h.logOp(ctx, acct, p.BotID, "ok")
	return okCommandResult(map[string]any{
		"bot_id":   p.BotID,
		"skill_id": p.SkillID,
		"attached": false,
	}), nil
}

func okCommandResult(body any) ports.CommandResult {
	raw, _ := json.Marshal(body)
	return ports.CommandResult{
		Rejected: false,
		Data:     raw,
	}
}

func rejectedCommandResult(err error) ports.CommandResult {
	msg := "command rejected"
	if err != nil {
		msg = err.Error()
	}
	return ports.CommandResult{
		Rejected: true,
		Reason:   msg,
	}
}

func commandOutcomeForErr(err error) (ports.CommandResult, error) {
	switch {
	case errors.Is(err, ports.ErrNotFound),
		errors.Is(err, ports.ErrConflict),
		errors.Is(err, ports.ErrInvalidInput),
		errors.Is(err, ports.ErrPathEscape):
		return rejectedCommandResult(err), nil
	default:
		return ports.CommandResult{}, err
	}
}

func nonEmpty(val, fallback string) string {
	if strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	return fallback
}
