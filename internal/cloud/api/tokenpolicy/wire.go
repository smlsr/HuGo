package tokenpolicy

import (
	"context"
	"crypto/ed25519"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	authtp "github.com/hugo-ai/hugo/internal/auth/tokenpolicy"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// RepoKeyService is the repository lookup key where WireApp registers the
	// domain *authtp.Service for cross-module consumption.
	RepoKeyService = "tokenpolicy.service"

	// RepoKeyStore is the repository lookup key where WireApp registers the
	// *storetp.Store.
	RepoKeyStore = "tokenpolicy.store"
)

var hugodStores sync.Map // *botapp.App -> *storetp.Store

// WireApp wires CAP-AUTH-TOKEN-TTL handlers, store, and domain service onto
// hugo-cloud's API App from cmd/hugo-cloud/wire.go.
func WireApp(a *cloudapp.App) {
	if a == nil || a.Config.Role != cloudapp.RoleAPI || a.Repos == nil {
		return
	}
	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return
	}

	rawKey := resolveAppSessionSigningKey(context.Background(), a)
	var privKey ed25519.PrivateKey
	switch {
	case rawKey != "":
		parsed, parseErr := dev.ParseSigningKey(rawKey)
		if parseErr != nil {
			if a.Logger != nil {
				a.Logger.Error(LogEvent, slog.String("outcome", "wire_signing_key_invalid"))
			}
			return
		}
		privKey = parsed
	case dev.IsAllowedEnv(a.Config.Env):
		privKey = dev.DefaultLocalSigningKey()
	default:
		if a.Logger != nil {
			a.Logger.Error(LogEvent, slog.String("outcome", "wire_signing_key_missing"))
		}
		return
	}

	clockFn := func() time.Time { return time.Now().UTC() }
	if a.Clock != nil {
		clockFn = func() time.Time { return a.Clock.Now().UTC() }
	}

	tpStore, err := storetp.OpenGORM(context.Background(), store.DB(), clockFn)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(LogEvent, slog.String("outcome", "wire_store_failed"), slog.String("error", err.Error()))
		}
		return
	}

	var auditor authtp.AuditAppender
	var refusalAuditor authzenforcer.AuditRecorder
	if appStore, appErr := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		auditor = appStore.AuditChain()
		refusalAuditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	var delegate authtp.ReauthNotifier
	if rawNotifier, ok := a.Repos.Lookup("notify.reauth_notifier"); ok {
		if rn, ok := rawNotifier.(authtp.ReauthNotifier); ok {
			delegate = rn
		}
	}
	notifier := &authtp.BusReauthNotifier{
		Bus:      a.Bus,
		Delegate: delegate,
	}

	baseURL := strings.TrimRight(strings.TrimSpace(a.Config.BaseURL), "/")
	if baseURL == "" {
		baseURL = dev.DefaultIssuer
	}
	envName := strings.TrimSpace(a.Config.Env)

	svc, err := authtp.NewService(authtp.Config{
		Store:      tpStore,
		CoreDB:     store.DB(),
		PrivateKey: privKey,
		Issuer:     baseURL,
		Audience:   dev.DefaultAudience,
		Env:        envName,
		BaseURL:    baseURL,
		Notifier:   notifier,
		Auditor:    auditor,
		Clock:      clockFn,
		Logger:     a.Logger,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(LogEvent, slog.String("outcome", "wire_service_failed"), slog.String("error", err.Error()))
		}
		return
	}

	var authz Authorizer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if enf, ok := rawEnf.(*authzenforcer.Enforcer); ok && enf != nil {
			authz = enf
		}
	}
	if authz == nil && a.Enforcer != nil {
		authz = a.Enforcer
	}

	h, err := NewHandler(Config{
		Service:         svc,
		Authorizer:      authz,
		RefusalAuditor:  refusalAuditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Logger:          a.Logger,
		Clock:           clockFn,
		SkipAuthzCheck:  false,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(LogEvent, slog.String("outcome", "wire_handler_failed"), slog.String("error", err.Error()))
		}
		return
	}

	a.Repos.Register(RepoKeyStore, tpStore)
	a.Repos.Register(RepoKeyService, svc)
	a.Server = WrapServer(a.Server, h)
}

// WireHugod binds bot-local SQLite token-policy metadata storage directly onto
// hugod's shared `hugod.db` connection (`a.Store.DB()`) so companion daemons
// and local subagent workers persist class expiry and pending re-auth state
// across restarts (cmd/hugod/wire.go).
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	gdb, err := gorm.Open(corestore.NewSQLiteDialectorWithConn(a.Store.DB()), &gorm.Config{
		Logger:               logger.Discard,
		DisableAutomaticPing: true,
	})
	if err != nil {
		return err
	}
	clockFn := func() time.Time { return time.Now().UTC() }
	if a.Clock != nil {
		clockFn = func() time.Time { return a.Clock.Now().UTC() }
	}
	st, err := storetp.OpenGORM(context.Background(), gdb, clockFn)
	if err != nil {
		return err
	}
	hugodStores.Store(a, st)
	a.AddCloseHook(func(context.Context) error {
		hugodStores.Delete(a)
		return nil
	})
	return nil
}

// FromHugod returns the *storetp.Store attached to hugod App a, if wired.
func FromHugod(a *botapp.App) (*storetp.Store, bool) {
	if a == nil {
		return nil, false
	}
	v, ok := hugodStores.Load(a)
	if !ok {
		return nil, false
	}
	st, ok := v.(*storetp.Store)
	return st, ok && st != nil
}

func resolveAppSessionSigningKey(ctx context.Context, a *cloudapp.App) string {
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
