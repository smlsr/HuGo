package gatherer

import (
	"context"
	"fmt"
	"sync"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
)

var (
	appRegistryMu sync.RWMutex
	appRegistry   = map[*botapp.App]*Service{}
)

// FromApp returns the Research Gatherer Service wired onto a hugod App, or nil
// when Wire has not been called for a.
func FromApp(a *botapp.App) *Service {
	if a == nil {
		return nil
	}
	appRegistryMu.RLock()
	defer appRegistryMu.RUnlock()
	return appRegistry[a]
}

// Wire attaches a Research Gatherer Service to a hugod App, backed by hugod's
// local SQLite product-capabilities store (when available), ports.Blobs,
// eventlog.Log / ports.Bus event publishers, and sticky POL-TAINT tracking.
func Wire(a *botapp.App) error {
	if a == nil {
		return nil
	}

	var store Store = NewMemoryStore()
	if a.Store != nil && a.Store.DB() != nil {
		ps, err := storeprodcap.New(a.Store.DB(), storeprodcap.DialectSQLite,
			storeprodcap.WithClock(a.Clock),
			storeprodcap.WithLogger(a.Logger),
		)
		if err != nil {
			return fmt.Errorf("research gatherer wire: open prodcap sqlite store: %w", err)
		}
		store = NewProdcapStore(ps)
	}

	var publishers MultiEventPublisher
	if evLog := eventlog.FromApp(a); evLog != nil {
		publishers = append(publishers, NewEventLogPublisher(evLog))
	}
	if a.Bus != nil {
		publishers = append(publishers, NewBusEventPublisher(a.Bus, botapp.ServiceName, a.Clock))
	}

	svc := New(Config{
		Store:    store,
		Blobs:    a.Blobs,
		Clock:    a.Clock,
		Events:   publishers,
		DeviceID: botapp.ServiceName,
		Logger:   a.Logger,
	})

	appRegistryMu.Lock()
	appRegistry[a] = svc
	appRegistryMu.Unlock()

	a.AddCloseHook(func(_ context.Context) error {
		appRegistryMu.Lock()
		delete(appRegistry, a)
		appRegistryMu.Unlock()
		return nil
	})
	return nil
}
