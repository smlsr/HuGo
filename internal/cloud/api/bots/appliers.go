package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// Cloud-to-bot command types enqueued by API-BOTS and applied on the bot side
// via RegisterAppliers (F4 sync command log).
const (
	CmdBotCreate          = "bot.create"
	CmdBotImport          = "bot.import"
	CmdBotUpdate          = "bot.update"
	CmdBotDelete          = "bot.delete"
	CmdBotInstructionsPut = "bot.instructions.put"
	CmdBotGrantsPut       = "bot.grants.put"
	CmdBotPlacementSet    = "bot.placement.set"
)

// BotCreatePayload is the JSON payload for CmdBotCreate.
type BotCreatePayload struct {
	Bot              botsstore.Bot               `json:"bot"`
	DefaultSelection *modelselect.ModelSelection `json:"default_selection,omitempty"`
}

// BotImportPayload is the JSON payload for CmdBotImport.
type BotImportPayload struct {
	Bot              botsstore.Bot               `json:"bot"`
	Grants           []botsstore.BotGrant        `json:"grants,omitempty"`
	DefaultSelection *modelselect.ModelSelection `json:"default_selection,omitempty"`
}

// BotUpdatePayload is the JSON payload for CmdBotUpdate.
type BotUpdatePayload struct {
	Bot              botsstore.Bot               `json:"bot"`
	BaseVersion      int64                       `json:"base_version"`
	DefaultSelection *modelselect.ModelSelection `json:"default_selection,omitempty"`
}

// BotDeletePayload is the JSON payload for CmdBotDelete.
type BotDeletePayload struct {
	BotID       string `json:"bot_id"`
	BaseVersion int64  `json:"base_version"`
}

// BotInstructionsPayload is the JSON payload for CmdBotInstructionsPut.
type BotInstructionsPayload struct {
	BotID        string `json:"bot_id"`
	Instructions string `json:"instructions"`
	BaseVersion  int64  `json:"base_version"`
	Version      int64  `json:"version"`
}

// BotGrantsPayload is the JSON payload for CmdBotGrantsPut.
type BotGrantsPayload struct {
	BotID       string               `json:"bot_id"`
	Grants      []botsstore.BotGrant `json:"grants"`
	BaseVersion int64                `json:"base_version"`
	Version     int64                `json:"version"`
}

// BotPlacementPayload is the JSON payload for CmdBotPlacementSet.
type BotPlacementPayload struct {
	BotID       string  `json:"bot_id"`
	Placement   string  `json:"placement"`
	ComputerID  *string `json:"computer_id,omitempty"`
	BaseVersion int64   `json:"base_version"`
	Version     int64   `json:"version"`
}

// ApplierDeps supplies the bot-side repositories consumed by RegisterAppliers.
type ApplierDeps struct {
	Bots   ports.BotRepo[botsstore.Bot]
	Grants ports.Repo[botsstore.BotGrant]
	Tx     ports.Tx
	Clock  ports.Clock
	Logger *slog.Logger
}

// RegisterAppliers registers all 7 bot configuration command appliers on reg so
// hugod / companion bots apply queued cloud bot mutations idempotently in cseq
// order (F4).
func RegisterAppliers(reg ports.Appliers, deps ApplierDeps) error {
	if reg == nil {
		return fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	if deps.Bots == nil {
		return fmt.Errorf("%w: bots repository is required", ports.ErrInvalidInput)
	}
	if deps.Clock == nil {
		deps.Clock = ports.RealClock{}
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}

	a := &botApplier{deps: deps}
	handlers := []struct {
		cmdType string
		fn      ports.CommandApplier
	}{
		{CmdBotCreate, a.applyCreate},
		{CmdBotImport, a.applyImport},
		{CmdBotUpdate, a.applyUpdate},
		{CmdBotDelete, a.applyDelete},
		{CmdBotInstructionsPut, a.applyInstructionsPut},
		{CmdBotGrantsPut, a.applyGrantsPut},
		{CmdBotPlacementSet, a.applyPlacementSet},
	}
	for _, h := range handlers {
		if err := reg.Register(h.cmdType, h.fn); err != nil {
			return fmt.Errorf("register %s: %w", h.cmdType, err)
		}
	}
	return nil
}

type botApplier struct {
	deps ApplierDeps
}

func (a *botApplier) inTx(ctx context.Context, fn func(context.Context) error) error {
	if a.deps.Tx == nil {
		return fn(ctx)
	}
	return a.deps.Tx.InTx(ctx, fn)
}

func (a *botApplier) withAccount(ctx context.Context, cmd ports.Command) (context.Context, string, bool) {
	if acct, ok := ports.AccountFromContext(ctx); ok && acct != "" {
		return ctx, acct, true
	}
	if cmd.AccountID != "" {
		return ports.WithAccount(ctx, cmd.AccountID), cmd.AccountID, true
	}
	return ctx, "", false
}

func (a *botApplier) applyCreate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, ok := a.withAccount(ctx, cmd)
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	}
	var p BotCreatePayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.Bot.ID == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	p.Bot.AccountID = acct
	if p.DefaultSelection != nil {
		p.Bot.Models = setDefaultSelectionInModels(p.Bot.Models, p.DefaultSelection)
	}

	err := a.inTx(ctx, func(txCtx context.Context) error {
		existing, gerr := a.deps.Bots.Get(txCtx, p.Bot.ID)
		if gerr == nil {
			// Idempotent replay when bot is already at or beyond this version.
			if existing.Version >= p.Bot.Version {
				return nil
			}
			return a.deps.Bots.Put(txCtx, p.Bot)
		}
		if !errors.Is(gerr, ports.ErrNotFound) {
			return gerr
		}
		return a.deps.Bots.Put(txCtx, p.Bot)
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	return appliedResult(p.Bot.ID, p.Bot.Version), nil
}

func (a *botApplier) applyImport(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, ok := a.withAccount(ctx, cmd)
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	}
	var p BotImportPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.Bot.ID == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	p.Bot.AccountID = acct
	p.Bot.Models = scrubModelsJSON(p.Bot.Models)
	if p.DefaultSelection != nil {
		p.Bot.Models = setDefaultSelectionInModels(p.Bot.Models, p.DefaultSelection)
	}
	grants := make([]botsstore.BotGrant, 0, len(p.Grants))
	for _, g := range p.Grants {
		g.AccountID = acct
		g.BotID = p.Bot.ID
		grants = append(grants, g)
	}

	err := a.inTx(ctx, func(txCtx context.Context) error {
		if err := a.deps.Bots.Put(txCtx, p.Bot); err != nil {
			return err
		}
		if len(grants) > 0 && a.deps.Grants != nil {
			return replaceGrants(txCtx, a.deps.Grants, p.Bot.ID, grants)
		}
		return nil
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	return appliedResult(p.Bot.ID, p.Bot.Version), nil
}

func (a *botApplier) applyUpdate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, ok := a.withAccount(ctx, cmd)
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	}
	var p BotUpdatePayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.Bot.ID == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	p.Bot.AccountID = acct
	if p.DefaultSelection != nil {
		p.Bot.Models = setDefaultSelectionInModels(p.Bot.Models, p.DefaultSelection)
	}

	var rejectedReason string
	err := a.inTx(ctx, func(txCtx context.Context) error {
		existing, gerr := a.deps.Bots.Get(txCtx, p.Bot.ID)
		if errors.Is(gerr, ports.ErrNotFound) {
			rejectedReason = "bot_not_found"
			return nil
		}
		if gerr != nil {
			return gerr
		}
		if existing.DeletedAt != nil {
			rejectedReason = "bot_deleted"
			return nil
		}
		if existing.Version >= p.Bot.Version {
			// Already applied at or beyond target version (idempotent replay).
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		return a.deps.Bots.Put(txCtx, p.Bot)
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.Bot.ID, p.Bot.Version), nil
}

func (a *botApplier) applyDelete(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, _, ok := a.withAccount(ctx, cmd)
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	}
	var p BotDeletePayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.BotID == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}

	err := a.inTx(ctx, func(txCtx context.Context) error {
		if derr := a.deps.Bots.Delete(txCtx, p.BotID); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
			return derr
		}
		return nil
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	return appliedResult(p.BotID, p.BaseVersion+1), nil
}

func (a *botApplier) applyInstructionsPut(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, _, ok := a.withAccount(ctx, cmd)
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	}
	var p BotInstructionsPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.BotID == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}

	var rejectedReason string
	err := a.inTx(ctx, func(txCtx context.Context) error {
		existing, gerr := a.deps.Bots.Get(txCtx, p.BotID)
		if errors.Is(gerr, ports.ErrNotFound) {
			rejectedReason = "bot_not_found"
			return nil
		}
		if gerr != nil {
			return gerr
		}
		if existing.DeletedAt != nil {
			rejectedReason = "bot_deleted"
			return nil
		}
		targetVersion := p.Version
		if targetVersion <= 0 {
			targetVersion = existing.Version + 1
		}
		if existing.Version >= targetVersion {
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		existing.Instructions = p.Instructions
		existing.Version = targetVersion
		return a.deps.Bots.Put(txCtx, existing)
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.BotID, p.Version), nil
}

func (a *botApplier) applyGrantsPut(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, ok := a.withAccount(ctx, cmd)
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	}
	var p BotGrantsPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.BotID == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}

	grants := make([]botsstore.BotGrant, 0, len(p.Grants))
	for _, g := range p.Grants {
		g.AccountID = acct
		g.BotID = p.BotID
		grants = append(grants, g)
	}

	var rejectedReason string
	err := a.inTx(ctx, func(txCtx context.Context) error {
		existing, gerr := a.deps.Bots.Get(txCtx, p.BotID)
		if errors.Is(gerr, ports.ErrNotFound) {
			rejectedReason = "bot_not_found"
			return nil
		}
		if gerr != nil {
			return gerr
		}
		if existing.DeletedAt != nil {
			rejectedReason = "bot_deleted"
			return nil
		}
		targetVersion := p.Version
		if targetVersion <= 0 {
			targetVersion = existing.Version + 1
		}
		if existing.Version >= targetVersion {
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		existing.Version = targetVersion
		if err := a.deps.Bots.Put(txCtx, existing); err != nil {
			return err
		}
		if a.deps.Grants != nil {
			return replaceGrants(txCtx, a.deps.Grants, p.BotID, grants)
		}
		return nil
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.BotID, p.Version), nil
}

func (a *botApplier) applyPlacementSet(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, _, ok := a.withAccount(ctx, cmd)
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	}
	var p BotPlacementPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || p.BotID == "" || !validPlacements[p.Placement] {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}

	var rejectedReason string
	err := a.inTx(ctx, func(txCtx context.Context) error {
		existing, gerr := a.deps.Bots.Get(txCtx, p.BotID)
		if errors.Is(gerr, ports.ErrNotFound) {
			rejectedReason = "bot_not_found"
			return nil
		}
		if gerr != nil {
			return gerr
		}
		if existing.DeletedAt != nil {
			rejectedReason = "bot_deleted"
			return nil
		}
		targetVersion := p.Version
		if targetVersion <= 0 {
			targetVersion = existing.Version + 1
		}
		if existing.Version >= targetVersion {
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		existing.Placement = p.Placement
		existing.ComputerID = p.ComputerID
		existing.Version = targetVersion
		return a.deps.Bots.Put(txCtx, existing)
	})
	if err != nil {
		return ports.CommandResult{}, err
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.BotID, p.Version), nil
}

func replaceGrants(ctx context.Context, repo ports.Repo[botsstore.BotGrant], botID string, grants []botsstore.BotGrant) error {
	if replacer, ok := repo.(botGrantReplacer); ok {
		return replacer.ReplaceForBot(ctx, botID, grants)
	}
	page, err := repo.List(ctx, ports.ListOpts{
		Limit:  ports.MaxPageLimit,
		Filter: map[string]string{"bot_id": botID},
	})
	if err != nil {
		return err
	}
	for _, old := range page.Items {
		if old.BotID == botID {
			if err := repo.Delete(ctx, old.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		}
	}
	for _, g := range grants {
		if err := repo.Put(ctx, g); err != nil {
			return err
		}
	}
	return nil
}

func appliedResult(botID string, version int64) ports.CommandResult {
	data, _ := json.Marshal(map[string]any{
		"bot_id":  botID,
		"version": version,
	})
	return ports.CommandResult{Data: data}
}
