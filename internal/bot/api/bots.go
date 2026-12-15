package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/hydrate"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	defaultMaxBotNameLen    = 128
	defaultMaxTitleLen      = 256
	defaultHeartbeatPeriod  = 15 * time.Second
	defaultCancelWaitPeriod = 5 * time.Second
	defaultPersistTimeout   = 5 * time.Second
)

var (
	validPlacements = map[string]struct{}{
		"local":  {},
		"cloud":  {},
		"hybrid": {},
	}
	validApprovalModes = map[string]struct{}{
		"safe":      {},
		"normal":    {},
		"auto":      {},
		"ask":       {},
		"full":      {},
		"ask_all":   {},
		"full_auto": {},
	}
	validConversationKinds = map[string]struct{}{
		"direct":  {},
		"channel": {},
		"thread":  {},
		"routine": {},
	}
)

// Config configures hugod's local HTTP API server.
type Config struct {
	// Store provides hugod's SQLite database, transaction manager, and default
	// repositories when Repos/Tx/DB are not supplied individually.
	Store *app.SQLiteStore
	Tx    ports.Tx
	Repos app.Repos
	DB    *sql.DB

	// Events is the local SQLite event log used to persist and stream run events.
	Events *eventlog.Log

	// Registry resolves model drivers for bot runs. When both Registry,
	// DriverResolver, and Executor are nil, NewServer initializes a Registry
	// containing the deterministic fake engine driver.
	Registry       *registry.Registry
	DriverResolver loop.DriverResolver

	// Tools, Policy, Approvals, and Audit configure the underlying agent run loop.
	Tools     *loop.ToolRegistry
	Policy    ports.Policy
	Approvals ports.Approvals
	Audit     loop.AuditRecorder

	// ParkManager optionally enables cancelling parked checkpoints alongside
	// queued and active runs.
	ParkManager *park.Manager

	// Executor and Queue optionally override the default loop.Runner and
	// loop.Queue constructed by NewServer.
	Executor loop.Executor
	Queue    *loop.Queue

	// Authorizer optionally overrides the default Casbin policy / tunnel-scope
	// authorization check.
	Authorizer Authorizer

	// IdempotencyRepo stores tenant-scoped Idempotency-Key responses for
	// mutation retries. Defaults to a concurrency-safe in-memory repository.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// DefaultAccountID names the local tenant account for socket and loopback
	// requests (defaults to DefaultAccountID = "acme").
	DefaultAccountID string

	// DefaultModelRef provides the fallback engine/model pair when a bot's
	// models JSON does not specify a default role.
	DefaultModelRef registry.ModelRef

	// InstallToken enables app.InstallTokenMiddleware on Server.Router when non-empty.
	InstallToken string

	// MaxBodyBytes bounds HTTP request body size (defaults to httpx.DefaultMaxBodyBytes).
	MaxBodyBytes int64

	// MaxSteps caps steps per run (defaults to loop.DefaultMaxSteps).
	MaxSteps int

	// HeartbeatInterval controls SSE keepalive comment cadence while waiting for
	// live run events (defaults to 15s).
	HeartbeatInterval time.Duration

	// Clock supplies wall timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured run.run_localapi log records.
	Logger *slog.Logger

	// Hydrator optionally hydrates memory, skills, and collaboration snapshots
	// onto each chat run before enqueue (CAP-AGENT-PIPELINE-03, G11).
	Hydrator *hydrate.Hydrator

	// Telemetry supplies OTel providers for the run loop and HTTP middleware.
	Telemetry *telemetry.Providers
}

// Server serves hugod's local API for bots, conversations, messages, and runs.
type Server struct {
	gen.Unimplemented

	store             *app.SQLiteStore
	tx                ports.Tx
	repos             app.Repos
	db                *sql.DB
	events            *eventlog.Log
	registry          *registry.Registry
	parkManager       *park.Manager
	queue             *loop.Queue
	ownsQueue         bool
	authorizer        Authorizer
	hydrator          *hydrate.Hydrator
	idempotency       *httpx.IdempotencyMiddleware
	defaultAccountID  string
	defaultModelRef   registry.ModelRef
	installToken      string
	maxBodyBytes      int64
	maxSteps          int
	heartbeatInterval time.Duration
	clock             ports.Clock
	logger            *slog.Logger
	telemetry         *telemetry.Providers

	handlesMu sync.Mutex
	handles   map[string]*loop.RunHandle
}

var _ gen.ServerInterface = (*Server)(nil)

var wiredServers sync.Map // *app.App -> *Server

// LocalOperationKeys returns the set of OpenAPI operations implemented by Server.
func LocalOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodGet, Path: "/api/v1/bots"}:                                     {},
		{Method: http.MethodPost, Path: "/api/v1/bots"}:                                    {},
		{Method: http.MethodPost, Path: "/api/v1/bots/import"}:                             {},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}"}:                             {},
		{Method: http.MethodPatch, Path: "/api/v1/bots/{botId}"}:                           {},
		{Method: http.MethodDelete, Path: "/api/v1/bots/{botId}"}:                          {},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/instructions"}:                {},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/grants"}:                      {},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/grants"}:                      {},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/placement"}:                   {},
		{Method: http.MethodPost, Path: "/api/v1/bots/{botId}/export"}:                     {},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/conversations"}:               {},
		{Method: http.MethodPost, Path: "/api/v1/bots/{botId}/conversations"}:              {},
		{Method: http.MethodGet, Path: "/api/v1/conversations/{conversationId}"}:           {},
		{Method: http.MethodGet, Path: "/api/v1/conversations/{conversationId}/messages"}:  {},
		{Method: http.MethodPost, Path: "/api/v1/conversations/{conversationId}/messages"}: {},
		{Method: http.MethodGet, Path: "/api/v1/runs/{runId}"}:                             {},
		{Method: http.MethodPost, Path: "/api/v1/runs/{runId}/cancel"}:                     {},
		{Method: http.MethodGet, Path: "/api/v1/runs/{runId}/events"}:                      {},
	}
}

// NewServer constructs a hugod local API Server from cfg.
func NewServer(ctx context.Context, cfg Config) (*Server, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	repos := cfg.Repos
	tx := cfg.Tx
	db := cfg.DB
	if cfg.Store != nil {
		if repos.Bots == nil {
			repos = cfg.Store.Repos()
		}
		if tx == nil {
			tx = cfg.Store
		}
		if db == nil {
			db = cfg.Store.DB()
		}
	}
	if repos.Bots == nil || repos.Conversations == nil || repos.Messages == nil || repos.Runs == nil {
		return nil, fmt.Errorf("%w: bot, conversation, message, and run repositories are required", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = telemetry.NewLogger(app.ServiceName, telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}

	acctDefault := strings.TrimSpace(cfg.DefaultAccountID)
	if acctDefault == "" {
		acctDefault = DefaultAccountID
	}

	defaultModel := cfg.DefaultModelRef
	if defaultModel.Engine == "" || defaultModel.Model == "" {
		defaultModel = registry.ModelRef{Engine: "fake", Model: "fake-fast"}
	}

	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = loop.DefaultMaxSteps
	}

	hb := cfg.HeartbeatInterval
	if hb <= 0 {
		hb = defaultHeartbeatPeriod
	}

	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = newMemoryIdempotencyRepo()
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         idemRepo,
		Clock:        clk,
		MaxBodyBytes: cfg.MaxBodyBytes,
	})

	srv := &Server{
		store:             cfg.Store,
		tx:                tx,
		repos:             repos,
		db:                db,
		events:            cfg.Events,
		registry:          cfg.Registry,
		parkManager:       cfg.ParkManager,
		authorizer:        cfg.Authorizer,
		hydrator:          cfg.Hydrator,
		idempotency:       idemMW,
		defaultAccountID:  acctDefault,
		defaultModelRef:   defaultModel,
		installToken:      cfg.InstallToken,
		maxBodyBytes:      cfg.MaxBodyBytes,
		maxSteps:          maxSteps,
		heartbeatInterval: hb,
		clock:             clk,
		logger:            logger,
		telemetry:         cfg.Telemetry,
		handles:           make(map[string]*loop.RunHandle),
	}

	if cfg.Queue != nil {
		srv.queue = cfg.Queue
		srv.ownsQueue = false
	} else {
		exec := cfg.Executor
		if exec == nil && srv.events != nil {
			reg := cfg.Registry
			resolveFn := cfg.DriverResolver
			if reg == nil && resolveFn == nil {
				reg = registry.New(registry.WithClock(clk))
				if err := reg.RegisterDriver("fake", fake.New()); err != nil {
					return nil, fmt.Errorf("localapi: register default fake driver: %w", err)
				}
				srv.registry = reg
			}
			audit := cfg.Audit
			if audit == nil {
				if repos.AuditEvents != nil {
					audit = &repoAuditRecorder{repo: repos.AuditEvents, clock: clk}
				} else {
					audit = loop.NewMemoryAuditRecorder()
				}
			}
			runner, err := loop.NewRunner(loop.RunnerConfig{
				Events:         &runLifecycleEventSink{server: srv, inner: srv.events},
				Tools:          cfg.Tools,
				Policy:         cfg.Policy,
				Approvals:      cfg.Approvals,
				Audit:          audit,
				Registry:       reg,
				DriverResolver: resolveFn,
				MaxSteps:       maxSteps,
				Clock:          clk,
				Telemetry:      cfg.Telemetry,
				Logger:         cfg.Logger,
			})
			if err != nil {
				return nil, fmt.Errorf("localapi: init run loop: %w", err)
			}
			exec = runner
		}
		if exec != nil {
			srv.queue = loop.NewQueue(&persistingExecutor{server: srv, inner: exec})
			srv.ownsQueue = true
		}
	}

	return srv, nil
}

// Wire attaches a local API Server to hugod's App composition root
// (cmd/hugod/wire.go), registers IdentityMiddleware and graceful queue
// shutdown, and makes the server retrievable via FromApp(a).
func Wire(a *app.App) error {
	if a == nil {
		return nil
	}
	if a.Store == nil && a.Repos.Bots == nil {
		return nil
	}
	events := eventlog.FromApp(a)
	rt := BuildAppRuntime(a, events)
	srv, err := NewServer(context.Background(), Config{
		Store:          a.Store,
		Tx:             a.Tx,
		Repos:          a.Repos,
		Events:         events,
		DriverResolver: rt.DriverResolver,
		Tools:          rt.Tools,
		Policy:         rt.Policy,
		Approvals:      rt.Approvals,
		Audit:          rt.Audit,
		Hydrator:       rt.Hydrator,
		InstallToken:   a.InstallToken(),
		MaxBodyBytes:   a.Config.MaxBodyBytes,
		Clock:          a.Clock,
		Logger:         a.Logger,
		Telemetry:      a.Telemetry,
	})
	if err != nil {
		return err
	}

	wiredServers.Store(a, srv)
	a.AddCloseHook(func(ctx context.Context) error {
		wiredServers.Delete(a)
		return srv.Close(ctx)
	})
	a.AddAPIMiddleware(srv.IdentityMiddleware())

	// Dispatch all 19 local API operations (bots, conversations, messages, runs)
	// directly to srv on every real hugod boot without requiring a custom
	// OpenAPISpec override. When a caller explicitly provides a custom
	// OpenAPISpec in tests, respect any operation still marked x-status: planned
	// in that override.
	implemented := LocalOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) > 0 {
		apiHandler := srv.apiSubrouter(false)
		a.AddAPIMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rctx := chi.RouteContext(r.Context())
				if rctx != nil {
					key := gen.OperationKey{
						Method: strings.ToUpper(r.Method),
						Path:   rctx.RoutePattern(),
					}
					if _, ok := implemented[key]; ok {
						apiHandler.ServeHTTP(w, r)
						return
					}
				}
				next.ServeHTTP(w, r)
			})
		})
	}

	return nil
}

// FromApp returns the local API Server registered on a by Wire, or nil if none.
func FromApp(a *app.App) *Server {
	if a == nil {
		return nil
	}
	v, ok := wiredServers.Load(a)
	if !ok {
		return nil
	}
	srv, _ := v.(*Server)
	return srv
}

// Close shuts down the server's owned run queue cleanly.
func (s *Server) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.ownsQueue && s.queue != nil {
		return s.queue.Close(ctx)
	}
	return nil
}

// Queue returns the active per-conversation run Queue, or nil if unconfigured.
func (s *Server) Queue() *loop.Queue {
	if s == nil {
		return nil
	}
	return s.queue
}

// Events returns the local SQLite event log bound to s.
func (s *Server) Events() *eventlog.Log {
	if s == nil {
		return nil
	}
	return s.events
}

// IdentityMiddleware returns the server's transport-aware identity middleware.
func (s *Server) IdentityMiddleware() func(http.Handler) http.Handler {
	return IdentityMiddleware(s.defaultAccountID, s.logger)
}

// IdempotencyMiddleware returns the server's Idempotency-Key HTTP middleware.
func (s *Server) IdempotencyMiddleware() func(http.Handler) http.Handler {
	return s.idempotency.Middleware
}

// Router builds a Chi HTTP router serving /healthz and all generated OpenAPI
// routes: the 19 local API operations are served live by s, while all other
// planned OpenAPI operations answer HTTP 501 application/problem+json.
func (s *Server) Router() chi.Router {
	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	if s.telemetry != nil {
		r.Use(s.telemetry.Middleware())
	}
	r.Use(httpx.RecoverWithLogger(s.logger))
	r.Use(httpx.BodyLimit(s.maxBodyBytes))

	healthHandler := buildinfo.Handler(app.ServiceName)
	r.Method(http.MethodGet, "/healthz", healthHandler)

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusNotFound),
			Status:  http.StatusNotFound,
			Code:    httpx.CodeNotFound,
			Detail:  "route not found",
			TraceID: httpx.TraceIDFromContext(req.Context()),
		})
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodHead && req.URL.Path == "/healthz" {
			healthHandler.ServeHTTP(w, req)
			return
		}
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusMethodNotAllowed),
			Status:  http.StatusMethodNotAllowed,
			Code:    httpx.CodeMethodNotAllowed,
			Detail:  "method not allowed",
			TraceID: httpx.TraceIDFromContext(req.Context()),
		})
	})

	r.Group(func(sub chi.Router) {
		if s.installToken != "" {
			sub.Use(app.InstallTokenMiddleware(s.installToken, s.logger))
		}
		sub.Use(s.IdentityMiddleware())
		sub.Use(s.IdempotencyMiddleware())
		sub.Use(nonLocalPlannedMiddleware())
		gen.HandlerWithOptions(s, gen.ChiServerOptions{
			BaseRouter: sub,
			ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
				httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			},
		})
	})

	return r
}

// Handler returns the server's HTTP handler (equivalent to Router).
func (s *Server) Handler() http.Handler {
	return s.Router()
}

// TunnelHandler returns an HTTP handler that tags incoming requests with
// app.TransportTunnel before dispatching to Router, enabling X-Hugo-Actor and
// X-Hugo-Scopes trust on authenticated yamux tunnel streams.
func (s *Server) TunnelHandler() http.Handler {
	return WithTunnelTransport(s.Router())
}

func (s *Server) apiSubrouter(includeIdentity bool) http.Handler {
	sub := chi.NewRouter()
	if includeIdentity {
		sub.Use(s.IdentityMiddleware())
	}
	sub.Use(s.IdempotencyMiddleware())
	gen.HandlerWithOptions(s, gen.ChiServerOptions{
		BaseRouter: sub,
		ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	})
	return sub
}

func nonLocalPlannedMiddleware() func(http.Handler) http.Handler {
	allPlanned, err := gen.PlannedOperations()
	if err != nil {
		return func(next http.Handler) http.Handler { return next }
	}
	localOps := LocalOperationKeys()
	remaining := make(map[gen.OperationKey]gen.PlannedOperation, len(allPlanned))
	for k, op := range allPlanned {
		if _, isLocal := localOps[k]; !isLocal {
			remaining[k] = op
		}
	}
	return gen.PlannedMiddleware(remaining, "")
}

// ListBots implements GET /api/v1/bots.
func (s *Server) ListBots(w http.ResponseWriter, r *http.Request, params gen.ListBotsParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "read", "listBots")
	if !ok {
		return
	}
	opts, err := parseListOpts(params.Cursor, params.Limit)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	page, err := s.repos.Bots.List(r.Context(), opts)
	if err != nil {
		s.logEvent(r.Context(), slog.LevelError, ident.AccountID, "", "", "list_bots_failed", "listBots", http.StatusInternalServerError)
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.Bot, 0, len(page.Items))
	for _, rec := range page.Items {
		items = append(items, botRecordToGen(rec))
	}
	httpx.WriteNextLink(w, r, page.NextCursor)

	var resp gen.ListBots200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, "", "", "ok", "listBots", http.StatusOK)
	_ = resp.VisitListBotsResponse(w)
}

// CreateBot implements POST /api/v1/bots.
func (s *Server) CreateBot(w http.ResponseWriter, r *http.Request, _ gen.CreateBotParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "write", "createBot")
	if !ok {
		return
	}
	var body gen.CreateBotJSONRequestBody
	if !decodeJSONBody(w, r, &body, false) {
		return
	}

	rec, fieldErrs := s.buildNewBotRecord(ident.AccountID, body)
	if len(fieldErrs) > 0 {
		writeValidationError(w, r, fieldErrs)
		return
	}

	if _, err := s.repos.Bots.Get(r.Context(), rec.ID); err == nil {
		httpx.FromError(w, r, fmt.Errorf("%w: bot id already exists", ports.ErrConflict))
		return
	} else if !errors.Is(err, ports.ErrNotFound) {
		httpx.FromError(w, r, err)
		return
	}

	if err := s.repos.Bots.Put(r.Context(), rec); err != nil {
		s.logEvent(r.Context(), slog.LevelWarn, ident.AccountID, rec.ID, "", "create_bot_failed", "createBot", http.StatusConflict)
		httpx.FromError(w, r, err)
		return
	}

	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "bot_created", "createBot", http.StatusOK)
	_ = (gen.CreateBot200JSONResponse{Body: botRecordToGen(rec)}).VisitCreateBotResponse(w)
}

// ImportBot implements POST /api/v1/bots/import.
func (s *Server) ImportBot(w http.ResponseWriter, r *http.Request, _ gen.ImportBotParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "write", "importBot")
	if !ok {
		return
	}
	var body gen.ImportBotJSONRequestBody
	if !decodeJSONBody(w, r, &body, false) {
		return
	}

	botPayload := map[string]any(body)
	if nested, ok := body["bot"].(map[string]any); ok && len(nested) > 0 {
		botPayload = nested
	}

	rec, fieldErrs := s.buildNewBotRecord(ident.AccountID, botPayload)
	grants, grantErrs := parseGrantsPayload(body["grants"])
	fieldErrs = append(fieldErrs, grantErrs...)
	if len(fieldErrs) > 0 {
		writeValidationError(w, r, fieldErrs)
		return
	}

	if _, err := s.repos.Bots.Get(r.Context(), rec.ID); err == nil {
		httpx.FromError(w, r, fmt.Errorf("%w: bot id already exists", ports.ErrConflict))
		return
	} else if !errors.Is(err, ports.ErrNotFound) {
		httpx.FromError(w, r, err)
		return
	}
	if err := s.repos.Bots.Put(r.Context(), rec); err != nil {
		s.logEvent(r.Context(), slog.LevelWarn, ident.AccountID, rec.ID, "", "import_bot_failed", "importBot", http.StatusConflict)
		httpx.FromError(w, r, err)
		return
	}
	if len(grants) > 0 {
		if err := s.replaceBotGrants(r.Context(), ident.AccountID, rec.ID, grants); err != nil {
			_ = s.repos.Bots.Delete(r.Context(), rec.ID)
			s.logEvent(r.Context(), slog.LevelError, ident.AccountID, rec.ID, "", "import_grants_failed", "importBot", http.StatusInternalServerError)
			httpx.FromError(w, r, err)
			return
		}
	}

	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "bot_imported", "importBot", http.StatusOK)
	_ = (gen.ImportBot200JSONResponse{Body: botRecordToGen(rec)}).VisitImportBotResponse(w)
}

// GetBot implements GET /api/v1/bots/{botId}.
func (s *Server) GetBot(w http.ResponseWriter, r *http.Request, botId string) {
	ident, ok := s.authorizeRequest(w, r, "bot", "read", "getBot")
	if !ok {
		return
	}
	rec, err := s.repos.Bots.Get(r.Context(), strings.TrimSpace(botId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "ok", "getBot", http.StatusOK)
	_ = (gen.GetBot200JSONResponse{Body: botRecordToGen(rec)}).VisitGetBotResponse(w)
}

// UpdateBot implements PATCH /api/v1/bots/{botId}.
func (s *Server) UpdateBot(w http.ResponseWriter, r *http.Request, botId string, _ gen.UpdateBotParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "write", "updateBot")
	if !ok {
		return
	}
	var body gen.UpdateBotJSONRequestBody
	if !decodeJSONBody(w, r, &body, false) {
		return
	}

	rec, err := s.repos.Bots.Get(r.Context(), strings.TrimSpace(botId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if expectedVer, hasVer, ok := optionalInt64Field(body, "base_version", "version"); hasVer {
		if !ok {
			writeValidationError(w, r, []httpx.FieldError{{Field: "/version", Message: "version must be an integer"}})
			return
		}
		if expectedVer != rec.Version {
			httpx.FromError(w, r, fmt.Errorf("%w: bot version mismatch", ports.ErrConflict))
			return
		}
	}

	var fieldErrs []httpx.FieldError
	if rawName, exists := body["name"]; exists {
		name, ok := rawName.(string)
		name = strings.TrimSpace(name)
		if !ok || name == "" || len(name) > defaultMaxBotNameLen {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/name", Message: "name must be a non-empty string up to 128 characters"})
		} else {
			rec.Name = name
		}
	}
	if rawAvatar, exists := body["avatar"]; exists {
		if rawAvatar == nil {
			rec.Avatar = ""
		} else if avatar, ok := rawAvatar.(string); ok {
			rec.Avatar = strings.TrimSpace(avatar)
		} else {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/avatar", Message: "avatar must be a string"})
		}
	}
	if rawInstr, exists := body["instructions"]; exists {
		if instr, ok := rawInstr.(string); ok {
			rec.Instructions = instr
		} else {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/instructions", Message: "instructions must be a string"})
		}
	}
	if rawModels, exists := body["models"]; exists {
		modelsJSON, err := encodeModelsJSON(rawModels)
		if err != nil {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/models", Message: err.Error()})
		} else {
			rec.ModelsJSON = modelsJSON
		}
	}
	if rawComp, exists := body["computer_id"]; exists {
		if rawComp == nil {
			rec.ComputerID = ""
		} else if compID, ok := rawComp.(string); ok {
			rec.ComputerID = strings.TrimSpace(compID)
		} else {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/computer_id", Message: "computer_id must be a string"})
		}
	}
	if rawPlace, exists := body["placement"]; exists {
		place, ok := rawPlace.(string)
		place = strings.ToLower(strings.TrimSpace(place))
		if !ok {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/placement", Message: "placement must be a string"})
		} else if _, valid := validPlacements[place]; !valid {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/placement", Message: "placement must be one of local, cloud, hybrid"})
		} else {
			rec.Placement = place
		}
	}
	if rawMode, exists := body["approval_mode"]; exists {
		mode, ok := rawMode.(string)
		mode = strings.ToLower(strings.TrimSpace(mode))
		if !ok {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/approval_mode", Message: "approval_mode must be a string"})
		} else if _, valid := validApprovalModes[mode]; !valid {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/approval_mode", Message: "invalid approval_mode"})
		} else {
			rec.ApprovalMode = mode
		}
	}
	if rawMem, exists := body["memory_on"]; exists {
		memOn, ok := rawMem.(bool)
		if !ok {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/memory_on", Message: "memory_on must be a boolean"})
		} else {
			rec.MemoryOn = memOn
		}
	}
	if len(fieldErrs) > 0 {
		writeValidationError(w, r, fieldErrs)
		return
	}

	rec.Version++
	if err := s.repos.Bots.Put(r.Context(), rec); err != nil {
		httpx.FromError(w, r, err)
		return
	}

	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "bot_updated", "updateBot", http.StatusOK)
	_ = (gen.UpdateBot200JSONResponse{Body: botRecordToGen(rec)}).VisitUpdateBotResponse(w)
}

// DeleteBot implements DELETE /api/v1/bots/{botId}.
func (s *Server) DeleteBot(w http.ResponseWriter, r *http.Request, botId string, _ gen.DeleteBotParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "admin", "deleteBot")
	if !ok {
		return
	}
	id := strings.TrimSpace(botId)
	if err := s.repos.Bots.Delete(r.Context(), id); err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, id, "", "bot_deleted", "deleteBot", http.StatusNoContent)
	_ = (gen.DeleteBot204Response{}).VisitDeleteBotResponse(w)
}

// PutBotInstructions implements PUT /api/v1/bots/{botId}/instructions.
func (s *Server) PutBotInstructions(w http.ResponseWriter, r *http.Request, botId string, _ gen.PutBotInstructionsParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "write", "putBotInstructions")
	if !ok {
		return
	}
	var body gen.PutBotInstructionsJSONRequestBody
	if !decodeJSONBody(w, r, &body, false) {
		return
	}
	raw, found := firstPresent(body, "instructions", "soul", "content")
	if !found {
		writeValidationError(w, r, []httpx.FieldError{{Field: "/instructions", Message: "instructions is required"}})
		return
	}
	instr, ok := raw.(string)
	if !ok {
		writeValidationError(w, r, []httpx.FieldError{{Field: "/instructions", Message: "instructions must be a string"}})
		return
	}

	rec, err := s.repos.Bots.Get(r.Context(), strings.TrimSpace(botId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	rec.Instructions = instr
	rec.Version++
	if err := s.repos.Bots.Put(r.Context(), rec); err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "instructions_updated", "putBotInstructions", http.StatusOK)
	_ = (gen.PutBotInstructions200JSONResponse{Body: botRecordToGen(rec)}).VisitPutBotInstructionsResponse(w)
}

// GetBotGrants implements GET /api/v1/bots/{botId}/grants.
func (s *Server) GetBotGrants(w http.ResponseWriter, r *http.Request, botId string) {
	ident, ok := s.authorizeRequest(w, r, "bot", "read", "getBotGrants")
	if !ok {
		return
	}
	rec, err := s.repos.Bots.Get(r.Context(), strings.TrimSpace(botId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if _, err := s.listBotGrants(r.Context(), ident.AccountID, rec.ID); err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "ok", "getBotGrants", http.StatusOK)
	_ = (gen.GetBotGrants200JSONResponse{Body: botRecordToGen(rec)}).VisitGetBotGrantsResponse(w)
}

// PutBotGrants implements PUT /api/v1/bots/{botId}/grants.
func (s *Server) PutBotGrants(w http.ResponseWriter, r *http.Request, botId string, _ gen.PutBotGrantsParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "admin", "putBotGrants")
	if !ok {
		return
	}
	var body gen.PutBotGrantsJSONRequestBody
	if !decodeJSONBody(w, r, &body, false) {
		return
	}

	rawGrants, hasGrants := body["grants"]
	if !hasGrants {
		rawGrants, hasGrants = body["items"]
	}
	if !hasGrants || rawGrants == nil {
		writeValidationError(w, r, []httpx.FieldError{{Field: "/grants", Message: "grants array is required"}})
		return
	}
	grants, fieldErrs := parseGrantsPayload(rawGrants)
	if len(fieldErrs) > 0 {
		writeValidationError(w, r, fieldErrs)
		return
	}

	rec, err := s.repos.Bots.Get(r.Context(), strings.TrimSpace(botId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if err := s.replaceBotGrants(r.Context(), ident.AccountID, rec.ID, grants); err != nil {
		httpx.FromError(w, r, err)
		return
	}
	rec.Version++
	if err := s.repos.Bots.Put(r.Context(), rec); err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "grants_updated", "putBotGrants", http.StatusOK)
	_ = (gen.PutBotGrants200JSONResponse{Body: botRecordToGen(rec)}).VisitPutBotGrantsResponse(w)
}

// SetBotPlacement implements PUT /api/v1/bots/{botId}/placement.
func (s *Server) SetBotPlacement(w http.ResponseWriter, r *http.Request, botId string, _ gen.SetBotPlacementParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "admin", "setBotPlacement")
	if !ok {
		return
	}
	var body gen.SetBotPlacementJSONRequestBody
	if !decodeJSONBody(w, r, &body, false) {
		return
	}
	rawPlace, exists := body["placement"]
	place, okStr := rawPlace.(string)
	place = strings.ToLower(strings.TrimSpace(place))
	if !exists || !okStr {
		writeValidationError(w, r, []httpx.FieldError{{Field: "/placement", Message: "placement is required"}})
		return
	}
	if _, valid := validPlacements[place]; !valid {
		writeValidationError(w, r, []httpx.FieldError{{Field: "/placement", Message: "placement must be one of local, cloud, hybrid"}})
		return
	}

	rec, err := s.repos.Bots.Get(r.Context(), strings.TrimSpace(botId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	rec.Placement = place
	if rawComp, exists := body["computer_id"]; exists {
		if rawComp == nil {
			rec.ComputerID = ""
		} else if compID, ok := rawComp.(string); ok {
			rec.ComputerID = strings.TrimSpace(compID)
		} else {
			writeValidationError(w, r, []httpx.FieldError{{Field: "/computer_id", Message: "computer_id must be a string"}})
			return
		}
	}
	rec.Version++
	if err := s.repos.Bots.Put(r.Context(), rec); err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "placement_updated", "setBotPlacement", http.StatusOK)
	_ = (gen.SetBotPlacement200JSONResponse{Body: botRecordToGen(rec)}).VisitSetBotPlacementResponse(w)
}

// ExportBot implements POST /api/v1/bots/{botId}/export.
func (s *Server) ExportBot(w http.ResponseWriter, r *http.Request, botId string, _ gen.ExportBotParams) {
	ident, ok := s.authorizeRequest(w, r, "bot", "read", "exportBot")
	if !ok {
		return
	}
	var body gen.ExportBotJSONRequestBody
	if !decodeJSONBody(w, r, &body, true) {
		return
	}
	rec, err := s.repos.Bots.Get(r.Context(), strings.TrimSpace(botId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.ID, "", "bot_exported", "exportBot", http.StatusOK)
	_ = (gen.ExportBot200JSONResponse{Body: botRecordToGen(rec)}).VisitExportBotResponse(w)
}

// ListConversations implements GET /api/v1/bots/{botId}/conversations.
func (s *Server) ListConversations(w http.ResponseWriter, r *http.Request, botId string, params gen.ListConversationsParams) {
	ident, ok := s.authorizeRequest(w, r, "conversation", "read", "listConversations")
	if !ok {
		return
	}
	id := strings.TrimSpace(botId)
	if _, err := s.repos.Bots.Get(r.Context(), id); err != nil {
		httpx.FromError(w, r, err)
		return
	}
	opts, err := parseListOpts(params.Cursor, params.Limit)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	opts.Filter = map[string]string{"bot_id": id}

	page, err := s.repos.Conversations.List(r.Context(), opts)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.Conversation, 0, len(page.Items))
	for _, rec := range page.Items {
		items = append(items, conversationRecordToGen(rec))
	}
	httpx.WriteNextLink(w, r, page.NextCursor)

	var resp gen.ListConversations200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, id, "", "ok", "listConversations", http.StatusOK)
	_ = resp.VisitListConversationsResponse(w)
}

// CreateConversation implements POST /api/v1/bots/{botId}/conversations.
func (s *Server) CreateConversation(w http.ResponseWriter, r *http.Request, botId string, _ gen.CreateConversationParams) {
	ident, ok := s.authorizeRequest(w, r, "conversation", "write", "createConversation")
	if !ok {
		return
	}
	var body gen.CreateConversationJSONRequestBody
	if !decodeJSONBody(w, r, &body, true) {
		return
	}

	id := strings.TrimSpace(botId)
	if _, err := s.repos.Bots.Get(r.Context(), id); err != nil {
		httpx.FromError(w, r, err)
		return
	}

	kind := "direct"
	var fieldErrs []httpx.FieldError
	if rawKind, exists := body["kind"]; exists && rawKind != nil {
		k, okStr := rawKind.(string)
		k = strings.ToLower(strings.TrimSpace(k))
		if !okStr {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/kind", Message: "kind must be a string"})
		} else if k != "" {
			if _, valid := validConversationKinds[k]; !valid {
				fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/kind", Message: "kind must be one of direct, channel, thread, routine"})
			} else {
				kind = k
			}
		}
	}

	title := ""
	if rawTitle, exists := body["title"]; exists && rawTitle != nil {
		t, okStr := rawTitle.(string)
		if !okStr {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/title", Message: "title must be a string"})
		} else if len(strings.TrimSpace(t)) > defaultMaxTitleLen {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/title", Message: "title exceeds 256 characters"})
		} else {
			title = strings.TrimSpace(t)
		}
	}

	parentID := ""
	if rawParent, exists := body["parent_id"]; exists && rawParent != nil {
		p, okStr := rawParent.(string)
		if !okStr {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/parent_id", Message: "parent_id must be a string"})
		} else {
			parentID = strings.TrimSpace(p)
		}
	}

	channelID := ""
	if rawChannel, exists := body["channel_id"]; exists && rawChannel != nil {
		c, okStr := rawChannel.(string)
		if !okStr {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/channel_id", Message: "channel_id must be a string"})
		} else {
			channelID = strings.TrimSpace(c)
		}
	}

	convID := newULID(s.clock)
	if rawID, exists := body["id"]; exists && rawID != nil {
		cid, okStr := rawID.(string)
		cid = strings.TrimSpace(cid)
		if !okStr || !isSafeHeaderToken(cid) {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/id", Message: "id must be a valid identifier"})
		} else {
			convID = cid
		}
	}

	if len(fieldErrs) > 0 {
		writeValidationError(w, r, fieldErrs)
		return
	}

	rec := app.ConversationRecord{
		ID:        convID,
		AccountID: ident.AccountID,
		BotID:     id,
		ChannelID: channelID,
		Kind:      kind,
		Title:     title,
		ParentID:  parentID,
		CreatedAt: s.clock.Now().UTC(),
	}
	if err := s.repos.Conversations.Put(r.Context(), rec); err != nil {
		httpx.FromError(w, r, err)
		return
	}

	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, id, "", "conversation_created", "createConversation", http.StatusOK)
	_ = (gen.CreateConversation200JSONResponse{Body: conversationRecordToGen(rec)}).VisitCreateConversationResponse(w)
}

// GetConversation implements GET /api/v1/conversations/{conversationId}.
func (s *Server) GetConversation(w http.ResponseWriter, r *http.Request, conversationId string) {
	ident, ok := s.authorizeRequest(w, r, "conversation", "read", "getConversation")
	if !ok {
		return
	}
	rec, err := s.repos.Conversations.Get(r.Context(), strings.TrimSpace(conversationId))
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, rec.BotID, "", "ok", "getConversation", http.StatusOK)
	_ = (gen.GetConversation200JSONResponse{Body: conversationRecordToGen(rec)}).VisitGetConversationResponse(w)
}

func (s *Server) buildNewBotRecord(accountID string, body map[string]any) (app.BotRecord, []httpx.FieldError) {
	var fieldErrs []httpx.FieldError

	rawName, _ := body["name"].(string)
	name := strings.TrimSpace(rawName)
	if name == "" || len(name) > defaultMaxBotNameLen {
		fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/name", Message: "name is required and must be at most 128 characters"})
	}

	botID := newULID(s.clock)
	if rawID, exists := body["id"]; exists && rawID != nil {
		idStr, ok := rawID.(string)
		idStr = strings.TrimSpace(idStr)
		if !ok || !isSafeHeaderToken(idStr) {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/id", Message: "id must be a valid identifier"})
		} else {
			botID = idStr
		}
	}

	avatar := ""
	if rawAvatar, exists := body["avatar"]; exists && rawAvatar != nil {
		if a, ok := rawAvatar.(string); ok {
			avatar = strings.TrimSpace(a)
		} else {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/avatar", Message: "avatar must be a string"})
		}
	}

	instructions := ""
	if rawInstr, exists := body["instructions"]; exists && rawInstr != nil {
		if ins, ok := rawInstr.(string); ok {
			instructions = ins
		} else {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/instructions", Message: "instructions must be a string"})
		}
	}

	modelsJSON := "{}"
	if rawModels, exists := body["models"]; exists && rawModels != nil {
		encoded, err := encodeModelsJSON(rawModels)
		if err != nil {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/models", Message: err.Error()})
		} else {
			modelsJSON = encoded
		}
	}

	computerID := ""
	if rawComp, exists := body["computer_id"]; exists && rawComp != nil {
		if c, ok := rawComp.(string); ok {
			computerID = strings.TrimSpace(c)
		} else {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/computer_id", Message: "computer_id must be a string"})
		}
	}

	placement := "local"
	if rawPlace, exists := body["placement"]; exists && rawPlace != nil {
		p, ok := rawPlace.(string)
		p = strings.ToLower(strings.TrimSpace(p))
		if !ok {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/placement", Message: "placement must be a string"})
		} else if p != "" {
			if _, valid := validPlacements[p]; !valid {
				fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/placement", Message: "placement must be one of local, cloud, hybrid"})
			} else {
				placement = p
			}
		}
	}

	approvalMode := "normal"
	if rawMode, exists := body["approval_mode"]; exists && rawMode != nil {
		m, ok := rawMode.(string)
		m = strings.ToLower(strings.TrimSpace(m))
		if !ok {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/approval_mode", Message: "approval_mode must be a string"})
		} else if m != "" {
			if _, valid := validApprovalModes[m]; !valid {
				fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/approval_mode", Message: "invalid approval_mode"})
			} else {
				approvalMode = m
			}
		}
	}

	memoryOn := true
	if rawMem, exists := body["memory_on"]; exists && rawMem != nil {
		if b, ok := rawMem.(bool); ok {
			memoryOn = b
		} else {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: "/memory_on", Message: "memory_on must be a boolean"})
		}
	}

	return app.BotRecord{
		ID:           botID,
		AccountID:    accountID,
		Name:         name,
		Avatar:       avatar,
		Instructions: instructions,
		ModelsJSON:   modelsJSON,
		ComputerID:   computerID,
		Placement:    placement,
		ApprovalMode: approvalMode,
		MemoryOn:     memoryOn,
		Version:      1,
		CreatedAt:    s.clock.Now().UTC(),
	}, fieldErrs
}

type botGrantEntry struct {
	ID   string
	Kind string
	Ref  string
}

func parseGrantsPayload(raw any) ([]botGrantEntry, []httpx.FieldError) {
	if raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, []httpx.FieldError{{Field: "/grants", Message: "grants must be an array"}}
	}
	var (
		out       = make([]botGrantEntry, 0, len(arr))
		fieldErrs []httpx.FieldError
	)
	for i, elem := range arr {
		m, ok := elem.(map[string]any)
		if !ok {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: fmt.Sprintf("/grants/%d", i), Message: "grant must be an object"})
			continue
		}
		kind, _ := m["kind"].(string)
		ref, _ := m["ref"].(string)
		id, _ := m["id"].(string)
		kind = strings.TrimSpace(kind)
		ref = strings.TrimSpace(ref)
		if kind == "" {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: fmt.Sprintf("/grants/%d/kind", i), Message: "kind is required"})
		}
		if ref == "" {
			fieldErrs = append(fieldErrs, httpx.FieldError{Field: fmt.Sprintf("/grants/%d/ref", i), Message: "ref is required"})
		}
		out = append(out, botGrantEntry{ID: strings.TrimSpace(id), Kind: kind, Ref: ref})
	}
	return out, fieldErrs
}

func (s *Server) listBotGrants(ctx context.Context, accountID, botID string) ([]botGrantEntry, error) {
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, kind, ref
		FROM bot_grants
		WHERE account_id = ?1 AND bot_id = ?2
		ORDER BY id ASC
	`, accountID, botID)
	if err != nil {
		return nil, fmt.Errorf("localapi: list bot grants: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []botGrantEntry
	for rows.Next() {
		var g botGrantEntry
		if err := rows.Scan(&g.ID, &g.Kind, &g.Ref); err != nil {
			return nil, fmt.Errorf("localapi: scan bot grant: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Server) replaceBotGrants(ctx context.Context, accountID, botID string, grants []botGrantEntry) error {
	if s.db == nil {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("localapi: begin bot grants tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM bot_grants WHERE account_id = ?1 AND bot_id = ?2`, accountID, botID); err != nil {
		return fmt.Errorf("localapi: delete bot grants: %w", err)
	}
	for _, g := range grants {
		gid := g.ID
		if gid == "" {
			gid = newULID(s.clock)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO bot_grants (id, account_id, bot_id, kind, ref)
			VALUES (?1, ?2, ?3, ?4, ?5)
		`, gid, accountID, botID, g.Kind, g.Ref); err != nil {
			return fmt.Errorf("localapi: insert bot grant: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("localapi: commit bot grants tx: %w", err)
	}
	return nil
}

func (s *Server) inTx(ctx context.Context, fn func(context.Context) error) error {
	if s.tx != nil {
		return s.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func botRecordToGen(rec app.BotRecord) gen.Bot {
	id := rec.ID
	name := rec.Name
	instr := rec.Instructions
	place := rec.Placement
	mode := rec.ApprovalMode
	mem := rec.MemoryOn
	ver := rec.Version

	var models any = map[string]any{}
	if strings.TrimSpace(rec.ModelsJSON) != "" {
		var parsed any
		if err := json.Unmarshal([]byte(rec.ModelsJSON), &parsed); err == nil && parsed != nil {
			models = parsed
		}
	}

	b := gen.Bot{
		Id:           &id,
		Name:         &name,
		Instructions: &instr,
		Models:       models,
		Placement:    &place,
		ApprovalMode: &mode,
		MemoryOn:     &mem,
		Version:      &ver,
	}
	if rec.Avatar != "" {
		avatar := rec.Avatar
		b.Avatar = &avatar
	}
	if rec.ComputerID != "" {
		comp := rec.ComputerID
		b.ComputerId = &comp
	}
	if !rec.CreatedAt.IsZero() {
		created := rec.CreatedAt.UTC()
		b.CreatedAt = &created
	}
	if rec.DeletedAt != nil && !rec.DeletedAt.IsZero() {
		deleted := rec.DeletedAt.UTC()
		b.DeletedAt = &deleted
	}
	return b
}

func conversationRecordToGen(rec app.ConversationRecord) gen.Conversation {
	id := rec.ID
	kind := rec.Kind
	c := gen.Conversation{
		Id:   &id,
		Kind: &kind,
	}
	if rec.BotID != "" {
		botID := rec.BotID
		c.BotId = &botID
	}
	if rec.ChannelID != "" {
		chanID := rec.ChannelID
		c.ChannelId = &chanID
	}
	if rec.Title != "" {
		title := rec.Title
		c.Title = &title
	}
	if rec.ParentID != "" {
		parentID := rec.ParentID
		c.ParentId = &parentID
	}
	if !rec.CreatedAt.IsZero() {
		created := rec.CreatedAt.UTC()
		c.CreatedAt = &created
	}
	return c
}

func runRecordToGen(rec app.RunRecord) gen.Run {
	id := rec.ID
	botID := rec.BotID
	convID := rec.ConversationID
	origin := rec.Origin
	status := rec.Status
	fence := rec.Fence

	out := gen.Run{
		Id:             &id,
		BotId:          &botID,
		ConversationId: &convID,
		Origin:         &origin,
		Status:         &status,
		Fence:          &fence,
	}
	if rec.ParentRun != "" {
		parent := rec.ParentRun
		out.ParentRun = &parent
	}
	if strings.TrimSpace(rec.UsageJSON) != "" {
		var usage any
		if err := json.Unmarshal([]byte(rec.UsageJSON), &usage); err == nil && usage != nil {
			out.Usage = usage
		}
	}
	if !rec.StartedAt.IsZero() {
		started := rec.StartedAt.UTC()
		out.StartedAt = &started
	}
	if rec.EndedAt != nil && !rec.EndedAt.IsZero() {
		ended := rec.EndedAt.UTC()
		out.EndedAt = &ended
	}
	return out
}

func parseListOpts(cursor *gen.Cursor, limit *gen.Limit) (ports.ListOpts, error) {
	opts := ports.ListOpts{Limit: httpx.DefaultLimit}
	if cursor != nil {
		opts.Cursor = strings.TrimSpace(*cursor)
	}
	if limit != nil {
		if *limit < 1 || *limit > httpx.MaxLimit {
			return ports.ListOpts{}, fmt.Errorf("%w: limit must be between 1 and %d", ports.ErrInvalidInput, httpx.MaxLimit)
		}
		opts.Limit = *limit
	}
	return opts, nil
}

func decodeJSONBody[T ~map[string]any](w http.ResponseWriter, r *http.Request, dst *T, allowEmpty bool) bool {
	if r == nil || r.Body == nil {
		if allowEmpty {
			*dst = make(T)
			return true
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return false
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) && allowEmpty {
			*dst = make(T)
			return true
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, err)
			return false
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, fmt.Errorf("decode json body: %w", err))
		return false
	}
	if *dst == nil {
		if allowEmpty {
			*dst = make(T)
			return true
		}
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("json body must be an object"))
		return false
	}
	// Reject trailing garbage after the first JSON value.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unexpected trailing tokens in json body"))
		return false
	}
	return true
}

func writeValidationError(w http.ResponseWriter, r *http.Request, errs []httpx.FieldError) {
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

func encodeModelsJSON(raw any) (string, error) {
	switch v := raw.(type) {
	case map[string]any:
		b, err := json.Marshal(v)
		if err != nil {
			return "", fmt.Errorf("marshal models: %w", err)
		}
		return string(b), nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return "{}", nil
		}
		var check map[string]any
		if err := json.Unmarshal([]byte(trimmed), &check); err != nil {
			return "", errors.New("models must be a JSON object")
		}
		return trimmed, nil
	default:
		return "", errors.New("models must be an object")
	}
}

func firstPresent(m map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	return nil, false
}

func optionalInt64Field(m map[string]any, keys ...string) (val int64, present bool, ok bool) {
	raw, exists := firstPresent(m, keys...)
	if !exists || raw == nil {
		return 0, false, true
	}
	switch v := raw.(type) {
	case float64:
		if float64(int64(v)) != v {
			return 0, true, false
		}
		return int64(v), true, true
	case int64:
		return v, true, true
	case int:
		return int64(v), true, true
	default:
		return 0, true, false
	}
}

// repoAuditRecorder persists pre-dispatch tool audit entries into SQLite's
// audit_events repository.
type repoAuditRecorder struct {
	repo  ports.AuditEventRepo[app.AuditEventRecord]
	clock ports.Clock
}

func (r *repoAuditRecorder) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	id := strings.TrimSpace(entry.ID)
	if id == "" {
		id = newULID(r.clock)
	}
	at := entry.At
	if at.IsZero() {
		at = r.clock.Now().UTC()
	}
	acct := entry.AccountID
	if acct == "" {
		if a, ok := ports.AccountFromContext(ctx); ok {
			acct = a
		}
	}
	rec := app.AuditEventRecord{
		ID:        id,
		AccountID: acct,
		At:        at,
		Actor:     entry.Origin,
		BotID:     entry.BotID,
		RunID:     entry.RunID,
		Action:    entry.ToolName,
		Kind:      string(entry.Kind),
		Target:    entry.CallID,
		RuleID:    entry.Decision.RuleID,
		Outcome:   entry.Outcome,
	}
	if err := r.repo.Put(ports.WithAccount(ctx, acct), rec); err != nil {
		return "", err
	}
	return id, nil
}

// memoryIdempotencyRepo implements a concurrency-safe, tenant-scoped in-memory
// ports.Repo[httpx.IdempotencyRecord] for local mutation idempotency.
type memoryIdempotencyRepo struct {
	mu      sync.RWMutex
	records map[string]map[string]httpx.IdempotencyRecord
}

func newMemoryIdempotencyRepo() *memoryIdempotencyRepo {
	return &memoryIdempotencyRepo{
		records: make(map[string]map[string]httpx.IdempotencyRecord),
	}
}

func (m *memoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	bucket := m.records[acct]
	rec, ok := bucket[id]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (m *memoryIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	bucket := m.records[acct]
	ids := make([]string, 0, len(bucket))
	for id := range bucket {
		if opts.Cursor == "" || id > opts.Cursor {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	limit := opts.NormalizeLimit()
	var next string
	if len(ids) > limit {
		ids = ids[:limit]
		next = ids[limit-1]
	}
	items := make([]httpx.IdempotencyRecord, 0, len(ids))
	for _, id := range ids {
		items = append(items, httpx.CloneIdempotencyRecord(bucket[id]))
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items, NextCursor: next}, nil
}

func (m *memoryIdempotencyRepo) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: idempotency id required", ports.ErrInvalidInput)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket := m.records[acct]
	if bucket == nil {
		bucket = make(map[string]httpx.IdempotencyRecord)
		m.records[acct] = bucket
	}
	item.AccountID = acct
	bucket[item.ID] = httpx.CloneIdempotencyRecord(item)
	return nil
}

func (m *memoryIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket := m.records[acct]
	if _, ok := bucket[id]; !ok {
		return ports.ErrNotFound
	}
	delete(bucket, id)
	return nil
}

// Monotonic 26-character Crockford Base32 ULID generator (RFC / ULID spec).
const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu   sync.Mutex
	lastMS   uint64
	lastRand [10]byte
)

func newULID(clk ports.Clock) string {
	now := time.Now().UTC()
	if clk != nil {
		now = clk.Now().UTC()
	}
	ms := uint64(now.UnixMilli())

	ulidMu.Lock()
	var entropy [10]byte
	if ms == lastMS {
		entropy = lastRand
		for i := len(entropy) - 1; i >= 0; i-- {
			entropy[i]++
			if entropy[i] != 0 {
				break
			}
		}
		lastRand = entropy
	} else {
		_, _ = rand.Read(entropy[:])
		lastMS = ms
		lastRand = entropy
	}
	ulidMu.Unlock()

	var b [16]byte
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	copy(b[6:], entropy[:])

	var out [26]byte
	out[0] = ulidAlphabet[(b[0]&224)>>5]
	out[1] = ulidAlphabet[b[0]&31]
	out[2] = ulidAlphabet[(b[1]&248)>>3]
	out[3] = ulidAlphabet[((b[1]&7)<<2)|((b[2]&192)>>6)]
	out[4] = ulidAlphabet[(b[2]&62)>>1]
	out[5] = ulidAlphabet[((b[2]&1)<<4)|((b[3]&240)>>4)]
	out[6] = ulidAlphabet[((b[3]&15)<<1)|((b[4]&128)>>7)]
	out[7] = ulidAlphabet[(b[4]&124)>>2]
	out[8] = ulidAlphabet[((b[4]&3)<<3)|((b[5]&224)>>5)]
	out[9] = ulidAlphabet[b[5]&31]
	out[10] = ulidAlphabet[(b[6]&248)>>3]
	out[11] = ulidAlphabet[((b[6]&7)<<2)|((b[7]&192)>>6)]
	out[12] = ulidAlphabet[(b[7]&62)>>1]
	out[13] = ulidAlphabet[((b[7]&1)<<4)|((b[8]&240)>>4)]
	out[14] = ulidAlphabet[((b[8]&15)<<1)|((b[9]&128)>>7)]
	out[15] = ulidAlphabet[(b[9]&124)>>2]
	out[16] = ulidAlphabet[((b[9]&3)<<3)|((b[10]&224)>>5)]
	out[17] = ulidAlphabet[b[10]&31]
	out[18] = ulidAlphabet[(b[11]&248)>>3]
	out[19] = ulidAlphabet[((b[11]&7)<<2)|((b[12]&192)>>6)]
	out[20] = ulidAlphabet[(b[12]&62)>>1]
	out[21] = ulidAlphabet[((b[12]&1)<<4)|((b[13]&240)>>4)]
	out[22] = ulidAlphabet[((b[13]&15)<<1)|((b[14]&128)>>7)]
	out[23] = ulidAlphabet[(b[14]&124)>>2]
	out[24] = ulidAlphabet[((b[14]&3)<<3)|((b[15]&224)>>5)]
	out[25] = ulidAlphabet[b[15]&31]
	return string(out[:])
}
