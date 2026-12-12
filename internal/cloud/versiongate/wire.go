package versiongate

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// WireApp wires the CR-009 version gate into hugo-cloud for both RoleAPI
// (prepended HTTP 426 middleware + immediate PUT invalidation + bus listener)
// and RoleHub (cached tunnel.version_gate + live WS 4426 eviction bus
// listener). Registered from cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleHub {
		return
	}

	wireCtx := context.Background()
	ttl := parseTTLConfig(configValue(wireCtx, a.Secrets, "HUGO_VERSION_POLICY_CACHE_TTL"), DefaultCacheTTL)

	var (
		derivedMu    sync.Mutex
		derivedCore  *corestore.Store
		derivedStore prodcap.VersionPolicyStore
	)
	deriveFromCoreStore := func() prodcap.VersionPolicyStore {
		if a.Repos == nil {
			return nil
		}
		rawCore, ok := a.Repos.Lookup("core.store")
		if !ok {
			return nil
		}
		cs, ok := rawCore.(*corestore.Store)
		if !ok || cs == nil || cs.DB() == nil {
			return nil
		}
		derivedMu.Lock()
		defer derivedMu.Unlock()
		if derivedCore == cs && derivedStore != nil {
			return derivedStore
		}
		dialect := prodcapstore.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			dialect = prodcapstore.DialectSQLite
		}
		if pcs, err := prodcapstore.NewFromGORM(cs.DB(), dialect, prodcapstore.WithLogger(a.Logger), prodcapstore.WithClock(a.Clock)); err == nil {
			derivedCore = cs
			derivedStore = pcs.ClientVersionPolicies()
			return derivedStore
		}
		return nil
	}

	enforceDefault := defaultEnforceForEnv(a.Config.Env)
	enforceLookup := func(ctx context.Context) bool {
		raw := configValue(ctx, a.Secrets, "HUGO_ENFORCE_CLIENT_VERSION")
		if raw == "" {
			return enforceDefault
		}
		val, ok := parseBoolConfig(raw)
		if !ok {
			return enforceDefault
		}
		return val
	}

	var (
		remoteFetcher   PolicyFetcher
		initialPolicies []prodcap.ClientVersionPolicy
	)
	if a.Config.Role == app.RoleHub {
		if apiBaseURL := resolveHubPolicyAPIURL(wireCtx, a.Secrets); apiBaseURL != "" {
			remoteFetcher = &HTTPPolicyFetcher{BaseURL: apiBaseURL}
		}
		if rawJSON := configValue(wireCtx, a.Secrets, "HUGO_VERSION_POLICIES_JSON"); rawJSON != "" {
			initialPolicies = parseInitialPoliciesJSON(rawJSON)
		}
	}

	gate := New(Config{
		StoreLookup: func() prodcap.VersionPolicyStore {
			if a.Repos != nil {
				for _, key := range []string{prodcapstore.RepoNameClientVersionPolicies, "prodcap.client_version_policies"} {
					if raw, ok := a.Repos.Lookup(key); ok {
						if st, ok := raw.(prodcap.VersionPolicyStore); ok && st != nil {
							return st
						}
					}
				}
			}
			return deriveFromCoreStore()
		},
		PolicyFetcher:   remoteFetcher,
		InitialPolicies: initialPolicies,
		BusLookup: func() ports.Bus {
			if a.Bus != nil {
				return a.Bus
			}
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("bus"); ok {
					if b, ok := raw.(ports.Bus); ok && b != nil {
						return b
					}
				}
			}
			return nil
		},
		EvictorLookup: func() SessionEvictor {
			if a.Repos == nil {
				return nil
			}
			if raw, ok := a.Repos.Lookup(tunnelhub.RepoNameHub); ok {
				if ev, ok := raw.(SessionEvictor); ok && ev != nil {
					return ev
				}
			}
			return nil
		},
		Clock:         a.Clock,
		Logger:        a.Logger,
		Telemetry:     a.Telemetry,
		CacheTTL:      ttl,
		Env:           a.Config.Env,
		EnforceLookup: enforceLookup,
	})

	if a.Repos != nil {
		a.Repos.Register(RepoNameGate, gate)
	}

	switch a.Config.Role {
	case app.RoleAPI:
		// Prepend so outdated authenticated AND unauthenticated requests receive
		// HTTP 426 before auth/Casbin/PlannedMiddleware run, while exempt routes
		// pass straight through to their handlers (AC-1, AC-2, AC-6).
		mw := gen.MiddlewareFunc(gate.Middleware())
		a.APIMiddlewares = append([]gen.MiddlewareFunc{mw}, a.APIMiddlewares...)
		a.AddRoleRunner(app.RoleAPI, gate.RunBusListener)

	case app.RoleHub:
		if a.Repos != nil {
			a.Repos.Register(tunnelhub.RepoNameVersionGate, gate)
			if raw, ok := a.Repos.Lookup(tunnelhub.RepoNameHub); ok {
				if h, ok := raw.(*tunnelhub.Hub); ok && h != nil {
					h.SetVersionGate(gate)
				}
			}
		}
		a.AddRoleRunner(app.RoleHub, gate.RunBusListener)
	}
}

func configValue(ctx context.Context, secrets ports.Secrets, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if secrets != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if val, err := secrets.Get(ctx, string(ports.SecretSchemeEnv)+":"+key); err == nil {
			return strings.TrimSpace(val)
		}
		return ""
	}
	return strings.TrimSpace(os.Getenv(key))
}

func parseBoolConfig(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func parseTTLConfig(raw string, fallback time.Duration) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func resolveHubPolicyAPIURL(ctx context.Context, secrets ports.Secrets) string {
	for _, key := range []string{"HUGO_VERSION_POLICY_API_URL", "HUGO_API_BASE_URL", "HUGO_API_URL"} {
		raw := strings.TrimSpace(configValue(ctx, secrets, key))
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u == nil || u.Host == "" {
			continue
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme == "http" || scheme == "https" {
			return strings.TrimRight(raw, "/")
		}
	}
	return ""
}

func parseInitialPoliciesJSON(raw string) []prodcap.ClientVersionPolicy {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var list []prodcap.ClientVersionPolicy
	if err := json.Unmarshal([]byte(raw), &list); err == nil && len(list) > 0 {
		return list
	}
	var byPlatform map[string]prodcap.ClientVersionPolicy
	if err := json.Unmarshal([]byte(raw), &byPlatform); err == nil && len(byPlatform) > 0 {
		out := make([]prodcap.ClientVersionPolicy, 0, len(byPlatform))
		for k, pol := range byPlatform {
			if !pol.Platform.Valid() {
				pol.Platform = prodcap.Platform(strings.ToLower(strings.TrimSpace(k)))
			}
			if pol.Platform.Valid() {
				out = append(out, pol)
			}
		}
		return out
	}
	return nil
}
