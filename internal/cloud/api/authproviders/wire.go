package authproviders

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	googlejitauth "github.com/hugo-ai/hugo/internal/auth/googlejit"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
)

type strictBridge struct {
	gen.StrictServerInterface
	handler *Handler
}

func (b *strictBridge) ListPublicAuthProviders(
	ctx context.Context,
	req gen.ListPublicAuthProvidersRequestObject,
) (gen.ListPublicAuthProvidersResponseObject, error) {
	return b.handler.ListPublicAuthProviders(ctx, req)
}

type authProvidersServer struct {
	gen.ServerInterface
	strict gen.ServerInterface

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h's `listPublicAuthProviders` operation onto base while
// delegating every other OpenAPI operation to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newAuthProvidersServer(base, h, nil)
	s.resolve()
	return s
}

func newAuthProvidersServer(base gen.ServerInterface, h *Handler, a *app.App) *authProvidersServer {
	if prev, ok := base.(*authProvidersServer); ok {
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
	return &authProvidersServer{
		strict: strict,
		base:   base,
		app:    a,
	}
}

func (s *authProvidersServer) resolve() {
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

func (s *authProvidersServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *authProvidersServer) ListPublicAuthProviders(w http.ResponseWriter, r *http.Request, params gen.ListPublicAuthProvidersParams) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	s.strict.ListPublicAuthProviders(w, r, params)
}

// WireApp wires `GET /api/v1/auth/providers` (`listPublicAuthProviders`) onto
// hugo-cloud's API App from `cmd/hugo-cloud/wire.go`.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var store *googlejitstore.Store
	if raw, ok := a.Repos.Lookup(googlejitauth.RepoKeyStore); ok {
		store, _ = raw.(*googlejitstore.Store)
	}
	if store == nil {
		rawCore, ok := a.Repos.Lookup("core.store")
		if !ok {
			return
		}
		coreStore, ok := rawCore.(*corestore.Store)
		if !ok || coreStore == nil || coreStore.DB() == nil {
			return
		}
		var err error
		store, err = googlejitstore.New(
			coreStore.DB(),
			googlejitstore.WithClock(a.Clock),
			googlejitstore.WithLogger(a.Logger),
			googlejitstore.WithEnv(a.Config.Env),
			googlejitstore.WithSecrets(a.Secrets),
			googlejitstore.WithBaseURL(a.Config.BaseURL),
			googlejitstore.WithGCPProject(a.Config.GCPProject),
		)
		if err != nil {
			logWireFailure(a.Logger, "wire_store_failed")
			return
		}
		if !googlejitstore.IsLocalOrTestEnv(a.Config.Env) {
			_, _ = store.ReconcileCloudGoogleProvider(
				context.Background(),
				a.Config.Env,
				a.Config.BaseURL,
				a.Config.GCPProject,
				nil,
				a.Secrets,
			)
		}
		a.Repos.Register(googlejitauth.RepoKeyStore, store)
	}

	handler, err := NewHandler(Config{
		Store:   store,
		Env:     a.Config.Env,
		Secrets: a.Secrets,
		Logger:  a.Logger,
	})
	if err != nil {
		logWireFailure(a.Logger, "wire_handler_failed")
		return
	}

	a.Repos.Register(RepoNameHandler, handler)
	srv := newAuthProvidersServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func logWireFailure(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, logEventName,
		slog.String("account_id", ""),
		slog.String("outcome", outcome),
	)
}
