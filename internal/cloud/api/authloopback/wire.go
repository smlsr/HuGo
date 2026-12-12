package authloopback

import (
	"context"
	"log/slog"

	"github.com/hugo-ai/hugo/internal/auth/loopback"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeloopback "github.com/hugo-ai/hugo/internal/store/loopback"
)

func appEnforcerResolver(a *app.App) EnforcerResolver {
	return func() (Authorizer, *enforcer.Enforcer) {
		if a == nil {
			return nil, nil
		}
		if a.Repos != nil {
			if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok && rawEnf != nil {
				if concrete, ok := rawEnf.(*enforcer.Enforcer); ok {
					if concrete != nil {
						return concrete, concrete
					}
				} else if authz, ok := rawEnf.(Authorizer); ok {
					return authz, nil
				}
			}
		}
		if a.Enforcer != nil {
			if concrete, ok := a.Enforcer.(*enforcer.Enforcer); ok {
				if concrete != nil {
					return concrete, concrete
				}
				return nil, nil
			}
			return a.Enforcer, nil
		}
		return nil, nil
	}
}

// WireApp wires `internal/store/loopback`, `internal/auth/loopback`, and the
// three OpenAPI app-auth handoff HTTP endpoints into `hugo-cloud`'s API App
// from `cmd/hugo-cloud/wire.go`.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	coreStore, ok := rawCore.(*corestore.Store)
	if !ok || coreStore == nil || coreStore.DB() == nil {
		return
	}

	var sessions loopback.SessionIssuer
	if rawSess, ok := a.Repos.Lookup("auth.web.sessions"); ok {
		if s, ok := rawSess.(loopback.SessionIssuer); ok && s != nil {
			sessions = s
		}
	}
	if sessions == nil {
		s, err := authweb.NewSessionService(authweb.SessionConfig{
			DB:     coreStore.DB(),
			Env:    a.Config.Env,
			Issuer: a.Config.BaseURL,
			Clock:  a.Clock,
			Logger: a.Logger,
		})
		if err != nil {
			logWireError(a.Logger, "wire_loopback_sessions_failed")
			return
		}
		sessions = s
	}

	ls, err := storeloopback.NewStore(
		coreStore.DB(),
		coreStore.Dialect(),
		storeloopback.WithClock(a.Clock),
		storeloopback.WithLogger(a.Logger),
	)
	if err != nil {
		logWireError(a.Logger, "wire_loopback_store_failed")
		return
	}
	if coreStore.Dialect() == corestore.DialectSQLite {
		_ = ls.MigrateSQLite(context.Background())
	}

	svc, err := loopback.NewService(loopback.Config{
		Store:           ls,
		Sessions:        sessions,
		AccountResolver: loopback.NewGORMAccountResolver(coreStore.DB()),
		BaseURL:         a.Config.BaseURL,
		Clock:           a.Clock,
		Logger:          a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_loopback_service_failed")
		return
	}

	var auditor enforcer.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	handler, err := NewHandler(HandlerConfig{
		Service:          svc,
		EnforcerResolver: appEnforcerResolver(a),
		Auditor:          auditor,
		Clock:            a.Clock,
		Logger:           a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_loopback_handler_failed")
		return
	}

	a.Repos.Register("auth.loopback.store", ls)
	a.Repos.Register("auth.loopback.service", svc)
	a.Repos.Register("auth.loopback.handler", handler)

	srv := newLoopbackServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

// WireHugod wires local loopback auth-handoff capabilities onto `hugod` from
// `cmd/hugod/wire.go`. App auth handoffs themselves are served by `hugo-cloud`,
// so `hugod` records structured readiness without opening any non-loopback ports.
func WireHugod(a *botapp.App) error {
	if a == nil {
		return nil
	}
	if a.Logger != nil {
		a.Logger.LogAttrs(context.Background(), slog.LevelInfo, loopback.LogEventName,
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "hugod_loopback_wired"),
		)
	}
	return nil
}

func logWireError(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, loopback.LogEventName,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
