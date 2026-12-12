package main

import (
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/bot/service"
	cachemanager "github.com/hugo-ai/hugo/internal/cache/manager"
	storageapi "github.com/hugo-ai/hugo/internal/cloud/api/storage"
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
	register(func(a *app.App) error {
		return service.WireApp(a.Config.DataDir, a.AddCloseHook, a.Logger)
	})
	register(localapi.Wire)
	register(cachemanager.WireApp)
	register(storageapi.WireHugod)
}
