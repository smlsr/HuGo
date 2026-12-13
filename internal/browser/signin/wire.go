package signin

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/browser/live"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/mfa"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// BotDeps holds runtime dependencies bound onto hugod's browser sign-in
// Manager and SecretTyper. SetBotDeps may be called either before or after
// Wire executes.
//
// When wiring a real *vault.Service into Vault, construct it with
// `vault.WithPolicy(signin.WrapVaultPolicy(deps.Policy))` so human-approved Ask
// gates verified by SecretTyper.authorizeAndAudit succeed across one-time
// UseCredential approvals, CEL Ask rules, and tainted runs while unapproved
// Ask, hard blocks, and CEL Deny rules still fail closed.
type BotDeps struct {
	Policy    ports.Policy
	Audit     AuditRecorder
	Resumer   Resumer
	MFABroker *mfa.Broker
	Takeover  *live.TakeoverController
	Vault     ports.CredentialVault
	Keychain  ports.Secrets
}

// Runtime bundles the wired Manager and SecretTyper registered onto hugod's App.
type Runtime struct {
	Manager  *Manager
	Typer    *SecretTyper
	Scrubber *vault.Scrubber
}

var (
	appRegistryMu   sync.RWMutex
	appRegistry     = make(map[*botapp.App]*Runtime)
	appDepsRegistry = make(map[*botapp.App]BotDeps)
)

// FromApp returns the sign-in Runtime wired onto hugod's App, or nil.
func FromApp(a *botapp.App) *Runtime {
	if a == nil {
		return nil
	}
	appRegistryMu.RLock()
	defer appRegistryMu.RUnlock()
	return appRegistry[a]
}

// SetBotDeps attaches runtime dependencies to a hugod App. If Wire has already
// registered a Runtime for a, SetBotDeps re-binds Manager and SecretTyper in
// place under lock so live callers observe the updated dependencies immediately.
func SetBotDeps(a *botapp.App, deps BotDeps) {
	if a == nil {
		return
	}
	appRegistryMu.Lock()
	appDepsRegistry[a] = deps
	rt := appRegistry[a]
	appRegistryMu.Unlock()

	if rt != nil {
		if rt.Manager != nil {
			rt.Manager.bindDeps(deps)
		}
		if rt.Typer != nil {
			rt.Typer.bindDeps(deps)
		}
	}
}

// Wire registers the browser sign-in Manager and SecretTyper onto hugod's App
// container (cmd/hugod/wire.go). When no policy engine is attached yet, Wire
// registers the runtime in fail-closed mode (refusing side effects until
// dependencies are bound via SetBotDeps) and installs clean shutdown hooks.
func Wire(a *botapp.App) error {
	if a == nil {
		return nil
	}

	appRegistryMu.RLock()
	deps := appDepsRegistry[a]
	appRegistryMu.RUnlock()

	scrubber := vault.NewScrubber()

	// Resolve the configured persistent KMS KEK (`env:KMS_KEY_TOKENS`, per
	// docs/spec/CONFIG-KEYS.md and browserbackends.DefaultKMSKeySecretRef).
	// Never generate an ephemeral random key; when the KEK is unresolvable or
	// invalid, leave cipher and liveViewStore nil so provider Live View handoffs
	// fail closed with ErrLiveViewEncryptionRequired.
	var cipher browserbackends.EnvelopeCipher
	if a.Secrets != nil {
		if rawKEK, err := a.Secrets.Get(context.Background(), browserbackends.DefaultKMSKeySecretRef); err == nil {
			rawBytes := []byte(rawKEK)
			wrapper, wrapErr := browserbackends.NewStaticKMSWrapper(rawBytes)
			zeroBytes(rawBytes)
			if wrapErr == nil {
				if c, cErr := browserbackends.NewEnvelopeCipher(wrapper); cErr == nil {
					cipher = c
				}
			}
		}
	}
	if cipher == nil && a.Logger != nil {
		a.Logger.Warn(
			LogEvent,
			slog.String("service", botapp.ServiceName),
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "kms_unavailable"),
			slog.String("version", buildinfo.FullVersion()),
			slog.String("commit", buildinfo.ShortHash()),
		)
	}

	var (
		signInStore   SignInStore
		liveViewStore LiveViewStore
		contextStore  SessionContextStore
		closers       []func() error
	)

	if a.Store != nil && a.Store.DB() != nil {
		compStore, err := computers.OpenSQLDB(a.Store.DB(), computers.DialectSQLite, computers.WithLogger(a.Logger))
		if err != nil {
			return fmt.Errorf("browser signin wire: open computers store: %w", err)
		}
		brwOpts := []browserbackends.StoreOption{
			browserbackends.WithLogger(a.Logger),
			browserbackends.WithClock(a.Clock),
		}
		if cipher != nil {
			brwOpts = append(brwOpts, browserbackends.WithCipher(cipher))
		}
		brwStore, err := browserbackends.OpenSQLDB(a.Store.DB(), browserbackends.DialectSQLite, brwOpts...)
		if err != nil {
			_ = compStore.Close()
			return fmt.Errorf("browser signin wire: open browserbackends store: %w", err)
		}
		signInStore = compStore.SignInRequests()
		if cipher != nil {
			liveViewStore = brwStore.SignInLiveViews()
		}
		contextStore = brwStore.Sessions()
		closers = append(closers, compStore.Close, brwStore.Close)
	}

	mgr := NewManager(ManagerConfig{
		Policy:              deps.Policy,
		Audit:               deps.Audit,
		Store:               signInStore,
		LiveViewStore:       liveViewStore,
		SessionContextStore: contextStore,
		Cipher:              cipher,
		Resumer:             deps.Resumer,
		Takeover:            deps.Takeover,
		MFABroker:           deps.MFABroker,
		Scrubber:            scrubber,
		Bus:                 a.Bus,
		DeviceID:            "hugod",
		Clock:               a.Clock,
		Logger:              a.Logger,
		Telemetry:           a.Telemetry,
	})

	// Never wire daemon-wide a.Secrets directly as the browser typing Keychain;
	// only an explicitly bound Keychain (scoped per account+origin via
	// BindKeychainOrigin) and/or Vault is used.
	typer := NewSecretTyper(SecretTyperConfig{
		Policy:    deps.Policy,
		Audit:     deps.Audit,
		Keychain:  deps.Keychain,
		Vault:     deps.Vault,
		MFABroker: deps.MFABroker,
		Scrubber:  scrubber,
		Bus:       a.Bus,
		DeviceID:  "hugod",
		Clock:     a.Clock,
		Logger:    a.Logger,
		Telemetry: a.Telemetry,
	})

	rt := &Runtime{
		Manager:  mgr,
		Typer:    typer,
		Scrubber: scrubber,
	}

	appRegistryMu.Lock()
	appRegistry[a] = rt
	appRegistryMu.Unlock()

	if a.Logger != nil {
		a.Logger.Info(
			LogEvent,
			slog.String("service", botapp.ServiceName),
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "wired"),
			slog.String("version", buildinfo.FullVersion()),
			slog.String("commit", buildinfo.ShortHash()),
		)
	}

	a.AddCloseHook(func(_ context.Context) error {
		appRegistryMu.Lock()
		delete(appRegistry, a)
		delete(appDepsRegistry, a)
		appRegistryMu.Unlock()
		var firstErr error
		for _, fn := range closers {
			if err := fn(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	})

	return nil
}
