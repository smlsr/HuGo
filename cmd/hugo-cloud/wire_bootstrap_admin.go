package main

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/seed"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
)

const bootstrapAdminStartupTimeout = 10 * time.Second

// wireBootstrapAdmin idempotently loads baseline Casbin `p` policy rows and
// provisions the cloud bootstrap admin account + Argon2id password credential
// on `hugo-cloud-api` startup so fresh cloud deployments have working login and
// authorization immediately out of the box, even before `make cloud-seed` runs (CR-026).
func wireBootstrapAdmin(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}
	if googlejitstore.IsLocalOrTestEnv(a.Config.Env) {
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
	sqlDB, err := cs.DB().DB()
	if err != nil || sqlDB == nil {
		return
	}
	isPostgres := cs.DB().Dialector != nil &&
		strings.EqualFold(cs.DB().Dialector.Name(), string(corestore.DialectPostgres))

	ctx, cancel := context.WithTimeout(context.Background(), bootstrapAdminStartupTimeout)
	defer cancel()

	mutated := false

	// 1. Ensure baseline Casbin `p` rows from config/casbin/policy.csv exist even
	// when no bootstrap admin password is configured (e.g. signup or OIDC-only fresh deploys).
	if rawLoader, ok := a.Repos.Lookup("authz.policy_loader"); ok {
		if loader, ok := rawLoader.(*authzload.Loader); ok && loader != nil {
			res, loadErr := loader.LoadDefault(ctx)
			if loadErr != nil {
				if a.Logger != nil {
					a.Logger.LogAttrs(ctx, slog.LevelWarn, "seed.bootstrap_policy",
						slog.String("operation", "startup_load"),
						slog.String("outcome", "error"),
					)
				}
			} else if res.Changed > 0 {
				mutated = true
				if isPostgres {
					_, _ = sqlDB.ExecContext(ctx,
						"SELECT pg_notify($1, $2)",
						authzgrants.DefaultNotifyChannel, "startup_policy",
					)
				}
			}
		}
	}

	// 2. Idempotently upsert bootstrap admin account, Argon2id password, and `g` bindings.
	changed, err := seed.EnsureBootstrapAdminOnStartup(ctx, sqlDB, isPostgres, seed.RunOptions{
		Env:        a.Config.Env,
		BaseURL:    a.Config.BaseURL,
		GCPProject: a.Config.GCPProject,
		LookupEnv:  os.LookupEnv,
		Secrets:    a.Secrets,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(ctx, slog.LevelWarn, "seed.bootstrap_admin",
				slog.String("operation", "startup_upsert"),
				slog.String("outcome", "error"),
			)
		}
	} else if changed {
		mutated = true
	}

	type policyReloader interface {
		ReloadPolicy(context.Context) error
	}
	type policyNotifier interface {
		NotifyChange(context.Context) error
	}
	var enf any
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok && rawEnf != nil {
		enf = rawEnf
	} else if a.Enforcer != nil {
		enf = a.Enforcer
	}
	// Reload local Casbin policy whenever startup policy/admin sync ran cleanly
	// (even if a peer replica won the advisory lock milliseconds earlier), and
	// broadcast NotifyChange when this replica mutated rows.
	if mutated || isPostgres {
		if r, ok := enf.(policyReloader); ok && r != nil {
			_ = r.ReloadPolicy(ctx)
		}
	}
	if mutated {
		if n, ok := enf.(policyNotifier); ok && n != nil {
			_ = n.NotifyChange(ctx)
		}
		if a.Logger != nil {
			a.Logger.LogAttrs(ctx, slog.LevelInfo, "seed.bootstrap_admin",
				slog.String("operation", "startup_upsert"),
				slog.String("outcome", "provisioned"),
			)
		}
	}
}
