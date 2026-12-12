package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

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
	if deps.Grants == nil {
		return fmt.Errorf("%w: grants repository is required", ports.ErrInvalidInput)
	}
	if deps.Clock == nil {
		deps.Clock = ports.RealClock{}
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}

	a := &botApplier{
		deps:        deps,
		deletedBots: make(map[string]struct{}),
	}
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

	// deletedBots records bots deleted through this applier instance so
	// replayed create/import commands cannot resurrect deleted bots even on
	// non-versioned in-memory repos that hard-delete rows on Delete.
	delMu       sync.RWMutex
	deletedBots map[string]struct{}
}

func (a *botApplier) markDeleted(accountID, botID string) {
	a.delMu.Lock()
	a.deletedBots[accountID+"\x00"+botID] = struct{}{}
	a.delMu.Unlock()
}

func (a *botApplier) isDeleted(accountID, botID string) bool {
	a.delMu.RLock()
	_, ok := a.deletedBots[accountID+"\x00"+botID]
	a.delMu.RUnlock()
	return ok
}

func (a *botApplier) inTx(ctx context.Context, fn func(context.Context) error) error {
	if a.deps.Tx == nil {
		return fn(ctx)
	}
	return a.deps.Tx.InTx(ctx, fn)
}

func (a *botApplier) resolveAccount(
	ctx context.Context,
	cmd ports.Command,
	payloadAccountID string,
) (context.Context, string, string) {
	ctxAcct, hasCtx := ports.AccountFromContext(ctx)
	ctxAcct = strings.TrimSpace(ctxAcct)
	cmdAcct := strings.TrimSpace(cmd.AccountID)
	payloadAcct := strings.TrimSpace(payloadAccountID)

	if hasCtx && ctxAcct != "" && cmdAcct != "" && ctxAcct != cmdAcct {
		return ctx, "", "account_mismatch"
	}

	acct := ctxAcct
	if acct == "" {
		acct = cmdAcct
	}
	if acct == "" {
		return ctx, "", "missing_account"
	}
	if payloadAcct != "" && payloadAcct != acct {
		return ctx, "", "account_mismatch"
	}
	return ports.WithAccount(ctx, acct), acct, ""
}

func classifyApplierError(err error) (ports.CommandResult, error) {
	switch {
	case errors.Is(err, ports.ErrConflict):
		return ports.CommandResult{Rejected: true, Reason: "version_conflict"}, nil
	case errors.Is(err, ports.ErrInvalidInput):
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	case errors.Is(err, ports.ErrNotFound):
		return ports.CommandResult{Rejected: true, Reason: "bot_not_found"}, nil
	case errors.Is(err, ports.ErrMissingAccount):
		return ports.CommandResult{Rejected: true, Reason: "missing_account"}, nil
	default:
		return ports.CommandResult{}, err
	}
}

func putBotInitial(ctx context.Context, repo ports.BotRepo[botsstore.Bot], bot botsstore.Bot) error {
	if vr, ok := repo.(ports.VersionedRepo[botsstore.Bot]); ok {
		return vr.PutIfVersion(ctx, bot, 0)
	}
	return repo.Put(ctx, bot)
}

func putBotUpdated(ctx context.Context, repo ports.BotRepo[botsstore.Bot], bot botsstore.Bot, baseVersion int64) error {
	if vr, ok := repo.(ports.VersionedRepo[botsstore.Bot]); ok {
		return vr.PutIfVersion(ctx, bot, baseVersion)
	}
	return repo.Put(ctx, bot)
}

func (a *botApplier) applyCreate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	var p BotCreatePayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || strings.TrimSpace(p.Bot.ID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	ctx, acct, rejectReason := a.resolveAccount(ctx, cmd, p.Bot.AccountID)
	if rejectReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}
	p.Bot.AccountID = acct
	if p.Bot.Version < 1 {
		p.Bot.Version = 1
	}
	if p.DefaultSelection != nil {
		p.Bot.Models = setDefaultSelectionInModels(p.Bot.Models, p.DefaultSelection)
	}

	var (
		rejectedReason string
		appliedVersion = p.Bot.Version
	)
	err := a.inTx(ctx, func(txCtx context.Context) error {
		existing, gerr := a.deps.Bots.Get(txCtx, p.Bot.ID)
		if gerr == nil {
			if existing.DeletedAt != nil {
				rejectedReason = "bot_deleted"
				return nil
			}
			if existing.Version >= p.Bot.Version {
				// Idempotent replay when bot is already at or beyond this version.
				appliedVersion = existing.Version
				return nil
			}
			rejectedReason = "version_conflict"
			return nil
		}
		if !errors.Is(gerr, ports.ErrNotFound) {
			return gerr
		}
		if a.isDeleted(acct, p.Bot.ID) {
			rejectedReason = "bot_deleted"
			return nil
		}
		if perr := putBotInitial(txCtx, a.deps.Bots, p.Bot); perr != nil {
			if errors.Is(perr, ports.ErrConflict) {
				// Soft-deleted or concurrently created row already occupies this ID.
				rejectedReason = "bot_deleted_or_exists"
				return nil
			}
			return perr
		}
		return nil
	})
	if err != nil {
		return classifyApplierError(err)
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.Bot.ID, appliedVersion), nil
}

func (a *botApplier) applyImport(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	var p BotImportPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || strings.TrimSpace(p.Bot.ID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	ctx, acct, rejectReason := a.resolveAccount(ctx, cmd, p.Bot.AccountID)
	if rejectReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}
	p.Bot.AccountID = acct
	if p.Bot.Version < 1 {
		p.Bot.Version = 1
	}
	p.Bot.Models = scrubModelsJSON(p.Bot.Models)
	if p.DefaultSelection != nil {
		p.Bot.Models = setDefaultSelectionInModels(p.Bot.Models, p.DefaultSelection)
	}

	grants, greason := sanitizeApplierGrants(acct, p.Bot.ID, p.Grants, a.deps.Clock, true)
	if greason != "" {
		return ports.CommandResult{Rejected: true, Reason: greason}, nil
	}
	if len(grants) > 0 && a.deps.Grants == nil {
		return ports.CommandResult{}, fmt.Errorf("%w: grants repository is not configured", errServiceUnavailable)
	}

	var (
		rejectedReason string
		appliedVersion = p.Bot.Version
	)
	err := a.inTx(ctx, func(txCtx context.Context) error {
		existing, gerr := a.deps.Bots.Get(txCtx, p.Bot.ID)
		if gerr == nil {
			if existing.DeletedAt != nil {
				rejectedReason = "bot_deleted"
				return nil
			}
			if existing.Version >= p.Bot.Version {
				// Idempotent replay: never overwrite newer versions or replace grants on replay.
				appliedVersion = existing.Version
				return nil
			}
			rejectedReason = "version_conflict"
			return nil
		}
		if !errors.Is(gerr, ports.ErrNotFound) {
			return gerr
		}
		if a.isDeleted(acct, p.Bot.ID) {
			rejectedReason = "bot_deleted"
			return nil
		}
		if perr := putBotInitial(txCtx, a.deps.Bots, p.Bot); perr != nil {
			if errors.Is(perr, ports.ErrConflict) {
				rejectedReason = "bot_deleted_or_exists"
				return nil
			}
			return perr
		}
		if len(grants) > 0 {
			return replaceGrants(txCtx, a.deps.Grants, p.Bot.ID, grants, a.deps.Clock)
		}
		return nil
	})
	if err != nil {
		return classifyApplierError(err)
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.Bot.ID, appliedVersion), nil
}

func (a *botApplier) applyUpdate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	var p BotUpdatePayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || strings.TrimSpace(p.Bot.ID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	ctx, acct, rejectReason := a.resolveAccount(ctx, cmd, p.Bot.AccountID)
	if rejectReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}
	p.Bot.AccountID = acct
	if p.DefaultSelection != nil {
		p.Bot.Models = setDefaultSelectionInModels(p.Bot.Models, p.DefaultSelection)
	}

	var (
		rejectedReason string
		appliedVersion = p.Bot.Version
	)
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
			appliedVersion = existing.Version
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		expectedBase := existing.Version
		if p.BaseVersion > 0 {
			expectedBase = p.BaseVersion
		}
		return putBotUpdated(txCtx, a.deps.Bots, p.Bot, expectedBase)
	})
	if err != nil {
		return classifyApplierError(err)
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.Bot.ID, appliedVersion), nil
}

func (a *botApplier) applyDelete(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	var p BotDeletePayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || strings.TrimSpace(p.BotID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	ctx, acct, rejectReason := a.resolveAccount(ctx, cmd, "")
	if rejectReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}

	var (
		rejectedReason string
		appliedVersion = p.BaseVersion + 1
	)
	err := a.inTx(ctx, func(txCtx context.Context) error {
		existing, gerr := a.deps.Bots.Get(txCtx, p.BotID)
		if errors.Is(gerr, ports.ErrNotFound) {
			a.markDeleted(acct, p.BotID)
			return nil
		}
		if gerr != nil {
			return gerr
		}
		if existing.DeletedAt != nil {
			a.markDeleted(acct, p.BotID)
			appliedVersion = existing.Version
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		appliedVersion = existing.Version + 1
		if derr := a.deps.Bots.Delete(txCtx, p.BotID); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
			return derr
		}
		a.markDeleted(acct, p.BotID)
		return nil
	})
	if err != nil {
		return classifyApplierError(err)
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.BotID, appliedVersion), nil
}

func (a *botApplier) applyInstructionsPut(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	var p BotInstructionsPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || strings.TrimSpace(p.BotID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	ctx, _, rejectReason := a.resolveAccount(ctx, cmd, "")
	if rejectReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}

	var (
		rejectedReason string
		appliedVersion = p.Version
	)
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
		appliedVersion = targetVersion
		if existing.Version >= targetVersion {
			appliedVersion = existing.Version
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		expectedBase := existing.Version
		if p.BaseVersion > 0 {
			expectedBase = p.BaseVersion
		}
		existing.Instructions = p.Instructions
		existing.Version = targetVersion
		return putBotUpdated(txCtx, a.deps.Bots, existing, expectedBase)
	})
	if err != nil {
		return classifyApplierError(err)
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.BotID, appliedVersion), nil
}

func (a *botApplier) applyGrantsPut(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	var p BotGrantsPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || strings.TrimSpace(p.BotID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	ctx, acct, rejectReason := a.resolveAccount(ctx, cmd, "")
	if rejectReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}
	if a.deps.Grants == nil {
		return ports.CommandResult{}, fmt.Errorf("%w: grants repository is not configured", errServiceUnavailable)
	}

	grants, greason := sanitizeApplierGrants(acct, p.BotID, p.Grants, a.deps.Clock, false)
	if greason != "" {
		return ports.CommandResult{Rejected: true, Reason: greason}, nil
	}

	var (
		rejectedReason string
		appliedVersion = p.Version
	)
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
		appliedVersion = targetVersion
		if existing.Version >= targetVersion {
			appliedVersion = existing.Version
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		expectedBase := existing.Version
		if p.BaseVersion > 0 {
			expectedBase = p.BaseVersion
		}
		existing.Version = targetVersion
		if err := putBotUpdated(txCtx, a.deps.Bots, existing, expectedBase); err != nil {
			return err
		}
		return replaceGrants(txCtx, a.deps.Grants, p.BotID, grants, a.deps.Clock)
	})
	if err != nil {
		return classifyApplierError(err)
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.BotID, appliedVersion), nil
}

func (a *botApplier) applyPlacementSet(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	var p BotPlacementPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil || strings.TrimSpace(p.BotID) == "" || !validPlacements[p.Placement] {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	ctx, _, rejectReason := a.resolveAccount(ctx, cmd, "")
	if rejectReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}

	var (
		rejectedReason string
		appliedVersion = p.Version
	)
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
		appliedVersion = targetVersion
		if existing.Version >= targetVersion {
			appliedVersion = existing.Version
			return nil
		}
		if p.BaseVersion > 0 && existing.Version != p.BaseVersion {
			rejectedReason = "version_conflict"
			return nil
		}
		expectedBase := existing.Version
		if p.BaseVersion > 0 {
			expectedBase = p.BaseVersion
		}
		existing.Placement = p.Placement
		existing.ComputerID = p.ComputerID
		existing.Version = targetVersion
		return putBotUpdated(txCtx, a.deps.Bots, existing, expectedBase)
	})
	if err != nil {
		return classifyApplierError(err)
	}
	if rejectedReason != "" {
		return ports.CommandResult{Rejected: true, Reason: rejectedReason}, nil
	}
	return appliedResult(p.BotID, appliedVersion), nil
}

func sanitizeApplierGrants(
	accountID string,
	botID string,
	raw []botsstore.BotGrant,
	clk ports.Clock,
	stripSecrets bool,
) ([]botsstore.BotGrant, string) {
	if len(raw) > maxGrantsPerBot {
		return nil, "invalid_payload"
	}
	out := make([]botsstore.BotGrant, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, g := range raw {
		if gAcct := strings.TrimSpace(g.AccountID); gAcct != "" && gAcct != accountID {
			return nil, "account_mismatch"
		}
		kind := strings.ToLower(strings.TrimSpace(g.Kind))
		ref := strings.TrimSpace(g.Ref)
		if stripSecrets && (kind == "credential" || kind == "secret") {
			continue
		}
		if !grantKindPattern.MatchString(kind) || len(ref) == 0 || len(ref) > maxGrantRefLength {
			return nil, "invalid_payload"
		}
		dedupKey := kind + "\x00" + ref
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		id := strings.TrimSpace(g.ID)
		if id == "" {
			id = botsstore.NewULID(clk)
		}
		out = append(out, botsstore.BotGrant{
			ID:        id,
			AccountID: accountID,
			BotID:     botID,
			Kind:      kind,
			Ref:       ref,
		})
	}
	return out, ""
}

const maxPaginationPages = 1000

func listAllBotGrants(ctx context.Context, repo ports.Repo[botsstore.BotGrant], botID string) ([]botsstore.BotGrant, error) {
	if lister, ok := repo.(botGrantLister); ok {
		items, err := lister.ListByBot(ctx, botID)
		if err != nil {
			return nil, err
		}
		if items == nil {
			return []botsstore.BotGrant{}, nil
		}
		return items, nil
	}

	var (
		out    []botsstore.BotGrant
		cursor string
	)
	for pageNum := 0; pageNum < maxPaginationPages; pageNum++ {
		page, err := repo.List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		for _, g := range page.Items {
			if g.BotID == botID {
				out = append(out, g)
			}
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	if out == nil {
		return []botsstore.BotGrant{}, nil
	}
	return out, nil
}

func replaceGrants(
	ctx context.Context,
	repo ports.Repo[botsstore.BotGrant],
	botID string,
	grants []botsstore.BotGrant,
	clk ports.Clock,
) error {
	if clk == nil {
		clk = ports.RealClock{}
	}
	normalized := make([]botsstore.BotGrant, len(grants))
	for i, g := range grants {
		if strings.TrimSpace(g.ID) == "" {
			g.ID = botsstore.NewULID(clk)
		}
		if g.BotID == "" {
			g.BotID = botID
		}
		normalized[i] = g
	}
	if replacer, ok := repo.(botGrantReplacer); ok {
		return replacer.ReplaceForBot(ctx, botID, normalized)
	}

	existing, err := listAllBotGrants(ctx, repo, botID)
	if err != nil {
		return err
	}
	for _, old := range existing {
		if old.BotID == botID {
			if err := repo.Delete(ctx, old.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		}
	}
	for _, g := range normalized {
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
