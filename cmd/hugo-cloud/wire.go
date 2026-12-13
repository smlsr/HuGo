package main

import (
	"context"
	"io"

	"github.com/hugo-ai/hugo/internal/auth/apikeys"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	googlejitauth "github.com/hugo-ai/hugo/internal/auth/googlejit"
	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	provideradmin "github.com/hugo-ai/hugo/internal/auth/provideradmin"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	scimgroups "github.com/hugo-ai/hugo/internal/auth/scim/groups"
	scimusers "github.com/hugo-ai/hugo/internal/auth/scim/users"
	authtoken "github.com/hugo-ai/hugo/internal/auth/token"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	accountsapi "github.com/hugo-ai/hugo/internal/cloud/api/accounts"
	approvalsapi "github.com/hugo-ai/hugo/internal/cloud/api/approvals"
	"github.com/hugo-ai/hugo/internal/cloud/api/assignments"
	cloudaudit "github.com/hugo-ai/hugo/internal/cloud/api/audit"
	"github.com/hugo-ai/hugo/internal/cloud/api/authloopback"
	cloudauthproviders "github.com/hugo-ai/hugo/internal/cloud/api/authproviders"
	botsapi "github.com/hugo-ai/hugo/internal/cloud/api/bots"
	browserbackendsapi "github.com/hugo-ai/hugo/internal/cloud/api/browserbackends"
	cloudchannels "github.com/hugo-ai/hugo/internal/cloud/api/channels"
	"github.com/hugo-ai/hugo/internal/cloud/api/computerctl"
	computersapi "github.com/hugo-ai/hugo/internal/cloud/api/computers"
	conversationsapi "github.com/hugo-ai/hugo/internal/cloud/api/conversations"
	"github.com/hugo-ai/hugo/internal/cloud/api/credentials"
	cloudknowledge "github.com/hugo-ai/hugo/internal/cloud/api/knowledge"
	apimcp "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	cloudmemory "github.com/hugo-ai/hugo/internal/cloud/api/memory"
	modelprofilesapi "github.com/hugo-ai/hugo/internal/cloud/api/modelprofiles"
	notificationsapi "github.com/hugo-ai/hugo/internal/cloud/api/notifications"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	pluginsapi "github.com/hugo-ai/hugo/internal/cloud/api/plugins"
	policiesapi "github.com/hugo-ai/hugo/internal/cloud/api/policies"
	profileapi "github.com/hugo-ai/hugo/internal/cloud/api/profile"
	promptpackapi "github.com/hugo-ai/hugo/internal/cloud/api/promptpack"
	promptsapi "github.com/hugo-ai/hugo/internal/cloud/api/prompts"
	publicapi "github.com/hugo-ai/hugo/internal/cloud/api/public"
	apipush "github.com/hugo-ai/hugo/internal/cloud/api/push"
	"github.com/hugo-ai/hugo/internal/cloud/api/research"
	routinesapi "github.com/hugo-ai/hugo/internal/cloud/api/routines"
	runsapi "github.com/hugo-ai/hugo/internal/cloud/api/runs"
	showcaseapi "github.com/hugo-ai/hugo/internal/cloud/api/showcase"
	apisignin "github.com/hugo-ai/hugo/internal/cloud/api/signin"
	skillsapi "github.com/hugo-ai/hugo/internal/cloud/api/skills"
	storageapi "github.com/hugo-ai/hugo/internal/cloud/api/storage"
	teachapi "github.com/hugo-ai/hugo/internal/cloud/api/teach"
	tokenpolicyapi "github.com/hugo-ai/hugo/internal/cloud/api/tokenpolicy"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/blobs"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	cloudevents "github.com/hugo-ai/hugo/internal/cloud/events"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	inferbilling "github.com/hugo-ai/hugo/internal/cloud/inference/billing"
	inferproxy "github.com/hugo-ai/hugo/internal/cloud/inference/proxy"
	"github.com/hugo-ai/hugo/internal/cloud/mcpgateway"
	cloudoffline "github.com/hugo-ai/hugo/internal/cloud/offline"
	"github.com/hugo-ai/hugo/internal/cloud/placement"
	cloudpush "github.com/hugo-ai/hugo/internal/cloud/push"
	"github.com/hugo-ai/hugo/internal/cloud/registry"
	"github.com/hugo-ai/hugo/internal/cloud/versiongate"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	integrationcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	"github.com/hugo-ai/hugo/internal/mfa"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
	"github.com/hugo-ai/hugo/internal/routines/ingress"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	notificationsstore "github.com/hugo-ai/hugo/internal/store/notifications"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	synccommands "github.com/hugo-ai/hugo/internal/sync/commands"
	syncconflict "github.com/hugo-ai/hugo/internal/sync/conflict"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	tunnelforward "github.com/hugo-ai/hugo/internal/tunnel/forward"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	tunnelrouting "github.com/hugo-ai/hugo/internal/tunnel/routing"
	"github.com/hugo-ai/hugo/internal/vault"
)

// App aliases internal/cloud/app.App so wire.go registrations use the
// canonical register(func(*App)) signature.
type App = app.App

var registrations []app.Registration

// register appends a feature module wiring callback to the hugo-cloud
// composition root. Feature tickets append one line in init() below.
func register(fn func(*App)) {
	if fn == nil {
		return
	}
	registrations = append(registrations, fn)
}

// SeedRunner executes `hugo-cloud seed`. Registered by CON-SEED-FW via
// registerSeedRunner.
type SeedRunner func(ctx context.Context, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int

var seedRunner SeedRunner

// registerSeedRunner installs the concrete seed command runner (CON-SEED-FW).
func registerSeedRunner(fn SeedRunner) {
	seedRunner = fn
}

func init() {
	// Append-only feature ticket registrations:
	// register(func(a *App) { ... })
	registerSeedRunner(func(ctx context.Context, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
		return seed.RunCLI(ctx, args, stdout, stderr, seedCommandDeps(ctx, lookupEnv))
	})
	register(fleet.WireApp)
	register(mcpskills.WireCloud)
	register(modelprofiles.WireCloud)
	register(corestore.WireApp)
	register(wireCloudPolicy) // must precede vault, browserrouter, mfa, credentials, selector, research, modelprofiles
	register(authproviders.WireApp)
	register(provideradmin.WireApp)
	register(authweb.WireApp)
	register(authzload.WireApp)
	register(capabilities.WireCloud)
	register(vault.WireCloud)
	register(browserrouter.WireCloud)
	register(prodcapstore.WireCloud)
	register(authzenforcer.WireApp)
	register(mfa.WireCloud)
	register(integrationcatalog.WireCloud)
	register(stage.WireApp)
	register(synccommands.WireCloud)
	register(apipush.WireApp)
	register(pluginsapi.WireApp)
	register(apikeys.WireApp)
	register(policiesapi.WireApp)
	register(inferbilling.WireApp)
	register(runsapi.WireApp)
	register(cloudaudit.WireApp)
	register(approvalsapi.WireApp)
	register(accountsapi.WireApp)
	register(credentials.WireApp)
	register(entitlements.WireApp)
	register(authdevices.WireApp)
	register(tunnelhub.WireApp)
	register(tunnelrouting.WireApp)
	register(tunnelforward.WireApp)
	register(syncingest.WireApp)
	register(synccommands.WireHub)
	register(syncconflict.WireCloud)
	register(skillsapi.WireCloud)
	register(selector.WireApp)
	register(conversationsapi.WireApp)
	register(apisignin.WireApp)
	register(cloudchannels.WireApp)
	register(assignments.WireApp)
	register(computerctl.WireApp)
	register(platformadmin.WireCloud)
	register(platformapi.WireApp)
	register(platformbifrost.WireCloud)
	register(mcpgateway.WireApp)
	register(teachapi.WireApp)
	register(blobs.WireApp)
	register(storageapi.WireApp)
	register(registry.WireApp)
	register(routinesapi.WireApp)
	register(cloudmemory.WireApp)
	register(cloudknowledge.WireApp)
	register(botsapi.WireApp)
	register(inferproxy.WireApp)
	register(scimusers.WireApp)
	register(scimgroups.WireApp)
	register(apimcp.WireApp)
	register(publicapi.WireApp)
	register(computersapi.WireApp)
	register(versiongate.WireApp)
	register(cloudpush.WireApp) // must precede notificationsapi.WireApp (reads push.provider at wire time)
	register(placement.WireApp)
	register(profileapi.WireApp)
	register(googlejitauth.WireApp)
	register(cloudauthproviders.WireApp)
	register(authloopback.WireApp)
	register(tokenpolicyapi.WireApp)
	register(notificationsstore.WireCloud)
	register(notificationsapi.WireApp)
	register(authtoken.WireApp)
	register(passwordauth.WireApp)
	register(wireBootstrapAdmin)
	register(browserbackendsapi.WireApp)
	register(ingress.WireApp)
	register(modelprofilesapi.WireApp)
	register(cloudoffline.WireApp)
	register(cloudevents.WireApp)
	register(research.WireApp)
	register(showcaseapi.WireApp)
	register(promptsapi.WireApp)
	register(promptpackapi.WireApp)
}
