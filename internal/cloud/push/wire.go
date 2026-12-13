package push

import (
	"context"
	"os"
	"strings"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const defaultLocalPushSinkURL = "http://hugo-fakes:8080/fake/sink/push"

// WireApp wires the MOB-PUSH concrete ports.Push router ("push.provider") and
// event fan-out service ("push.service") onto hugo-cloud's API and worker apps.
//
// Role & authorization contract:
//   - "authz.enforcer" is wired only on RoleAPI by internal/authz/enforcer.
//     When running on RoleWorker (or any role without a pre-registered enforcer),
//     WireApp constructs a local fail-closed Casbin enforcer backed by core.store
//     and registers enf.Close via a.AddCloser so worker pushes stay strictly
//     entitlement-checked without modifying out-of-lock packages.
//   - Bus fan-out runs strictly on RoleWorker via a.AddRoleRunner (never at wire
//     time during migrate/seed, and never duplicated across both API and Worker),
//     and registers svc.Stop via a.AddCloser.
func WireApp(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleWorker {
		return
	}

	router := buildRouterFromEnv(a, os.LookupEnv)
	a.Repos.Register(RepoKeyProvider, ports.Push(router))

	var tokenRepo ports.PushTokenRepo[corestore.PushToken]
	if raw, ok := a.Repos.Lookup("core.push_tokens"); ok {
		if r, ok := raw.(ports.PushTokenRepo[corestore.PushToken]); ok && r != nil {
			tokenRepo = r
		}
	}
	if tokenRepo == nil {
		return
	}

	enf, _ := resolveEnforcer(a)

	// Keep nil-safe platform endpoint-kind fallback unless an explicit
	// DeviceMetaLookup is registered (corestore.PushToken has no device_id
	// column yet; see docs/spec/GAP-REPORT.md G-056).
	var devLookup DeviceMetaLookup
	if raw, ok := a.Repos.Lookup("push.device_lookup"); ok {
		if d, ok := raw.(DeviceMetaLookup); ok && d != nil {
			devLookup = d
		}
	}

	svc, err := NewService(ServiceConfig{
		Push:         router,
		Tokens:       tokenRepo,
		Enforcer:     enf,
		DeviceLookup: devLookup,
		Bus:          a.Bus,
		Clock:        a.Clock,
		Logger:       a.Logger,
	})
	if err != nil {
		return
	}

	a.Repos.Register(RepoKeyService, svc)
	a.AddCloser(func(context.Context) error { return svc.Stop() })

	if a.Config.Role == app.RoleWorker && a.Bus != nil {
		a.AddRoleRunner(app.RoleWorker, func(ctx context.Context) error {
			if err := svc.Start(ctx); err != nil {
				return err
			}
			<-ctx.Done()
			return svc.Stop()
		})
	}
}

func resolveEnforcer(a *app.App) (EntitlementChecker, app.RoleRunner) {
	if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := raw.(*authzenforcer.Enforcer); ok && e != nil {
			return e, nil
		}
		if e, ok := raw.(EntitlementChecker); ok && e != nil {
			return e, nil
		}
	}
	if a.Enforcer != nil {
		if e, ok := a.Enforcer.(EntitlementChecker); ok {
			return e, nil
		}
	}
	// Worker fallback: construct a local lazy-loaded Casbin enforcer backed by
	// core.store with Postgres LISTEN/NOTIFY watcher so Service.isEntitled fails
	// closed and reloads casbin_rule mutations without silencing valid pushes.
	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return nil, nil
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return nil, nil
	}
	pgDSN := ""
	if store.Dialect() == corestore.DialectPostgres {
		pgDSN = strings.TrimSpace(a.Config.DatabaseURL)
	}
	var decisions telemetry.Int64Counter
	if a.Telemetry != nil && a.Telemetry.Instruments != nil {
		decisions = a.Telemetry.Instruments.AuthzDecisions
	}
	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:               store.DB(),
		PostgresDSN:      pgDSN,
		DecisionsCounter: decisions,
		Logger:           a.Logger,
		Clock:            a.Clock,
		LazyLoad:         true,
	})
	if err != nil {
		return nil, nil
	}
	a.AddRoleRunner(a.Config.Role, enf.RunWatcher)
	a.AddCloser(enf.Close)
	return enf, enf.RunWatcher
}

func buildRouterFromEnv(a *app.App, lookupEnv func(string) (string, bool)) *Router {
	get := func(key string) string {
		if lookupEnv != nil {
			if v, ok := lookupEnv(key); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		if a.Secrets != nil {
			if v, err := a.Secrets.Get(context.Background(), "env:"+key); err == nil && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}

	var cfg RouterConfig

	if apnsKey := get("APNS_KEY"); apnsKey != "" {
		apnsCfg := APNsConfig{
			Endpoint: get("APNS_ENDPOINT"),
			Topic:    get("APNS_TOPIC"),
			KeyID:    get("APNS_KEY_ID"),
			TeamID:   get("APNS_TEAM_ID"),
			Clock:    a.Clock,
		}
		if strings.Contains(apnsKey, "-----BEGIN") {
			apnsCfg.PrivateKeyPEM = apnsKey
		} else {
			apnsCfg.AuthToken = apnsKey
		}
		cfg.APNs = NewAPNsTransport(apnsCfg)
	}
	if fcmCreds := get("FCM_CREDENTIALS"); fcmCreds != "" {
		fcmCfg := FCMConfig{
			Endpoint:      get("FCM_ENDPOINT"),
			TokenEndpoint: get("FCM_TOKEN_ENDPOINT"),
			Clock:         a.Clock,
		}
		if strings.HasPrefix(fcmCreds, "{") {
			fcmCfg.ServiceAccountJSON = fcmCreds
		} else if fcmCfg.Endpoint != "" {
			fcmCfg.AccessToken = fcmCreds
		}
		if fcmCfg.ServiceAccountJSON != "" || fcmCfg.AccessToken != "" {
			cfg.FCM = NewFCMTransport(fcmCfg)
		}
	}
	if vapidPriv := get("WEBPUSH_VAPID_PRIVATE"); vapidPriv != "" {
		cfg.Web = NewWebPushTransport(WebPushConfig{
			VAPIDPrivateKey: vapidPriv,
			VAPIDPublicKey:  get("WEBPUSH_VAPID_PUBLIC"),
			Subscriber:      get("WEBPUSH_SUBJECT"),
			Clock:           a.Clock,
		})
	}

	sinkURL := get("PUSH_SINK_URL")
	if sinkURL == "" && (a.Config.Env == "" || strings.EqualFold(a.Config.Env, "local") || strings.EqualFold(a.Config.Env, "test")) {
		sinkURL = defaultLocalPushSinkURL
	}
	if sinkURL != "" {
		cfg.Fallback = NewSinkTransport(sinkURL, nil, a.Clock)
	}

	return NewRouter(cfg)
}
