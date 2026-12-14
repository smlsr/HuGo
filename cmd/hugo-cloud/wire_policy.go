package main

import (
	"github.com/hugo-ai/hugo/internal/cloud/app"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

// wireCloudPolicy registers the fail-closed cloud policy engine and (when
// Postgres/core.store is active) the hash-chained audit recorder before
// downstream capability modules (vault, browserrouter, mfa, credentials,
// selector, research, modelprofiles) run.
func wireCloudPolicy(a *app.App) {
	if a == nil {
		return
	}

	var auditWriter policyengine.AuditWriter

	if a.Repos != nil {
		if rawRec, ok := a.Repos.Lookup("policy.audit_recorder"); ok {
			if rec, ok := rawRec.(*policyaudit.Recorder); ok && rec != nil {
				auditWriter = rec
			}
		}

		if auditWriter == nil {
			var chain policyaudit.Chain
			if rawChain, ok := a.Repos.Lookup("approvals.audit_chain"); ok {
				if c, ok := rawChain.(policyaudit.Chain); ok && c != nil {
					chain = c
				}
			}

			if chain == nil {
				var appStore *approvals.Store
				if rawStore, ok := a.Repos.Lookup("approvals.store"); ok {
					if existing, ok := rawStore.(*approvals.Store); ok && existing != nil {
						appStore = existing
					}
				}
				if appStore == nil {
					if rawCore, ok := a.Repos.Lookup("core.store"); ok {
						if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
							var appOpts []approvals.Option
							if a.Logger != nil {
								appOpts = append(appOpts, approvals.WithLogger(a.Logger))
							}
							if a.Clock != nil {
								appOpts = append(appOpts, approvals.WithClock(a.Clock))
							}
							if opened, err := approvals.OpenGORM(cs.DB(), appOpts...); err == nil {
								appStore = opened
								a.Repos.Register("approvals.store", appStore)
							}
						}
					}
				}
				if appStore != nil {
					chain = appStore.AuditChain()
					a.Repos.Register("approvals.audit_chain", chain)
				}
			}

			if chain != nil {
				var recOpts []policyaudit.Option
				if a.Clock != nil {
					recOpts = append(recOpts, policyaudit.WithClock(a.Clock))
				}
				if a.Logger != nil {
					recOpts = append(recOpts, policyaudit.WithLogger(a.Logger))
				}
				rec := policyaudit.New(chain, recOpts...)
				a.Repos.Register("policy.audit_recorder", rec)
				auditWriter = rec
			}
		}
	}

	if a.Policy == nil {
		var engOpts []policyengine.Option
		if a.Telemetry != nil {
			engOpts = append(engOpts, policyengine.WithTelemetry(a.Telemetry))
		}
		if a.Logger != nil {
			engOpts = append(engOpts, policyengine.WithLogger(a.Logger))
		}
		if auditWriter != nil {
			engOpts = append(engOpts, policyengine.WithAuditWriter(auditWriter))
		}
		a.Policy = policyengine.New(engOpts...)
	}
}
