package assignments

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/roster/delegate"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// RepoNameHandler is the key used to register the assignments Handler on
// `app.App.Repos` for inspection and composition.
const RepoNameHandler = "cloud.api.assignments"

type strictBridge struct {
	gen.StrictServerInterface
	handler *Handler
}

func (b *strictBridge) ListAssignments(ctx context.Context, req gen.ListAssignmentsRequestObject) (gen.ListAssignmentsResponseObject, error) {
	return b.handler.ListAssignments(ctx, req)
}

func (b *strictBridge) CreateAssignment(ctx context.Context, req gen.CreateAssignmentRequestObject) (gen.CreateAssignmentResponseObject, error) {
	return b.handler.CreateAssignment(ctx, req)
}

func (b *strictBridge) GetAssignment(ctx context.Context, req gen.GetAssignmentRequestObject) (gen.GetAssignmentResponseObject, error) {
	return b.handler.GetAssignment(ctx, req)
}

func (b *strictBridge) CancelAssignment(ctx context.Context, req gen.CancelAssignmentRequestObject) (gen.CancelAssignmentResponseObject, error) {
	return b.handler.CancelAssignment(ctx, req)
}

type assignmentServer struct {
	gen.ServerInterface
	strict gen.ServerInterface

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h's four strict-server assignment operations onto base
// while delegating every other OpenAPI operation to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newAssignmentServer(base, h, nil)
	s.resolve()
	return s
}

func newAssignmentServer(base gen.ServerInterface, h *Handler, a *app.App) *assignmentServer {
	if prev, ok := base.(*assignmentServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	strict := gen.NewStrictHandlerWithOptions(&strictBridge{handler: h}, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.FromError(w, r, err)
		},
	})
	return &assignmentServer{
		strict: strict,
		base:   base,
		app:    a,
	}
}

func (s *assignmentServer) resolve() {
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

func (s *assignmentServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *assignmentServer) ListAssignments(w http.ResponseWriter, r *http.Request, params gen.ListAssignmentsParams) {
	s.strict.ListAssignments(w, r, params)
}

func (s *assignmentServer) CreateAssignment(w http.ResponseWriter, r *http.Request, params gen.CreateAssignmentParams) {
	s.strict.CreateAssignment(w, r, params)
}

func (s *assignmentServer) GetAssignment(w http.ResponseWriter, r *http.Request, id string) {
	s.strict.GetAssignment(w, r, id)
}

func (s *assignmentServer) CancelAssignment(w http.ResponseWriter, r *http.Request, id string, params gen.CancelAssignmentParams) {
	s.strict.CancelAssignment(w, r, id, params)
}

// loopAuditAdapter bridges *audit.Recorder to loop.AuditRecorder for delegate.Service.
type loopAuditAdapter struct {
	rec *audit.Recorder
}

func (a loopAuditAdapter) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	if a.rec == nil {
		return "", nil
	}
	outcome := "allow"
	switch entry.Outcome {
	case "denied", "deny":
		outcome = "deny"
	case "ask":
		outcome = "ask"
	case "error":
		outcome = "error"
	}
	ev, err := a.rec.Record(ctx, audit.Entry{
		AccountID: entry.AccountID,
		At:        entry.At,
		Actor:     entry.Origin,
		BotID:     entry.BotID,
		RunID:     entry.RunID,
		Tool:      entry.ToolName,
		Kind:      entry.Kind,
		Target:    "assignment",
		RuleID:    entry.Decision.RuleID,
		Outcome:   outcome,
	})
	if err != nil {
		return "", err
	}
	return ev.ID, nil
}

// WireApp mounts the four A2A assignment OpenAPI operations onto hugo-cloud's
// API App from `cmd/hugo-cloud/wire.go` whenever `core.store` and
// `authz.enforcer` are registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return
	}

	rawEnf, ok := a.Repos.Lookup("authz.enforcer")
	if !ok {
		return
	}
	enf, ok := rawEnf.(*enforcer.Enforcer)
	if !ok || enf == nil {
		return
	}

	botDialect := bots.DialectPostgres
	devDialect := devices.DialectPostgres
	if store.Dialect() == corestore.DialectSQLite {
		botDialect = bots.DialectSQLite
		devDialect = devices.DialectSQLite
	}

	botStore, err := bots.New(store.DB(), botDialect, bots.WithLogger(a.Logger), bots.WithClock(a.Clock))
	if err != nil {
		logWireError(a.Logger, "wire_bots_store_failed")
		return
	}
	devStore, err := devices.NewStore(store.DB(), devDialect, devices.WithLogger(a.Logger), devices.WithClock(a.Clock))
	if err != nil {
		logWireError(a.Logger, "wire_devices_store_failed")
		return
	}

	var policyAudit *audit.Recorder
	var delegateAudit loop.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		policyAudit = audit.New(appStore.AuditChain(), audit.WithClock(a.Clock), audit.WithLogger(a.Logger), audit.WithTelemetry(a.Telemetry))
		delegateAudit = loopAuditAdapter{rec: policyAudit}
	}

	cmds := a.Commands
	if cmds == nil {
		cmds = lease.NewCommandAdapter(devStore.Commands)
	}

	leaseMgr, err := lease.NewManager(lease.Config{
		Repo:      devStore.BotLeases,
		Tx:        devStore.Tx,
		Commands:  cmds,
		Devices:   devStore.Devices,
		Bus:       a.Bus,
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
		Logger:    a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_lease_manager_failed")
		return
	}

	delegateSvc, err := delegate.NewService(delegate.Config{
		Assignments:    botStore.Assignments(),
		Bots:           botStore.Bots(),
		Runs:           botStore.Runs(),
		BotGrants:      botStore.BotGrants(),
		ChannelMembers: botStore.ChannelMembers(),
		Tx:             botStore,
		Clock:          a.Clock,
		Bus:            a.Bus,
		Audit:          delegateAudit,
		Authorizer:     enf,
		Telemetry:      a.Telemetry,
		Logger:         a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_delegate_service_failed")
		return
	}

	var payloadStore PayloadStore
	if rawPayloads, ok := a.Repos.Lookup(capabilities.RepoNameAssignmentPayloads); ok {
		if ps, ok := rawPayloads.(PayloadStore); ok {
			payloadStore = ps
		}
	}
	if payloadStore == nil {
		capDialect := capabilities.DialectPostgres
		if store.Dialect() == corestore.DialectSQLite {
			capDialect = capabilities.DialectSQLite
		}
		if capStore, capErr := capabilities.NewFromGORM(store.DB(), capDialect, capabilities.WithLogger(a.Logger), capabilities.WithClock(a.Clock)); capErr == nil {
			payloadStore = capStore.AssignmentPayloads()
		}
	}

	h, err := NewHandler(Config{
		Enforcer:    enf,
		Delegate:    delegateSvc,
		Payloads:    payloadStore,
		Leases:      leaseMgr,
		Commands:    cmds,
		Bus:         a.Bus,
		PolicyAudit: policyAudit,
		Clock:       a.Clock,
		Telemetry:   a.Telemetry,
		Logger:      a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_handler_failed")
		return
	}

	srv := newAssignmentServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register(RepoNameHandler, h)
}

func logWireError(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

// Compile-time check that *lease.Manager satisfies LeaseLookup and
// *capabilities.AssignmentPayloadRepo satisfies PayloadStore.
var (
	_ LeaseLookup  = (*lease.Manager)(nil)
	_ PayloadStore = (*capabilities.AssignmentPayloadRepo)(nil)
	_ ports.Clock  = ports.RealClock{}
)
