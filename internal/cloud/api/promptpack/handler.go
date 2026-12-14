// Package promptpack implements the 2 HUGO prompt assembly & diagnostics API
// operations (PreviewPromptAssembly POST /api/v1/prompt-preview and
// GetRunPromptPack GET /api/v1/runs/{runId}/prompt-pack) per
// docs/spec/PROMPTS.md and CAP-AGENT-PIPELINE-04.
package promptpack

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/pipeline"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/assemble"
	"github.com/hugo-ai/hugo/internal/agent/prompts"
	promptreg "github.com/hugo-ai/hugo/internal/agent/prompts/registry"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	promptsapi "github.com/hugo-ai/hugo/internal/cloud/api/prompts"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/promptrenders"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const (
	// RepoNamePromptRenders is the App.Repos key for *promptrenders.Store.
	RepoNamePromptRenders = "store.prompt_renders"
	// RepoNamePromptAssembler is the App.Repos key for *assemble.Assembler.
	RepoNamePromptAssembler = "prompts.assembler"
)

// Config supplies dependencies for the promptpack HTTP Handler.
type Config struct {
	Assembler         *assemble.Assembler
	Renders           *promptrenders.Store
	DB                *gorm.DB
	Enforcer          *authzenforcer.Enforcer
	EnforcerInterface app.Enforcer
	ResolveEnforcer   func() app.Enforcer
	RefusalAuditor    authzenforcer.AuditRecorder
	MaxBodyBytes      int64
	Clock             ports.Clock
	Logger            *slog.Logger
	Telemetry         *telemetry.Providers
}

// Handler serves PreviewPromptAssembly and GetRunPromptPack.
type Handler struct {
	assembler      *assemble.Assembler
	renders        *promptrenders.Store
	db             *gorm.DB
	enforcer       *authzenforcer.Enforcer
	enforcerIface  app.Enforcer
	resolveEnfFn   func() app.Enforcer
	refusalAuditor authzenforcer.AuditRecorder
	maxBodyBytes   int64
	clock          ports.Clock
	logger         *slog.Logger
}

// NewHandler constructs a promptpack Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	asm := cfg.Assembler
	if asm == nil {
		asm = assemble.New(assemble.Config{
			Resolver:  prompts.NewDefaultResolver(),
			Clock:     cfg.Clock,
			Telemetry: cfg.Telemetry,
		})
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = httpx.DefaultMaxBodyBytes
	}
	return &Handler{
		assembler:      asm,
		renders:        cfg.Renders,
		db:             cfg.DB,
		enforcer:       cfg.Enforcer,
		enforcerIface:  cfg.EnforcerInterface,
		resolveEnfFn:   cfg.ResolveEnforcer,
		refusalAuditor: cfg.RefusalAuditor,
		maxBodyBytes:   maxBody,
		clock:          clk,
		logger:         logger,
	}, nil
}

// PreviewPromptAssembly implements POST /api/v1/prompt-preview.
// Dry-run only: NEVER calls any model; scrubs secrets as [secret:<name>].
func (h *Handler) PreviewPromptAssembly(w http.ResponseWriter, r *http.Request) {
	ctx, principal, ok := h.authorizeOperation(w, r, "previewPromptAssembly")
	if !ok {
		return
	}
	var req gen.PromptPreviewRequest
	if !h.decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.BotId) == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/bot_id", Message: "bot_id is required"})
		return
	}

	at := h.clock.Now().UTC()
	if req.At != nil && !req.At.IsZero() {
		at = req.At.UTC()
	}

	hydrated := h.hydratePreviewContext(ctx, principal, req)
	var sampleVars map[string]any
	if req.SampleVars != nil {
		sampleVars = *req.SampleVars
	}
	mergedVars := deepMergeVars(hydrated.vars, sampleVars)
	// When caller overrides Bot.Name in sample_vars without overriding Bot.DisplayName,
	// ensure hydrated Bot.DisplayName does not silently shadow the explicit preview override.
	if sampleBot, ok := sampleVars["Bot"].(map[string]any); ok {
		if rawName, hasName := sampleBot["Name"].(string); hasName && strings.TrimSpace(rawName) != "" {
			if rawDisp, hasDisp := sampleBot["DisplayName"].(string); !hasDisp || strings.TrimSpace(rawDisp) == "" {
				if mergedBot, ok := mergedVars["Bot"].(map[string]any); ok {
					mergedBot["DisplayName"] = strings.TrimSpace(rawName)
				}
			}
		}
	}
	var drafts []string
	if req.DraftOverrideIds != nil {
		drafts = *req.DraftOverrideIds
	}

	pack, err := h.assembler.Assemble(ctx, assemble.Request{
		Scenario: assemble.Scenario(strings.TrimSpace(string(req.Scenario))),
		Scope: collab.PromptScope{
			BotID:     strings.TrimSpace(req.BotId),
			BoardID:   derefStr(req.BoardId),
			ChannelID: derefStr(req.ChannelId),
			RoutineID: derefStr(req.RoutineId),
			TaskSlug:  derefStr(req.TaskSlug),
		},
		Clock: assemble.ClockInput{
			Now:              at,
			ExplicitTimezone: derefStr(req.Timezone),
			BotTimezone:      hydrated.botTimezone,
			AccountTimezone:  hydrated.accountTimezone,
		},
		Vars:             mergedVars,
		DraftOverrideIDs: drafts,
	})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	blocks := make([]gen.PromptBlock, len(pack.Blocks))
	for i, b := range pack.Blocks {
		bytesVal := b.Bytes
		cs := b.Checksum
		toks := b.EstimatedTokens
		reds := b.Redactions
		txt := b.Text
		trunc := b.Truncated
		layers := make([]gen.PromptLayer, len(b.Layers))
		for j, l := range b.Layers {
			ver := l.Version
			layers[j] = gen.PromptLayer{
				Level:      gen.PromptScopeKind(l.ScopeKind),
				OverrideId: l.OverrideID,
				Version:    &ver,
				Mode:       gen.PromptMergeMode(l.Mode),
			}
		}
		blocks[i] = gen.PromptBlock{
			SlotId:          b.SlotID,
			Placement:       gen.PromptPlacement(b.Placement),
			Layers:          &layers,
			Text:            &txt,
			Checksum:        &cs,
			Bytes:           &bytesVal,
			EstimatedTokens: &toks,
			Truncated:       &trunc,
			Redactions:      &reds,
		}
	}

	renderedAt := pack.RenderedAt
	tz := pack.Timezone
	totalToks := pack.TotalEstimatedTokens
	resp := gen.PromptPreviewResponse{
		PackSha:              pack.PackSHA,
		RenderedAt:           &renderedAt,
		Timezone:             &tz,
		Blocks:               blocks,
		TotalEstimatedTokens: &totalToks,
	}
	if len(pack.Warnings) > 0 {
		wCopy := append([]string(nil), pack.Warnings...)
		resp.Warnings = &wCopy
	}
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// GetRunPromptPack implements GET /api/v1/runs/{runId}/prompt-pack.
// Returns the redacted prompt pack metadata for a run in the caller's tenant,
// or 404 for another tenant's run.
func (h *Handler) GetRunPromptPack(w http.ResponseWriter, r *http.Request, runId string) {
	ctx, _, ok := h.authorizeOperation(w, r, "getRunPromptPack")
	if !ok {
		return
	}
	if h.renders == nil {
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("prompt pack not found"))
		return
	}
	summary, rows, err := h.renders.GetRunPack(ctx, runId)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("run prompt pack not found"))
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	blocks := make([]gen.PromptBlock, len(rows))
	for i, row := range rows {
		bytesVal := row.Bytes
		cs := row.SHA256
		toks := row.EstimatedTokens
		reds := row.Redactions
		trunc := row.Truncated
		rawLayers := row.LayersSlice()
		layers := make([]gen.PromptLayer, len(rawLayers))
		for j, l := range rawLayers {
			ver := l.Version
			lcs := l.Checksum
			layers[j] = gen.PromptLayer{
				Level:      gen.PromptScopeKind(l.Level),
				OverrideId: l.OverrideID,
				Version:    &ver,
				Mode:       gen.PromptMergeMode(l.Mode),
				Checksum:   &lcs,
			}
		}
		blocks[i] = gen.PromptBlock{
			SlotId:          row.SlotID,
			Placement:       gen.PromptPlacement(row.Placement),
			Layers:          &layers,
			Checksum:        &cs,
			Bytes:           &bytesVal,
			EstimatedTokens: &toks,
			Truncated:       &trunc,
			Redactions:      &reds,
		}
	}

	resp := gen.RunPromptPack{
		RunId:   summary.RunID,
		PackSha: summary.PromptPackSHA,
		Blocks:  blocks,
	}
	if summary.BotID != "" {
		bid := summary.BotID
		resp.BotId = &bid
	}
	if !summary.CreatedAt.IsZero() {
		ts := summary.CreatedAt
		resp.AssembledAt = &ts
	}
	if summary.PipelineTrace != "" {
		var rawTraces []pipeline.StageTrace
		if err := json.Unmarshal([]byte(summary.PipelineTrace), &rawTraces); err == nil && len(rawTraces) > 0 {
			stages := make([]gen.PipelineStageTrace, len(rawTraces))
			for i, st := range rawTraces {
				dur := int(st.DurationMs)
				stages[i] = gen.PipelineStageTrace{
					Stage:     gen.PromptStage(st.Stage),
					Outcome:   gen.PipelineOutcome(st.Outcome),
					LatencyMs: &dur,
				}
			}
			resp.Stages = &stages
		}
	}
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) authorizeOperation(w http.ResponseWriter, r *http.Request, operation string) (context.Context, authzenforcer.Principal, bool) {
	ctx := r.Context()
	enf := h.resolveEnforcer()
	if enf == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return nil, authzenforcer.Principal{}, false
	}
	principal, ok := authzenforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return nil, authzenforcer.Principal{}, false
	}
	entry, found := gen.LookupOperationAuthz(operation)
	if !found || entry.Obj == "" || entry.Act == "" {
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return nil, authzenforcer.Principal{}, false
	}
	accountID := strings.TrimSpace(principal.AccountID)
	platformAuthz := false
	if ctxAcct, hasCtx := ports.AccountFromContext(ctx); hasCtx && strings.TrimSpace(ctxAcct) != "" && !matchesAccount(principal, ctxAcct) {
		allowed, err := enf.Enforce(ctx, principal.Subject, authzenforcer.PlatformDomain, entry.Obj, entry.Act)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, false
		}
		if !allowed {
			authzenforcer.RejectCrossTenant(w, r, principal, entry.Obj, entry.Act, h.refusalAuditor, h.concreteEnforcer(enf), h.logger)
			return nil, authzenforcer.Principal{}, false
		}
		platformAuthz = true
		accountID = strings.TrimPrefix(strings.TrimSpace(ctxAcct), authzenforcer.AccountDomainPrefix)
	}
	ctx = ports.WithAccount(ctx, accountID)
	if !platformAuthz {
		allowed, err := enf.Enforce(ctx, principal.Subject, principal.Domain(), entry.Obj, entry.Act)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return nil, authzenforcer.Principal{}, false
		}
		if !allowed {
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return nil, authzenforcer.Principal{}, false
		}
	}
	return ctx, principal, true
}

func (h *Handler) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, h.maxBodyBytes+1))
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unable to read request body"))
		return false
	}
	if int64(len(raw)) > h.maxBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodeInvalidRequest, errors.New("request body too large"))
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return false
	}
	return true
}

func (h *Handler) resolveEnforcer() app.Enforcer {
	if h.resolveEnfFn != nil {
		if e := h.resolveEnfFn(); !isNilEnforcer(e) {
			return e
		}
	}
	if !isNilEnforcer(h.enforcerIface) {
		return h.enforcerIface
	}
	if h.enforcer != nil {
		return h.enforcer
	}
	return nil
}

func (h *Handler) concreteEnforcer(e app.Enforcer) *authzenforcer.Enforcer {
	if h.enforcer != nil {
		return h.enforcer
	}
	if ce, ok := e.(*authzenforcer.Enforcer); ok {
		return ce
	}
	return nil
}

func matchesAccount(p authzenforcer.Principal, raw string) bool {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), authzenforcer.AccountDomainPrefix)
	if trimmed == "" || strings.EqualFold(trimmed, strings.TrimSpace(p.AccountID)) {
		return true
	}
	return p.AccountSlug != "" && strings.EqualFold(trimmed, strings.TrimSpace(p.AccountSlug))
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func isNilEnforcer(e app.Enforcer) bool {
	if e == nil {
		return true
	}
	rv := reflect.ValueOf(e)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Slice, reflect.Map, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// --- Server wrapper & wiring ---

type promptPackServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer composes h onto base so PreviewPromptAssembly and GetRunPromptPack
// are served by h while all other operations delegate to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newPromptPackServer(base, h, nil)
	s.resolve()
	return s
}

func newPromptPackServer(base gen.ServerInterface, h *Handler, a *app.App) *promptPackServer {
	if prev, ok := base.(*promptPackServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &promptPackServer{handler: h, base: base, app: a}
}

func (s *promptPackServer) resolve() {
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

func (s *promptPackServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *promptPackServer) PreviewPromptAssembly(w http.ResponseWriter, r *http.Request) {
	s.handler.PreviewPromptAssembly(w, r)
}

func (s *promptPackServer) GetRunPromptPack(w http.ResponseWriter, r *http.Request, runId string) {
	s.handler.GetRunPromptPack(w, r, runId)
}

// WireApp wires PreviewPromptAssembly and GetRunPromptPack onto hugo-cloud's
// API App from cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		rendersStore   *promptrenders.Store
		coreDB         *gorm.DB
		resolver       collab.PromptResolver
		refusalAuditor authzenforcer.AuditRecorder
	)

	if rawRes, ok := a.Repos.Lookup(promptsapi.RepoNamePromptResolver); ok && rawRes != nil {
		if r, ok := rawRes.(*promptreg.Resolver); ok {
			resolver = r
		} else if r, ok := rawRes.(collab.PromptResolver); ok {
			resolver = r
		}
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok && rawCore != nil {
		if cStore, ok := rawCore.(*corestore.Store); ok && cStore != nil && cStore.DB() != nil {
			coreDB = cStore.DB()
			dialect := promptrenders.DialectPostgres
			if cStore.Dialect() == corestore.DialectSQLite {
				dialect = promptrenders.DialectSQLite
			}
			if rs, err := promptrenders.NewFromGORM(cStore.DB(), dialect, promptrenders.WithClock(a.Clock)); err == nil {
				rendersStore = rs
			}
			if appStore, appErr := approvals.OpenGORM(cStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
				refusalAuditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
			}
		}
	}

	asm := assemble.New(assemble.Config{
		Resolver:  resolver,
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
	})

	resolveEnf := func() app.Enforcer {
		if !isNilEnforcer(a.Enforcer) {
			return a.Enforcer
		}
		if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok && rawEnf != nil {
			if e, ok := rawEnf.(app.Enforcer); ok && !isNilEnforcer(e) {
				return e
			}
		}
		return nil
	}

	handler, err := NewHandler(Config{
		Assembler:       asm,
		Renders:         rendersStore,
		DB:              coreDB,
		ResolveEnforcer: resolveEnf,
		RefusalAuditor:  refusalAuditor,
		MaxBodyBytes:    a.Config.MaxBodyBytes,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Telemetry:       a.Telemetry,
	})
	if err != nil {
		return
	}

	srv := newPromptPackServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	if rendersStore != nil {
		a.Repos.Register(RepoNamePromptRenders, rendersStore)
	}
	a.Repos.Register(RepoNamePromptAssembler, asm)
	a.Repos.Register("api.promptpack", handler)
}

var (
	hugodMu      sync.RWMutex
	hugodRenders = map[*botapp.App]*promptrenders.Store{}
)

// RendersForHugodApp returns the *promptrenders.Store wired onto a, or nil if
// WireHugod has not been called for a.
func RendersForHugodApp(a *botapp.App) *promptrenders.Store {
	if a == nil {
		return nil
	}
	hugodMu.RLock()
	defer hugodMu.RUnlock()
	return hugodRenders[a]
}

// WireHugod initializes and retains the local SQLite prompt_renders store on
// hugod without calling AutoMigrate (migrations own schema creation), and
// cleans up on App close (#22).
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	gdb, err := gorm.Open(corestore.NewSQLiteDialectorWithConn(a.Store.DB()), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		return err
	}
	store, err := promptrenders.NewFromGORM(gdb, promptrenders.DialectSQLite, promptrenders.WithClock(a.Clock))
	if err != nil {
		return err
	}
	hugodMu.Lock()
	hugodRenders[a] = store
	hugodMu.Unlock()

	a.AddCloseHook(func(_ context.Context) error {
		hugodMu.Lock()
		delete(hugodRenders, a)
		hugodMu.Unlock()
		return nil
	})
	return nil
}
