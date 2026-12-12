package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/httpx"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/store/bots"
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

// RegisterAppliers registers the three bot-side memory command appliers
// (`memory.write`, `memory.undo`, `memory.shared.write`) on reg so hugod
// applies cloud-queued memory mutations cleanly and idempotently.
func RegisterAppliers(reg ports.Appliers, store *memstore.FileStore, logger *slog.Logger) error {
	if reg == nil {
		return fmt.Errorf("%w: appliers registry is required", ports.ErrInvalidInput)
	}
	if store == nil {
		return fmt.Errorf("%w: memory file store is required", ports.ErrInvalidInput)
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	if err := reg.Register(CommandTypeMemoryWrite, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		return applyMemoryWrite(ctx, store, logger, cmd)
	}); err != nil {
		return err
	}
	if err := reg.Register(CommandTypeMemoryUndo, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		return applyMemoryUndo(ctx, store, logger, cmd)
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
			if p.Rev > 0 && ce.CurrentRev == p.Rev && ce.CurrentContent == scrubText(p.Content) {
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

func applyMemoryUndo(ctx context.Context, store *memstore.FileStore, logger *slog.Logger, cmd ports.Command) (ports.CommandResult, error) {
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
				return applyReplicatedMemoryUndo(acctCtx, store, logger, acctID, p)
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
func applyReplicatedMemoryUndo(ctx context.Context, store *memstore.FileStore, logger *slog.Logger, acctID string, p MemoryUndoCommand) (ports.CommandResult, error) {
	canonical, isShared, err := memstore.NormalizePath(p.Path)
	if err != nil || isShared {
		return ports.CommandResult{Rejected: true, Reason: "invalid_path"}, nil
	}
	if p.RestoredContent != nil {
		actor := parseCommandActor(p.Actor, "")
		baseRev := p.BaseRev
		if cur, readErr := store.ReadFile(ctx, p.BotID, canonical); readErr == nil {
			if p.TargetRev > 0 && cur.Rev == p.TargetRev && cur.Content == scrubText(*p.RestoredContent) {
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

	// Undo of file creation: delete if still present by undoing the local creation entry.
	if _, readErr := store.ReadFile(ctx, p.BotID, canonical); errors.Is(readErr, memstore.ErrNotFound) {
		ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "journal_id": p.JournalID, "path": canonical, "replayed": true})
		logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "applied_idempotent")
		return ports.CommandResult{Data: ack}, nil
	} else if readErr != nil {
		return ports.CommandResult{}, readErr
	}
	entries, listErr := store.ListJournal(ctx, p.BotID, canonical, 50)
	if listErr != nil {
		return ports.CommandResult{}, listErr
	}
	for _, e := range entries {
		if e.Before == nil {
			if undoErr := store.Undo(ctx, p.BotID, e.ID); undoErr != nil {
				if isPermanentMemoryErr(undoErr) {
					return ports.CommandResult{Rejected: true, Reason: permanentReason(undoErr)}, nil
				}
				return ports.CommandResult{}, undoErr
			}
			ack, _ := json.Marshal(map[string]any{"bot_id": p.BotID, "journal_id": p.JournalID, "path": canonical})
			logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "applied")
			return ports.CommandResult{Data: ack}, nil
		}
	}
	logApplier(ctx, logger, acctID, p.BotID, "", CommandTypeMemoryUndo, "rejected_not_found")
	return ports.CommandResult{Rejected: true, Reason: "journal_not_found"}, nil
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
			if p.Rev > 0 && ce.CurrentRev == p.Rev && ce.CurrentContent == scrubText(p.Content) {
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

// NewLocalHandler constructs a LocalHandler exposing all 7 memory operations
// on a Chi router using the generated OpenAPI handler bindings.
func NewLocalHandler(cfg LocalConfig) (*LocalHandler, error) {
	if cfg.Handler == nil {
		return nil, fmt.Errorf("%w: LocalHandler requires a non-nil Handler", ports.ErrInvalidInput)
	}
	acct := strings.TrimSpace(cfg.DefaultAccountID)
	if acct == "" {
		acct = localapi.DefaultAccountID
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	lh := &LocalHandler{
		handler:          cfg.Handler,
		authorizer:       cfg.Authorizer,
		authTable:        authzenforcer.OperationAuthTableFromGenerated(),
		defaultAccountID: acct,
		logger:           logger,
	}

	r := chi.NewRouter()
	r.Use(lh.authzMiddleware)
	gen.HandlerWithOptions(WrapServer(gen.Unimplemented{}, cfg.Handler), gen.ChiServerOptions{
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
	l.router.ServeHTTP(w, r)
}

func (l *LocalHandler) authzMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ident, ok := localapi.IdentityFromContext(r.Context())
		if !ok {
			httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return
		}

		obj, act, matched := l.lookupMemoryAuthz(r)
		if !matched {
			httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return
		}

		allowed, err := l.authorizeLocal(r.Context(), ident, obj, act)
		if err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !allowed {
			httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return
		}

		acct := strings.TrimSpace(ident.AccountID)
		if acct == "" {
			acct = l.defaultAccountID
		}
		ctx := ports.WithAccount(r.Context(), acct)
		ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
			Subject:   ident.Actor,
			UserID:    ident.Actor,
			AccountID: acct,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (l *LocalHandler) authorizeLocal(ctx context.Context, ident localapi.Identity, obj, act string) (bool, error) {
	if l.authorizer != nil {
		sub := ident.Actor
		if ident.IsOwner {
			sub = "role:owner"
		}
		ok, err := l.authorizer.Can(ctx, sub, ident.AccountID, obj, act)
		if err != nil || !ok {
			return false, err
		}
		if !ident.IsOwner && !localHasScope(ident.Scopes, obj, act) {
			return false, nil
		}
		return true, nil
	}
	if ident.IsOwner {
		tbl, err := loadLocalCasbinPolicy()
		if err != nil {
			return false, err
		}
		return tbl.allowed("role:owner", obj, act), nil
	}
	return localHasScope(ident.Scopes, obj, act), nil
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

type localPolicyKey struct {
	sub string
	obj string
	act string
}

type localPolicyTable struct {
	allow map[localPolicyKey]struct{}
	deny  map[localPolicyKey]struct{}
}

func (t *localPolicyTable) allowed(sub, obj, act string) bool {
	if t == nil {
		return false
	}
	k := localPolicyKey{sub: sub, obj: obj, act: act}
	if _, denied := t.deny[k]; denied {
		return false
	}
	_, ok := t.allow[k]
	return ok
}

var (
	localPolicyOnce sync.Once
	localPolicyTbl  *localPolicyTable
	localPolicyErr  error
)

func loadLocalCasbinPolicy() (*localPolicyTable, error) {
	localPolicyOnce.Do(func() {
		rows, err := authzload.ParseDefaultPolicy()
		if err != nil {
			localPolicyErr = err
			return
		}
		tbl := &localPolicyTable{
			allow: make(map[localPolicyKey]struct{}, len(rows)),
			deny:  make(map[localPolicyKey]struct{}),
		}
		for _, row := range rows {
			if row.Dom != "*" {
				continue
			}
			k := localPolicyKey{sub: row.Sub, obj: row.Obj, act: row.Act}
			if row.Eft == "deny" {
				tbl.deny[k] = struct{}{}
			} else if row.Eft == "allow" {
				tbl.allow[k] = struct{}{}
			}
		}
		localPolicyTbl = tbl
	})
	return localPolicyTbl, localPolicyErr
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
		if err := RegisterAppliers(a.Appliers, memStore, a.Logger); err != nil {
			return fmt.Errorf("api/memory: register appliers: %w", err)
		}
	}

	h, err := NewHandler(Config{
		Store:        memStore,
		Bots:         botsStore.Bots(),
		MemoryFiles:  botsStore.MemoryFiles(),
		Journal:      botsStore.MemoryJournal(),
		Tx:           botsStore,
		MaxBodyBytes: a.Config.MaxBodyBytes,
		Clock:        a.Clock,
		Logger:       a.Logger,
		Telemetry:    a.Telemetry,
	})
	if err != nil {
		return err
	}

	lh, err := NewLocalHandler(LocalConfig{
		Handler:          h,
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
