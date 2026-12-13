package research

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// strictAdapter embeds a base gen.StrictServerInterface (nil-safe via
// Unimplemented fallback on non-research methods) and overrides the 5 research
// strict-server methods so oapi-codegen's generated NewStrictHandlerWithOptions
// binds, validates, and marshals every research request/response with generated
// api/gen types.
type strictAdapter struct {
	gen.StrictServerInterface
	h *Handler
}

func (s *strictAdapter) ListResearchBundles(ctx context.Context, req gen.ListResearchBundlesRequestObject) (gen.ListResearchBundlesResponseObject, error) {
	return s.h.ListResearchBundles(ctx, req)
}

func (s *strictAdapter) CreateResearchBundle(ctx context.Context, req gen.CreateResearchBundleRequestObject) (gen.CreateResearchBundleResponseObject, error) {
	return s.h.CreateResearchBundle(ctx, req)
}

func (s *strictAdapter) GetResearchBundle(ctx context.Context, req gen.GetResearchBundleRequestObject) (gen.GetResearchBundleResponseObject, error) {
	return s.h.GetResearchBundle(ctx, req)
}

func (s *strictAdapter) CancelResearchBundle(ctx context.Context, req gen.CancelResearchBundleRequestObject) (gen.CancelResearchBundleResponseObject, error) {
	return s.h.CancelResearchBundle(ctx, req)
}

func (s *strictAdapter) ExportResearchArtifact(ctx context.Context, req gen.ExportResearchArtifactRequestObject) (gen.ExportResearchArtifactResponseObject, error) {
	return s.h.ExportResearchArtifact(ctx, req)
}

// researchServer composes the generated strict handler for the five research
// endpoints onto base so every other OpenAPI route delegates unchanged to base
// (e.g. authzenforcer.WireApp and blobs.WireApp).
type researchServer struct {
	gen.ServerInterface
	strict gen.ServerInterface

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h's Chi strict-server handlers onto base so the five
// CAP-RESEARCH-API endpoints execute via gen.NewStrictHandlerWithOptions while
// all other operations delegate to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler, strictMW ...gen.StrictMiddlewareFunc) gen.ServerInterface {
	s := newResearchServer(base, h, nil, strictMW...)
	s.resolve()
	return s
}

func newResearchServer(base gen.ServerInterface, h *Handler, a *app.App, strictMW ...gen.StrictMiddlewareFunc) *researchServer {
	if prev, ok := base.(*researchServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	strict := gen.NewStrictHandlerWithOptions(&strictAdapter{h: h}, strictMW, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.FromError(w, r, err)
		},
	})
	return &researchServer{
		strict: strict,
		base:   base,
		app:    a,
	}
}

func (s *researchServer) resolve() {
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

func (s *researchServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *researchServer) ListResearchBundles(w http.ResponseWriter, r *http.Request, params gen.ListResearchBundlesParams) {
	s.strict.ListResearchBundles(w, r, params)
}

func (s *researchServer) CreateResearchBundle(w http.ResponseWriter, r *http.Request, params gen.CreateResearchBundleParams) {
	s.strict.CreateResearchBundle(w, r, params)
}

func (s *researchServer) GetResearchBundle(w http.ResponseWriter, r *http.Request, id string) {
	s.strict.GetResearchBundle(w, r, id)
}

func (s *researchServer) CancelResearchBundle(w http.ResponseWriter, r *http.Request, id string, params gen.CancelResearchBundleParams) {
	s.strict.CancelResearchBundle(w, r, id, params)
}

func (s *researchServer) ExportResearchArtifact(w http.ResponseWriter, r *http.Request, id string, params gen.ExportResearchArtifactParams) {
	s.strict.ExportResearchArtifact(w, r, id, params)
}

// WireApp wires the CAP-RESEARCH-API strict-server handlers into hugo-cloud's
// API App from cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	bundles, sources, notes, tx := resolveProdcapRepos(a)
	if bundles == nil {
		return
	}

	auditor, refusalAuditor := resolveAuditors(a)
	enf := resolveEnforcer(a)

	var localGatherer portprodcap.ResearchGatherer
	if raw, ok := a.Repos.Lookup("research.gatherer"); ok && raw != nil {
		if g, ok := raw.(portprodcap.ResearchGatherer); ok {
			localGatherer = g
		}
	}

	var devResolver DeviceResolver
	if raw, ok := a.Repos.Lookup("research.device_resolver"); ok && raw != nil {
		if dr, ok := raw.(DeviceResolver); ok {
			devResolver = dr
		}
	}

	h, err := NewHandler(Config{
		Bundles:         bundles,
		Sources:         sources,
		Notes:           notes,
		Tx:              tx,
		Blobs:           a.Blobs,
		Bus:             a.Bus,
		Gatherer:        localGatherer,
		Forwarder:       a.Forwarder,
		Commands:        a.Commands,
		DeviceResolver:  devResolver,
		Enforcer:        enf,
		RefusalAuditor:  refusalAuditor,
		Policy:          a.Policy,
		Audit:           auditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Logger:          a.Logger,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("service", ServiceName),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_handler_failed"),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		return
	}

	srv := newResearchServer(a.Server, h, a, a.StrictMiddlewares...)
	a.Server = srv
	a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	a.Repos.Register("research.handler", h)
}

func resolveProdcapRepos(a *app.App) (BundleRepo, SourceRepo, NoteRepo, ports.Tx) {
	if a == nil || a.Repos == nil {
		return nil, nil, nil, nil
	}
	var (
		bundles BundleRepo
		sources SourceRepo
		notes   NoteRepo
	)

	if raw, ok := a.Repos.Lookup(storeprodcap.RepoNameResearchBundles); ok && raw != nil {
		if b, ok := raw.(BundleRepo); ok {
			bundles = b
		}
	}
	if raw, ok := a.Repos.Lookup(storeprodcap.RepoNameGathererSources); ok && raw != nil {
		if s, ok := raw.(SourceRepo); ok {
			sources = s
		}
	}
	if raw, ok := a.Repos.Lookup(storeprodcap.RepoNameGathererNotes); ok && raw != nil {
		if n, ok := raw.(NoteRepo); ok {
			notes = n
		}
	}
	if bundles != nil {
		return bundles, sources, notes, a.Tx
	}

	// Fallback: open prodcap.Store directly from core.store (e.g. SQLite tests or when WireCloud skipped Postgres).
	if rawCore, ok := a.Repos.Lookup("core.store"); ok && rawCore != nil {
		if core, ok := rawCore.(*corestore.Store); ok && core != nil && core.DB() != nil {
			dialect := storeprodcap.DialectPostgres
			if core.Dialect() == corestore.DialectSQLite {
				dialect = storeprodcap.DialectSQLite
			}
			if st, err := storeprodcap.NewFromGORM(core.DB(), dialect, storeprodcap.WithClock(a.Clock), storeprodcap.WithLogger(a.Logger)); err == nil {
				return st.ResearchBundles(), st.GathererSources(), st.GathererNotes(), st
			}
		}
	}

	return nil, nil, nil, nil
}

func resolveEnforcer(a *app.App) Enforcer {
	if a == nil {
		return nil
	}
	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok && raw != nil {
			if enf, ok := raw.(Enforcer); ok {
				return enf
			}
		}
	}
	if a.Enforcer != nil {
		return a.Enforcer
	}
	return nil
}

func resolveAuditors(a *app.App) (MutationAuditor, enforcer.AuditRecorder) {
	if a == nil || a.Repos == nil {
		return nil, nil
	}
	var (
		mut     MutationAuditor
		refusal enforcer.AuditRecorder
	)

	for _, key := range []string{"policy.audit_recorder", "approvals.audit_chain"} {
		raw, ok := a.Repos.Lookup(key)
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case MutationAuditor:
			if mut == nil {
				mut = v
			}
		case *approvals.AuditChain:
			if v != nil {
				if mut == nil {
					mut = buildAuditRecorder(a, v)
				}
				if refusal == nil {
					refusal = enforcer.NewAuditChainAdapter(v)
				}
			}
		case audit.Chain:
			if mut == nil && v != nil {
				mut = buildAuditRecorder(a, v)
			}
		}
	}

	if mut == nil || refusal == nil {
		if rawCore, ok := a.Repos.Lookup("core.store"); ok && rawCore != nil {
			if core, ok := rawCore.(*corestore.Store); ok && core != nil && core.DB() != nil {
				if appStore, err := approvals.OpenGORM(core.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
					if mut == nil {
						mut = buildAuditRecorder(a, appStore.AuditChain())
					}
					if refusal == nil {
						refusal = enforcer.NewAuditChainAdapter(appStore.AuditChain())
					}
				}
			}
		}
	}
	return mut, refusal
}

func buildAuditRecorder(a *app.App, chain audit.Chain) *audit.Recorder {
	var opts []audit.Option
	if a != nil && a.Clock != nil {
		opts = append(opts, audit.WithClock(a.Clock))
	}
	if a != nil && a.Logger != nil {
		opts = append(opts, audit.WithLogger(a.Logger))
	}
	return audit.New(chain, opts...)
}
