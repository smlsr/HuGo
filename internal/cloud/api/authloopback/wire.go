package authloopback

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/apikeys"
	"github.com/hugo-ai/hugo/internal/auth/loopback"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeloopback "github.com/hugo-ai/hugo/internal/store/loopback"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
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

	signingKey := resolveAppSessionSigningKey(context.Background(), a)

	var sessions loopback.SessionIssuer
	if rawSess, ok := a.Repos.Lookup("auth.web.sessions"); ok {
		if s, ok := rawSess.(loopback.SessionIssuer); ok && s != nil {
			sessions = s
		}
	}
	if sessions == nil {
		s, err := authweb.NewSessionService(authweb.SessionConfig{
			DB:         coreStore.DB(),
			SigningKey: signingKey,
			Env:        a.Config.Env,
			Issuer:     a.Config.BaseURL,
			Clock:      a.Clock,
			Logger:     a.Logger,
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

	var inst *telemetry.Instruments
	if a.Telemetry != nil && a.Telemetry.Instruments != nil {
		inst = a.Telemetry.Instruments
	}
	svc, err := loopback.NewService(loopback.Config{
		Store:           ls,
		Sessions:        sessions,
		AccountResolver: loopback.NewGORMAccountResolver(coreStore.DB()),
		BaseURL:         a.Config.BaseURL,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Instruments:     inst,
	})
	if err != nil {
		logWireError(a.Logger, "wire_loopback_service_failed")
		return
	}

	var auditor enforcer.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	trustedRaw := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES"))
	if trustedRaw == "" {
		trustedRaw = strings.TrimSpace(os.Getenv("HUGO_TRUSTED_PROXIES"))
	}

	handler, err := NewHandler(HandlerConfig{
		Service:          svc,
		EnforcerResolver: appEnforcerResolver(a),
		Auditor:          auditor,
		TrustedProxies:   ParseTrustedProxies(trustedRaw),
		Clock:            a.Clock,
		Logger:           a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "wire_loopback_handler_failed")
		return
	}

	var jwtFallback enforcer.Authenticator
	jwtAuthn, jwtErr := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey:     signingKey,
		Env:            a.Config.Env,
		ExpectedIssuer: a.Config.BaseURL,
		Store:          coreStore,
		Clock:          a.Clock,
	})
	if jwtErr != nil {
		logWireError(a.Logger, "wire_loopback_authenticator_failed")
		jwtFallback = enforcer.AuthenticatorFunc(func(context.Context, *http.Request) (enforcer.Principal, error) {
			return enforcer.Principal{}, enforcer.ErrUnauthenticated
		})
	} else {
		jwtFallback = jwtAuthn
	}

	// Resolve `auth.apikeys.authenticator` dynamically per request so `hugo_sk_`
	// API keys are authenticated via CompositeAuthenticator regardless of whether
	// `apikeys.WireApp` registered before or after `authloopback.WireApp`.
	authn := enforcer.AuthenticatorFunc(func(ctx context.Context, r *http.Request) (enforcer.Principal, error) {
		if a != nil && a.Repos != nil {
			if rawKeyAuthn, ok := a.Repos.Lookup("auth.apikeys.authenticator"); ok && rawKeyAuthn != nil {
				if keyAuthn, ok := rawKeyAuthn.(*apikeys.BearerAuthenticator); ok && keyAuthn != nil {
					return apikeys.NewCompositeAuthenticator(keyAuthn, jwtFallback).Authenticate(ctx, r)
				}
				if keyAuthn, ok := rawKeyAuthn.(enforcer.Authenticator); ok {
					if tok, okBearer := bearerTokenFromRequest(r); okBearer && apikeys.IsAPIKeyToken(tok) {
						return keyAuthn.Authenticate(ctx, r)
					}
				}
			}
		}
		return jwtFallback.Authenticate(ctx, r)
	})

	a.Repos.Register("auth.loopback.store", ls)
	a.Repos.Register("auth.loopback.service", svc)
	a.Repos.Register("auth.loopback.handler", handler)

	// Prepend a route-scoped middleware before `enforcer.Middleware` for ONLY
	// `POST /api/v1/auth/app/handoffs/{handoffId}/complete` so JSON
	// `body.account_id` workspace overrides resolve target membership (`404` +
	// `cross_tenant` audit) and enforce Casbin `self:write` in the target
	// account domain instead of failing early against the caller's home domain.
	a.APIMiddlewares = append(
		[]gen.MiddlewareFunc{completeRouteMiddleware(handler, authn, coreStore, auditor, a.Logger)},
		a.APIMiddlewares...,
	)

	srv := newLoopbackServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func completeRouteMiddleware(
	handler *Handler,
	authn enforcer.Authenticator,
	coreStore *corestore.Store,
	auditor enforcer.AuditRecorder,
	logger *slog.Logger,
) gen.MiddlewareFunc {
	var acctLookup enforcer.AccountLookup
	if coreStore != nil {
		acctLookup = enforcer.NewCoreAccountLookup(coreStore.Accounts())
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handoffID, matched := extractCompleteHandoffID(r)
			if !matched {
				next.ServeHTTP(w, r)
				return
			}

			principal, ok := enforcer.PrincipalFromContext(r.Context())
			if !ok {
				var err error
				principal, err = authn.Authenticate(r.Context(), r)
				if err != nil {
					writeNoStoreHeaders(w)
					writeUniformAuthRefusal(w, r)
					return
				}
			}

			if targetRaw, hasTarget, tErr := enforcer.DefaultTargetAccountResolver(r.Context(), r, nil); tErr != nil {
				writeNoStoreHeaders(w)
				httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
				return
			} else if hasTarget && !sameTenantAccount(r.Context(), principal, targetRaw, acctLookup) {
				authz, concreteEnf := handler.resolveAuthorizer()
				if authz == nil {
					writeNoStoreHeaders(w)
					writeServiceUnavailable(w, r)
					return
				}
				platformAllowed, pErr := authz.Enforce(r.Context(), principal.Subject, enforcer.PlatformDomain, AuthzObj, AuthzActWrite)
				if pErr != nil {
					writeNoStoreHeaders(w)
					httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
					return
				}
				if !platformAllowed {
					writeNoStoreHeaders(w)
					enforcer.RejectCrossTenant(w, r, principal, AuthzObj, AuthzActWrite, auditor, concreteEnf, logger)
					return
				}
			}

			var params gen.CompleteAppAuthHandoffParams
			if vals, found := r.Header[http.CanonicalHeaderKey("Idempotency-Key")]; found {
				if len(vals) != 1 {
					writeNoStoreHeaders(w)
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, &gen.TooManyValuesForParamError{
						ParamName: "Idempotency-Key",
						Count:     len(vals),
					})
					return
				}
				k := gen.IdempotencyKey(vals[0])
				params.IdempotencyKey = &k
			}

			ctx := enforcer.WithPrincipal(r.Context(), principal)
			if strings.TrimSpace(principal.AccountID) != "" {
				ctx = ports.WithAccount(ctx, principal.AccountID)
			}
			handler.CompleteAppAuthHandoff(w, r.WithContext(ctx), handoffID, params)
		})
	}
}

// extractCompleteHandoffID matches strictly
// `POST /api/v1/auth/app/handoffs/{handoffId}/complete`.
func extractCompleteHandoffID(r *http.Request) (string, bool) {
	if r == nil || r.Method != http.MethodPost || r.URL == nil {
		return "", false
	}
	p := r.URL.Path
	if !strings.HasPrefix(p, "/") {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) != 7 {
		return "", false
	}
	if parts[0] != "api" ||
		parts[1] != "v1" ||
		parts[2] != "auth" ||
		parts[3] != "app" ||
		parts[4] != "handoffs" ||
		parts[5] == "" ||
		parts[6] != "complete" {
		return "", false
	}
	return parts[5], true
}

func bearerTokenFromRequest(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	parts := strings.Fields(strings.TrimSpace(r.Header.Get("Authorization")))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

func sameTenantAccount(ctx context.Context, principal enforcer.Principal, targetRaw string, lookup enforcer.AccountLookup) bool {
	target := strings.TrimSpace(targetRaw)
	if target == "" {
		return true
	}
	if strings.HasPrefix(target, enforcer.AccountDomainPrefix) {
		target = strings.TrimSpace(strings.TrimPrefix(target, enforcer.AccountDomainPrefix))
	}
	if principal.AccountID != "" && strings.EqualFold(target, principal.AccountID) {
		return true
	}
	if principal.AccountSlug != "" && strings.EqualFold(target, principal.AccountSlug) {
		return true
	}
	if lookup != nil {
		if resolvedID, resolvedSlug, ok := lookup.ResolveAccountID(ctx, target); ok {
			if principal.AccountID != "" && strings.EqualFold(resolvedID, principal.AccountID) {
				return true
			}
			if principal.AccountSlug != "" && resolvedSlug != "" && strings.EqualFold(resolvedSlug, principal.AccountSlug) {
				return true
			}
		}
	}
	return false
}

func resolveAppSessionSigningKey(ctx context.Context, a *app.App) string {
	if a == nil || a.Secrets == nil {
		return ""
	}
	if val, err := a.Secrets.Get(ctx, "env:SESSION_SIGNING_KEY"); err == nil {
		trimmed := strings.TrimSpace(val)
		if trimmed != "" && trimmed != "__GENERATE_HEX32__" {
			if strings.HasPrefix(strings.ToLower(trimmed), string(ports.SecretSchemeGSM)+":") {
				if gsmVal, gsmErr := a.Secrets.Get(ctx, trimmed); gsmErr == nil && strings.TrimSpace(gsmVal) != "" {
					return strings.TrimSpace(gsmVal)
				}
			} else {
				return trimmed
			}
		}
	}
	for _, key := range []string{"SESSION_SIGNING_KEY", "hugo-session-signing-key"} {
		if id, ok := a.Config.SecretIDs[key]; ok && strings.TrimSpace(id) != "" {
			ref := strings.TrimSpace(id)
			if !strings.HasPrefix(strings.ToLower(ref), string(ports.SecretSchemeGSM)+":") {
				ref = string(ports.SecretSchemeGSM) + ":" + ref
			}
			if gsmVal, err := a.Secrets.Get(ctx, ref); err == nil && strings.TrimSpace(gsmVal) != "" {
				return strings.TrimSpace(gsmVal)
			}
		}
	}
	return ""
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
