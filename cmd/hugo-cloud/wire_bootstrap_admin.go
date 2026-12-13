package main

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/seed"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

const bootstrapAdminStartupTimeout = 10 * time.Second

// wireBootstrapAdmin idempotently provisions the cloud bootstrap admin account
// and Argon2id password credential on `hugo-cloud-api` startup so a fresh cloud
// deployment has working credentials immediately out of the box (CR-026).
func wireBootstrapAdmin(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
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
		return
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
	// Reload local Casbin policy whenever bootstrap provisioning ran cleanly
	// (even if a peer replica won the advisory lock milliseconds earlier), and
	// broadcast NotifyChange when this replica mutated rows.
	if changed || (isPostgres && !strings.EqualFold(a.Config.Env, "local") && !strings.EqualFold(a.Config.Env, "test")) {
		if r, ok := enf.(policyReloader); ok && r != nil {
			_ = r.ReloadPolicy(ctx)
		}
	}
	if changed {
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
