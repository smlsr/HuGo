// Package memory implements the 7 HUGO Cloud & local memory HTTP API
// operations (listMemoryFiles, readMemoryFile, writeMemoryFile,
// undoMemoryChange, listMemoryJournal, getSharedMemory, putSharedMemory) and
// bot-side command appliers per docs/spec/DESIGN.md §16,
// docs/spec/DOMAIN-FLOWS.md F4/F11/F13, and ticket API-MEMORY.
package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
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
	reHeaderSecret          = regexp.MustCompile(`(?i)\b(cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|(\[REDACTED\]|[^\r\n;,"'}\]]+))`)
	reSecretPlaceholder     = regexp.MustCompile(`(?:\[secret:[A-Za-z0-9._-]+\]|\[REDACTED\])`)
	reExtraRedactedBrackets = regexp.MustCompile(`\[REDACTED\]+`)
	reULID                  = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
)

// Config configures a Handler serving the 7 OpenAPI memory operations.
type Config struct {
	// Store executes optimistic-concurrency memory reads, writes, undo, and
	// secret scrubbing. When Store is supplied directly, Handler always invokes
	// Store (using compensating rollback if command enqueue fails) rather than
	// bypassing it with a bare tx-local FileStore. To combine custom FileStore
	// options (Secrets, Scrub, Policy, Approvals, Knowledge, Events,
	// MemorySwitch, DataDir) with single-SQL-transaction atomicity, leave Store
	// nil and supply StoreConfig together with DB.
	Store *memstore.FileStore

	// StoreConfig optionally configures the memstore.FileStore constructed by
	// NewHandler when Store is nil. Every non-repository dependency on
	// StoreConfig is preserved inside shared SQL transactions.
	StoreConfig *memstore.Config

	// Bots verifies per-bot ownership within the caller's tenant account (required).
	Bots ports.BotRepo[bots.Bot]

	// MemoryFiles lists paginated per-bot memory files (required).
	MemoryFiles memstore.MemoryFileStore

	// Journal lists paginated memory_journal entries and validates journal ownership (required).
	Journal ports.MemoryJournalRepo[bots.MemoryJournal]

	// Tx optionally supplies transaction support when constructing a default FileStore
	// or performing compensating rollback outside a shared SQL transaction.
	Tx ports.Tx

	// DB optionally supplies the shared *gorm.DB backing bots, devices, and
	// computers so memory writes/undo and command enqueues commit atomically in
	// one SQL transaction. When DB is nil or a custom Commands implementation is
	// injected, Handler rolls back the memory mutation if command enqueue fails.
	DB *gorm.DB

	// Commands optionally enqueues ordered cloud-to-bot commands (`memory.write`,
	// `memory.undo`, `memory.shared.write`) after persisting cloud writes (F4).
	Commands ports.Commands

	// BotLeases resolves the device currently holding a bot's execution lease.
	BotLeases ports.BotLeaseRepo[devices.BotLease]

	// Devices resolves active non-revoked devices in an account for shared memory
	// fan-out and single-bot host verification.
	Devices ports.DeviceRepo[devices.Device]

	// Computers resolves bot.ComputerID -> computer.DeviceID when a bot has no
	// active execution lease.
	Computers ports.ComputerRepo[computers.Computer]

	// Bus optionally publishes gen.MemoryChangedEvent after committed SQL transactions.
	Bus ports.Bus

	// IdempotencyRepo stores principal-scoped Idempotency-Key responses for mutation
	// retries. Defaults to a concurrency-safe in-memory repository when nil.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// Enforcer, EnforcerInterface, and ResolveEnforcer supply the Casbin
	// enforcer invoked fail-closed by Handler on every operation. If none
	// resolves to a non-nil enforcer, Handler fails closed with 503.
	Enforcer          *authzenforcer.Enforcer
	EnforcerInterface app.Enforcer
	ResolveEnforcer   func() app.Enforcer
	Auditor           authzenforcer.AuditRecorder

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
	store         *memstore.FileStore
	storeCfg      memstore.Config
	writeMu       *sync.Mutex
	bots          ports.BotRepo[bots.Bot]
	memoryFiles   memstore.MemoryFileStore
	journal       ports.MemoryJournalRepo[bots.MemoryJournal]
	tx            ports.Tx
	sqlDB         *gorm.DB
	useSQLTx      bool
	botsDialect   bots.Dialect
	devDialect    devices.Dialect
	compDialect   computers.Dialect
	commands      ports.Commands
	botLeases     ports.BotLeaseRepo[devices.BotLease]
	devices       ports.DeviceRepo[devices.Device]
	computers     ports.ComputerRepo[computers.Computer]
	bus           ports.Bus
	idempotency   *httpx.IdempotencyMiddleware
	enforcer      *authzenforcer.Enforcer
	enforcerIface app.Enforcer
	resolveEnf    func() app.Enforcer
	auditor       authzenforcer.AuditRecorder
	maxBodyBytes  int64
	maxFileBytes  int
	clock         ports.Clock
	logger        *slog.Logger
	tracer        trace.Tracer
	telemetry     *telemetry.Providers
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

	bus := cfg.Bus
	if bus == nil && cfg.StoreConfig != nil {
		bus = cfg.StoreConfig.Bus
	}

	var storeCfg memstore.Config
	if cfg.StoreConfig != nil {
		storeCfg = *cfg.StoreConfig
		if len(storeCfg.Secrets) > 0 {
			storeCfg.Secrets = slices.Clone(storeCfg.Secrets)
		}
	}
	if storeCfg.Tx == nil {
		storeCfg.Tx = cfg.Tx
	}
	if storeCfg.MemoryFiles == nil {
		storeCfg.MemoryFiles = cfg.MemoryFiles
	}
	if storeCfg.Journal == nil {
		storeCfg.Journal = cfg.Journal
	}
	if storeCfg.BotRepo == nil {
		storeCfg.BotRepo = cfg.Bots
	}
	if storeCfg.Bus == nil {
		storeCfg.Bus = bus
	}
	if storeCfg.MaxFileBytes <= 0 {
		storeCfg.MaxFileBytes = maxFile
	}
	if storeCfg.Clock == nil {
		storeCfg.Clock = clk
	}
	if storeCfg.Telemetry == nil {
		storeCfg.Telemetry = cfg.Telemetry
	}

	fileStore := cfg.Store
	if fileStore == nil {
		var err error
		fileStore, err = memstore.New(storeCfg)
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

	botsDialect := bots.DialectSQLite
	devDialect := devices.DialectSQLite
	compDialect := computers.DialectSQLite
	commands := cfg.Commands
	botLeases := cfg.BotLeases
	devRepo := cfg.Devices
	compRepo := cfg.Computers
	useSQLTx := false

	if cfg.DB != nil && cfg.DB.Dialector != nil {
		switch strings.ToLower(strings.TrimSpace(cfg.DB.Dialector.Name())) {
		case "postgres", "postgresql", "pgx":
			botsDialect = bots.DialectPostgres
			devDialect = devices.DialectPostgres
			compDialect = computers.DialectPostgres
		default:
			botsDialect = bots.DialectSQLite
			devDialect = devices.DialectSQLite
			compDialect = computers.DialectSQLite
		}
		sqlBackedCommands := false
		if commands == nil {
			if devStore, err := devices.NewStore(cfg.DB, devDialect, devices.WithClock(clk), devices.WithLogger(logger)); err == nil {
				commands = devicesCommandsAdapter{repo: devStore.Commands}
				if botLeases == nil {
					botLeases = devStore.BotLeases
				}
				if devRepo == nil {
					devRepo = devStore.Devices
				}
				sqlBackedCommands = true
			}
		} else if _, isSQLAdapter := commands.(devicesCommandsAdapter); isSQLAdapter {
			sqlBackedCommands = true
		}
		if compRepo == nil {
			if compStore, err := computers.NewStore(cfg.DB, compDialect, computers.WithLogger(logger)); err == nil {
				compRepo = compStore.Computers()
			}
		}
		// Only construct a tx-bound FileStore inside runInSharedSQLTx when
		// NewHandler owns FileStore construction (cfg.Store == nil); an
		// explicitly supplied cfg.Store may carry unexported Secrets, Scrub,
		// Policy, Approvals, Knowledge, Events, MemorySwitch, or DataDir
		// state and must never be bypassed.
		if cfg.Store == nil && sqlBackedCommands {
			useSQLTx = true
		}
	}

	return &Handler{
		store:         fileStore,
		storeCfg:      storeCfg,
		writeMu:       &sync.Mutex{},
		bots:          cfg.Bots,
		memoryFiles:   cfg.MemoryFiles,
		journal:       cfg.Journal,
		tx:            cfg.Tx,
		sqlDB:         cfg.DB,
		useSQLTx:      useSQLTx,
		botsDialect:   botsDialect,
		devDialect:    devDialect,
		compDialect:   compDialect,
		commands:      commands,
		botLeases:     botLeases,
		devices:       devRepo,
		computers:     compRepo,
		bus:           bus,
		idempotency:   idemMW,
		enforcer:      cfg.Enforcer,
		enforcerIface: cfg.EnforcerInterface,
		resolveEnf:    cfg.ResolveEnforcer,
		auditor:       cfg.Auditor,
		maxBodyBytes:  maxBody,
		maxFileBytes:  maxFile,
		clock:         clk,
		logger:        logger,
		tracer:        tracer,
		telemetry:     cfg.Telemetry,
	}, nil
}

// ListMemoryFiles handles GET /api/v1/bots/{botId}/memory (`listMemoryFiles`).
func (h *Handler) ListMemoryFiles(w http.ResponseWriter, r *http.Request, botID string, _ gen.ListMemoryFilesParams) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.list_files")
	defer span.End()

	ctx, _, accountID, ok := h.authorizeOperation(w, r.WithContext(ctx), "listMemoryFiles")
	if !ok {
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

	ctx, _, accountID, ok := h.authorizeOperation(w, r.WithContext(ctx), "readMemoryFile")
	if !ok {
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
	ctx, principal, accountID, ok := h.authorizeOperation(w, r, "writeMemoryFile")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handleWriteMemoryFile(rw, req, accountID, botID)
	})
}

func (h *Handler) handleWriteMemoryFile(w http.ResponseWriter, r *http.Request, accountID, botID string) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.write_file")
	defer span.End()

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
	scrubbed, newRev, updatedAt, mutErr := h.executeBotWrite(ctx, accountID, bot, canonical, content, baseRev, runID, actor)
	if mutErr != nil {
		var enqErr *commandEnqueueError
		if errors.As(mutErr, &enqErr) {
			span.RecordError(enqErr.err)
			span.SetStatus(codes.Error, "command_enqueue_error")
			h.writeError(w, r.WithContext(ctx), accountID, bot.ID, runID, "writeMemoryFile", "command_enqueue_error", enqErr.err)
			return
		}
		h.writeMutationError(w, r.WithContext(ctx), accountID, bot.ID, runID, "writeMemoryFile", mutErr)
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
	ctx, principal, accountID, ok := h.authorizeOperation(w, r, "undoMemoryChange")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handleUndoMemoryChange(rw, req, accountID, botID)
	})
}

func (h *Handler) handleUndoMemoryChange(w http.ResponseWriter, r *http.Request, accountID, botID string) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.undo")
	defer span.End()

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

	actor := actorFromContext(ctx, "")
	result, mutErr := h.executeBotUndo(ctx, accountID, bot, entry, journalID, actor)
	if mutErr != nil {
		var enqErr *commandEnqueueError
		if errors.As(mutErr, &enqErr) {
			span.RecordError(enqErr.err)
			span.SetStatus(codes.Error, "command_enqueue_error")
			h.writeError(w, r.WithContext(ctx), accountID, bot.ID, "", "undoMemoryChange", "command_enqueue_error", enqErr.err)
			return
		}
		h.writeMutationError(w, r.WithContext(ctx), accountID, bot.ID, "", "undoMemoryChange", mutErr)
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

	ctx, _, accountID, ok := h.authorizeOperation(w, r.WithContext(ctx), "listMemoryJournal")
	if !ok {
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

	ctx, _, accountID, ok := h.authorizeOperation(w, r.WithContext(ctx), "getSharedMemory")
	if !ok {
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
	ctx, principal, accountID, ok := h.authorizeOperation(w, r, "putSharedMemory")
	if !ok {
		return
	}
	h.runWithIdempotency(w, r.WithContext(ctx), accountID, principal, func(rw http.ResponseWriter, req *http.Request) {
		h.handlePutSharedMemory(rw, req, accountID)
	})
}

func (h *Handler) handlePutSharedMemory(w http.ResponseWriter, r *http.Request, accountID string) {
	ctx, span := h.tracer.Start(r.Context(), "cloud.api.memory.put_shared")
	defer span.End()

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
	scrubbed, newRev, updatedAt, mutErr := h.executeSharedWrite(ctx, accountID, canonical, content, baseRev, runID, actor)
	if mutErr != nil {
		var enqErr *commandEnqueueError
		if errors.As(mutErr, &enqErr) {
			span.RecordError(enqErr.err)
			span.SetStatus(codes.Error, "command_enqueue_error")
			h.writeError(w, r.WithContext(ctx), accountID, "", runID, "putSharedMemory", "command_enqueue_error", enqErr.err)
			return
		}
		h.writeMutationError(w, r.WithContext(ctx), accountID, "", runID, "putSharedMemory", mutErr)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	span.SetAttributes(attribute.Int64("rev", newRev))
	span.SetStatus(codes.Ok, "ok")
	h.logEvent(ctx, slog.LevelInfo, accountID, "", runID, "putSharedMemory", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toGenMemoryFile(accountID, canonical, scrubbed, newRev, updatedAt))
}

// --- Fail-closed Casbin authorization & principal-scoped idempotency ---

func isNilEnforcer(e app.Enforcer) bool {
	if e == nil {
		return true
	}
	if concrete, ok := e.(*authzenforcer.Enforcer); ok && concrete == nil {
		return true
	}
	return false
}

func (h *Handler) resolveEnforcer() app.Enforcer {
	if h == nil {
		return nil
	}
	if !isNilEnforcer(h.enforcer) {
		return h.enforcer
	}
	if !isNilEnforcer(h.enforcerIface) {
		return h.enforcerIface
	}
	if h.resolveEnf != nil {
		if e := h.resolveEnf(); !isNilEnforcer(e) {
			return e
		}
	}
	return nil
}

func (h *Handler) withEnforcer(enf app.Enforcer) *Handler {
	cp := *h
	cp.enforcer = nil
	cp.enforcerIface = enf
	cp.resolveEnf = nil
	return &cp
}

func (h *Handler) concreteEnforcer(e app.Enforcer) *authzenforcer.Enforcer {
	if concrete, ok := e.(*authzenforcer.Enforcer); ok && concrete != nil {
		return concrete
	}
	if h != nil && h.enforcer != nil {
		return h.enforcer
	}
	return nil
}

func (h *Handler) authorizeOperation(
	w http.ResponseWriter,
	r *http.Request,
	operation string,
) (context.Context, authzenforcer.Principal, string, bool) {
	ctx := r.Context()
	enf := h.resolveEnforcer()
	if enf == nil {
		h.logEvent(ctx, slog.LevelError, "", "", "", operation, "enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return nil, authzenforcer.Principal{}, "", false
	}

	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "", "", operation, "unauthenticated")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return nil, authzenforcer.Principal{}, "", false
	}

	entry, found := gen.LookupOperationAuthz(operation)
	if !found || entry.Obj == "" || entry.Act == "" {
		h.recordForbiddenRefusal(ctx, principal, operation, entry.Obj, entry.Act)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return nil, authzenforcer.Principal{}, "", false
	}

	accountID := strings.TrimSpace(principal.AccountID)
	platformAuthorized := false

	// Check every explicit tenant selector (context account, X-Hugo-Account, query params)
	// against the authenticated principal's account; cross-tenant attempts return 404 + audit.
	var targetCandidates []string
	if ctxAcct, hasCtx := ports.AccountFromContext(ctx); hasCtx && strings.TrimSpace(ctxAcct) != "" {
		targetCandidates = append(targetCandidates, strings.TrimSpace(ctxAcct))
	}
	if r != nil {
		if hdrAcct := strings.TrimSpace(r.Header.Get(authzenforcer.HeaderTargetAccount)); hdrAcct != "" {
			targetCandidates = append(targetCandidates, hdrAcct)
		}
		if r.URL != nil {
			q := r.URL.Query()
			if qAcct := strings.TrimSpace(q.Get("account_id")); qAcct != "" {
				targetCandidates = append(targetCandidates, qAcct)
			} else if qAcct := strings.TrimSpace(q.Get("account")); qAcct != "" {
				targetCandidates = append(targetCandidates, qAcct)
			}
		}
	}

	for _, candidate := range targetCandidates {
		if matchesPrincipalAccount(principal, candidate) {
			continue
		}
		allowed, err := enf.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, entry.Obj, entry.Act)
		if err != nil {
			if errors.Is(err, errAuthorizerUnavailable) {
				h.logEvent(ctx, slog.LevelError, accountID, "", "", operation, "enforcer_unavailable")
				httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
				return nil, authzenforcer.Principal{}, "", false
			}
			h.logEvent(ctx, slog.LevelError, accountID, "", "", operation, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, "", false
		}
		if !allowed {
			authzenforcer.RejectCrossTenant(w, r, principal, entry.Obj, entry.Act, h.auditor, h.concreteEnforcer(enf), h.logger)
			return nil, authzenforcer.Principal{}, "", false
		}
		platformAuthorized = true
		normalized := strings.TrimPrefix(candidate, authzenforcer.AccountDomainPrefix)
		if normalized != "" {
			accountID = normalized
		}
	}

	ctx = ports.WithAccount(ctx, accountID)
	if !platformAuthorized {
		allowed, err := enf.Enforce(ctx, principal.Subject, principal.Domain(), entry.Obj, entry.Act)
		if err != nil {
			if errors.Is(err, errAuthorizerUnavailable) {
				h.logEvent(ctx, slog.LevelError, accountID, "", "", operation, "enforcer_unavailable")
				httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
				return nil, authzenforcer.Principal{}, "", false
			}
			h.logEvent(ctx, slog.LevelError, accountID, "", "", operation, "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, "", false
		}
		if !allowed {
			h.recordForbiddenRefusal(ctx, principal, operation, entry.Obj, entry.Act)
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return nil, authzenforcer.Principal{}, "", false
		}
	}

	return ctx, principal, accountID, true
}

func matchesPrincipalAccount(p authzenforcer.Principal, raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	trimmed = strings.TrimPrefix(trimmed, authzenforcer.AccountDomainPrefix)
	if strings.EqualFold(trimmed, strings.TrimSpace(p.AccountID)) {
		return true
	}
	if slug := strings.TrimSpace(p.AccountSlug); slug != "" && strings.EqualFold(trimmed, slug) {
		return true
	}
	return false
}

func (h *Handler) recordForbiddenRefusal(ctx context.Context, principal authzenforcer.Principal, operation, obj, act string) {
	h.logEvent(ctx, slog.LevelWarn, principal.AccountID, "", "", operation, "forbidden")
	if h.auditor == nil {
		return
	}
	target := obj
	if target == "" {
		target = "memory"
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.nowUTC(),
		AccountID: principal.AccountID,
		Actor:     sanitizeAuditActor(principal),
		Obj:       obj,
		Act:       act,
		Operation: operation,
		Target:    target,
		Outcome:   "deny",
		Reason:    "forbidden",
		Status:    http.StatusForbidden,
	})
}

func sanitizeAuditActor(p authzenforcer.Principal) string {
	for _, candidate := range []string{p.UserID, p.Subject} {
		c := strings.TrimSpace(candidate)
		if c != "" && !strings.Contains(c, "@") {
			return c
		}
	}
	return "unknown"
}

func (h *Handler) runWithIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	accountID string,
	principal authzenforcer.Principal,
	fn func(http.ResponseWriter, *http.Request),
) {
	if h.idempotency == nil {
		fn(w, r)
		return
	}
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		fn(w, r)
		return
	}
	if err := validateRawIdempotencyKey(rawKey); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}
	path := ""
	if r.URL != nil {
		path = r.URL.Path
	}
	scopedKey := scopedIdempotencyKey(accountID, principal.Subject, r.Method, path, rawKey)
	cloned := r.Clone(r.Context())
	cloned.Header = r.Header.Clone()
	cloned.Header.Set(httpx.HeaderIdempotencyKey, scopedKey)
	h.idempotency.Middleware(http.HandlerFunc(fn)).ServeHTTP(w, cloned)
}

func validateRawIdempotencyKey(key string) error {
	if len(key) > httpx.MaxIdempotencyKeyLength {
		return &httpx.FieldError{
			Field:   "/header/" + httpx.HeaderIdempotencyKey,
			Message: fmt.Sprintf("must be at most %d characters", httpx.MaxIdempotencyKeyLength),
		}
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return &httpx.FieldError{
				Field:   "/header/" + httpx.HeaderIdempotencyKey,
				Message: "must contain printable ASCII characters without whitespace",
			}
		}
	}
	return nil
}

func scopedIdempotencyKey(accountID, subject, method, path, rawKey string) string {
	sum := sha256.New()
	writeLenPrefixed(sum, strings.TrimSpace(accountID))
	writeLenPrefixed(sum, strings.TrimSpace(subject))
	writeLenPrefixed(sum, strings.ToUpper(strings.TrimSpace(method)))
	writeLenPrefixed(sum, strings.TrimSpace(path))
	writeLenPrefixed(sum, rawKey)
	return hex.EncodeToString(sum.Sum(nil))
}

func writeLenPrefixed(w io.Writer, s string) {
	_, _ = fmt.Fprintf(w, "%d:%s|", len(s), s)
}

// --- Atomic write/undo + command enqueue (SQL tx or compensating rollback) ---

type commandEnqueueError struct {
	err error
}

func (e *commandEnqueueError) Error() string { return e.err.Error() }
func (e *commandEnqueueError) Unwrap() error { return e.err }

type memoryMutationSnapshot struct {
	storageBotID   string
	path           string
	prevFile       bots.MemoryFile
	prevFileExists bool
	prevJournalIDs map[string]struct{}
}

func (h *Handler) snapshotMemoryState(ctx context.Context, storageBotID, canonical string) (memoryMutationSnapshot, error) {
	snap := memoryMutationSnapshot{
		storageBotID:   storageBotID,
		path:           canonical,
		prevJournalIDs: make(map[string]struct{}),
	}
	if prev, err := h.memoryFiles.Get(ctx, bots.MemoryFileKey(storageBotID, canonical)); err == nil {
		snap.prevFile = prev
		snap.prevFileExists = true
	} else if !errors.Is(err, ports.ErrNotFound) {
		return memoryMutationSnapshot{}, err
	}

	cursor := ""
	for {
		page, err := h.journal.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{
				"bot_id": storageBotID,
				"path":   canonical,
			},
		})
		if err != nil {
			return memoryMutationSnapshot{}, err
		}
		for _, row := range page.Items {
			snap.prevJournalIDs[row.ID] = struct{}{}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return snap, nil
}

func (h *Handler) rollbackMemoryState(ctx context.Context, snap memoryMutationSnapshot) {
	restore := func(txCtx context.Context) error {
		if snap.prevFileExists {
			_ = h.memoryFiles.Put(txCtx, snap.prevFile)
		} else {
			_ = h.memoryFiles.Delete(txCtx, bots.MemoryFileKey(snap.storageBotID, snap.path))
		}
		cursor := ""
		var addedIDs []string
		for {
			page, err := h.journal.List(txCtx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
				Filter: map[string]string{
					"bot_id": snap.storageBotID,
					"path":   snap.path,
				},
			})
			if err != nil {
				break
			}
			for _, row := range page.Items {
				if _, existed := snap.prevJournalIDs[row.ID]; !existed {
					addedIDs = append(addedIDs, row.ID)
				}
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		for _, id := range addedIDs {
			_ = h.journal.Delete(txCtx, id)
		}
		return nil
	}
	if h.tx != nil {
		_ = h.tx.InTx(ctx, restore)
		return
	}
	_ = restore(ctx)
}

type txCommandsAdapter struct {
	tx      *gorm.DB
	dialect devices.Dialect
	clock   ports.Clock
}

func (a txCommandsAdapter) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	cmdType = strings.TrimSpace(cmdType)
	if deviceID == "" || cmdType == "" || len(payload) == 0 || !json.Valid(payload) {
		return ports.Command{}, ports.ErrInvalidInput
	}
	txDB := a.tx.WithContext(ctx)
	q := txDB.Table("devices").Select("id").Where("id = ? AND account_id = ? AND revoked_at IS NULL", deviceID, acct)
	if a.dialect == devices.DialectPostgres {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var lockedID string
	if err := q.Take(&lockedID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.Command{}, ports.ErrNotFound
		}
		return ports.Command{}, err
	}
	var maxCSeq int64
	if err := txDB.Table("commands").
		Select("COALESCE(MAX(cseq), 0)").
		Where("device_id = ? AND account_id = ?", deviceID, acct).
		Scan(&maxCSeq).Error; err != nil {
		return ports.Command{}, err
	}
	now := time.Now().UTC()
	if a.clock != nil {
		now = a.clock.Now().UTC()
	}
	now = now.Truncate(time.Microsecond)
	row := devices.Command{
		DeviceID:  deviceID,
		CSeq:      maxCSeq + 1,
		AccountID: acct,
		Type:      cmdType,
		Payload:   devices.JSONB(payload),
		Status:    devices.CommandStatusPending,
		CreatedAt: now,
	}
	if err := txDB.Create(&row).Error; err != nil {
		return ports.Command{}, err
	}
	return row.ToPortCommand(), nil
}

func (h *Handler) runInSharedSQLTx(
	ctx context.Context,
	accountID string,
	fn func(txMem *memstore.FileStore, txBots *bots.Store, txDevs *devices.Store, txComps *computers.Store, txCmds ports.Commands) error,
) error {
	return h.sqlDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if h.botsDialect == bots.DialectPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return err
			}
		}
		txBots, err := bots.New(tx, h.botsDialect, bots.WithClock(h.clock), bots.WithLogger(h.logger))
		if err != nil {
			return err
		}
		txDevs, err := devices.NewStore(tx, h.devDialect, devices.WithClock(h.clock), devices.WithLogger(h.logger))
		if err != nil {
			return err
		}
		txComps, err := computers.NewStore(tx, h.compDialect, computers.WithLogger(h.logger))
		if err != nil {
			return err
		}
		txStoreCfg := h.storeCfg
		if len(txStoreCfg.Secrets) > 0 {
			txStoreCfg.Secrets = slices.Clone(txStoreCfg.Secrets)
		}
		txStoreCfg.Tx = nil
		txStoreCfg.MemoryFiles = txBots.MemoryFiles()
		txStoreCfg.Journal = txBots.MemoryJournal()
		txStoreCfg.BotRepo = txBots.Bots()
		// Defer all non-transactional external side effects (Bus, Events,
		// Knowledge, DataDir) until AFTER h.sqlDB.Transaction commits so a
		// rolled-back transaction never leaves phantom events, disk writes,
		// or bumped KnowledgeBridge revisions.
		txStoreCfg.Bus = nil
		txStoreCfg.Events = nil
		txStoreCfg.Knowledge = nil
		txStoreCfg.DataDir = ""
		if txStoreCfg.MaxFileBytes <= 0 {
			txStoreCfg.MaxFileBytes = h.maxFileBytes
		}
		if txStoreCfg.Clock == nil {
			txStoreCfg.Clock = h.clock
		}
		if txStoreCfg.Telemetry == nil {
			txStoreCfg.Telemetry = h.telemetry
		}
		txMem, err := memstore.New(txStoreCfg)
		if err != nil {
			return err
		}
		txCmds := txCommandsAdapter{tx: tx, dialect: h.devDialect, clock: h.clock}
		return fn(txMem, txBots, txDevs, txComps, txCmds)
	})
}

var postCommitDiskTmpSeq atomic.Uint64

func memoryDiskRelPath(storageBotID, canonical string, isShared bool) string {
	if isShared {
		return canonical
	}
	return "bots/" + storageBotID + "/" + canonical
}

func verifyDataDirNoSymlinks(root *os.Root, relSlash string, allowMissing bool) error {
	parts := strings.Split(relSlash, "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		info, err := root.Lstat(filepath.FromSlash(cur))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if allowMissing {
					return nil
				}
				return memstore.ErrNotFound
			}
			return memstore.ErrPathEscape
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return memstore.ErrPathEscape
		}
	}
	return nil
}

func checkDataDirConfinement(dataDir, storageBotID, canonical string, isShared bool) error {
	if dataDir == "" {
		return nil
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("api/memory: open data root: %w", err)
	}
	defer root.Close()
	return verifyDataDirNoSymlinks(root, memoryDiskRelPath(storageBotID, canonical, isShared), true)
}

func writeDataDirConfined(dataDir, storageBotID, canonical string, isShared bool, content string) error {
	if dataDir == "" {
		return nil
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return fmt.Errorf("api/memory: open data root: %w", err)
	}
	defer root.Close()

	rel := memoryDiskRelPath(storageBotID, canonical, isShared)
	if err := verifyDataDirNoSymlinks(root, rel, true); err != nil {
		return err
	}
	relOS := filepath.FromSlash(rel)
	parentOS := filepath.Dir(relOS)
	if parentOS != "." && parentOS != "" {
		if err := root.MkdirAll(parentOS, 0o750); err != nil {
			return fmt.Errorf("api/memory: mkdir data root: %w", err)
		}
	}
	if err := verifyDataDirNoSymlinks(root, rel, true); err != nil {
		return err
	}
	tmpName := filepath.Join(parentOS, fmt.Sprintf(".tmp-mem-%d-%d", os.Getpid(), postCommitDiskTmpSeq.Add(1)))
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("api/memory: create temp file: %w", err)
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return fmt.Errorf("api/memory: write temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return fmt.Errorf("api/memory: close temp file: %w", err)
	}
	if err := root.Rename(tmpName, relOS); err != nil {
		_ = root.Remove(tmpName)
		return fmt.Errorf("api/memory: rename temp file: %w", err)
	}
	return nil
}

func removeDataDirConfined(dataDir, storageBotID, canonical string, isShared bool) error {
	if dataDir == "" {
		return nil
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("api/memory: open data root: %w", err)
	}
	defer root.Close()
	rel := memoryDiskRelPath(storageBotID, canonical, isShared)
	if err := verifyDataDirNoSymlinks(root, rel, true); err != nil {
		return err
	}
	if err := root.Remove(filepath.FromSlash(rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("api/memory: remove file: %w", err)
	}
	return nil
}

func (h *Handler) appendPostCommitEvent(
	ctx context.Context,
	storageBotID, runID, canonical string,
	rev, prevRev int64,
	actorLabel, op string,
	at time.Time,
) {
	if h.storeCfg.Events == nil {
		return
	}
	ev := gen.MemoryChangedEvent{
		Path:      canonical,
		Rev:       rev,
		Actor:     actorLabel,
		Operation: op,
	}
	if prevRev > 0 {
		p := prevRev
		ev.PreviousRev = &p
	}
	_, _ = h.storeCfg.Events.Append(ctx, eventlog.AppendRequest{
		BotID: storageBotID,
		RunID: runID,
		At:    at,
		Event: ev,
	})
}

func (h *Handler) applyPostCommitWriteSideEffects(
	ctx context.Context,
	accountID, storageBotID, canonical string,
	isShared bool,
	content string,
	baseRev, newRev int64,
	beforePtr *string,
	actor memstore.Actor,
	runID string,
	updatedAt time.Time,
) {
	if h.storeCfg.DataDir != "" {
		if err := writeDataDirConfined(h.storeCfg.DataDir, storageBotID, canonical, isShared, content); err != nil {
			h.logEvent(ctx, slog.LevelWarn, accountID, storageBotID, runID, "post_commit_disk_write", "error")
		}
	}
	if h.storeCfg.Knowledge != nil {
		layer := memstore.KnowledgeLayerAgent
		scopeID := storageBotID
		sourceBot := storageBotID
		if isShared || storageBotID == accountID || storageBotID == memstore.SharedBotID {
			layer = memstore.KnowledgeLayerGlobal
			scopeID = accountID
			sourceBot = ""
		}
		status := memstore.KnowledgeStatusActive
		if layer == memstore.KnowledgeLayerGlobal && actor.Kind == memstore.ActorBot {
			status = memstore.KnowledgeStatusProposed
		}
		entry := memstore.KnowledgeEntry{
			AccountID:   accountID,
			Layer:       layer,
			ScopeID:     scopeID,
			Key:         canonical,
			Title:       canonical,
			Content:     content,
			Status:      status,
			Rev:         newRev,
			SourceRunID: runID,
			SourceBotID: sourceBot,
			UpdatedBy:   actor.Label(),
			UpdatedAt:   updatedAt,
		}
		if _, err := h.storeCfg.Knowledge.PutEntryIfRev(ctx, entry, baseRev, beforePtr, "memory:"+canonical); err != nil {
			h.logEvent(ctx, slog.LevelWarn, accountID, storageBotID, runID, "post_commit_knowledge_sync", "error")
		}
	}
	h.appendPostCommitEvent(ctx, storageBotID, runID, canonical, newRev, baseRev, actor.Label(), "write", updatedAt)
	h.publishMemoryChanged(ctx, accountID, storageBotID, canonical, newRev, baseRev, actor.Label(), "write")
}

func (h *Handler) applyPostCommitUndoSideEffects(
	ctx context.Context,
	accountID, storageBotID, canonical string,
	isShared bool,
	journalID string,
	preUndoRev, newRev int64,
	beforeUndoPtr, restoredContentPtr *string,
	updatedAt time.Time,
) {
	undoActor := "undo:" + journalID
	if h.storeCfg.DataDir != "" {
		var diskErr error
		if restoredContentPtr == nil {
			diskErr = removeDataDirConfined(h.storeCfg.DataDir, storageBotID, canonical, isShared)
		} else {
			diskErr = writeDataDirConfined(h.storeCfg.DataDir, storageBotID, canonical, isShared, *restoredContentPtr)
		}
		if diskErr != nil {
			h.logEvent(ctx, slog.LevelWarn, accountID, storageBotID, "", "post_commit_disk_undo", "error")
		}
	}
	if h.storeCfg.Knowledge != nil {
		layer := memstore.KnowledgeLayerAgent
		scopeID := storageBotID
		sourceBot := storageBotID
		if isShared || storageBotID == accountID || storageBotID == memstore.SharedBotID {
			layer = memstore.KnowledgeLayerGlobal
			scopeID = accountID
			sourceBot = ""
		}
		if restoredContentPtr == nil {
			if err := h.storeCfg.Knowledge.ArchiveEntry(ctx, layer, scopeID, canonical, preUndoRev, beforeUndoPtr, undoActor, "", undoActor); err != nil && !errors.Is(err, ports.ErrNotFound) {
				h.logEvent(ctx, slog.LevelWarn, accountID, storageBotID, "", "post_commit_knowledge_archive", "error")
			}
		} else {
			entry := memstore.KnowledgeEntry{
				AccountID:   accountID,
				Layer:       layer,
				ScopeID:     scopeID,
				Key:         canonical,
				Title:       canonical,
				Content:     *restoredContentPtr,
				Status:      memstore.KnowledgeStatusActive,
				Rev:         newRev,
				SourceBotID: sourceBot,
				UpdatedBy:   undoActor,
				UpdatedAt:   updatedAt,
			}
			if _, err := h.storeCfg.Knowledge.PutEntryIfRev(ctx, entry, preUndoRev, beforeUndoPtr, "memory:"+canonical); err != nil {
				h.logEvent(ctx, slog.LevelWarn, accountID, storageBotID, "", "post_commit_knowledge_undo", "error")
			}
		}
	}
	h.appendPostCommitEvent(ctx, storageBotID, "", canonical, newRev, preUndoRev, undoActor, "undo", updatedAt)
	h.publishMemoryChanged(ctx, accountID, storageBotID, canonical, newRev, preUndoRev, undoActor, "undo")
}

func (h *Handler) publishMemoryChanged(ctx context.Context, accountID, storageBotID, canonical string, rev, prevRev int64, actorLabel, op string) {
	if h.bus == nil {
		return
	}
	ev := gen.MemoryChangedEvent{
		Path:      canonical,
		Rev:       rev,
		Actor:     actorLabel,
		Operation: op,
	}
	if prevRev > 0 {
		p := prevRev
		ev.PreviousRev = &p
	}
	if payload, err := json.Marshal(ev); err == nil {
		topic := "memory.changed." + accountID
		if storageBotID != "" {
			topic = "memory.changed." + storageBotID
		}
		_ = h.bus.Publish(ctx, topic, payload)
	}
}

func (h *Handler) lockWrites() func() {
	if h == nil || h.writeMu == nil {
		return func() {}
	}
	h.writeMu.Lock()
	return h.writeMu.Unlock
}

func knowledgeCoordsFor(accountID, storageBotID string, isShared bool) (memstore.KnowledgeLayer, string) {
	if isShared || storageBotID == accountID || storageBotID == memstore.SharedBotID {
		return memstore.KnowledgeLayerGlobal, accountID
	}
	return memstore.KnowledgeLayerAgent, storageBotID
}

func (h *Handler) precheckKnowledgeWrite(
	ctx context.Context,
	accountID, storageBotID, canonical string,
	isShared bool,
	baseRev int64,
) error {
	if h.storeCfg.Knowledge == nil {
		return nil
	}
	sqlRev := int64(0)
	if row, err := h.memoryFiles.Get(ctx, bots.MemoryFileKey(storageBotID, canonical)); err == nil {
		sqlRev = row.Rev
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	// If SQL itself does not match baseRev, let txMem.Write fail inside the
	// transaction (preserving MemorySwitch/SQL ConflictError precedence) with
	// zero SQL commit.
	if sqlRev != baseRev {
		return nil
	}

	layer, scopeID := knowledgeCoordsFor(accountID, storageBotID, isShared)
	kEntry, err := h.storeCfg.Knowledge.GetEntry(ctx, layer, scopeID, canonical)
	kRev := int64(0)
	kContent := ""
	if err == nil {
		kRev = kEntry.Rev
		kContent = kEntry.Content
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	if kRev != baseRev {
		return &memstore.ConflictError{
			BotID:          storageBotID,
			Path:           canonical,
			BaseRev:        baseRev,
			CurrentRev:     kRev,
			CurrentContent: scrubText(kContent),
		}
	}
	return nil
}

func (h *Handler) precheckKnowledgeUndo(
	ctx context.Context,
	accountID, storageBotID string,
	entry bots.MemoryJournal,
	isShared bool,
) error {
	if h.storeCfg.Knowledge == nil {
		return nil
	}
	sqlRev := int64(0)
	if row, err := h.memoryFiles.Get(ctx, bots.MemoryFileKey(storageBotID, entry.Path)); err == nil {
		sqlRev = row.Rev
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}

	layer, scopeID := knowledgeCoordsFor(accountID, storageBotID, isShared)
	kEntry, err := h.storeCfg.Knowledge.GetEntry(ctx, layer, scopeID, entry.Path)
	if entry.Before == nil {
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return nil
			}
			return err
		}
		if kEntry.Rev != sqlRev {
			return &memstore.ConflictError{
				BotID:          storageBotID,
				Path:           entry.Path,
				BaseRev:        sqlRev,
				CurrentRev:     kEntry.Rev,
				CurrentContent: scrubText(kEntry.Content),
			}
		}
		return nil
	}

	kRev := int64(0)
	kContent := ""
	if err == nil {
		kRev = kEntry.Rev
		kContent = kEntry.Content
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	if kRev != sqlRev {
		return &memstore.ConflictError{
			BotID:          storageBotID,
			Path:           entry.Path,
			BaseRev:        sqlRev,
			CurrentRev:     kRev,
			CurrentContent: scrubText(kContent),
		}
	}
	return nil
}

func (h *Handler) executeBotWrite(
	ctx context.Context,
	accountID string,
	bot bots.Bot,
	canonical, content string,
	baseRev int64,
	runID string,
	actor memstore.Actor,
) (scrubbed string, newRev int64, updatedAt time.Time, err error) {
	unlock := h.lockWrites()
	defer unlock()

	if h.useSQLTx && h.sqlDB != nil {
		if err := h.precheckKnowledgeWrite(ctx, accountID, bot.ID, canonical, false, baseRev); err != nil {
			return "", 0, time.Time{}, err
		}
		var beforePtr *string
		err = h.runInSharedSQLTx(ctx, accountID, func(txMem *memstore.FileStore, txBots *bots.Store, txDevs *devices.Store, txComps *computers.Store, txCmds ports.Commands) error {
			if confErr := checkDataDirConfinement(h.storeCfg.DataDir, bot.ID, canonical, false); confErr != nil {
				return confErr
			}
			if prev, readErr := txMem.ReadFile(ctx, bot.ID, canonical); readErr == nil {
				c := prev.Content
				beforePtr = &c
			}
			rev, writeErr := txMem.Write(ctx, bot.ID, canonical, content, baseRev, actor)
			if writeErr != nil {
				return writeErr
			}
			newRev = rev
			updatedAt = h.nowUTC()
			scrubbed = scrubText(content)
			if saved, readErr := txMem.ReadFile(ctx, bot.ID, canonical); readErr == nil && saved.Rev == newRev {
				scrubbed = saved.Content
				updatedAt = saved.UpdatedAt
			}
			if enqErr := h.enqueueBotCommandWith(
				ctx,
				txCmds,
				txDevs.BotLeases,
				txDevs.Devices,
				txComps.Computers(),
				txBots.Bots(),
				accountID,
				bot,
				runID,
				CommandTypeMemoryWrite,
				MemoryWriteCommand{
					BotID:     bot.ID,
					Path:      canonical,
					Content:   scrubbed,
					BaseRev:   baseRev,
					Rev:       newRev,
					RunID:     runID,
					Actor:     actor.Label(),
					UpdatedAt: updatedAt,
				},
			); enqErr != nil {
				return &commandEnqueueError{err: enqErr}
			}
			return nil
		})
		if err == nil {
			h.applyPostCommitWriteSideEffects(ctx, accountID, bot.ID, canonical, false, scrubbed, baseRev, newRev, beforePtr, actor, runID, updatedAt)
		}
		return scrubbed, newRev, updatedAt, err
	}

	var (
		snap    memoryMutationSnapshot
		hasSnap bool
	)
	if h.commands != nil {
		if s, snapErr := h.snapshotMemoryState(ctx, bot.ID, canonical); snapErr == nil {
			snap = s
			hasSnap = true
		}
	}

	newRev, err = h.store.Write(ctx, bot.ID, canonical, content, baseRev, actor)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	updatedAt = h.nowUTC()
	scrubbed = scrubText(content)
	if saved, readErr := h.store.ReadFile(ctx, bot.ID, canonical); readErr == nil && saved.Rev == newRev {
		scrubbed = saved.Content
		updatedAt = saved.UpdatedAt
	}

	if enqErr := h.enqueueBotCommand(ctx, accountID, bot, runID, CommandTypeMemoryWrite, MemoryWriteCommand{
		BotID:     bot.ID,
		Path:      canonical,
		Content:   scrubbed,
		BaseRev:   baseRev,
		Rev:       newRev,
		RunID:     runID,
		Actor:     actor.Label(),
		UpdatedAt: updatedAt,
	}); enqErr != nil {
		if hasSnap {
			h.rollbackMemoryState(ctx, snap)
		}
		return "", 0, time.Time{}, &commandEnqueueError{err: enqErr}
	}
	return scrubbed, newRev, updatedAt, nil
}

func (h *Handler) executeBotUndo(
	ctx context.Context,
	accountID string,
	bot bots.Bot,
	entry bots.MemoryJournal,
	journalID string,
	actor memstore.Actor,
) (result gen.MemoryFile, err error) {
	unlock := h.lockWrites()
	defer unlock()

	var preUndoRev int64
	if h.useSQLTx && h.sqlDB != nil {
		var (
			beforeUndoPtr   *string
			restoredContent *string
		)
		isShared := strings.HasPrefix(entry.Path, "shared/")
		if err := h.precheckKnowledgeUndo(ctx, accountID, bot.ID, entry, isShared); err != nil {
			return gen.MemoryFile{}, err
		}
		err = h.runInSharedSQLTx(ctx, accountID, func(txMem *memstore.FileStore, txBots *bots.Store, txDevs *devices.Store, txComps *computers.Store, txCmds ports.Commands) error {
			if confErr := checkDataDirConfinement(h.storeCfg.DataDir, bot.ID, entry.Path, isShared); confErr != nil {
				return confErr
			}
			if cur, curErr := txMem.ReadFile(ctx, bot.ID, entry.Path); curErr == nil {
				preUndoRev = cur.Rev
				c := cur.Content
				beforeUndoPtr = &c
			}
			if undoErr := txMem.Undo(ctx, bot.ID, journalID); undoErr != nil {
				return undoErr
			}
			result, restoredContent = h.buildUndoResult(ctx, txMem, bot.ID, entry, preUndoRev)
			if enqErr := h.enqueueBotCommandWith(
				ctx,
				txCmds,
				txDevs.BotLeases,
				txDevs.Devices,
				txComps.Computers(),
				txBots.Bots(),
				accountID,
				bot,
				"",
				CommandTypeMemoryUndo,
				MemoryUndoCommand{
					BotID:           bot.ID,
					JournalID:       journalID,
					Path:            entry.Path,
					BaseRev:         preUndoRev,
					TargetRev:       result.Rev,
					RestoredContent: restoredContent,
					HasTargetState:  true,
					Actor:           actor.Label(),
					UpdatedAt:       result.UpdatedAt,
				},
			); enqErr != nil {
				return &commandEnqueueError{err: enqErr}
			}
			return nil
		})
		if err == nil {
			h.applyPostCommitUndoSideEffects(ctx, accountID, bot.ID, entry.Path, isShared, journalID, preUndoRev, result.Rev, beforeUndoPtr, restoredContent, result.UpdatedAt)
		}
		return result, err
	}

	if cur, curErr := h.store.ReadFile(ctx, bot.ID, entry.Path); curErr == nil {
		preUndoRev = cur.Rev
	}
	var (
		snap    memoryMutationSnapshot
		hasSnap bool
	)
	if h.commands != nil {
		if s, snapErr := h.snapshotMemoryState(ctx, bot.ID, entry.Path); snapErr == nil {
			snap = s
			hasSnap = true
		}
	}

	if undoErr := h.store.Undo(ctx, bot.ID, journalID); undoErr != nil {
		return gen.MemoryFile{}, undoErr
	}
	var restoredContent *string
	result, restoredContent = h.buildUndoResult(ctx, h.store, bot.ID, entry, preUndoRev)

	if enqErr := h.enqueueBotCommand(ctx, accountID, bot, "", CommandTypeMemoryUndo, MemoryUndoCommand{
		BotID:           bot.ID,
		JournalID:       journalID,
		Path:            entry.Path,
		BaseRev:         preUndoRev,
		TargetRev:       result.Rev,
		RestoredContent: restoredContent,
		HasTargetState:  true,
		Actor:           actor.Label(),
		UpdatedAt:       result.UpdatedAt,
	}); enqErr != nil {
		if hasSnap {
			h.rollbackMemoryState(ctx, snap)
		}
		return gen.MemoryFile{}, &commandEnqueueError{err: enqErr}
	}
	return result, nil
}

func (h *Handler) buildUndoResult(
	ctx context.Context,
	store *memstore.FileStore,
	botID string,
	entry bots.MemoryJournal,
	preUndoRev int64,
) (gen.MemoryFile, *string) {
	now := h.nowUTC()
	if entry.Before == nil {
		return toGenMemoryFile(botID, entry.Path, "", 0, now), nil
	}
	if saved, readErr := store.ReadFile(ctx, botID, entry.Path); readErr == nil {
		res := toGenMemoryFile(saved.BotID, saved.Path, saved.Content, saved.Rev, saved.UpdatedAt)
		c := res.Content
		return res, &c
	} else if errors.Is(readErr, memstore.ErrNotFound) {
		return toGenMemoryFile(botID, entry.Path, "", 0, now), nil
	}
	c := scrubText(*entry.Before)
	return toGenMemoryFile(botID, entry.Path, c, preUndoRev+1, now), &c
}

func (h *Handler) executeSharedWrite(
	ctx context.Context,
	accountID, canonical, content string,
	baseRev int64,
	runID string,
	actor memstore.Actor,
) (scrubbed string, newRev int64, updatedAt time.Time, err error) {
	unlock := h.lockWrites()
	defer unlock()

	if h.useSQLTx && h.sqlDB != nil {
		if err := h.precheckKnowledgeWrite(ctx, accountID, accountID, canonical, true, baseRev); err != nil {
			return "", 0, time.Time{}, err
		}
		var beforePtr *string
		err = h.runInSharedSQLTx(ctx, accountID, func(txMem *memstore.FileStore, _ *bots.Store, txDevs *devices.Store, _ *computers.Store, txCmds ports.Commands) error {
			if confErr := checkDataDirConfinement(h.storeCfg.DataDir, accountID, canonical, true); confErr != nil {
				return confErr
			}
			if prev, readErr := txMem.ReadFile(ctx, memstore.SharedBotID, canonical); readErr == nil {
				c := prev.Content
				beforePtr = &c
			}
			rev, writeErr := txMem.Write(ctx, memstore.SharedBotID, canonical, content, baseRev, actor)
			if writeErr != nil {
				return writeErr
			}
			newRev = rev
			updatedAt = h.nowUTC()
			scrubbed = scrubText(content)
			if saved, readErr := txMem.ReadFile(ctx, memstore.SharedBotID, canonical); readErr == nil && saved.Rev == newRev {
				scrubbed = saved.Content
				updatedAt = saved.UpdatedAt
			}
			if enqErr := h.enqueueAccountCommandWith(
				ctx,
				txCmds,
				txDevs.Devices,
				accountID,
				runID,
				CommandTypeSharedMemoryWrite,
				SharedMemoryWriteCommand{
					Path:      canonical,
					Content:   scrubbed,
					BaseRev:   baseRev,
					Rev:       newRev,
					RunID:     runID,
					Actor:     actor.Label(),
					UpdatedAt: updatedAt,
				},
			); enqErr != nil {
				return &commandEnqueueError{err: enqErr}
			}
			return nil
		})
		if err == nil {
			h.applyPostCommitWriteSideEffects(ctx, accountID, accountID, canonical, true, scrubbed, baseRev, newRev, beforePtr, actor, runID, updatedAt)
		}
		return scrubbed, newRev, updatedAt, err
	}

	var (
		snap    memoryMutationSnapshot
		hasSnap bool
	)
	if h.commands != nil {
		// Shared memory rows are stored in memory_files/memory_journal under storageBotID = accountID.
		if s, snapErr := h.snapshotMemoryState(ctx, accountID, canonical); snapErr == nil {
			snap = s
			hasSnap = true
		}
	}

	newRev, err = h.store.Write(ctx, memstore.SharedBotID, canonical, content, baseRev, actor)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	updatedAt = h.nowUTC()
	scrubbed = scrubText(content)
	if saved, readErr := h.store.ReadFile(ctx, memstore.SharedBotID, canonical); readErr == nil && saved.Rev == newRev {
		scrubbed = saved.Content
		updatedAt = saved.UpdatedAt
	}

	if enqErr := h.enqueueAccountCommand(ctx, accountID, runID, CommandTypeSharedMemoryWrite, SharedMemoryWriteCommand{
		Path:      canonical,
		Content:   scrubbed,
		BaseRev:   baseRev,
		Rev:       newRev,
		RunID:     runID,
		Actor:     actor.Label(),
		UpdatedAt: updatedAt,
	}); enqErr != nil {
		if hasSnap {
			h.rollbackMemoryState(ctx, snap)
		}
		return "", 0, time.Time{}, &commandEnqueueError{err: enqErr}
	}
	return scrubbed, newRev, updatedAt, nil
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
		authzenforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditor, h.concreteEnforcer(h.resolveEnforcer()), h.logger)
		return
	}
	h.logEvent(r.Context(), slog.LevelInfo, accountID, "", "", operation, "not_found")
	httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
}

func (h *Handler) enqueueBotCommand(
	ctx context.Context,
	accountID string,
	bot bots.Bot,
	runID, cmdType string,
	payload any,
) error {
	return h.enqueueBotCommandWith(ctx, h.commands, h.botLeases, h.devices, h.computers, h.bots, accountID, bot, runID, cmdType, payload)
}

func (h *Handler) enqueueBotCommandWith(
	ctx context.Context,
	commands ports.Commands,
	botLeases ports.BotLeaseRepo[devices.BotLease],
	devRepo ports.DeviceRepo[devices.Device],
	compRepo ports.ComputerRepo[computers.Computer],
	botRepo ports.BotRepo[bots.Bot],
	accountID string,
	bot bots.Bot,
	runID, cmdType string,
	payload any,
) error {
	if commands == nil {
		return nil
	}
	targetDevices, err := h.resolveBotDevicesWith(ctx, botLeases, devRepo, compRepo, botRepo, bot)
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
		if _, err := commands.Enqueue(ctx, deviceID, cmdType, raw); err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				// Device was revoked concurrently between lookup and enqueue.
				h.logEvent(ctx, slog.LevelWarn, accountID, bot.ID, runID, cmdType, "device_gone_skipped")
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
	if _, isSQL := h.commands.(devicesCommandsAdapter); isSQL && h.sqlDB != nil {
		return h.sqlDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if h.devDialect == devices.DialectPostgres {
				if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
					return err
				}
			}
			txDevs, err := devices.NewStore(tx, h.devDialect, devices.WithClock(h.clock), devices.WithLogger(h.logger))
			if err != nil {
				return err
			}
			txCmds := txCommandsAdapter{tx: tx, dialect: h.devDialect, clock: h.clock}
			return h.enqueueAccountCommandWith(ctx, txCmds, txDevs.Devices, accountID, runID, cmdType, payload)
		})
	}
	return h.enqueueAccountCommandWith(ctx, h.commands, h.devices, accountID, runID, cmdType, payload)
}

func (h *Handler) enqueueAccountCommandWith(
	ctx context.Context,
	commands ports.Commands,
	devRepo ports.DeviceRepo[devices.Device],
	accountID, runID, cmdType string,
	payload any,
) error {
	if commands == nil || devRepo == nil {
		return nil
	}
	deviceIDs, err := listActiveDeviceIDsWith(ctx, devRepo)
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
		if _, err := commands.Enqueue(ctx, deviceID, cmdType, raw); err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.logEvent(ctx, slog.LevelWarn, accountID, "", runID, cmdType, "device_gone_skipped")
				continue
			}
			return err
		}
	}
	return nil
}

func (h *Handler) resolveBotDevicesWith(
	ctx context.Context,
	botLeases ports.BotLeaseRepo[devices.BotLease],
	devRepo ports.DeviceRepo[devices.Device],
	compRepo ports.ComputerRepo[computers.Computer],
	botRepo ports.BotRepo[bots.Bot],
	bot bots.Bot,
) ([]string, error) {
	if devRepo == nil {
		return nil, nil
	}
	now := h.nowUTC()

	// 1. Prefer an active, unexpired, non-released lease (Fence >= 1 && ExpiresAt > now)
	// pointing at an unrevoked device.
	hasLeaseRow := false
	if botLeases != nil {
		lease, err := botLeases.Get(ctx, bot.ID)
		if err != nil && !errors.Is(err, ports.ErrNotFound) {
			return nil, err
		}
		if err == nil {
			hasLeaseRow = true
			if lease.Fence >= 1 && lease.ExpiresAt.After(now) {
				if devID := strings.TrimSpace(lease.DeviceID); devID != "" {
					dev, devErr := devRepo.Get(ctx, devID)
					if devErr == nil && dev.RevokedAt == nil {
						return []string{devID}, nil
					}
					if devErr != nil && !errors.Is(devErr, ports.ErrNotFound) {
						return nil, devErr
					}
				}
			}
		}
	}

	// 2. If the bot is explicitly paired to a computer, route ONLY to that
	// computer's unrevoked device (never fall back to unrelated devices).
	if bot.ComputerID != nil && strings.TrimSpace(*bot.ComputerID) != "" {
		if compRepo == nil {
			return nil, nil
		}
		comp, err := compRepo.Get(ctx, strings.TrimSpace(*bot.ComputerID))
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if comp.DeviceID == nil || strings.TrimSpace(*comp.DeviceID) == "" {
			return nil, nil
		}
		devID := strings.TrimSpace(*comp.DeviceID)
		dev, devErr := devRepo.Get(ctx, devID)
		if devErr != nil {
			if errors.Is(devErr, ports.ErrNotFound) {
				return nil, nil
			}
			return nil, devErr
		}
		if dev.RevokedAt != nil {
			return nil, nil
		}
		return []string{devID}, nil
	}

	// 3. Single-bot host fallback only: never revive an expired/released/revoked
	// lease row and never broadcast single-bot commands to multiple devices or
	// accounts with multiple bots.
	if hasLeaseRow {
		return nil, nil
	}
	active, err := listActiveDeviceIDsWith(ctx, devRepo)
	if err != nil {
		return nil, err
	}
	if len(active) != 1 {
		return nil, nil
	}
	singleBot, err := isOnlyBotInAccount(ctx, botRepo, bot.ID)
	if err != nil {
		return nil, err
	}
	if !singleBot {
		return nil, nil
	}
	return []string{active[0]}, nil
}

func isOnlyBotInAccount(ctx context.Context, botRepo ports.BotRepo[bots.Bot], botID string) (bool, error) {
	if botRepo == nil {
		return false, nil
	}
	page, err := botRepo.List(ctx, ports.ListOpts{Limit: 2})
	if err != nil {
		return false, err
	}
	return len(page.Items) == 1 && page.Items[0].ID == botID && page.NextCursor == "", nil
}

func listActiveDeviceIDsWith(ctx context.Context, devRepo ports.DeviceRepo[devices.Device]) ([]string, error) {
	var ids []string
	cursor := ""
	for {
		page, err := devRepo.List(ctx, ports.ListOpts{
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
	// Preserve canonical memstore secret placeholders ([secret:<name>] and
	// [REDACTED]) across scrub passes, matching memstore.FileStore's
	// buildSecretScrubber so telemetry.ScrubString's inline secret matcher does
	// not mangle them and applier replay comparisons stay canonical.
	sentinelPrefix := "\x00HUGOPRES"
	for strings.Contains(in, sentinelPrefix) {
		sentinelPrefix += "_"
	}
	var preserved []string
	out := reSecretPlaceholder.ReplaceAllStringFunc(in, func(m string) string {
		tok := fmt.Sprintf("%s%d\x00", sentinelPrefix, len(preserved))
		preserved = append(preserved, m)
		return tok
	})
	out = telemetry.ScrubString(out, false)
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
	for i, orig := range preserved {
		out = strings.ReplaceAll(out, fmt.Sprintf("%s%d\x00", sentinelPrefix, i), orig)
	}
	return out
}

func canonicalReplayContent(in string) string {
	return reExtraRedactedBrackets.ReplaceAllString(scrubText(in), telemetry.RedactedPlaceholder)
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
	compDialect := computers.DialectPostgres
	if cStore.Dialect() == corestore.DialectSQLite {
		botsDialect = bots.DialectSQLite
		devDialect = devices.DialectSQLite
		compDialect = computers.DialectSQLite
	}

	botsStore, err := bots.New(cStore.DB(), botsDialect, bots.WithClock(a.Clock), bots.WithLogger(a.Logger))
	if err != nil {
		logWireError(a.Logger, "wire_bots_store_failed")
		return
	}

	var (
		botLeases ports.BotLeaseRepo[devices.BotLease]
		devRepo   ports.DeviceRepo[devices.Device]
		compRepo  ports.ComputerRepo[computers.Computer]
		commands  = a.Commands
	)
	if devStore, devErr := devices.NewStore(cStore.DB(), devDialect, devices.WithClock(a.Clock), devices.WithLogger(a.Logger)); devErr == nil {
		botLeases = devStore.BotLeases
		devRepo = devStore.Devices
		if commands == nil {
			commands = devicesCommandsAdapter{repo: devStore.Commands}
		}
	}
	if compStore, compErr := computers.NewStore(cStore.DB(), compDialect, computers.WithLogger(a.Logger)); compErr == nil {
		compRepo = compStore.Computers()
	}

	resolveEnf := func() app.Enforcer {
		if !isNilEnforcer(a.Enforcer) {
			return a.Enforcer
		}
		if a.Repos != nil {
			if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok && rawEnf != nil {
				if e, ok := rawEnf.(app.Enforcer); ok && !isNilEnforcer(e) {
					return e
				}
			}
		}
		return nil
	}

	var auditor authzenforcer.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(cStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	handler, err := NewHandler(Config{
		Bots:            botsStore.Bots(),
		MemoryFiles:     botsStore.MemoryFiles(),
		Journal:         botsStore.MemoryJournal(),
		Tx:              botsStore,
		DB:              cStore.DB(),
		Commands:        commands,
		BotLeases:       botLeases,
		Devices:         devRepo,
		Computers:       compRepo,
		Bus:             a.Bus,
		IdempotencyRepo: a.Repos.Idempotency,
		ResolveEnforcer: resolveEnf,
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
