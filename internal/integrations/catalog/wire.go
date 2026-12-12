package catalog

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// CloudRepoKeyIntegrationCatalog is the hugo-cloud App.Repos key storing the
	// prodcap.IntegrationCatalog implementation backed by the Top-20 YAML catalog.
	CloudRepoKeyIntegrationCatalog = "integration_catalog"

	// CloudRepoKeyMCPRegistryCatalog is the hugo-cloud App.Repos key storing the
	// internal/mcp/registry.IntegrationCatalog adapter backed by the Top-20 YAML catalog.
	CloudRepoKeyMCPRegistryCatalog = "mcp_integration_catalog"
)

var (
	hugodMu       sync.RWMutex
	hugodCatalogs = map[*botapp.App]*Catalog{}
)

// WireCloud registers the embedded Top-20 integration catalog and its
// MCP-REGISTRY adapter onto hugo-cloud's App repository registry.
func WireCloud(a *cloudapp.App) {
	if a == nil || a.Repos == nil {
		return
	}
	opts := []Option{}
	if a.Logger != nil {
		opts = append(opts, WithLogger(a.Logger))
	}
	cat, err := New(opts...)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(LogEvent,
				slog.String("op", "wire_cloud"),
				slog.String("outcome", "failed"),
				slog.String("error", err.Error()),
			)
		}
		return
	}
	var portCatalog prodcap.IntegrationCatalog = cat
	a.Repos.Register(CloudRepoKeyIntegrationCatalog, portCatalog)
	a.Repos.Register(CloudRepoKeyMCPRegistryCatalog, cat.RegistryAdapter())

	if a.Logger != nil {
		a.Logger.Info(LogEvent,
			slog.String("op", "wire_cloud"),
			slog.Int("catalog_count", len(cat.manifests)),
			slog.String("outcome", "wired"),
		)
	}
}

// FromCloudApp retrieves the wired *Catalog from hugo-cloud's App if registered.
func FromCloudApp(a *cloudapp.App) (*Catalog, bool) {
	if a == nil || a.Repos == nil {
		return nil, false
	}
	raw, ok := a.Repos.Lookup(CloudRepoKeyIntegrationCatalog)
	if !ok {
		return nil, false
	}
	cat, ok := raw.(*Catalog)
	return cat, ok
}

// WireHugod attaches the embedded Top-20 integration catalog to a hugod App
// lifecycle and cleans up the handle when the App closes.
func WireHugod(a *botapp.App) error {
	if a == nil {
		return fmt.Errorf("integration catalog: hugod app is nil")
	}
	opts := []Option{}
	if a.Logger != nil {
		opts = append(opts, WithLogger(a.Logger))
	}
	cat, err := New(opts...)
	if err != nil {
		return fmt.Errorf("integration catalog: wire hugod: %w", err)
	}

	hugodMu.Lock()
	hugodCatalogs[a] = cat
	hugodMu.Unlock()

	a.AddCloseHook(func(_ context.Context) error {
		hugodMu.Lock()
		delete(hugodCatalogs, a)
		hugodMu.Unlock()
		return nil
	})

	if a.Logger != nil {
		a.Logger.Info(LogEvent,
			slog.String("op", "wire_hugod"),
			slog.Int("catalog_count", len(cat.manifests)),
			slog.String("outcome", "wired"),
		)
	}
	return nil
}

// ForHugodApp returns the Top-20 integration catalog wired onto a, or nil if
// WireHugod has not been called for a.
func ForHugodApp(a *botapp.App) *Catalog {
	if a == nil {
		return nil
	}
	hugodMu.RLock()
	defer hugodMu.RUnlock()
	return hugodCatalogs[a]
}
