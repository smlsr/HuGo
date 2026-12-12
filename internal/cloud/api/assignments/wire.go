package assignments

import (
	"context"
	"errors"
	"fmt"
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

// approvalsGateAdapter bridges ports.Approvals on app.App to delegate.ApprovalGate.
type approvalsGateAdapter struct {
	approvals ports.Approvals
}

func (a approvalsGateAdapter) AwaitApproval(ctx context.Context, req ports.PolicyRequest, decision ports.PolicyDecision) (bool, error) {
	if a.approvals == nil {
		return false, nil
	}
	ans, err := a.approvals.Await(ctx, ports.ApprovalRequest{
		AccountID:      req.AccountID,
		BotID:          req.BotID,
		ConversationID: req.ConversationID,
		RunID:          req.RunID,
		Call:           req.Call,
		Decision:       decision,
		Summary:        decision.Reason,
		Metadata:       req.Metadata,
	})
	if err != nil {
		return false, err
	}
	return ans.Allowed || ans.Kind.Allowed(), nil
}

// WireApp mounts the four A2A assignment OpenAPI operations onto hugo-cloud's
// API App from `cmd/hugo-cloud/wire.go` whenever `core.store` is registered.
// If required authorization (`authz.enforcer`) or audit (`approvals.OpenGORM`)
// dependencies are unavailable once `core.store` is active, WireApp mounts a
// fail-closed 503 handler rather than silently dropping enforcement or audit rows.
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
		mountUnavailable(a, "wire_enforcer_missing", "authorization enforcer unavailable", errors.New("authz.enforcer not registered"))
		return
	}
	enf, ok := rawEnf.(*enforcer.Enforcer)
	if !ok || enf == nil {
		mountUnavailable(a, "wire_enforcer_invalid", "authorization enforcer unavailable", errors.New("authz.enforcer is nil"))
		return
	}

	botDialect := bots.DialectPostgres
	devDialect := devices.DialectPostgres
	capDialect := capabilities.DialectPostgres
	if store.Dialect() == corestore.DialectSQLite {
		botDialect = bots.DialectSQLite
		devDialect = devices.DialectSQLite
		capDialect = capabilities.DialectSQLite
	}

	botStore, err := bots.New(store.DB(), botDialect, bots.WithLogger(a.Logger), bots.WithClock(a.Clock))
	if err != nil {
		mountUnavailable(a, "wire_bots_store_failed", "assignments store unavailable", fmt.Errorf("bots store: %w", err))
		return
	}
	devStore, err := devices.NewStore(store.DB(), devDialect, devices.WithLogger(a.Logger), devices.WithClock(a.Clock))
	if err != nil {
		mountUnavailable(a, "wire_devices_store_failed", "devices store unavailable", fmt.Errorf("devices store: %w", err))
		return
	}

	appStore, appErr := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock))
	if appErr != nil || appStore == nil {
		if appErr == nil {
			appErr = errors.New("approvals store returned nil")
		}
		mountUnavailable(a, "wire_audit_init_failed", "audit store unavailable", fmt.Errorf("approvals/audit store: %w", appErr))
		return
	}
	policyAudit := audit.New(appStore.AuditChain(), audit.WithClock(a.Clock), audit.WithLogger(a.Logger), audit.WithTelemetry(a.Telemetry))
	refusalAuditor := enforcer.NewAuditChainAdapter(appStore.AuditChain())
	delegateAudit := loopAuditAdapter{rec: policyAudit}

	// Share store.DB() with botStore rather than using an uncoordinated separate DB pool.
	capStore, capErr := capabilities.NewFromGORM(store.DB(), capDialect, capabilities.WithLogger(a.Logger), capabilities.WithClock(a.Clock))
	if capErr != nil || capStore == nil {
		if capErr == nil {
			capErr = errors.New("capabilities store returned nil")
		}
		mountUnavailable(a, "wire_payload_store_failed", "assignment payload store unavailable", fmt.Errorf("capabilities store: %w", capErr))
		return
	}
	payloadStore := capStore.AssignmentPayloads()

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
		mountUnavailable(a, "wire_lease_manager_failed", "lease manager unavailable", fmt.Errorf("lease manager: %w", err))
		return
	}

	var approvalGate delegate.ApprovalGate
	if a.Approvals != nil {
		approvalGate = approvalsGateAdapter{approvals: a.Approvals}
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
		Policy:         a.Policy,
		Approvals:      approvalGate,
		Audit:          delegateAudit,
		Authorizer:     enf,
		Telemetry:      a.Telemetry,
		Logger:         a.Logger,
	})
	if err != nil {
		mountUnavailable(a, "wire_delegate_service_failed", "delegation service unavailable", fmt.Errorf("delegate service: %w", err))
		return
	}

	h, err := NewHandler(Config{
		Enforcer:    enf,
		Delegate:    delegateSvc,
		Payloads:    payloadStore,
		Cleaner:     botStore.Assignments(),
		Leases:      leaseMgr,
		Commands:    cmds,
		Bus:         a.Bus,
		Auditor:     refusalAuditor,
		PolicyAudit: policyAudit,
		Clock:       a.Clock,
		Telemetry:   a.Telemetry,
		Logger:      a.Logger,
	})
	if err != nil {
		mountUnavailable(a, "wire_handler_failed", "assignments handler unavailable", fmt.Errorf("assignments handler: %w", err))
		return
	}

	mountHandler(a, h)
}

func mountHandler(a *app.App, h *Handler) {
	srv := newAssignmentServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register(RepoNameHandler, h)
}

func mountUnavailable(a *app.App, outcome, reason string, err error) {
	logWireError(a.Logger, outcome)
	if a.Telemetry != nil {
		a.AddReadinessCheck("cloud_api_assignments", func(context.Context) error {
			return err
		})
	}
	mountHandler(a, newUnavailableHandler(reason, a.Logger))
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
