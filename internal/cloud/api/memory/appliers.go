package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Cloud-to-bot ordered command types registered by RegisterAppliers.
const (
	CommandTypeMemoryWrite       = "memory.write"
	CommandTypeMemoryUndo        = "memory.undo"
	CommandTypeSharedMemoryWrite = "memory.shared.write"
)

// MemoryWriteCommand is the JSON payload carried by `memory.write` commands.
type MemoryWriteCommand struct {
	BotID     string    `json:"bot_id"`
	Path      string    `json:"path"`
	Content   string    `json:"content"`
	BaseRev   int64     `json:"base_rev"`
	Rev       int64     `json:"rev,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	Actor     string    `json:"actor,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// MemoryUndoCommand is the JSON payload carried by `memory.undo` commands.
type MemoryUndoCommand struct {
	BotID           string    `json:"bot_id"`
	JournalID       string    `json:"journal_id"`
	Path            string    `json:"path,omitempty"`
	BaseRev         int64     `json:"base_rev,omitempty"`
	TargetRev       int64     `json:"target_rev,omitempty"`
	RestoredContent *string   `json:"restored_content,omitempty"`
	HasTargetState  bool      `json:"has_target_state,omitempty"`
	Actor           string    `json:"actor,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

// SharedMemoryWriteCommand is the JSON payload carried by `memory.shared.write` commands.
type SharedMemoryWriteCommand struct {
	Path      string    `json:"path"`
	Content   string    `json:"content"`
	BaseRev   int64     `json:"base_rev"`
	Rev       int64     `json:"rev,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	Actor     string    `json:"actor,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// ApplierOption configures optional backing repositories and disk root for
// RegisterAppliers so replicated creation-undo commands can paginate unlimited
// journal histories and directly remove disk-bootstrapped files.
type ApplierOption func(*applierDeps)

type applierDeps struct {
	memoryFiles memstore.MemoryFileStore
	journal     ports.MemoryJournalRepo[bots.MemoryJournal]
	tx          ports.Tx
	dataDir     string
	clock       ports.Clock
}

// WithApplierRepos attaches the local SQL repositories and DataDir backing
// store so applyReplicatedMemoryUndo paginates unlimited journal history and
// handles disk-bootstrapped files cleanly.
func WithApplierRepos(
	memoryFiles memstore.MemoryFileStore,
	journal ports.MemoryJournalRepo[bots.MemoryJournal],
	tx ports.Tx,
	dataDir string,
) ApplierOption {
	return func(d *applierDeps) {
		d.memoryFiles = memoryFiles
		d.journal = journal
		d.tx = tx
		d.dataDir = strings.TrimSpace(dataDir)
	}
}

// WithApplierDataDir attaches a confined local dataDir root for disk-backed
// FileStore instances without SQL repositories.
func WithApplierDataDir(dataDir string) ApplierOption {
	return func(d *applierDeps) {
		d.dataDir = strings.TrimSpace(dataDir)
	}
}

// RegisterAppliers registers the three bot-side memory command appliers
// (`memory.write`, `memory.undo`, `memory.shared.write`) on reg so hugod
// applies cloud-queued memory mutations cleanly and idempotently.
func RegisterAppliers(reg ports.Appliers, store *memstore.FileStore, logger *slog.Logger, opts ...ApplierOption) error {
	if reg == nil {
		return fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	if store == nil {
		return fmt.Errorf("%w: memory file store is required", ports.ErrInvalidInput)
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	deps := applierDeps{clock: ports.RealClock{}}
	for _, opt := range opts {
		if opt != nil {
			opt(&deps)
		}
	}

	if err := reg.Register(CommandTypeMemoryWrite, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		return applyMemoryWrite(ctx, store, logger, cmd)
	}); err != nil {
		return err
	}
	if err := reg.Register(CommandTypeMemoryUndo, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		return applyMemoryUndo(ctx, store, deps, logger, cmd)
	}); err != nil {
		return err
	}
	if err := reg.Register(CommandTypeSharedMemoryWrite, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		return applySharedMemoryWrite(ctx, store, logger, cmd)
	}); err != nil {
		return err
	}
	return nil
}

func applyMemoryWrite(ctx context.Context, store *memstore.FileStore, logger *slog.Logger, cmd ports.Command) (ports.CommandResult, error) {
	acctID := strings.TrimSpace(cmd.AccountID)
	if acctID == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_account_id"}, nil
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	var p MemoryWriteCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	if strings.TrimSpace(p.BotID) == "" || p.BaseRev < 0 {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	canonical, isShared, err := memstore.NormalizePath(p.Path)
	if err != nil || isShared {
		return ports.CommandResult{Rejected: true, Reason: "invalid_path"}, nil
	}

	actor := parseCommandActor(p.Actor, p.RunID)
	newRev, err := store.Write(acctCtx, p.BotID, canonical, p.Content, p.BaseRev, actor)
	if err != nil {
		var ce *memstore.ConflictError
		if errors.As(err, &ce) {
			if p.Rev > 0 && ce.CurrentRev == p.Rev && canonicalReplayContent(ce.CurrentContent) == canonicalReplayContent(p.Content) {
				ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "path": canonical, "rev": ce.CurrentRev, "replayed": true})
				logApplier(ctx, logger, acctID, p.BotID, p.RunID, CommandTypeMemoryWrite, "applied_idempotent")
				return ports.CommandResult{Data: ack}, nil
			}
			logApplier(ctx, logger, acctID, p.BotID, p.RunID, CommandTypeMemoryWrite, "rejected_conflict")
			return ports.CommandResult{Rejected: true, Reason: "revision_conflict"}, nil
		}
		if isPermanentMemoryErr(err) {
			logApplier(ctx, logger, acctID, p.BotID, p.RunID, CommandTypeMemoryWrite, "rejected")
			return ports.CommandResult{Rejected: true, Reason: permanentReason(err)}, nil
		}
		return ports.CommandResult{}, err
	}

	ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "path": canonical, "rev": newRev})
	logApplier(ctx, logger, acctID, p.BotID, p.RunID, CommandTypeMemoryWrite, "applied")
	return ports.CommandResult{Data: ack}, nil
}

func applyMemoryUndo(ctx context.Context, store *memstore.FileStore, deps applierDeps, logger *slog.Logger, cmd ports.Command) (ports.CommandResult, error) {
	acctID := strings.TrimSpace(cmd.AccountID)
	if acctID == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_account_id"}, nil
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	var p MemoryUndoCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	if strings.TrimSpace(p.BotID) == "" || strings.TrimSpace(p.JournalID) == "" {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}

	if err := store.Undo(acctCtx, p.BotID, p.JournalID); err != nil {
		if errors.Is(err, memstore.ErrNotFound) || errors.Is(err, ports.ErrNotFound) {
			if p.HasTargetState && strings.TrimSpace(p.Path) != "" {
				return applyReplicatedMemoryUndo(acctCtx, store, deps, logger, acctID, p)
			}
			logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "rejected_not_found")
			return ports.CommandResult{Rejected: true, Reason: "journal_not_found"}, nil
		}
		if isPermanentMemoryErr(err) {
			logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "rejected")
			return ports.CommandResult{Rejected: true, Reason: permanentReason(err)}, nil
		}
		return ports.CommandResult{}, err
	}

	ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "journal_id": p.JournalID})
	logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "applied")
	return ports.CommandResult{Data: ack}, nil
}

// applyReplicatedMemoryUndo converges a bot's local store when the cloud's
// journal ULID does not exist locally (because the bot assigned its own local
// journal ULIDs when applying earlier replicated memory.write commands).
func applyReplicatedMemoryUndo(ctx context.Context, store *memstore.FileStore, deps applierDeps, logger *slog.Logger, acctID string, p MemoryUndoCommand) (ports.CommandResult, error) {
	canonical, isShared, err := memstore.NormalizePath(p.Path)
	if err != nil || isShared {
		return ports.CommandResult{Rejected: true, Reason: "invalid_path"}, nil
	}
	if p.RestoredContent != nil {
		actor := parseCommandActor(p.Actor, "")
		baseRev := p.BaseRev
		if cur, readErr := store.ReadFile(ctx, p.BotID, canonical); readErr == nil {
			if p.TargetRev > 0 && cur.Rev == p.TargetRev && canonicalReplayContent(cur.Content) == canonicalReplayContent(*p.RestoredContent) {
				ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "journal_id": p.JournalID, "path": canonical, "rev": cur.Rev, "replayed": true})
				logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "applied_idempotent")
				return ports.CommandResult{Data: ack}, nil
			}
			baseRev = cur.Rev
		} else if !errors.Is(readErr, memstore.ErrNotFound) {
			return ports.CommandResult{}, readErr
		}
		newRev, writeErr := store.Write(ctx, p.BotID, canonical, *p.RestoredContent, baseRev, actor)
		if writeErr != nil {
			if isPermanentMemoryErr(writeErr) {
				return ports.CommandResult{Rejected: true, Reason: permanentReason(writeErr)}, nil
			}
			return ports.CommandResult{}, writeErr
		}
		ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "journal_id": p.JournalID, "path": canonical, "rev": newRev})
		logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "applied")
		return ports.CommandResult{Data: ack}, nil
	}

	// Undo of file creation: if already absent, ack idempotently.
	cur, readErr := store.ReadFile(ctx, p.BotID, canonical)
	if errors.Is(readErr, memstore.ErrNotFound) {
		ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "journal_id": p.JournalID, "path": canonical, "replayed": true})
		logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "applied_idempotent")
		return ports.CommandResult{Data: ack}, nil
	}
	if readErr != nil {
		return ports.CommandResult{}, readErr
	}

	// 1. Prefer full cursor-paginated journal lookup when the SQL journal repo
	// is available so files with any number of revisions (50+, 200+, 1000+)
	// locate their original creation entry without truncation.
	creationID, findErr := findCreationJournalID(ctx, store, deps, p.BotID, canonical)
	if findErr != nil {
		return ports.CommandResult{}, findErr
	}
	if creationID != "" {
		if undoErr := store.Undo(ctx, p.BotID, creationID); undoErr != nil {
			if isPermanentMemoryErr(undoErr) {
				return ports.CommandResult{Rejected: true, Reason: permanentReason(undoErr)}, nil
			}
			return ports.CommandResult{}, undoErr
		}
		ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "journal_id": p.JournalID, "path": canonical})
		logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "applied")
		return ports.CommandResult{Data: ack}, nil
	}

	// 2. Fallback for disk-bootstrapped files (zero local creation journal row):
	// remove the target file directly once the revision matches.
	if p.BaseRev > 0 && cur.Rev != p.BaseRev {
		logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "rejected_conflict")
		return ports.CommandResult{Rejected: true, Reason: "revision_conflict"}, nil
	}
	if deps.memoryFiles != nil || deps.dataDir != "" {
		if delErr := deleteFileDirect(ctx, deps, acctID, p.BotID, canonical, cur.Content, p.JournalID); delErr != nil {
			if isPermanentMemoryErr(delErr) {
				return ports.CommandResult{Rejected: true, Reason: permanentReason(delErr)}, nil
			}
			return ports.CommandResult{}, delErr
		}
		ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "journal_id": p.JournalID, "path": canonical})
		logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "applied")
		return ports.CommandResult{Data: ack}, nil
	}

	logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "rejected_not_found")
	return ports.CommandResult{Rejected: true, Reason: "journal_not_found"}, nil
}

func findCreationJournalID(
	ctx context.Context,
	store *memstore.FileStore,
	deps applierDeps,
	botID, canonical string,
) (string, error) {
	if deps.journal != nil {
		cursor := ""
		for {
			page, err := deps.journal.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
				Filter: map[string]string{
					"bot_id": botID,
					"path":   canonical,
				},
			})
			if err != nil {
				return "", err
			}
			for _, row := range page.Items {
				if row.Before == nil {
					return row.ID, nil
				}
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		return "", nil
	}

	entries, err := store.ListJournal(ctx, botID, canonical, ports.MaxPageLimit)
	if err != nil {
		return "", err
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Before == nil {
			return entries[i].ID, nil
		}
	}
	return "", nil
}

func deleteFileDirect(
	ctx context.Context,
	deps applierDeps,
	accountID, botID, canonical, prevContent, journalID string,
) error {
	now := time.Now().UTC()
	if deps.clock != nil {
		now = deps.clock.Now().UTC()
	}
	if deps.memoryFiles != nil {
		run := func(txCtx context.Context) error {
			if err := deps.memoryFiles.Delete(txCtx, bots.MemoryFileKey(botID, canonical)); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return err
			}
			if deps.journal != nil {
				before := scrubText(prevContent)
				if err := deps.journal.Put(txCtx, bots.MemoryJournal{
					ID:        corestore.NewULID(),
					AccountID: accountID,
					BotID:     botID,
					Path:      canonical,
					Before:    &before,
					After:     nil,
					Actor:     "undo:" + journalID,
					CreatedAt: now,
				}); err != nil {
					return err
				}
			}
			return nil
		}
		if deps.tx != nil {
			if err := deps.tx.InTx(ctx, run); err != nil {
				return err
			}
		} else if err := run(ctx); err != nil {
			return err
		}
	}

	if deps.dataDir != "" {
		if err := removeConfinedBotFile(deps.dataDir, botID, canonical); err != nil {
			return err
		}
	}
	return nil
}

func removeConfinedBotFile(dataDir, botID, canonical string) error {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("api/memory: open data root: %w", err)
	}
	defer func() { _ = root.Close() }()

	rel := "bots/" + botID + "/" + canonical
	parts := strings.Split(rel, "/")
	cur := ""
	for i, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		info, lstatErr := root.Lstat(filepath.FromSlash(cur))
		if lstatErr != nil {
			if errors.Is(lstatErr, os.ErrNotExist) {
				return nil
			}
			return lstatErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return memstore.ErrPathEscape
		}
		if i < len(parts)-1 && !info.IsDir() {
			return memstore.ErrInvalidPath
		}
	}
	if err := root.Remove(filepath.FromSlash(rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func applySharedMemoryWrite(ctx context.Context, store *memstore.FileStore, logger *slog.Logger, cmd ports.Command) (ports.CommandResult, error) {
	acctID := strings.TrimSpace(cmd.AccountID)
	if acctID == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_account_id"}, nil
	}
	acctCtx := ports.WithAccount(ctx, acctID)

	var p SharedMemoryWriteCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	if p.BaseRev < 0 {
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	targetPath := strings.TrimSpace(p.Path)
	if targetPath == "" {
		targetPath = memstore.PathSharedMemory
	}
	canonical, isShared, err := memstore.NormalizePath(targetPath)
	if err != nil || !isShared {
		return ports.CommandResult{Rejected: true, Reason: "invalid_path"}, nil
	}

	actor := parseCommandActor(p.Actor, p.RunID)
	newRev, err := store.Write(acctCtx, memstore.SharedBotID, canonical, p.Content, p.BaseRev, actor)
	if err != nil {
		var ce *memstore.ConflictError
		if errors.As(err, &ce) {
			if p.Rev > 0 && ce.CurrentRev == p.Rev && canonicalReplayContent(ce.CurrentContent) == canonicalReplayContent(p.Content) {
				ack, _ := json.Marshal(map[string]any{"path": canonical, "rev": ce.CurrentRev, "replayed": true})
				logApplier(ctx, logger, acctID, "", p.RunID, CommandTypeSharedMemoryWrite, "applied_idempotent")
				return ports.CommandResult{Data: ack}, nil
			}
			logApplier(ctx, logger, acctID, "", p.RunID, CommandTypeSharedMemoryWrite, "rejected_conflict")
			return ports.CommandResult{Rejected: true, Reason: "revision_conflict"}, nil
		}
		if isPermanentMemoryErr(err) {
			logApplier(ctx, logger, acctID, "", p.RunID, CommandTypeSharedMemoryWrite, "rejected")
			return ports.CommandResult{Rejected: true, Reason: permanentReason(err)}, nil
		}
		return ports.CommandResult{}, err
	}

	ack, _ := json.Marshal(map[string]any{"path": canonical, "rev": newRev})
	logApplier(ctx, logger, acctID, "", p.RunID, CommandTypeSharedMemoryWrite, "applied")
	return ports.CommandResult{Data: ack}, nil
}

func parseCommandActor(raw, runID string) memstore.Actor {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return memstore.Actor{Kind: memstore.ActorPerson, RunID: runID}
	}
	kindStr, id, found := strings.Cut(trimmed, ":")
	if !found {
		return memstore.Actor{Kind: memstore.ActorKind(trimmed), RunID: runID}
	}
	return memstore.Actor{
		Kind:  memstore.ActorKind(kindStr),
		ID:    id,
		RunID: runID,
	}
}

func isPermanentMemoryErr(err error) bool {
	return errors.Is(err, memstore.ErrInvalidPath) ||
		errors.Is(err, memstore.ErrPathEscape) ||
		errors.Is(err, memstore.ErrFileTooLarge) ||
		errors.Is(err, memstore.ErrMemoryDisabled) ||
		errors.Is(err, memstore.ErrReadOnlyGuestTurn) ||
		errors.Is(err, memstore.ErrPolicyDenied) ||
		errors.Is(err, memstore.ErrTaintedRequiresPolicy) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrPathEscape) ||
		errors.Is(err, ports.ErrNotFound)
}

func permanentReason(err error) string {
	switch {
	case errors.Is(err, memstore.ErrPathEscape), errors.Is(err, ports.ErrPathEscape):
		return "path_escape"
	case errors.Is(err, memstore.ErrInvalidPath):
		return "invalid_path"
	case errors.Is(err, memstore.ErrFileTooLarge):
		return "file_too_large"
	case errors.Is(err, memstore.ErrMemoryDisabled):
		return "memory_disabled"
	case errors.Is(err, memstore.ErrPolicyDenied), errors.Is(err, memstore.ErrTaintedRequiresPolicy):
		return "policy_denied"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	default:
		return "invalid_input"
	}
}

func logApplier(ctx context.Context, logger *slog.Logger, accountID, botID, runID, cmdType, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(ctx, slog.LevelInfo, EventAPIMemory,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("operation", cmdType),
		slog.String("outcome", outcome),
	)
}

// --- Local hugod HTTP handlers for the same 7 memory operations ---

// MemoryOperationKeys returns the 7 OpenAPI (method, path) keys served by this package.
func MemoryOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/memory"}:         {},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/memory/file"}:    {},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/memory/file"}:    {},
		{Method: http.MethodPost, Path: "/api/v1/bots/{botId}/memory/undo"}:   {},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/memory/journal"}: {},
		{Method: http.MethodGet, Path: "/api/v1/memory/shared"}:               {},
		{Method: http.MethodPut, Path: "/api/v1/memory/shared"}:               {},
	}
}

const headerTunnelRole = "X-Hugo-Role"

type verifiedTunnelRoleKey struct{}

type localAuthzApprovalKey struct{}

type localAuthzApproval struct {
	sub       string
	accountID string
	obj       string
	act       string
}

func withVerifiedTunnelRole(ctx context.Context, role string) context.Context {
	if role == "" {
		return ctx
	}
	return context.WithValue(ctx, verifiedTunnelRoleKey{}, role)
}

func verifiedTunnelRoleFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if role, ok := ctx.Value(verifiedTunnelRoleKey{}).(string); ok {
		return role
	}
	return ""
}

func withLocalAuthzApproval(ctx context.Context, a localAuthzApproval) context.Context {
	return context.WithValue(ctx, localAuthzApprovalKey{}, a)
}

func localAuthzApprovalFromContext(ctx context.Context) (localAuthzApproval, bool) {
	if ctx == nil {
		return localAuthzApproval{}, false
	}
	a, ok := ctx.Value(localAuthzApprovalKey{}).(localAuthzApproval)
	return a, ok
}

func normalizeTunnelRoleSubject(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	if r == "" {
		return ""
	}
	if strings.HasPrefix(r, "role:") {
		if len(r) == len("role:") {
			return ""
		}
		return r
	}
	return "role:" + r
}

var errAuthorizerUnavailable = errors.New("api/memory: local authorizer unavailable")

// CasbinLocalAuthorizer adapts a Casbin app.Enforcer (such as
// *authzenforcer.Enforcer) to localapi.Authorizer for hugod's local API.
type CasbinLocalAuthorizer struct {
	enforcer app.Enforcer
}

// NewCasbinLocalAuthorizer returns a localapi.Authorizer backed by enforcer.
func NewCasbinLocalAuthorizer(enforcer app.Enforcer) *CasbinLocalAuthorizer {
	return &CasbinLocalAuthorizer{enforcer: enforcer}
}

// parseStrictAccountID normalizes a bare or prefixed Casbin tenant domain
// ("<id>" or "acct:<id>") and fails closed on empty values, whitespace/control
// characters, wildcards ("*", "acct:*", "account:*"), or repeated prefixes.
func parseStrictAccountID(dom string) (string, bool) {
	s := strings.TrimSpace(dom)
	if strings.HasPrefix(s, authzenforcer.AccountDomainPrefix) {
		s = strings.TrimSpace(strings.TrimPrefix(s, authzenforcer.AccountDomainPrefix))
	}
	if s == "" || s == authzenforcer.PlatformDomain || strings.HasPrefix(s, authzenforcer.AccountDomainPrefix) {
		return "", false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '*' || r == ':' {
			return "", false
		}
	}
	return s, true
}

// Can evaluates (sub, dom, obj, act) through Casbin, normalizing bare account
// IDs to Casbin's "acct:<id>" domain prefix and failing closed if unconfigured.
// Local authorizers are strictly account-scoped and never grant PlatformDomain ("*").
func (a *CasbinLocalAuthorizer) Can(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if a == nil || isNilEnforcer(a.enforcer) {
		return false, errAuthorizerUnavailable
	}
	sub = strings.TrimSpace(sub)
	acctID, ok := parseStrictAccountID(dom)
	if sub == "" || !ok {
		return false, nil
	}
	return a.enforcer.Enforce(ctx, sub, authzenforcer.DomainForAccount(acctID), obj, act)
}

func sameAccountDomain(dom, accountID string) bool {
	a, okA := parseStrictAccountID(dom)
	b, okB := parseStrictAccountID(accountID)
	return okA && okB && a == b
}

// hugodCasbinAuthorizer backs WireHugod's LocalHandler using real Casbin
// policies loaded from config/casbin/policy.csv. Because hugod's local SQLite
// store does not mirror cloud user-to-role `g` rows, verified TransportTunnel
// requests for user subjects (`X-Hugo-Actor: user:<id>`) evaluate against
// `X-Hugo-Role` (when forwarded) or validate the cloud-granted `X-Hugo-Scopes`
// against Casbin policy.csv while keeping role subjects, explicit `g` rows, and
// platform cross-tenant checks strictly enforced.
type hugodCasbinAuthorizer struct {
	enforcer app.Enforcer
}

func (a *hugodCasbinAuthorizer) Can(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if a == nil || isNilEnforcer(a.enforcer) {
		return false, errAuthorizerUnavailable
	}
	sub = strings.TrimSpace(sub)
	// Local authorizers are strictly account-scoped and must reject empty,
	// malformed, or wildcard/PlatformDomain domains before consulting Casbin
	// or tunnel delegation.
	acctID, okDom := parseStrictAccountID(dom)
	if sub == "" || !okDom {
		return false, nil
	}
	dom = authzenforcer.DomainForAccount(acctID)

	// Handle any case-variant role:* subject directly and never allow fallback
	// to tunnel role:member delegation. Non-canonical casing (e.g. Role:viewer)
	// is rejected immediately so it cannot bypass Casbin or escalate privileges.
	lowerSub := strings.ToLower(sub)
	if strings.HasPrefix(lowerSub, "role:") {
		if sub != lowerSub {
			return false, nil
		}
		return a.enforcer.Enforce(ctx, sub, dom, obj, act)
	}

	ok, err := a.enforcer.Enforce(ctx, sub, dom, obj, act)
	if err != nil || ok {
		return ok, err
	}
	// If this enforcer holds explicit user->role grouping rows for sub in dom,
	// respect the deny returned by Enforce above.
	if concrete, ok := a.enforcer.(*authzenforcer.Enforcer); ok && concrete != nil && concrete.Synced() != nil {
		if roles := concrete.Synced().GetRolesForUserInDomain(sub, dom); len(roles) > 0 {
			return false, nil
		}
	}
	// Only verified TransportTunnel calls carrying a non-owner tunnel identity
	// whose actor and account domain match (sub, dom) may delegate to a
	// cloud-forwarded X-Hugo-Role or X-Hugo-Scopes check.
	if botapp.TransportFromContext(ctx) != botapp.TransportTunnel {
		return false, nil
	}
	ident, hasIdent := localapi.IdentityFromContext(ctx)
	if !hasIdent || ident.Transport != botapp.TransportTunnel || ident.IsOwner {
		return false, nil
	}
	if sub != strings.TrimSpace(ident.Actor) || !sameAccountDomain(dom, ident.AccountID) {
		return false, nil
	}
	if !localHasScope(ident.Scopes, obj, act) {
		return false, nil
	}
	if tunnelRole := verifiedTunnelRoleFromContext(ctx); tunnelRole != "" {
		roleSub := normalizeTunnelRoleSubject(tunnelRole)
		if roleSub == "" {
			return false, nil
		}
		return a.enforcer.Enforce(ctx, roleSub, dom, obj, act)
	}
	return a.enforcer.Enforce(ctx, "role:member", dom, obj, act)
}

// localAuthorizerEnforcer bridges LocalConfig.Authorizer to app.Enforcer inside
// LocalHandler's inner Handler so custom LocalConfig.Authorizer implementations
// work seamlessly end-to-end while Handler.authorizeOperation continues running
// fail-closed (including cross-tenant 404 checks).
type localAuthorizerEnforcer struct {
	authorizer localapi.Authorizer
}

func (e localAuthorizerEnforcer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if isNilAuthorizer(e.authorizer) {
		return false, errAuthorizerUnavailable
	}
	// Local authorizers are strictly account-scoped and must never be asked to
	// grant empty, malformed, or PlatformDomain ("*") cross-tenant access.
	acctID, ok := parseStrictAccountID(dom)
	if !ok {
		return false, nil
	}
	if approved, hasApproval := localAuthzApprovalFromContext(ctx); hasApproval {
		if approved.sub == strings.TrimSpace(sub) &&
			approved.accountID == acctID &&
			approved.obj == obj &&
			approved.act == act {
			return true, nil
		}
	}
	return e.authorizer.Can(ctx, sub, acctID, obj, act)
}

// LocalConfig configures a local hugod HTTP handler serving the 7 memory operations.
type LocalConfig struct {
	Handler          *Handler
	Authorizer       localapi.Authorizer
	DefaultAccountID string
	Logger           *slog.Logger
}

// LocalHandler wraps Handler with hugod local identity & Casbin/tunnel-scope
// authorization for serving the 7 memory operations directly on hugod.
type LocalHandler struct {
	handler          *Handler
	authorizer       localapi.Authorizer
	authTable        *authzenforcer.OperationAuthTable
	defaultAccountID string
	logger           *slog.Logger
	router           chi.Router
}

func isNilAuthorizer(a localapi.Authorizer) bool {
	if a == nil {
		return true
	}
	if ca, ok := a.(*CasbinLocalAuthorizer); ok && ca == nil {
		return true
	}
	if ha, ok := a.(*hugodCasbinAuthorizer); ok && ha == nil {
		return true
	}
	return false
}

// NewLocalHandler constructs a LocalHandler exposing all 7 memory operations
// on a Chi router using the generated OpenAPI handler bindings. Authorizer is
// required so local requests never bypass Casbin.
func NewLocalHandler(cfg LocalConfig) (*LocalHandler, error) {
	if cfg.Handler == nil {
		return nil, fmt.Errorf("%w: LocalHandler requires a non-nil Handler", ports.ErrInvalidInput)
	}
	if isNilAuthorizer(cfg.Authorizer) {
		return nil, fmt.Errorf("%w: LocalHandler requires a non-nil Authorizer", ports.ErrInvalidInput)
	}
	acct := strings.TrimSpace(cfg.DefaultAccountID)
	if acct == "" {
		acct = localapi.DefaultAccountID
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	inner := cfg.Handler.withEnforcer(localAuthorizerEnforcer{authorizer: cfg.Authorizer})
	lh := &LocalHandler{
		handler:          inner,
		authorizer:       cfg.Authorizer,
		authTable:        authzenforcer.OperationAuthTableFromGenerated(),
		defaultAccountID: acct,
		logger:           logger,
	}

	r := chi.NewRouter()
	r.Use(lh.authzMiddleware)
	gen.HandlerWithOptions(WrapServer(gen.Unimplemented{}, inner), gen.ChiServerOptions{
		BaseRouter: r,
		ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	})
	lh.router = r
	return lh, nil
}

// ServeHTTP dispatches local memory API requests through authz and generated routes.
func (l *LocalHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if l == nil || isNilAuthorizer(l.authorizer) || l.router == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errAuthorizerUnavailable)
		return
	}
	l.router.ServeHTTP(w, r)
}

func (l *LocalHandler) authzMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isNilAuthorizer(l.authorizer) {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errAuthorizerUnavailable)
			return
		}

		ident, tunnelRole, req, ok := l.resolveLocalIdentity(r)
		if !ok {
			httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return
		}

		// Apply defaultAccountID fallback BEFORE calling authorizeLocal so the
		// Casbin domain is always populated.
		acct := strings.TrimSpace(ident.AccountID)
		if acct == "" {
			if ctxAcct, hasCtx := ports.AccountFromContext(req.Context()); hasCtx && strings.TrimSpace(ctxAcct) != "" {
				acct = strings.TrimSpace(ctxAcct)
			} else {
				acct = l.defaultAccountID
			}
		}
		ident.AccountID = acct

		obj, act, matched := l.lookupMemoryAuthz(req)
		if !matched {
			httpx.ErrorContext(w, req.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return
		}

		authCtx := localapi.WithIdentity(req.Context(), ident)
		if tunnelRole != "" {
			authCtx = withVerifiedTunnelRole(authCtx, tunnelRole)
		}

		allowed, err := l.authorizeLocal(authCtx, ident, obj, act)
		if err != nil {
			if errors.Is(err, errAuthorizerUnavailable) {
				httpx.ErrorContext(w, req.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
				return
			}
			httpx.ErrorContext(w, req.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !allowed {
			httpx.ErrorContext(w, req.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return
		}

		sub := ident.Actor
		if ident.IsOwner {
			sub = "role:owner"
		}
		normAcct, okAcct := parseStrictAccountID(acct)
		if !okAcct {
			httpx.ErrorContext(w, req.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return
		}
		ctx := ports.WithAccount(authCtx, normAcct)
		ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
			Subject:   sub,
			UserID:    ident.Actor,
			AccountID: normAcct,
		})
		ctx = withLocalAuthzApproval(ctx, localAuthzApproval{
			sub:       sub,
			accountID: normAcct,
			obj:       obj,
			act:       act,
		})
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}

// resolveLocalIdentity resolves the local or tunnel caller identity while
// ensuring X-Hugo-* headers are trusted ONLY over verified TransportTunnel.
func (l *LocalHandler) resolveLocalIdentity(r *http.Request) (localapi.Identity, string, *http.Request, bool) {
	transport := botapp.TransportFromContext(r.Context())

	if transport == botapp.TransportTunnel {
		role := strings.TrimSpace(r.Header.Get(headerTunnelRole))
		if role != "" && !isSafeLocalHeaderToken(role) {
			return localapi.Identity{}, "", r, false
		}
		if ident, ok := localapi.IdentityFromContext(r.Context()); ok {
			if ident.Transport != botapp.TransportTunnel || !isSafeLocalHeaderToken(ident.Actor) {
				return localapi.Identity{}, "", r, false
			}
			return ident, role, r, true
		}
		actor := strings.TrimSpace(r.Header.Get(localapi.HeaderActor))
		if !isSafeLocalHeaderToken(actor) {
			return localapi.Identity{}, "", r, false
		}
		acct := strings.TrimSpace(r.Header.Get(localapi.HeaderAccount))
		if acct != "" && !isSafeLocalHeaderToken(acct) {
			return localapi.Identity{}, "", r, false
		}
		return localapi.Identity{
			Actor:     actor,
			AccountID: acct,
			Transport: botapp.TransportTunnel,
			IsOwner:   false,
			Scopes:    parseLocalTunnelScopes(r.Header.Get(localapi.HeaderScopes)),
		}, role, r, true
	}

	// Non-tunnel transport (loopback/socket): never trust X-Hugo-* headers, and
	// strip them from the forwarded request so downstream handlers cannot observe them.
	sanitized := stripHugoIdentityHeaders(r)

	if ident, ok := localapi.IdentityFromContext(sanitized.Context()); ok {
		if ident.Transport == botapp.TransportTunnel || !ident.IsOwner {
			return localapi.Identity{}, "", sanitized, false
		}
		ident.Actor = localapi.LocalOwnerActor
		ident.Transport = transport
		ident.Scopes = nil
		return ident, "", sanitized, true
	}

	if caller, ok := botapp.CallerFromContext(sanitized.Context()); ok && caller.IsOwner {
		return localapi.Identity{
			Actor:     localapi.LocalOwnerActor,
			Transport: transport,
			IsOwner:   true,
		}, "", sanitized, true
	}

	return localapi.Identity{}, "", sanitized, false
}

func stripHugoIdentityHeaders(r *http.Request) *http.Request {
	if r == nil {
		return r
	}
	if r.Header.Get(localapi.HeaderActor) == "" &&
		r.Header.Get(localapi.HeaderScopes) == "" &&
		r.Header.Get(localapi.HeaderAccount) == "" &&
		r.Header.Get(headerTunnelRole) == "" {
		return r
	}
	cloned := r.Clone(r.Context())
	cloned.Header = r.Header.Clone()
	cloned.Header.Del(localapi.HeaderActor)
	cloned.Header.Del(localapi.HeaderScopes)
	cloned.Header.Del(localapi.HeaderAccount)
	cloned.Header.Del(headerTunnelRole)
	return cloned
}

func isSafeLocalHeaderToken(v string) bool {
	if v == "" || len(v) > 256 {
		return false
	}
	for _, r := range v {
		if r < 0x21 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func parseLocalTunnelScopes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	if len(fields) == 0 {
		return nil
	}
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		s := strings.ToLower(strings.TrimSpace(f))
		if s == "" || len(s) > 128 {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func (l *LocalHandler) authorizeLocal(ctx context.Context, ident localapi.Identity, obj, act string) (bool, error) {
	if l == nil || isNilAuthorizer(l.authorizer) {
		return false, errAuthorizerUnavailable
	}
	acctID, okAcct := parseStrictAccountID(ident.AccountID)
	if !okAcct {
		return false, nil
	}
	sub := ident.Actor
	if ident.IsOwner {
		sub = "role:owner"
	}
	ok, err := l.authorizer.Can(ctx, sub, acctID, obj, act)
	if err != nil || !ok {
		return false, err
	}
	if !ident.IsOwner && !localHasScope(ident.Scopes, obj, act) {
		return false, nil
	}
	return true, nil
}

func (l *LocalHandler) lookupMemoryAuthz(r *http.Request) (obj, act string, ok bool) {
	pattern := ""
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		pattern = rctx.RoutePattern()
	}
	if pattern != "" {
		if entry, found := gen.LookupRouteAuthz(strings.ToUpper(r.Method), pattern); found {
			return entry.Obj, entry.Act, true
		}
	}
	if l.authTable != nil {
		if op, _, found := l.authTable.Lookup(r); found && !op.Public && op.Obj != "" && op.Act != "" {
			return op.Obj, op.Act, true
		}
	}
	return "", "", false
}

func localHasScope(scopes []string, obj, act string) bool {
	want := strings.ToLower(obj) + ":" + strings.ToLower(act)
	objWildcard := strings.ToLower(obj) + ":*"
	for _, sc := range scopes {
		if sc == want || sc == objWildcard || sc == "*:*" || sc == "*" {
			return true
		}
	}
	return false
}

func newLocalCasbinEnforcer(ctx context.Context, logger *slog.Logger, clock ports.Clock) (*authzenforcer.Enforcer, *corestore.Store, error) {
	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     ":memory:",
		Logger:  logger,
		Clock:   clock,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("api/memory: open local casbin store: %w", err)
	}
	if err := cStore.Migrate(ctx); err != nil {
		_ = cStore.Close()
		return nil, nil, fmt.Errorf("api/memory: migrate local casbin store: %w", err)
	}
	if _, err := authzload.NewLoader(cStore, logger).LoadDefault(ctx); err != nil {
		_ = cStore.Close()
		return nil, nil, fmt.Errorf("api/memory: load local casbin policy: %w", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:     cStore.DB(),
		Logger: logger,
		Clock:  clock,
	})
	if err != nil {
		_ = cStore.Close()
		return nil, nil, fmt.Errorf("api/memory: init local casbin enforcer: %w", err)
	}
	return enf, cStore, nil
}

// WireHugod attaches the 3 bot-side memory command appliers and the 7 local
// memory HTTP operations onto a hugod botapp.App instance.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil {
		return nil
	}

	botsStore, err := bots.NewFromSQL(a.Store.DB(), bots.DialectSQLite, bots.WithClock(a.Clock), bots.WithLogger(a.Logger))
	if err != nil {
		return fmt.Errorf("api/memory: open hugod bots store: %w", err)
	}

	enf, casbinStore, err := newLocalCasbinEnforcer(context.Background(), a.Logger, a.Clock)
	if err != nil {
		return err
	}
	a.AddCloseHook(func(ctx context.Context) error {
		closeErr := enf.Close(ctx)
		storeErr := casbinStore.Close()
		if closeErr != nil {
			return closeErr
		}
		return storeErr
	})

	var sink memstore.EventSink
	if evLog := eventlog.FromApp(a); evLog != nil {
		sink = evLog
	}

	memStore, err := memstore.New(memstore.Config{
		DataDir:          a.Config.DataDir,
		DefaultAccountID: localapi.DefaultAccountID,
		Tx:               botsStore,
		MemoryFiles:      botsStore.MemoryFiles(),
		Journal:          botsStore.MemoryJournal(),
		BotRepo:          botsStore.Bots(),
		Events:           sink,
		Bus:              a.Bus,
		Clock:            a.Clock,
		Telemetry:        a.Telemetry,
	})
	if err != nil {
		return fmt.Errorf("api/memory: init hugod memory store: %w", err)
	}

	if a.Appliers != nil {
		if err := RegisterAppliers(
			a.Appliers,
			memStore,
			a.Logger,
			WithApplierRepos(botsStore.MemoryFiles(), botsStore.MemoryJournal(), botsStore, a.Config.DataDir),
		); err != nil {
			return fmt.Errorf("api/memory: register appliers: %w", err)
		}
	}

	hugodAuth := &hugodCasbinAuthorizer{enforcer: enf}
	h, err := NewHandler(Config{
		Store:             memStore,
		Bots:              botsStore.Bots(),
		MemoryFiles:       botsStore.MemoryFiles(),
		Journal:           botsStore.MemoryJournal(),
		Tx:                botsStore,
		EnforcerInterface: localAuthorizerEnforcer{authorizer: hugodAuth},
		MaxBodyBytes:      a.Config.MaxBodyBytes,
		Clock:             a.Clock,
		Logger:            a.Logger,
		Telemetry:         a.Telemetry,
	})
	if err != nil {
		return err
	}

	lh, err := NewLocalHandler(LocalConfig{
		Handler:          h,
		Authorizer:       hugodAuth,
		DefaultAccountID: localapi.DefaultAccountID,
		Logger:           a.Logger,
	})
	if err != nil {
		return err
	}

	implemented := MemoryOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) > 0 {
		a.AddAPIMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if rctx := chi.RouteContext(r.Context()); rctx != nil {
					key := gen.OperationKey{
						Method: strings.ToUpper(r.Method),
						Path:   rctx.RoutePattern(),
					}
					if _, ok := implemented[key]; ok {
						lh.ServeHTTP(w, r)
						return
					}
				}
				next.ServeHTTP(w, r)
			})
		})
	}
	return nil
}
