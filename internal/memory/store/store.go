// Package store implements HUGO's per-bot and shared Markdown memory store,
// change journal, optimistic-concurrency writes, undo, secret scrubbing, and
// memory tools (`memory_read`, `memory_write`) per docs/spec/DESIGN.md §16 and
// docs/spec/DOMAIN-FLOWS.md F11/F13.
package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// PathSoul is the bot's standing instructions file loaded on every run.
	PathSoul = "SOUL.md"
	// PathMemoryIndex is the bot's per-run memory index file (4 KB cap by default).
	PathMemoryIndex = "MEMORY.md"
	// PathArchive holds ended or expired memory notes loaded on demand.
	PathArchive = "memory/archive.md"
	// PathSharedMemory is the account-wide shared memory index (~/.hugo/shared/MEMORY.md).
	PathSharedMemory = "shared/MEMORY.md"

	// SharedBotID is the canonical repository bot_id key used to store account-wide
	// shared memory rows in memory_files and memory_journal.
	SharedBotID = "__shared__"

	// DefaultIndexLimitBytes is the default 4 KB cap applied to MEMORY.md and shared/MEMORY.md.
	DefaultIndexLimitBytes = contextasm.DefaultMemoryLimitBytes
	// DefaultMaxFileBytes caps any single Markdown memory file size (1 MiB).
	DefaultMaxFileBytes = 1 << 20
	// DefaultSearchLimit is the default maximum number of hits returned by Search.
	DefaultSearchLimit = 20

	// EventMemStore is the canonical structured log event name for MEM-STORE outcomes.
	EventMemStore = "mem.mem_store"

	maxBotIDLen = 26
)

var (
	// ErrConflict indicates an optimistic concurrency mismatch on baseRev.
	// Write returns a *ConflictError wrapping ErrConflict (and ports.ErrConflict)
	// carrying the current revision and current content.
	ErrConflict = fmt.Errorf("%w: memory revision conflict", ports.ErrConflict)

	// ErrNotFound indicates the requested memory file or journal entry does not exist
	// (or belongs to another account).
	ErrNotFound = ports.ErrNotFound

	// ErrMemoryDisabled is returned when a bot's MemoryOn switch is off.
	ErrMemoryDisabled = errors.New("memory: memory switch is disabled for bot")

	// ErrInvalidPath is returned when a memory path is outside the supported Markdown layout.
	ErrInvalidPath = fmt.Errorf("%w: invalid memory path", ports.ErrInvalidInput)

	// ErrPathEscape is returned when a memory path attempts traversal, absolute access, or symlink escape.
	ErrPathEscape = fmt.Errorf("%w: memory path escapes confined root", ports.ErrPathEscape)

	// ErrReadOnlyGuestTurn is returned when a guest turn attempts to write private bot memory.
	ErrReadOnlyGuestTurn = errors.New("memory: private bot memory is read-only on guest turns")

	// ErrPolicyDenied is returned when the policy engine or human approval refuses a memory write.
	ErrPolicyDenied = errors.New("memory: write denied by policy")

	// ErrTaintedRequiresPolicy is returned when a tainted write is attempted without an approved policy gate.
	ErrTaintedRequiresPolicy = errors.New("memory: tainted write requires policy gate approval")

	// ErrFileTooLarge is returned when content exceeds MaxFileBytes.
	ErrFileTooLarge = fmt.Errorf("%w: memory file exceeds max size", ports.ErrInvalidInput)
)

var (
	reHeaderSecret      = regexp.MustCompile(`(?i)\b(cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|(\[REDACTED\]|[^\r\n;,"'}\]]+))`)
	reSecretPlaceholder = regexp.MustCompile(`\[secret:[A-Za-z0-9._-]+\]`)
	reDailyLogFile      = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\.md$`)
	tmpFileSeq          atomic.Uint64
)

// ConflictError is returned by Write when baseRev does not match the stored revision.
// It carries CurrentRev and CurrentContent so callers can reconcile without overwriting
// concurrent edits, while keeping CurrentContent out of Error() to avoid logging content.
type ConflictError struct {
	BotID          string
	Path           string
	BaseRev        int64
	CurrentRev     int64
	CurrentContent string
}

// Error implements error without exposing file contents.
func (e *ConflictError) Error() string {
	return fmt.Sprintf("memory conflict on %q: expected rev %d, current rev %d", e.Path, e.BaseRev, e.CurrentRev)
}

// Unwrap lets errors.Is match both ErrConflict and ports.ErrConflict.
func (e *ConflictError) Unwrap() error {
	return ErrConflict
}

// ActorKind identifies who initiated a memory write.
type ActorKind string

const (
	ActorPerson ActorKind = "person"
	ActorBot    ActorKind = "bot"
	ActorUpkeep ActorKind = "upkeep"
	ActorSystem ActorKind = "system"
)

// Actor identifies the initiator and safety context of a memory mutation.
type Actor struct {
	Kind           ActorKind `json:"kind"`
	ID             string    `json:"id,omitempty"`
	RunID          string    `json:"run_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	Origin         string    `json:"origin,omitempty"`
	PolicyMode     ports.PolicyMode
	Tainted        bool `json:"tainted,omitempty"`
	GuestTurn      bool `json:"guest_turn,omitempty"`
	// PolicyApproved marks a write already evaluated and approved by the caller's
	// policy/approval pipeline (for example loop.Runner after Approvals.Await).
	PolicyApproved bool `json:"-"`
}

// Label returns a canonical non-empty actor label persisted in memory_journal.actor.
func (a Actor) Label() string {
	kind := strings.TrimSpace(string(a.Kind))
	if kind == "" {
		kind = string(ActorSystem)
	}
	id := strings.TrimSpace(a.ID)
	if id == "" {
		return kind
	}
	return kind + ":" + id
}

// File represents a stored Markdown memory file and its revision metadata.
type File struct {
	AccountID string    `json:"account_id,omitempty"`
	BotID     string    `json:"bot_id"`
	Path      string    `json:"path"`
	Content   string    `json:"content"`
	Rev       int64     `json:"rev"`
	Shared    bool      `json:"shared,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// JournalEntry captures one before/after change recorded for auditability and undo.
type JournalEntry struct {
	ID        string    `json:"id"`
	AccountID string    `json:"account_id,omitempty"`
	BotID     string    `json:"bot_id"`
	Path      string    `json:"path"`
	Before    *string   `json:"before,omitempty"`
	After     *string   `json:"after,omitempty"`
	RunID     *string   `json:"run_id,omitempty"`
	Actor     string    `json:"actor"`
	CreatedAt time.Time `json:"created_at"`
}

// Hit describes one search match returned by Store.Search.
type Hit struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
	Rev     int64  `json:"rev"`
}

// RunMemory holds the memory inputs loaded when starting a bot run.
type RunMemory struct {
	BotID             string
	MemoryOn          bool
	Soul              string
	Memory            string
	SharedMemory      string
	MemoryLimitBytes  int
	MemoryToolsHidden bool
}

// Store is the core memory store contract from docs/spec/DESIGN.md §16.
type Store interface {
	Index(ctx context.Context, botID string) (string, error)
	Read(ctx context.Context, botID, path string) (string, error)
	Write(ctx context.Context, botID, path, content string, baseRev int64, by Actor) (rev int64, err error)
	Undo(ctx context.Context, botID string, journalID string) error
	Search(ctx context.Context, botID, query string, limit int) ([]Hit, error)
}

// MemorySwitchChecker resolves whether memory is enabled for botID.
type MemorySwitchChecker interface {
	IsMemoryEnabled(ctx context.Context, botID string) (bool, error)
}

// SwitchFunc adapts a function to MemorySwitchChecker.
type SwitchFunc func(ctx context.Context, botID string) (bool, error)

// IsMemoryEnabled invokes f(ctx, botID).
func (f SwitchFunc) IsMemoryEnabled(ctx context.Context, botID string) (bool, error) {
	if f == nil {
		return true, nil
	}
	return f(ctx, botID)
}

// NewBotRepoSwitchChecker reads bots.memory_on from a tenant-scoped BotRepo.
func NewBotRepoSwitchChecker(repo ports.BotRepo[bots.Bot]) MemorySwitchChecker {
	return SwitchFunc(func(ctx context.Context, botID string) (bool, error) {
		if repo == nil {
			return true, nil
		}
		b, err := repo.Get(ctx, botID)
		if err != nil {
			return false, err
		}
		return b.MemoryOn, nil
	})
}

// EventSink appends typed memory.changed events to a bot's local event log.
type EventSink interface {
	Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error)
}

// KnowledgeLayer enumerates the three self-learning knowledge layers (D-043, F13).
type KnowledgeLayer string

const (
	KnowledgeLayerAgent  KnowledgeLayer = "agent_knowledge"
	KnowledgeLayerTask   KnowledgeLayer = "task_knowledge"
	KnowledgeLayerGlobal KnowledgeLayer = "global_knowledge"
)

// KnowledgeStatus enumerates lifecycle states of a knowledge entry.
type KnowledgeStatus string

const (
	KnowledgeStatusActive   KnowledgeStatus = "active"
	KnowledgeStatusProposed KnowledgeStatus = "proposed"
	KnowledgeStatusRejected KnowledgeStatus = "rejected"
	KnowledgeStatusArchived KnowledgeStatus = "archived"
)

// KnowledgeEntry mirrors a row in knowledge_entries for MEM-STORE bridging (D-043).
type KnowledgeEntry struct {
	AccountID   string
	Layer       KnowledgeLayer
	ScopeID     string
	Key         string
	Title       string
	Content     string
	Status      KnowledgeStatus
	Rev         int64
	SourceRunID string
	SourceBotID string
	UpdatedBy   string
	UpdatedAt   time.Time
}

// KnowledgeRevision mirrors a row in knowledge_revisions for MEM-STORE bridging (D-043).
type KnowledgeRevision struct {
	ID        string
	AccountID string
	Layer     KnowledgeLayer
	ScopeID   string
	Key       string
	Rev       int64
	Before    *string
	After     string
	Summary   string
	RunID     string
	Actor     string
	CreatedAt time.Time
}

// KnowledgeBridge synchronizes Markdown memory paths (SOUL.md, MEMORY.md, memory/*.md,
// shared/MEMORY.md) with the three-layer knowledge model using optimistic baseRev concurrency.
type KnowledgeBridge interface {
	GetEntry(ctx context.Context, layer KnowledgeLayer, scopeID, key string) (KnowledgeEntry, error)
	PutEntryIfRev(ctx context.Context, entry KnowledgeEntry, baseRev int64, before *string, summary string) (KnowledgeEntry, error)
	ListRevisions(ctx context.Context, layer KnowledgeLayer, scopeID, key string) ([]KnowledgeRevision, error)
	ArchiveEntry(ctx context.Context, layer KnowledgeLayer, scopeID, key string, baseRev int64, before *string, actor, runID, summary string) error
}

// MemoryFileStore is the minimal repository contract needed by FileStore for memory_files.
type MemoryFileStore interface {
	ports.VersionedRepo[bots.MemoryFile]
}

// Config configures a FileStore instance.
type Config struct {
	// DataDir is the local ~/.hugo root directory confined via os.OpenRoot.
	// Optional when DB repositories are provided; required if persisting to local disk.
	DataDir string
	// DefaultAccountID supplies a fallback account ID for single-tenant local hugod
	// callers when ctx does not already carry an account ID. Leave empty in multi-tenant cloud services.
	DefaultAccountID string
	// IndexLimitBytes overrides the 4 KB cap on MEMORY.md and shared/MEMORY.md returned by Index.
	IndexLimitBytes int
	// MaxFileBytes overrides DefaultMaxFileBytes (1 MiB).
	MaxFileBytes int

	// Optional SQL persistence (internal/store/bots) for cloud sync & local SQLite durability.
	Tx          ports.Tx
	MemoryFiles MemoryFileStore
	Journal     ports.MemoryJournalRepo[bots.MemoryJournal]
	BotRepo     ports.BotRepo[bots.Bot]

	// MemorySwitch overrides BotRepo for resolving per-bot MemoryOn state.
	MemorySwitch MemorySwitchChecker

	// Optional policy & approval gates enforced on tainted writes.
	Policy    ports.Policy
	Approvals ports.Approvals

	// Optional event emission for memory.changed.
	Events EventSink
	Bus    ports.Bus

	// Optional bridge synchronizing legacy Markdown memory files with the three-layer knowledge model.
	Knowledge KnowledgeBridge

	// Secrets registers concrete secret values scrubbed before persisting.
	Secrets []contextasm.NamedSecret
	// Scrub optionally applies additional secret redaction before persisting.
	Scrub func(string) string

	Clock     ports.Clock
	Telemetry *telemetry.Providers
}

type fileKey struct {
	accountID string
	botID     string
	path      string
}

type storedFile struct {
	file File
}

// FileStore implements Store backed by os.OpenRoot disk confinement and/or SQL
// repositories (memory_files + memory_journal), with optimistic baseRev concurrency,
// change journaling, undo, secret scrubbing, and optional knowledge-layer bridging.
type FileStore struct {
	dataDir          string
	defaultAccountID string
	indexLimitBytes  int
	maxFileBytes     int

	tx          ports.Tx
	memoryFiles MemoryFileStore
	journalRepo ports.MemoryJournalRepo[bots.MemoryJournal]
	switchCheck MemorySwitchChecker

	policy    ports.Policy
	approvals ports.Approvals
	events    EventSink
	bus       ports.Bus
	knowledge KnowledgeBridge

	scrubFn func(string) string
	clock   ports.Clock
	tracer  trace.Tracer
	logger  *slog.Logger

	mu            sync.RWMutex
	memFiles      map[fileKey]storedFile
	memJournal    map[string][]JournalEntry // keyed by accountID
	memJournalBy  map[string]JournalEntry   // keyed by journal ID
	memoryEnabled map[string]bool           // local per-bot override when switchCheck is nil
}

var _ Store = (*FileStore)(nil)

// New constructs a validated FileStore from cfg.
func New(cfg Config) (*FileStore, error) {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir != "" {
		abs, err := filepath.Abs(dataDir)
		if err != nil {
			return nil, fmt.Errorf("memory: resolve data dir: %w", err)
		}
		if err := os.MkdirAll(abs, 0o750); err != nil {
			return nil, fmt.Errorf("memory: ensure data dir: %w", err)
		}
		dataDir = abs
	}

	if (cfg.MemoryFiles != nil) != (cfg.Journal != nil) {
		return nil, fmt.Errorf("%w: MemoryFiles and Journal repositories must be configured together", ports.ErrInvalidInput)
	}

	indexLimit := cfg.IndexLimitBytes
	if indexLimit <= 0 {
		indexLimit = DefaultIndexLimitBytes
	}
	maxFileBytes := cfg.MaxFileBytes
	if maxFileBytes <= 0 {
		maxFileBytes = DefaultMaxFileBytes
	}

	switchCheck := cfg.MemorySwitch
	if switchCheck == nil && cfg.BotRepo != nil {
		switchCheck = NewBotRepoSwitchChecker(cfg.BotRepo)
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.memory.store")
		}
		logger = cfg.Telemetry.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.memory.store")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	return &FileStore{
		dataDir:          dataDir,
		defaultAccountID: strings.TrimSpace(cfg.DefaultAccountID),
		indexLimitBytes:  indexLimit,
		maxFileBytes:     maxFileBytes,
		tx:               cfg.Tx,
		memoryFiles:      cfg.MemoryFiles,
		journalRepo:      cfg.Journal,
		switchCheck:      switchCheck,
		policy:           cfg.Policy,
		approvals:        cfg.Approvals,
		events:           cfg.Events,
		bus:              cfg.Bus,
		knowledge:        cfg.Knowledge,
		scrubFn:          buildSecretScrubber(cfg.Secrets, cfg.Scrub),
		clock:            cfg.Clock,
		tracer:           tracer,
		logger:           logger,
		memFiles:         make(map[fileKey]storedFile),
		memJournal:       make(map[string][]JournalEntry),
		memJournalBy:     make(map[string]JournalEntry),
		memoryEnabled:    make(map[string]bool),
	}, nil
}

// DailyLogPath returns the canonical daily log path `memory/log/YYYY-MM-DD.md` for day in UTC.
func DailyLogPath(day time.Time) string {
	return fmt.Sprintf("memory/log/%s.md", day.UTC().Format("2006-01-02"))
}

// TopicPath validates topic and returns its canonical path `memory/<topic>.md`.
func TopicPath(topic string) (string, error) {
	t := strings.TrimSpace(topic)
	if t == "" {
		return "", ErrInvalidPath
	}
	if !strings.HasSuffix(t, ".md") {
		t += ".md"
	}
	canonical, _, err := NormalizePath("memory/" + t)
	if err != nil {
		return "", err
	}
	return canonical, nil
}

// AudiencePath returns the canonical guest-turn audience memory path `memory/audience/<audience>.md`.
func AudiencePath(audience string) (string, error) {
	a := strings.TrimSpace(audience)
	if a == "" {
		return "", ErrInvalidPath
	}
	if !strings.HasSuffix(a, ".md") {
		a += ".md"
	}
	canonical, _, err := NormalizePath("memory/audience/" + a)
	if err != nil {
		return "", err
	}
	return canonical, nil
}

// NormalizePath validates raw and returns its canonical slash-separated relative path
// and whether it targets account-wide shared memory (`shared/...`).
// Traversal, absolute paths, backslashes, NUL bytes, hidden dot-segments, and non-Markdown
// paths are rejected.
func NormalizePath(raw string) (canonical string, isShared bool, err error) {
	if strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", false, ErrPathEscape
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", false, ErrInvalidPath
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false, ErrInvalidPath
	}
	if strings.HasPrefix(trimmed, "/") || (len(trimmed) >= 2 && trimmed[1] == ':') {
		return "", false, ErrPathEscape
	}

	parts := strings.Split(trimmed, "/")
	for _, seg := range parts {
		if seg == "" {
			return "", false, ErrInvalidPath
		}
		if seg == ".." {
			return "", false, ErrPathEscape
		}
		if seg == "." || strings.HasPrefix(seg, ".") {
			return "", false, ErrInvalidPath
		}
	}

	canonical = strings.Join(parts, "/")
	if !strings.HasSuffix(canonical, ".md") {
		return "", false, ErrInvalidPath
	}

	switch {
	case canonical == PathSoul:
		return PathSoul, false, nil
	case canonical == PathMemoryIndex:
		return PathMemoryIndex, false, nil
	case parts[0] == "memory":
		if len(parts) < 2 {
			return "", false, ErrInvalidPath
		}
		if parts[1] == "log" {
			if len(parts) != 3 || !reDailyLogFile.MatchString(parts[2]) {
				return "", false, ErrInvalidPath
			}
			datePart := strings.TrimSuffix(parts[2], ".md")
			if _, parseErr := time.Parse("2006-01-02", datePart); parseErr != nil {
				return "", false, ErrInvalidPath
			}
		}
		return canonical, false, nil
	case parts[0] == "shared":
		if len(parts) < 2 {
			return "", false, ErrInvalidPath
		}
		return canonical, true, nil
	default:
		return "", false, ErrInvalidPath
	}
}

func validateBotID(botID string) (string, error) {
	id := strings.TrimSpace(botID)
	if id == "" || len(id) > maxBotIDLen {
		return "", fmt.Errorf("%w: invalid bot_id", ports.ErrInvalidInput)
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		if r == '/' || r == '\\' || r == '.' || r == '\x00' {
			return "", ErrPathEscape
		}
		return "", fmt.Errorf("%w: invalid bot_id character", ports.ErrInvalidInput)
	}
	return id, nil
}

// SetMemoryEnabled toggles the local per-bot memory switch override (used when no
// external MemorySwitch or BotRepo is configured).
func (s *FileStore) SetMemoryEnabled(botID string, enabled bool) {
	id := strings.TrimSpace(botID)
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memoryEnabled[id] = enabled
}

// IsMemoryEnabled reports whether memory loading, recall, and writes are enabled for botID.
func (s *FileStore) IsMemoryEnabled(ctx context.Context, botID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	id, err := validateBotID(botID)
	if err != nil {
		return false, err
	}
	ctx, _, err = s.resolveAccount(ctx)
	if err != nil {
		return false, err
	}
	if s.switchCheck != nil {
		return s.switchCheck.IsMemoryEnabled(ctx, id)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if enabled, ok := s.memoryEnabled[id]; ok {
		return enabled, nil
	}
	return true, nil
}

// Index returns the bot's MEMORY.md trimmed to IndexLimitBytes (4 KB by default).
// When the bot's memory switch is off, Index returns ("", nil) without deleting the file.
func (s *FileStore) Index(ctx context.Context, botID string) (string, error) {
	ctx, span := s.tracer.Start(ctx, "memory.store.index")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return "", err
	}
	id, err := validateBotID(botID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_bot")
		return "", err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return "", err
	}

	enabled, err := s.IsMemoryEnabled(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "switch_error")
		s.logEvent(ctx, accountID, id, "", "index_error", PathMemoryIndex, 0)
		return "", err
	}
	if !enabled {
		span.SetStatus(codes.Ok, "memory_disabled")
		s.logEvent(ctx, accountID, id, "", "index_disabled", PathMemoryIndex, 0)
		return "", nil
	}

	f, err := s.readFileInternal(ctx, accountID, id, PathMemoryIndex, false)
	if errors.Is(err, ErrNotFound) {
		span.SetStatus(codes.Ok, "empty")
		s.logEvent(ctx, accountID, id, "", "index_empty", PathMemoryIndex, 0)
		return "", nil
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "read_error")
		s.logEvent(ctx, accountID, id, "", "index_error", PathMemoryIndex, 0)
		return "", err
	}

	trimmed := trimIndexToLimit(s.scrub(f.Content), s.indexLimitBytes)
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, accountID, id, "", "index_ok", PathMemoryIndex, f.Rev)
	return trimmed, nil
}

// SharedIndex returns account-wide shared/MEMORY.md trimmed to IndexLimitBytes.
// When botID is non-empty and its memory switch is off, SharedIndex returns ("", nil).
func (s *FileStore) SharedIndex(ctx context.Context, botID string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(botID) != "" {
		enabled, err := s.IsMemoryEnabled(ctx, botID)
		if err != nil {
			return "", err
		}
		if !enabled {
			return "", nil
		}
	}
	f, err := s.readFileInternal(ctx, accountID, accountID, PathSharedMemory, true)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return trimIndexToLimit(s.scrub(f.Content), s.indexLimitBytes), nil
}

// LoadForRun loads SOUL.md (always) and, only when MemoryOn is true, MEMORY.md and
// shared/MEMORY.md trimmed to IndexLimitBytes.
func (s *FileStore) LoadForRun(ctx context.Context, botID string) (RunMemory, error) {
	if err := ctx.Err(); err != nil {
		return RunMemory{}, err
	}
	id, err := validateBotID(botID)
	if err != nil {
		return RunMemory{}, err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		return RunMemory{}, err
	}

	enabled, err := s.IsMemoryEnabled(ctx, id)
	if err != nil {
		return RunMemory{}, err
	}

	var soul string
	if sf, err := s.readFileInternal(ctx, accountID, id, PathSoul, false); err == nil {
		soul = s.scrub(sf.Content)
	} else if !errors.Is(err, ErrNotFound) {
		return RunMemory{}, err
	}

	out := RunMemory{
		BotID:             id,
		MemoryOn:          enabled,
		Soul:              soul,
		MemoryLimitBytes:  s.indexLimitBytes,
		MemoryToolsHidden: !enabled,
	}
	if !enabled {
		return out, nil
	}

	mem, err := s.Index(ctx, id)
	if err != nil {
		return RunMemory{}, err
	}
	shared, err := s.SharedIndex(ctx, id)
	if err != nil {
		return RunMemory{}, err
	}
	out.Memory = mem
	out.SharedMemory = shared
	return out, nil
}

// Read returns the content of a bot or shared memory file.
func (s *FileStore) Read(ctx context.Context, botID, relPath string) (string, error) {
	f, err := s.ReadFile(ctx, botID, relPath)
	if err != nil {
		return "", err
	}
	return f.Content, nil
}

// ReadFile returns the file content and revision metadata for a bot or shared memory file.
func (s *FileStore) ReadFile(ctx context.Context, botID, relPath string) (File, error) {
	ctx, span := s.tracer.Start(ctx, "memory.store.read")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return File{}, err
	}
	canonical, isShared, err := NormalizePath(relPath)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_path")
		return File{}, err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return File{}, err
	}
	storageBotID, err := resolveStorageBotID(accountID, botID, isShared)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_bot")
		return File{}, err
	}

	f, err := s.readFileInternal(ctx, accountID, storageBotID, canonical, isShared)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			span.SetStatus(codes.Ok, "not_found")
		} else {
			span.RecordError(err)
			span.SetStatus(codes.Error, "read_error")
		}
		s.logEvent(ctx, accountID, storageBotID, "", "read_error", canonical, 0)
		return File{}, err
	}
	f.Content = s.scrub(f.Content)
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, accountID, storageBotID, "", "read_ok", canonical, f.Rev)
	return f, nil
}

// Write applies an edit to relPath only if its current revision equals baseRev.
// Otherwise Write returns a *ConflictError (wrapping ErrConflict and ports.ErrConflict)
// carrying the current content and leaves the file untouched.
// Secrets are scrubbed before persisting to DB, disk, journal, or KnowledgeBridge.
func (s *FileStore) Write(ctx context.Context, botID, relPath, content string, baseRev int64, by Actor) (int64, error) {
	ctx, span := s.tracer.Start(ctx, "memory.store.write")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return 0, err
	}
	if baseRev < 0 {
		return 0, fmt.Errorf("%w: baseRev must be non-negative", ports.ErrInvalidInput)
	}
	if len(content) > s.maxFileBytes {
		return 0, ErrFileTooLarge
	}

	canonical, isShared, err := NormalizePath(relPath)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_path")
		return 0, err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return 0, err
	}
	storageBotID, err := resolveStorageBotID(accountID, botID, isShared)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_bot")
		return 0, err
	}

	// Enforce per-bot MemoryOn switch: refuse memory writes when disabled (SOUL.md stays editable by a person).
	if checkBotID := strings.TrimSpace(botID); checkBotID != "" && checkBotID != SharedBotID {
		enabled, swErr := s.IsMemoryEnabled(ctx, checkBotID)
		if swErr != nil {
			span.RecordError(swErr)
			span.SetStatus(codes.Error, "switch_error")
			return 0, swErr
		}
		if !enabled && (canonical != PathSoul || by.Kind != ActorPerson) {
			span.RecordError(ErrMemoryDisabled)
			span.SetStatus(codes.Error, "memory_disabled")
			s.logEvent(ctx, accountID, storageBotID, by.RunID, "write_memory_disabled", canonical, baseRev)
			return 0, ErrMemoryDisabled
		}
	}

	// Enforce guest-turn audience isolation (DESIGN.md §16): private bot memory is read-only.
	if by.GuestTurn && !isAudiencePath(canonical) {
		span.RecordError(ErrReadOnlyGuestTurn)
		span.SetStatus(codes.Error, "guest_read_only")
		s.logEvent(ctx, accountID, storageBotID, by.RunID, "write_guest_denied", canonical, baseRev)
		return 0, ErrReadOnlyGuestTurn
	}

	// Enforce policy gate on tainted writes (DESIGN.md §16, DOMAIN-FLOWS.md F2).
	if by.Tainted && !by.PolicyApproved {
		if err := s.enforceTaintedPolicy(ctx, accountID, storageBotID, canonical, by); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "policy_denied")
			s.logEvent(ctx, accountID, storageBotID, by.RunID, "write_policy_denied", canonical, baseRev)
			return 0, err
		}
	}

	scrubbed := s.scrub(content)
	now := s.nowUTC()
	actorLabel := by.Label()
	var runIDPtr *string
	if rid := strings.TrimSpace(by.RunID); rid != "" {
		runIDPtr = &rid
	}

	var (
		nextRev int64
		prevRev int64
	)

	if s.memoryFiles != nil {
		nextRev, prevRev, err = s.writeSQL(ctx, accountID, storageBotID, canonical, isShared, scrubbed, baseRev, actorLabel, runIDPtr, by.Kind, now)
	} else {
		nextRev, prevRev, err = s.writeMemoryAndDisk(ctx, accountID, storageBotID, canonical, isShared, scrubbed, baseRev, actorLabel, runIDPtr, by.Kind, now)
	}
	if err != nil {
		outcome := "write_error"
		if errors.Is(err, ErrConflict) {
			outcome = "write_conflict"
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		s.logEvent(ctx, accountID, storageBotID, by.RunID, outcome, canonical, baseRev)
		return 0, err
	}

	s.emitChangedEvent(ctx, accountID, storageBotID, by.RunID, canonical, nextRev, prevRev, actorLabel, "write", now)
	span.SetAttributes(attribute.Int64("rev", nextRev))
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, accountID, storageBotID, by.RunID, "write_ok", canonical, nextRev)
	return nextRev, nil
}

// Undo reverts the memory change identified by journalID, restoring the file to its
// recorded Before content (or removing it if the journal entry created the file) and
// recording a new undo entry in memory_journal.
func (s *FileStore) Undo(ctx context.Context, botID string, journalID string) error {
	ctx, span := s.tracer.Start(ctx, "memory.store.undo")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return err
	}
	jid := strings.TrimSpace(journalID)
	if jid == "" {
		return fmt.Errorf("%w: journal_id is required", ports.ErrInvalidInput)
	}
	normBotID, err := validateBotID(botID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_bot")
		return err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return err
	}

	now := s.nowUTC()
	var (
		targetPath  string
		targetBotID string
		newRev      int64
		prevRev     int64
	)

	if s.journalRepo != nil {
		targetBotID, targetPath, newRev, prevRev, err = s.undoSQL(ctx, accountID, normBotID, jid, now)
	} else {
		targetBotID, targetPath, newRev, prevRev, err = s.undoMemoryAndDisk(ctx, accountID, normBotID, jid, now)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "undo_error")
		s.logEvent(ctx, accountID, normBotID, "", "undo_error", targetPath, 0)
		return err
	}

	s.emitChangedEvent(ctx, accountID, targetBotID, "", targetPath, newRev, prevRev, "undo:"+jid, "undo", now)
	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, accountID, targetBotID, "", "undo_ok", targetPath, newRev)
	return nil
}

// Search performs case-insensitive line search across a bot's memory files (and shared/MEMORY.md).
// Returns (nil, nil) when the bot's memory switch is off.
func (s *FileStore) Search(ctx context.Context, botID, query string, limit int) ([]Hit, error) {
	ctx, span := s.tracer.Start(ctx, "memory.store.search")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return nil, err
	}
	id, err := validateBotID(botID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_bot")
		return nil, err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return nil, err
	}

	enabled, err := s.IsMemoryEnabled(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "switch_error")
		return nil, err
	}
	if !enabled {
		span.SetStatus(codes.Ok, "memory_disabled")
		return nil, nil
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = DefaultSearchLimit
	}

	files, err := s.listFilesForSearch(ctx, accountID, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "search_error")
		return nil, err
	}

	var hits []Hit
	for _, f := range files {
		if f.Path == PathSoul {
			continue
		}
		lines := strings.Split(s.scrub(f.Content), "\n")
		for idx, line := range lines {
			if strings.Contains(strings.ToLower(line), q) {
				hits = append(hits, Hit{
					Path:    f.Path,
					Line:    idx + 1,
					Snippet: strings.TrimSpace(line),
					Rev:     f.Rev,
				})
				if len(hits) >= limit {
					span.SetStatus(codes.Ok, "ok")
					s.logEvent(ctx, accountID, id, "", "search_ok", "", 0)
					return hits, nil
				}
			}
		}
	}

	span.SetStatus(codes.Ok, "ok")
	s.logEvent(ctx, accountID, id, "", "search_ok", "", 0)
	return hits, nil
}

// List returns all memory files stored for botID in deterministic ascending path order.
func (s *FileStore) List(ctx context.Context, botID string) ([]File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id, err := validateBotID(botID)
	if err != nil {
		return nil, err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	return s.listFilesInternal(ctx, accountID, id)
}

// ListJournal returns recorded journal entries for botID (optionally filtered by relPath)
// in chronological order, capped by limit (0 returns all entries up to ports.MaxPageLimit).
func (s *FileStore) ListJournal(ctx context.Context, botID, relPath string, limit int) ([]JournalEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, accountID, err := s.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	id, err := validateBotID(botID)
	if err != nil {
		return nil, err
	}
	var canonical string
	if strings.TrimSpace(relPath) != "" {
		var isShared bool
		canonical, isShared, err = NormalizePath(relPath)
		if err != nil {
			return nil, err
		}
		if isShared {
			id = accountID
		}
	}
	if limit <= 0 || limit > ports.MaxPageLimit {
		limit = ports.MaxPageLimit
	}

	if s.journalRepo != nil {
		filter := map[string]string{"bot_id": id}
		if canonical != "" {
			filter["path"] = canonical
		}
		var all []JournalEntry
		cursor := ""
		for {
			page, err := s.journalRepo.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
				Filter: filter,
			})
			if err != nil {
				return nil, err
			}
			for _, row := range page.Items {
				all = append(all, fromBotsJournal(row))
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		sort.Slice(all, func(i, j int) bool {
			if !all[i].CreatedAt.Equal(all[j].CreatedAt) {
				return all[i].CreatedAt.After(all[j].CreatedAt)
			}
			return all[i].ID > all[j].ID
		})
		if len(all) > limit {
			all = all[:limit]
		}
		return all, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	entries := s.memJournal[accountID]
	out := make([]JournalEntry, 0, min(len(entries), limit))
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.BotID != id {
			continue
		}
		if canonical != "" && e.Path != canonical {
			continue
		}
		out = append(out, cloneJournalEntry(e))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// --- Internal persistence implementations ---

func (s *FileStore) writeSQL(
	ctx context.Context,
	accountID, storageBotID, canonical string,
	isShared bool,
	scrubbed string,
	baseRev int64,
	actorLabel string,
	runIDPtr *string,
	actorKind ActorKind,
	now time.Time,
) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		nextRev int64
		prevRev int64
	)

	runInTx := func(txCtx context.Context) error {
		key := bots.MemoryFileKey(storageBotID, canonical)
		var (
			exists         bool
			currentRev     int64
			currentContent string
		)
		existing, err := s.memoryFiles.Get(txCtx, key)
		switch {
		case err == nil:
			exists = true
			currentRev = existing.Rev
			currentContent = existing.Content
		case errors.Is(err, ports.ErrNotFound):
			exists = false
			currentRev = 0
		default:
			return err
		}

		if currentRev != baseRev {
			return &ConflictError{
				BotID:          storageBotID,
				Path:           canonical,
				BaseRev:        baseRev,
				CurrentRev:     currentRev,
				CurrentContent: s.scrub(currentContent),
			}
		}

		prevRev = currentRev
		nextRev = currentRev + 1
		row := bots.MemoryFile{
			AccountID: accountID,
			BotID:     storageBotID,
			Path:      canonical,
			Content:   scrubbed,
			Rev:       nextRev,
			UpdatedAt: now,
		}
		if err := s.memoryFiles.PutIfVersion(txCtx, row, baseRev); err != nil {
			if errors.Is(err, ports.ErrConflict) {
				latest, getErr := s.memoryFiles.Get(txCtx, key)
				if getErr == nil {
					return &ConflictError{
						BotID:          storageBotID,
						Path:           canonical,
						BaseRev:        baseRev,
						CurrentRev:     latest.Rev,
						CurrentContent: s.scrub(latest.Content),
					}
				}
				return &ConflictError{
					BotID:      storageBotID,
					Path:       canonical,
					BaseRev:    baseRev,
					CurrentRev: currentRev,
				}
			}
			return err
		}

		var beforePtr *string
		if exists {
			b := s.scrub(currentContent)
			beforePtr = &b
		}
		afterCopy := scrubbed
		journalRow := bots.MemoryJournal{
			ID:        bots.NewULID(s.clock),
			AccountID: accountID,
			BotID:     storageBotID,
			Path:      canonical,
			Before:    beforePtr,
			After:     &afterCopy,
			RunID:     runIDPtr,
			Actor:     actorLabel,
			CreatedAt: now,
		}
		if err := s.journalRepo.Put(txCtx, journalRow); err != nil {
			return err
		}

		if err := s.syncKnowledgeWrite(txCtx, accountID, storageBotID, canonical, isShared, scrubbed, baseRev, nextRev, beforePtr, actorKind, actorLabel, ptrStr(runIDPtr), now); err != nil {
			return err
		}

		if s.dataDir != "" {
			if err := s.writeDiskConfined(storageBotID, canonical, isShared, scrubbed); err != nil {
				return err
			}
		}
		return nil
	}

	if s.tx != nil {
		if err := s.tx.InTx(ctx, runInTx); err != nil {
			return 0, 0, err
		}
		return nextRev, prevRev, nil
	}
	if err := runInTx(ctx); err != nil {
		return 0, 0, err
	}
	return nextRev, prevRev, nil
}

func (s *FileStore) writeMemoryAndDisk(
	ctx context.Context,
	accountID, storageBotID, canonical string,
	isShared bool,
	scrubbed string,
	baseRev int64,
	actorLabel string,
	runIDPtr *string,
	actorKind ActorKind,
	now time.Time,
) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	k := fileKey{accountID: accountID, botID: storageBotID, path: canonical}
	cur, exists := s.memFiles[k]
	if !exists && s.dataDir != "" {
		// Bootstrap from pre-existing disk file (for example an imported bot folder) as rev 1.
		if diskData, err := s.readDiskConfined(storageBotID, canonical, isShared); err == nil {
			exists = true
			cur = storedFile{
				file: File{
					AccountID: accountID,
					BotID:     storageBotID,
					Path:      canonical,
					Content:   diskData,
					Rev:       1,
					Shared:    isShared,
					UpdatedAt: now,
				},
			}
			s.memFiles[k] = cur
		} else if !errors.Is(err, ErrNotFound) {
			return 0, 0, err
		}
	}

	currentRev := int64(0)
	currentContent := ""
	if exists {
		currentRev = cur.file.Rev
		currentContent = cur.file.Content
	}
	if currentRev != baseRev {
		return 0, 0, &ConflictError{
			BotID:          storageBotID,
			Path:           canonical,
			BaseRev:        baseRev,
			CurrentRev:     currentRev,
			CurrentContent: s.scrub(currentContent),
		}
	}

	nextRev := currentRev + 1
	var beforePtr *string
	if exists {
		b := s.scrub(currentContent)
		beforePtr = &b
	}

	if s.dataDir != "" {
		if err := s.checkDiskConfinement(storageBotID, canonical, isShared); err != nil {
			return 0, 0, err
		}
	}

	if err := s.syncKnowledgeWrite(ctx, accountID, storageBotID, canonical, isShared, scrubbed, baseRev, nextRev, beforePtr, actorKind, actorLabel, ptrStr(runIDPtr), now); err != nil {
		return 0, 0, err
	}

	if s.dataDir != "" {
		if err := s.writeDiskConfined(storageBotID, canonical, isShared, scrubbed); err != nil {
			return 0, 0, err
		}
	}

	afterCopy := scrubbed
	entry := JournalEntry{
		ID:        bots.NewULID(s.clock),
		AccountID: accountID,
		BotID:     storageBotID,
		Path:      canonical,
		Before:    beforePtr,
		After:     &afterCopy,
		RunID:     cloneStrPtr(runIDPtr),
		Actor:     actorLabel,
		CreatedAt: now,
	}

	s.memFiles[k] = storedFile{
		file: File{
			AccountID: accountID,
			BotID:     storageBotID,
			Path:      canonical,
			Content:   scrubbed,
			Rev:       nextRev,
			Shared:    isShared,
			UpdatedAt: now,
		},
	}
	s.memJournal[accountID] = append(s.memJournal[accountID], entry)
	s.memJournalBy[entry.ID] = entry
	return nextRev, currentRev, nil
}

func (s *FileStore) undoSQL(ctx context.Context, accountID, botID, journalID string, now time.Time) (string, string, int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		targetBotID string
		targetPath  string
		newRev      int64
		prevRev     int64
	)

	runInTx := func(txCtx context.Context) error {
		entry, err := s.journalRepo.Get(txCtx, journalID)
		if err != nil {
			return err
		}
		if entry.BotID != botID && entry.BotID != accountID {
			return ErrNotFound
		}
		canonical, isShared, err := NormalizePath(entry.Path)
		if err != nil {
			return err
		}
		targetBotID = entry.BotID
		targetPath = canonical

		key := bots.MemoryFileKey(entry.BotID, canonical)
		var (
			curExists  bool
			curRev     int64
			curContent string
		)
		curRow, getErr := s.memoryFiles.Get(txCtx, key)
		switch {
		case getErr == nil:
			curExists = true
			curRev = curRow.Rev
			curContent = curRow.Content
		case errors.Is(getErr, ports.ErrNotFound):
			curExists = false
			curRev = 0
		default:
			return getErr
		}

		prevRev = curRev
		var beforeUndoPtr *string
		if curExists {
			b := s.scrub(curContent)
			beforeUndoPtr = &b
		}

		undoActor := "undo:" + journalID
		if entry.Before == nil {
			newRev = 0
			if curExists {
				if err := s.memoryFiles.Delete(txCtx, key); err != nil && !errors.Is(err, ports.ErrNotFound) {
					return err
				}
			}
			if s.knowledge != nil {
				layer, scopeID := knowledgeCoords(accountID, entry.BotID, isShared)
				if err := s.knowledge.ArchiveEntry(txCtx, layer, scopeID, canonical, curRev, beforeUndoPtr, undoActor, "", "undo:"+journalID); err != nil && !errors.Is(err, ports.ErrNotFound) {
					return err
				}
			}
			if s.dataDir != "" {
				if err := s.removeDiskConfined(entry.BotID, canonical, isShared); err != nil {
					return err
				}
			}
			return s.journalRepo.Put(txCtx, bots.MemoryJournal{
				ID:        bots.NewULID(s.clock),
				AccountID: accountID,
				BotID:     entry.BotID,
				Path:      canonical,
				Before:    beforeUndoPtr,
				After:     nil,
				Actor:     undoActor,
				CreatedAt: now,
			})
		}

		restored := s.scrub(*entry.Before)
		newRev = curRev + 1
		if err := s.memoryFiles.PutIfVersion(txCtx, bots.MemoryFile{
			AccountID: accountID,
			BotID:     entry.BotID,
			Path:      canonical,
			Content:   restored,
			Rev:       newRev,
			UpdatedAt: now,
		}, curRev); err != nil {
			return err
		}
		if err := s.syncKnowledgeWrite(txCtx, accountID, entry.BotID, canonical, isShared, restored, curRev, newRev, beforeUndoPtr, ActorPerson, undoActor, "", now); err != nil {
			return err
		}
		if s.dataDir != "" {
			if err := s.writeDiskConfined(entry.BotID, canonical, isShared, restored); err != nil {
				return err
			}
		}
		afterCopy := restored
		return s.journalRepo.Put(txCtx, bots.MemoryJournal{
			ID:        bots.NewULID(s.clock),
			AccountID: accountID,
			BotID:     entry.BotID,
			Path:      canonical,
			Before:    beforeUndoPtr,
			After:     &afterCopy,
			Actor:     undoActor,
			CreatedAt: now,
		})
	}

	if s.tx != nil {
		if err := s.tx.InTx(ctx, runInTx); err != nil {
			return "", "", 0, 0, err
		}
		return targetBotID, targetPath, newRev, prevRev, nil
	}
	if err := runInTx(ctx); err != nil {
		return "", "", 0, 0, err
	}
	return targetBotID, targetPath, newRev, prevRev, nil
}

func (s *FileStore) undoMemoryAndDisk(ctx context.Context, accountID, botID, journalID string, now time.Time) (string, string, int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.memJournalBy[journalID]
	if !ok || entry.AccountID != accountID || (entry.BotID != botID && entry.BotID != accountID) {
		return "", "", 0, 0, ErrNotFound
	}
	canonical, isShared, err := NormalizePath(entry.Path)
	if err != nil {
		return "", "", 0, 0, err
	}

	k := fileKey{accountID: accountID, botID: entry.BotID, path: canonical}
	cur, curExists := s.memFiles[k]
	curRev := int64(0)
	var beforeUndoPtr *string
	if curExists {
		curRev = cur.file.Rev
		b := s.scrub(cur.file.Content)
		beforeUndoPtr = &b
	}

	undoActor := "undo:" + journalID
	if entry.Before == nil {
		if s.dataDir != "" {
			if err := s.checkDiskConfinement(entry.BotID, canonical, isShared); err != nil {
				return "", "", 0, 0, err
			}
		}
		if s.knowledge != nil {
			layer, scopeID := knowledgeCoords(accountID, entry.BotID, isShared)
			if err := s.knowledge.ArchiveEntry(ctx, layer, scopeID, canonical, curRev, beforeUndoPtr, undoActor, "", "undo:"+journalID); err != nil && !errors.Is(err, ports.ErrNotFound) {
				return "", "", 0, 0, err
			}
		}
		if s.dataDir != "" {
			if err := s.removeDiskConfined(entry.BotID, canonical, isShared); err != nil {
				return "", "", 0, 0, err
			}
		}
		delete(s.memFiles, k)
		undoRec := JournalEntry{
			ID:        bots.NewULID(s.clock),
			AccountID: accountID,
			BotID:     entry.BotID,
			Path:      canonical,
			Before:    beforeUndoPtr,
			After:     nil,
			Actor:     undoActor,
			CreatedAt: now,
		}
		s.memJournal[accountID] = append(s.memJournal[accountID], undoRec)
		s.memJournalBy[undoRec.ID] = undoRec
		return entry.BotID, canonical, 0, curRev, nil
	}

	restored := s.scrub(*entry.Before)
	newRev := curRev + 1
	if s.dataDir != "" {
		if err := s.checkDiskConfinement(entry.BotID, canonical, isShared); err != nil {
			return "", "", 0, 0, err
		}
	}
	if err := s.syncKnowledgeWrite(ctx, accountID, entry.BotID, canonical, isShared, restored, curRev, newRev, beforeUndoPtr, ActorPerson, undoActor, "", now); err != nil {
		return "", "", 0, 0, err
	}
	if s.dataDir != "" {
		if err := s.writeDiskConfined(entry.BotID, canonical, isShared, restored); err != nil {
			return "", "", 0, 0, err
		}
	}

	s.memFiles[k] = storedFile{
		file: File{
			AccountID: accountID,
			BotID:     entry.BotID,
			Path:      canonical,
			Content:   restored,
			Rev:       newRev,
			Shared:    isShared,
			UpdatedAt: now,
		},
	}
	afterCopy := restored
	undoRec := JournalEntry{
		ID:        bots.NewULID(s.clock),
		AccountID: accountID,
		BotID:     entry.BotID,
		Path:      canonical,
		Before:    beforeUndoPtr,
		After:     &afterCopy,
		Actor:     undoActor,
		CreatedAt: now,
	}
	s.memJournal[accountID] = append(s.memJournal[accountID], undoRec)
	s.memJournalBy[undoRec.ID] = undoRec
	return entry.BotID, canonical, newRev, curRev, nil
}

func (s *FileStore) readFileInternal(ctx context.Context, accountID, storageBotID, canonical string, isShared bool) (File, error) {
	if s.memoryFiles != nil {
		row, err := s.memoryFiles.Get(ctx, bots.MemoryFileKey(storageBotID, canonical))
		if err != nil {
			return File{}, err
		}
		return File{
			AccountID: row.AccountID,
			BotID:     row.BotID,
			Path:      row.Path,
			Content:   row.Content,
			Rev:       row.Rev,
			Shared:    isShared,
			UpdatedAt: row.UpdatedAt,
		}, nil
	}

	s.mu.RLock()
	cur, ok := s.memFiles[fileKey{accountID: accountID, botID: storageBotID, path: canonical}]
	s.mu.RUnlock()
	if ok {
		return cur.file, nil
	}

	if s.dataDir != "" {
		content, err := s.readDiskConfined(storageBotID, canonical, isShared)
		if err != nil {
			return File{}, err
		}
		return File{
			AccountID: accountID,
			BotID:     storageBotID,
			Path:      canonical,
			Content:   content,
			Rev:       1,
			Shared:    isShared,
			UpdatedAt: s.nowUTC(),
		}, nil
	}

	return File{}, ErrNotFound
}

func (s *FileStore) listFilesInternal(ctx context.Context, accountID, botID string) ([]File, error) {
	if s.memoryFiles != nil {
		var out []File
		cursor := ""
		for {
			page, err := s.memoryFiles.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
				Filter: map[string]string{"bot_id": botID},
			})
			if err != nil {
				return nil, err
			}
			for _, row := range page.Items {
				out = append(out, File{
					AccountID: row.AccountID,
					BotID:     row.BotID,
					Path:      row.Path,
					Content:   s.scrub(row.Content),
					Rev:       row.Rev,
					Shared:    strings.HasPrefix(row.Path, "shared/"),
					UpdatedAt: row.UpdatedAt,
				})
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
		return out, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []File
	for k, v := range s.memFiles {
		if k.accountID == accountID && k.botID == botID {
			f := v.file
			f.Content = s.scrub(f.Content)
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (s *FileStore) listFilesForSearch(ctx context.Context, accountID, botID string) ([]File, error) {
	botFiles, err := s.listFilesInternal(ctx, accountID, botID)
	if err != nil {
		return nil, err
	}
	sharedFiles, err := s.listFilesInternal(ctx, accountID, accountID)
	if err != nil {
		return nil, err
	}
	all := make([]File, 0, len(botFiles)+len(sharedFiles))
	all = append(all, botFiles...)
	all = append(all, sharedFiles...)
	sort.Slice(all, func(i, j int) bool { return all[i].Path < all[j].Path })
	return all, nil
}

// --- os.OpenRoot disk confinement ---

func diskRelativePath(storageBotID, canonical string, isShared bool) string {
	if isShared {
		return canonical // already "shared/..."
	}
	return "bots/" + storageBotID + "/" + canonical
}

func (s *FileStore) checkDiskConfinement(storageBotID, canonical string, isShared bool) error {
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("memory: open data root: %w", err)
	}
	defer root.Close()
	rel := diskRelativePath(storageBotID, canonical, isShared)
	return verifyNoSymlinkSegments(root, rel, true)
}

func (s *FileStore) readDiskConfined(storageBotID, canonical string, isShared bool) (string, error) {
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("memory: open data root: %w", err)
	}
	defer root.Close()

	rel := diskRelativePath(storageBotID, canonical, isShared)
	if err := verifyNoSymlinkSegments(root, rel, false); err != nil {
		return "", err
	}
	info, err := root.Lstat(filepath.FromSlash(rel))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", mapRootErr(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", ErrPathEscape
	}
	if info.IsDir() {
		return "", ErrInvalidPath
	}
	data, err := root.ReadFile(filepath.FromSlash(rel))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", mapRootErr(err)
	}
	return string(data), nil
}

func (s *FileStore) writeDiskConfined(storageBotID, canonical string, isShared bool, content string) error {
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return fmt.Errorf("memory: open data root: %w", err)
	}
	defer root.Close()

	rel := diskRelativePath(storageBotID, canonical, isShared)
	if err := verifyNoSymlinkSegments(root, rel, true); err != nil {
		return err
	}

	relOS := filepath.FromSlash(rel)
	parentOS := filepath.Dir(relOS)
	if parentOS != "." && parentOS != "" {
		if err := root.MkdirAll(parentOS, 0o750); err != nil {
			return mapRootErr(err)
		}
	}
	// Re-verify no symlink was introduced on target or parent before writing.
	if err := verifyNoSymlinkSegments(root, rel, true); err != nil {
		return err
	}

	tmpName := filepath.Join(parentOS, fmt.Sprintf(".tmp-mem-%d-%d", os.Getpid(), tmpFileSeq.Add(1)))
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return mapRootErr(err)
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return fmt.Errorf("memory: write temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return fmt.Errorf("memory: close temp file: %w", err)
	}
	if err := root.Rename(tmpName, relOS); err != nil {
		_ = root.Remove(tmpName)
		return mapRootErr(err)
	}
	return nil
}

func (s *FileStore) removeDiskConfined(storageBotID, canonical string, isShared bool) error {
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("memory: open data root: %w", err)
	}
	defer root.Close()

	rel := diskRelativePath(storageBotID, canonical, isShared)
	if err := verifyNoSymlinkSegments(root, rel, true); err != nil {
		return err
	}
	if err := root.Remove(filepath.FromSlash(rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return mapRootErr(err)
	}
	return nil
}

// verifyNoSymlinkSegments checks every existing path prefix of rel inside root via
// root.Lstat and rejects any symlink component (including relative intra-root symlinks).
func verifyNoSymlinkSegments(root *os.Root, relSlash string, allowMissing bool) error {
	parts := strings.Split(relSlash, "/")
	cur := ""
	for i, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		info, err := root.Lstat(filepath.FromSlash(cur))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if allowMissing {
					return nil
				}
				return ErrNotFound
			}
			return mapRootErr(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrPathEscape
		}
		if i < len(parts)-1 && !info.IsDir() {
			return ErrInvalidPath
		}
	}
	return nil
}

func mapRootErr(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "escapes from parent") || strings.Contains(msg, "path escapes") {
		return fmt.Errorf("%w: %v", ErrPathEscape, err)
	}
	return err
}

// --- Policy, KnowledgeBridge, Events, Secret Scrubbing, and Helpers ---

func (s *FileStore) enforceTaintedPolicy(ctx context.Context, accountID, storageBotID, canonical string, by Actor) error {
	if s.policy == nil {
		return ErrTaintedRequiresPolicy
	}
	rawArgs, _ := json.Marshal(map[string]any{
		"path": canonical,
	})
	mode := by.PolicyMode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}
	origin := strings.TrimSpace(by.Origin)
	if origin == "" {
		origin = "user"
	}
	req := ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          storageBotID,
		ConversationID: by.ConversationID,
		RunID:          by.RunID,
		Origin:         origin,
		Mode:           mode,
		Tainted:        true,
		Target:         canonical,
		Kind:           ports.ActionKindChange,
		Call: ports.ToolCall{
			ID:        "mem_" + bots.NewULID(s.clock),
			Name:      ToolMemoryWrite,
			Arguments: rawArgs,
		},
	}

	dec, err := s.policy.Decide(ctx, req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	// Tainted writes must never silently auto-allow without human confirmation.
	if dec.Outcome == ports.PolicyOutcomeAllow {
		dec = ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindChange,
			Step:    "taint",
			Reason:  "untrusted_context_escalation",
		}
	}

	switch dec.Outcome {
	case ports.PolicyOutcomeAllow:
		return nil
	case ports.PolicyOutcomeDeny:
		return fmt.Errorf("%w: %s", ErrPolicyDenied, dec.Reason)
	case ports.PolicyOutcomeAsk:
		if s.approvals == nil {
			return ErrTaintedRequiresPolicy
		}
		answer, awaitErr := s.approvals.Await(ctx, ports.ApprovalRequest{
			ID:             "appr_mem_" + bots.NewULID(s.clock),
			AccountID:      accountID,
			BotID:          storageBotID,
			ConversationID: by.ConversationID,
			RunID:          by.RunID,
			Call:           req.Call,
			Decision:       dec,
			Summary:        fmt.Sprintf("Approve tainted memory_write to %s", canonical),
		})
		if awaitErr != nil {
			return fmt.Errorf("%w: %v", ErrPolicyDenied, awaitErr)
		}
		if !answer.Allowed || (answer.Kind != "" && !answer.Kind.Allowed()) {
			return fmt.Errorf("%w: approval denied", ErrPolicyDenied)
		}
		return nil
	default:
		return ErrPolicyDenied
	}
}

func knowledgeCoords(accountID, storageBotID string, isShared bool) (KnowledgeLayer, string) {
	if isShared || storageBotID == accountID || storageBotID == SharedBotID {
		return KnowledgeLayerGlobal, accountID
	}
	return KnowledgeLayerAgent, storageBotID
}

func (s *FileStore) syncKnowledgeWrite(
	ctx context.Context,
	accountID, storageBotID, canonical string,
	isShared bool,
	content string,
	baseRev, nextRev int64,
	before *string,
	actorKind ActorKind,
	actorLabel, runID string,
	now time.Time,
) error {
	if s.knowledge == nil {
		return nil
	}
	layer, scopeID := knowledgeCoords(accountID, storageBotID, isShared)
	status := KnowledgeStatusActive
	if layer == KnowledgeLayerGlobal && actorKind == ActorBot {
		// D-043 / F13: global_knowledge writes from agents default to proposed awaiting admin approval.
		status = KnowledgeStatusProposed
	}
	sourceBot := storageBotID
	if isShared || sourceBot == accountID || sourceBot == SharedBotID {
		sourceBot = ""
	}
	entry := KnowledgeEntry{
		AccountID:   accountID,
		Layer:       layer,
		ScopeID:     scopeID,
		Key:         canonical,
		Title:       canonical,
		Content:     content,
		Status:      status,
		Rev:         nextRev,
		SourceRunID: runID,
		SourceBotID: sourceBot,
		UpdatedBy:   actorLabel,
		UpdatedAt:   now,
	}
	_, err := s.knowledge.PutEntryIfRev(ctx, entry, baseRev, before, "memory:"+canonical)
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			cur, getErr := s.knowledge.GetEntry(ctx, layer, scopeID, canonical)
			if getErr == nil {
				return &ConflictError{
					BotID:          storageBotID,
					Path:           canonical,
					BaseRev:        baseRev,
					CurrentRev:     cur.Rev,
					CurrentContent: s.scrub(cur.Content),
				}
			}
			return &ConflictError{
				BotID:   storageBotID,
				Path:    canonical,
				BaseRev: baseRev,
			}
		}
		return err
	}
	return nil
}

func (s *FileStore) emitChangedEvent(
	ctx context.Context,
	accountID, botID, runID, canonical string,
	rev, prevRev int64,
	actorLabel, op string,
	now time.Time,
) {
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

	if s.events != nil {
		_, _ = s.events.Append(ctx, eventlog.AppendRequest{
			BotID: botID,
			RunID: runID,
			At:    now,
			Event: ev,
		})
	}
	if s.bus != nil {
		if payload, err := json.Marshal(ev); err == nil {
			topic := "memory.changed." + accountID
			if botID != "" {
				topic = "memory.changed." + botID
			}
			_ = s.bus.Publish(ctx, topic, payload)
		}
	}
}

func (s *FileStore) resolveAccount(ctx context.Context) (context.Context, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if id, ok := ports.AccountFromContext(ctx); ok {
		return ctx, id, nil
	}
	if s.defaultAccountID != "" {
		return ports.WithAccount(ctx, s.defaultAccountID), s.defaultAccountID, nil
	}
	return ctx, "", ports.ErrMissingAccount
}

func (s *FileStore) nowUTC() time.Time {
	if s.clock != nil {
		return s.clock.Now().UTC().Truncate(time.Microsecond)
	}
	return time.Now().UTC().Truncate(time.Microsecond)
}

func (s *FileStore) scrub(text string) string {
	if text == "" {
		return ""
	}
	return s.scrubFn(text)
}

func (s *FileStore) logEvent(ctx context.Context, accountID, botID, runID, outcome, relPath string, rev int64) {
	if s.logger == nil {
		return
	}
	attrs := []any{
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	}
	if relPath != "" {
		attrs = append(attrs, slog.String("path", relPath))
	}
	if rev > 0 {
		attrs = append(attrs, slog.Int64("rev", rev))
	}
	s.logger.InfoContext(ctx, EventMemStore, attrs...)
}

func resolveStorageBotID(accountID, botID string, isShared bool) (string, error) {
	if isShared {
		if strings.TrimSpace(botID) != "" && botID != SharedBotID {
			if _, err := validateBotID(botID); err != nil {
				return "", err
			}
		}
		return accountID, nil
	}
	return validateBotID(botID)
}

func isAudiencePath(canonical string) bool {
	return strings.HasPrefix(canonical, "memory/audience/")
}

// trimIndexToLimit trims s to at most limitBytes while keeping valid UTF-8 and
// preferring a clean line boundary so MEMORY.md stays bounded at 4 KB by default.
func trimIndexToLimit(s string, limitBytes int) string {
	if s == "" || limitBytes <= 0 || len(s) <= limitBytes {
		return s
	}
	const notice = "\n... [memory truncated to cap]"
	budget := limitBytes - len(notice)
	if budget <= 0 {
		return sliceUTF8Bytes(s, limitBytes)
	}
	head := sliceUTF8Bytes(s, budget)
	if idx := strings.LastIndexByte(head, '\n'); idx > budget/2 {
		head = head[:idx]
	}
	return strings.TrimRightFunc(head, unicode.IsSpace) + notice
}

func sliceUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func buildSecretScrubber(secrets []contextasm.NamedSecret, custom func(string) string) func(string) string {
	type replacement struct {
		needle   string
		sentinel string
		label    string
	}
	var reps []replacement
	for idx, sec := range secrets {
		if sec.Value == "" {
			continue
		}
		name := strings.TrimSpace(sec.Name)
		if name == "" {
			name = "redacted"
		}
		label := "[secret:" + name + "]"
		sentinel := fmt.Sprintf("\x00HUGOSEC%d\x00", idx)
		reps = append(reps, replacement{needle: sec.Value, sentinel: sentinel, label: label})
		if len(sec.Value) >= 6 {
			if enc := url.QueryEscape(sec.Value); enc != sec.Value {
				reps = append(reps, replacement{needle: enc, sentinel: sentinel, label: label})
			}
			if b64 := base64.StdEncoding.EncodeToString([]byte(sec.Value)); b64 != sec.Value {
				reps = append(reps, replacement{needle: b64, sentinel: sentinel, label: label})
			}
		}
	}
	slices.SortFunc(reps, func(a, b replacement) int {
		if len(a.needle) != len(b.needle) {
			return len(b.needle) - len(a.needle)
		}
		return strings.Compare(a.needle, b.needle)
	})
	var (
		hideReplacer    *strings.Replacer
		restoreReplacer *strings.Replacer
	)
	if len(reps) > 0 {
		hidePairs := make([]string, 0, len(reps)*2)
		restorePairs := make([]string, 0, len(reps)*2)
		seenSentinels := make(map[string]struct{}, len(reps))
		for _, r := range reps {
			hidePairs = append(hidePairs, r.needle, r.sentinel)
			if _, ok := seenSentinels[r.sentinel]; !ok {
				seenSentinels[r.sentinel] = struct{}{}
				restorePairs = append(restorePairs, r.sentinel, r.label)
			}
		}
		hideReplacer = strings.NewReplacer(hidePairs...)
		restoreReplacer = strings.NewReplacer(restorePairs...)
	}

	return func(in string) string {
		if in == "" {
			return ""
		}
		out := in
		// Preserve existing [secret:<name>] placeholders across idempotent scrub passes.
		var preserved []string
		out = reSecretPlaceholder.ReplaceAllStringFunc(out, func(m string) string {
			tok := fmt.Sprintf("\x00HUGOPRES%d\x00", len(preserved))
			preserved = append(preserved, m)
			return tok
		})
		if hideReplacer != nil {
			out = hideReplacer.Replace(out)
		}
		if custom != nil {
			out = custom(out)
		}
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
		if restoreReplacer != nil {
			out = restoreReplacer.Replace(out)
		}
		for i, orig := range preserved {
			out = strings.ReplaceAll(out, fmt.Sprintf("\x00HUGOPRES%d\x00", i), orig)
		}
		return out
	}
}

func fromBotsJournal(row bots.MemoryJournal) JournalEntry {
	return JournalEntry{
		ID:        row.ID,
		AccountID: row.AccountID,
		BotID:     row.BotID,
		Path:      row.Path,
		Before:    cloneStrPtr(row.Before),
		After:     cloneStrPtr(row.After),
		RunID:     cloneStrPtr(row.RunID),
		Actor:     row.Actor,
		CreatedAt: row.CreatedAt,
	}
}

func cloneJournalEntry(e JournalEntry) JournalEntry {
	e.Before = cloneStrPtr(e.Before)
	e.After = cloneStrPtr(e.After)
	e.RunID = cloneStrPtr(e.RunID)
	return e
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func ptrStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// --- In-memory KnowledgeBridge reference implementation for testing and embedded use ---

type knowledgeKey struct {
	accountID string
	layer     KnowledgeLayer
	scopeID   string
	key       string
}

// MemoryKnowledgeBridge is a concurrency-safe, tenant-scoped in-memory implementation
// of KnowledgeBridge enforcing strict optimistic baseRev concurrency with zero conflict bypass.
type MemoryKnowledgeBridge struct {
	mu        sync.RWMutex
	entries   map[knowledgeKey]KnowledgeEntry
	revisions map[knowledgeKey][]KnowledgeRevision
	clock     ports.Clock
}

var _ KnowledgeBridge = (*MemoryKnowledgeBridge)(nil)

// NewMemoryKnowledgeBridge constructs an empty MemoryKnowledgeBridge.
func NewMemoryKnowledgeBridge(clk ports.Clock) *MemoryKnowledgeBridge {
	return &MemoryKnowledgeBridge{
		entries:   make(map[knowledgeKey]KnowledgeEntry),
		revisions: make(map[knowledgeKey][]KnowledgeRevision),
		clock:     clk,
	}
}

// GetEntry retrieves a tenant-scoped knowledge entry by (layer, scopeID, key).
func (b *MemoryKnowledgeBridge) GetEntry(ctx context.Context, layer KnowledgeLayer, scopeID, key string) (KnowledgeEntry, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return KnowledgeEntry{}, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	e, ok := b.entries[knowledgeKey{accountID: accountID, layer: layer, scopeID: scopeID, key: key}]
	if !ok {
		return KnowledgeEntry{}, ports.ErrNotFound
	}
	return e, nil
}

// PutEntryIfRev applies a compare-and-swap update against baseRev and appends a revision row.
func (b *MemoryKnowledgeBridge) PutEntryIfRev(
	ctx context.Context,
	entry KnowledgeEntry,
	baseRev int64,
	before *string,
	summary string,
) (KnowledgeEntry, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return KnowledgeEntry{}, err
	}
	if baseRev < 0 {
		return KnowledgeEntry{}, fmt.Errorf("%w: negative baseRev", ports.ErrInvalidInput)
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	k := knowledgeKey{accountID: accountID, layer: entry.Layer, scopeID: entry.ScopeID, key: entry.Key}
	cur, exists := b.entries[k]
	curRev := int64(0)
	if exists {
		curRev = cur.Rev
	}
	if curRev != baseRev {
		return KnowledgeEntry{}, ports.ErrConflict
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if b.clock != nil {
		now = b.clock.Now().UTC().Truncate(time.Microsecond)
	}
	nextRev := curRev + 1
	entry.AccountID = accountID
	entry.Rev = nextRev
	if entry.UpdatedAt.IsZero() {
		entry.UpdatedAt = now
	}
	b.entries[k] = entry

	b.revisions[k] = append(b.revisions[k], KnowledgeRevision{
		ID:        bots.NewULID(b.clock),
		AccountID: accountID,
		Layer:     entry.Layer,
		ScopeID:   entry.ScopeID,
		Key:       entry.Key,
		Rev:       nextRev,
		Before:    cloneStrPtr(before),
		After:     entry.Content,
		Summary:   summary,
		RunID:     entry.SourceRunID,
		Actor:     entry.UpdatedBy,
		CreatedAt: now,
	})
	return entry, nil
}

// ListRevisions returns ordered revision history for (layer, scopeID, key) under the context account.
func (b *MemoryKnowledgeBridge) ListRevisions(ctx context.Context, layer KnowledgeLayer, scopeID, key string) ([]KnowledgeRevision, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	revs := b.revisions[knowledgeKey{accountID: accountID, layer: layer, scopeID: scopeID, key: key}]
	out := make([]KnowledgeRevision, len(revs))
	for i, r := range revs {
		r.Before = cloneStrPtr(r.Before)
		out[i] = r
	}
	return out, nil
}

// ArchiveEntry marks an entry archived on undo-of-creation while preserving revision history.
func (b *MemoryKnowledgeBridge) ArchiveEntry(
	ctx context.Context,
	layer KnowledgeLayer,
	scopeID, key string,
	baseRev int64,
	before *string,
	actor, runID, summary string,
) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	k := knowledgeKey{accountID: accountID, layer: layer, scopeID: scopeID, key: key}
	cur, exists := b.entries[k]
	if !exists {
		return ports.ErrNotFound
	}
	if cur.Rev != baseRev {
		return ports.ErrConflict
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if b.clock != nil {
		now = b.clock.Now().UTC().Truncate(time.Microsecond)
	}
	cur.Status = KnowledgeStatusArchived
	cur.Content = ""
	cur.Rev = 0
	cur.UpdatedBy = actor
	cur.UpdatedAt = now
	delete(b.entries, k)

	b.revisions[k] = append(b.revisions[k], KnowledgeRevision{
		ID:        bots.NewULID(b.clock),
		AccountID: accountID,
		Layer:     layer,
		ScopeID:   scopeID,
		Key:       key,
		Rev:       0,
		Before:    cloneStrPtr(before),
		After:     "",
		Summary:   summary,
		RunID:     runID,
		Actor:     actor,
		CreatedAt: now,
	})
	return nil
}
