package main

import (
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/bot/service"
	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	cloudaudit "github.com/hugo-ai/hugo/internal/cloud/api/audit"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	integrationcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	localroutines "github.com/hugo-ai/hugo/internal/routines/local"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	syncoutbox "github.com/hugo-ai/hugo/internal/sync/outbox"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
)

// Registrar wires one feature module onto hugod's App during startup.
// This file is append-only: feature tickets add one register(...) call here.
type Registrar func(*app.App) error

var registrars []Registrar

// register appends a feature registrar to hugod's composition root.
func register(fn Registrar) {
	if fn != nil {
		registrars = append(registrars, fn)
	}
}

func wireRegistrars() []func(*app.App) error {
	out := make([]func(*app.App) error, len(registrars))
	for i, r := range registrars {
		out[i] = r
	}
	return out
}

// Feature tickets append register(...) calls below in init().
func init() {
	// Example: register(localapi.Wire)
	register(eventlog.Wire)
	register(modelprofiles.WireBot)
	register(func(a *app.App) error {
		return service.WireApp(a.Config.DataDir, a.AddCloseHook, a.Logger)
	})
	register(localapi.Wire)
	register(browserrouter.Wire)
	register(xai.Wire)
	register(integrationcatalog.WireHugod)
	register(cloudaudit.WireHugod)
	register(tunnelclient.Wire)
	register(syncoutbox.Wire)
	register(localroutines.Wire)
}
