package tokenpolicy

import (
	"context"
	"crypto/ed25519"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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
)

const (
	// RepoKeyService is the repository lookup key where WireApp registers the
	// domain *authtp.Service for cross-module consumption.
	RepoKeyService = "tokenpolicy.service"

	// RepoKeyStore is the repository lookup key where WireApp registers the
	// *storetp.Store.
	RepoKeyStore = "tokenpolicy.store"
)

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

	privKey := resolveSessionSigningKey()
	baseURL := strings.TrimSpace(os.Getenv("HUGO_BASE_URL"))
	if baseURL == "" {
		baseURL = dev.DefaultIssuer
	}
	envName := strings.TrimSpace(os.Getenv("HUGO_ENV"))
	if envName == "" {
		envName = "local"
	}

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
	skipAuthz := false
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if enf, ok := rawEnf.(*authzenforcer.Enforcer); ok && enf != nil {
			authz = enf
			skipAuthz = true
		}
	} else if a.Enforcer != nil {
		authz = a.Enforcer
	}

	h, err := NewHandler(Config{
		Service:         svc,
		Authorizer:      authz,
		RefusalAuditor:  refusalAuditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Logger:          a.Logger,
		Clock:           clockFn,
		SkipAuthzCheck:  skipAuthz,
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

// WireHugod initializes bot-local SQLite token-policy metadata storage on
// hugod so companion daemons and local subagent workers persist class expiry
// and pending re-auth state across restarts (cmd/hugod/wire.go).
func WireHugod(a *botapp.App) error {
	if a == nil {
		return nil
	}
	dataDir := strings.TrimSpace(a.Config.DataDir)
	if dataDir == "" {
		return nil
	}
	dbPath := filepath.Join(dataDir, "tokenpolicy.db")
	db, err := gorm.Open(corestore.NewSQLiteDialector(dbPath), &gorm.Config{
		Logger: logger.Discard,
	})
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := storetp.OpenGORM(context.Background(), db, nil); err != nil {
		_ = sqlDB.Close()
		return err
	}
	a.AddCloseHook(func(_ context.Context) error {
		return sqlDB.Close()
	})
	return nil
}

func resolveSessionSigningKey() ed25519.PrivateKey {
	if raw := strings.TrimSpace(os.Getenv("SESSION_SIGNING_KEY")); raw != "" {
		if priv, err := dev.ParseSigningKey(raw); err == nil {
			return priv
		}
	}
	return dev.DefaultLocalSigningKey()
}
