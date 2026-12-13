package public

import (
	"log/slog"
	"net/http"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// RepoKeyConnectedAgents is the optional App.Repos key for supplying an
// aggregate ConnectedAgentsProvider.
const RepoKeyConnectedAgents = "public.connected_agents"

type publicServer struct {
	gen.ServerInterface
	base    gen.ServerInterface
	app     *app.App
	handler *Handler
	once    sync.Once
}

func newPublicServer(base gen.ServerInterface, a *app.App) *publicServer {
	return &publicServer{
		base: base,
		app:  a,
	}
}

func (s *publicServer) resolve() {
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

		var (
			prober          *fleet.Prober
			registry        *fleet.Registry
			enforcer        app.Enforcer
			connectedAgents ConnectedAgentsProvider
			cfg             app.Config
			clk             ports.Clock
			logger          *slog.Logger
		)
		if s.app != nil {
			cfg = s.app.Config
			enforcer = s.app.Enforcer
			clk = s.app.Clock
			logger = s.app.Logger
			if s.app.Repos != nil {
				if v, ok := s.app.Repos.Lookup("fleet.prober"); ok {
					prober, _ = v.(*fleet.Prober)
				}
				if v, ok := s.app.Repos.Lookup("fleet.registry"); ok {
					registry, _ = v.(*fleet.Registry)
				}
				if enforcer == nil {
					if v, ok := s.app.Repos.Lookup("authz.enforcer"); ok {
						enforcer, _ = v.(app.Enforcer)
					}
				}
				if v, ok := s.app.Repos.Lookup(RepoKeyConnectedAgents); ok {
					connectedAgents, _ = v.(ConnectedAgentsProvider)
				}
			}
		}

		s.handler = NewHandler(HandlerConfig{
			Prober:               prober,
			Registry:             registry,
			Enforcer:             enforcer,
			PortalURL:            cfg.PublicPortalURL,
			DownloadsBaseURL:     cfg.PublicDownloadsBaseURL,
			ReleasesManifestPath: cfg.ReleasesManifestPath,
			ServiceName:          cfg.ServiceName,
			ConnectedAgents:      connectedAgents,
			Clock:                clk,
			Logger:               logger,
		})
	})
}

func (s *publicServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *publicServer) GetPublicPlatformStatus(w http.ResponseWriter, r *http.Request) {
	s.resolve()
	s.handler.GetPublicPlatformStatus(w, r)
}

func (s *publicServer) GetPublicOpenAPIJSON(w http.ResponseWriter, r *http.Request) {
	s.resolve()
	s.handler.GetPublicOpenAPIJSON(w, r)
}

func (s *publicServer) GetPublicOpenAPIYAML(w http.ResponseWriter, r *http.Request) {
	s.resolve()
	s.handler.GetPublicOpenAPIYAML(w, r)
}

func (s *publicServer) GetPrivateOpenAPIJSON(w http.ResponseWriter, r *http.Request) {
	s.resolve()
	s.handler.GetPrivateOpenAPIJSON(w, r)
}

func (s *publicServer) GetPrivateOpenAPIYAML(w http.ResponseWriter, r *http.Request) {
	s.resolve()
	s.handler.GetPrivateOpenAPIYAML(w, r)
}

// WireApp registers the public platform-status endpoint, CORS/HEAD/OPTIONS
// router middleware, and external/private OpenAPI document handlers onto a
// hugo-cloud API App from cmd/hugo-cloud/wire.go. Non-API roles are untouched.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	policy := NewCORSPolicy(a.Config.PublicCORSOrigins, a.Config.Env)
	a.RouterMiddlewares = append(a.RouterMiddlewares, RouterMiddleware(policy))

	s := newPublicServer(a.Server, a)
	a.APIMiddlewares = append(a.APIMiddlewares, s.resolveMiddleware)
	a.Server = s
}
