// Package memory implements the 7 HUGO Cloud & local memory HTTP API
// operations (listMemoryFiles, readMemoryFile, writeMemoryFile,
// undoMemoryChange, listMemoryJournal, getSharedMemory, putSharedMemory) and
// bot-side command appliers per docs/spec/DESIGN.md §16,
// docs/spec/DOMAIN-FLOWS.md F4/F11/F13, and ticket API-MEMORY.
package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	// EventAPIMemory is the canonical structured log event name for API-MEMORY.
	EventAPIMemory = "api.api_memory"

	maxIdentifierLen = 26
)

var (
	reHeaderSecret = regexp.MustCompile(`(?i)\b(cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|(\[REDACTED\]|[^\r\n;,"'}\]]+))`)
	reULID         = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
)

// Config configures a Handler serving the 7 OpenAPI memory operations.
type Config struct {
	// Store executes optimistic-concurrency memory reads, writes, undo, and
	// secret scrubbing (required unless constructed from Bots/MemoryFiles/Journal).
	Store *memstore.FileStore

	// Bots verifies per-bot ownership within the caller's tenant account (required).
	Bots ports.BotRepo[bots.Bot]

	// MemoryFiles lists paginated per-bot memory files (required).
	MemoryFiles memstore.MemoryFileStore

	// Journal lists paginated memory_journal entries and validates journal ownership (required).
	Journal ports.MemoryJournalRepo[bots.MemoryJournal]

	// Tx optionally supplies transaction support when constructing a default FileStore.
	Tx ports.Tx

	// Commands optionally enqueues ordered cloud-to-bot commands (`memory.write`,
	// `memory.undo`, `memory.shared.write`) after persisting cloud writes (F4).
	Commands ports.Commands

	// BotLeases resolves the device currently holding a bot's execution lease.
	BotLeases ports.BotLeaseRepo[devices.BotLease]

	// Devices resolves active non-revoked devices in an account for shared memory
	// fan-out and fallback routing when no explicit bot lease exists.
	Devices ports.DeviceRepo[devices.Device]

	// IdempotencyRepo stores tenant-scoped Idempotency-Key responses for mutation
	// retries. Defaults to a concurrency-safe in-memory repository when nil.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// Enforcer and Auditor optionally record cross-tenant refusal metrics and
	// audit events via authzenforcer.RejectCrossTenant without target names.
	Enforcer *authzenforcer.Enforcer
	Auditor  authzenforcer.AuditRecorder

	// MaxBodyBytes bounds JSON request body decoding (defaults to httpx.DefaultMaxBodyBytes).
	MaxBodyBytes int64

	// MaxFileBytes bounds Markdown file content length (defaults to memstore.DefaultMaxFileBytes).
	MaxFileBytes int

	// Clock supplies wall timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured api.api_memory events without secrets or content.
	Logger *slog.Logger

	// Telemetry supplies OTel tracers and loggers.
	Telemetry *telemetry.Providers
}

// Handler implements the 7 OpenAPI memory operations on gen.ServerInterface.
type Handler struct {
	store        *memstore.FileStore
	bots         ports.BotRepo[bots.Bot]
	memoryFiles  memstore.MemoryFileStore
	journal      ports.MemoryJournalRepo[bots.MemoryJournal]
	commands     ports.Commands
	botLeases    ports.BotLeaseRepo[devices.BotLease]
	devices      ports.DeviceRepo[devices.Device]
	idempotency  *httpx.IdempotencyMiddleware
	enforcer     *authzenforcer.Enforcer
	auditor      authzenforcer.AuditRecorder
	maxBodyBytes int64
	maxFileBytes int
	clock        ports.Clock
	logger       *slog.Logger
	tracer       trace.Tracer
}

// NewHandler validates cfg and constructs a memory API Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Bots == nil {
		return nil, fmt.Errorf("%w: memory handler requires Bots repository", ports.ErrInvalidInput)
	}
	if cfg.MemoryFiles == nil {
		return nil, fmt.Errorf("%w: memory handler requires MemoryFiles repository", ports.ErrInvalidInput)
	}
	if cfg.Journal == nil {
		return nil, fmt.Errorf("%w: memory handler requires Journal repository", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = httpx.DefaultMaxBodyBytes
	}
	maxFile := cfg.MaxFileBytes
	if maxFile <= 0 {
		maxFile = memstore.DefaultMaxFileBytes
	}

	var (
		logger *slog.Logger
		tracer trace.Tracer
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.cloud.api.memory")
		}
		logger = cfg.Telemetry.Logger
	}
	if cfg.Logger != nil {
		logger = cfg.Logger
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.cloud.api.memory")
	}

	fileStore := cfg.Store
	if fileStore == nil {
		var err error
		fileStore, err = memstore.New(memstore.Config{
			Tx:           cfg.Tx,
			MemoryFiles:  cfg.MemoryFiles,
			Journal:      cfg.Journal,
			BotRepo:      cfg.Bots,
			MaxFileBytes: maxFile,
			Clock:        clk,
			Telemetry:    cfg.Telemetry,
		})
		if err != nil {
			return nil, fmt.Errorf("api/memory: init file store: %w", err)
		}
	}

	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = fakes.NewMemoryRepo[httpx.IdempotencyRecord](
			httpx.IdempotencyRecordID,
			fakes.WithClone(httpx.CloneIdempotencyRecord),
		)
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         idemRepo,
		Clock:        clk,
		MaxBodyBytes: maxBody,
	})

	return &Handler{
		store:        fileStore,
		bots:         cfg.Bots,
		memoryFiles:  cfg.MemoryFiles,
		journal:      cfg.Journal,
		commands:     cfg.Commands,
		botLeases:    cfg.BotLeases,
		devices:      cfg.Devices,
		idempotency:  idemMW,
		enforcer:     cfg.Enforcer,
		auditor:      cfg.Auditor,
		maxBodyBytes: maxBody,
		maxFileBytes: maxFile,
		clock:        clk,
		logger:       logger,
		tracer:       tracer,
	}, nil
}

// ListMemoryFiles handles GET /api/v1/bots/{botId}/memory (`listMemoryFiles`).
func (h *Handler) ListMemoryFiles(w http.ResponseWriter, r *http.Request, botID string, _ gen.ListMemoryFilesParams) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.list_files")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		h.writeError(w, r, "", "", "", "listMemoryFiles", "missing_account", err)
		return
	}

	bot, ok := h.requireOwnedBot(w, r.WithContext(ctx), accountID, botID, "memory", "read", "listMemoryFiles")
	if !ok {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_page_params")
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "listMemoryFiles", "invalid_page_params", err)
		return
	}

	page, err := h.memoryFiles.List(ctx, pageParams.ListOpts(map[string]string{"bot_id": bot.ID}))
	if err != nil {
		if pageParams.Cursor != "" && errors.Is(err, ports.ErrInvalidInput) {
			err = httpx.ErrInvalidCursor
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_error")
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "listMemoryFiles", "list_error", err)
		return
	}

	items := make([]gen.MemoryFile, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toGenMemoryFile(row.BotID, row.Path, row.Content, row.Rev, row.UpdatedAt))
	}

	var resp gen.ListMemoryFiles200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
		httpx.WriteNextLink(w, r, next)
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int("item_count", len(items)))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, bot.ID, "", "listMemoryFiles", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// ReadMemoryFile handles GET /api/v1/bots/{botId}/memory/file (`readMemoryFile`).
func (h *Handler) ReadMemoryFile(w http.ResponseWriter, r *http.Request, botID string, params gen.ReadMemoryFileParams) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.read_file")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		h.writeError(w, r, "", "", "", "readMemoryFile", "missing_account", err)
		return
	}

	bot, ok := h.requireOwnedBot(w, r.WithContext(ctx), accountID, botID, "memory", "read", "readMemoryFile")
	if !ok {
		return
	}

	rawPath := ""
	if params.Path != nil {
		rawPath = *params.Path
	} else if r.URL != nil && r.URL.Query().Has("path") {
		rawPath = r.URL.Query().Get("path")
	}
	explicitPath := strings.TrimSpace(rawPath) != ""
	targetPath := memstore.PathMemoryIndex
	if explicitPath {
		targetPath = rawPath
	}

	canonical, isShared, normErr := memstore.NormalizePath(targetPath)
	if normErr != nil {
		h.writePathError(w, r.WithContext(ctx), accountID, bot.ID, "readMemoryFile", "/query/path", normErr)
		return
	}
	if isShared {
		h.writeValidationError(w, r.WithContext(ctx), accountID, bot.ID, "", "readMemoryFile", "/query/path", "shared memory paths must be read via /api/v1/memory/shared")
		return
	}

	file, err := h.store.ReadFile(ctx, bot.ID, canonical)
	if errors.Is(err, memstore.ErrNotFound) {
		if !explicitPath {
			w.Header().Set("Cache-Control", "no-store")
			span.SetStatus(codes.Ok, "ok_default_empty")
			h.logEvent(ctx, slog.LevelInfo, accountID, bot.ID, "", "readMemoryFile", "ok_default_empty")
			_ = httpx.WriteJSON(w, http.StatusOK, toGenMemoryFile(bot.ID, canonical, "", 0, bot.CreatedAt))
			return
		}
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "readMemoryFile", "not_found", ports.ErrNotFound)
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "read_error")
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "readMemoryFile", "read_error", err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, bot.ID, "", "readMemoryFile", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenMemoryFile(file.BotID, file.Path, file.Content, file.Rev, file.UpdatedAt))
}

// WriteMemoryFile handles PUT /api/v1/bots/{botId}/memory/file (`writeMemoryFile`).
func (h *Handler) WriteMemoryFile(w http.ResponseWriter, r *http.Request, botID string, _ gen.WriteMemoryFileParams) {
	h.idempotency.Middleware(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		h.handleWriteMemoryFile(rw, req, botID)
	})).ServeHTTP(w, r)
}

func (h *Handler) handleWriteMemoryFile(w http.ResponseWriter, r *http.Request, botID string) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.write_file")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		h.writeError(w, r, "", "", "", "writeMemoryFile", "missing_account", err)
		return
	}

	bot, ok := h.requireOwnedBot(w, r.WithContext(ctx), accountID, botID, "memory", "write", "writeMemoryFile")
	if !ok {
		return
	}

	rawBody, decodeErr := h.decodeJSONObject(w, r)
	if decodeErr != nil {
		h.writeDecodeError(w, r.WithContext(ctx), accountID, bot.ID, "writeMemoryFile", decodeErr)
		return
	}
	body := gen.WriteMemoryFileJSONRequestBody(rawBody)

	rawPath, err := extractRequiredString(body, "path", "/path")
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "writeMemoryFile", "validation_failed", err)
		return
	}
	canonical, isShared, normErr := memstore.NormalizePath(rawPath)
	if normErr != nil {
		h.writePathError(w, r.WithContext(ctx), accountID, bot.ID, "writeMemoryFile", "/path", normErr)
		return
	}
	if isShared {
		h.writeValidationError(w, r.WithContext(ctx), accountID, bot.ID, "", "writeMemoryFile", "/path", "shared memory paths must be written via /api/v1/memory/shared")
		return
	}

	content, err := extractRequiredContent(body, "content", "/content", h.maxFileBytes)
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "writeMemoryFile", "validation_failed", err)
		return
	}

	baseRev, err := extractRequiredBaseRev(body, "base_rev", "/base_rev")
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "writeMemoryFile", "validation_failed", err)
		return
	}

	runID, err := extractOptionalULID(body, "run_id", "/run_id")
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "writeMemoryFile", "validation_failed", err)
		return
	}

	actor := actorFromContext(ctx, runID)
	newRev, writeErr := h.store.Write(ctx, bot.ID, canonical, content, baseRev, actor)
	if writeErr != nil {
		h.writeMutationError(w, r.WithContext(ctx), accountID, bot.ID, runID, "writeMemoryFile", writeErr)
		return
	}

	updatedAt := h.nowUTC()
	scrubbed := scrubText(content)
	if saved, readErr := h.store.ReadFile(ctx, bot.ID, canonical); readErr == nil && saved.Rev == newRev {
		scrubbed = saved.Content
		updatedAt = saved.UpdatedAt
	}

	if err := h.enqueueBotCommand(ctx, accountID, bot.ID, runID, CommandTypeMemoryWrite, MemoryWriteCommand{
		BotID:     bot.ID,
		Path:      canonical,
		Content:   scrubbed,
		BaseRev:   baseRev,
		Rev:       newRev,
		RunID:     runID,
		Actor:     actor.Label(),
		UpdatedAt: updatedAt,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "command_enqueue_error")
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, runID, "writeMemoryFile", "command_enqueue_error", err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int64("rev", newRev))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, bot.ID, runID, "writeMemoryFile", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenMemoryFile(bot.ID, canonical, scrubbed, newRev, updatedAt))
}

// UndoMemoryChange handles POST /api/v1/bots/{botId}/memory/undo (`undoMemoryChange`).
func (h *Handler) UndoMemoryChange(w http.ResponseWriter, r *http.Request, botID string, _ gen.UndoMemoryChangeParams) {
	h.idempotency.Middleware(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		h.handleUndoMemoryChange(rw, req, botID)
	})).ServeHTTP(w, r)
}

func (h *Handler) handleUndoMemoryChange(w http.ResponseWriter, r *http.Request, botID string) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.undo")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		h.writeError(w, r, "", "", "", "undoMemoryChange", "missing_account", err)
		return
	}

	bot, ok := h.requireOwnedBot(w, r.WithContext(ctx), accountID, botID, "memory", "write", "undoMemoryChange")
	if !ok {
		return
	}

	rawBody, decodeErr := h.decodeJSONObject(w, r)
	if decodeErr != nil {
		h.writeDecodeError(w, r.WithContext(ctx), accountID, bot.ID, "undoMemoryChange", decodeErr)
		return
	}
	body := gen.UndoMemoryChangeJSONRequestBody(rawBody)

	journalID, err := extractRequiredID(body, "journal_id", "/journal_id")
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "undoMemoryChange", "validation_failed", err)
		return
	}

	entry, err := h.journal.Get(ctx, journalID)
	if errors.Is(err, ports.ErrNotFound) || (err == nil && entry.BotID != bot.ID) {
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "undoMemoryChange", "journal_not_found", ports.ErrNotFound)
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "journal_lookup_error")
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "undoMemoryChange", "journal_lookup_error", err)
		return
	}

	var preUndoRev int64
	if cur, curErr := h.store.ReadFile(ctx, bot.ID, entry.Path); curErr == nil {
		preUndoRev = cur.Rev
	}

	if err := h.store.Undo(ctx, bot.ID, journalID); err != nil {
		h.writeMutationError(w, r.WithContext(ctx), accountID, bot.ID, "", "undoMemoryChange", err)
		return
	}

	now := h.nowUTC()
	var (
		result          gen.MemoryFile
		restoredContent *string
	)
	if entry.Before == nil {
		result = toGenMemoryFile(bot.ID, entry.Path, "", 0, now)
	} else if saved, readErr := h.store.ReadFile(ctx, bot.ID, entry.Path); readErr == nil {
		result = toGenMemoryFile(saved.BotID, saved.Path, saved.Content, saved.Rev, saved.UpdatedAt)
		c := result.Content
		restoredContent = &c
	} else if errors.Is(readErr, memstore.ErrNotFound) {
		result = toGenMemoryFile(bot.ID, entry.Path, "", 0, now)
	} else {
		c := scrubText(*entry.Before)
		result = toGenMemoryFile(bot.ID, entry.Path, c, preUndoRev+1, now)
		restoredContent = &c
	}

	actor := actorFromContext(ctx, "")
	if err := h.enqueueBotCommand(ctx, accountID, bot.ID, "", CommandTypeMemoryUndo, MemoryUndoCommand{
		BotID:           bot.ID,
		JournalID:       journalID,
		Path:            entry.Path,
		BaseRev:         preUndoRev,
		TargetRev:       result.Rev,
		RestoredContent: restoredContent,
		HasTargetState:  true,
		Actor:           actor.Label(),
		UpdatedAt:       result.UpdatedAt,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "command_enqueue_error")
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "undoMemoryChange", "command_enqueue_error", err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, bot.ID, "", "undoMemoryChange", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, result)
}

// ListMemoryJournal handles GET /api/v1/bots/{botId}/memory/journal (`listMemoryJournal`).
func (h *Handler) ListMemoryJournal(w http.ResponseWriter, r *http.Request, botID string, params gen.ListMemoryJournalParams) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.list_journal")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		h.writeError(w, r, "", "", "", "listMemoryJournal", "missing_account", err)
		return
	}

	bot, ok := h.requireOwnedBot(w, r.WithContext(ctx), accountID, botID, "knowledge", "read", "listMemoryJournal")
	if !ok {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_page_params")
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "listMemoryJournal", "invalid_page_params", err)
		return
	}

	filter := map[string]string{
		"bot_id": bot.ID,
	}

	rawPath := ""
	if params.Path != nil {
		rawPath = *params.Path
	} else if r.URL != nil && r.URL.Query().Has("path") {
		rawPath = r.URL.Query().Get("path")
	}
	if strings.TrimSpace(rawPath) != "" {
		canonical, isShared, normErr := memstore.NormalizePath(rawPath)
		if normErr != nil {
			h.writePathError(w, r.WithContext(ctx), accountID, bot.ID, "listMemoryJournal", "/query/path", normErr)
			return
		}
		if isShared {
			h.writeValidationError(w, r.WithContext(ctx), accountID, bot.ID, "", "listMemoryJournal", "/query/path", "shared memory paths are not indexed under bot journal routes")
			return
		}
		filter["path"] = canonical
	}

	rawRunID := ""
	if params.RunId != nil {
		rawRunID = *params.RunId
	} else if r.URL != nil && r.URL.Query().Has("run_id") {
		rawRunID = r.URL.Query().Get("run_id")
	}
	if strings.TrimSpace(rawRunID) != "" {
		normRunID, idErr := validateULID(rawRunID, "/query/run_id")
		if idErr != nil {
			h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "listMemoryJournal", "validation_failed", idErr)
			return
		}
		filter["run_id"] = normRunID
	}

	page, err := h.journal.List(ctx, pageParams.ListOpts(filter))
	if err != nil {
		if pageParams.Cursor != "" && errors.Is(err, ports.ErrInvalidInput) {
			err = httpx.ErrInvalidCursor
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_error")
		h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "listMemoryJournal", "list_error", err)
		return
	}

	items := make([]gen.MemoryJournalEntry, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toGenMemoryJournalEntry(row))
	}

	var resp gen.ListMemoryJournal200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
		httpx.WriteNextLink(w, r, next)
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int("item_count", len(items)))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, bot.ID, "", "listMemoryJournal", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// GetSharedMemory handles GET /api/v1/memory/shared (`getSharedMemory`).
func (h *Handler) GetSharedMemory(w http.ResponseWriter, r *http.Request) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.get_shared")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		h.writeError(w, r, "", "", "", "getSharedMemory", "missing_account", err)
		return
	}

	file, err := h.store.ReadFile(ctx, memstore.SharedBotID, memstore.PathSharedMemory)
	if errors.Is(err, memstore.ErrNotFound) {
		w.Header().Set("Cache-Control", "no-store")
		span.SetStatus(codes.Ok, "ok_default_empty")
		h.logEvent(ctx, slog.LevelInfo, accountID, "", "", "getSharedMemory", "ok_default_empty")
		_ = httpx.WriteJSON(w, http.StatusOK, toGenMemoryFile(accountID, memstore.PathSharedMemory, "", 0, h.nowUTC()))
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "read_error")
		h.writeError(w, r.WithContext(ctx), accountID, "", "", "getSharedMemory", "read_error", err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, "", "", "getSharedMemory", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenMemoryFile(file.BotID, file.Path, file.Content, file.Rev, file.UpdatedAt))
}

// PutSharedMemory handles PUT /api/v1/memory/shared (`putSharedMemory`).
func (h *Handler) PutSharedMemory(w http.ResponseWriter, r *http.Request, _ gen.PutSharedMemoryParams) {
	h.idempotency.Middleware(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		h.handlePutSharedMemory(rw, req)
	})).ServeHTTP(w, r)
}

func (h *Handler) handlePutSharedMemory(w http.ResponseWriter, r *http.Request) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.put_shared")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		h.writeError(w, r, "", "", "", "putSharedMemory", "missing_account", err)
		return
	}

	rawBody, decodeErr := h.decodeJSONObject(w, r)
	if decodeErr != nil {
		h.writeDecodeError(w, r.WithContext(ctx), accountID, "", "putSharedMemory", decodeErr)
		return
	}
	body := gen.PutSharedMemoryJSONRequestBody(rawBody)

	targetPath := memstore.PathSharedMemory
	if rawVal, exists := body["path"]; exists && rawVal != nil {
		strPath, ok := rawVal.(string)
		if !ok || strings.TrimSpace(strPath) == "" {
			h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "putSharedMemory", "/path", "path must be a non-empty string under shared/")
			return
		}
		targetPath = strPath
	}
	canonical, isShared, normErr := memstore.NormalizePath(targetPath)
	if normErr != nil {
		h.writePathError(w, r.WithContext(ctx), accountID, "", "putSharedMemory", "/path", normErr)
		return
	}
	if !isShared {
		h.writeValidationError(w, r.WithContext(ctx), accountID, "", "", "putSharedMemory", "/path", "shared memory path must start with shared/")
		return
	}

	content, err := extractRequiredContent(body, "content", "/content", h.maxFileBytes)
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, "", "", "putSharedMemory", "validation_failed", err)
		return
	}

	baseRev, err := extractRequiredBaseRev(body, "base_rev", "/base_rev")
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, "", "", "putSharedMemory", "validation_failed", err)
		return
	}

	runID, err := extractOptionalULID(body, "run_id", "/run_id")
	if err != nil {
		h.writeError(w, r.WithContext(ctx), accountID, "", "", "putSharedMemory", "validation_failed", err)
		return
	}

	actor := actorFromContext(ctx, runID)
	newRev, writeErr := h.store.Write(ctx, memstore.SharedBotID, canonical, content, baseRev, actor)
	if writeErr != nil {
		h.writeMutationError(w, r.WithContext(ctx), accountID, "", runID, "putSharedMemory", writeErr)
		return
	}

	updatedAt := h.nowUTC()
	scrubbed := scrubText(content)
	if saved, readErr := h.store.ReadFile(ctx, memstore.SharedBotID, canonical); readErr == nil && saved.Rev == newRev {
		scrubbed = saved.Content
		updatedAt = saved.UpdatedAt
	}

	if err := h.enqueueAccountCommand(ctx, accountID, runID, CommandTypeSharedMemoryWrite, SharedMemoryWriteCommand{
		Path:      canonical,
		Content:   scrubbed,
		BaseRev:   baseRev,
		Rev:       newRev,
		RunID:     runID,
		Actor:     actor.Label(),
		UpdatedAt: updatedAt,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "command_enqueue_error")
		h.writeError(w, r.WithContext(ctx), accountID, "", runID, "putSharedMemory", "command_enqueue_error", err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int64("rev", newRev))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, "", runID, "putSharedMemory", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenMemoryFile(accountID, canonical, scrubbed, newRev, updatedAt))
}

// --- Tenant ownership, command enqueue, validation, and error mapping ---

func (h *Handler) requireOwnedBot(
	w http.ResponseWriter,
	r *http.Request,
	accountID, botID, obj, act, operation string,
) (bots.Bot, bool) {
	trimmed := strings.TrimSpace(botID)
	if trimmed == "" || len(trimmed) > 128 {
		h.rejectBotNotFound(w, r, accountID, obj, act, operation)
		return bots.Bot{}, false
	}
	bot, err := h.bots.Get(r.Context(), trimmed)
	if errors.Is(err, ports.ErrNotFound) {
		page, listErr := h.bots.List(r.Context(), ports.ListOpts{
			Limit:  2,
			Filter: map[string]string{"name": trimmed},
		})
		if listErr == nil && len(page.Items) == 1 {
			return page.Items[0], true
		}
		if listErr != nil && !errors.Is(listErr, ports.ErrInvalidInput) {
			h.writeError(w, r, accountID, "", "", operation, "bot_lookup_error", listErr)
			return bots.Bot{}, false
		}
		h.rejectBotNotFound(w, r, accountID, obj, act, operation)
		return bots.Bot{}, false
	}
	if err != nil {
		h.writeError(w, r, accountID, "", "", operation, "bot_lookup_error", err)
		return bots.Bot{}, false
	}
	return bot, true
}

func (h *Handler) rejectBotNotFound(w http.ResponseWriter, r *http.Request, accountID, obj, act, operation string) {
	if principal, ok := authzenforcer.PrincipalFromContext(r.Context()); ok {
		// Never leak bot existence or target tenant across account boundaries.
		authzenforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditor, h.enforcer, h.logger)
		return
	}
	h.logEvent(r.Context(), slog.LevelInfo, accountID, "", "", operation, "not_found")
	httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
}

func (h *Handler) enqueueBotCommand(
	ctx context.Context,
	accountID, botID, runID, cmdType string,
	payload any,
) error {
	if h.commands == nil {
		return nil
	}
	targetDevices, err := h.resolveBotDevices(ctx, botID)
	if err != nil {
		return err
	}
	if len(targetDevices) == 0 {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	for _, deviceID := range targetDevices {
		if _, err := h.commands.Enqueue(ctx, deviceID, cmdType, raw); err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				// Device was revoked concurrently between lookup and enqueue.
				h.logEvent(ctx, slog.LevelWarn, accountID, botID, runID, cmdType, "device_gone_skipped")
				continue
			}
			return err
		}
	}
	return nil
}

func (h *Handler) enqueueAccountCommand(
	ctx context.Context,
	accountID, runID, cmdType string,
	payload any,
) error {
	if h.commands == nil || h.devices == nil {
		return nil
	}
	deviceIDs, err := h.listActiveDeviceIDs(ctx)
	if err != nil {
		return err
	}
	if len(deviceIDs) == 0 {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	for _, deviceID := range deviceIDs {
		if _, err := h.commands.Enqueue(ctx, deviceID, cmdType, raw); err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.logEvent(ctx, slog.LevelWarn, accountID, "", runID, cmdType, "device_gone_skipped")
				continue
			}
			return err
		}
	}
	return nil
}

func (h *Handler) resolveBotDevices(ctx context.Context, botID string) ([]string, error) {
	if h.botLeases != nil {
		lease, err := h.botLeases.Get(ctx, botID)
		if err == nil && strings.TrimSpace(lease.DeviceID) != "" {
			devID := strings.TrimSpace(lease.DeviceID)
			if h.devices == nil {
				return []string{devID}, nil
			}
			if dev, devErr := h.devices.Get(ctx, devID); devErr == nil && dev.RevokedAt == nil {
				return []string{devID}, nil
			} else if devErr != nil && !errors.Is(devErr, ports.ErrNotFound) {
				return nil, devErr
			}
		}
		if err != nil && !errors.Is(err, ports.ErrNotFound) {
			return nil, err
		}
	}
	if h.devices == nil {
		return nil, nil
	}
	return h.listActiveDeviceIDs(ctx)
}

func (h *Handler) listActiveDeviceIDs(ctx context.Context) ([]string, error) {
	var ids []string
	cursor := ""
	for {
		page, err := h.devices.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return nil, err
		}
		for _, dev := range page.Items {
			if dev.RevokedAt != nil || strings.TrimSpace(dev.ID) == "" {
				continue
			}
			ids = append(ids, strings.TrimSpace(dev.ID))
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return ids, nil
}

func (h *Handler) decodeJSONObject(w http.ResponseWriter, r *http.Request) (map[string]any, error) {
	if r == nil || r.Body == nil {
		return nil, &httpx.FieldError{Field: "", Message: "request body is required"}
	}
	limited := http.MaxBytesReader(w, r.Body, h.maxBodyBytes)
	dec := json.NewDecoder(limited)
	dec.UseNumber()

	var raw any
	if err := dec.Decode(&raw); err != nil {
		if httpx.IsBodyTooLarge(err) {
			return nil, err
		}
		if errors.Is(err, io.EOF) {
			return nil, &httpx.FieldError{Field: "", Message: "request body is required"}
		}
		return nil, fmt.Errorf("%w: malformed JSON body", errMalformedJSON)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected trailing JSON data", errMalformedJSON)
	}
	obj, ok := raw.(map[string]any)
	if !ok || obj == nil {
		return nil, &httpx.FieldError{Field: "", Message: "request body must be a JSON object"}
	}
	return obj, nil
}

var errMalformedJSON = errors.New("malformed json")

func (h *Handler) writeDecodeError(w http.ResponseWriter, r *http.Request, accountID, botID, operation string, err error) {
	if httpx.IsBodyTooLarge(err) {
		h.writeError(w, r, accountID, botID, "", operation, "payload_too_large", err)
		return
	}
	if errors.Is(err, errMalformedJSON) {
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, "", operation, "invalid_json")
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}
	h.writeError(w, r, accountID, botID, "", operation, "validation_failed", err)
}

func (h *Handler) writePathError(w http.ResponseWriter, r *http.Request, accountID, botID, operation, pointer string, err error) {
	if errors.Is(err, memstore.ErrPathEscape) || errors.Is(err, ports.ErrPathEscape) {
		h.logEvent(r.Context(), slog.LevelWarn, accountID, botID, "", operation, "path_escape")
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodePathEscape, &httpx.FieldError{
			Field:   pointer,
			Message: "path escapes allowed memory root",
		})
		return
	}
	h.writeValidationError(w, r, accountID, botID, "", operation, pointer, "invalid memory path; expected MEMORY.md, SOUL.md, memory/*.md, or shared/*.md")
}

func (h *Handler) writeValidationError(w http.ResponseWriter, r *http.Request, accountID, botID, runID, operation, pointer, msg string) {
	h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "validation_failed")
	httpx.FromError(w, r, &httpx.FieldError{
		Field:   pointer,
		Message: msg,
	})
}

func (h *Handler) writeMutationError(w http.ResponseWriter, r *http.Request, accountID, botID, runID, operation string, err error) {
	var ce *memstore.ConflictError
	if errors.As(err, &ce) && ce != nil {
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "conflict")
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, httpx.Problem{
			Status:  http.StatusConflict,
			Code:    httpx.CodeConflict,
			Detail:  fmt.Sprintf("memory revision conflict: expected base_rev %d, current rev is %d", ce.BaseRev, ce.CurrentRev),
			Pointer: "/base_rev",
		})
		return
	}
	switch {
	case errors.Is(err, memstore.ErrMemoryDisabled):
		h.logEvent(r.Context(), slog.LevelInfo, accountID, botID, runID, operation, "memory_disabled")
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, errors.New("memory is disabled for this bot"))
	case errors.Is(err, memstore.ErrFileTooLarge):
		h.writeValidationError(w, r, accountID, botID, runID, operation, "/content", "memory file exceeds maximum allowed size")
	case errors.Is(err, memstore.ErrPathEscape):
		h.writePathError(w, r, accountID, botID, operation, "/path", err)
	case errors.Is(err, memstore.ErrInvalidPath):
		h.writeValidationError(w, r, accountID, botID, runID, operation, "/path", "invalid memory path")
	default:
		h.writeError(w, r, accountID, botID, runID, operation, "mutation_error", err)
	}
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, accountID, botID, runID, operation, outcome string, err error) {
	level := slog.LevelInfo
	p := httpx.MapError(err)
	if p.Status >= http.StatusInternalServerError {
		level = slog.LevelError
	}
	h.logEvent(r.Context(), level, accountID, botID, runID, operation, outcome)
	httpx.FromError(w, r, err)
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, operation, outcome string) {
	if h.logger == nil {
		return
	}
	// Never log file content, tokens, secrets, passwords, or caller email.
	h.logger.LogAttrs(ctx, level, EventAPIMemory,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("operation", operation),
		slog.String("outcome", outcome),
	)
}

func (h *Handler) nowUTC() time.Time {
	if h.clock != nil {
		return h.clock.Now().UTC().Truncate(time.Microsecond)
	}
	return time.Now().UTC().Truncate(time.Microsecond)
}

// --- Field extractors & converters ---

func extractRequiredString(body map[string]any, key, pointer string) (string, error) {
	raw, exists := body[key]
	if !exists || raw == nil {
		return "", &httpx.FieldError{Field: pointer, Message: key + " is required"}
	}
	s, ok := raw.(string)
	if !ok {
		return "", &httpx.FieldError{Field: pointer, Message: key + " must be a string"}
	}
	if strings.TrimSpace(s) == "" {
		return "", &httpx.FieldError{Field: pointer, Message: key + " must not be empty"}
	}
	return s, nil
}

func extractRequiredContent(body map[string]any, key, pointer string, maxBytes int) (string, error) {
	raw, exists := body[key]
	if !exists || raw == nil {
		return "", &httpx.FieldError{Field: pointer, Message: key + " is required"}
	}
	s, ok := raw.(string)
	if !ok {
		return "", &httpx.FieldError{Field: pointer, Message: key + " must be a string"}
	}
	if !utf8.ValidString(s) {
		return "", &httpx.FieldError{Field: pointer, Message: key + " must be valid UTF-8"}
	}
	if maxBytes > 0 && len(s) > maxBytes {
		return "", &httpx.FieldError{Field: pointer, Message: fmt.Sprintf("%s exceeds max size of %d bytes", key, maxBytes)}
	}
	return s, nil
}

func extractRequiredBaseRev(body map[string]any, key, pointer string) (int64, error) {
	raw, exists := body[key]
	if !exists || raw == nil {
		return 0, &httpx.FieldError{Field: pointer, Message: key + " is required"}
	}
	switch v := raw.(type) {
	case json.Number:
		s := strings.TrimSpace(v.String())
		if s == "" || strings.ContainsAny(s, ".eE") {
			return 0, &httpx.FieldError{Field: pointer, Message: key + " must be a non-negative integer"}
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return 0, &httpx.FieldError{Field: pointer, Message: key + " must be a non-negative integer"}
		}
		return n, nil
	case int64:
		if v < 0 {
			return 0, &httpx.FieldError{Field: pointer, Message: key + " must be a non-negative integer"}
		}
		return v, nil
	case int:
		if v < 0 {
			return 0, &httpx.FieldError{Field: pointer, Message: key + " must be a non-negative integer"}
		}
		return int64(v), nil
	default:
		return 0, &httpx.FieldError{Field: pointer, Message: key + " must be a non-negative integer"}
	}
}

func extractRequiredID(body map[string]any, key, pointer string) (string, error) {
	raw, exists := body[key]
	if !exists || raw == nil {
		return "", &httpx.FieldError{Field: pointer, Message: key + " is required"}
	}
	s, ok := raw.(string)
	if !ok {
		return "", &httpx.FieldError{Field: pointer, Message: key + " must be a string"}
	}
	return validateIdentifier(s, pointer)
}

func extractOptionalULID(body map[string]any, key, pointer string) (string, error) {
	raw, exists := body[key]
	if !exists || raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", &httpx.FieldError{Field: pointer, Message: key + " must be a string"}
	}
	if strings.TrimSpace(s) == "" {
		return "", nil
	}
	return validateULID(s, pointer)
}

func validateULID(raw, pointer string) (string, error) {
	id := strings.TrimSpace(raw)
	if !reULID.MatchString(id) {
		return "", &httpx.FieldError{Field: pointer, Message: "must be a valid 26-character Crockford ULID"}
	}
	return id, nil
}

func validateIdentifier(raw, pointer string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || len(id) > maxIdentifierLen {
		return "", &httpx.FieldError{Field: pointer, Message: "identifier must be 1 to 26 characters"}
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return "", &httpx.FieldError{Field: pointer, Message: "identifier contains invalid characters"}
	}
	return id, nil
}

func actorFromContext(ctx context.Context, runID string) memstore.Actor {
	actor := memstore.Actor{
		Kind:  memstore.ActorPerson,
		RunID: runID,
	}
	if principal, ok := authzenforcer.PrincipalFromContext(ctx); ok {
		id := strings.TrimSpace(principal.UserID)
		if id == "" {
			id = strings.TrimSpace(principal.Subject)
		}
		if strings.Contains(id, "@") {
			id = "redacted"
		}
		actor.ID = id
	}
	return actor
}

func toGenMemoryFile(botID, path, content string, rev int64, updatedAt time.Time) gen.MemoryFile {
	return gen.MemoryFile{
		BotId:     botID,
		Path:      path,
		Content:   scrubText(content),
		Rev:       rev,
		UpdatedAt: updatedAt.UTC().Truncate(time.Microsecond),
	}
}

func toGenMemoryJournalEntry(row bots.MemoryJournal) gen.MemoryJournalEntry {
	entry := gen.MemoryJournalEntry{
		Id:        row.ID,
		BotId:     row.BotID,
		Path:      row.Path,
		Actor:     row.Actor,
		CreatedAt: row.CreatedAt.UTC().Truncate(time.Microsecond),
	}
	if row.Before != nil {
		b := scrubText(*row.Before)
		entry.Before = &b
	}
	if row.After != nil {
		a := scrubText(*row.After)
		entry.After = &a
	}
	if row.RunID != nil && strings.TrimSpace(*row.RunID) != "" {
		r := strings.TrimSpace(*row.RunID)
		entry.RunId = &r
	}
	return entry
}

func scrubText(in string) string {
	if in == "" {
		return ""
	}
	out := telemetry.ScrubString(in, false)
	out = reHeaderSecret.ReplaceAllStringFunc(out, func(match string) string {
		parts := reHeaderSecret.FindStringSubmatch(match)
		if len(parts) < 6 {
			return telemetry.RedactedPlaceholder
		}
		prefix := parts[1] + parts[2]
		switch {
		case parts[3] != "":
			return prefix + `"` + telemetry.RedactedPlaceholder + `"`
		case parts[4] != "":
			return prefix + `'` + telemetry.RedactedPlaceholder + `'`
		default:
			if strings.TrimSpace(parts[5]) == telemetry.RedactedPlaceholder {
				return match
			}
			return prefix + telemetry.RedactedPlaceholder
		}
	})
	return out
}

// --- Cloud server delegation & hugo-cloud WireApp ---

// memoryServer wraps a base gen.ServerInterface to serve the 7 memory
// operations while delegating every other OpenAPI operation to base.
type memoryServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so all 7 memory operations are served by h
// while every other operation delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newMemoryServer(base, h, nil)
	s.resolve()
	return s
}

func newMemoryServer(base gen.ServerInterface, h *Handler, a *app.App) *memoryServer {
	if prev, ok := base.(*memoryServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &memoryServer{handler: h, base: base, app: a}
}

func (s *memoryServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *memoryServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *memoryServer) ListMemoryFiles(w http.ResponseWriter, r *http.Request, botID string, params gen.ListMemoryFilesParams) {
	s.handler.ListMemoryFiles(w, r, botID, params)
}

func (s *memoryServer) ReadMemoryFile(w http.ResponseWriter, r *http.Request, botID string, params gen.ReadMemoryFileParams) {
	s.handler.ReadMemoryFile(w, r, botID, params)
}

func (s *memoryServer) WriteMemoryFile(w http.ResponseWriter, r *http.Request, botID string, params gen.WriteMemoryFileParams) {
	s.handler.WriteMemoryFile(w, r, botID, params)
}

func (s *memoryServer) UndoMemoryChange(w http.ResponseWriter, r *http.Request, botID string, params gen.UndoMemoryChangeParams) {
	s.handler.UndoMemoryChange(w, r, botID, params)
}

func (s *memoryServer) ListMemoryJournal(w http.ResponseWriter, r *http.Request, botID string, params gen.ListMemoryJournalParams) {
	s.handler.ListMemoryJournal(w, r, botID, params)
}

func (s *memoryServer) GetSharedMemory(w http.ResponseWriter, r *http.Request) {
	s.handler.GetSharedMemory(w, r)
}

func (s *memoryServer) PutSharedMemory(w http.ResponseWriter, r *http.Request, params gen.PutSharedMemoryParams) {
	s.handler.PutSharedMemory(w, r, params)
}

type devicesCommandsAdapter struct {
	repo *devices.CommandRepo
}

func (a devicesCommandsAdapter) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	row, err := a.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	var res json.RawMessage
	if row.Result != nil {
		res = json.RawMessage(*row.Result)
	}
	return ports.Command{
		DeviceID:  row.DeviceID,
		CSeq:      row.CSeq,
		AccountID: row.AccountID,
		Type:      row.Type,
		Payload:   json.RawMessage(row.Payload),
		Status:    ports.CommandStatus(row.Status),
		Result:    res,
		CreatedAt: row.CreatedAt,
	}, nil
}

// WireApp wires the 7 memory API operations onto hugo-cloud's API App from
// cmd/hugo-cloud/wire.go whenever core.store is registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	cStore, ok := rawStore.(*corestore.Store)
	if !ok || cStore == nil || cStore.DB() == nil {
		return
	}

	botsDialect := bots.DialectPostgres
	devDialect := devices.DialectPostgres
	if cStore.Dialect() == corestore.DialectSQLite {
		botsDialect = bots.DialectSQLite
		devDialect = devices.DialectSQLite
	}

	botsStore, err := bots.New(cStore.DB(), botsDialect, bots.WithClock(a.Clock), bots.WithLogger(a.Logger))
	if err != nil {
		logWireError(a.Logger, "wire_bots_store_failed")
		return
	}

	var (
		botLeases ports.BotLeaseRepo[devices.BotLease]
		devRepo   ports.DeviceRepo[devices.Device]
		commands  = a.Commands
	)
	if devStore, devErr := devices.NewStore(cStore.DB(), devDialect, devices.WithClock(a.Clock), devices.WithLogger(a.Logger)); devErr == nil {
		botLeases = devStore.BotLeases
		devRepo = devStore.Devices
		if commands == nil {
			commands = devicesCommandsAdapter{repo: devStore.Commands}
		}
	}

	var enf *authzenforcer.Enforcer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		enf, _ = rawEnf.(*authzenforcer.Enforcer)
	}
	var auditor authzenforcer.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(cStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	memStore, err := memstore.New(memstore.Config{
		Tx:          botsStore,
		MemoryFiles: botsStore.MemoryFiles(),
		Journal:     botsStore.MemoryJournal(),
		BotRepo:     botsStore.Bots(),
		Bus:         a.Bus,
		Clock:       a.Clock,
		Telemetry:   a.Telemetry,
	})
	if err != nil {
		logWireError(a.Logger, "wire_memory_store_failed")
		return
	}

	handler, err := NewHandler(Config{
		Store:           memStore,
		Bots:            botsStore.Bots(),
		MemoryFiles:     botsStore.MemoryFiles(),
		Journal:         botsStore.MemoryJournal(),
		Tx:              botsStore,
		Commands:        commands,
		BotLeases:       botLeases,
		Devices:         devRepo,
		IdempotencyRepo: a.Repos.Idempotency,
		Enforcer:        enf,
		Auditor:         auditor,
		MaxBodyBytes:    a.Config.MaxBodyBytes,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Telemetry:       a.Telemetry,
	})
	if err != nil {
		logWireError(a.Logger, "wire_handler_failed")
		return
	}

	srv := newMemoryServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register("api.memory", handler)
}

func logWireError(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, EventAPIMemory,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("operation", "wire"),
		slog.String("outcome", outcome),
	)
}
