package browserbackends

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	brwstore "github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	hugodDefaultAccountID = localapi.DefaultAccountID
	hugodOwnerSubject     = "role:owner"
)

var (
	hugodRouters sync.Map // map[*botapp.App]ports.BrowserRouter

	fallbackPolicyOnce sync.Once
	fallbackPolicy     map[[3]string]bool
	fallbackPolicyDeny map[[3]string]bool
	fallbackPolicyErr  error
)

// SetHugodRouter registers a live BrowserRouter for a hugod App so
// POST /api/v1/browser/routing/preview delegates to it lazily at request time.
func SetHugodRouter(a *botapp.App, r ports.BrowserRouter) {
	if a == nil {
		return
	}
	if r == nil {
		hugodRouters.Delete(a)
		return
	}
	hugodRouters.Store(a, r)
	a.AddCloseHook(func(context.Context) error {
		hugodRouters.Delete(a)
		return nil
	})
}

func hugodRouterFor(a *botapp.App) ports.BrowserRouter {
	if a == nil {
		return nil
	}
	// Prefer explicit per-app test/override hook first.
	if v, ok := hugodRouters.Load(a); ok {
		if r, ok := v.(ports.BrowserRouter); ok && r != nil {
			return r
		}
	}
	// Otherwise resolve the live daemon BrowserRouter registered by
	// browserrouter.Wire (returning untyped nil when absent so Server falls back
	// to defaultRouter instead of boxing a typed-nil *browserrouter.Router).
	if r := browserrouter.FromApp(a); r != nil {
		return r
	}
	return nil
}

type hugodBotLookupAdapter struct {
	app *botapp.App
}

func (a hugodBotLookupAdapter) LookupBot(ctx context.Context, botID string) (string, bool, error) {
	if a.app == nil || a.app.Repos.Bots == nil {
		return "", false, nil
	}
	b, err := a.app.Repos.Bots.Get(ctx, botID)
	if err != nil {
		return "", false, err
	}
	return b.AccountID, b.DeletedAt != nil, nil
}

// BrowserOperationKeys returns the set of all 12 OpenAPI operation keys
// served by the CAP-BRW-API Browser Backends & Routing REST API.
func BrowserOperationKeys() map[gen.OperationKey]struct{} {
	return map[gen.OperationKey]struct{}{
		{Method: http.MethodGet, Path: "/api/v1/browser/backends"}:                   {},
		{Method: http.MethodPost, Path: "/api/v1/browser/backends"}:                  {},
		{Method: http.MethodGet, Path: "/api/v1/browser/backends/{backendId}"}:       {},
		{Method: http.MethodPatch, Path: "/api/v1/browser/backends/{backendId}"}:     {},
		{Method: http.MethodDelete, Path: "/api/v1/browser/backends/{backendId}"}:    {},
		{Method: http.MethodPost, Path: "/api/v1/browser/backends/{backendId}/test"}: {},
		{Method: http.MethodGet, Path: "/api/v1/browser/routing"}:                    {},
		{Method: http.MethodPut, Path: "/api/v1/browser/routing"}:                    {},
		{Method: http.MethodPost, Path: "/api/v1/browser/routing/preview"}:           {},
		{Method: http.MethodGet, Path: "/api/v1/bots/{botId}/browser-routing"}:       {},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/browser-routing"}:       {},
		{Method: http.MethodDelete, Path: "/api/v1/bots/{botId}/browser-routing"}:    {},
	}
}

// WireHugod attaches the local Browser Backends & Routing REST API handlers to
// hugod's App from cmd/hugod/wire.go when SQLite is available.
//
// Authorization is enforced via localapi.FromApp(a).Authorize (with an
// identical fail-closed fallback when localapi.Wire was not invoked), ensuring
// tunnel callers must carry explicit <obj>:<act> scopes in X-Hugo-Scopes and
// unauthenticated local socket/loopback callers can never spoof X-Hugo-Account.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}

	var cipher brwstore.EnvelopeCipher
	if a.Secrets != nil {
		if wrapper, err := brwstore.NewSecretKMSWrapper(a.Secrets, brwstore.DefaultKMSKeySecretRef); err == nil {
			if c, err := brwstore.NewEnvelopeCipher(wrapper); err == nil {
				cipher = c
			}
		}
	}
	if cipher == nil {
		if rawKey := strings.TrimSpace(os.Getenv("KMS_KEY_TOKENS")); rawKey != "" {
			if wrapper, err := brwstore.NewStaticKMSWrapper([]byte(rawKey)); err == nil {
				if c, err := brwstore.NewEnvelopeCipher(wrapper); err == nil {
					cipher = c
				}
			}
		}
	}

	opts := []brwstore.StoreOption{
		brwstore.WithClock(a.Clock),
		brwstore.WithLogger(a.Logger),
	}
	if cipher != nil {
		opts = append(opts, brwstore.WithCipher(cipher))
	}
	store, err := brwstore.OpenSQLDB(a.Store.DB(), brwstore.DialectSQLite, opts...)
	if err != nil {
		return err
	}

	var botLookup BotLookup = hugodBotLookupAdapter{app: a}

	appStore, err := approvals.Open(approvals.DialectSQLite, a.Store.DB(), approvals.WithClock(a.Clock), approvals.WithLogger(a.Logger))
	if err != nil {
		return err
	}
	auditRec := &approvalsAuditAdapter{chain: appStore.AuditChain()}

	idemRepo := fakes.NewMemoryRepo(
		httpx.IdempotencyRecordID,
		fakes.WithClone(httpx.CloneIdempotencyRecord),
	)

	srv, err := NewServer(Config{
		Backends:       store.Backends(),
		Routing:        store.Routing(),
		Sessions:       store.Sessions(),
		RouterResolver: func() ports.BrowserRouter { return hugodRouterFor(a) },
		BotLookup:      botLookup,
		Tx:             store,
		Cipher:         cipher,
		Idempotency:    idemRepo,
		Audit:          auditRec,
		LocalAuthz:     hugodAuthorizer(a),
		Clock:          a.Clock,
		Logger:         a.Logger,
	})
	if err != nil {
		return err
	}

	implemented := BrowserOperationKeys()
	if a.Config.OpenAPISpec != nil {
		planned := gen.PlannedOperationsFromSpec(a.Config.OpenAPISpec)
		for k := range planned {
			delete(implemented, k)
		}
	}
	if len(implemented) == 0 {
		return nil
	}

	subrouter := chi.NewRouter()
	apiHandler := gen.HandlerWithOptions(srv, gen.ChiServerOptions{
		BaseRouter: subrouter,
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	})

	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx != nil {
				key := gen.OperationKey{
					Method: strings.ToUpper(r.Method),
					Path:   rctx.RoutePattern(),
				}
				if _, ok := implemented[key]; ok {
					// Ensure transport-aware IdentityMiddleware has run so local
					// socket/loopback callers are pinned to the daemon's configured
					// default account (ignoring spoofed X-Hugo-Account) and tunnel
					// callers are authenticated via X-Hugo-Actor + X-Hugo-Scopes.
					if _, hasIdent := localapi.IdentityFromContext(r.Context()); !hasIdent {
						var idMW func(http.Handler) http.Handler
						if ls := localapi.FromApp(a); ls != nil {
							idMW = ls.IdentityMiddleware()
						} else {
							idMW = localapi.IdentityMiddleware(hugodDefaultAccountID, a.Logger)
						}
						idMW(apiHandler).ServeHTTP(w, r)
						return
					}
					apiHandler.ServeHTTP(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})

	return nil
}

func hugodAuthorizer(a *botapp.App) LocalAuthorizer {
	return func(ctx context.Context, obj, act string) (string, string, int, error) {
		if ls := localapi.FromApp(a); ls != nil {
			ident, err := ls.Authorize(ctx, obj, act)
			if err != nil {
				return "", "", mapLocalAuthzStatus(err), err
			}
			return ident.AccountID, ident.Actor, http.StatusOK, nil
		}

		// Fail-closed fallback when localapi.Wire was not run (e.g. isolated unit tests).
		ident, ok := localapi.IdentityFromContext(ctx)
		if !ok {
			return "", "", http.StatusUnauthorized, localapi.ErrUnauthenticated
		}
		if ident.IsOwner {
			allowed, err := defaultOwnerAllowed(obj, act)
			if err != nil {
				return "", "", http.StatusServiceUnavailable, err
			}
			if !allowed {
				return "", "", http.StatusForbidden, localapi.ErrForbidden
			}
			return ident.AccountID, ident.Actor, http.StatusOK, nil
		}
		if !hasHugodScope(ident.Scopes, obj, act) {
			return "", "", http.StatusForbidden, localapi.ErrForbidden
		}
		return ident.AccountID, ident.Actor, http.StatusOK, nil
	}
}

func mapLocalAuthzStatus(err error) int {
	switch {
	case errors.Is(err, localapi.ErrUnauthenticated):
		return http.StatusUnauthorized
	case errors.Is(err, localapi.ErrForbidden):
		return http.StatusForbidden
	default:
		return http.StatusServiceUnavailable
	}
}

func defaultOwnerAllowed(obj, act string) (bool, error) {
	fallbackPolicyOnce.Do(func() {
		rows, err := authzload.ParseDefaultPolicy()
		if err != nil {
			fallbackPolicyErr = err
			return
		}
		fallbackPolicy = make(map[[3]string]bool, len(rows))
		fallbackPolicyDeny = make(map[[3]string]bool)
		for _, row := range rows {
			if row.Dom != "*" {
				continue
			}
			key := [3]string{row.Sub, row.Obj, row.Act}
			if row.Eft == "deny" {
				fallbackPolicyDeny[key] = true
			} else if row.Eft == "allow" {
				fallbackPolicy[key] = true
			}
		}
	})
	if fallbackPolicyErr != nil {
		return false, fallbackPolicyErr
	}
	key := [3]string{hugodOwnerSubject, obj, act}
	if fallbackPolicyDeny[key] {
		return false, nil
	}
	return fallbackPolicy[key], nil
}

func hasHugodScope(scopes []string, obj, act string) bool {
	want := strings.ToLower(obj) + ":" + strings.ToLower(act)
	objWildcard := strings.ToLower(obj) + ":*"
	for _, sc := range scopes {
		if sc == want || sc == objWildcard || sc == "*:*" || sc == "*" {
			return true
		}
	}
	return false
}
