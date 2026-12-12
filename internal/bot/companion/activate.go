package companion

import (
	"context"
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
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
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

	// DefaultModelRef supplies the fallback engine/model pair when a bot's
	// ModelsJSON does not specify a main model.
	DefaultModelRef engregistry.ModelRef

	// MaxSteps caps steps per run (defaults to loop.DefaultMaxSteps).
	MaxSteps int

	// ActivationTimeout bounds bot.activate pull + hydration (defaults to 25s).
	ActivationTimeout time.Duration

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
	accountID         string
	puller            CloudStatePuller
	tx                ports.Tx
	repos             app.Repos
	events            *eventlog.Log
	eventSink         loop.EventSink
	memStore          *memstore.FileStore
	memToolset        *memstore.Toolset
	registry          *engregistry.Registry
	driverResolver    loop.DriverResolver
	policy            ports.Policy
	approvals         ports.Approvals
	audit             loop.AuditRecorder
	routineRuns       routinesrun.RunRecorder
	baseTools         func(ctx context.Context, botID string, reg *loop.ToolRegistry) error
	defaultModelRef   engregistry.ModelRef
	maxSteps          int
	activationTimeout time.Duration
	historyLimit      int
	clock             ports.Clock
	telemetry         *telemetry.Providers
	logger            *slog.Logger
	tracer            trace.Tracer

	mu         sync.RWMutex
	bots       map[botKey]*activeBotEntry
	botLocksMu sync.Mutex
	botLocks   map[botKey]*sync.Mutex
	closed     bool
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
	histLimit := cfg.HistoryLimit
	if histLimit <= 0 {
		histLimit = DefaultHistoryLimit
	}

	return &Activator{
		deviceID:          strings.TrimSpace(cfg.DeviceID),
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
		defaultModelRef:   defaultModel,
		maxSteps:          maxSteps,
		activationTimeout: actTimeout,
		historyLimit:      histLimit,
		clock:             clk,
		telemetry:         cfg.Telemetry,
		logger:            logger,
		tracer:            tracer,
		bots:              make(map[botKey]*activeBotEntry),
		botLocks:          make(map[botKey]*sync.Mutex),
	}, nil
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
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:         a.eventSink,
		Tools:          toolReg,
		Policy:         a.policy,
		Approvals:      a.approvals,
		Audit:          a.audit,
		Registry:       a.registry,
		DriverResolver: a.driverResolver,
		MaxSteps:       a.maxSteps,
		Clock:          a.clock,
		Telemetry:      a.telemetry,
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

	res, err := entry.routineExec.Execute(acctCtx, routinesrun.Request{
		FireID:           fireCmd.FireID,
		Routine:          rs.Routine,
		Trigger:          trig,
		ScheduledAt:      fireCmd.ScheduledAt,
		EventID:          fireCmd.EventID,
		RunID:            runID,
		DeviceID:         entry.deviceID,
		CreatingChatID:   rs.CreatingChatID,
		BaseModels:       parseBotModels(entry.bot.ModelsJSON, a.defaultModelRef),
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
			if putErr := a.repos.Runs.Put(txCtx, app.RunRecord{
				ID:             runID,
				AccountID:      accountID,
				BotID:          botID,
				ConversationID: convID,
				Origin:         origin,
				Status:         string(loop.StatusQueued),
				Fence:          entry.fence,
				StartedAt:      now,
			}); putErr != nil {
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

	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = a.maxSteps
	}
	runReq := &loop.Run{
		ID:             runID,
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: convID,
		Origin:         origin,
		PolicyMode:     resolvePolicyMode(entry.bot.ApprovalMode),
		Models:         parseBotModels(entry.bot.ModelsJSON, a.defaultModelRef),
		Soul:           entry.bot.Instructions,
		MemoryOn:       entry.bot.MemoryOn,
		Skills:         entry.skills.Summaries(),
		History:        history,
		MaxSteps:       maxSteps,
		Fence:          &fenceCopy,
	}
	if a.memToolset != nil {
		if err := a.memToolset.ApplyToRun(acctCtx, entry.tools, runReq); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "memory_load_failed")
			a.logOutcome(acctCtx, accountID, botID, runID, "memory_load_failed", "run_message", entry.fence)
			return MessageResult{}, fmt.Errorf("companion: hydrate run memory: %w", err)
		}
	}

	handle, err := entry.queue.Enqueue(acctCtx, runReq)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "enqueue_failed")
		a.logOutcome(acctCtx, accountID, botID, runID, "enqueue_failed", "run_message", entry.fence)
		return MessageResult{}, err
	}

	runRes, runErr := handle.Wait(acctCtx)
	endedAt := a.clock.Now().UTC()
	finalStatus := loop.StatusDone
	if runRes != nil && runRes.Status != "" {
		finalStatus = runRes.Status
	} else if runErr != nil {
		finalStatus = loop.StatusFailed
	}

	var replyText string
	var finalMsg *ports.Message
	if runRes != nil && runRes.FinalMessage != nil {
		finalMsg = runRes.FinalMessage
		replyText = finalMsg.Text()
	}

	_ = a.inTx(acctCtx, func(txCtx context.Context) error {
		if a.repos.Runs != nil {
			_ = a.repos.Runs.Put(txCtx, app.RunRecord{
				ID:             runID,
				AccountID:      accountID,
				BotID:          botID,
				ConversationID: convID,
				Origin:         origin,
				Status:         string(finalStatus),
				Fence:          entry.fence,
				StartedAt:      now,
				EndedAt:        &endedAt,
			})
		}
		if finalMsg != nil && a.repos.Messages != nil {
			asstBlocks, marshalErr := json.Marshal(portBlocksToEventBlocks(finalMsg.Blocks))
			if marshalErr == nil {
				_ = a.repos.Messages.Put(txCtx, app.MessageRecord{
					ID:             storedevices.NewULID(endedAt),
					AccountID:      accountID,
					ConversationID: convID,
					Role:           string(ports.RoleAssistant),
					BlocksJSON:     string(asstBlocks),
					RunID:          runID,
					CreatedAt:      endedAt,
				})
			}
		}
		return nil
	})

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

// Close gracefully closes all activated bot run queues.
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
func NewHTTPCloudStatePuller(cloudURL string, secrets ports.Secrets, httpClient *http.Client) (*HTTPCloudStatePuller, error) {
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
		client = &http.Client{Timeout: DefaultCloudPullHTTPTimeout}
	}
	return &HTTPCloudStatePuller{
		baseURL: strings.TrimRight(base, "/"),
		secrets: secrets,
		client:  client,
	}, nil
}

// PullBotState fetches the bot's synced cloud snapshot over HTTP.
func (p *HTTPCloudStatePuller) PullBotState(ctx context.Context, req PullRequest) (BotSnapshot, error) {
	if p == nil || p.baseURL == "" || p.secrets == nil {
		return BotSnapshot{}, fmt.Errorf("%w: cloud state puller is not configured", ports.ErrInvalidInput)
	}
	cred, err := p.secrets.Get(ctx, tunnelclient.DeviceCredentialSecretRef)
	if err != nil || isEmptyOrRevoked(cred) {
		return BotSnapshot{}, errors.New("companion: device credential unavailable for cloud pull")
	}
	botEsc := url.PathEscape(strings.TrimSpace(req.BotID))

	// 1. Bot configuration (required).
	var botWire struct {
		ID           string          `json:"id"`
		AccountID    string          `json:"account_id"`
		Name         string          `json:"name"`
		Avatar       string          `json:"avatar"`
		Instructions string          `json:"instructions"`
		Models       json.RawMessage `json:"models"`
		ComputerID   string          `json:"computer_id"`
		Placement    string          `json:"placement"`
		ApprovalMode string          `json:"approval_mode"`
		MemoryOn     *bool           `json:"memory_on"`
		Version      int64           `json:"version"`
		CreatedAt    time.Time       `json:"created_at"`
	}
	status, err := p.getJSON(ctx, cred, "/api/v1/bots/"+botEsc, &botWire)
	if err != nil {
		if status == http.StatusNotFound {
			return BotSnapshot{}, ports.ErrNotFound
		}
		return BotSnapshot{}, err
	}
	memOn := true
	if botWire.MemoryOn != nil {
		memOn = *botWire.MemoryOn
	}
	snap := BotSnapshot{
		Bot: app.BotRecord{
			ID:           firstNonEmpty(botWire.ID, req.BotID),
			AccountID:    firstNonEmpty(botWire.AccountID, req.AccountID),
			Name:         firstNonEmpty(botWire.Name, req.BotID),
			Avatar:       botWire.Avatar,
			Instructions: botWire.Instructions,
			ModelsJSON:   string(botWire.Models),
			ComputerID:   botWire.ComputerID,
			Placement:    botWire.Placement,
			ApprovalMode: botWire.ApprovalMode,
			MemoryOn:     memOn,
			Version:      botWire.Version,
			CreatedAt:    botWire.CreatedAt,
		},
		Instructions:   botWire.Instructions,
		MCPServerTools: make(map[string][]ports.MCPTool),
	}

	// 2. Standing instructions (SOUL.md) override if endpoint is populated.
	var instrWire struct {
		Instructions string `json:"instructions"`
		Content      string `json:"content"`
	}
	if st, getErr := p.getJSON(ctx, cred, "/api/v1/bots/"+botEsc+"/instructions", &instrWire); getErr == nil && st == http.StatusOK {
		if text := firstNonEmpty(instrWire.Instructions, instrWire.Content); text != "" {
			snap.Instructions = text
			snap.Bot.Instructions = text
		}
	}

	// 3. Memory files (bot memory + shared memory).
	var memList struct {
		Items []struct {
			Path string `json:"path"`
			Rev  int64  `json:"rev"`
		} `json:"items"`
	}
	if st, getErr := p.getJSON(ctx, cred, "/api/v1/bots/"+botEsc+"/memory", &memList); getErr == nil && st == http.StatusOK {
		for _, item := range memList.Items {
			if strings.TrimSpace(item.Path) == "" {
				continue
			}
			var mf MemoryFileSnapshot
			q := url.Values{"path": {item.Path}}
			if fst, ferr := p.getJSON(ctx, cred, "/api/v1/bots/"+botEsc+"/memory/file?"+q.Encode(), &mf); ferr == nil && fst == http.StatusOK {
				if mf.Path == "" {
					mf.Path = item.Path
				}
				snap.MemoryFiles = append(snap.MemoryFiles, mf)
			}
		}
	}
	var sharedMem MemoryFileSnapshot
	if st, getErr := p.getJSON(ctx, cred, "/api/v1/memory/shared", &sharedMem); getErr == nil && st == http.StatusOK && sharedMem.Content != "" {
		sharedMem.Path = memstore.PathSharedMemory
		sharedMem.Shared = true
		snap.MemoryFiles = append(snap.MemoryFiles, sharedMem)
	}

	// 4. Skills attached to the bot.
	var skillList struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if st, getErr := p.getJSON(ctx, cred, "/api/v1/skills?bot_id="+url.QueryEscape(req.BotID), &skillList); getErr == nil && st == http.StatusOK {
		for _, sk := range skillList.Items {
			if strings.TrimSpace(sk.ID) == "" || strings.TrimSpace(sk.Name) == "" {
				continue
			}
			var fileList struct {
				Items []struct {
					Path string `json:"path"`
				} `json:"items"`
			}
			skEsc := url.PathEscape(sk.ID)
			if fst, ferr := p.getJSON(ctx, cred, "/api/v1/skills/"+skEsc+"/files", &fileList); ferr != nil || fst != http.StatusOK {
				continue
			}
			var inputFiles []loader.InputFile
			for _, f := range fileList.Items {
				var contentWire struct {
					Content string `json:"content"`
				}
				q := url.Values{"path": {f.Path}}
				if cst, cerr := p.getJSON(ctx, cred, "/api/v1/skills/"+skEsc+"/files/content?"+q.Encode(), &contentWire); cerr == nil && cst == http.StatusOK {
					inputFiles = append(inputFiles, loader.InputFile{
						Path:    f.Path,
						Content: []byte(contentWire.Content),
					})
				}
			}
			if len(inputFiles) > 0 {
				snap.Skills = append(snap.Skills, SkillBundleSnapshot{
					Name:  sk.Name,
					Files: inputFiles,
				})
			}
		}
	}

	// 5. Recent conversations and message history.
	histLimit := req.HistoryLimit
	if histLimit <= 0 {
		histLimit = DefaultHistoryLimit
	}
	var convList struct {
		Items []app.ConversationRecord `json:"items"`
	}
	if st, getErr := p.getJSON(ctx, cred, "/api/v1/bots/"+botEsc+"/conversations", &convList); getErr == nil && st == http.StatusOK {
		snap.Conversations = append(snap.Conversations, convList.Items...)
		for _, conv := range convList.Items {
			if strings.TrimSpace(conv.ID) == "" {
				continue
			}
			var msgList struct {
				Items []struct {
					ID             string                  `json:"id"`
					AccountID      string                  `json:"account_id"`
					ConversationID string                  `json:"conversation_id"`
					Role           string                  `json:"role"`
					Blocks         []gen.EventMessageBlock `json:"blocks"`
					BlocksJSON     string                  `json:"blocks_json"`
					RunID          string                  `json:"run_id"`
					CreatedAt      time.Time               `json:"created_at"`
				} `json:"items"`
			}
			msgPath := "/api/v1/conversations/" + url.PathEscape(conv.ID) + "/messages?limit=" + strconv.Itoa(histLimit)
			if mst, merr := p.getJSON(ctx, cred, msgPath, &msgList); merr == nil && mst == http.StatusOK {
				for _, m := range msgList.Items {
					bj := strings.TrimSpace(m.BlocksJSON)
					if bj == "" && len(m.Blocks) > 0 {
						encoded, _ := json.Marshal(m.Blocks)
						bj = string(encoded)
					}
					snap.Messages = append(snap.Messages, app.MessageRecord{
						ID:             m.ID,
						AccountID:      firstNonEmpty(m.AccountID, req.AccountID),
						ConversationID: firstNonEmpty(m.ConversationID, conv.ID),
						Role:           m.Role,
						BlocksJSON:     bj,
						RunID:          m.RunID,
						CreatedAt:      m.CreatedAt,
					})
				}
			}
		}
	}

	// 6. Granted MCP servers and tool catalogs.
	var mcpList struct {
		Items []mcpregistry.ServerConfig `json:"items"`
	}
	if st, getErr := p.getJSON(ctx, cred, "/api/v1/mcp/servers?bot_id="+url.QueryEscape(req.BotID), &mcpList); getErr == nil && st == http.StatusOK {
		for _, srv := range mcpList.Items {
			if !srv.Enabled {
				continue
			}
			if scopedBotID, isBotScoped := srv.ScopeBotID(); isBotScoped && scopedBotID != req.BotID {
				continue
			}
			snap.MCPServers = append(snap.MCPServers, srv)
			if strings.TrimSpace(srv.ID) != "" {
				var toolList struct {
					Items []ports.MCPTool `json:"items"`
				}
				if tst, terr := p.getJSON(ctx, cred, "/api/v1/mcp/servers/"+url.PathEscape(srv.ID)+"/tools", &toolList); terr == nil && tst == http.StatusOK && len(toolList.Items) > 0 {
					snap.MCPServerTools[srv.Name] = toolList.Items
				}
			}
		}
	}

	// 7. Bot routines.
	var rtnList struct {
		Items []RoutineSnapshot `json:"items"`
	}
	if st, getErr := p.getJSON(ctx, cred, "/api/v1/bots/"+botEsc+"/routines", &rtnList); getErr == nil && st == http.StatusOK {
		snap.Routines = append(snap.Routines, rtnList.Items...)
	}

	return snap, nil
}

func (p *HTTPCloudStatePuller) getJSON(ctx context.Context, credential, path string, dst any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+path, nil)
	if err != nil {
		return 0, errors.New("companion: build cloud pull request failed")
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return 0, scrubSensitiveError(err, "", credential)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudPullRespBytes+1))
	if err != nil {
		return resp.StatusCode, errors.New("companion: read cloud pull response failed")
	}
	if len(body) > maxCloudPullRespBytes {
		return resp.StatusCode, errors.New("companion: cloud pull response exceeds size limit")
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("companion: cloud pull %s returned status %d", path, resp.StatusCode)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return resp.StatusCode, fmt.Errorf("companion: decode cloud pull %s failed", path)
	}
	return resp.StatusCode, nil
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
// kind="companion", starts tunnelclient.Wire(a) if no tunnel client was wired
// before linking, initializes the companion Activator, and registers the
// bot.activate and routine.fire command appliers on a.Appliers.
func Wire(a *app.App) error {
	if a == nil || a.Secrets == nil {
		return nil
	}

	rawEnvLink := strings.TrimSpace(os.Getenv(EnvCompanionLink))
	envKind := strings.ToLower(strings.TrimSpace(os.Getenv(EnvDeviceKind)))
	existingMeta, hasExistingMeta := readCompanionDeviceFile(a.Config.DataDir)
	isCompanion := rawEnvLink != "" ||
		envKind == DeviceKind ||
		(hasExistingMeta && strings.EqualFold(strings.TrimSpace(existingMeta.Kind), DeviceKind))
	if !isCompanion {
		return nil
	}

	ctx := context.Background()
	var linkRes LinkResult
	linker, err := NewLinker(LinkConfig{
		DataDir:   a.Config.DataDir,
		Secrets:   a.Secrets,
		Devices:   a.Repos.Devices,
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
		Logger:    a.Logger,
	})
	if err != nil {
		return fmt.Errorf("companion wire: init linker: %w", err)
	}
	res, err := linker.LinkIfNeeded(ctx)
	if err != nil && !errors.Is(err, ErrNotConfigured) {
		return fmt.Errorf("companion wire: %w", err)
	}
	if err == nil {
		linkRes = res
		// If tunnelclient.Wire ran before first-boot linking completed, wire
		// the outbound tunnel now that device keys, credential, and device.json
		// are persisted.
		if tunnelclient.FromApp(a) == nil {
			if twErr := tunnelclient.Wire(a); twErr != nil {
				return fmt.Errorf("companion wire: start tunnel client: %w", twErr)
			}
		}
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
		if hp, hpErr := NewHTTPCloudStatePuller(cloudURL, a.Secrets, nil); hpErr == nil {
			puller = hp
		}
	}

	memDir := ""
	if strings.TrimSpace(a.Config.DataDir) != "" {
		memDir = filepath.Join(a.Config.DataDir, "memory")
	}

	act, err := NewActivator(ActivatorConfig{
		DeviceID:  firstNonEmpty(linkRes.DeviceID, existingMeta.DeviceID),
		AccountID: firstNonEmpty(linkRes.AccountID, existingMeta.AccountID),
		DataDir:   memDir,
		Puller:    puller,
		Store:     a.Store,
		Tx:        a.Tx,
		Repos:     a.Repos,
		Events:    eventlog.FromApp(a),
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
		Logger:    a.Logger,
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

	return nil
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
