package runs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/assemble"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/hydrate"
	"github.com/hugo-ai/hugo/internal/attachments"
	"github.com/hugo-ai/hugo/internal/boards"
	boardtools "github.com/hugo-ai/hugo/internal/boards/tools"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/calendar"
	googleengine "github.com/hugo-ai/hugo/internal/engine/google"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	"github.com/hugo-ai/hugo/internal/kv"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	routinetools "github.com/hugo-ai/hugo/internal/routines/tools"
	storeapprovals "github.com/hugo-ai/hugo/internal/store/approvals"
	storeatt "github.com/hugo-ai/hugo/internal/store/attachments"
	storeboards "github.com/hugo-ai/hugo/internal/store/boards"
	"github.com/hugo-ai/hugo/internal/store/bots"
	storecal "github.com/hugo-ai/hugo/internal/store/calendar"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storekv "github.com/hugo-ai/hugo/internal/store/kv"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	webtools "github.com/hugo-ai/hugo/internal/tools/web"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	// DefaultCloudGeminiModel is the default Vertex AI Gemini model used when
	// hugo-cloud executes runs server-side outside local/test environments.
	DefaultCloudGeminiModel = "gemini-3-flash-preview"

	cloudDeviceID           = "hugo-cloud"
	defaultCloudMaxSteps    = 12
	defaultCloudRunTimeout  = 5 * time.Minute
	defaultCloudHeartbeat   = 15 * time.Second
	maxRetainedCloudStreams = 512
	retainedStreamTTL       = 15 * time.Minute
	cloudRuntimeContextTag  = "<runtime_context>"
)

// CloudExecutorConfig configures the server-side cloud bot run executor wired
// into hugo-cloud (CR-024).
type CloudExecutorConfig struct {
	Env           string
	DB            *gorm.DB
	Dialect       corestore.Dialect
	Bots          ports.BotRepo[bots.Bot]
	Conversations ports.ConversationRepo[bots.Conversation]
	Messages      ports.MessageRepo[bots.Message]
	Runs          ports.RunRepo[bots.Run]
	Blobs         ports.Blobs
	Bus           ports.Bus
	Clock         ports.Clock
	Telemetry     *telemetry.Providers
	Logger        *slog.Logger

	// VertexProjectID and VertexRegion default to GOOGLE_CLOUD_PROJECT and
	// GOOGLE_CLOUD_LOCATION (or "global").
	VertexProjectID string
	VertexRegion    string

	// Optional overrides for deterministic unit tests.
	DriverResolver    loop.DriverResolver
	Tools             *loop.ToolRegistry
	Policy            ports.Policy
	Approvals         ports.Approvals
	MaxSteps          int
	RunTimeout        time.Duration
	HeartbeatInterval time.Duration
}

// CloudExecutor runs bot conversations asynchronously inside hugo-cloud when
// placement="cloud" or when no host/companion tunnel is connected outside
// local/test environments, streaming live SSE events over GET /api/v1/runs/{id}/events
// and persisting assistant replies + terminal run states to Postgres.
type CloudExecutor struct {
	env           string
	db            *gorm.DB
	dialect       corestore.Dialect
	bots          ports.BotRepo[bots.Bot]
	conversations ports.ConversationRepo[bots.Conversation]
	messages      ports.MessageRepo[bots.Message]
	runs          ports.RunRepo[bots.Run]
	blobs         ports.Blobs
	bus           ports.Bus
	clock         ports.Clock
	telemetry     *telemetry.Providers
	logger        *slog.Logger

	vertexProjectID   string
	vertexRegion      string
	hasExplicitDriver bool
	driverResolver    loop.DriverResolver
	tools             *loop.ToolRegistry
	policy            ports.Policy
	approvals         ports.Approvals
	audit             loop.AuditRecorder
	hydrator          *hydrate.Hydrator
	maxSteps          int
	runTimeout        time.Duration
	heartbeatInterval time.Duration

	mu       sync.RWMutex
	streams  map[string]*cloudLiveRun
	closed   bool
	baseCtx  context.Context
	cancelFn context.CancelFunc
	wg       sync.WaitGroup
}

type cloudLiveRun struct {
	mu        sync.Mutex
	accountID string
	botID     string
	runID     string
	cancel    context.CancelFunc
	events    []gen.EventEnvelope
	subs      map[chan gen.EventEnvelope]struct{}
	done      bool
	finished  time.Time
}

// NewCloudExecutor constructs a CloudExecutor wired with Vertex AI ADC (or
// AI Studio / xAI / fake outside prod), CR-018 Postgres-backed tools, policy,
// audit, and context hydration.
func NewCloudExecutor(cfg CloudExecutorConfig) (*CloudExecutor, error) {
	if cfg.Runs == nil || cfg.Messages == nil {
		return nil, fmt.Errorf("%w: cloud executor requires runs and messages repositories", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	env := strings.ToLower(strings.TrimSpace(cfg.Env))
	if env == "" {
		env = strings.ToLower(strings.TrimSpace(os.Getenv("HUGO_ENV")))
	}
	vertexProj := strings.TrimSpace(cfg.VertexProjectID)
	if vertexProj == "" {
		vertexProj = firstNonEmpty(os.Getenv("GOOGLE_CLOUD_PROJECT"), os.Getenv("VERTEX_PROJECT_ID"))
	}
	vertexLoc := strings.TrimSpace(cfg.VertexRegion)
	if vertexLoc == "" {
		vertexLoc = firstNonEmpty(os.Getenv("GOOGLE_CLOUD_LOCATION"), os.Getenv("VERTEX_REGION"), googleengine.GlobalVertexLocation)
	}
	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = defaultCloudMaxSteps
	}
	runTimeout := cfg.RunTimeout
	if runTimeout <= 0 {
		runTimeout = defaultCloudRunTimeout
	}
	hb := cfg.HeartbeatInterval
	if hb <= 0 {
		hb = defaultCloudHeartbeat
	}

	pol := cfg.Policy
	if pol == nil {
		pol = policyengine.New(
			policyengine.WithTelemetry(cfg.Telemetry),
			policyengine.WithLogger(logger),
		)
	}

	var (
		approvalsSvc = cfg.Approvals
		auditRec     *audit.Recorder
		loopAudit    loop.AuditRecorder
	)
	if cfg.DB != nil {
		if appStore, err := storeapprovals.OpenGORM(cfg.DB, storeapprovals.WithClock(clk), storeapprovals.WithLogger(logger)); err == nil {
			auditRec = audit.New(appStore.AuditChain(), audit.WithClock(clk), audit.WithTelemetry(cfg.Telemetry))
			loopAudit = &cloudLoopAuditAdapter{rec: auditRec}
			if approvalsSvc == nil {
				if svc, cErr := cards.NewService(
					appStore.Approvals(),
					cards.WithClock(clk),
					cards.WithTelemetry(cfg.Telemetry),
					cards.WithLogger(logger),
				); cErr == nil {
					approvalsSvc = svc
				}
			}
		}
	}
	if auditRec == nil {
		auditRec = audit.New(&cloudMemoryAuditChain{}, audit.WithClock(clk), audit.WithTelemetry(cfg.Telemetry))
	}
	if loopAudit == nil {
		loopAudit = &cloudLoopAuditAdapter{rec: auditRec}
	}

	tools := cfg.Tools
	var hydrator *hydrate.Hydrator
	if tools == nil {
		tools, hydrator = buildCloudToolRegistryAndHydrator(
			cfg.DB, cfg.Dialect, cfg.Blobs, cfg.Bus, pol, approvalsSvc, auditRec, clk, cfg.Telemetry, logger, vertexProj, vertexLoc,
		)
	}

	driverResolver := cfg.DriverResolver
	hasExplicit := driverResolver != nil
	if driverResolver == nil {
		driverResolver = buildCloudDriverResolver(env, vertexProj, vertexLoc, clk, logger)
	}

	baseCtx, cancelFn := context.WithCancel(context.Background())
	return &CloudExecutor{
		env:               env,
		db:                cfg.DB,
		dialect:           cfg.Dialect,
		bots:              cfg.Bots,
		conversations:     cfg.Conversations,
		messages:          cfg.Messages,
		runs:              cfg.Runs,
		blobs:             cfg.Blobs,
		bus:               cfg.Bus,
		clock:             clk,
		telemetry:         cfg.Telemetry,
		logger:            logger,
		vertexProjectID:   vertexProj,
		vertexRegion:      vertexLoc,
		hasExplicitDriver: hasExplicit,
		driverResolver:    driverResolver,
		tools:             tools,
		policy:            pol,
		approvals:         approvalsSvc,
		audit:             loopAudit,
		hydrator:          hydrator,
		maxSteps:          maxSteps,
		runTimeout:        runTimeout,
		heartbeatInterval: hb,
		streams:           make(map[string]*cloudLiveRun),
		baseCtx:           baseCtx,
		cancelFn:          cancelFn,
	}, nil
}

// ShouldExecute decides whether hugo-cloud should execute a run in-process.
//   - Online host/companion tunnel always wins (returns false).
//   - placement="cloud" executes in cloud whenever no device tunnel is online.
//   - Non-cloud placement falls back to cloud execution ONLY outside local/test
//     environments when Vertex AI / Gemini / custom cloud inference is configured
//     (preserving 503 bot_offline / 202 queued tests in local/test mode).
func (e *CloudExecutor) ShouldExecute(bot bots.Bot, deviceOnline bool) bool {
	if e == nil || deviceOnline {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(bot.Placement), "cloud") {
		return true
	}
	if isLocalOrTestEnv(e.env) {
		return false
	}
	return e.hasCloudInference()
}

func (e *CloudExecutor) hasCloudInference() bool {
	if e.hasExplicitDriver {
		return true
	}
	if e.vertexProjectID != "" {
		return true
	}
	if firstNonEmpty(os.Getenv("GEMINI_API_KEY"), os.Getenv("GOOGLE_API_KEY"), os.Getenv("XAI_API_KEY")) != "" {
		return true
	}
	return false
}

// EnqueueRun registers a live SSE stream broker for run.ID and launches
// asynchronous server-side execution via loop.Runner.
func (e *CloudExecutor) EnqueueRun(
	ctx context.Context,
	bot bots.Bot,
	conv bots.Conversation,
	run bots.Run,
	resolvedModel string,
) error {
	if e == nil {
		return errors.New("cloud executor is nil")
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return errors.New("cloud executor is closed")
	}
	e.pruneExpiredLocked()

	runCtx, cancel := context.WithTimeout(ports.WithAccount(e.baseCtx, run.AccountID), e.runTimeout)
	live := &cloudLiveRun{
		accountID: run.AccountID,
		botID:     bot.ID,
		runID:     run.ID,
		cancel:    cancel,
		subs:      make(map[chan gen.EventEnvelope]struct{}),
	}
	e.streams[run.ID] = live
	e.wg.Add(1)
	e.mu.Unlock()

	go func() {
		defer e.wg.Done()
		defer cancel()
		e.executeRun(runCtx, live, bot, conv, run, resolvedModel)
	}()

	return nil
}

// Cancel cancels an active in-process cloud run owned by accountID.
// Returns true if the run was tracked by this executor.
func (e *CloudExecutor) Cancel(accountID, runID string) bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	live := e.streams[strings.TrimSpace(runID)]
	e.mu.RUnlock()
	if live == nil {
		return false
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.accountID != accountID || live.done {
		return false
	}
	if live.cancel != nil {
		live.cancel()
	}
	return true
}

// HasStream reports whether this executor currently holds an active or
// recently finished live event stream for (accountID, runID).
func (e *CloudExecutor) HasStream(accountID, runID string) bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	live := e.streams[strings.TrimSpace(runID)]
	e.mu.RUnlock()
	if live == nil {
		return false
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	return live.accountID == accountID
}

// StreamLiveSSE writes an HTTP 200 text/event-stream response for an active or
// recently completed cloud run owned by accountID, supporting Last-Event-ID /
// sinceSeq resume and periodic keepalives. Returns false if runID is not tracked
// by this executor (letting the caller fall through to forwarder / terminal replay).
func (e *CloudExecutor) StreamLiveSSE(
	w http.ResponseWriter,
	r *http.Request,
	accountID, runID string,
	sinceSeq int64,
) bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	live := e.streams[strings.TrimSpace(runID)]
	e.mu.RUnlock()
	if live == nil {
		return false
	}

	live.mu.Lock()
	if live.accountID != accountID {
		live.mu.Unlock()
		return false
	}
	backlog := make([]gen.EventEnvelope, 0, len(live.events))
	for _, ev := range live.events {
		if ev.Seq > sinceSeq {
			backlog = append(backlog, ev)
		}
	}
	alreadyDone := live.done
	var ch chan gen.EventEnvelope
	if !alreadyDone {
		ch = make(chan gen.EventEnvelope, 128)
		live.subs[ch] = struct{}{}
	}
	live.mu.Unlock()

	if ch != nil {
		defer func() {
			live.mu.Lock()
			delete(live.subs, ch)
			live.mu.Unlock()
		}()
	}

	rc := http.NewResponseController(w)
	flush := func() {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
			return
		}
		_ = rc.Flush()
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Hugo-Version", buildinfo.FullVersion())
	w.WriteHeader(http.StatusOK)
	flush()

	lastSeq := sinceSeq
	for _, ev := range backlog {
		if !writeCloudSSEEnvelope(w, ev) {
			return true
		}
		lastSeq = ev.Seq
		flush()
		if isCloudTerminalEvent(ev.Type) {
			return true
		}
	}
	if alreadyDone || ch == nil {
		return true
	}

	ctx := r.Context()
	ticker := time.NewTicker(e.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return true
		case ev, open := <-ch:
			if !open {
				return true
			}
			if ev.Seq <= lastSeq {
				continue
			}
			if !writeCloudSSEEnvelope(w, ev) {
				return true
			}
			lastSeq = ev.Seq
			flush()
			if isCloudTerminalEvent(ev.Type) {
				return true
			}
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return true
			}
			flush()
		}
	}
}

// Close cancels all active cloud runs and waits for running goroutines to finish.
func (e *CloudExecutor) Close(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	cancel := e.cancelFn
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *CloudExecutor) executeRun(
	ctx context.Context,
	live *cloudLiveRun,
	bot bots.Bot,
	conv bots.Conversation,
	run bots.Run,
	resolvedModel string,
) {
	sink := &cloudRunEventSink{
		exec:  e,
		live:  live,
		acct:  run.AccountID,
		botID: bot.ID,
		runID: run.ID,
	}

	defer func() {
		live.finish(e.clock.Now().UTC())
	}()

	history, err := e.loadConversationHistory(ctx, conv.ID)
	if err != nil {
		e.failRun(ctx, sink, run, fmt.Errorf("load conversation history: %w", err))
		return
	}

	models := e.resolveCloudModels(bot, resolvedModel)
	fenceCopy := run.Fence
	runReq := &loop.Run{
		ID:             run.ID,
		AccountID:      run.AccountID,
		BotID:          bot.ID,
		ConversationID: conv.ID,
		Origin:         run.Origin,
		PolicyMode:     resolveCloudPolicyMode(bot.ApprovalMode),
		Models:         models,
		Soul:           bot.Instructions,
		MemoryOn:       bot.MemoryOn,
		History:        history,
		MaxSteps:       e.maxSteps,
		Fence:          &fenceCopy,
	}
	if run.ParentRun != nil {
		runReq.ParentRunID = strings.TrimSpace(*run.ParentRun)
	}

	if e.hydrator != nil {
		snap, hErr := e.hydrator.Hydrate(ctx, runReq, hydrate.Options{ConversationID: conv.ID})
		if hErr == nil {
			applyCloudRuntimeContext(runReq, snap, e.clock)
		} else {
			applyCloudRuntimeContext(runReq, hydrate.FrozenSnapshot{}, e.clock)
		}
	} else {
		applyCloudRuntimeContext(runReq, hydrate.FrozenSnapshot{}, e.clock)
	}

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:         sink,
		Tools:          e.tools,
		Policy:         e.policy,
		Approvals:      e.approvals,
		Audit:          e.audit,
		DriverResolver: e.driverResolver,
		MaxSteps:       e.maxSteps,
		Clock:          e.clock,
		Telemetry:      e.telemetry,
	})
	if err != nil {
		e.failRun(ctx, sink, run, fmt.Errorf("init cloud runner: %w", err))
		return
	}

	res, execErr := runner.Execute(ctx, runReq)

	// Persist final assistant message before marking run terminal so clients
	// refetching GET /messages on run.finished immediately see the reply.
	if res != nil && res.FinalMessage != nil {
		e.persistAssistantMessage(context.WithoutCancel(ctx), run, res.FinalMessage)
	}

	status := deriveCloudRunStatus(res, execErr)
	now := e.clock.Now().UTC()
	var usage *ports.TokenUsage
	if res != nil {
		u := res.Usage
		usage = &u
	}
	e.updateRunStatus(context.WithoutCancel(ctx), run.AccountID, run.ID, string(status), usage, &now)

	// Ensure a terminal SSE frame is always broadcast even if Runner failed before emitting one.
	if !live.hasTerminalEvent() {
		switch status {
		case loop.StatusCancelled:
			_, _ = sink.Append(context.WithoutCancel(ctx), eventlog.AppendRequest{
				Event:          gen.RunCancelledEvent{RunID: run.ID, Status: "cancelled", Reason: "cancelled"},
				BotID:          bot.ID,
				ConversationID: conv.ID,
				RunID:          run.ID,
				At:             now,
			})
		case loop.StatusFailed:
			msg := "cloud run failed"
			if execErr != nil {
				msg = execErr.Error()
			}
			_, _ = sink.Append(context.WithoutCancel(ctx), eventlog.AppendRequest{
				Event:          gen.RunFailedEvent{RunID: run.ID, Status: "failed", ErrorCode: "cloud_execution_failed", ErrorMessage: msg},
				BotID:          bot.ID,
				ConversationID: conv.ID,
				RunID:          run.ID,
				At:             now,
			})
		default:
			_, _ = sink.Append(context.WithoutCancel(ctx), eventlog.AppendRequest{
				Event:          gen.RunFinishedEvent{RunID: run.ID, Status: "done"},
				BotID:          bot.ID,
				ConversationID: conv.ID,
				RunID:          run.ID,
				At:             now,
			})
		}
	}
}

func (e *CloudExecutor) failRun(ctx context.Context, sink *cloudRunEventSink, run bots.Run, err error) {
	now := e.clock.Now().UTC()
	e.updateRunStatus(context.WithoutCancel(ctx), run.AccountID, run.ID, string(loop.StatusFailed), nil, &now)
	_, _ = sink.Append(context.WithoutCancel(ctx), eventlog.AppendRequest{
		Event:          gen.RunFailedEvent{RunID: run.ID, Status: "failed", ErrorCode: "cloud_execution_failed", ErrorMessage: err.Error()},
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		RunID:          run.ID,
		At:             now,
	})
}

func (e *CloudExecutor) resolveCloudModels(bot bots.Bot, resolvedModel string) engregistry.ModelRoles {
	var roles engregistry.ModelRoles
	raw := strings.TrimSpace(string(bot.Models))
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &roles)
		if strings.TrimSpace(roles.Main.Engine) == "" || strings.TrimSpace(roles.Main.Model) == "" {
			var legacy struct {
				Default engregistry.ModelRef `json:"default"`
			}
			if err := json.Unmarshal([]byte(raw), &legacy); err == nil {
				if strings.TrimSpace(legacy.Default.Engine) != "" && strings.TrimSpace(legacy.Default.Model) != "" {
					roles.Main = legacy.Default
				}
			}
		}
	}

	if ref, ok := parseModelRefString(resolvedModel); ok {
		roles.Main = ref
	}

	remapFakeToVertex := !isLocalOrTestEnv(e.env) && e.hasGoogleConfig()
	if remapFakeToVertex {
		defaultRef := engregistry.ModelRef{Engine: "google", Model: DefaultCloudGeminiModel}
		if roles.Main.Engine == "" || strings.EqualFold(roles.Main.Engine, "fake") {
			roles.Main = defaultRef
		}
		if roles.Upkeep != nil && strings.EqualFold(roles.Upkeep.Engine, "fake") {
			cp := defaultRef
			roles.Upkeep = &cp
		}
		if roles.Computer != nil && strings.EqualFold(roles.Computer.Engine, "fake") {
			cp := defaultRef
			roles.Computer = &cp
		}
		if roles.Approval != nil && strings.EqualFold(roles.Approval.Engine, "fake") {
			cp := defaultRef
			roles.Approval = &cp
		}
	} else if roles.Main.Engine == "" || roles.Main.Model == "" {
		if e.hasGoogleConfig() {
			roles.Main = engregistry.ModelRef{Engine: "google", Model: DefaultCloudGeminiModel}
		} else {
			roles.Main = engregistry.ModelRef{Engine: "fake", Model: "fake-smart"}
		}
	}

	return roles
}

func (e *CloudExecutor) hasGoogleConfig() bool {
	if e.vertexProjectID != "" {
		return true
	}
	return firstNonEmpty(os.Getenv("GEMINI_API_KEY"), os.Getenv("GOOGLE_API_KEY")) != ""
}

func (e *CloudExecutor) loadConversationHistory(ctx context.Context, conversationID string) ([]ports.Message, error) {
	page, err := e.messages.List(ctx, ports.ListOpts{
		Limit:  200,
		Filter: map[string]string{"conversation_id": conversationID},
	})
	if err != nil {
		return nil, err
	}
	items := append([]bots.Message(nil), page.Items...)
	sort.Slice(items, func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.Before(items[j].CreatedAt)
		}
		return items[i].ID < items[j].ID
	})

	history := make([]ports.Message, 0, len(items))
	for _, m := range items {
		var evBlocks []gen.EventMessageBlock
		if len(m.Blocks) > 0 {
			_ = json.Unmarshal(m.Blocks, &evBlocks)
		}
		blocks := make([]ports.ContentBlock, 0, len(evBlocks))
		for _, eb := range evBlocks {
			kind := ports.BlockKind(strings.TrimSpace(eb.Kind))
			if kind == "" {
				kind = ports.BlockKindText
			}
			blocks = append(blocks, ports.ContentBlock{
				Kind:      kind,
				Text:      eb.Text,
				MediaType: eb.MIMEType,
				URL:       eb.Ref,
			})
		}
		if len(blocks) == 0 {
			continue
		}
		history = append(history, ports.Message{
			Role:   ports.MessageRole(strings.ToLower(strings.TrimSpace(m.Role))),
			Blocks: blocks,
		})
	}
	return history, nil
}

func (e *CloudExecutor) persistAssistantMessage(ctx context.Context, run bots.Run, finalMsg *ports.Message) {
	if finalMsg == nil || e.messages == nil {
		return
	}
	acctCtx, cancel := context.WithTimeout(ports.WithAccount(ctx, run.AccountID), 10*time.Second)
	defer cancel()

	// Deduplicate if already persisted for this run.
	if page, err := e.messages.List(acctCtx, ports.ListOpts{
		Limit:  200,
		Filter: map[string]string{"conversation_id": run.ConversationID},
	}); err == nil {
		for _, m := range page.Items {
			if m.RunID != nil && *m.RunID == run.ID && strings.EqualFold(m.Role, string(ports.RoleAssistant)) {
				return
			}
		}
	}

	evBlocks := make([]gen.EventMessageBlock, 0, len(finalMsg.Blocks))
	for _, b := range finalMsg.Blocks {
		eb := gen.EventMessageBlock{
			Kind:     string(b.Kind),
			Text:     b.Text,
			MIMEType: b.MediaType,
			Ref:      b.URL,
		}
		if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil && eb.Text == "" {
			eb.Text = b.ToolOutput.Content
		}
		evBlocks = append(evBlocks, eb)
	}
	if len(evBlocks) == 0 {
		return
	}
	rawBlocks, err := json.Marshal(evBlocks)
	if err != nil {
		return
	}
	now := e.clock.Now().UTC()
	runIDCopy := run.ID
	_ = e.messages.Put(acctCtx, bots.Message{
		ID:             bots.NewULID(e.clock),
		AccountID:      run.AccountID,
		ConversationID: run.ConversationID,
		Role:           string(ports.RoleAssistant),
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &runIDCopy,
		CreatedAt:      now,
	})
}

func (e *CloudExecutor) updateRunStatus(
	ctx context.Context,
	accountID, runID, status string,
	usage *ports.TokenUsage,
	endedAt *time.Time,
) {
	if e.runs == nil {
		return
	}
	acctCtx, cancel := context.WithTimeout(ports.WithAccount(ctx, accountID), 10*time.Second)
	defer cancel()

	rec, err := e.runs.Get(acctCtx, runID)
	if err != nil {
		return
	}
	if isTerminalStatus(rec.Status) {
		return
	}
	rec.Status = status
	if endedAt != nil {
		t := endedAt.UTC()
		rec.EndedAt = &t
	}
	if usage != nil {
		merged := map[string]any{}
		if rec.Usage != nil && len(*rec.Usage) > 0 {
			_ = json.Unmarshal(*rec.Usage, &merged)
		}
		merged["input_tokens"] = usage.InputTokens
		merged["output_tokens"] = usage.OutputTokens
		merged["total_tokens"] = usage.InputTokens + usage.OutputTokens
		if raw, mErr := json.Marshal(merged); mErr == nil {
			j := bots.JSON(raw)
			rec.Usage = &j
		}
	}
	_ = e.runs.Put(acctCtx, rec)
}

func (e *CloudExecutor) pruneExpiredLocked() {
	if len(e.streams) < maxRetainedCloudStreams {
		return
	}
	cutoff := e.clock.Now().UTC().Add(-retainedStreamTTL)
	for id, s := range e.streams {
		s.mu.Lock()
		expired := s.done && !s.finished.IsZero() && s.finished.Before(cutoff)
		s.mu.Unlock()
		if expired {
			delete(e.streams, id)
		}
	}
}

func (l *cloudLiveRun) publish(env gen.EventEnvelope) {
	l.mu.Lock()
	l.events = append(l.events, env)
	for ch := range l.subs {
		select {
		case ch <- env:
		default:
		}
	}
	l.mu.Unlock()
}

func (l *cloudLiveRun) hasTerminalEvent() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.events) - 1; i >= 0; i-- {
		if isCloudTerminalEvent(l.events[i].Type) {
			return true
		}
	}
	return false
}

func (l *cloudLiveRun) finish(at time.Time) {
	l.mu.Lock()
	if !l.done {
		l.done = true
		l.finished = at
		for ch := range l.subs {
			close(ch)
			delete(l.subs, ch)
		}
	}
	l.mu.Unlock()
}

type cloudRunEventSink struct {
	exec  *CloudExecutor
	live  *cloudLiveRun
	acct  string
	botID string
	runID string
	seq   atomic.Int64
}

func (s *cloudRunEventSink) Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	seq := s.seq.Add(1)
	at := req.At
	if at.IsZero() {
		at = s.exec.clock.Now().UTC()
	}
	var evType string
	var data []byte
	if req.Event != nil {
		evType = req.Event.Type()
		if raw, err := json.Marshal(req.Event); err == nil {
			data = raw
		}
	}
	if len(data) == 0 {
		data = []byte("{}")
	}
	var fence int64
	if req.Fence != nil {
		fence = *req.Fence
	}
	env := gen.EventEnvelope{
		Type:           evType,
		AccountID:      s.acct,
		DeviceID:       cloudDeviceID,
		Seq:            seq,
		Fence:          fence,
		At:             at,
		BotID:          firstNonEmpty(req.BotID, s.botID),
		ConversationID: req.ConversationID,
		RunID:          firstNonEmpty(req.RunID, s.runID),
		Data:           data,
	}

	if evType == string(gen.EventTypeRunStarted) {
		s.exec.updateRunStatus(context.WithoutCancel(ctx), s.acct, s.runID, string(loop.StatusRunning), nil, nil)
	}
	s.live.publish(env)
	return env, nil
}

func buildCloudDriverResolver(env, vertexProj, vertexLoc string, clk ports.Clock, logger *slog.Logger) loop.DriverResolver {
	allowFake := env != "prod" && env != "production"
	var (
		mu    sync.Mutex
		reg   *engregistry.Registry
		built bool
	)

	getReg := func(ctx context.Context) *engregistry.Registry {
		mu.Lock()
		defer mu.Unlock()
		if built {
			return reg
		}
		built = true
		r := engregistry.New(engregistry.WithClock(clk))
		if allowFake {
			_ = r.RegisterDriver("fake", fake.New())
		}

		apiKey := firstNonEmpty(os.Getenv("GEMINI_API_KEY"), os.Getenv("GOOGLE_API_KEY"))
		switch {
		case vertexProj != "":
			if d, err := googleengine.New(ctx, googleengine.Config{
				BackendMode:     googleengine.BackendModeVertex,
				VertexProjectID: vertexProj,
				VertexRegion:    vertexLoc,
				Logger:          logger,
			}); err == nil {
				_ = r.RegisterDriver("google", d)
			} else if logger != nil {
				logger.Warn("cloud executor: init google vertex driver failed", slog.String("err", err.Error()))
			}
		case apiKey != "":
			if d, err := googleengine.New(ctx, googleengine.Config{
				BackendMode: googleengine.BackendModeAIStudio,
				APIKey:      apiKey,
				Logger:      logger,
			}); err == nil {
				_ = r.RegisterDriver("google", d)
			}
		}

		if xaiKey := strings.TrimSpace(os.Getenv("XAI_API_KEY")); xaiKey != "" {
			if d, err := xai.New(xai.Config{
				APIKey: xaiKey,
				Logger: logger,
			}); err == nil {
				_ = r.RegisterDriver("xai", d)
			}
		}

		reg = r
		return reg
	}

	return func(ctx context.Context, roles engregistry.ModelRoles, targetRole engregistry.RoleName) (ports.Driver, engregistry.ResolvedRole, error) {
		return getReg(ctx).DriverForRole(ctx, roles, targetRole)
	}
}

func buildCloudToolRegistryAndHydrator(
	db *gorm.DB,
	dialect corestore.Dialect,
	blobs ports.Blobs,
	bus ports.Bus,
	pol ports.Policy,
	approvalsSvc ports.Approvals,
	auditRec *audit.Recorder,
	clk ports.Clock,
	tel *telemetry.Providers,
	logger *slog.Logger,
	vertexProj, vertexLoc string,
) (*loop.ToolRegistry, *hydrate.Hydrator) {
	reg := loop.NewToolRegistry()

	var (
		kvSvc  *kv.Service
		calSvc *calendar.Service
		attSvc *attachments.Service
	)

	if db != nil {
		isSQLite := dialect == corestore.DialectSQLite
		sqlDB, sqlErr := db.DB()

		kvDialect := storekv.DialectPostgres
		if isSQLite {
			kvDialect = storekv.DialectSQLite
		}
		if kvStore, err := storekv.NewFromGORM(db, kvDialect); err == nil {
			if svc, sErr := kv.NewService(kv.Config{
				Repo:      kvStore.Entries(),
				Clock:     clk,
				Bus:       bus,
				Logger:    logger,
				Telemetry: tel,
			}); sErr == nil {
				kvSvc = svc
				if tb, tErr := kv.NewToolbox(kv.ToolboxConfig{
					Service:   kvSvc,
					Policy:    pol,
					Approvals: approvalsSvc,
					Audit:     auditRec,
				}); tErr == nil {
					_ = tb.Register(reg)
				}
			}
		}

		if sqlErr == nil && sqlDB != nil {
			calDialect := storecal.DialectPostgres
			if isSQLite {
				calDialect = storecal.DialectSQLite
			}
			if calStore, err := storecal.New(calDialect, sqlDB); err == nil {
				if svc, sErr := calendar.New(calendar.Config{
					Store:     calStore,
					Clock:     clk,
					Bus:       bus,
					Logger:    logger,
					Telemetry: tel,
				}); sErr == nil {
					calSvc = svc
					if tb, tErr := calendar.NewToolbox(calendar.ToolboxConfig{
						Service:   calSvc,
						Policy:    pol,
						Approvals: approvalsSvc,
						Audit:     auditRec,
					}); tErr == nil {
						_ = tb.Register(reg)
					}
				}
			}

			rDialect := storeroutines.DialectPostgres
			if isSQLite {
				rDialect = storeroutines.DialectSQLite
			}
			if rStore, err := storeroutines.New(rDialect, sqlDB); err == nil {
				if adapter, aErr := routinetools.NewStoreAdapter(rStore); aErr == nil {
					if ts, tErr := routinetools.NewToolset(routinetools.Config{
						Routines:  adapter.Routines(),
						Triggers:  adapter.Triggers(),
						Tx:        adapter.Tx(),
						Policy:    pol,
						Approvals: approvalsSvc,
						Audit:     auditRec,
						Bus:       bus,
						Clock:     clk,
						Telemetry: tel,
						Logger:    logger,
					}); tErr == nil {
						_ = ts.Register(reg)
					}
				}
			}
		}

		bDialect := storeboards.DialectPostgres
		if isSQLite {
			bDialect = storeboards.DialectSQLite
		}
		if bStore, err := storeboards.New(db, bDialect); err == nil {
			if bSvc, sErr := boards.New(boards.Config{
				Store:  bStore,
				Policy: pol,
				Clock:  clk,
				Bus:    bus,
			}); sErr == nil {
				_ = boardtools.Register(reg, bSvc, boardtools.Options{})
			}
		}

		aDialect := storeatt.DialectPostgres
		if isSQLite {
			aDialect = storeatt.DialectSQLite
		}
		if attStore, err := storeatt.New(db, aDialect); err == nil {
			if svc, sErr := attachments.NewService(attachments.Config{
				Store:                  attStore,
				Blobs:                  blobs,
				Bus:                    bus,
				Clock:                  clk,
				Telemetry:              tel,
				Logger:                 logger,
				SkipBlobExistenceCheck: blobs == nil,
			}); sErr == nil {
				attSvc = svc
				_ = attachments.RegisterTools(reg, attSvc, attachments.ToolConfig{})
			}
		}
	}

	webTB := webtools.NewToolbox(webtools.Config{
		VertexProjectID: vertexProj,
		VertexLocation:  vertexLoc,
	})
	_ = webTB.Register(reg)

	hydrCfg := hydrate.Config{
		ToolRegistry: reg,
		Clock:        clk,
	}
	if kvSvc != nil {
		hydrCfg.KV = kvSvc
	}
	if calSvc != nil {
		hydrCfg.Calendar = calSvc
	}
	if attSvc != nil {
		hydrCfg.Attachments = attSvc
	}
	return reg, hydrate.New(hydrCfg)
}

func applyCloudRuntimeContext(run *loop.Run, snap hydrate.FrozenSnapshot, clk ports.Clock) {
	if run == nil || strings.Contains(run.Soul, cloudRuntimeContextTag) {
		return
	}
	now := time.Now().UTC()
	if clk != nil {
		now = clk.Now().UTC()
	}
	tz := ""
	if snap.LocalClock != nil && strings.TrimSpace(snap.LocalClock.Timezone) != "" {
		tz = strings.TrimSpace(snap.LocalClock.Timezone)
	}
	resolved, _ := assemble.ResolveClock(assemble.ClockInput{
		Now:         now,
		BotTimezone: tz,
	})

	var b strings.Builder
	b.WriteString("\n\n")
	b.WriteString(cloudRuntimeContextTag)
	b.WriteString("\n")
	fmt.Fprintf(&b, "current_time: %s (%s, %s %s, timezone=%s, utc_offset=%s)\n",
		resolved.NowISO, resolved.Weekday, resolved.Date, resolved.Time, resolved.TZ, resolved.UTCOffset)
	if len(snap.KVPinned.Entries) > 0 {
		b.WriteString("pinned_kv:\n")
		for i, entry := range snap.KVPinned.Entries {
			if i >= 16 {
				break
			}
			val := string(entry.Value)
			if len(val) > 256 {
				val = val[:256] + "..."
			}
			fmt.Fprintf(&b, "- %s/%s: %s\n", entry.Namespace, entry.Key, val)
		}
	}
	if len(snap.CalendarItems) > 0 {
		b.WriteString("upcoming_calendar:\n")
		for i, item := range snap.CalendarItems {
			if i >= 10 {
				break
			}
			endStr := ""
			if item.EndsAt != nil && !item.EndsAt.IsZero() {
				endStr = " -> " + item.EndsAt.Format(time.RFC3339)
			}
			fmt.Fprintf(&b, "- %s (%s%s)\n", item.Title, item.StartsAt.Format(time.RFC3339), endStr)
		}
	}
	b.WriteString("</runtime_context>")
	run.Soul = strings.TrimSpace(run.Soul) + b.String()
}

func writeCloudSSEEnvelope(w http.ResponseWriter, env gen.EventEnvelope) bool {
	payload, err := json.Marshal(env)
	if err != nil {
		return false
	}
	_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", env.Seq, env.Type, payload)
	return err == nil
}

func isCloudTerminalEvent(evType string) bool {
	switch evType {
	case string(gen.EventTypeRunFinished), string(gen.EventTypeRunFailed), string(gen.EventTypeRunCancelled):
		return true
	default:
		return false
	}
}

func isLocalOrTestEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "local", "test":
		return true
	default:
		return false
	}
}

func parseModelRefString(raw string) (engregistry.ModelRef, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return engregistry.ModelRef{}, false
	}
	if eng, model, ok := strings.Cut(trimmed, "/"); ok {
		eng = strings.TrimSpace(eng)
		model = strings.TrimSpace(model)
		if eng != "" && model != "" {
			return engregistry.ModelRef{Engine: eng, Model: model}, true
		}
	}
	return engregistry.ModelRef{}, false
}

func resolveCloudPolicyMode(approvalMode string) ports.PolicyMode {
	switch strings.ToLower(strings.TrimSpace(approvalMode)) {
	case "safe", "ask", "ask_all":
		return ports.PolicyModeAsk
	case "full", "full_auto":
		return ports.PolicyModeFull
	default:
		return ports.PolicyModeAuto
	}
}

func deriveCloudRunStatus(res *loop.RunResult, err error) loop.RunStatus {
	if res != nil && res.Status != "" {
		return res.Status
	}
	if errors.Is(err, loop.ErrRunCancelled) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return loop.StatusCancelled
	}
	if err != nil {
		return loop.StatusFailed
	}
	return loop.StatusDone
}

type cloudLoopAuditAdapter struct {
	rec *audit.Recorder
}

func (a *cloudLoopAuditAdapter) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	if a == nil || a.rec == nil {
		return "", nil
	}
	outcome := entry.Outcome
	if outcome == "" {
		outcome = "allowed"
	}
	ev, err := a.rec.Record(ctx, audit.Entry{
		AccountID: entry.AccountID,
		At:        entry.At,
		Actor:     "bot:" + entry.BotID,
		BotID:     entry.BotID,
		RunID:     entry.RunID,
		Tool:      entry.ToolName,
		Kind:      entry.Kind,
		Target:    entry.ToolName,
		RuleID:    entry.Decision.RuleID,
		Outcome:   outcome,
	})
	return ev.ID, err
}

type cloudMemoryAuditChain struct {
	mu     sync.Mutex
	events []storeapprovals.AuditEvent
}

func (m *cloudMemoryAuditChain) Append(_ context.Context, ev storeapprovals.AuditEvent) (storeapprovals.AuditEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.events) > 0 {
		ev.HashPrev = m.events[len(m.events)-1].Hash
	}
	if ev.Hash == "" {
		sum := sha256.Sum256([]byte(ev.HashPrev + "|" + ev.ID + "|" + ev.Action + "|" + ev.Outcome))
		ev.Hash = hex.EncodeToString(sum[:])
	}
	m.events = append(m.events, ev)
	return ev, nil
}

func (m *cloudMemoryAuditChain) Verify(_ context.Context, _ string) error { return nil }

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
