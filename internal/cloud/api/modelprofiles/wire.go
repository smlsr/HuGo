package modelprofiles

import (
	"context"
	"encoding/json"
	"log/slog"

	"gorm.io/gorm"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
	storemodelprofiles "github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

type deviceCommandsAdapter struct {
	repo *devices.CommandRepo
}

func (a deviceCommandsAdapter) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if a.repo == nil {
		return ports.Command{}, ports.ErrBotOffline
	}
	cmd, err := a.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

type isTaintedChecker interface {
	IsTainted(runID string) bool
}

type isTaintedAdapter struct {
	checker isTaintedChecker
}

func (a isTaintedAdapter) Tainted(ctx context.Context, runID string) (bool, error) {
	if a.checker == nil {
		return false, nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return true, err
		}
	}
	if runID == "" {
		return false, nil
	}
	return a.checker.IsTainted(runID), nil
}

type policyTaintAdapter struct {
	policy ports.Policy
}

func (a policyTaintAdapter) Tainted(ctx context.Context, runID string) (bool, error) {
	if a.policy == nil || runID == "" {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	acct, _ := ports.AccountFromContext(ctx)
	dec, err := a.policy.Decide(ctx, ports.PolicyRequest{
		AccountID: acct,
		RunID:     runID,
		Kind:      ports.ActionKindChange,
		Target:    "model_policy",
		Call:      ports.ToolCall{Name: "put_model_policy"},
	})
	if err != nil {
		return true, err
	}
	if dec.Outcome == ports.PolicyOutcomeDeny && (dec.Step == taint.StepTaint || dec.RuleID == taint.RuleHardBlockModelPolicy) {
		return true, nil
	}
	return false, nil
}

func resolveTaintChecker(a *app.App) TaintChecker {
	if a == nil {
		return nil
	}
	if a.Repos != nil {
		for _, key := range []string{"policy.taint_tracker", "taint.tracker"} {
			if raw, ok := a.Repos.Lookup(key); ok && raw != nil {
				if tc, ok := raw.(TaintChecker); ok {
					return tc
				}
				if ic, ok := raw.(isTaintedChecker); ok {
					return isTaintedAdapter{checker: ic}
				}
			}
		}
	}
	if a.Policy != nil {
		if tc, ok := a.Policy.(TaintChecker); ok {
			return tc
		}
		if ic, ok := a.Policy.(isTaintedChecker); ok {
			return isTaintedAdapter{checker: ic}
		}
		return policyTaintAdapter{policy: a.Policy}
	}
	tracker := taint.New(taint.WithLogger(a.Logger))
	if a.Repos != nil {
		a.Repos.Register("policy.taint_tracker", tracker)
	}
	return tracker
}

type coreAccountOwnerResolver struct {
	grants      ports.GrantRepo[corestore.Grant]
	memberships ports.MembershipRepo[corestore.Membership]
}

func (r coreAccountOwnerResolver) ResolveAccountOwnerUserID(ctx context.Context) (string, error) {
	if r.grants != nil {
		for _, role := range []string{"owner", "admin"} {
			page, err := r.grants.List(ctx, ports.ListOpts{
				Limit:  1,
				Filter: map[string]string{"role": role},
			})
			if err != nil {
				return "", err
			}
			if len(page.Items) > 0 && page.Items[0].UserID != "" {
				return page.Items[0].UserID, nil
			}
		}
	}
	if r.memberships != nil {
		page, err := r.memberships.List(ctx, ports.ListOpts{Limit: 1})
		if err != nil {
			return "", err
		}
		if len(page.Items) > 0 && page.Items[0].UserID != "" {
			return page.Items[0].UserID, nil
		}
	}
	return "", ports.ErrNotFound
}

func resolveAccountOwnerResolver(a *app.App) AccountOwnerResolver {
	if a == nil || a.Repos == nil {
		return nil
	}
	var (
		grants      ports.GrantRepo[corestore.Grant]
		memberships ports.MembershipRepo[corestore.Membership]
	)
	if raw, ok := a.Repos.Lookup("core.grants"); ok && raw != nil {
		grants, _ = raw.(ports.GrantRepo[corestore.Grant])
	}
	if raw, ok := a.Repos.Lookup("core.memberships"); ok && raw != nil {
		memberships, _ = raw.(ports.MembershipRepo[corestore.Membership])
	}
	if grants == nil && memberships == nil {
		return nil
	}
	return coreAccountOwnerResolver{grants: grants, memberships: memberships}
}

// WireApp attaches the 15 CR-010 model profiles, governance policy, catalog,
// pre-flight select, and conversation run handlers onto hugo-cloud's App
// container during composition root initialization.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	cfg := Config{
		Commands:    a.Commands,
		Forwarder:   a.Forwarder,
		Bus:         a.Bus,
		Clock:       a.Clock,
		Logger:      a.Logger,
		ServiceName: a.Config.ServiceName,
	}

	var coreDB *gorm.DB
	if a.Repos != nil {
		if rawCore, ok := a.Repos.Lookup("core.store"); ok {
			if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
				coreDB = cs.DB()
				tiersDialect := tiersstore.DialectSQLite
				if cs.Dialect() == corestore.DialectPostgres {
					tiersDialect = tiersstore.DialectPostgres
				}
				if ts, tsErr := tiersstore.New(tiersDialect, coreDB); tsErr == nil {
					cfg.CloudModelFilter = ts
				}
			}
		}

		// Resolve CR-010 repositories registered by modelprofiles.WireCloud.
		if raw, ok := a.Repos.Lookup(storemodelprofiles.RepoNameModelProfiles); ok {
			cfg.Profiles, _ = raw.(modelselect.ModelProfileRepo)
		}
		if raw, ok := a.Repos.Lookup(storemodelprofiles.RepoNameAccountModelPolicies); ok {
			cfg.Policies, _ = raw.(modelselect.AccountModelPolicyRepo)
		}
		if raw, ok := a.Repos.Lookup(storemodelprofiles.RepoNameSelectionReceipts); ok {
			cfg.Receipts, _ = raw.(modelselect.SelectionReceiptRepo)
		}
		if cfg.Receipts == nil {
			if raw, ok := a.Repos.Lookup("modelselect.receipts"); ok {
				cfg.Receipts, _ = raw.(modelselect.SelectionReceiptRepo)
			}
		}

		// Resolve staged prompt store and model selector.
		if st, ok := stage.Lookup(a.Repos); ok {
			cfg.StagedPrompts = st
		} else if raw, ok := a.Repos.Lookup("modelselect.staged_prompts"); ok {
			cfg.StagedPrompts, _ = raw.(modelselect.StagedPromptStore)
		}

		if sel, ok := selector.Lookup(a.Repos); ok {
			cfg.Selector = sel
		} else if raw, ok := a.Repos.Lookup("modelselect.selector"); ok {
			cfg.Selector, _ = raw.(modelselect.ModelSelector)
		}

		if raw, ok := a.Repos.Lookup("inference.catalog_provider"); ok {
			cfg.Catalog, _ = raw.(selector.CatalogProvider)
		}

		// Resolve Casbin enforcer.
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
			cfg.Enforcer, _ = raw.(*authzenforcer.Enforcer)
		}

		cfg.OwnerResolver = resolveAccountOwnerResolver(a)

		// Resolve bots/conversations/messages/runs store.
		if rawBots, ok := a.Repos.Lookup("bots.store"); ok {
			if bs, ok := rawBots.(*bots.Store); ok && bs != nil {
				cfg.Bots = bs.Bots()
				cfg.Conversations = bs.Conversations()
				cfg.Messages = bs.Messages()
				cfg.Runs = bs.Runs()
			}
		}

		if rawDev, ok := a.Repos.Lookup("devices.store"); ok {
			if ds, ok := rawDev.(*devices.Store); ok && ds != nil {
				cfg.BotLeases = ds.BotLeases
				if cfg.Commands == nil {
					cfg.Commands = deviceCommandsAdapter{repo: ds.Commands}
				}
			}
		}

		if rawAud, ok := a.Repos.Lookup("policy.audit_recorder"); ok {
			cfg.PolicyAudit, _ = rawAud.(*audit.Recorder)
		}
		if rawDevRes, ok := a.Repos.Lookup("conversations.device_resolver"); ok {
			cfg.DeviceResolver, _ = rawDevRes.(BotDeviceResolver)
		}
		if a.Repos.Idempotency != nil {
			cfg.Idempotency = a.Repos.Idempotency
		}
	}

	if cfg.Enforcer == nil && a.Enforcer != nil {
		cfg.Enforcer, _ = a.Enforcer.(*authzenforcer.Enforcer)
	}
	if cfg.Taint == nil {
		cfg.Taint = resolveTaintChecker(a)
	}

	// Open GORM-backed stores over coreDB when not already registered.
	if coreDB != nil {
		if cfg.Bots == nil || cfg.Conversations == nil || cfg.Messages == nil || cfg.Runs == nil {
			if bs, err := bots.New(coreDB, bots.DialectPostgres, bots.WithClock(a.Clock), bots.WithLogger(a.Logger)); err == nil {
				cfg.Bots = bs.Bots()
				cfg.Conversations = bs.Conversations()
				cfg.Messages = bs.Messages()
				cfg.Runs = bs.Runs()
			}
		}
		if cfg.BotLeases == nil {
			if ds, err := devices.NewStore(coreDB, devices.DialectPostgres, devices.WithClock(a.Clock), devices.WithLogger(a.Logger)); err == nil {
				cfg.BotLeases = ds.BotLeases
				if cfg.Commands == nil {
					cfg.Commands = deviceCommandsAdapter{repo: ds.Commands}
				}
			}
		}
		if cfg.Catalog == nil {
			cfg.Catalog = selector.NewPriceListCatalogProvider(coreDB, selector.DefaultCloudCatalog()).WithClock(a.Clock)
		}
		if cfg.Auditor == nil || cfg.PolicyAudit == nil {
			if appStore, err := approvals.OpenGORM(coreDB, approvals.WithClock(a.Clock), approvals.WithLogger(a.Logger)); err == nil {
				if cfg.Auditor == nil {
					cfg.Auditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
				}
				if cfg.PolicyAudit == nil {
					cfg.PolicyAudit = audit.New(appStore.AuditChain(), audit.WithClock(a.Clock))
				}
			}
		}
	}

	h, err := New(cfg)
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("modelprofiles.wire_failed", slog.String("error", err.Error()))
		}
		return
	}

	a.Server = WrapServer(a.Server, h)
}
