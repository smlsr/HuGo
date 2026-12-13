package push

import (
	"context"
	"os"
	"strings"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const defaultLocalPushSinkURL = "http://hugo-fakes:8080/fake/sink/push"

// WireApp wires the MOB-PUSH concrete ports.Push router ("push.provider") and
// event fan-out service ("push.service") onto hugo-cloud's API and worker apps.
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

	var enf EntitlementChecker
	if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := raw.(*authzenforcer.Enforcer); ok && e != nil {
			enf = e
		}
	}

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
	if a.Bus != nil {
		_ = svc.Start(context.Background())
	}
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
		cfg.APNs = NewAPNsTransport(APNsConfig{
			Endpoint:  get("APNS_ENDPOINT"),
			Topic:     get("APNS_TOPIC"),
			AuthToken: apnsKey,
			Clock:     a.Clock,
		})
	}
	if fcmCreds := get("FCM_CREDENTIALS"); fcmCreds != "" {
		if ep := get("FCM_ENDPOINT"); ep != "" {
			cfg.FCM = NewFCMTransport(FCMConfig{
				Endpoint:    ep,
				AccessToken: fcmCreds,
				Clock:       a.Clock,
			})
		}
	}
	if vapid := get("WEBPUSH_VAPID_PRIVATE"); vapid != "" {
		cfg.Web = NewWebPushTransport(WebPushConfig{
			VAPIDAuthHeader: vapid,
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
