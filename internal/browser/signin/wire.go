package signin

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"sync"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Runtime bundles the wired Manager and SecretTyper registered onto hugod's App.
type Runtime struct {
	Manager  *Manager
	Typer    *SecretTyper
	Scrubber *vault.Scrubber
}

var (
	appRegistryMu     sync.RWMutex
	appRegistry       = make(map[*botapp.App]*Runtime)
	appPolicyRegistry = make(map[*botapp.App]ports.Policy)
	appAuditRegistry  = make(map[*botapp.App]AuditRecorder)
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

// SetBotDeps attaches a ports.Policy engine and AuditRecorder to a hugod App
// before Wire executes.
func SetBotDeps(a *botapp.App, pol ports.Policy, aud AuditRecorder) {
	if a == nil {
		return
	}
	appRegistryMu.Lock()
	if pol == nil {
		delete(appPolicyRegistry, a)
	} else {
		appPolicyRegistry[a] = pol
	}
	if aud == nil {
		delete(appAuditRegistry, a)
	} else {
		appAuditRegistry[a] = aud
	}
	appRegistryMu.Unlock()
}

// Wire registers the browser sign-in Manager and SecretTyper onto hugod's App
// container (cmd/hugod/wire.go). When no policy engine is attached yet, Wire
// registers the runtime in fail-closed mode (refusing side effects until a
// policy + audit recorder are bound) and installs clean shutdown hooks.
func Wire(a *botapp.App) error {
	if a == nil {
		return nil
	}

	appRegistryMu.RLock()
	pol := appPolicyRegistry[a]
	aud := appAuditRegistry[a]
	appRegistryMu.RUnlock()

	scrubber := vault.NewScrubber()

	// Create an ephemeral local KMS envelope cipher for encrypting short-lived
	// provider Live View URLs when a cloud KMS cipher is not externally injected.
	masterKey := make([]byte, 32)
	if _, err := rand.Read(masterKey); err != nil {
		return fmt.Errorf("browser signin wire: generate local envelope key: %w", err)
	}
	wrapper, err := browserbackends.NewStaticKMSWrapper(masterKey)
	zeroBytes(masterKey)
	if err != nil {
		return fmt.Errorf("browser signin wire: init envelope key wrapper: %w", err)
	}
	cipher, err := browserbackends.NewEnvelopeCipher(wrapper)
	if err != nil {
		return fmt.Errorf("browser signin wire: init envelope cipher: %w", err)
	}

	var (
		signInStore   SignInStore
		liveViewStore LiveViewStore
		contextStore  SessionContextStore
		closers       []func() error
	)

	if a.Store != nil && a.Store.DB() != nil {
		compStore, err := computers.OpenSQLDB(a.Store.DB(), computers.DialectSQLite, computers.WithLogger(a.Logger))
		if err == nil {
			signInStore = compStore.SignInRequests()
			closers = append(closers, compStore.Close)
		}
		brwStore, err := browserbackends.OpenSQLDB(
			a.Store.DB(),
			browserbackends.DialectSQLite,
			browserbackends.WithLogger(a.Logger),
			browserbackends.WithClock(a.Clock),
			browserbackends.WithCipher(cipher),
		)
		if err == nil {
			liveViewStore = brwStore.SignInLiveViews()
			contextStore = brwStore.Sessions()
			closers = append(closers, brwStore.Close)
		}
	}

	mgr := NewManager(ManagerConfig{
		Policy:              pol,
		Audit:               aud,
		Store:               signInStore,
		LiveViewStore:       liveViewStore,
		SessionContextStore: contextStore,
		Cipher:              cipher,
		Scrubber:            scrubber,
		Bus:                 a.Bus,
		DeviceID:            "hugod",
		Clock:               a.Clock,
		Logger:              a.Logger,
		Telemetry:           a.Telemetry,
	})

	typer := NewSecretTyper(SecretTyperConfig{
		Policy:    pol,
		Audit:     aud,
		Keychain:  a.Secrets,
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
		delete(appPolicyRegistry, a)
		delete(appAuditRegistry, a)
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
