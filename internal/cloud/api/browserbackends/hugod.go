package browserbackends

import (
	"net/http"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	brwstore "github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const hugodDefaultAccountID = "acme"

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

	srv, err := NewLocalServer(Config{
		Backends: store.Backends(),
		Routing:  store.Routing(),
		Tx:       store,
		Cipher:   cipher,
		Clock:    a.Clock,
		Logger:   a.Logger,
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
	apiHandler := gen.HandlerWithOptions(srv, gen.ChiServerOptions{BaseRouter: subrouter})

	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx != nil {
				key := gen.OperationKey{
					Method: strings.ToUpper(r.Method),
					Path:   rctx.RoutePattern(),
				}
				if _, ok := implemented[key]; ok {
					ctx := r.Context()
					if _, hasAcct := ports.AccountFromContext(ctx); !hasAcct {
						acct := strings.TrimSpace(r.Header.Get("X-Hugo-Account"))
						if acct == "" {
							acct = hugodDefaultAccountID
						}
						ctx = ports.WithAccount(ctx, acct)
					}
					apiHandler.ServeHTTP(w, r.WithContext(ctx))
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})

	return nil
}
