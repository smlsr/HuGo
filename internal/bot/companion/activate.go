package companion

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/hydrate"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	"github.com/hugo-ai/hugo/internal/httpx"
	mcpregistry "github.com/hugo-ai/hugo/internal/mcp/registry"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	routinescloud "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	routinesrun "github.com/hugo-ai/hugo/internal/routines/run"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	// CommandTypeBotActivate is the cloud-to-companion command type emitted by
	// HA-LEASE when a companion takes over a bot's writer lease.
	CommandTypeBotActivate = lease.CommandTypeBotActivate

	// CommandTypeRoutineFire is the cloud-to-bot command type emitted by the
	// cloud scheduler to trigger a routine run on the active lease holder.
	CommandTypeRoutineFire = routinescloud.CommandTypeRoutineFire

	// DefaultActivationTimeout bounds bot.activate cloud pull and local
	// hydration well within HA-COMPANION AC-1's 30-second budget.
	DefaultActivationTimeout = 25 * time.Second

	// DefaultHistoryLimit caps recent messages pulled per conversation on
	// bot.activate when not otherwise specified.
	DefaultHistoryLimit = 50

	// DefaultCloudPullHTTPTimeout bounds individual HTTP GET calls made by
	// HTTPCloudStatePuller.
	DefaultCloudPullHTTPTimeout = 10 * time.Second

	// DefaultCancelWaitTimeout bounds how long CancelTrackedRun waits for a
	// cancelled run goroutine to unwind before forcing once-only cancellation.
	DefaultCancelWaitTimeout = 2 * time.Second

	defaultPersistTimeout = 5 * time.Second
	maxFinalizedRunCache  = 4096
	maxCloudPullRespBytes = 4 << 20
)

var (
	// ErrBotNotActivated indicates a message or routine run was requested for a
	// bot that has not been activated on this companion device.
	ErrBotNotActivated = errors.New("companion: bot not activated")

	// ErrStaleActivationFence indicates a bot.activate or routine.fire command
	// carried a fencing epoch lower than the companion's active fence for that bot.
	ErrStaleActivationFence = fmt.Errorf("%w: stale companion fence", ports.ErrConflict)
)

// PullRequest carries the parameters passed to CloudStatePuller during bot.activate.
type PullRequest struct {
	AccountID    string
	BotID        string
	DeviceID     string
	Fence        int64
	HistoryLimit int
}

// MemoryFileSnapshot represents one bot or shared Markdown memory file pulled
// from hugo-cloud during bot.activate.
type MemoryFileSnapshot struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Rev     int64  `json:"rev,omitempty"`
	Shared  bool   `json:"shared,omitempty"`
}

// SkillBundleSnapshot carries a multi-file skill folder pulled from hugo-cloud
// and validated through internal/skills/loader.LoadFiles on the companion.
type SkillBundleSnapshot struct {
	Name  string             `json:"name"`
	Files []loader.InputFile `json:"files"`
}

// RoutineSnapshot carries one enabled routine and its trigger definitions
// pulled from hugo-cloud so the companion can accept routine.fire commands.
type RoutineSnapshot struct {
	Routine        fire.Routine   `json:"routine"`
	Triggers       []fire.Trigger `json:"triggers,omitempty"`
	CreatingChatID string         `json:"creating_chat_id,omitempty"`
}

// BotSnapshot is the complete, tenant-scoped state bundle pulled from
// hugo-cloud when a companion receives bot.activate: bot config, standing
// instructions, skills, memory files, recent conversation history, granted MCP
// servers/host-only tools, and routines.
type BotSnapshot struct {
	Bot            app.BotRecord
	Instructions   string
	MemoryFiles    []MemoryFileSnapshot
	Skills         []SkillBundleSnapshot
	Conversations  []app.ConversationRecord
	Messages       []app.MessageRecord
	MCPServers     []mcpregistry.ServerConfig
	MCPServerTools map[string][]ports.MCPTool
	HostOnlyTools  []HostOnlyToolSpec
	Routines       []RoutineSnapshot
}

// CloudStatePuller loads a bot's cloud-synced state during bot.activate.
type CloudStatePuller interface {
	PullBotState(ctx context.Context, req PullRequest) (BotSnapshot, error)
}

// CloudStatePullerFunc adapts a function to CloudStatePuller.
type CloudStatePullerFunc func(ctx context.Context, req PullRequest) (BotSnapshot, error)

// PullBotState invokes f(ctx, req).
func (f CloudStatePullerFunc) PullBotState(ctx context.Context, req PullRequest) (BotSnapshot, error) {
	if f == nil {
		return BotSnapshot{}, fmt.Errorf("%w: cloud state puller function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, req)
}

// ActivationReceipt is serialized into ports.CommandResult.Data when
// bot.activate completes successfully.
type ActivationReceipt struct {
	BotID            string   `json:"bot_id"`
	DeviceID         string   `json:"device_id"`
	Fence            int64    `json:"fence"`
	ActivatedAt      string   `json:"activated_at"`
	MemoryFiles      int      `json:"memory_files"`
	Skills           []string `json:"skills,omitempty"`
	Conversations    int      `json:"conversations"`
	Messages         int      `json:"messages"`
	WrappedHostTools []string `json:"wrapped_host_tools,omitempty"`
	Routines         int      `json:"routines"`
}

// ActivatedBotInfo is a safe, immutable summary of an activated bot on the
// companion device.
type ActivatedBotInfo struct {
	AccountID        string
	BotID            string
	DeviceID         string
	ComputerID       string
	Fence            int64
	ActivatedAt      time.Time
	Bot              app.BotRecord
	SkillNames       []string
	WrappedHostTools []string
	RoutineIDs       []string
}

// MessageRequest submits a user message to an activated bot on the companion.
type MessageRequest struct {
	AccountID      string
	BotID          string
	ConversationID string
	Text           string
	Blocks         []ports.ContentBlock
	Origin         string
	RunID          string
	MaxSteps       int
}

// MessageResult returns the completed run outcome and assistant reply text for
// a message handled on the companion.
type MessageResult struct {
	RunID          string
	ConversationID string
	Fence          int64
	Text           string
	FinalMessage   *ports.Message
	RunResult      *loop.RunResult
}

// ActivatorConfig configures a companion Activator.
type ActivatorConfig struct {
	// DeviceID is this companion's enrolled cloud device ULID. When non-empty,
	// bot.activate commands naming a different device_id are permanently rejected.
	DeviceID string

	// DeviceName optionally supplies the human-readable companion device name
	// injected into prompt identity blocks (CR-039).
	DeviceName string

	// AccountID optionally supplies the companion's default tenant account.
	AccountID string

	// DataDir is the daemon data directory used for local memory file storage
	// when MemoryStore is not supplied directly.
	DataDir string

	// Puller loads bot config, instructions, skills, memory, history, MCP
	// servers, and routines from hugo-cloud on bot.activate. Required for
	// ApplyActivate.
	Puller CloudStatePuller

	// Store optionally supplies hugod's SQLiteStore (populating Tx and Repos
	// when not provided individually).
	Store *app.SQLiteStore

	// Tx wraps local bot/conversation/message persistence atomically.
	Tx ports.Tx

	// Repos holds hugod's local tenant-scoped repositories.
	Repos app.Repos

	// Events is hugod's local SQLite event log. When provided, ApplyActivate
	// advances the bot's monotonic fence and runs emit events directly to it.
	Events *eventlog.Log

	// EventSink optionally overrides Events as the loop.EventSink when running
	// without an *eventlog.Log.
	EventSink loop.EventSink

	// MemoryStore persists hydrated SOUL.md, MEMORY.md, memory/*.md, and
	// shared/MEMORY.md files. When nil, NewActivator creates one rooted under
	// DataDir (or in-memory when DataDir is empty).
	MemoryStore *memstore.FileStore

	// Registry resolves model drivers for bot runs. When both Registry and
	// DriverResolver are nil, a deterministic fake engine registry is used.
	Registry *engregistry.Registry

	// DriverResolver optionally overrides Registry driver lookup.
	DriverResolver loop.DriverResolver

	// Policy gates every tool call in bot and routine runs. When nil, defaults
	// to allow-read / ask-otherwise (with optional Approvals).
	Policy ports.Policy

	// Approvals handles PolicyOutcomeAsk tool confirmations.
	Approvals ports.Approvals

	// Audit records pre-dispatch audit rows before every tool execution.
	// Defaults to Repos.AuditEvents or loop.NewMemoryAuditRecorder().
	Audit loop.AuditRecorder

	// RoutineRuns optionally persists RoutineRun status transitions.
	RoutineRuns routinesrun.RunRecorder

	// BaseTools optionally populates companion-safe tools (for example
	// runs_on=computer or runs_on=gateway MCP tools) onto each activated bot's
	// ToolRegistry BEFORE WrapRegistryForCompanion intercepts host-only tools.
	BaseTools func(ctx context.Context, botID string, reg *loop.ToolRegistry) error

	// Hydrator optionally hydrates CR-018 run snapshots (memory, pinned KV,
	// calendar clock/window, attachments) before enqueuing companion runs.
	Hydrator *hydrate.Hydrator

	// DefaultModelRef supplies the fallback engine/model pair when a bot's
	// ModelsJSON does not specify a main model.
	DefaultModelRef engregistry.ModelRef

	// MaxSteps caps steps per run (defaults to loop.DefaultMaxSteps).
	MaxSteps int

	// ActivationTimeout bounds bot.activate pull + hydration (defaults to 25s).
	ActivationTimeout time.Duration

	// CancelWaitTimeout bounds how long CancelTrackedRun waits for an in-flight
	// run to unwind after queue.Cancel before forcing once-only cancellation
	// (defaults to DefaultCancelWaitTimeout = 2s).
	CancelWaitTimeout time.Duration

	// HistoryLimit caps recent messages requested per conversation (default 50).
	HistoryLimit int

	// Clock supplies wall timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Telemetry supplies OTel tracer and logger.
	Telemetry *telemetry.Providers

	// Logger optionally overrides Telemetry.Logger for ha.ha_companion logs.
	Logger *slog.Logger
}

type botKey struct {
	accountID string
	botID     string
}

type activeBotEntry struct {
	accountID        string
	botID            string
	deviceID         string
	computerID       string
	fence            int64
	activatedAt      time.Time
	bot              app.BotRecord
	skills           *loader.Index
	tools            *loop.ToolRegistry
	wrappedHostTools []string
	routines         map[string]RoutineSnapshot
	runner           *loop.Runner
	queue            *loop.Queue
	routineExec      *routinesrun.Executor
}

// Activator handles bot.activate and routine.fire commands on a companion
// device, hydrates bot config/instructions/skills/memory/history locally,
// wraps host-only tools with deterministic host_offline handlers, and runs
// messages and routines under the active lease fence.
type Activator struct {
	deviceID          string
	deviceName        string
	accountID         string
	puller            CloudStatePuller
	tx                ports.Tx
	repos             app.Repos
	events            *eventlog.Log
	eventSink         loop.EventSink
	runnerEventSink   loop.EventSink
	memStore          *memstore.FileStore
	memToolset        *memstore.Toolset
	registry          *engregistry.Registry
	driverResolver    loop.DriverResolver
	policy            ports.Policy
	approvals         ports.Approvals
	audit             loop.AuditRecorder
	routineRuns       routinesrun.RunRecorder
	baseTools         func(ctx context.Context, botID string, reg *loop.ToolRegistry) error
	hydrator          *hydrate.Hydrator
	defaultModelRef   engregistry.ModelRef
	maxSteps          int
	activationTimeout time.Duration
	cancelWaitTimeout time.Duration
	historyLimit      int
	clock             ports.Clock
	telemetry         *telemetry.Providers
	logger            *slog.Logger
	tracer            trace.Tracer

	mu             sync.RWMutex
	bots           map[botKey]*activeBotEntry
	botLocksMu     sync.Mutex
	botLocks       map[botKey]*sync.Mutex
	handlesMu      sync.Mutex
	handles        map[string]trackedCompanionRun
	runLocksMu     sync.Mutex
	runLocks       map[string]*runLockEntry
	finalizedMu    sync.Mutex
	finalized      map[string]*finalizedRunEntry
	finalizedOrder []string
	bgWG           sync.WaitGroup
	closed         bool
}

type runLockEntry struct {
	mu   sync.Mutex
	refs int
}

type finalizedRunEntry struct {
	status loop.RunStatus
	ready  chan struct{}
}

type trackedCompanionRun struct {
	accountID string
	botID     string
	entry     *activeBotEntry
	handle    *loop.RunHandle
	done      chan struct{}
}

// NewActivator constructs a validated companion Activator from cfg.
func NewActivator(cfg ActivatorConfig) (*Activator, error) {
	repos := cfg.Repos
	tx := cfg.Tx
	if cfg.Store != nil {
		if repos.Bots == nil {
			repos = cfg.Store.Repos()
		}
		if tx == nil {
			tx = cfg.Store
		}
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := normalizeLogger(cfg.Logger, cfg.Telemetry)
	tracer := normalizeTracer(nil, cfg.Telemetry)

	memStore := cfg.MemoryStore
	if memStore == nil {
		var err error
		memStore, err = memstore.New(memstore.Config{
			DataDir:   strings.TrimSpace(cfg.DataDir),
			Clock:     clk,
			Telemetry: cfg.Telemetry,
		})
		if err != nil {
			return nil, fmt.Errorf("companion: init memory store: %w", err)
		}
	}
	memToolset, err := memstore.NewToolset(memstore.ToolsetConfig{
		Store:     memStore,
		Policy:    cfg.Policy,
		Approvals: cfg.Approvals,
		Telemetry: cfg.Telemetry,
	})
	if err != nil {
		return nil, fmt.Errorf("companion: init memory toolset: %w", err)
	}

	reg := cfg.Registry
	resolveFn := cfg.DriverResolver
	if reg == nil && resolveFn == nil {
		reg = engregistry.New(engregistry.WithClock(clk))
		if err := reg.RegisterDriver("fake", fake.New()); err != nil {
			return nil, fmt.Errorf("companion: register default fake driver: %w", err)
		}
	}

	defaultModel := cfg.DefaultModelRef
	if strings.TrimSpace(defaultModel.Engine) == "" || strings.TrimSpace(defaultModel.Model) == "" {
		defaultModel = engregistry.ModelRef{Engine: "fake", Model: "fake-fast"}
	}

	audit := cfg.Audit
	if audit == nil {
		if repos.AuditEvents != nil {
			audit = &companionAuditRecorder{repo: repos.AuditEvents, clock: clk}
		} else {
			audit = loop.NewMemoryAuditRecorder()
		}
	}

	pol := cfg.Policy
	if pol == nil {
		pol = companionDefaultPolicy{}
	}

	sink := cfg.EventSink
	if sink == nil && cfg.Events != nil {
		sink = cfg.Events
	}
	if sink == nil {
		sink = &memoryEventSink{clock: clk}
	}

	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = loop.DefaultMaxSteps
	}
	actTimeout := cfg.ActivationTimeout
	if actTimeout <= 0 {
		actTimeout = DefaultActivationTimeout
	}
	cancelWaitTimeout := cfg.CancelWaitTimeout
	if cancelWaitTimeout <= 0 {
		cancelWaitTimeout = DefaultCancelWaitTimeout
	}
	histLimit := cfg.HistoryLimit
	if histLimit <= 0 {
		histLimit = DefaultHistoryLimit
	}

	act := &Activator{
		deviceID:          strings.TrimSpace(cfg.DeviceID),
		deviceName:        strings.TrimSpace(cfg.DeviceName),
		accountID:         strings.TrimSpace(cfg.AccountID),
		puller:            cfg.Puller,
		tx:                tx,
		repos:             repos,
		events:            cfg.Events,
		eventSink:         sink,
		memStore:          memStore,
		memToolset:        memToolset,
		registry:          reg,
		driverResolver:    resolveFn,
		policy:            pol,
		approvals:         cfg.Approvals,
		audit:             audit,
		routineRuns:       cfg.RoutineRuns,
		baseTools:         cfg.BaseTools,
		hydrator:          cfg.Hydrator,
		defaultModelRef:   defaultModel,
		maxSteps:          maxSteps,
		activationTimeout: actTimeout,
		cancelWaitTimeout: cancelWaitTimeout,
		historyLimit:      histLimit,
		clock:             clk,
		telemetry:         cfg.Telemetry,
		logger:            logger,
		tracer:            tracer,
		bots:              make(map[botKey]*activeBotEntry),
		botLocks:          make(map[botKey]*sync.Mutex),
		handles:           make(map[string]trackedCompanionRun),
		runLocks:          make(map[string]*runLockEntry),
		finalized:         make(map[string]*finalizedRunEntry),
	}
	act.runnerEventSink = &companionPersistingEventSink{
		activator: act,
		inner:     sink,
	}
	return act, nil
}

// MemoryStore returns the companion's hydrated Markdown memory FileStore.
func (a *Activator) MemoryStore() *memstore.FileStore {
	if a == nil {
		return nil
	}
	return a.memStore
}

// RegisterAppliers registers the companion's bot.activate and routine.fire
// command appliers onto appliers.
func (a *Activator) RegisterAppliers(appliers ports.Appliers) error {
	if a == nil {
		return fmt.Errorf("%w: activator must not be nil", ports.ErrInvalidInput)
	}
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry must not be nil", ports.ErrInvalidInput)
	}
	if err := appliers.Register(CommandTypeBotActivate, a.ApplyActivate); err != nil {
		return err
	}
	if err := appliers.Register(CommandTypeRoutineFire, a.ApplyRoutineFire); err != nil {
		return err
	}
	return nil
}

// ApplyActivate implements ports.CommandApplier for `bot.activate`.
//
// Permanent rejections (malformed payload, missing account/bot_id, cross-tenant
// mismatch, device_id mismatch, invalid/stale fence) return
// CommandResult{Rejected: true, Reason: ...} with nil error so sync never
// retries them. Transient cloud pull or storage errors return a non-nil error
// for retry.
func (a *Activator) ApplyActivate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	if a == nil {
		return ports.CommandResult{}, fmt.Errorf("%w: activator is nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.CommandResult{}, err
	}

	ctx, span := a.tracer.Start(ctx, "companion.bot_activate")
	defer span.End()

	accountID, rejectReason := a.resolveCommandAccount(ctx, cmd.AccountID)
	if rejectReason != "" {
		a.logOutcome(ctx, accountID, "", "", rejectReason, "activate", 0)
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	var ev gen.BotActivateEvent
	if err := json.Unmarshal(cmd.Payload, &ev); err != nil {
		a.logOutcome(acctCtx, accountID, "", "", "invalid_payload", "activate", 0)
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	ev.BotID = strings.TrimSpace(ev.BotID)
	ev.DeviceID = strings.TrimSpace(ev.DeviceID)
	ev.ComputerID = strings.TrimSpace(ev.ComputerID)
	ev.Reason = strings.TrimSpace(ev.Reason)

	if ev.BotID == "" {
		a.logOutcome(acctCtx, accountID, "", "", "missing_bot_id", "activate", ev.Fence)
		return ports.CommandResult{Rejected: true, Reason: "missing_bot_id"}, nil
	}
	if ev.Fence <= 0 {
		a.logOutcome(acctCtx, accountID, ev.BotID, "", "invalid_fence", "activate", ev.Fence)
		return ports.CommandResult{Rejected: true, Reason: "invalid_fence"}, nil
	}
	if a.deviceID != "" && ev.DeviceID != "" && ev.DeviceID != a.deviceID {
		a.logOutcome(acctCtx, accountID, ev.BotID, "", "device_mismatch", "activate", ev.Fence)
		return ports.CommandResult{Rejected: true, Reason: "device_mismatch"}, nil
	}
	if a.puller == nil {
		return ports.CommandResult{}, fmt.Errorf("%w: cloud state puller is not configured", ports.ErrInvalidInput)
	}

	span.SetAttributes(
		attribute.Int64("fence", ev.Fence),
		attribute.String("reason", ev.Reason),
	)

	// Serialize activations per (account_id, bot_id) so concurrent commands never
	// interleave hydration or regress fences.
	key := botKey{accountID: accountID, botID: ev.BotID}
	botMu := a.lockForBot(key)
	botMu.Lock()
	defer botMu.Unlock()

	if a.isClosed() {
		return ports.CommandResult{}, errors.New("companion: activator is closed")
	}

	// Reject stale fences before doing any cloud pull or local mutation.
	if curFence, hasCur := a.currentFenceLocked(acctCtx, key); hasCur && ev.Fence < curFence {
		span.SetStatus(codes.Error, "stale_fence")
		a.logOutcome(acctCtx, accountID, ev.BotID, "", "stale_fence", "activate", ev.Fence)
		return ports.CommandResult{Rejected: true, Reason: "stale_fence"}, nil
	}

	pullCtx, cancel := withBoundedTimeout(acctCtx, a.activationTimeout)
	defer cancel()

	effectiveDeviceID := firstNonEmpty(ev.DeviceID, a.deviceID, strings.TrimSpace(cmd.DeviceID))
	snap, err := a.puller.PullBotState(pullCtx, PullRequest{
		AccountID:    accountID,
		BotID:        ev.BotID,
		DeviceID:     effectiveDeviceID,
		Fence:        ev.Fence,
		HistoryLimit: a.historyLimit,
	})
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			span.SetStatus(codes.Error, "bot_not_found")
			a.logOutcome(acctCtx, accountID, ev.BotID, "", "bot_not_found", "activate", ev.Fence)
			return ports.CommandResult{Rejected: true, Reason: "bot_not_found"}, nil
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "pull_failed")
		a.logOutcome(acctCtx, accountID, ev.BotID, "", "pull_failed", "activate", ev.Fence)
		return ports.CommandResult{}, fmt.Errorf("companion: pull bot state: %w", err)
	}

	// Verify tenant & bot identity on pulled snapshot (fail closed on mismatch).
	if snap.Bot.ID != "" && strings.TrimSpace(snap.Bot.ID) != ev.BotID {
		a.logOutcome(acctCtx, accountID, ev.BotID, "", "snapshot_bot_mismatch", "activate", ev.Fence)
		return ports.CommandResult{Rejected: true, Reason: "snapshot_bot_mismatch"}, nil
	}
	if snap.Bot.AccountID != "" && strings.TrimSpace(snap.Bot.AccountID) != accountID {
		a.logOutcome(acctCtx, accountID, ev.BotID, "", "snapshot_account_mismatch", "activate", ev.Fence)
		return ports.CommandResult{Rejected: true, Reason: "snapshot_account_mismatch"}, nil
	}

	now := a.clock.Now().UTC()
	botRec := snap.Bot
	botRec.ID = ev.BotID
	botRec.AccountID = accountID
	if strings.TrimSpace(botRec.Name) == "" {
		botRec.Name = ev.BotID
	}
	if strings.TrimSpace(snap.Instructions) != "" {
		botRec.Instructions = snap.Instructions
	}
	if ev.ComputerID != "" && strings.TrimSpace(botRec.ComputerID) == "" {
		botRec.ComputerID = ev.ComputerID
	}
	if botRec.CreatedAt.IsZero() {
		botRec.CreatedAt = now
	}
	if botRec.Version <= 0 {
		botRec.Version = 1
	}

	// Validate and load all pulled skills before mutating local state.
	skillIdx := loader.NewIndex(
		loader.WithIndexIdentity(accountID, ev.BotID),
		loader.WithIndexLogger(a.logger),
	)
	for _, bundle := range snap.Skills {
		sk, loadErr := loader.LoadFiles(bundle.Name, bundle.Files, loader.WithLogger(a.logger))
		if loadErr != nil {
			span.RecordError(loadErr)
			span.SetStatus(codes.Error, "invalid_skill")
			a.logOutcome(acctCtx, accountID, ev.BotID, "", "invalid_skill", "activate", ev.Fence)
			return ports.CommandResult{}, fmt.Errorf("companion: load skill %q: %w", bundle.Name, loadErr)
		}
		if putErr := skillIdx.Put(sk); putErr != nil {
			return ports.CommandResult{}, fmt.Errorf("companion: index skill %q: %w", sk.Name, putErr)
		}
	}

	// Persist bot config, conversations, and recent history atomically.
	convCount, msgCount, err := a.persistBotAndHistory(pullCtx, accountID, botRec, snap.Conversations, snap.Messages)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		a.logOutcome(acctCtx, accountID, ev.BotID, "", "persist_failed", "activate", ev.Fence)
		return ports.CommandResult{}, err
	}

	// Hydrate SOUL.md and pulled memory files into the local memory FileStore.
	memCount, err := a.hydrateMemory(pullCtx, botRec, snap.MemoryFiles)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "memory_hydrate_failed")
		a.logOutcome(acctCtx, accountID, ev.BotID, "", "memory_hydrate_failed", "activate", ev.Fence)
		return ports.CommandResult{}, err
	}

	// Build the bot's companion ToolRegistry with memory tools, skill_use,
	// companion-safe tools, and deterministic host_offline wrappers for every
	// host-only MCP server or host-only built-in tool.
	toolReg := loop.NewToolRegistry()
	if a.memToolset != nil {
		if _, err := a.memToolset.RegisterForBot(pullCtx, toolReg, ev.BotID); err != nil {
			return ports.CommandResult{}, fmt.Errorf("companion: register memory tools: %w", err)
		}
	}
	if skillIdx.Len() > 0 {
		if err := skillIdx.RegisterSkillUseTool(toolReg); err != nil {
			return ports.CommandResult{}, fmt.Errorf("companion: register skill_use tool: %w", err)
		}
	}
	if a.baseTools != nil {
		if err := a.baseTools(pullCtx, ev.BotID, toolReg); err != nil {
			return ports.CommandResult{}, fmt.Errorf("companion: register companion tools: %w", err)
		}
	}
	wrappedHostTools, err := WrapRegistryForCompanion(toolReg, HostOfflineOptions{
		Servers:                snap.MCPServers,
		ServerTools:            snap.MCPServerTools,
		Tools:                  snap.HostOnlyTools,
		IncludeDefaultBuiltins: true,
		Telemetry:              a.telemetry,
		Logger:                 a.logger,
	})
	if err != nil {
		return ports.CommandResult{}, fmt.Errorf("companion: wrap host-only tools: %w", err)
	}

	// Advance monotonic fence in hugod's local event log.
	if a.events != nil {
		if fenceErr := a.events.SetFence(pullCtx, ev.BotID, ev.Fence); fenceErr != nil {
			if errors.Is(fenceErr, eventlog.ErrStaleFence) {
				a.logOutcome(acctCtx, accountID, ev.BotID, "", "stale_fence", "activate", ev.Fence)
				return ports.CommandResult{Rejected: true, Reason: "stale_fence"}, nil
			}
			return ports.CommandResult{}, fmt.Errorf("companion: set eventlog fence: %w", fenceErr)
		}
	}

	// Construct the bot's loop.Runner, loop.Queue, and routines/run.Executor.
	// Wrap policy with NewHostOfflinePolicy so registered host_offline stubs
	// pass policy gating with ActionKindRead (preserving the pre-dispatch audit
	// row) and never stall on approval prompts or deny rules.
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:         a.runnerEventSink,
		Tools:          toolReg,
		Policy:         NewHostOfflinePolicy(a.policy, wrappedHostTools),
		Approvals:      a.approvals,
		Audit:          a.audit,
		Registry:       a.registry,
		DriverResolver: a.driverResolver,
		MaxSteps:       a.maxSteps,
		Clock:          a.clock,
		Telemetry:      a.telemetry,
		Logger:         a.logger,
		RuntimeTarget:  "companion",
	})
	if err != nil {
		return ports.CommandResult{}, fmt.Errorf("companion: init bot run loop: %w", err)
	}
	queue := loop.NewQueue(runner)

	routineExec, err := routinesrun.NewExecutor(routinesrun.Config{
		Loop:      runner,
		Runs:      a.routineRuns,
		Events:    a.eventSink,
		Clock:     a.clock,
		Telemetry: a.telemetry,
		Logger:    a.logger,
	})
	if err != nil {
		_ = queue.Close(context.Background())
		return ports.CommandResult{}, fmt.Errorf("companion: init routine executor: %w", err)
	}

	routineMap := make(map[string]RoutineSnapshot, len(snap.Routines))
	for _, rs := range snap.Routines {
		rid := strings.TrimSpace(rs.Routine.ID)
		if rid == "" {
			continue
		}
		cp := RoutineSnapshot{
			Routine:        rs.Routine.Clone(),
			Triggers:       make([]fire.Trigger, len(rs.Triggers)),
			CreatingChatID: strings.TrimSpace(rs.CreatingChatID),
		}
		cp.Routine.AccountID = accountID
		cp.Routine.BotID = ev.BotID
		for i, tr := range rs.Triggers {
			trCopy := tr.Clone()
			trCopy.AccountID = accountID
			trCopy.RoutineID = rid
			cp.Triggers[i] = trCopy
		}
		routineMap[rid] = cp
	}

	entry := &activeBotEntry{
		accountID:        accountID,
		botID:            ev.BotID,
		deviceID:         effectiveDeviceID,
		computerID:       firstNonEmpty(ev.ComputerID, botRec.ComputerID),
		fence:            ev.Fence,
		activatedAt:      now,
		bot:              botRec,
		skills:           skillIdx,
		tools:            toolReg,
		wrappedHostTools: wrappedHostTools,
		routines:         routineMap,
		runner:           runner,
		queue:            queue,
		routineExec:      routineExec,
	}

	var previous *activeBotEntry
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		_ = queue.Close(context.Background())
		return ports.CommandResult{}, errors.New("companion: activator is closed")
	}
	previous = a.bots[key]
	a.bots[key] = entry
	a.mu.Unlock()

	if previous != nil && previous.queue != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = previous.queue.Close(closeCtx)
		closeCancel()
	}

	receipt := ActivationReceipt{
		BotID:            ev.BotID,
		DeviceID:         effectiveDeviceID,
		Fence:            ev.Fence,
		ActivatedAt:      now.Format(time.RFC3339Nano),
		MemoryFiles:      memCount,
		Skills:           skillIdx.Names(),
		Conversations:    convCount,
		Messages:         msgCount,
		WrappedHostTools: slices.Clone(wrappedHostTools),
		Routines:         len(routineMap),
	}
	receiptBytes, _ := json.Marshal(receipt)

	span.SetStatus(codes.Ok, "activated")
	a.logger.InfoContext(acctCtx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ev.BotID),
		slog.String("run_id", ""),
		slog.String("outcome", "activated"),
		slog.String("op", "activate"),
		slog.String("device_id", effectiveDeviceID),
		slog.Int64("fence", ev.Fence),
		slog.Int("memory_files", memCount),
		slog.Int("skills", skillIdx.Len()),
		slog.Int("conversations", convCount),
		slog.Int("messages", msgCount),
		slog.Int("wrapped_host_tools", len(wrappedHostTools)),
		slog.Int("routines", len(routineMap)),
	)

	return ports.CommandResult{
		Rejected: false,
		Data:     receiptBytes,
	}, nil
}

// ApplyRoutineFire implements ports.CommandApplier for `routine.fire` commands
// delivered to an activated bot on this companion device.
func (a *Activator) ApplyRoutineFire(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	if a == nil {
		return ports.CommandResult{}, fmt.Errorf("%w: activator is nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.CommandResult{}, err
	}

	ctx, span := a.tracer.Start(ctx, "companion.routine_fire")
	defer span.End()

	accountID, rejectReason := a.resolveCommandAccount(ctx, cmd.AccountID)
	if rejectReason != "" {
		a.logOutcome(ctx, accountID, "", "", rejectReason, "routine_fire", 0)
		return ports.CommandResult{Rejected: true, Reason: rejectReason}, nil
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	var fireCmd routinescloud.RoutineFireCommand
	if err := json.Unmarshal(cmd.Payload, &fireCmd); err != nil {
		a.logOutcome(acctCtx, accountID, "", "", "invalid_payload", "routine_fire", 0)
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	fireCmd.BotID = strings.TrimSpace(fireCmd.BotID)
	fireCmd.RoutineID = strings.TrimSpace(fireCmd.RoutineID)
	fireCmd.FireID = strings.TrimSpace(fireCmd.FireID)
	fireCmd.TriggerID = strings.TrimSpace(fireCmd.TriggerID)

	if fireCmd.BotID == "" || fireCmd.RoutineID == "" || fireCmd.FireID == "" {
		a.logOutcome(acctCtx, accountID, fireCmd.BotID, "", "invalid_payload", "routine_fire", fireCmd.Fence)
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}

	entry, ok := a.getActiveBot(accountID, fireCmd.BotID)
	if !ok {
		a.logOutcome(acctCtx, accountID, fireCmd.BotID, "", "bot_not_activated", "routine_fire", fireCmd.Fence)
		return ports.CommandResult{Rejected: true, Reason: "bot_not_activated"}, nil
	}
	if fireCmd.Fence > 0 && fireCmd.Fence < entry.fence {
		a.logOutcome(acctCtx, accountID, fireCmd.BotID, "", "stale_fence", "routine_fire", fireCmd.Fence)
		return ports.CommandResult{Rejected: true, Reason: "stale_fence"}, nil
	}

	rs, ok := entry.routines[fireCmd.RoutineID]
	if !ok {
		a.logOutcome(acctCtx, accountID, fireCmd.BotID, "", "routine_not_found", "routine_fire", entry.fence)
		return ports.CommandResult{Rejected: true, Reason: "routine_not_found"}, nil
	}

	var trig fire.Trigger
	for _, candidate := range rs.Triggers {
		if candidate.ID == fireCmd.TriggerID {
			trig = candidate
			break
		}
	}
	if trig.ID == "" {
		trig = fire.Trigger{
			ID:        firstNonEmpty(fireCmd.TriggerID, "trig-"+fireCmd.RoutineID),
			AccountID: accountID,
			RoutineID: rs.Routine.ID,
			Kind:      fireCmd.TriggerKind,
		}
		if trig.Kind == "" {
			trig.Kind = fire.TriggerManual
		}
	}

	rm, err := a.memStore.LoadForRun(acctCtx, entry.botID)
	if err != nil {
		return ports.CommandResult{}, fmt.Errorf("companion: load memory for routine: %w", err)
	}
	soul := firstNonEmpty(rm.Soul, entry.bot.Instructions)
	fenceCopy := entry.fence
	runID := "run_" + fireCmd.FireID

	var triggerPayload string
	if len(fireCmd.Payload) > 0 {
		triggerPayload = string(fireCmd.Payload)
	}

	baseModels := parseBotModels(entry.bot.ModelsJSON, a.defaultModelRef)
	res, err := entry.routineExec.Execute(acctCtx, routinesrun.Request{
		FireID:           fireCmd.FireID,
		Routine:          rs.Routine,
		Trigger:          trig,
		ScheduledAt:      fireCmd.ScheduledAt,
		EventID:          fireCmd.EventID,
		RunID:            runID,
		DeviceID:         entry.deviceID,
		CreatingChatID:   rs.CreatingChatID,
		BaseModels:       baseModels,
		Identity:         a.buildCompanionRunIdentity(accountID, entry.bot, baseModels, a.clock.Now().UTC(), "routine"),
		PolicyMode:       resolvePolicyMode(entry.bot.ApprovalMode),
		TriggerPayload:   triggerPayload,
		Soul:             soul,
		MemoryOn:         rm.MemoryOn,
		Memory:           rm.Memory,
		SharedMemory:     rm.SharedMemory,
		MemoryLimitBytes: rm.MemoryLimitBytes,
		Skills:           entry.skills.Summaries(),
		MaxSteps:         a.maxSteps,
		Fence:            &fenceCopy,
		BypassBackoff:    true,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "routine_failed")
		a.logOutcome(acctCtx, accountID, entry.botID, runID, "routine_failed", "routine_fire", entry.fence)
		return ports.CommandResult{}, err
	}

	data, _ := json.Marshal(map[string]any{
		"fire_id":    res.FireID,
		"run_id":     res.RunID,
		"routine_id": res.RoutineID,
		"status":     string(res.Status),
		"fence":      entry.fence,
	})
	span.SetStatus(codes.Ok, string(res.Status))
	a.logOutcome(acctCtx, accountID, entry.botID, res.RunID, "routine_executed", "routine_fire", entry.fence)
	return ports.CommandResult{
		Rejected: false,
		Data:     data,
	}, nil
}

// RunMessage accepts and executes a user message on an activated bot using the
// companion's hydrated config, instructions, skills, memory, recent history,
// active lease fence, and host_offline tool wrappers.
func (a *Activator) RunMessage(ctx context.Context, req MessageRequest) (MessageResult, error) {
	if a == nil {
		return MessageResult{}, fmt.Errorf("%w: activator is nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return MessageResult{}, err
	}

	accountID := firstNonEmpty(req.AccountID, func() string {
		acct, _ := ports.AccountFromContext(ctx)
		return acct
	}(), a.accountID)
	if accountID == "" {
		return MessageResult{}, ports.ErrMissingAccount
	}
	botID := strings.TrimSpace(req.BotID)
	if botID == "" {
		return MessageResult{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	blocks := req.Blocks
	if len(blocks) == 0 && strings.TrimSpace(req.Text) != "" {
		blocks = []ports.ContentBlock{ports.TextBlock(req.Text)}
	}
	if len(blocks) == 0 {
		return MessageResult{}, fmt.Errorf("%w: message text or blocks are required", ports.ErrInvalidInput)
	}

	entry, ok := a.getActiveBot(accountID, botID)
	if !ok {
		return MessageResult{}, fmt.Errorf("%w: %s", ErrBotNotActivated, botID)
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	now := a.clock.Now().UTC()
	convID := strings.TrimSpace(req.ConversationID)
	if convID == "" {
		convID = storedevices.NewULID(now)
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = storedevices.NewULID(now)
	}
	origin := firstNonEmpty(req.Origin, "user")

	acctCtx, span := a.tracer.Start(acctCtx, "companion.run_message",
		trace.WithAttributes(attribute.Int64("fence", entry.fence)),
	)
	defer span.End()

	userMsgID := storedevices.NewULID(now)
	eventBlocks := portBlocksToEventBlocks(blocks)
	blocksJSON, err := json.Marshal(eventBlocks)
	if err != nil {
		return MessageResult{}, fmt.Errorf("companion: encode user message blocks: %w", err)
	}

	// Ensure conversation exists and persist the incoming user message + run row.
	runRec := app.RunRecord{
		ID:             runID,
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: convID,
		Origin:         origin,
		Status:         string(loop.StatusQueued),
		Fence:          entry.fence,
		StartedAt:      now,
	}
	var history []ports.Message
	if err := a.inTx(acctCtx, func(txCtx context.Context) error {
		if a.repos.Conversations != nil {
			if _, getErr := a.repos.Conversations.Get(txCtx, convID); errors.Is(getErr, ports.ErrNotFound) {
				if putErr := a.repos.Conversations.Put(txCtx, app.ConversationRecord{
					ID:        convID,
					AccountID: accountID,
					BotID:     botID,
					Kind:      "direct",
					Title:     "Companion chat",
					CreatedAt: now,
				}); putErr != nil {
					return putErr
				}
			} else if getErr != nil {
				return getErr
			}
		}
		if a.repos.Messages != nil {
			if putErr := a.repos.Messages.Put(txCtx, app.MessageRecord{
				ID:             userMsgID,
				AccountID:      accountID,
				ConversationID: convID,
				Role:           string(ports.RoleUser),
				BlocksJSON:     string(blocksJSON),
				RunID:          runID,
				CreatedAt:      now,
			}); putErr != nil {
				return putErr
			}
		}
		if a.repos.Runs != nil {
			if putErr := a.repos.Runs.Put(txCtx, runRec); putErr != nil {
				return putErr
			}
		}
		var loadErr error
		history, loadErr = a.loadConversationHistory(txCtx, convID)
		return loadErr
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		a.logOutcome(acctCtx, accountID, botID, runID, "persist_failed", "run_message", entry.fence)
		return MessageResult{}, err
	}
	if len(history) == 0 {
		history = []ports.Message{{
			Role:   ports.RoleUser,
			Blocks: blocks,
		}}
	}

	fenceCopy := entry.fence
	if a.eventSink != nil {
		_, _ = a.eventSink.Append(acctCtx, eventlog.AppendRequest{
			BotID:          botID,
			ConversationID: convID,
			RunID:          runID,
			Fence:          &fenceCopy,
			At:             now,
			Event: gen.MessageCreatedEvent{
				ID:             userMsgID,
				Role:           string(ports.RoleUser),
				Blocks:         eventBlocks,
				ConversationID: convID,
				RunID:          runID,
				CreatedAt:      now.Format(time.RFC3339Nano),
			},
		})
	}

	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = a.maxSteps
	}
	parsedModels := parseBotModels(entry.bot.ModelsJSON, a.defaultModelRef)
	compIdentity := a.buildCompanionRunIdentity(accountID, entry.bot, parsedModels, now, "companion")
	runReq := &loop.Run{
		ID:             runID,
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: convID,
		Origin:         origin,
		PolicyMode:     resolvePolicyMode(entry.bot.ApprovalMode),
		Models:         parsedModels,
		Identity:       compIdentity,
		Soul:           entry.bot.Instructions,
		MemoryOn:       entry.bot.MemoryOn,
		Skills:         entry.skills.Summaries(),
		History:        history,
		MaxSteps:       maxSteps,
		Fence:          &fenceCopy,
	}
	if a.hydrator != nil {
		snap, hErr := a.hydrator.Hydrate(acctCtx, runReq, hydrate.Options{ConversationID: convID})
		if hErr != nil {
			a.finalizeCompanionRunFallback(acctCtx, runRec, loop.StatusFailed, nil, nil, false)
			span.RecordError(hErr)
			span.SetStatus(codes.Error, "hydrate_failed")
			a.logOutcome(acctCtx, accountID, botID, runID, "hydrate_failed", "run_message", entry.fence)
			return MessageResult{}, fmt.Errorf("companion: hydrate run snapshot: %w", hErr)
		}
		localapi.ApplyRuntimeContext(runReq, snap, a.clock)
	}
	if a.memToolset != nil {
		if err := a.memToolset.ApplyToRun(acctCtx, entry.tools, runReq); err != nil {
			a.finalizeCompanionRunFallback(acctCtx, runRec, loop.StatusFailed, nil, nil, false)
			span.RecordError(err)
			span.SetStatus(codes.Error, "memory_load_failed")
			a.logOutcome(acctCtx, accountID, botID, runID, "memory_load_failed", "run_message", entry.fence)
			return MessageResult{}, fmt.Errorf("companion: hydrate run memory: %w", err)
		}
	}

	handle, doneCh, err := a.enqueueTrackedRun(acctCtx, entry, runReq, runRec)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "enqueue_failed")
		a.logOutcome(acctCtx, accountID, botID, runID, "enqueue_failed", "run_message", entry.fence)
		return MessageResult{}, err
	}

	// entry.queue.Enqueue detaches execution via context.WithoutCancel; if the
	// caller's context expires before the run finishes, return ctx.Err() without
	// claiming a.finalized so the detached run finishes and persists its real
	// assistant messages and terminal event to SQLite + a.eventSink.
	waitedOut := false
	select {
	case <-doneCh:
	default:
		select {
		case <-doneCh:
		case <-acctCtx.Done():
			waitedOut = true
		}
	}
	if waitedOut {
		waitErr := acctCtx.Err()
		span.RecordError(waitErr)
		span.SetStatus(codes.Error, "wait_cancelled")
		a.logOutcome(acctCtx, accountID, botID, runID, "wait_cancelled", "run_message", entry.fence)
		return MessageResult{
			RunID:          runID,
			ConversationID: convID,
			Fence:          entry.fence,
		}, waitErr
	}

	runRes, runErr := handle.Wait(context.Background())
	finalStatus := loop.StatusDone
	if runRes != nil && runRes.Status != "" {
		finalStatus = runRes.Status
	} else if runErr != nil {
		if errors.Is(runErr, loop.ErrRunCancelled) || errors.Is(runErr, context.Canceled) {
			finalStatus = loop.StatusCancelled
		} else {
			finalStatus = loop.StatusFailed
		}
	}

	var replyText string
	var finalMsg *ports.Message
	if runRes != nil && runRes.FinalMessage != nil {
		finalMsg = runRes.FinalMessage
		replyText = finalMsg.Text()
	}

	if runErr != nil {
		span.RecordError(runErr)
		span.SetStatus(codes.Error, string(finalStatus))
		a.logOutcome(acctCtx, accountID, botID, runID, string(finalStatus), "run_message", entry.fence)
		return MessageResult{
			RunID:          runID,
			ConversationID: convID,
			Fence:          entry.fence,
			Text:           replyText,
			FinalMessage:   finalMsg,
			RunResult:      runRes,
		}, runErr
	}

	span.SetStatus(codes.Ok, string(finalStatus))
	a.logOutcome(acctCtx, accountID, botID, runID, string(finalStatus), "run_message", entry.fence)
	return MessageResult{
		RunID:          runID,
		ConversationID: convID,
		Fence:          entry.fence,
		Text:           replyText,
		FinalMessage:   finalMsg,
		RunResult:      runRes,
	}, nil
}

// Bot returns an immutable snapshot of an activated bot's status on this
// companion, or (nil, false) if not activated.
func (a *Activator) Bot(accountID, botID string) (*ActivatedBotInfo, bool) {
	if a == nil {
		return nil, false
	}
	entry, ok := a.getActiveBot(strings.TrimSpace(accountID), strings.TrimSpace(botID))
	if !ok {
		return nil, false
	}
	routineIDs := make([]string, 0, len(entry.routines))
	for rid := range entry.routines {
		routineIDs = append(routineIDs, rid)
	}
	slices.Sort(routineIDs)
	return &ActivatedBotInfo{
		AccountID:        entry.accountID,
		BotID:            entry.botID,
		DeviceID:         entry.deviceID,
		ComputerID:       entry.computerID,
		Fence:            entry.fence,
		ActivatedAt:      entry.activatedAt,
		Bot:              entry.bot,
		SkillNames:       entry.skills.Names(),
		WrappedHostTools: slices.Clone(entry.wrappedHostTools),
		RoutineIDs:       routineIDs,
	}, true
}

// Registry returns the model engine registry wired onto this Activator.
func (a *Activator) Registry() *engregistry.Registry {
	if a == nil {
		return nil
	}
	return a.registry
}

// HasActiveBot reports whether (accountID, botID) is currently activated on
// this companion device.
func (a *Activator) HasActiveBot(accountID, botID string) bool {
	if a == nil {
		return false
	}
	_, ok := a.getActiveBot(strings.TrimSpace(accountID), strings.TrimSpace(botID))
	return ok
}

// HasActiveRun reports whether runID is currently tracked by this Activator.
func (a *Activator) HasActiveRun(runID string) bool {
	if a == nil {
		return false
	}
	id := strings.TrimSpace(runID)
	if id == "" {
		return false
	}
	a.handlesMu.Lock()
	defer a.handlesMu.Unlock()
	_, ok := a.handles[id]
	return ok
}

// Close gracefully closes all activated bot run queues and waits for active
// completion persistence goroutines to finish.
func (a *Activator) Close(ctx context.Context) error {
	if a == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	entries := make([]*activeBotEntry, 0, len(a.bots))
	for _, e := range a.bots {
		entries = append(entries, e)
	}
	a.bots = make(map[botKey]*activeBotEntry)
	a.mu.Unlock()

	var errs []error
	for _, e := range entries {
		if e != nil && e.queue != nil {
			if err := e.queue.Close(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}

	done := make(chan struct{})
	go func() {
		a.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		errs = append(errs, ctx.Err())
	}
	return errors.Join(errs...)
}

func (a *Activator) getActiveBot(accountID, botID string) (*activeBotEntry, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	e, ok := a.bots[botKey{accountID: accountID, botID: botID}]
	return e, ok
}

func (a *Activator) isClosed() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.closed
}

func (a *Activator) lockForBot(key botKey) *sync.Mutex {
	a.botLocksMu.Lock()
	defer a.botLocksMu.Unlock()
	m, ok := a.botLocks[key]
	if !ok {
		m = &sync.Mutex{}
		a.botLocks[key] = m
	}
	return m
}

func (a *Activator) currentFenceLocked(ctx context.Context, key botKey) (int64, bool) {
	var maxFence int64
	var found bool

	a.mu.RLock()
	if existing, ok := a.bots[key]; ok {
		maxFence = existing.fence
		found = true
	}
	a.mu.RUnlock()

	if a.events != nil {
		if cur, err := a.events.CurrentFence(ctx, key.botID); err == nil && cur > 0 {
			if !found || cur > maxFence {
				maxFence = cur
				found = true
			}
		}
	}
	return maxFence, found
}

func (a *Activator) resolveCommandAccount(ctx context.Context, cmdAccount string) (string, string) {
	ctxAcct, hasCtx := ports.AccountFromContext(ctx)
	cmdAcct := strings.TrimSpace(cmdAccount)
	if hasCtx && cmdAcct != "" && ctxAcct != cmdAcct {
		return ctxAcct, "account_mismatch"
	}
	acct := firstNonEmpty(cmdAcct, ctxAcct, a.accountID)
	if acct == "" {
		return "", "missing_account_id"
	}
	return acct, ""
}

func (a *Activator) persistBotAndHistory(
	ctx context.Context,
	accountID string,
	bot app.BotRecord,
	conversations []app.ConversationRecord,
	messages []app.MessageRecord,
) (int, int, error) {
	convCount := 0
	msgCount := 0
	err := a.inTx(ctx, func(txCtx context.Context) error {
		if a.repos.Bots != nil {
			if err := a.repos.Bots.Put(txCtx, bot); err != nil {
				return fmt.Errorf("companion: persist bot %q: %w", bot.ID, err)
			}
		}
		if a.repos.Conversations != nil {
			for _, conv := range conversations {
				if strings.TrimSpace(conv.ID) == "" {
					continue
				}
				if conv.AccountID != "" && strings.TrimSpace(conv.AccountID) != accountID {
					return fmt.Errorf("%w: cross-tenant conversation in snapshot", ports.ErrInvalidInput)
				}
				c := conv
				c.AccountID = accountID
				if strings.TrimSpace(c.BotID) == "" {
					c.BotID = bot.ID
				}
				if strings.TrimSpace(c.Kind) == "" {
					c.Kind = "direct"
				}
				if c.CreatedAt.IsZero() {
					c.CreatedAt = a.clock.Now().UTC()
				}
				if err := a.repos.Conversations.Put(txCtx, c); err != nil {
					return fmt.Errorf("companion: persist conversation %q: %w", c.ID, err)
				}
				convCount++
			}
		}
		if a.repos.Messages != nil {
			sortedMsgs := slices.Clone(messages)
			slices.SortStableFunc(sortedMsgs, func(x, y app.MessageRecord) int {
				if x.CreatedAt.Before(y.CreatedAt) {
					return -1
				}
				if x.CreatedAt.After(y.CreatedAt) {
					return 1
				}
				return strings.Compare(x.ID, y.ID)
			})
			for _, msg := range sortedMsgs {
				if strings.TrimSpace(msg.ID) == "" || strings.TrimSpace(msg.ConversationID) == "" {
					continue
				}
				if msg.AccountID != "" && strings.TrimSpace(msg.AccountID) != accountID {
					return fmt.Errorf("%w: cross-tenant message in snapshot", ports.ErrInvalidInput)
				}
				m := msg
				m.AccountID = accountID
				if strings.TrimSpace(m.BlocksJSON) == "" {
					m.BlocksJSON = "[]"
				}
				if m.CreatedAt.IsZero() {
					m.CreatedAt = a.clock.Now().UTC()
				}
				if err := a.repos.Messages.Put(txCtx, m); err != nil {
					return fmt.Errorf("companion: persist message %q: %w", m.ID, err)
				}
				msgCount++
			}
		}
		return nil
	})
	return convCount, msgCount, err
}

func (a *Activator) hydrateMemory(ctx context.Context, bot app.BotRecord, files []MemoryFileSnapshot) (int, error) {
	if a.memStore == nil {
		return 0, nil
	}
	a.memStore.SetMemoryEnabled(bot.ID, bot.MemoryOn)

	hasSoul := false
	written := 0
	for _, mf := range files {
		relPath := strings.TrimSpace(mf.Path)
		if relPath == "" {
			continue
		}
		canonical, isShared, err := memstore.NormalizePath(relPath)
		if err != nil {
			return written, fmt.Errorf("companion: invalid memory path %q: %w", relPath, err)
		}
		if canonical == memstore.PathSoul {
			hasSoul = true
		} else if !bot.MemoryOn {
			// When MemoryOn is disabled, keep SOUL.md synced but skip private/shared
			// memory files per DESIGN.md §16.
			continue
		}
		actor := memstore.Actor{
			Kind:           memstore.ActorSystem,
			ID:             "companion-activate",
			PolicyApproved: true,
		}
		if canonical == memstore.PathSoul {
			actor.Kind = memstore.ActorPerson
		}
		if err := a.upsertMemoryFile(ctx, bot.ID, canonical, mf.Content, actor, isShared); err != nil {
			return written, err
		}
		written++
	}

	if !hasSoul && strings.TrimSpace(bot.Instructions) != "" {
		actor := memstore.Actor{
			Kind:           memstore.ActorPerson,
			ID:             "companion-activate",
			PolicyApproved: true,
		}
		if err := a.upsertMemoryFile(ctx, bot.ID, memstore.PathSoul, bot.Instructions, actor, false); err != nil {
			return written, err
		}
		written++
	}
	return written, nil
}

func (a *Activator) upsertMemoryFile(
	ctx context.Context,
	botID string,
	canonicalPath string,
	content string,
	actor memstore.Actor,
	_ bool,
) error {
	var baseRev int64
	existing, err := a.memStore.ReadFile(ctx, botID, canonicalPath)
	if err == nil {
		if existing.Content == content {
			return nil
		}
		baseRev = existing.Rev
	} else if !errors.Is(err, memstore.ErrNotFound) && !errors.Is(err, ports.ErrNotFound) {
		return fmt.Errorf("companion: read existing memory %q: %w", canonicalPath, err)
	}
	if _, err := a.memStore.Write(ctx, botID, canonicalPath, content, baseRev, actor); err != nil {
		return fmt.Errorf("companion: write memory %q: %w", canonicalPath, err)
	}
	return nil
}

func (a *Activator) loadConversationHistory(ctx context.Context, conversationID string) ([]ports.Message, error) {
	if a.repos.Messages == nil {
		return nil, nil
	}
	var all []app.MessageRecord
	cursor := ""
	for {
		page, err := a.repos.Messages.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  200,
			Filter: map[string]string{"conversation_id": conversationID},
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	slices.SortStableFunc(all, func(x, y app.MessageRecord) int {
		if x.CreatedAt.Before(y.CreatedAt) {
			return -1
		}
		if x.CreatedAt.After(y.CreatedAt) {
			return 1
		}
		return strings.Compare(x.ID, y.ID)
	})
	out := make([]ports.Message, 0, len(all))
	for _, rec := range all {
		var rawBlocks []gen.EventMessageBlock
		_ = json.Unmarshal([]byte(rec.BlocksJSON), &rawBlocks)
		blocks := eventBlocksToPortBlocks(rawBlocks)
		out = append(out, ports.Message{
			Role:   ports.MessageRole(rec.Role),
			Blocks: blocks,
		})
	}
	return out, nil
}

func (a *Activator) inTx(ctx context.Context, fn func(context.Context) error) error {
	if a.tx != nil {
		return a.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (a *Activator) logOutcome(ctx context.Context, accountID, botID, runID, outcome, op string, fence int64) {
	attrs := []any{
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("outcome", outcome),
		slog.String("op", op),
	}
	if a.deviceID != "" {
		attrs = append(attrs, slog.String("device_id", a.deviceID))
	}
	if fence > 0 {
		attrs = append(attrs, slog.Int64("fence", fence))
	}
	a.logger.InfoContext(ctx, LogEvent, attrs...)
}

const maxCloudPullPages = 200

// HTTPCloudStatePuller pulls a bot's config, instructions, memory, skills,
// recent conversation history, granted MCP servers, and routines from
// hugo-cloud's OpenAPI endpoints authenticated with the companion's device
// credential from ports.Secrets.
type HTTPCloudStatePuller struct {
	baseURL string
	secrets ports.Secrets
	client  *http.Client
}

// NewHTTPCloudStatePuller constructs an HTTPCloudStatePuller targeting cloudURL.
// When httpClient is nil, it uses a local-dev-aware HTTP client that trusts
// Caddy's internal CA on *.localtest.me outside production environments.
func NewHTTPCloudStatePuller(cloudURL string, secrets ports.Secrets, httpClient *http.Client) (*HTTPCloudStatePuller, error) {
	return NewHTTPCloudStatePullerWithEnv(cloudURL, os.Getenv(EnvHugoEnv), secrets, httpClient)
}

// NewHTTPCloudStatePullerWithEnv constructs an HTTPCloudStatePuller targeting
// cloudURL with an explicit deployment environment name (e.g. "local", "prod").
func NewHTTPCloudStatePullerWithEnv(cloudURL, env string, secrets ports.Secrets, httpClient *http.Client) (*HTTPCloudStatePuller, error) {
	base := deriveCloudBaseFromTunnelURL(cloudURL)
	if base == "" {
		base = sanitizeBaseURL(cloudURL)
	}
	if base == "" {
		return nil, fmt.Errorf("%w: valid cloud URL is required", ports.ErrInvalidInput)
	}
	if secrets == nil {
		return nil, fmt.Errorf("%w: ports.Secrets is required for cloud state puller", ports.ErrInvalidInput)
	}
	client := httpClient
	if client == nil {
		client = newLocalAwareHTTPClient(base, env, DefaultCloudPullHTTPTimeout)
	}
	return &HTTPCloudStatePuller{
		baseURL: strings.TrimRight(base, "/"),
		secrets: secrets,
		client:  client,
	}, nil
}

// PullBotState fetches the bot's synced cloud snapshot over HTTP using the
// generated OpenAPI response contracts. It pulls every resource completely and
// fails closed on non-404 HTTP errors, transport errors, JSON decode errors,
// base64 errors, or SHA-256 verification mismatches before returning so
// activation never boots a half-hydrated bot.
func (p *HTTPCloudStatePuller) PullBotState(ctx context.Context, req PullRequest) (BotSnapshot, error) {
	if p == nil || p.baseURL == "" || p.secrets == nil {
		return BotSnapshot{}, fmt.Errorf("%w: cloud state puller is not configured", ports.ErrInvalidInput)
	}
	cred, err := p.secrets.Get(ctx, tunnelclient.DeviceCredentialSecretRef)
	if err != nil || isEmptyOrRevoked(cred) {
		return BotSnapshot{}, errors.New("companion: device credential unavailable for cloud pull")
	}
	botEsc := url.PathEscape(strings.TrimSpace(req.BotID))

	// 1. Bot configuration (required; gen.Bot).
	botRaw, status, err := p.getRaw(ctx, cred, "/api/v1/bots/"+botEsc)
	if err != nil {
		if status == http.StatusNotFound {
			return BotSnapshot{}, ports.ErrNotFound
		}
		return BotSnapshot{}, err
	}
	var botGen gen.Bot
	if err := json.Unmarshal(botRaw, &botGen); err != nil {
		return BotSnapshot{}, fmt.Errorf("companion: decode cloud pull /api/v1/bots/%s failed", botEsc)
	}
	var botExtras struct {
		AccountID        string          `json:"account_id"`
		Models           json.RawMessage `json:"models"`
		DefaultSelection json.RawMessage `json:"default_selection"`
	}
	_ = json.Unmarshal(botRaw, &botExtras)

	memOn := true
	if botGen.MemoryOn != nil {
		memOn = *botGen.MemoryOn
	}
	modelsJSON := strings.TrimSpace(string(botExtras.Models))
	if modelsJSON == "" && botGen.Models != nil {
		if encoded, mErr := json.Marshal(botGen.Models); mErr == nil {
			modelsJSON = string(encoded)
		}
	}
	// hugo-cloud's toGenBot strips `_default_selection` from `models` and emits
	// it under top-level `default_selection`; preserve it inside ModelsJSON so
	// companion identity and routing retain cloud AUTO/profile defaults.
	if rawSel := strings.TrimSpace(string(botExtras.DefaultSelection)); rawSel != "" && rawSel != "null" {
		mMap := make(map[string]any)
		if modelsJSON != "" {
			_ = json.Unmarshal([]byte(modelsJSON), &mMap)
		}
		var selAny any
		if json.Unmarshal([]byte(rawSel), &selAny) == nil && selAny != nil {
			mMap["_default_selection"] = selAny
			if merged, mErr := json.Marshal(mMap); mErr == nil {
				modelsJSON = string(merged)
			}
		}
	}
	var botCreatedAt time.Time
	if botGen.CreatedAt != nil {
		botCreatedAt = *botGen.CreatedAt
	}
	var botVersion int64
	if botGen.Version != nil {
		botVersion = *botGen.Version
	}

	snap := BotSnapshot{
		Bot: app.BotRecord{
			ID:           firstNonEmpty(derefStr(botGen.Id), req.BotID),
			AccountID:    firstNonEmpty(botExtras.AccountID, req.AccountID),
			Name:         firstNonEmpty(derefStr(botGen.Name), req.BotID),
			Avatar:       derefStr(botGen.Avatar),
			Instructions: derefStr(botGen.Instructions),
			ModelsJSON:   modelsJSON,
			ComputerID:   derefStr(botGen.ComputerId),
			Placement:    derefStr(botGen.Placement),
			ApprovalMode: derefStr(botGen.ApprovalMode),
			MemoryOn:     memOn,
			Version:      botVersion,
			CreatedAt:    botCreatedAt,
		},
		Instructions:   derefStr(botGen.Instructions),
		MCPServerTools: make(map[string][]ports.MCPTool),
	}

	// 2. Standing instructions (SOUL.md) optional override if endpoint supports GET.
	// OpenAPI defines PUT /api/v1/bots/{botId}/instructions, so 404/405 are
	// treated as absent while any other error fails closed.
	var instrWire struct {
		Instructions string `json:"instructions"`
		Content      string `json:"content"`
	}
	st, getErr := p.getJSON(ctx, cred, "/api/v1/bots/"+botEsc+"/instructions", &instrWire)
	if getErr != nil {
		if st != http.StatusNotFound && st != http.StatusMethodNotAllowed {
			return BotSnapshot{}, getErr
		}
	} else if text := firstNonEmpty(instrWire.Instructions, instrWire.Content); text != "" {
		snap.Instructions = text
		snap.Bot.Instructions = text
	}

	// 3. Memory files (bot memory paginated + shared memory).
	memItems, err := pullPaginated(
		ctx,
		"/api/v1/bots/"+botEsc+"/memory",
		func(ctx context.Context, path string) ([]gen.MemoryFile, string, int, error) {
			var page gen.ListMemoryFiles200JSONResponse
			st, err := p.getJSON(ctx, cred, path, &page.Body)
			if err != nil {
				return nil, "", st, err
			}
			return page.Body.Items, strings.TrimSpace(derefStr(page.Body.NextCursor)), st, nil
		},
	)
	if err != nil {
		return BotSnapshot{}, err
	}
	for _, item := range memItems {
		itemPath := strings.TrimSpace(item.Path)
		if itemPath == "" {
			continue
		}
		var mf gen.MemoryFile
		q := url.Values{"path": {itemPath}}
		if _, ferr := p.getJSON(ctx, cred, "/api/v1/bots/"+botEsc+"/memory/file?"+q.Encode(), &mf); ferr != nil {
			return BotSnapshot{}, ferr
		}
		rev := mf.Rev
		if rev == 0 {
			rev = item.Rev
		}
		snap.MemoryFiles = append(snap.MemoryFiles, MemoryFileSnapshot{
			Path:    firstNonEmpty(mf.Path, itemPath),
			Content: mf.Content,
			Rev:     rev,
		})
	}
	var sharedMem gen.MemoryFile
	st, getErr = p.getJSON(ctx, cred, "/api/v1/memory/shared", &sharedMem)
	if getErr != nil {
		if st != http.StatusNotFound {
			return BotSnapshot{}, getErr
		}
	} else if sharedContent := sharedMem.Content; sharedContent != "" {
		snap.MemoryFiles = append(snap.MemoryFiles, MemoryFileSnapshot{
			Path:    memstore.PathSharedMemory,
			Content: sharedContent,
			Rev:     sharedMem.Rev,
			Shared:  true,
		})
	}

	// 4. Skills attached to the bot (paginated, skip disabled, pin revision,
	// decode base64, preserve executable 0755 vs 0644, verify sha256).
	skillItems, err := pullPaginated(
		ctx,
		"/api/v1/skills?bot_id="+url.QueryEscape(req.BotID),
		func(ctx context.Context, path string) ([]gen.Skill, string, int, error) {
			var page gen.ListSkills200JSONResponse
			st, err := p.getJSON(ctx, cred, path, &page.Body)
			if err != nil {
				return nil, "", st, err
			}
			return page.Body.Items, strings.TrimSpace(derefStr(page.Body.NextCursor)), st, nil
		},
	)
	if err != nil {
		return BotSnapshot{}, err
	}
	for _, sk := range skillItems {
		if sk.Enabled != nil && !*sk.Enabled {
			continue
		}
		if skBotID := strings.TrimSpace(derefStr(sk.BotId)); skBotID != "" && skBotID != req.BotID {
			continue
		}
		skID := strings.TrimSpace(derefStr(sk.Id))
		skName := strings.TrimSpace(derefStr(sk.Name))
		if skID == "" || skName == "" {
			continue
		}
		pinnedRev := 0
		if sk.Revision != nil && *sk.Revision > 0 {
			pinnedRev = *sk.Revision
		}
		skEsc := url.PathEscape(skID)
		filesBase := "/api/v1/skills/" + skEsc + "/files"
		if pinnedRev > 0 {
			filesBase += "?revision=" + strconv.Itoa(pinnedRev)
		}
		fileItems, ferr := pullPaginated(
			ctx,
			filesBase,
			func(ctx context.Context, path string) ([]gen.SkillFile, string, int, error) {
				var page gen.ListSkillFiles200JSONResponse
				st, err := p.getJSON(ctx, cred, path, &page.Body)
				if err != nil {
					return nil, "", st, err
				}
				return page.Body.Items, strings.TrimSpace(derefStr(page.Body.NextCursor)), st, nil
			},
		)
		if ferr != nil {
			return BotSnapshot{}, ferr
		}

		inputFiles := make([]loader.InputFile, 0, len(fileItems))
		for _, f := range fileItems {
			filePath := strings.TrimSpace(derefStr(f.Path))
			if filePath == "" {
				continue
			}
			q := url.Values{"path": {filePath}}
			if pinnedRev > 0 {
				q.Set("revision", strconv.Itoa(pinnedRev))
			}
			var contentResp gen.SkillFileContent
			if _, cerr := p.getJSON(ctx, cred, "/api/v1/skills/"+skEsc+"/files/content?"+q.Encode(), &contentResp); cerr != nil {
				return BotSnapshot{}, cerr
			}
			if pinnedRev > 0 && contentResp.Revision != nil && *contentResp.Revision != pinnedRev {
				return BotSnapshot{}, fmt.Errorf("companion: skill %q file %q revision mismatch (expected %d, got %d)", skName, filePath, pinnedRev, *contentResp.Revision)
			}

			rawContent := derefStr(contentResp.Content)
			enc := ""
			if contentResp.Encoding != nil {
				enc = strings.ToLower(strings.TrimSpace(string(*contentResp.Encoding)))
			}
			var contentBytes []byte
			switch enc {
			case "", string(gen.SkillFileContentEncodingUtf8):
				contentBytes = []byte(rawContent)
			case string(gen.SkillFileContentEncodingBase64):
				decoded, decErr := base64.StdEncoding.DecodeString(rawContent)
				if decErr != nil {
					return BotSnapshot{}, fmt.Errorf("companion: decode base64 skill %q file %q: %w", skName, filePath, decErr)
				}
				contentBytes = decoded
			default:
				return BotSnapshot{}, fmt.Errorf("companion: unsupported encoding %q for skill %q file %q", enc, skName, filePath)
			}

			expectedSHA := strings.TrimSpace(firstNonEmpty(derefStr(contentResp.Sha256), derefStr(f.Sha256)))
			if expectedSHA != "" {
				sum := sha256.Sum256(contentBytes)
				actualSHA := hex.EncodeToString(sum[:])
				if !strings.EqualFold(actualSHA, expectedSHA) {
					return BotSnapshot{}, fmt.Errorf("companion: sha256 mismatch for skill %q file %q", skName, filePath)
				}
			}

			executable := false
			if contentResp.Executable != nil {
				executable = *contentResp.Executable
			} else if f.Executable != nil {
				executable = *f.Executable
			}
			mode := uint32(0o644)
			if executable {
				mode = 0o755
			}
			inputFiles = append(inputFiles, loader.InputFile{
				Path:    filePath,
				Content: contentBytes,
				Mode:    mode,
			})
		}
		if len(inputFiles) > 0 {
			snap.Skills = append(snap.Skills, SkillBundleSnapshot{
				Name:  skName,
				Files: inputFiles,
			})
		}
	}

	// 5. Recent conversations and message history (OpenAPI gen.Conversation
	// projection for both listConversations and listMessages, plus optional rich
	// blocks/role fields when supplied).
	histLimit := req.HistoryLimit
	if histLimit <= 0 {
		histLimit = DefaultHistoryLimit
	}
	convItems, err := pullPaginated(
		ctx,
		"/api/v1/bots/"+botEsc+"/conversations",
		func(ctx context.Context, path string) ([]gen.Conversation, string, int, error) {
			var page gen.ListConversations200JSONResponse
			st, err := p.getJSON(ctx, cred, path, &page.Body)
			if err != nil {
				return nil, "", st, err
			}
			return page.Body.Items, strings.TrimSpace(derefStr(page.Body.NextCursor)), st, nil
		},
	)
	if err != nil {
		return BotSnapshot{}, err
	}
	for _, convGen := range convItems {
		convID := strings.TrimSpace(derefStr(convGen.Id))
		if convID == "" {
			continue
		}
		var convCreatedAt time.Time
		if convGen.CreatedAt != nil {
			convCreatedAt = *convGen.CreatedAt
		}
		convRec := app.ConversationRecord{
			ID:        convID,
			AccountID: req.AccountID,
			BotID:     firstNonEmpty(derefStr(convGen.BotId), req.BotID),
			Kind:      derefStr(convGen.Kind),
			ChannelID: derefStr(convGen.ChannelId),
			ParentID:  derefStr(convGen.ParentId),
			Title:     derefStr(convGen.Title),
			CreatedAt: convCreatedAt,
		}
		snap.Conversations = append(snap.Conversations, convRec)

		msgItems, merr := pullPaginatedLimit(
			ctx,
			"/api/v1/conversations/"+url.PathEscape(convID)+"/messages?limit="+strconv.Itoa(histLimit),
			histLimit,
			func(ctx context.Context, path string) ([]json.RawMessage, string, int, error) {
				var page struct {
					Items      []json.RawMessage `json:"items"`
					NextCursor *string           `json:"next_cursor,omitempty"`
				}
				st, err := p.getJSON(ctx, cred, path, &page)
				if err != nil {
					return nil, "", st, err
				}
				return page.Items, strings.TrimSpace(derefStr(page.NextCursor)), st, nil
			},
		)
		if merr != nil {
			return BotSnapshot{}, merr
		}
		for _, rawItem := range msgItems {
			rec, decErr := decodeCloudMessageItem(rawItem, req.AccountID, convID)
			if decErr != nil {
				return BotSnapshot{}, decErr
			}
			if rec.ID != "" {
				snap.Messages = append(snap.Messages, rec)
			}
		}
	}

	// 6. Granted MCP servers and tool catalogs (paginated via next_cursor).
	mcpRawItems, err := pullPaginated(
		ctx,
		"/api/v1/mcp/servers?bot_id="+url.QueryEscape(req.BotID),
		func(ctx context.Context, path string) ([]json.RawMessage, string, int, error) {
			var page struct {
				Items      []json.RawMessage `json:"items"`
				NextCursor *string           `json:"next_cursor,omitempty"`
			}
			st, err := p.getJSON(ctx, cred, path, &page)
			if err != nil {
				return nil, "", st, err
			}
			return page.Items, strings.TrimSpace(derefStr(page.NextCursor)), st, nil
		},
	)
	if err != nil {
		return BotSnapshot{}, err
	}
	for _, rawSrv := range mcpRawItems {
		srv, decErr := decodeCloudMCPServer(rawSrv)
		if decErr != nil {
			return BotSnapshot{}, decErr
		}
		if !srv.Enabled {
			continue
		}
		if scopedBotID, isBotScoped := srv.ScopeBotID(); isBotScoped && scopedBotID != req.BotID {
			continue
		}
		snap.MCPServers = append(snap.MCPServers, srv)
		if strings.TrimSpace(srv.ID) != "" {
			toolItems, terr := pullPaginated(
				ctx,
				"/api/v1/mcp/servers/"+url.PathEscape(srv.ID)+"/tools",
				func(ctx context.Context, path string) ([]ports.MCPTool, string, int, error) {
					var page struct {
						Items      []ports.MCPTool `json:"items"`
						NextCursor *string         `json:"next_cursor,omitempty"`
					}
					st, err := p.getJSON(ctx, cred, path, &page)
					if err != nil {
						return nil, "", st, err
					}
					return page.Items, strings.TrimSpace(derefStr(page.NextCursor)), st, nil
				},
			)
			if terr != nil {
				return BotSnapshot{}, terr
			}
			if len(toolItems) > 0 {
				snap.MCPServerTools[srv.Name] = toolItems
			}
		}
	}

	// 7. Bot routines (paginated flat OpenAPI gen.Routine list).
	rtnItems, err := pullPaginated(
		ctx,
		"/api/v1/bots/"+botEsc+"/routines",
		func(ctx context.Context, path string) ([]gen.Routine, string, int, error) {
			var page gen.ListRoutines200JSONResponse
			st, err := p.getJSON(ctx, cred, path, &page.Body)
			if err != nil {
				return nil, "", st, err
			}
			return page.Body.Items, strings.TrimSpace(derefStr(page.Body.NextCursor)), st, nil
		},
	)
	if err != nil {
		return BotSnapshot{}, err
	}
	for _, genRtn := range rtnItems {
		rs, convErr := genRoutineToSnapshot(genRtn, req.AccountID, req.BotID)
		if convErr != nil {
			return BotSnapshot{}, convErr
		}
		if rs.Routine.ID != "" {
			snap.Routines = append(snap.Routines, rs)
		}
	}

	return snap, nil
}

func (p *HTTPCloudStatePuller) getRaw(ctx context.Context, credential, path string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+path, nil)
	if err != nil {
		return nil, 0, errors.New("companion: build cloud pull request failed")
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, scrubSensitiveError(err, "", credential)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudPullRespBytes+1))
	if err != nil {
		return nil, resp.StatusCode, errors.New("companion: read cloud pull response failed")
	}
	if len(body) > maxCloudPullRespBytes {
		return nil, resp.StatusCode, errors.New("companion: cloud pull response exceeds size limit")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("companion: cloud pull %s returned status %d", path, resp.StatusCode)
	}
	return body, resp.StatusCode, nil
}

func (p *HTTPCloudStatePuller) getJSON(ctx context.Context, credential, path string, dst any) (int, error) {
	body, status, err := p.getRaw(ctx, credential, path)
	if err != nil {
		return status, err
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return status, fmt.Errorf("companion: decode cloud pull %s failed", path)
	}
	return status, nil
}

func pullPaginated[T any](
	ctx context.Context,
	basePath string,
	fetch func(ctx context.Context, path string) (items []T, nextCursor string, status int, err error),
) ([]T, error) {
	return pullPaginatedLimit(ctx, basePath, 0, fetch)
}

func pullPaginatedLimit[T any](
	ctx context.Context,
	basePath string,
	maxItems int,
	fetch func(ctx context.Context, path string) (items []T, nextCursor string, status int, err error),
) ([]T, error) {
	var (
		out         []T
		cursor      string
		seenCursors = make(map[string]struct{})
	)
	for page := range maxCloudPullPages {
		reqPath := basePath
		if cursor != "" {
			sep := "?"
			if strings.Contains(basePath, "?") {
				sep = "&"
			}
			reqPath = basePath + sep + "cursor=" + url.QueryEscape(cursor)
		}
		items, next, status, err := fetch(ctx, reqPath)
		if err != nil {
			if page == 0 && status == http.StatusNotFound {
				return nil, nil
			}
			return nil, err
		}
		out = append(out, items...)
		if maxItems > 0 && len(out) >= maxItems {
			return out[:maxItems], nil
		}
		if next == "" {
			return out, nil
		}
		if _, dup := seenCursors[next]; dup || next == cursor {
			return nil, fmt.Errorf("companion: cloud pull %s returned repeated next_cursor", basePath)
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return nil, fmt.Errorf("companion: cloud pull %s exceeded max page limit (%d)", basePath, maxCloudPullPages)
}

func decodeCloudMessageItem(raw json.RawMessage, defaultAccountID, defaultConvID string) (app.MessageRecord, error) {
	var genItem gen.Conversation
	if err := json.Unmarshal(raw, &genItem); err != nil {
		return app.MessageRecord{}, fmt.Errorf("companion: decode cloud message item failed")
	}
	var rich struct {
		AccountID      string                  `json:"account_id"`
		ConversationID string                  `json:"conversation_id"`
		Role           string                  `json:"role"`
		Blocks         []gen.EventMessageBlock `json:"blocks"`
		BlocksJSON     string                  `json:"blocks_json"`
		RunID          string                  `json:"run_id"`
	}
	_ = json.Unmarshal(raw, &rich)

	id := strings.TrimSpace(derefStr(genItem.Id))
	convID := firstNonEmpty(rich.ConversationID, derefStr(genItem.ParentId), defaultConvID)
	role := strings.ToLower(firstNonEmpty(rich.Role, derefStr(genItem.Kind), string(ports.RoleUser)))

	blocksJSON := strings.TrimSpace(rich.BlocksJSON)
	if blocksJSON == "" && len(rich.Blocks) > 0 {
		encoded, err := json.Marshal(rich.Blocks)
		if err != nil {
			return app.MessageRecord{}, fmt.Errorf("companion: encode cloud message blocks: %w", err)
		}
		blocksJSON = string(encoded)
	}
	if blocksJSON == "" {
		if title := derefStr(genItem.Title); title != "" {
			encoded, err := json.Marshal([]gen.EventMessageBlock{{
				Kind: string(ports.BlockKindText),
				Text: title,
			}})
			if err != nil {
				return app.MessageRecord{}, fmt.Errorf("companion: encode cloud message text: %w", err)
			}
			blocksJSON = string(encoded)
		}
	}

	var createdAt time.Time
	if genItem.CreatedAt != nil {
		createdAt = *genItem.CreatedAt
	}
	return app.MessageRecord{
		ID:             id,
		AccountID:      firstNonEmpty(rich.AccountID, defaultAccountID),
		ConversationID: convID,
		Role:           role,
		BlocksJSON:     blocksJSON,
		RunID:          strings.TrimSpace(rich.RunID),
		CreatedAt:      createdAt,
	}, nil
}

func decodeCloudMCPServer(raw json.RawMessage) (mcpregistry.ServerConfig, error) {
	var genSrv gen.McpServer
	if err := json.Unmarshal(raw, &genSrv); err != nil {
		return mcpregistry.ServerConfig{}, fmt.Errorf("companion: decode cloud MCP server failed")
	}
	var srv mcpregistry.ServerConfig
	if err := json.Unmarshal(raw, &srv); err != nil {
		return mcpregistry.ServerConfig{}, fmt.Errorf("companion: decode cloud MCP server config failed")
	}
	// Populate canonical fields from gen.McpServer to keep strict OpenAPI alignment.
	if v := strings.TrimSpace(derefStr(genSrv.Id)); v != "" {
		srv.ID = v
	}
	if v := strings.TrimSpace(derefStr(genSrv.Name)); v != "" {
		srv.Name = v
	}
	if v := strings.TrimSpace(derefStr(genSrv.Transport)); v != "" {
		srv.Transport = mcpregistry.Transport(v)
	}
	if v := strings.TrimSpace(derefStr(genSrv.RunsOn)); v != "" {
		srv.RunsOn = mcpregistry.Placement(v)
	}
	if v := strings.TrimSpace(derefStr(genSrv.Scope)); v != "" {
		srv.Scope = v
	}
	if v := strings.TrimSpace(derefStr(genSrv.Source)); v != "" {
		srv.Source = v
	}
	if v := strings.TrimSpace(derefStr(genSrv.Command)); v != "" {
		srv.Command = v
	}
	if v := strings.TrimSpace(derefStr(genSrv.Url)); v != "" {
		srv.URL = v
	}
	if genSrv.Enabled != nil {
		srv.Enabled = *genSrv.Enabled
	}
	if genSrv.Sampling != nil {
		srv.Sampling = *genSrv.Sampling
	}
	if genSrv.Version != nil {
		srv.Version = *genSrv.Version
	}
	return srv, nil
}

func genRoutineToSnapshot(r gen.Routine, accountID, botID string) (RoutineSnapshot, error) {
	id := strings.TrimSpace(derefStr(r.Id))
	if id == "" {
		return RoutineSnapshot{}, nil
	}
	var modelRaw json.RawMessage
	if r.Model != nil {
		encoded, err := json.Marshal(r.Model)
		if err != nil {
			return RoutineSnapshot{}, fmt.Errorf("companion: marshal routine %q model: %w", id, err)
		}
		modelRaw = encoded
	}
	enabled := true
	if r.Enabled != nil {
		enabled = *r.Enabled
	}
	rememberItems := false
	if r.RememberItems != nil {
		rememberItems = *r.RememberItems
	}
	var version int64
	if r.Version != nil {
		version = *r.Version
	}
	return RoutineSnapshot{
		Routine: fire.Routine{
			ID:            id,
			AccountID:     accountID,
			BotID:         firstNonEmpty(derefStr(r.BotId), botID),
			Name:          firstNonEmpty(derefStr(r.Name), id),
			Instruction:   derefStr(r.Instruction),
			Model:         modelRaw,
			Enabled:       enabled,
			RememberItems: rememberItems,
			Retry:         derefStr(r.Retry),
			Version:       version,
		},
	}, nil
}

var (
	wiredActivatorsMu sync.RWMutex
	wiredActivators   = make(map[*app.App]*Activator)
)

// FromApp returns the companion Activator wired onto a hugod App, or nil if
// hugod is not running in companion mode.
func FromApp(a *app.App) *Activator {
	if a == nil {
		return nil
	}
	wiredActivatorsMu.RLock()
	defer wiredActivatorsMu.RUnlock()
	return wiredActivators[a]
}

// Wire attaches companion enrollment and bot activation to hugod's composition
// root (cmd/hugod/wire.go).
//
// When hugod is not running as a companion (no HUGO_COMPANION_LINK env, no
// HUGO_DEVICE_KIND=companion, and no device.json with kind="companion"), Wire
// returns nil immediately so desktop/server daemons operate untouched.
//
// On companion first boot, Wire exchanges HUGO_COMPANION_LINK to register with
// kind="companion", starts tunnelclient.Wire(a) synchronously if no tunnel
// client was wired before linking, initializes the companion Activator with
// xai.RegistryFromApp(a) and the persistent eventlog.FromApp(a), registers the
// bot.activate and routine.fire command appliers on a.Appliers, and wires
// localapi SendMessage / CancelRun dispatch on a.Router() so activated
// companion bots execute conversations end-to-end.
func Wire(a *app.App) error {
	if a == nil || a.Secrets == nil {
		return nil
	}

	rawEnvLink := strings.TrimSpace(os.Getenv(EnvCompanionLink))
	_, envKindIsCompanion := normalizeCompanionDeviceKind(os.Getenv(EnvDeviceKind))
	existingMeta, hasExistingMeta := readCompanionDeviceFile(a.Config.DataDir)
	_, existingKindIsCompanion := normalizeCompanionDeviceKind(existingMeta.Kind)
	isCompanion := rawEnvLink != "" ||
		envKindIsCompanion ||
		(hasExistingMeta && existingKindIsCompanion)
	if !isCompanion {
		return nil
	}

	events := eventlog.FromApp(a)
	if events == nil {
		return errors.New("companion wire: persistent eventlog is not initialized on app")
	}

	ctx := context.Background()
	var linkRes LinkResult
	linker, err := NewLinker(LinkConfig{
		DataDir:   a.Config.DataDir,
		Secrets:   a.Secrets,
		Devices:   a.Repos.Devices,
		Env:       a.Config.Env,
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
		Logger:    a.Logger,
	})
	if err != nil {
		return fmt.Errorf("companion wire: init linker: %w", err)
	}
	res, err := linker.LinkIfNeeded(ctx)
	switch {
	case err == nil:
		linkRes = res
		// If tunnelclient.Wire ran before first-boot linking completed, wire
		// the outbound tunnel synchronously now that device keys, credential,
		// and device.json are persisted (never from a background goroutine).
		if tunnelclient.FromApp(a) == nil {
			if twErr := tunnelclient.Wire(a); twErr != nil {
				return fmt.Errorf("companion wire: start tunnel client: %w", twErr)
			}
		}
	case errors.Is(err, ErrNotConfigured), errors.Is(err, ErrMissingPrivateKey):
		// Non-configured or unredeemable container smoke/test stub links (such
		// as HUGO_COMPANION_LINK=comp_link_... without HUGO_CLOUD_URL or a
		// bound private_key) defer cleanly without crashing hugod or blocking
		// /healthz startup. Scrub raw link secrets from process env so child
		// processes never inherit them.
		_ = os.Unsetenv(EnvCompanionLink)
		_ = os.Unsetenv(EnvCompanionPrivateKey)
		normalizeLogger(a.Logger, a.Telemetry).InfoContext(ctx, LogEvent,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "link_deferred"),
			slog.String("op", "wire"),
			slog.String("device_kind", DeviceKind),
		)
	default:
		return fmt.Errorf("companion wire: %w", err)
	}

	cloudURL := firstNonEmpty(
		linkRes.CloudURL,
		existingMeta.CloudURL,
		sanitizeBaseURL(os.Getenv(EnvCloudURL)),
		sanitizeBaseURL(os.Getenv(EnvAPIURL)),
		sanitizeBaseURL(os.Getenv(EnvAPIBaseURL)),
		deriveCloudBaseFromTunnelURL(firstNonEmpty(linkRes.TunnelURL, existingMeta.TunnelURL, os.Getenv(EnvTunnelURL))),
	)

	var puller CloudStatePuller
	if cloudURL != "" {
		if hp, hpErr := NewHTTPCloudStatePullerWithEnv(cloudURL, a.Config.Env, a.Secrets, nil); hpErr == nil {
			puller = hp
		}
	}

	memDir := ""
	if strings.TrimSpace(a.Config.DataDir) != "" {
		memDir = filepath.Join(a.Config.DataDir, "memory")
	}

	xaiReg := xai.RegistryFromApp(a)
	rt := localapi.BuildAppRuntime(a, events)
	driverResolver := rt.DriverResolver
	if driverResolver == nil {
		driverResolver = companionWireDriverResolver(xaiReg, a.Config.Env, a.Clock)
	}

	act, err := NewActivator(ActivatorConfig{
		DeviceID:       firstNonEmpty(linkRes.DeviceID, existingMeta.DeviceID),
		DeviceName:     firstNonEmpty(linkRes.Name, existingMeta.Name),
		AccountID:      firstNonEmpty(linkRes.AccountID, existingMeta.AccountID),
		DataDir:        memDir,
		Puller:         puller,
		Store:          a.Store,
		Tx:             a.Tx,
		Repos:          a.Repos,
		Events:         events,
		Registry:       xaiReg,
		DriverResolver: driverResolver,
		Policy:         rt.Policy,
		Approvals:      rt.Approvals,
		Audit:          rt.Audit,
		BaseTools:      rt.RegisterBaseTools,
		Hydrator:       rt.Hydrator,
		Clock:          a.Clock,
		Telemetry:      a.Telemetry,
		Logger:         a.Logger,
	})
	if err != nil {
		return fmt.Errorf("companion wire: init activator: %w", err)
	}

	if a.Appliers != nil {
		if err := act.RegisterAppliers(a.Appliers); err != nil {
			_ = act.Close(ctx)
			return fmt.Errorf("companion wire: register appliers: %w", err)
		}
	}

	wiredActivatorsMu.Lock()
	wiredActivators[a] = act
	wiredActivatorsMu.Unlock()

	a.AddCloseHook(func(closeCtx context.Context) error {
		wiredActivatorsMu.Lock()
		delete(wiredActivators, a)
		wiredActivatorsMu.Unlock()
		return act.Close(closeCtx)
	})

	// Connect companion Activator to localapi SendMessage / CancelRun routes on
	// a.Router(). During app.New, a.Router() is built immediately after all
	// registrars finish and before the "inf.inf_hugod_skeleton" startup log; we
	// hook that boundary synchronously on app.New's own goroutine before any
	// tunnelclient background goroutine reads the router.
	if a.Router() != nil {
		mountCompanionLocalAPIRoutes(a, act)
	} else if a.Logger != nil {
		triggered := &atomic.Bool{}
		a.Logger = slog.New(&companionRouterReadyHandler{
			next:      a.Logger.Handler(),
			app:       a,
			triggered: triggered,
			onReady: func() {
				mountCompanionLocalAPIRoutes(a, act)
			},
		})
	}

	return nil
}

func companionWireDriverResolver(xaiReg *engregistry.Registry, env string, clk ports.Clock) loop.DriverResolver {
	var fakeReg *engregistry.Registry
	if !isProdEnv(env) {
		fr := engregistry.New(engregistry.WithClock(clk))
		if err := fr.RegisterDriver("fake", fake.New()); err == nil {
			fakeReg = fr
		}
	}
	if xaiReg == nil {
		if fakeReg != nil {
			return fakeReg.DriverForRole
		}
		return nil
	}
	return func(ctx context.Context, roles engregistry.ModelRoles, targetRole engregistry.RoleName) (ports.Driver, engregistry.ResolvedRole, error) {
		drv, resolved, err := xaiReg.DriverForRole(ctx, roles, targetRole)
		if err == nil {
			return drv, resolved, nil
		}
		if fakeReg != nil && errors.Is(err, engregistry.ErrEngineNotFound) {
			if fDrv, fResolved, fErr := fakeReg.DriverForRole(ctx, roles, targetRole); fErr == nil {
				return fDrv, fResolved, nil
			}
		}
		return nil, engregistry.ResolvedRole{}, err
	}
}

type companionRouterReadyHandler struct {
	next      slog.Handler
	app       *app.App
	triggered *atomic.Bool
	onReady   func()
}

func (h *companionRouterReadyHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if !h.triggered.Load() && level == slog.LevelInfo {
		return true
	}
	return h.next.Enabled(ctx, level)
}

func (h *companionRouterReadyHandler) Handle(ctx context.Context, r slog.Record) error {
	if !h.triggered.Load() && r.Message == "inf.inf_hugod_skeleton" && companionRecordHasAttr(r, "outcome", "initialized") {
		if h.triggered.CompareAndSwap(false, true) && h.app != nil && h.app.Router() != nil && h.onReady != nil {
			h.onReady()
		}
	}
	if !h.next.Enabled(ctx, r.Level) {
		return nil
	}
	return h.next.Handle(ctx, r)
}

func (h *companionRouterReadyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &companionRouterReadyHandler{
		next:      h.next.WithAttrs(attrs),
		app:       h.app,
		triggered: h.triggered,
		onReady:   h.onReady,
	}
}

func (h *companionRouterReadyHandler) WithGroup(name string) slog.Handler {
	return &companionRouterReadyHandler{
		next:      h.next.WithGroup(name),
		app:       h.app,
		triggered: h.triggered,
		onReady:   h.onReady,
	}
}

func companionRecordHasAttr(rec slog.Record, key, want string) bool {
	found := false
	rec.Attrs(func(a slog.Attr) bool {
		if a.Key == key && a.Value.Kind() == slog.KindString && a.Value.String() == want {
			found = true
			return false
		}
		return true
	})
	return found
}

func mountCompanionLocalAPIRoutes(a *app.App, act *Activator) {
	if a == nil || act == nil {
		return
	}
	r := a.Router()
	if r == nil {
		return
	}
	var planned map[gen.OperationKey]gen.PlannedOperation
	if a.Config.OpenAPISpec != nil {
		planned = gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
	}
	localSrv := localapi.FromApp(a)

	wrap := func(h http.Handler) http.Handler {
		if localSrv != nil {
			h = localSrv.IdempotencyMiddleware()(h)
			h = localSrv.IdentityMiddleware()(h)
		} else {
			h = localapi.IdentityMiddleware(localapi.DefaultAccountID, a.Logger)(h)
		}
		h = app.InstallTokenMiddleware(a.InstallToken(), a.Logger)(h)
		return h
	}

	sendKey := gen.OperationKey{Method: http.MethodPost, Path: "/api/v1/conversations/{conversationId}/messages"}
	if _, isPlanned := planned[sendKey]; !isPlanned {
		r.Method(http.MethodPost, sendKey.Path, wrap(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			handleCompanionSendMessageHTTP(w, req, a, localSrv, act)
		})))
	}

	cancelKey := gen.OperationKey{Method: http.MethodPost, Path: "/api/v1/runs/{runId}/cancel"}
	if _, isPlanned := planned[cancelKey]; !isPlanned {
		r.Method(http.MethodPost, cancelKey.Path, wrap(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			handleCompanionCancelRunHTTP(w, req, a, localSrv, act)
		})))
	}
}

func handleCompanionSendMessageHTTP(w http.ResponseWriter, r *http.Request, a *app.App, localSrv *localapi.Server, act *Activator) {
	convID := strings.TrimSpace(chi.URLParam(r, "conversationId"))
	var (
		ident localapi.Identity
		err   error
	)
	if localSrv != nil {
		ident, err = localSrv.Authorize(r.Context(), "conversation", "write")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
	} else {
		var ok bool
		ident, ok = localapi.IdentityFromContext(r.Context())
		if !ok || strings.TrimSpace(ident.AccountID) == "" {
			httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("missing caller identity"))
			return
		}
	}

	ctx := ports.WithAccount(r.Context(), ident.AccountID)
	conv, convErr := a.Repos.Conversations.Get(ctx, convID)
	if convErr != nil || !act.HasActiveBot(ident.AccountID, conv.BotID) {
		if localSrv != nil {
			localSrv.SendMessage(w, r, convID, gen.SendMessageParams{})
			return
		}
		if convErr != nil {
			httpx.FromError(w, r, convErr)
			return
		}
		httpx.FromError(w, r, ErrBotNotActivated)
		return
	}

	body, ok := decodeCompanionJSONBody(w, r, a.Config.MaxBodyBytes, false)
	if !ok {
		return
	}
	blocks, fieldErrs := parseCompanionMessageBlocks(body)
	if len(fieldErrs) > 0 {
		writeCompanionValidationError(w, r, fieldErrs)
		return
	}

	origin := "user"
	if rawOrigin, exists := body["origin"]; exists && rawOrigin != nil {
		o, okStr := rawOrigin.(string)
		if !okStr {
			writeCompanionValidationError(w, r, []httpx.FieldError{{Field: "/origin", Message: "origin must be a string"}})
			return
		}
		if trimmed := strings.TrimSpace(o); trimmed != "" {
			origin = trimmed
		}
	}

	parentRun := ""
	if rawParent, exists := body["parent_run"]; exists && rawParent != nil {
		p, okStr := rawParent.(string)
		if !okStr {
			writeCompanionValidationError(w, r, []httpx.FieldError{{Field: "/parent_run", Message: "parent_run must be a string"}})
			return
		}
		parentRun = strings.TrimSpace(p)
	}

	if selMode := extractCompanionSelectionRoutingMode(body); selMode != "" {
		ctx = context.WithValue(ctx, companionRoutingOverrideKey{}, selMode)
	}

	runID, userMsgID, enqErr := act.EnqueueConversationMessage(ctx, ident.AccountID, conv, blocks, origin, parentRun)
	if enqErr != nil {
		if errors.Is(enqErr, loop.ErrQueueClosed) {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, enqErr)
			return
		}
		httpx.FromError(w, r, enqErr)
		return
	}

	w.Header().Set(localapi.HeaderRunID, runID)
	w.Header().Set(localapi.HeaderMessageID, userMsgID)
	_ = (gen.SendMessage200JSONResponse{Body: companionConvRecordToGen(conv)}).VisitSendMessageResponse(w)
}

func handleCompanionCancelRunHTTP(w http.ResponseWriter, r *http.Request, a *app.App, localSrv *localapi.Server, act *Activator) {
	runID := strings.TrimSpace(chi.URLParam(r, "runId"))
	var (
		ident localapi.Identity
		err   error
	)
	if localSrv != nil {
		ident, err = localSrv.Authorize(r.Context(), "run", "write")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
	} else {
		var ok bool
		ident, ok = localapi.IdentityFromContext(r.Context())
		if !ok || strings.TrimSpace(ident.AccountID) == "" {
			httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("missing caller identity"))
			return
		}
	}

	if !act.HasActiveRun(runID) {
		if localSrv != nil {
			localSrv.CancelRun(w, r, runID, gen.CancelRunParams{})
			return
		}
		httpx.FromError(w, r, ports.ErrNotFound)
		return
	}

	body, ok := decodeCompanionJSONBody(w, r, a.Config.MaxBodyBytes, true)
	if !ok {
		return
	}
	reason := "cancelled_by_user"
	if rawReason, exists := body["reason"]; exists && rawReason != nil {
		rs, okStr := rawReason.(string)
		if !okStr {
			writeCompanionValidationError(w, r, []httpx.FieldError{{Field: "/reason", Message: "reason must be a string"}})
			return
		}
		if trimmed := strings.TrimSpace(rs); trimmed != "" {
			reason = trimmed
		}
	}

	ctx := ports.WithAccount(r.Context(), ident.AccountID)
	updated, cancelErr := act.CancelTrackedRun(ctx, ident.AccountID, runID, ident.Actor, reason)
	if cancelErr != nil {
		httpx.FromError(w, r, cancelErr)
		return
	}
	_ = (gen.CancelRun200JSONResponse{Body: companionRunRecordToGen(updated)}).VisitCancelRunResponse(w)
}

// EnqueueConversationMessage persists the incoming user message and queued run,
// appends message.created to the persistent event log, and dispatches the run
// asynchronously onto the activated companion bot's queue (hydrating memory,
// skills, host_offline tool wrappers, and the active lease fence).
func (a *Activator) EnqueueConversationMessage(
	ctx context.Context,
	accountID string,
	conv app.ConversationRecord,
	blocks []gen.EventMessageBlock,
	origin string,
	parentRun string,
) (runID string, userMsgID string, err error) {
	if a == nil {
		return "", "", fmt.Errorf("%w: companion activator is not initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID = strings.TrimSpace(accountID)
	botID := strings.TrimSpace(conv.BotID)
	if accountID == "" || botID == "" || strings.TrimSpace(conv.ID) == "" {
		return "", "", fmt.Errorf("%w: account_id, bot_id, and conversation_id are required", ports.ErrInvalidInput)
	}

	entry, ok := a.getActiveBot(accountID, botID)
	if !ok {
		return "", "", ErrBotNotActivated
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	if strings.TrimSpace(origin) == "" {
		origin = "user"
	}
	now := a.clock.Now().UTC()
	userMsgID = storedevices.NewULID(now)
	runID = storedevices.NewULID(now)

	blocksBytes, err := json.Marshal(blocks)
	if err != nil {
		return "", "", fmt.Errorf("companion: encode user message blocks: %w", err)
	}
	userMsg := app.MessageRecord{
		ID:             userMsgID,
		AccountID:      accountID,
		ConversationID: conv.ID,
		Role:           string(ports.RoleUser),
		BlocksJSON:     string(blocksBytes),
		RunID:          runID,
		CreatedAt:      now,
	}
	runRec := app.RunRecord{
		ID:             runID,
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: conv.ID,
		Origin:         origin,
		ParentRun:      strings.TrimSpace(parentRun),
		Status:         string(loop.StatusQueued),
		Fence:          entry.fence,
		StartedAt:      now,
	}

	var history []ports.Message
	if err := a.inTx(acctCtx, func(txCtx context.Context) error {
		if a.repos.Messages != nil {
			if putErr := a.repos.Messages.Put(txCtx, userMsg); putErr != nil {
				return putErr
			}
		}
		if a.repos.Runs != nil {
			if putErr := a.repos.Runs.Put(txCtx, runRec); putErr != nil {
				return putErr
			}
		}
		var histErr error
		history, histErr = a.loadConversationHistory(txCtx, conv.ID)
		return histErr
	}); err != nil {
		return "", "", err
	}

	if a.eventSink != nil {
		fenceVal := entry.fence
		if _, evErr := a.eventSink.Append(acctCtx, eventlog.AppendRequest{
			Event: gen.MessageCreatedEvent{
				ID:             userMsgID,
				Role:           string(ports.RoleUser),
				Blocks:         blocks,
				ConversationID: conv.ID,
				CreatedAt:      now.Format(time.RFC3339Nano),
				RunID:          runID,
			},
			BotID:          botID,
			ConversationID: conv.ID,
			RunID:          runID,
			Fence:          &fenceVal,
			At:             now,
		}); evErr != nil {
			a.finalizeCompanionRunFallback(acctCtx, runRec, loop.StatusFailed, nil, nil, false)
			return "", "", evErr
		}
	}

	botRec := entry.bot
	if a.repos.Bots != nil {
		if latest, getErr := a.repos.Bots.Get(acctCtx, botID); getErr == nil {
			botRec = latest
		}
	}
	fenceCopy := entry.fence
	parsedModels := parseBotModels(botRec.ModelsJSON, a.defaultModelRef)
	compIdentity := a.buildCompanionRunIdentity(accountID, botRec, parsedModels, now, "companion")
	if overrideMode, _ := ctx.Value(companionRoutingOverrideKey{}).(string); overrideMode != "" {
		compIdentity.RoutingMode = overrideMode
	}
	runReq := &loop.Run{
		ID:             runID,
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: conv.ID,
		ParentRunID:    strings.TrimSpace(parentRun),
		Origin:         origin,
		PolicyMode:     resolvePolicyMode(botRec.ApprovalMode),
		Models:         parsedModels,
		Identity:       compIdentity,
		Soul:           botRec.Instructions,
		MemoryOn:       botRec.MemoryOn,
		History:        history,
		MaxSteps:       a.maxSteps,
		Fence:          &fenceCopy,
	}
	if entry.skills != nil && entry.skills.Len() > 0 {
		runReq.Skills = entry.skills.Summaries()
	}
	if a.hydrator != nil {
		snap, hErr := a.hydrator.Hydrate(acctCtx, runReq, hydrate.Options{ConversationID: conv.ID})
		if hErr != nil {
			a.finalizeCompanionRunFallback(acctCtx, runRec, loop.StatusFailed, nil, nil, false)
			return "", "", fmt.Errorf("companion: hydrate run snapshot: %w", hErr)
		}
		localapi.ApplyRuntimeContext(runReq, snap, a.clock)
	}
	if a.memToolset != nil {
		if err := a.memToolset.ApplyToRun(acctCtx, entry.tools, runReq); err != nil {
			a.finalizeCompanionRunFallback(acctCtx, runRec, loop.StatusFailed, nil, nil, false)
			return "", "", fmt.Errorf("companion: hydrate run memory: %w", err)
		}
	}

	if _, _, enqErr := a.enqueueTrackedRun(acctCtx, entry, runReq, runRec); enqErr != nil {
		return "", "", enqErr
	}

	a.logOutcome(acctCtx, accountID, botID, runID, "run_enqueued", "send_message", entry.fence)
	return runID, userMsgID, nil
}

type companionRoutingOverrideKey struct{}

func extractCompanionSelectionRoutingMode(body map[string]any) string {
	for _, key := range []string{"selection_pin", "selection"} {
		raw, ok := body[key].(map[string]any)
		if !ok || raw == nil {
			continue
		}
		str := func(k string) string {
			v, _ := raw[k].(string)
			return strings.TrimSpace(v)
		}
		if mode := interpolate.RoutingModeFromSelection(
			str("selection_mode"),
			str("mode"),
			str("reasoning_effort"),
			firstNonEmpty(str("resolved_model"), str("model_ref"), str("model")),
		); mode != "" {
			return mode
		}
	}
	return ""
}

func (a *Activator) buildCompanionRunIdentity(
	accountID string,
	bot app.BotRecord,
	models engregistry.ModelRoles,
	now time.Time,
	scenario string,
) *interpolate.Identity {
	compName := strings.TrimSpace(a.deviceName)
	if compName == "" {
		compName = "Companion"
	}
	modelID := strings.TrimSpace(models.Main.Model)
	if modelID != "" && strings.TrimSpace(models.Main.Engine) != "" {
		modelID = strings.TrimSpace(models.Main.Engine) + "/" + modelID
	}
	id := interpolate.Identity{
		BotID:         bot.ID,
		Name:          strings.TrimSpace(bot.Name),
		DisplayName:   interpolate.ResolveDisplayName("", bot.Name, ""),
		AccountID:     accountID,
		PlatformName:  interpolate.DefaultPlatformName,
		CompanionName: compName,
		CompanionKind: "companion",
		RoutingMode:   interpolate.ParseRoutingFromModelsJSON(bot.ModelsJSON, models.Main.Effort, modelID),
		Model:         modelID,
		Scenario:      scenario,
	}.WithClock(now, "").Normalized()
	return &id
}

func (a *Activator) enqueueTrackedRun(
	acctCtx context.Context,
	entry *activeBotEntry,
	runReq *loop.Run,
	runRec app.RunRecord,
) (*loop.RunHandle, <-chan struct{}, error) {
	a.mu.RLock()
	if a.closed {
		a.mu.RUnlock()
		a.finalizeCompanionRunFallback(acctCtx, runRec, loop.StatusFailed, nil, nil, false)
		return nil, nil, loop.ErrQueueClosed
	}
	handle, enqErr := entry.queue.Enqueue(acctCtx, runReq)
	if enqErr != nil {
		a.mu.RUnlock()
		a.finalizeCompanionRunFallback(acctCtx, runRec, loop.StatusFailed, nil, nil, false)
		return nil, nil, enqErr
	}
	doneCh := make(chan struct{})
	a.handlesMu.Lock()
	a.handles[runRec.ID] = trackedCompanionRun{
		accountID: runRec.AccountID,
		botID:     runRec.BotID,
		entry:     entry,
		handle:    handle,
		done:      doneCh,
	}
	a.handlesMu.Unlock()
	a.bgWG.Add(1)
	a.mu.RUnlock()

	go func() {
		defer a.bgWG.Done()
		defer close(doneCh)
		defer func() {
			a.handlesMu.Lock()
			delete(a.handles, runRec.ID)
			a.handlesMu.Unlock()
		}()

		runRes, runErr := handle.Wait(context.Background())
		finalStatus := loop.StatusDone
		if runRes != nil && runRes.Status != "" {
			finalStatus = runRes.Status
		} else if runErr != nil {
			if errors.Is(runErr, loop.ErrRunCancelled) || errors.Is(runErr, context.Canceled) {
				finalStatus = loop.StatusCancelled
			} else {
				finalStatus = loop.StatusFailed
			}
		}
		var finalMsg *ports.Message
		var usage *ports.TokenUsage
		if runRes != nil {
			finalMsg = runRes.FinalMessage
			if runRes.Usage.InputTokens != 0 || runRes.Usage.OutputTokens != 0 || runRes.Usage.TotalTokens != 0 {
				u := runRes.Usage
				usage = &u
			}
		}
		bgCtx := ports.WithAccount(context.Background(), runRec.AccountID)
		a.finalizeCompanionRunFallback(bgCtx, runRec, finalStatus, finalMsg, usage, finalStatus == loop.StatusCancelled)
	}()

	return handle, doneCh, nil
}

// CancelTrackedRun cancels an active companion-dispatched run and persists the
// cancelled RunRecord and run.cancelled event strictly once-only per runID.
func (a *Activator) CancelTrackedRun(ctx context.Context, accountID, runID, actor, reason string) (app.RunRecord, error) {
	acctCtx := ports.WithAccount(ctx, accountID)
	rec, err := a.repos.Runs.Get(acctCtx, runID)
	if err != nil {
		return app.RunRecord{}, err
	}
	curStatus := loop.RunStatus(rec.Status)
	if curStatus == loop.StatusCancelled {
		return rec, nil
	}
	if curStatus.IsTerminal() {
		return app.RunRecord{}, fmt.Errorf("%w: run is already in terminal state %q", ports.ErrConflict, curStatus)
	}

	a.handlesMu.Lock()
	tracked, ok := a.handles[runID]
	a.handlesMu.Unlock()
	if !ok || tracked.entry == nil || tracked.entry.queue == nil || tracked.accountID != accountID {
		latest, getErr := a.repos.Runs.Get(acctCtx, runID)
		if getErr != nil {
			return app.RunRecord{}, getErr
		}
		switch st := loop.RunStatus(latest.Status); {
		case st == loop.StatusCancelled:
			return latest, nil
		case st.IsTerminal():
			return app.RunRecord{}, fmt.Errorf("%w: run is already in terminal state %q", ports.ErrConflict, st)
		default:
			return app.RunRecord{}, ports.ErrNotFound
		}
	}

	tracked.entry.queue.Cancel(runID)
	waitTimeout := a.cancelWaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = DefaultCancelWaitTimeout
	}
	waitCtx, cancel := context.WithTimeout(acctCtx, waitTimeout)
	defer cancel()
	if tracked.done != nil {
		select {
		case <-tracked.done:
		case <-waitCtx.Done():
		}
	} else if tracked.handle != nil {
		_, _ = tracked.handle.Wait(waitCtx)
	}

	unlock := a.lockRun(runID)
	ready, existing, claimed := a.claimRunTerminal(runID, loop.StatusCancelled)
	if !claimed {
		unlock()
		if existing != nil && existing.ready != nil {
			select {
			case <-existing.ready:
			case <-acctCtx.Done():
			}
		}
		updated, getErr := a.repos.Runs.Get(acctCtx, runID)
		if getErr != nil {
			return app.RunRecord{}, getErr
		}
		existingStatus := a.getRunTerminalStatus(runID)
		if existingStatus == loop.StatusCancelled || loop.RunStatus(updated.Status) == loop.StatusCancelled {
			return updated, nil
		}
		statusLabel := updated.Status
		if existingStatus != "" {
			statusLabel = string(existingStatus)
		}
		return app.RunRecord{}, fmt.Errorf("%w: run completed as %q before cancellation took effect", ports.ErrConflict, statusLabel)
	}
	defer unlock()

	updated, err := a.repos.Runs.Get(acctCtx, runID)
	if err != nil {
		a.unclaimRunTerminal(runID, ready)
		return app.RunRecord{}, err
	}
	if st := loop.RunStatus(updated.Status); st != loop.StatusCancelled && st.IsTerminal() {
		a.setRunTerminalStatus(runID, st)
		close(ready)
		return app.RunRecord{}, fmt.Errorf("%w: run completed as %q before cancellation took effect", ports.ErrConflict, updated.Status)
	}

	now := a.clock.Now().UTC()
	updated.Status = string(loop.StatusCancelled)
	if updated.EndedAt == nil {
		updated.EndedAt = &now
	}
	if putErr := a.repos.Runs.Put(acctCtx, updated); putErr != nil {
		a.unclaimRunTerminal(runID, ready)
		return app.RunRecord{}, putErr
	}
	if a.eventSink != nil {
		fenceVal := updated.Fence
		appendCtx, appendCancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(acctCtx), accountID), defaultPersistTimeout)
		_, _ = a.eventSink.Append(appendCtx, eventlog.AppendRequest{
			Event: gen.RunCancelledEvent{
				RunID:       updated.ID,
				Status:      string(loop.StatusCancelled),
				CancelledBy: actor,
				EndedAt:     now.Format(time.RFC3339Nano),
				Reason:      reason,
			},
			BotID:          updated.BotID,
			ConversationID: updated.ConversationID,
			RunID:          updated.ID,
			Fence:          &fenceVal,
			At:             now,
		})
		appendCancel()
	}
	close(ready)
	return updated, nil
}

// companionPersistingEventSink mirrors run lifecycle transitions and assistant
// messages into SQLite synchronously BEFORE publishing events to the underlying
// event sink / SSE fan-out hub, rolls back uncommitted SQLite mirrors on sink
// rejection (e.g. stale fence or cancelled context), and enforces strictly
// once-only terminal state transitions and complete post-terminal suppression
// per runID so a timed-out CancelTrackedRun and a slow-unwinding loop.Runner
// never emit post-terminal events or clobber SQLite status.
type companionPersistingEventSink struct {
	activator *Activator
	inner     loop.EventSink
}

type nonTerminalMirrorUndo struct {
	insertedMsgID string
	previousMsg   *app.MessageRecord
	previousRun   *app.RunRecord
}

func (s *companionPersistingEventSink) Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	if s == nil || s.inner == nil {
		return gen.EventEnvelope{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	act := s.activator
	if act == nil {
		return s.inner.Append(ctx, req)
	}
	accountID, _ := ports.AccountFromContext(ctx)
	if strings.TrimSpace(accountID) == "" {
		accountID = act.accountID
	}
	now := req.At
	if now.IsZero() {
		now = act.clock.Now().UTC()
	}

	// Terminal run events acquire the per-run lock and once-only finalization
	// lock for runID, commit final status + UsageJSON + EndedAt to SQLite BEFORE
	// forwarding to s.inner, and suppress both SQLite overwrite and duplicate
	// event emission when runID has already reached a terminal state (e.g.
	// CancelTrackedRun timeout).
	if termRunID, termStatus, termUsage, termEnded, isTerm := extractTerminalRunEvent(req, now); isTerm {
		if termRunID == "" {
			return s.inner.Append(ctx, req)
		}
		unlock := act.lockRun(termRunID)
		defer unlock()

		ready, _, claimed := act.claimRunTerminal(termRunID, termStatus)
		if !claimed {
			return gen.EventEnvelope{}, nil
		}
		defer close(ready)

		if accountID != "" {
			act.updateRunTransition(ctx, accountID, termRunID, termStatus, termUsage, &termEnded)
		}
		env, err := s.inner.Append(ctx, req)
		if err != nil {
			reconciled := loop.StatusFailed
			if errors.Is(err, eventlog.ErrStaleFence) {
				reconciled = loop.StatusInterrupted
			} else if termStatus != loop.StatusDone {
				reconciled = termStatus
			}
			act.setRunTerminalStatus(termRunID, reconciled)
			if accountID != "" {
				act.forceRunTerminalTransition(ctx, accountID, termRunID, reconciled, termUsage, &termEnded)
			}
		}
		return env, err
	}

	// Check caller context cancellation BEFORE post-terminal suppression or
	// SQLite mirroring so an unwinding loop.Runner with a cancelled run ctx
	// always receives ctx.Err() (halting appendEventOrFail before tool dispatch
	// and preventing a suppressed MessageCreatedEvent from falling through to
	// StatusDone).
	if err := ctx.Err(); err != nil {
		return gen.EventEnvelope{}, err
	}

	// Serialize run-scoped non-terminal events against terminal claims and
	// suppress EVERY run-scoped non-terminal event (run.started, run.delta,
	// message.created, tool.started, tool.finished, approval.*, question.*,
	// audit.appended, etc.) emitted by a slow-unwinding runner after runID has
	// already been finalized.
	if suppressedRunID, canSuppress := extractSuppressibleNonTerminalRunID(req); canSuppress && suppressedRunID != "" {
		unlock := act.lockRun(suppressedRunID)
		defer unlock()
		if err := ctx.Err(); err != nil {
			return gen.EventEnvelope{}, err
		}
		if act.isRunFinalized(suppressedRunID) {
			return gen.EventEnvelope{}, nil
		}
	}

	var undo nonTerminalMirrorUndo
	if accountID != "" {
		undo = s.mirrorNonTerminalBeforePublish(ctx, accountID, req, now)
	}
	env, err := s.inner.Append(ctx, req)
	if err != nil && accountID != "" {
		act.rollbackNonTerminalMirror(ctx, accountID, undo)
	}
	return env, err
}

func (s *companionPersistingEventSink) mirrorNonTerminalBeforePublish(
	ctx context.Context,
	accountID string,
	req eventlog.AppendRequest,
	now time.Time,
) nonTerminalMirrorUndo {
	act := s.activator
	var undo nonTerminalMirrorUndo
	switch ev := req.Event.(type) {
	case gen.RunStartedEvent:
		if runID := firstNonEmpty(ev.RunID, req.RunID); runID != "" {
			undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusRunning, nil, nil)
		}
	case *gen.RunStartedEvent:
		if ev != nil {
			if runID := firstNonEmpty(ev.RunID, req.RunID); runID != "" {
				undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusRunning, nil, nil)
			}
		}
	case gen.ApprovalRequestedEvent:
		if runID := strings.TrimSpace(req.RunID); runID != "" {
			undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusWaitingApproval, nil, nil)
		}
	case *gen.ApprovalRequestedEvent:
		if ev != nil {
			if runID := strings.TrimSpace(req.RunID); runID != "" {
				undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusWaitingApproval, nil, nil)
			}
		}
	case gen.QuestionAskedEvent:
		if runID := strings.TrimSpace(req.RunID); runID != "" {
			undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusWaitingUser, nil, nil)
		}
	case *gen.QuestionAskedEvent:
		if ev != nil {
			if runID := strings.TrimSpace(req.RunID); runID != "" {
				undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusWaitingUser, nil, nil)
			}
		}
	case gen.ApprovalAnsweredEvent:
		if runID := strings.TrimSpace(req.RunID); runID != "" {
			undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusRunning, nil, nil)
		}
	case *gen.ApprovalAnsweredEvent:
		if ev != nil {
			if runID := strings.TrimSpace(req.RunID); runID != "" {
				undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusRunning, nil, nil)
			}
		}
	case gen.QuestionAnsweredEvent:
		if runID := strings.TrimSpace(req.RunID); runID != "" {
			undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusRunning, nil, nil)
		}
	case *gen.QuestionAnsweredEvent:
		if ev != nil {
			if runID := strings.TrimSpace(req.RunID); runID != "" {
				undo.previousRun = act.updateRunTransition(ctx, accountID, runID, loop.StatusRunning, nil, nil)
			}
		}
	case gen.MessageCreatedEvent:
		undo.insertedMsgID, undo.previousMsg = act.persistEventMessage(ctx, accountID, req, ev, now)
	case *gen.MessageCreatedEvent:
		if ev != nil {
			undo.insertedMsgID, undo.previousMsg = act.persistEventMessage(ctx, accountID, req, *ev, now)
		}
	}
	return undo
}

func extractTerminalRunEvent(req eventlog.AppendRequest, fallback time.Time) (
	runID string,
	status loop.RunStatus,
	usage *ports.TokenUsage,
	endedAt time.Time,
	ok bool,
) {
	switch ev := req.Event.(type) {
	case gen.RunFinishedEvent:
		return firstNonEmpty(ev.RunID, req.RunID), loop.StatusDone, companionEventUsageToPorts(&ev.Usage), parseCompanionEventTimeOr(ev.EndedAt, fallback), true
	case *gen.RunFinishedEvent:
		if ev != nil {
			return firstNonEmpty(ev.RunID, req.RunID), loop.StatusDone, companionEventUsageToPorts(&ev.Usage), parseCompanionEventTimeOr(ev.EndedAt, fallback), true
		}
	case gen.RunFailedEvent:
		return firstNonEmpty(ev.RunID, req.RunID), loop.StatusFailed, companionEventUsageToPorts(ev.Usage), parseCompanionEventTimeOr(ev.EndedAt, fallback), true
	case *gen.RunFailedEvent:
		if ev != nil {
			return firstNonEmpty(ev.RunID, req.RunID), loop.StatusFailed, companionEventUsageToPorts(ev.Usage), parseCompanionEventTimeOr(ev.EndedAt, fallback), true
		}
	case gen.RunCancelledEvent:
		return firstNonEmpty(ev.RunID, req.RunID), loop.StatusCancelled, companionEventUsageToPorts(ev.Usage), parseCompanionEventTimeOr(ev.EndedAt, fallback), true
	case *gen.RunCancelledEvent:
		if ev != nil {
			return firstNonEmpty(ev.RunID, req.RunID), loop.StatusCancelled, companionEventUsageToPorts(ev.Usage), parseCompanionEventTimeOr(ev.EndedAt, fallback), true
		}
	case gen.RunInterruptedEvent:
		return firstNonEmpty(ev.RunID, req.RunID), loop.StatusInterrupted, companionEventUsageToPorts(ev.Usage), parseCompanionEventTimeOr(ev.EndedAt, fallback), true
	case *gen.RunInterruptedEvent:
		if ev != nil {
			return firstNonEmpty(ev.RunID, req.RunID), loop.StatusInterrupted, companionEventUsageToPorts(ev.Usage), parseCompanionEventTimeOr(ev.EndedAt, fallback), true
		}
	}
	return "", "", nil, time.Time{}, false
}

func extractSuppressibleNonTerminalRunID(req eventlog.AppendRequest) (string, bool) {
	switch ev := req.Event.(type) {
	case gen.RunStartedEvent:
		id := firstNonEmpty(ev.RunID, req.RunID)
		return id, id != ""
	case *gen.RunStartedEvent:
		if ev != nil {
			id := firstNonEmpty(ev.RunID, req.RunID)
			return id, id != ""
		}
	case gen.RunDeltaEvent:
		id := firstNonEmpty(ev.RunID, req.RunID)
		return id, id != ""
	case *gen.RunDeltaEvent:
		if ev != nil {
			id := firstNonEmpty(ev.RunID, req.RunID)
			return id, id != ""
		}
	case gen.MessageCreatedEvent:
		id := firstNonEmpty(ev.RunID, req.RunID)
		return id, id != ""
	case *gen.MessageCreatedEvent:
		if ev != nil {
			id := firstNonEmpty(ev.RunID, req.RunID)
			return id, id != ""
		}
	}
	if id := strings.TrimSpace(req.RunID); id != "" {
		return id, true
	}
	return "", false
}

func (a *Activator) lockRun(runID string) func() {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return func() {}
	}
	a.runLocksMu.Lock()
	if a.runLocks == nil {
		a.runLocks = make(map[string]*runLockEntry)
	}
	e, ok := a.runLocks[runID]
	if !ok {
		e = &runLockEntry{}
		a.runLocks[runID] = e
	}
	e.refs++
	a.runLocksMu.Unlock()

	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		a.runLocksMu.Lock()
		e.refs--
		if e.refs == 0 && a.runLocks[runID] == e {
			delete(a.runLocks, runID)
		}
		a.runLocksMu.Unlock()
	}
}

func (a *Activator) claimRunTerminal(runID string, status loop.RunStatus) (ready chan struct{}, existing *finalizedRunEntry, claimed bool) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		ch := make(chan struct{})
		return ch, nil, true
	}
	a.finalizedMu.Lock()
	defer a.finalizedMu.Unlock()
	if prev, exists := a.finalized[runID]; exists {
		return nil, prev, false
	}
	ch := make(chan struct{})
	a.finalized[runID] = &finalizedRunEntry{status: status, ready: ch}
	a.finalizedOrder = append(a.finalizedOrder, runID)
	for len(a.finalizedOrder) > maxFinalizedRunCache {
		oldest := a.finalizedOrder[0]
		a.finalizedOrder = a.finalizedOrder[1:]
		if oldest == runID {
			continue
		}
		delete(a.finalized, oldest)
	}
	return ch, nil, true
}

func (a *Activator) unclaimRunTerminal(runID string, ready chan struct{}) {
	runID = strings.TrimSpace(runID)
	a.finalizedMu.Lock()
	if cur, ok := a.finalized[runID]; ok && cur.ready == ready {
		delete(a.finalized, runID)
	}
	a.finalizedMu.Unlock()
	if ready != nil {
		close(ready)
	}
}

func (a *Activator) setRunTerminalStatus(runID string, status loop.RunStatus) {
	runID = strings.TrimSpace(runID)
	a.finalizedMu.Lock()
	if cur, ok := a.finalized[runID]; ok {
		cur.status = status
	}
	a.finalizedMu.Unlock()
}

func (a *Activator) getRunTerminalStatus(runID string) loop.RunStatus {
	runID = strings.TrimSpace(runID)
	a.finalizedMu.Lock()
	defer a.finalizedMu.Unlock()
	if cur, ok := a.finalized[runID]; ok {
		return cur.status
	}
	return ""
}

func (a *Activator) isRunFinalized(runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false
	}
	a.finalizedMu.Lock()
	_, ok := a.finalized[runID]
	a.finalizedMu.Unlock()
	return ok
}

func (a *Activator) persistEventMessage(
	ctx context.Context,
	accountID string,
	req eventlog.AppendRequest,
	ev gen.MessageCreatedEvent,
	fallback time.Time,
) (insertedID string, previous *app.MessageRecord) {
	if a.repos.Messages == nil {
		return "", nil
	}
	if !strings.EqualFold(ev.Role, string(ports.RoleAssistant)) {
		return "", nil
	}
	convID := firstNonEmpty(ev.ConversationID, req.ConversationID)
	runID := firstNonEmpty(ev.RunID, req.RunID)
	msgID := strings.TrimSpace(ev.ID)
	if convID == "" || msgID == "" {
		return "", nil
	}
	blocksJSON, err := json.Marshal(ev.Blocks)
	if err != nil {
		return "", nil
	}
	persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultPersistTimeout)
	defer cancel()

	existing, getErr := a.repos.Messages.Get(persistCtx, msgID)
	existed := getErr == nil
	if getErr != nil && !errors.Is(getErr, ports.ErrNotFound) {
		return "", nil
	}

	if putErr := a.repos.Messages.Put(persistCtx, app.MessageRecord{
		ID:             msgID,
		AccountID:      accountID,
		ConversationID: convID,
		Role:           string(ports.RoleAssistant),
		BlocksJSON:     string(blocksJSON),
		RunID:          runID,
		CreatedAt:      parseCompanionEventTimeOr(ev.CreatedAt, fallback),
	}); putErr != nil {
		return "", nil
	}
	if existed {
		cp := existing
		return "", &cp
	}
	return msgID, nil
}

func (a *Activator) rollbackNonTerminalMirror(ctx context.Context, accountID string, undo nonTerminalMirrorUndo) {
	if undo.insertedMsgID == "" && undo.previousMsg == nil && undo.previousRun == nil {
		return
	}
	rbCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultPersistTimeout)
	defer cancel()
	if undo.insertedMsgID != "" && a.repos.Messages != nil {
		_ = a.repos.Messages.Delete(rbCtx, undo.insertedMsgID)
	} else if undo.previousMsg != nil && a.repos.Messages != nil {
		_ = a.repos.Messages.Put(rbCtx, *undo.previousMsg)
	}
	if undo.previousRun != nil && a.repos.Runs != nil {
		cur, err := a.repos.Runs.Get(rbCtx, undo.previousRun.ID)
		if err == nil && !loop.RunStatus(cur.Status).IsTerminal() {
			_ = a.repos.Runs.Put(rbCtx, *undo.previousRun)
		}
	}
}

func (a *Activator) updateRunTransition(
	ctx context.Context,
	accountID, runID string,
	status loop.RunStatus,
	usage *ports.TokenUsage,
	endedAt *time.Time,
) *app.RunRecord {
	if a.repos.Runs == nil || strings.TrimSpace(runID) == "" {
		return nil
	}
	persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultPersistTimeout)
	defer cancel()

	rec, err := a.repos.Runs.Get(persistCtx, runID)
	if err != nil {
		return nil
	}
	// Never roll back or overwrite a run that has already reached a terminal state.
	if loop.RunStatus(rec.Status).IsTerminal() {
		return nil
	}
	prev := rec
	rec.Status = string(status)
	if usage != nil {
		if b, mErr := json.Marshal(usage); mErr == nil {
			rec.UsageJSON = string(b)
		}
	}
	if endedAt != nil && rec.EndedAt == nil {
		t := endedAt.UTC()
		rec.EndedAt = &t
	}
	if putErr := a.repos.Runs.Put(persistCtx, rec); putErr != nil {
		return nil
	}
	return &prev
}

func (a *Activator) forceRunTerminalTransition(
	ctx context.Context,
	accountID, runID string,
	status loop.RunStatus,
	usage *ports.TokenUsage,
	endedAt *time.Time,
) {
	if a.repos.Runs == nil || strings.TrimSpace(runID) == "" {
		return
	}
	persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultPersistTimeout)
	defer cancel()

	rec, err := a.repos.Runs.Get(persistCtx, runID)
	if err != nil {
		return
	}
	rec.Status = string(status)
	if usage != nil {
		if b, mErr := json.Marshal(usage); mErr == nil {
			rec.UsageJSON = string(b)
		}
	}
	if endedAt != nil && rec.EndedAt == nil {
		t := endedAt.UTC()
		rec.EndedAt = &t
	}
	_ = a.repos.Runs.Put(persistCtx, rec)
}

func (a *Activator) persistAssistantMessageIfAbsent(ctx context.Context, runRec app.RunRecord, finalMsg *ports.Message) {
	if finalMsg == nil || a.repos.Messages == nil {
		return
	}
	persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), runRec.AccountID), defaultPersistTimeout)
	defer cancel()

	page, err := a.repos.Messages.List(persistCtx, ports.ListOpts{
		Limit:  200,
		Filter: map[string]string{"conversation_id": runRec.ConversationID},
	})
	if err == nil {
		for _, m := range page.Items {
			if m.RunID == runRec.ID && strings.EqualFold(m.Role, string(ports.RoleAssistant)) {
				return
			}
		}
	}
	asstBlocks, marshalErr := json.Marshal(portBlocksToEventBlocks(finalMsg.Blocks))
	if marshalErr != nil {
		return
	}
	now := a.clock.Now().UTC()
	_ = a.repos.Messages.Put(persistCtx, app.MessageRecord{
		ID:             storedevices.NewULID(now),
		AccountID:      runRec.AccountID,
		ConversationID: runRec.ConversationID,
		Role:           string(ports.RoleAssistant),
		BlocksJSON:     string(asstBlocks),
		RunID:          runRec.ID,
		CreatedAt:      now,
	})
}

func (a *Activator) finalizeCompanionRunFallback(
	ctx context.Context,
	runRec app.RunRecord,
	finalStatus loop.RunStatus,
	finalMsg *ports.Message,
	usage *ports.TokenUsage,
	emitCancelledEvent bool,
) {
	unlock := a.lockRun(runRec.ID)
	defer unlock()

	ready, _, claimed := a.claimRunTerminal(runRec.ID, finalStatus)
	if !claimed {
		return
	}
	defer close(ready)

	if finalMsg != nil && finalStatus == loop.StatusDone {
		a.persistAssistantMessageIfAbsent(ctx, runRec, finalMsg)
	}
	endedAt := a.clock.Now().UTC()
	a.updateRunTransition(ctx, runRec.AccountID, runRec.ID, finalStatus, usage, &endedAt)
	if emitCancelledEvent && finalStatus == loop.StatusCancelled && a.eventSink != nil {
		fenceVal := runRec.Fence
		_, _ = a.eventSink.Append(ports.WithAccount(context.WithoutCancel(ctx), runRec.AccountID), eventlog.AppendRequest{
			Event: gen.RunCancelledEvent{
				RunID:   runRec.ID,
				Status:  string(loop.StatusCancelled),
				EndedAt: endedAt.Format(time.RFC3339Nano),
				Reason:  "cancelled",
			},
			BotID:          runRec.BotID,
			ConversationID: runRec.ConversationID,
			RunID:          runRec.ID,
			Fence:          &fenceVal,
			At:             endedAt,
		})
	}
}

func companionEventUsageToPorts(u *gen.EventRunUsage) *ports.TokenUsage {
	if u == nil {
		return nil
	}
	tu := ports.TokenUsage{
		InputTokens:  int(u.InputTokens),
		OutputTokens: int(u.OutputTokens),
		TotalTokens:  int(u.InputTokens + u.OutputTokens),
	}
	if u.CacheReadTokens != nil {
		tu.CacheReadTokens = int(*u.CacheReadTokens)
	}
	if u.CacheWriteTokens != nil {
		tu.CacheWriteTokens = int(*u.CacheWriteTokens)
	}
	if tu.InputTokens == 0 && tu.OutputTokens == 0 && tu.TotalTokens == 0 {
		return nil
	}
	return &tu
}

func parseCompanionEventTimeOr(raw string, fallback time.Time) time.Time {
	if s := strings.TrimSpace(raw); s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC()
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC()
		}
	}
	return fallback.UTC()
}

func writeCompanionValidationError(w http.ResponseWriter, r *http.Request, errs []httpx.FieldError) {
	detail := "validation failed"
	pointer := ""
	if len(errs) > 0 {
		pointer = errs[0].Field
		if errs[0].Message != "" {
			detail = errs[0].Message
		}
	}
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusUnprocessableEntity),
		Status:  http.StatusUnprocessableEntity,
		Code:    httpx.CodeValidationFailed,
		Detail:  detail,
		Pointer: pointer,
		TraceID: httpx.TraceIDFromContext(r.Context()),
	})
}

func decodeCompanionJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, allowEmpty bool) (map[string]any, bool) {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return nil, false
	}
	if int64(len(raw)) > maxBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds size limit"))
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		if allowEmpty {
			return map[string]any{}, true
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil || out == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return nil, false
	}
	return out, true
}

func parseCompanionMessageBlocks(body map[string]any) ([]gen.EventMessageBlock, []httpx.FieldError) {
	if rawBlocks, exists := body["blocks"]; exists && rawBlocks != nil {
		arr, ok := rawBlocks.([]any)
		if !ok {
			return nil, []httpx.FieldError{{Field: "/blocks", Message: "blocks must be an array"}}
		}
		var (
			out       = make([]gen.EventMessageBlock, 0, len(arr))
			fieldErrs []httpx.FieldError
		)
		for i, elem := range arr {
			m, ok := elem.(map[string]any)
			if !ok {
				fieldErrs = append(fieldErrs, httpx.FieldError{Field: fmt.Sprintf("/blocks/%d", i), Message: "block must be an object"})
				continue
			}
			kind, _ := m["kind"].(string)
			text, _ := m["text"].(string)
			mime, _ := m["mime_type"].(string)
			ref, _ := m["ref"].(string)
			kind = strings.TrimSpace(kind)
			if kind == "" && text != "" {
				kind = "text"
			}
			if kind == "" {
				fieldErrs = append(fieldErrs, httpx.FieldError{Field: fmt.Sprintf("/blocks/%d/kind", i), Message: "block kind is required"})
				continue
			}
			out = append(out, gen.EventMessageBlock{
				Kind:     kind,
				Text:     text,
				MIMEType: strings.TrimSpace(mime),
				Ref:      strings.TrimSpace(ref),
			})
		}
		if len(fieldErrs) > 0 {
			return nil, fieldErrs
		}
		if len(out) > 0 {
			return out, nil
		}
	}

	for _, key := range []string{"content", "text"} {
		if raw, exists := body[key]; exists && raw != nil {
			text, ok := raw.(string)
			if !ok {
				return nil, []httpx.FieldError{{Field: "/" + key, Message: key + " must be a string"}}
			}
			if strings.TrimSpace(text) != "" {
				return []gen.EventMessageBlock{{Kind: "text", Text: text}}, nil
			}
		}
	}

	return nil, []httpx.FieldError{{Field: "/content", Message: "message content or non-empty blocks is required"}}
}

func companionConvRecordToGen(rec app.ConversationRecord) gen.Conversation {
	id := rec.ID
	out := gen.Conversation{Id: &id}
	if rec.BotID != "" {
		v := rec.BotID
		out.BotId = &v
	}
	if rec.ChannelID != "" {
		v := rec.ChannelID
		out.ChannelId = &v
	}
	if rec.Kind != "" {
		v := rec.Kind
		out.Kind = &v
	}
	if rec.ParentID != "" {
		v := rec.ParentID
		out.ParentId = &v
	}
	if rec.Title != "" {
		v := rec.Title
		out.Title = &v
	}
	if !rec.CreatedAt.IsZero() {
		t := rec.CreatedAt.UTC()
		out.CreatedAt = &t
	}
	return out
}

func companionRunRecordToGen(rec app.RunRecord) gen.Run {
	id := rec.ID
	out := gen.Run{Id: &id}
	if rec.BotID != "" {
		v := rec.BotID
		out.BotId = &v
	}
	if rec.ConversationID != "" {
		v := rec.ConversationID
		out.ConversationId = &v
	}
	if rec.Origin != "" {
		v := rec.Origin
		out.Origin = &v
	}
	if rec.ParentRun != "" {
		v := rec.ParentRun
		out.ParentRun = &v
	}
	if rec.Status != "" {
		v := rec.Status
		out.Status = &v
	}
	fence := rec.Fence
	out.Fence = &fence
	if strings.TrimSpace(rec.UsageJSON) != "" {
		var usage any
		if err := json.Unmarshal([]byte(rec.UsageJSON), &usage); err == nil && usage != nil {
			out.Usage = usage
		}
	}
	if !rec.StartedAt.IsZero() {
		t := rec.StartedAt.UTC()
		out.StartedAt = &t
	}
	if rec.EndedAt != nil && !rec.EndedAt.IsZero() {
		t := rec.EndedAt.UTC()
		out.EndedAt = &t
	}
	return out
}

type companionDefaultPolicy struct{}

func (companionDefaultPolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if req.ReadOnlyHint || req.Kind == ports.ActionKindRead {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAllow,
			Kind:    req.Kind,
			Step:    "companion_default",
			Reason:  "read_only_allowed",
		}, nil
	}
	if req.Mode == ports.PolicyModeFull {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAllow,
			Kind:    req.Kind,
			Step:    "companion_default",
			Reason:  "full_mode_allowed",
		}, nil
	}
	return ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeAsk,
		Kind:    req.Kind,
		Step:    "companion_default",
		Reason:  "confirmation_required",
	}, nil
}

type companionAuditRecorder struct {
	repo  ports.AuditEventRepo[app.AuditEventRecord]
	clock ports.Clock
}

func (r *companionAuditRecorder) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	at := entry.At
	if at.IsZero() {
		at = r.clock.Now().UTC()
	}
	id := storedevices.NewULID(at)
	rec := app.AuditEventRecord{
		ID:        id,
		AccountID: entry.AccountID,
		At:        at,
		Actor:     "companion",
		BotID:     entry.BotID,
		RunID:     entry.RunID,
		Action:    entry.ToolName,
		Kind:      string(entry.Kind),
		Target:    entry.CallID,
		RuleID:    entry.Decision.RuleID,
		Outcome:   entry.Outcome,
	}
	if err := r.repo.Put(ports.WithAccount(ctx, entry.AccountID), rec); err != nil {
		return "", err
	}
	return id, nil
}

type memoryEventSink struct {
	mu    sync.Mutex
	seq   int64
	clock ports.Clock
}

func (m *memoryEventSink) Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	m.mu.Lock()
	m.seq++
	seq := m.seq
	m.mu.Unlock()

	acct, _ := ports.AccountFromContext(ctx)
	at := req.At
	if at.IsZero() {
		at = m.clock.Now().UTC()
	}
	var fence int64
	if req.Fence != nil {
		fence = *req.Fence
	}
	var evType string
	if req.Event != nil {
		evType = req.Event.Type()
	}
	return gen.EventEnvelope{
		Type:           evType,
		AccountID:      acct,
		DeviceID:       "companion",
		Seq:            seq,
		Fence:          fence,
		At:             at,
		BotID:          req.BotID,
		ConversationID: req.ConversationID,
		RunID:          req.RunID,
	}, nil
}

func parseBotModels(modelsJSON string, fallback engregistry.ModelRef) engregistry.ModelRoles {
	var roles engregistry.ModelRoles
	if strings.TrimSpace(modelsJSON) != "" {
		_ = json.Unmarshal([]byte(modelsJSON), &roles)
		if strings.TrimSpace(roles.Main.Engine) == "" || strings.TrimSpace(roles.Main.Model) == "" {
			var legacy struct {
				Default engregistry.ModelRef `json:"default"`
			}
			if err := json.Unmarshal([]byte(modelsJSON), &legacy); err == nil {
				if strings.TrimSpace(legacy.Default.Engine) != "" && strings.TrimSpace(legacy.Default.Model) != "" {
					roles.Main = legacy.Default
				}
			}
		}
	}
	if strings.TrimSpace(roles.Main.Engine) == "" || strings.TrimSpace(roles.Main.Model) == "" {
		roles.Main = fallback
	}
	return roles
}

func resolvePolicyMode(approvalMode string) ports.PolicyMode {
	switch strings.ToLower(strings.TrimSpace(approvalMode)) {
	case "safe", "ask", "ask_all":
		return ports.PolicyModeAsk
	case "full", "full_auto":
		return ports.PolicyModeFull
	default:
		return ports.PolicyModeAuto
	}
}

func portBlocksToEventBlocks(in []ports.ContentBlock) []gen.EventMessageBlock {
	out := make([]gen.EventMessageBlock, 0, len(in))
	for _, b := range in {
		eb := gen.EventMessageBlock{
			Kind:     string(b.Kind),
			Text:     b.Text,
			MIMEType: b.MediaType,
			Ref:      b.URL,
		}
		if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil && eb.Text == "" {
			eb.Text = b.ToolOutput.Content
		}
		out = append(out, eb)
	}
	return out
}

func eventBlocksToPortBlocks(in []gen.EventMessageBlock) []ports.ContentBlock {
	out := make([]ports.ContentBlock, 0, len(in))
	for _, b := range in {
		kind := ports.BlockKind(b.Kind)
		if kind == "" {
			kind = ports.BlockKindText
		}
		out = append(out, ports.ContentBlock{
			Kind:      kind,
			Text:      b.Text,
			MediaType: b.MIMEType,
			URL:       b.Ref,
		})
	}
	return out
}

func withBoundedTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return ctx, func() {}
	}
	if existing, ok := ctx.Deadline(); ok && time.Until(existing) <= d {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}
