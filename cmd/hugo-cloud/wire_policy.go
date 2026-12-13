package main

import (
	"github.com/hugo-ai/hugo/internal/cloud/app"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

func wirePolicyAndAudit(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleWorker {
		return
	}

	var appStore *approvalsstore.Store
	if raw, ok := a.Repos.Lookup("approvals.store"); ok {
		if existing, ok := raw.(*approvalsstore.Store); ok && existing != nil {
			appStore = existing
		}
	}
	if appStore == nil {
		rawCore, ok := a.Repos.Lookup("core.store")
		if !ok {
			return
		}
		cs, ok := rawCore.(*corestore.Store)
		if !ok || cs == nil || cs.DB() == nil {
			return
		}
		opened, err := approvalsstore.OpenGORM(cs.DB(),
			approvalsstore.WithLogger(a.Logger),
			approvalsstore.WithClock(a.Clock),
		)
		if err != nil {
			return
		}
		appStore = opened
		a.Repos.Register("approvals.store", appStore)
	}

	chain := appStore.AuditChain()
	a.Repos.Register("approvals.audit_chain", chain)

	var auditOpts []policyaudit.Option
	if a.Clock != nil {
		auditOpts = append(auditOpts, policyaudit.WithClock(a.Clock))
	}
	if a.Logger != nil {
		auditOpts = append(auditOpts, policyaudit.WithLogger(a.Logger))
	}
	rec := policyaudit.New(chain, auditOpts...)
	a.Repos.Register("policy.audit_recorder", rec)

	if a.Policy == nil {
		engOpts := []policyengine.Option{
			policyengine.WithAuditWriter(rec),
		}
		if a.Logger != nil {
			engOpts = append(engOpts, policyengine.WithLogger(a.Logger))
		}
		if a.Telemetry != nil {
			engOpts = append(engOpts, policyengine.WithTelemetry(a.Telemetry))
		}
		a.Policy = policyengine.New(engOpts...)
	}
}
