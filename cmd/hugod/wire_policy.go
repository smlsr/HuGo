package main

import (
	"github.com/hugo-ai/hugo/internal/bot/app"
	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
)

func wireBotPolicy(a *app.App) error {
	if a == nil {
		return nil
	}
	var opts []policyengine.Option
	if a.Logger != nil {
		opts = append(opts, policyengine.WithLogger(a.Logger))
	}
	if a.Telemetry != nil {
		opts = append(opts, policyengine.WithTelemetry(a.Telemetry))
	}
	browserrouter.SetBotPolicy(a, policyengine.New(opts...))
	return nil
}
