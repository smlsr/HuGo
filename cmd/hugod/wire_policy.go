package main

import (
	"fmt"

	"github.com/hugo-ai/hugo/internal/bot/app"
	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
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
	if a.Store != nil && a.Store.DB() != nil {
		storeOpts := []approvalsstore.Option{
			approvalsstore.WithServiceName("hugod"),
		}
		if a.Logger != nil {
			storeOpts = append(storeOpts, approvalsstore.WithLogger(a.Logger))
		}
		if a.Clock != nil {
			storeOpts = append(storeOpts, approvalsstore.WithClock(a.Clock))
		}
		appStore, err := approvalsstore.Open(approvalsstore.DialectSQLite, a.Store.DB(), storeOpts...)
		if err != nil {
			return fmt.Errorf("wireBotPolicy: open sqlite approvals store: %w", err)
		}
		var auditOpts []policyaudit.Option
		if a.Clock != nil {
			auditOpts = append(auditOpts, policyaudit.WithClock(a.Clock))
		}
		if a.Logger != nil {
			auditOpts = append(auditOpts, policyaudit.WithLogger(a.Logger))
		}
		rec := policyaudit.New(appStore.AuditChain(), auditOpts...)
		opts = append(opts, policyengine.WithAuditWriter(rec))
	}
	browserrouter.SetBotPolicy(a, policyengine.New(opts...))
	return nil
}
