package googlejit

import (
	"context"
	"log/slog"

	"github.com/hugo-ai/hugo/internal/auth/kit"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/authz/grants"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
)

// WireApp wires googlejitstore.Store and googlejit.Service into hugo-cloud's
// API composition root and attaches the Google JIT callback resolver onto the
// auth/web Handler so `/api/v1/auth/sso/callback` executes Google JIT end-to-end.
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

	var reloader grants.PolicyReloader
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		reloader, _ = rawEnf.(grants.PolicyReloader)
	}
	if reloader == nil && a.Enforcer != nil {
		reloader, _ = a.Enforcer.(grants.PolicyReloader)
	}

	syncer, err := grants.New(grants.Config{
		DB:       coreStore.DB(),
		Enforcer: reloader,
		Clock:    a.Clock,
		Logger:   a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_grant_syncer_failed")
		return
	}

	store, err := googlejitstore.New(
		coreStore.DB(),
		googlejitstore.WithGrantSyncer(syncer),
		googlejitstore.WithClock(a.Clock),
		googlejitstore.WithLogger(a.Logger),
		googlejitstore.WithEnv(a.Config.Env),
		googlejitstore.WithSecrets(a.Secrets),
		googlejitstore.WithBaseURL(a.Config.BaseURL),
		googlejitstore.WithGCPProject(a.Config.GCPProject),
	)
	if err != nil {
		logWireError(a.Logger, "wire_store_failed")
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
	a.Repos.Register(RepoKeyStore, store)

	rawKit, hasKit := a.Repos.Lookup("auth.kit")
	authKit, _ := rawKit.(*kit.Kit)
	rawHandler, hasHandler := a.Repos.Lookup("auth.web.handler")
	webHandler, _ := rawHandler.(*authweb.Handler)
	if !hasKit || authKit == nil || !hasHandler || webHandler == nil {
		return
	}

	svc, err := New(Config{
		Kit:    authKit,
		Store:  store,
		Logger: a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_service_failed")
		return
	}

	a.Repos.Register(RepoKeyService, svc)
	webHandler.SetCallbackResolver(svc)
}

func logWireError(logger *slog.Logger, outcome string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelError, logEventName,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
