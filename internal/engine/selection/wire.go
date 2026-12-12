package selection

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/hugoinference"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CloudURLSecretEnv overrides the hugo-cloud origin URL for F22 calls.
	CloudURLSecretEnv = "HUGO_CLOUD_URL"

	// CloudTokenSecretRef is the ports.Secrets ref read for paired cloud bearer auth.
	CloudTokenSecretRef = "keychain:hugod/cloud_device_token"
)

var (
	wiredMu sync.RWMutex
	wired   = make(map[*app.App]*Orchestrator)
)

// Wire constructs and attaches a hybrid F22 selection Orchestrator onto hugod's
// App composition root (cmd/hugod/wire.go), backed by the synced local SQLite
// account_model_policies store (CAP-MDL-SCHEMA), ENG-CATALOG registry, local
// agent run loop, and hugo-cloud HTTP client.
func Wire(a *app.App) error {
	if a == nil {
		return fmt.Errorf("selection: app is nil")
	}

	mpStore, ok := modelprofiles.LookupBotStore(a)
	if !ok || mpStore == nil {
		// Lightweight bootstrap apps without a SQLite store skip orchestrator wiring.
		return nil
	}

	reg := xai.RegistryFromApp(a)
	if reg == nil {
		reg = registry.New(
			registry.WithSecrets(a.Secrets),
			registry.WithClock(a.Clock),
			registry.WithLogger(a.Logger),
		)
	}

	var localRunner LocalRunExecutor
	if evLog := eventlog.FromApp(a); evLog != nil {
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    evLog,
			Registry:  reg,
			Clock:     a.Clock,
			Telemetry: a.Telemetry,
		})
		if err != nil {
			return fmt.Errorf("selection: build local run loop: %w", err)
		}
		localRunner = runner
	}

	cloudURL := strings.TrimSpace(os.Getenv(CloudURLSecretEnv))
	if cloudURL == "" {
		cloudURL = hugoinference.DefaultBaseURL
	}
	cloudClient, err := NewCloudClient(CloudClientConfig{
		BaseURL: cloudURL,
		TokenProvider: func(ctx context.Context) (string, error) {
			if a.Secrets == nil {
				return "", nil
			}
			tok, getErr := a.Secrets.Get(ctx, CloudTokenSecretRef)
			if errors.Is(getErr, ports.ErrNotFound) {
				return "", nil
			}
			return tok, getErr
		},
	})
	if err != nil {
		return fmt.Errorf("selection: build cloud client: %w", err)
	}

	orch, err := NewOrchestrator(OrchestratorConfig{
		Registry:      reg,
		Policies:      mpStore.Policies(),
		CloudSelector: cloudClient,
		CloudRunner:   cloudClient,
		Evictor:       cloudClient,
		LocalRunner:   localRunner,
		Receipts:      mpStore.Receipts(),
		Clock:         a.Clock,
		Logger:        a.Logger,
	})
	if err != nil {
		return fmt.Errorf("selection: build orchestrator: %w", err)
	}

	wiredMu.Lock()
	wired[a] = orch
	wiredMu.Unlock()

	a.AddCloseHook(func(context.Context) error {
		wiredMu.Lock()
		delete(wired, a)
		wiredMu.Unlock()
		return nil
	})
	return nil
}

// FromApp returns the selection Orchestrator wired onto a by Wire, or nil if none.
func FromApp(a *app.App) *Orchestrator {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	return wired[a]
}
