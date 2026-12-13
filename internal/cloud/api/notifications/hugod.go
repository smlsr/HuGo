package notifications

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/notify"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	notifstore "github.com/hugo-ai/hugo/internal/store/notifications"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// LocalOperationKeys returns the five OpenAPI operations served on hugod.
func LocalOperationKeys() map[gen.OperationKey]string {
	return map[gen.OperationKey]string{
		{Method: http.MethodPost, Path: "/api/v1/notifications/send"}:                  AuthzActWrite,
		{Method: http.MethodGet, Path: "/api/v1/notifications"}:                        AuthzActRead,
		{Method: http.MethodGet, Path: "/api/v1/notifications/endpoints"}:              AuthzActRead,
		{Method: http.MethodGet, Path: "/api/v1/notifications/{notificationId}"}:       AuthzActRead,
		{Method: http.MethodPost, Path: "/api/v1/notifications/{notificationId}/read"}: AuthzActRead,
	}
}

// WireHugod wires the five universal notification HTTP endpoints onto hugod's
// App composition root (`cmd/hugod/wire.go`) by reusing hugod's existing
// SQLite database handle (`a.Store.DB()`, falling back to an in-memory store
// when SkipSQLite is configured), local/tunnel authorization, and in-memory
// idempotency tracking.
func WireHugod(a *botapp.App) error {
	if a == nil {
		return nil
	}

	var store notifstore.Store
	if a.Store != nil && a.Store.DB() != nil {
		db := a.Store.DB()
		if err := notifstore.MigrateSQLite(context.Background(), db); err != nil {
			return err
		}
		cs, err := corestore.NewFromSQLDB(db, corestore.DialectSQLite, a.Logger, a.Clock)
		if err != nil {
			return err
		}
		s, err := notifstore.OpenGORM(cs.DB(), notifstore.WithClock(a.Clock), notifstore.WithLogger(a.Logger))
		if err != nil {
			return err
		}
		// App owns *sql.DB; do NOT register a close hook on the borrowed handle.
		store = s
	} else {
		store = notifstore.NewMemoryStore(a.Clock)
	}

	svc, err := notify.NewService(notify.Config{
		Store:  store,
		Bus:    a.Bus,
		Clock:  a.Clock,
		Logger: a.Logger,
	})
	if err != nil {
		return err
	}

	var xTenant CrossTenantLookup
	if x, ok := store.(CrossTenantLookup); ok {
		xTenant = x
	}

	idempRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	handler := NewHandler(Config{
		Service:           svc,
		CrossTenantLookup: xTenant,
		IdempotencyRepo:   idempRepo,
		Clock:             a.Clock,
		Logger:            a.Logger,
		LocalMode:         true,
	})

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
				Field:   "/query",
				Message: err.Error(),
			})
		},
	}
	sub.Post("/api/v1/notifications/send", wrapper.SendNotification)
	sub.Get("/api/v1/notifications", wrapper.ListNotifications)
	sub.Get("/api/v1/notifications/endpoints", wrapper.ListNotificationEndpoints)
	sub.Get("/api/v1/notifications/{notificationId}", wrapper.GetNotification)
	sub.Post("/api/v1/notifications/{notificationId}/read", wrapper.MarkNotificationRead)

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
					var found bool
					ident, found = localapi.IdentityFromContext(r.Context())
					if !found {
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
