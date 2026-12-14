package router

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	botRegistryMu     sync.RWMutex
	botRegistry       = make(map[*botapp.App]*Router)
	botPolicyRegistry = make(map[*botapp.App]ports.Policy)

	cloudRegistryMu sync.RWMutex
	cloudRegistry   = make(map[*cloudapp.App]*Router)
)

// FromApp returns the Router wired onto hugod's App via cmd/hugod/wire.go, or nil.
func FromApp(a *botapp.App) *Router {
	if a == nil {
		return nil
	}
	botRegistryMu.RLock()
	defer botRegistryMu.RUnlock()
	return botRegistry[a]
}

// ForCloudApp returns the Router wired onto hugo-cloud's App via cmd/hugo-cloud/wire.go, or nil.
func ForCloudApp(a *cloudapp.App) *Router {
	if a == nil {
		return nil
	}
	cloudRegistryMu.RLock()
	defer cloudRegistryMu.RUnlock()
	return cloudRegistry[a]
}

// SetBotPolicy attaches a ports.Policy instance to a hugod App before Wire runs.
func SetBotPolicy(a *botapp.App, pol ports.Policy) {
	if a == nil {
		return
	}
	botRegistryMu.Lock()
	if pol == nil {
		delete(botPolicyRegistry, a)
	} else {
		botPolicyRegistry[a] = pol
	}
	botRegistryMu.Unlock()
}

func lookupBotPolicy(a *botapp.App) ports.Policy {
	if a == nil {
		return nil
	}
	if p, ok := any(a).(interface{ Policy() ports.Policy }); ok {
		if pol := p.Policy(); pol != nil {
			return pol
		}
	}
	botRegistryMu.RLock()
	pol := botPolicyRegistry[a]
	botRegistryMu.RUnlock()
	return pol
}

// Wire initializes a SQLite-backed BrowserRouter onto hugod's App container
// when a ports.Policy engine is attached, matching vault.WireCloud's
// fail-closed wiring rule (cmd/hugod/wire.go). When no policy engine is
// attached, Wire logs a structured warning and skips registration.
func Wire(a *botapp.App) error {
	return WireWithPolicy(a, lookupBotPolicy(a))
}

// WireWithPolicy initializes a SQLite-backed BrowserRouter onto hugod's App
// container using policy and registers clean shutdown cleanup. If policy is
// nil, WireWithPolicy logs a structured warning and skips registration (fail closed).
func WireWithPolicy(a *botapp.App, policy ports.Policy) error {
	if a == nil {
		return nil
	}
	if policy == nil {
		if a.Logger != nil {
			a.Logger.Warn(
				LogEvent,
				slog.String("service", botapp.ServiceName),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_skipped_missing_policy"),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		return nil
	}

	var (
		routingRepo  ports.BrowserRoutingRepo
		backendRepo  ports.BrowserBackendConfigRepo
		sessionRepo  SessionRecorder
		storeToClose *browserbackends.Store
	)

	if a.Store != nil && a.Store.DB() != nil {
		st, err := browserbackends.OpenSQLDB(
			a.Store.DB(),
			browserbackends.DialectSQLite,
			browserbackends.WithLogger(a.Logger),
			browserbackends.WithClock(a.Clock),
		)
		if err != nil {
			return fmt.Errorf("browser router wire: %w", err)
		}
		storeToClose = st
		routingRepo = st.Routing()
		backendRepo = st.Backends()
		sessionRepo = st.Sessions()
	}

	r := New(Config{
		RoutingRepo:       routingRepo,
		BackendConfigRepo: backendRepo,
		Sessions:          sessionRepo,
		Policy:            policy,
		Bus:               a.Bus,
		DeviceID:          "hugod",
		Clock:             a.Clock,
		Logger:            a.Logger,
		Telemetry:         a.Telemetry,
	})

	botRegistryMu.Lock()
	botRegistry[a] = r
	botRegistryMu.Unlock()

	a.AddCloseHook(func(_ context.Context) error {
		botRegistryMu.Lock()
		delete(botRegistry, a)
		delete(botPolicyRegistry, a)
		botRegistryMu.Unlock()
		if storeToClose != nil {
			return storeToClose.Close()
		}
		return nil
	})
	return nil
}

// WireCloud registers the Postgres-backed browser backend repos (when Postgres
// is active for the cloud role) and BrowserRouter onto hugo-cloud's App
// container when a.Policy is configured (cmd/hugo-cloud/wire.go). If a.Policy
// is nil, WireCloud logs a structured warning and skips registration (fail closed,
// matching vault.WireCloud).
func WireCloud(a *cloudapp.App) {
	if a == nil || a.Config.Role == cloudapp.RoleHub || a.Config.Role == cloudapp.RoleScheduler {
		return
	}
	if a.Policy == nil {
		if a.Logger != nil {
			a.Logger.Warn(
				LogEvent,
				slog.String("service", "hugo-cloud"),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_skipped_missing_policy"),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		return
	}

	var (
		routingRepo ports.BrowserRoutingRepo
		backendRepo ports.BrowserBackendConfigRepo
		sessionRepo SessionRecorder
	)

	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup(RepoNameBrowserRouting); ok {
			routingRepo, _ = raw.(ports.BrowserRoutingRepo)
		}
		if raw, ok := a.Repos.Lookup(RepoNameBrowserBackends); ok {
			backendRepo, _ = raw.(ports.BrowserBackendConfigRepo)
		}
		if raw, ok := a.Repos.Lookup(RepoNameBrowserSessions); ok {
			sessionRepo, _ = raw.(SessionRecorder)
		}
	}

	if routingRepo == nil && backendRepo == nil &&
		a.Config.Role.UsesPostgres() &&
		strings.TrimSpace(a.Config.DatabaseURL) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		st, err := browserbackends.Open(
			ctx,
			browserbackends.DialectPostgres,
			a.Config.DatabaseURL,
			browserbackends.WithLogger(a.Logger),
			browserbackends.WithClock(a.Clock),
		)
		cancel()
		if err != nil {
			if a.Logger != nil {
				a.Logger.Error(
					LogEvent,
					slog.String("service", "hugo-cloud"),
					slog.String("account_id", ""),
					slog.String("bot_id", ""),
					slog.String("run_id", ""),
					slog.String("outcome", "store_open_failed"),
					slog.String("version", buildinfo.FullVersion()),
					slog.String("commit", buildinfo.ShortHash()),
				)
			}
			a.AddReadinessCheck("browser_router_store", func(context.Context) error {
				return err
			})
			return
		}
		a.AddCloser(func(context.Context) error { return st.Close() })
		routingRepo = st.Routing()
		backendRepo = st.Backends()
		sessionRepo = st.Sessions()
		if a.Repos != nil {
			a.Repos.Register(RepoNameBrowserBackends, backendRepo)
			a.Repos.Register(RepoNameBrowserRouting, routingRepo)
			a.Repos.Register(RepoNameBrowserSessions, sessionRepo)
		}
	}

	r := New(Config{
		RoutingRepo:       routingRepo,
		BackendConfigRepo: backendRepo,
		Sessions:          sessionRepo,
		Policy:            a.Policy,
		Bus:               a.Bus,
		DeviceID:          "hugo-cloud-" + string(a.Config.Role),
		Clock:             a.Clock,
		Logger:            a.Logger,
		Telemetry:         a.Telemetry,
	})

	if a.Repos != nil {
		a.Repos.Register(RepoNameBrowserRouter, r)
	}

	cloudRegistryMu.Lock()
	cloudRegistry[a] = r
	cloudRegistryMu.Unlock()

	a.AddCloser(func(_ context.Context) error {
		cloudRegistryMu.Lock()
		delete(cloudRegistry, a)
		cloudRegistryMu.Unlock()
		return nil
	})
}
