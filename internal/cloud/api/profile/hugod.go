package profile

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	profilestore "github.com/hugo-ai/hugo/internal/store/profile"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// LocalOperationKeys returns the OpenAPI OperationKeys served locally by hugod
// for CAP-USER-PROFILE.
func LocalOperationKeys() map[gen.OperationKey]string {
	return map[gen.OperationKey]string{
		{Method: http.MethodGet, Path: "/api/v1/me/profile"}:             AuthzActRead,
		{Method: http.MethodPatch, Path: "/api/v1/me/profile"}:           AuthzActWrite,
		{Method: http.MethodGet, Path: "/api/v1/me/auth-methods"}:        AuthzActRead,
		{Method: http.MethodGet, Path: "/api/v1/me/tokens"}:              AuthzActRead,
		{Method: http.MethodDelete, Path: "/api/v1/me/tokens/{tokenId}"}: AuthzActWrite,
	}
}

// WireHugod wires the 5 CAP-USER-PROFILE handlers onto hugod's local API router
// (`cmd/hugod/wire.go`), sharing hugod's SQLite store when present (or falling
// back to a local/in-memory SQLite store when DataDir is empty) and ensuring
// local authenticated principals have local account/user/membership rows.
func WireHugod(a *botapp.App) error {
	if a == nil {
		return nil
	}

	var (
		store *profilestore.Store
		err   error
	)
	if a.Store != nil && a.Store.DB() != nil {
		store, err = profilestore.NewFromSQLDB(
			a.Store.DB(),
			corestore.DialectSQLite,
			profilestore.WithLogger(a.Logger),
			profilestore.WithClock(a.Clock),
		)
		if err != nil {
			return err
		}
	} else {
		dsn := ":memory:"
		if strings.TrimSpace(a.Config.DataDir) != "" {
			dsn = filepath.Join(a.Config.DataDir, "profile.sqlite")
		}
		store, err = profilestore.Open(context.Background(), profilestore.Config{
			Dialect: corestore.DialectSQLite,
			DSN:     dsn,
			Logger:  a.Logger,
			Clock:   a.Clock,
		})
		if err != nil {
			return err
		}
		a.AddCloseHook(func(context.Context) error {
			return store.Close()
		})
	}
	if err := store.EnsureSchema(context.Background()); err != nil {
		_ = store.Close()
		return err
	}

	handler, err := NewHandler(Config{
		Store:       store,
		Clock:       a.Clock,
		Logger:      a.Logger,
		ServiceName: "hugod",
	})
	if err != nil {
		return err
	}

	implemented := LocalOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) == 0 {
		return nil
	}

	sub := chi.NewRouter()
	wrapper := &gen.ServerInterfaceWrapper{
		Handler: WrapServer(gen.Unimplemented{}, handler),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/request",
				Message: err.Error(),
			})
		},
	}
	sub.Get("/api/v1/me/profile", wrapper.GetMyProfile)
	sub.Patch("/api/v1/me/profile", wrapper.UpdateMyProfile)
	sub.Get("/api/v1/me/auth-methods", wrapper.ListMyAuthMethods)
	sub.Get("/api/v1/me/tokens", wrapper.ListMyTokens)
	sub.Delete("/api/v1/me/tokens/{tokenId}", wrapper.RevokeMyToken)

	localSrv := localapi.FromApp(a)
	fallbackIdentity := localapi.IdentityMiddleware(localapi.DefaultAccountID, a.Logger)

	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx == nil {
				next.ServeHTTP(w, r)
				return
			}
			key := gen.OperationKey{
				Method: strings.ToUpper(r.Method),
				Path:   rctx.RoutePattern(),
			}
			act, ok := implemented[key]
			if !ok {
				next.ServeHTTP(w, r)
				return
			}

			dispatch := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var ident localapi.Identity
				if localSrv != nil {
					var authErr error
					ident, authErr = localSrv.Authorize(r.Context(), AuthzObj, act)
					if authErr != nil {
						if errors.Is(authErr, localapi.ErrUnauthenticated) {
							httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authErr)
							return
						}
						httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, authErr)
						return
					}
				} else {
					var ok bool
					ident, ok = localapi.IdentityFromContext(r.Context())
					if !ok {
						httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, localapi.ErrUnauthenticated)
						return
					}
				}

				principal := enforcer.Principal{
					Subject:   ident.Actor,
					AccountID: ident.AccountID,
				}
				ctx := enforcer.WithPrincipal(r.Context(), principal)
				ctx = ports.WithAccount(ctx, ident.AccountID)
				if err := store.EnsureLocalPrincipal(ctx, profilestore.LocalPrincipal{
					AccountID: ident.AccountID,
					UserID:    resolveUserID(principal),
				}); err != nil {
					httpx.FromError(w, r.WithContext(ctx), err)
					return
				}
				sub.ServeHTTP(w, r.WithContext(ctx))
			})

			if _, hasIdent := localapi.IdentityFromContext(r.Context()); hasIdent {
				dispatch.ServeHTTP(w, r)
				return
			}
			fallbackIdentity(dispatch).ServeHTTP(w, r)
		})
	})

	return nil
}
