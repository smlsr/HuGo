package main

import (
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/companion"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/bot/pipelinesync"
	"github.com/hugo-ai/hugo/internal/bot/selfupdate"
	"github.com/hugo-ai/hugo/internal/bot/service"
	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	browsersignin "github.com/hugo-ai/hugo/internal/browser/signin"
	cachemanager "github.com/hugo-ai/hugo/internal/cache/manager"
	cloudaudit "github.com/hugo-ai/hugo/internal/cloud/api/audit"
	browserbackendsapi "github.com/hugo-ai/hugo/internal/cloud/api/browserbackends"
	computersapi "github.com/hugo-ai/hugo/internal/cloud/api/computers"
	notificationsapi "github.com/hugo-ai/hugo/internal/cloud/api/notifications"
	profileapi "github.com/hugo-ai/hugo/internal/cloud/api/profile"
	promptpackapi "github.com/hugo-ai/hugo/internal/cloud/api/promptpack"
	promptsapi "github.com/hugo-ai/hugo/internal/cloud/api/prompts"
	storageapi "github.com/hugo-ai/hugo/internal/cloud/api/storage"
	tokenpolicyapi "github.com/hugo-ai/hugo/internal/cloud/api/tokenpolicy"
	googleengine "github.com/hugo-ai/hugo/internal/engine/google"
	"github.com/hugo-ai/hugo/internal/engine/selection"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	integrationcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	platformotel "github.com/hugo-ai/hugo/internal/platform/otel"
	"github.com/hugo-ai/hugo/internal/research/gatherer"
	localroutines "github.com/hugo-ai/hugo/internal/routines/local"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	synccommands "github.com/hugo-ai/hugo/internal/sync/commands"
	syncconflict "github.com/hugo-ai/hugo/internal/sync/conflict"
	syncoutbox "github.com/hugo-ai/hugo/internal/sync/outbox"
	teachsession "github.com/hugo-ai/hugo/internal/teach/session"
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
	register(wireBotPolicy)
	register(browserrouter.Wire)
	register(browsersignin.Wire)
	register(xai.Wire)
	register(selection.Wire)
	register(googleengine.Wire)
	register(integrationcatalog.WireHugod)
	register(cachemanager.WireApp)
	register(cloudaudit.WireHugod)
	register(computersapi.WireHugod)
	register(storageapi.WireHugod)
	register(tunnelclient.Wire)
	register(syncoutbox.Wire)
	register(synccommands.WireBot)
	register(localroutines.Wire)
	register(selfupdate.Wire)
	register(teachsession.WireHugod)
	register(companion.Wire)
	register(gatherer.Wire)
	register(profileapi.WireHugod)
	register(tokenpolicyapi.WireHugod)
	register(notificationsapi.WireHugod)
	register(browserbackendsapi.WireHugod)
	register(syncconflict.WireBot)
	register(platformotel.WireHugod)
	register(promptsapi.WireHugod)
	register(promptpackapi.WireHugod)
	register(pipelinesync.Wire)
}
