package notifications

import (
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

// RepoKeyStore is the App.Repos registry key for the universal notifications Store.
const RepoKeyStore = "notifications.store"

// WireCloud registers the SQL-backed notifications Store on hugo-cloud's App
// whenever `core.store` is present.
func WireCloud(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	if _, exists := a.Repos.Lookup(RepoKeyStore); exists {
		return
	}
	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	cs, ok := rawCore.(*corestore.Store)
	if !ok || cs == nil || cs.DB() == nil {
		return
	}
	s, err := OpenGORM(cs.DB(), WithLogger(a.Logger), WithClock(a.Clock))
	if err != nil {
		return
	}
	a.Repos.Register(RepoKeyStore, s)
}
