package isolation

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"testing"
	"time"

	hugodev "github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/auth/apikeys"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/auth/provideradmin"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	scimgroups "github.com/hugo-ai/hugo/internal/auth/scim/groups"
	scimusers "github.com/hugo-ai/hugo/internal/auth/scim/users"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	accountsapi "github.com/hugo-ai/hugo/internal/cloud/api/accounts"
	addressesapi "github.com/hugo-ai/hugo/internal/cloud/api/addresses"
	approvalsapi "github.com/hugo-ai/hugo/internal/cloud/api/approvals"
	"github.com/hugo-ai/hugo/internal/cloud/api/assignments"
	attachmentsapi "github.com/hugo-ai/hugo/internal/cloud/api/attachments"
	cloudaudit "github.com/hugo-ai/hugo/internal/cloud/api/audit"
	"github.com/hugo-ai/hugo/internal/cloud/api/authloopback"
	boardsapi "github.com/hugo-ai/hugo/internal/cloud/api/boards"
	botsapi "github.com/hugo-ai/hugo/internal/cloud/api/bots"
	browserbackendsapi "github.com/hugo-ai/hugo/internal/cloud/api/browserbackends"
	calapi "github.com/hugo-ai/hugo/internal/cloud/api/calendar"
	cloudchannels "github.com/hugo-ai/hugo/internal/cloud/api/channels"
	"github.com/hugo-ai/hugo/internal/cloud/api/computerctl"
	computersapi "github.com/hugo-ai/hugo/internal/cloud/api/computers"
	conversationsapi "github.com/hugo-ai/hugo/internal/cloud/api/conversations"
	"github.com/hugo-ai/hugo/internal/cloud/api/credentials"
	dmsapi "github.com/hugo-ai/hugo/internal/cloud/api/dms"
	cloudknowledge "github.com/hugo-ai/hugo/internal/cloud/api/knowledge"
	kvapi "github.com/hugo-ai/hugo/internal/cloud/api/kv"
	apimcp "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	cloudmemory "github.com/hugo-ai/hugo/internal/cloud/api/memory"
	modelprofilesapi "github.com/hugo-ai/hugo/internal/cloud/api/modelprofiles"
	notificationsapi "github.com/hugo-ai/hugo/internal/cloud/api/notifications"
	peerapi "github.com/hugo-ai/hugo/internal/cloud/api/peer"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	pluginsapi "github.com/hugo-ai/hugo/internal/cloud/api/plugins"
	policiesapi "github.com/hugo-ai/hugo/internal/cloud/api/policies"
	profileapi "github.com/hugo-ai/hugo/internal/cloud/api/profile"
	promptpackapi "github.com/hugo-ai/hugo/internal/cloud/api/promptpack"
	promptsapi "github.com/hugo-ai/hugo/internal/cloud/api/prompts"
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
	transfersapi "github.com/hugo-ai/hugo/internal/cloud/api/transfers"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/blobs"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	inferbilling "github.com/hugo-ai/hugo/internal/cloud/inference/billing"
	"github.com/hugo-ai/hugo/internal/cloud/mcpgateway"
	"github.com/hugo-ai/hugo/internal/cloud/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
	"github.com/hugo-ai/hugo/internal/routines/ingress"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	brwstore "github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	computersstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	storeloopback "github.com/hugo-ai/hugo/internal/store/loopback"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	notificationsstore "github.com/hugo-ai/hugo/internal/store/notifications"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	routinesstore "github.com/hugo-ai/hugo/internal/store/routines"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	modelselectfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

const (
	isolationSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	isolationBaseURL       = "https://hugo.localtest.me"
	isolationGlobexAPIKey  = "hugo_sk_globex_isolation_test_key_000111222333444555666"
)

type cloudIsolationEnv struct {
	app           *app.App
	enforcer      *authzenforcer.Enforcer
	coreStore     *corestore.Store
	clock         ports.Clock
	tokens        map[string]string
	globexAPIKey  string
	seededAcmeIDs *SeededAcmeCatalog
}

func (e *cloudIsolationEnv) tokenFor(t *testing.T, p persona) string {
	t.Helper()
	tok, ok := e.tokens[p.Name]
	if !ok || tok == "" {
		t.Fatalf("missing minted JWT for persona %q", p.Name)
	}
	return tok
}

func strPtr(s string) *string { return &s }

type signingMemoryBlobs struct {
	*fakes.MemoryBlobs
	clock ports.Clock
}

func (s *signingMemoryBlobs) SignedDownloadURL(ctx context.Context, sha256 string, ttl time.Duration) (ports.SignedURL, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.SignedURL{}, err
	}
	return ports.SignedURL{
		URL:       isolationBaseURL + "/signed-blobs/" + sha256,
		ExpiresAt: s.clock.Now().UTC().Add(ttl),
	}, nil
}

func bootRealCloudIsolationEnv(t *testing.T, cat *SeededAcmeCatalog) *cloudIsolationEnv {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := staticClock{now: now}
	logger := telemetry.NewLogger("ver-isolation", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())

	dbPath := filepath.Join(t.TempDir(), "isolation-cloud.db")
	botSQL, err := botapp.OpenSQLiteStore(ctx, dbPath, logger)
	if err != nil {
		t.Fatalf("botapp.OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = botSQL.Close() })
	sqlDB := botSQL.DB()

	// Apply all cloud-only SQLite schemas onto the shared DB so every wired cloud
	// API handler executes real queries against real tables.
	if err := corestore.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if err := devicesstore.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devicesstore.MigrateSQLiteCloudTables: %v", err)
	}
	if err := capabilities.ApplySQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("capabilities.ApplySQLiteCloudTables: %v", err)
	}
	if err := prodcapstore.ApplySQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("prodcapstore.ApplySQLiteCloudTables: %v", err)
	}
	if err := modelprofiles.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("modelprofiles.MigrateSQLite: %v", err)
	}
	if err := notificationsstore.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("notificationsstore.MigrateSQLite: %v", err)
	}
	if err := platformadmin.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("platformadmin.ApplySQLiteSchema: %v", err)
	}

	extraDDL := []string{
		`CREATE TABLE IF NOT EXISTS mcp_gateway_connections (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			server_id TEXT NOT NULL REFERENCES mcp_servers(id),
			token_ciphertext BLOB,
			expires_at DATETIME,
			status TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS publishers (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL REFERENCES accounts(id),
			namespace TEXT NOT NULL UNIQUE,
			verified_domain TEXT,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS publisher_keys (
			id TEXT PRIMARY KEY,
			publisher_id TEXT NOT NULL REFERENCES publishers(id),
			public_key BLOB NOT NULL,
			revoked_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS registry_plugins (
			name TEXT PRIMARY KEY,
			publisher_id TEXT NOT NULL REFERENCES publishers(id),
			description TEXT,
			keywords TEXT,
			listing TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS registry_versions (
			name TEXT REFERENCES registry_plugins(name),
			version TEXT,
			digest TEXT NOT NULL,
			signature BLOB NOT NULL,
			blob_sha TEXT NOT NULL,
			permissions TEXT NOT NULL,
			price_micros INTEGER NOT NULL,
			revoked_at DATETIME,
			published_at DATETIME NOT NULL,
			PRIMARY KEY (name, version)
		)`,
		`CREATE TABLE IF NOT EXISTS plans (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			entitlements TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS account_entitlement_overrides (
			account_id TEXT NOT NULL REFERENCES accounts(id),
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			set_by TEXT NOT NULL,
			reason TEXT NOT NULL,
			set_at DATETIME NOT NULL,
			PRIMARY KEY (account_id, key)
		)`,
		`CREATE TABLE IF NOT EXISTS key_escrow (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			device_id TEXT NOT NULL REFERENCES devices(id),
			name TEXT NOT NULL,
			ciphertext BLOB NOT NULL
		)`,
	}
	for _, stmt := range extraDDL {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply extra cloud DDL: %v\nSQL: %s", err, stmt)
		}
	}

	cStore, err := corestore.NewFromSQLDB(sqlDB, corestore.DialectSQLite, logger, clk)
	if err != nil {
		t.Fatalf("corestore.NewFromSQLDB: %v", err)
	}
	if err := storebilling.ApplySQLiteSchema(ctx, cStore.DB()); err != nil {
		t.Fatalf("storebilling.ApplySQLiteSchema: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, cStore.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	if err := storeloopback.ApplySQLiteSchema(ctx, cStore.DB()); err != nil {
		t.Fatalf("storeloopback.ApplySQLiteSchema: %v", err)
	}
	if err := storetp.MigrateSQLite(ctx, cStore.DB()); err != nil {
		t.Fatalf("storetp.MigrateSQLite: %v", err)
	}
	if ps, err := promptstore.NewFromGORM(cStore.DB(), promptstore.DialectSQLite, promptstore.WithClock(clk), promptstore.WithLogger(logger)); err != nil {
		t.Fatalf("promptstore.NewFromGORM: %v", err)
	} else if err := ps.AutoMigrate(ctx); err != nil {
		t.Fatalf("promptstore.AutoMigrate: %v", err)
	}

	bStore, err := botsstore.NewFromSQL(sqlDB, botsstore.DialectSQLite, botsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("botsstore.NewFromSQL: %v", err)
	}
	dStore, err := devicesstore.NewStore(cStore.DB(), devicesstore.DialectSQLite, devicesstore.WithClock(clk))
	if err != nil {
		t.Fatalf("devicesstore.NewStore: %v", err)
	}
	appStore, err := approvalsstore.OpenGORM(cStore.DB(), approvalsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("approvalsstore.OpenGORM: %v", err)
	}
	rStore, err := routinesstore.New(routinesstore.DialectSQLite, sqlDB)
	if err != nil {
		t.Fatalf("routinesstore.New: %v", err)
	}
	capStore, err := capabilities.New(sqlDB, capabilities.DialectSQLite, capabilities.WithClock(clk))
	if err != nil {
		t.Fatalf("capabilities.New: %v", err)
	}
	mcpStore, err := mcpskills.New(mcpskills.DialectSQLite, sqlDB, mcpskills.WithClock(clk))
	if err != nil {
		t.Fatalf("mcpskills.New: %v", err)
	}
	pStore, err := prodcapstore.New(sqlDB, prodcapstore.DialectSQLite, prodcapstore.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcapstore.New: %v", err)
	}
	compStore, err := computersstore.NewStore(cStore.DB(), computersstore.DialectSQLite)
	if err != nil {
		t.Fatalf("computersstore.NewStore: %v", err)
	}
	mpStore, err := modelprofiles.New(sqlDB, modelprofiles.DialectSQLite, modelprofiles.WithClock(clk))
	if err != nil {
		t.Fatalf("modelprofiles.New: %v", err)
	}
	brwStore, err := brwstore.NewStore(cStore.DB(), brwstore.DialectSQLite, brwstore.WithClock(clk), brwstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("brwstore.NewStore: %v", err)
	}
	notifStore, err := notificationsstore.OpenGORM(cStore.DB(), notificationsstore.WithClock(clk), notificationsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("notificationsstore.OpenGORM: %v", err)
	}
	tpStore, err := storetp.OpenGORM(ctx, cStore.DB(), func() time.Time { return clk.Now().UTC() })
	if err != nil {
		t.Fatalf("storetp.OpenGORM: %v", err)
	}
	stagedStore := modelselectfake.NewStagedPromptStore(clk)
	billStore, err := storebilling.New(storebilling.DialectSQLite, cStore.DB())
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	usageMeter, err := meter.New(billStore, meter.WithClock(clk))
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}

	// Seed accounts, users, memberships, Casbin policy.csv + grouping rows, and
	// real Acme resource rows across every table so cross-tenant 404 is proven
	// against genuinely existing Acme records (never missing rows).
	seedIsolationSQLiteData(t, ctx, now, cStore, bStore, dStore, appStore, rStore, capStore, mcpStore, pStore, compStore, mpStore, brwStore, notifStore, tpStore, stagedStore, cat)

	bus := fakes.NewMemoryBus(clk)
	auditor := authzenforcer.NewMemoryAuditRecorder()
	idemRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	blobBackend := &signingMemoryBlobs{
		MemoryBlobs: fakes.NewMemoryBlobs(clk),
		clock:       clk,
	}
	blobPayload := []byte("acme confidential blob payload")
	blobInfo, err := blobBackend.Put(ports.WithAccount(ctx, AccountAcmeID), bytes.NewReader(blobPayload), "text/plain")
	if err != nil {
		t.Fatalf("seed blob payload: %v", err)
	}
	blobSHA := blobInfo.SHA256
	cat.ParamIDs["sha"] = blobSHA
	cat.LeakTokens = append(cat.LeakTokens, blobSHA, "acme confidential blob payload")
	if err := dStore.Blobs.Put(ports.WithAccount(ctx, AccountAcmeID), devicesstore.Blob{
		AccountID:   AccountAcmeID,
		SHA256:      blobSHA,
		Size:        int64(len(blobPayload)),
		ContentType: strPtr("text/plain"),
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed blob metadata: %v", err)
	}

	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: isolationBaseURL,
	},
		app.WithClock(clk),
		app.WithSecrets(fakes.NewMemorySecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": isolationSigningKeyHex,
			"env:KMS_KEY_DATA":        isolationSigningKeyHex,
		})),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Logger = logger
				a.Bus = bus
				a.Blobs = blobBackend
				a.Tx = cStore
				a.Policy = ports.AllowAllPolicy{}
				a.Repos.Idempotency = idemRepo
				a.Repos.Register("core.store", cStore)
				a.Repos.Register("core.accounts", cStore.Accounts())
				a.Repos.Register("core.users", cStore.Users())
				a.Repos.Register("core.memberships", cStore.Memberships())
				a.Repos.Register("core.grants", cStore.Grants())
				a.Repos.Register("core.sessions", cStore.Sessions())
				a.Repos.Register("core.api_keys", cStore.APIKeys())
				a.Repos.Register("core.oidc_providers", cStore.OIDCProviders())
				a.Repos.Register("core.sso_group_mappings", cStore.SSOGroupMappings())
				a.Repos.Register("core.push_tokens", cStore.PushTokens())
				a.Repos.Register("authz.auditor", auditor)
				a.Repos.Register("bots.store", bStore)
				a.Repos.Register("bots.bots", bStore.Bots())
				a.Repos.Register("bots.grants", bStore.BotGrants())
				a.Repos.Register("bots.runs", bStore.Runs())
				a.Repos.Register("bots.tx", bStore)
				a.Repos.Register("bots", bStore.Bots())
				a.Repos.Register("bot_grants", bStore.BotGrants())
				a.Repos.Register("devices.store", dStore)
				a.Repos.Register("devices.devices", dStore.Devices)
				a.Repos.Register("devices.leases", dStore.BotLeases)
				a.Repos.Register("devices.bot_leases", dStore.BotLeases)
				a.Repos.Register("devices.events", dStore.DeviceEvents)
				a.Repos.Register("devices.commands", dStore.Commands)
				a.Repos.Register("devices", dStore.Devices)
				a.Repos.Register("bot_leases", dStore.BotLeases)
				a.Repos.Register("approvals.store", appStore)
				a.Repos.Register("approvals.audit_chain", appStore.AuditChain())
				a.Repos.Register("routines.store", rStore)
				a.Repos.Register("billing.meter", usageMeter)
				a.Repos.Register("modelselect.policies", mpStore.Policies())
				a.Repos.Register("modelselect.profiles", mpStore.Profiles())
				a.Repos.Register("modelselect.receipts", mpStore.Receipts())
				a.Repos.Register(modelprofiles.RepoNameModelProfiles, mpStore.Profiles())
				a.Repos.Register(modelprofiles.RepoNameAccountModelPolicies, mpStore.Policies())
				a.Repos.Register(modelprofiles.RepoNameSelectionReceipts, mpStore.Receipts())
				a.Repos.Register(stage.RepoKey, stagedStore)
				a.Repos.Register("modelselect.staged_prompts", stagedStore)
				a.Repos.Register("browser_backends.store", brwStore)
				a.Repos.Register("browser_backends", brwStore.Backends())
				a.Repos.Register("browser_routing", brwStore.Routing())
				a.Repos.Register("browser_sessions", brwStore.Sessions())
				a.Repos.Register(notificationsstore.RepoKeyStore, notifStore)
				a.Repos.Register("computers.store", compStore)
				a.Repos.Register("computers", compStore.Computers())
				a.Repos.Register(apisignin.RepoNameSignInRequests, compStore.SignInRequests())
				a.Repos.Register(apisignin.RepoNameComputers, compStore.Computers())
				a.Repos.Register(credentials.RepoKeyCapabilitiesStore, capStore)
				a.Repos.Register(credentials.RepoKeyCredentialsDB, cStore.DB())
				a.Repos.Register(capabilities.RepoNameCredentials, capStore.Credentials())
				a.Repos.Register(capabilities.RepoNameKnowledgeEntries, capStore.Knowledge())
				a.Repos.Register(capabilities.RepoNameSkillFiles, capStore.SkillFiles())
				a.Repos.Register(capabilities.RepoNameSkillScriptApprovals, capStore.SkillScriptApprovals())
				a.Repos.Register("skills", mcpStore.Skills())
				a.Repos.Register("skill_revisions", mcpStore.SkillRevisions())
				a.Repos.Register(mcpskills.RepoNameSkills, mcpStore.Skills())
				a.Repos.Register(mcpskills.RepoNameSkillRevisions, mcpStore.SkillRevisions())
				a.Repos.Register(mcpskills.RepoNameTeachRecordings, mcpStore.TeachRecordings())
				a.Repos.Register(mcpskills.RepoNameMCPServers, mcpStore.MCPServers())
				a.Repos.Register(mcpskills.RepoNameMCPGatewayConnections, mcpStore.MCPGatewayConnections())
				a.Repos.Register(mcpskills.RepoNamePluginsInstalled, mcpStore.PluginsInstalled())
				a.Repos.Register(mcpskills.RepoNamePublishers, mcpStore.Publishers())
				a.Repos.Register(mcpskills.RepoNamePublisherKeys, mcpStore.PublisherKeys())
				a.Repos.Register(mcpskills.RepoNameRegistryPlugins, mcpStore.RegistryPlugins())
				a.Repos.Register(mcpskills.RepoNameRegistryVersions, mcpStore.RegistryVersions())
				a.Repos.Register("prodcap.store", pStore)
				a.Repos.Register(prodcapstore.RepoNameClientVersionPolicies, pStore.ClientVersionPolicies())
				a.Repos.Register(prodcapstore.RepoNameKnownConnectorDirectory, pStore.KnownConnectorDirectory())
				a.Repos.Register(prodcapstore.RepoNameIntegrationDomainPolicies, pStore.IntegrationDomainPolicies())
				a.Repos.Register(prodcapstore.RepoNameDiscoveredIntegrations, pStore.DiscoveredIntegrations())
				a.Repos.Register(prodcapstore.RepoNameMFASitePolicies, pStore.MFASitePolicies())
				a.Repos.Register("routine_workflows", pStore.RoutineWorkflows())
				a.Repos.Register("routine_steps", pStore.RoutineSteps())
				a.Repos.Register("routine_step_runs", pStore.RoutineStepRuns())
				a.Repos.Register(platformapi.RepoKeyPriceCatalog, usageMeter)
			},
			// Exact production middleware & API wiring order from cmd/hugo-cloud/wire.go:
			// authproviders -> provideradmin -> authzload -> authzenforcer -> apikeys (composite API-key-first, JWT-fallback).
			// Note: SQLite uses MaxOpenConns(1), so each WireApp that captures a.Tx receives
			// its own matching store Tx to avoid cross-store nested transaction deadlock.
			authproviders.WireApp,
			provideradmin.WireApp,
			authzload.WireApp,
			authzenforcer.WireApp,
			apikeys.WireApp,
			func(a *app.App) { a.Tx = cStore },
			apipush.WireApp,
			accountsapi.WireApp,
			func(a *app.App) { a.Tx = mcpStore },
			pluginsapi.WireApp,
			skillsapi.WireCloud,
			teachapi.WireApp,
			apimcp.WireApp,
			func(a *app.App) { a.Tx = cStore },
			policiesapi.WireApp,
			inferbilling.WireApp,
			runsapi.WireApp,
			cloudaudit.WireApp,
			approvalsapi.WireApp,
			credentials.WireApp,
			entitlements.WireApp,
			authdevices.WireApp,
			selector.WireApp,
			conversationsapi.WireApp,
			apisignin.WireApp,
			cloudchannels.WireApp,
			assignments.WireApp,
			computerctl.WireApp,
			platformadmin.WireCloud,
			platformapi.WireApp,
			platformbifrost.WireCloud,
			mcpgateway.WireApp,
			blobs.WireApp,
			storageapi.WireApp,
			registry.WireApp,
			routinesapi.WireApp,
			cloudmemory.WireApp,
			cloudknowledge.WireApp,
			botsapi.WireApp,
			scimusers.WireApp,
			scimgroups.WireApp,
			computersapi.WireApp,
			profileapi.WireApp,
			authloopback.WireApp,
			tokenpolicyapi.WireApp,
			notificationsapi.WireApp,
			browserbackendsapi.WireApp,
			ingress.WireApp,
			modelprofilesapi.WireApp,
			research.WireApp,
			showcaseapi.WireApp,
			promptsapi.WireApp,
			promptpackapi.WireApp,
			attachmentsapi.WireApp,
			transfersapi.WireApp,
			kvapi.WireApp,
			calapi.WireApp,
			addressesapi.WireApp,
			peerapi.WireApp,
			dmsapi.WireApp,
			boardsapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("boot real hugo-cloud app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	concreteEnf, ok := cloudApp.Enforcer.(*authzenforcer.Enforcer)
	if !ok || concreteEnf == nil {
		t.Fatalf("expected authzenforcer.WireApp to attach *enforcer.Enforcer, got %T", cloudApp.Enforcer)
	}

	// Mint real HS256 session JWTs for every persona via cmd/hugo/dev.MintToken.
	allPersonas := append([]persona{globexOwnerPersona, globexViewerPersona}, acmeRolePersonas...)
	tokens := make(map[string]string, len(allPersonas))
	for _, p := range allPersonas {
		acctSlug := "acme"
		switch p.AccountID {
		case AccountGlobexID:
			acctSlug = "globex"
		case AccountPlatformID:
			acctSlug = "platform"
		}
		tok, err := hugodev.MintToken(hugodev.MintOptions{
			SigningKey: isolationSigningKeyHex,
			Env:        "local",
			User:       p.Email,
			Account:    acctSlug,
			Issuer:     isolationBaseURL,
			TTL:        time.Hour,
			Now:        func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("MintToken(%s): %v", p.Name, err)
		}
		tokens[p.Name] = tok
	}

	return &cloudIsolationEnv{
		app:           cloudApp,
		enforcer:      concreteEnf,
		coreStore:     cStore,
		clock:         clk,
		tokens:        tokens,
		globexAPIKey:  isolationGlobexAPIKey,
		seededAcmeIDs: cat,
	}
}

func seedIsolationSQLiteData(
	t *testing.T,
	ctx context.Context,
	now time.Time,
	cStore *corestore.Store,
	bStore *botsstore.Store,
	dStore *devicesstore.Store,
	appStore *approvalsstore.Store,
	rStore *routinesstore.Store,
	capStore *capabilities.Store,
	mcpStore *mcpskills.Store,
	pStore *prodcapstore.Store,
	compStore *computersstore.Store,
	mpStore *modelprofiles.Store,
	brwStore *brwstore.Store,
	notifStore *notificationsstore.SQLStore,
	tpStore *storetp.Store,
	stagedStore *modelselectfake.StagedPromptStore,
	cat *SeededAcmeCatalog,
) {
	t.Helper()
	acmeCtx := ports.WithAccount(ctx, AccountAcmeID)
	globexCtx := ports.WithAccount(ctx, AccountGlobexID)

	// 1. Accounts (Acme, Globex, Platform).
	for _, acct := range []corestore.Account{
		{ID: AccountAcmeID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: AccountGlobexID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
		{ID: AccountPlatformID, Name: "HuGo Platform", Slug: "platform", PlanID: "enterprise", CreatedAt: now},
	} {
		if err := cStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	// 2. Users + Memberships for all personas (Acme 5 roles + Globex owner & viewer + Platform operator).
	allPersonas := append([]persona{globexOwnerPersona, globexViewerPersona}, acmeRolePersonas...)
	for i, p := range allPersonas {
		dn := p.Name
		if err := cStore.Users().Put(ctx, corestore.User{
			ID:          p.UserID,
			Email:       p.Email,
			DisplayName: &dn,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", p.Email, err)
		}
		if err := cStore.Memberships().Put(ports.WithAccount(ctx, p.AccountID), corestore.Membership{
			ID:        fmt.Sprintf("01J0MEM00000000000000000%02d", i+1),
			AccountID: p.AccountID,
			UserID:    p.UserID,
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed membership %s: %v", p.Email, err)
		}
	}

	// 3. Load canonical config/casbin/policy.csv + persona grouping rows + Globex API key policy.
	if _, err := authzload.LoadDefaultGORM(ctx, cStore.DB()); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enfSeed, err := authzenforcer.New(authzenforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("authzenforcer.New (seed): %v", err)
	}
	for _, p := range allPersonas {
		if _, err := enfSeed.AddGroupingPolicy(ctx, "user:"+p.UserID, "role:"+p.Role, p.Domain); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", p.Name, err)
		}
	}
	// Seed a real Globex API key (hugo_sk_...) with bot:read in Globex domain so we
	// also verify apikeys.WireApp's composite API-key-first middleware enforces cross-tenant 404.
	globexKeyHash := sha256.Sum256([]byte(isolationGlobexAPIKey))
	const globexKeyID = "01J0SEED00000000000GKEY001"
	if err := cStore.APIKeys().Put(globexCtx, corestore.APIKey{
		ID:        globexKeyID,
		AccountID: AccountGlobexID,
		Name:      "globex-ci-key",
		KeyHash:   hex.EncodeToString(globexKeyHash[:]),
		Scopes:    corestore.StringSliceJSON{"bot:read"},
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex api_key: %v", err)
	}
	if _, err := enfSeed.AddPolicy(ctx, "key:"+globexKeyID, "acct:"+AccountGlobexID, "bot", "read", "allow"); err != nil {
		t.Fatalf("seed globex api_key casbin policy: %v", err)
	}
	_ = enfSeed.Close(ctx)

	// 4. Seed real Acme entities for EVERY implemented resource domain!
	acmeKeyHash := sha256.Sum256([]byte("hugo_sk_acme_secret_key_for_isolation_test"))
	if err := cStore.APIKeys().Put(acmeCtx, corestore.APIKey{
		ID:        cat.ParamIDs["keyId"],
		AccountID: AccountAcmeID,
		Name:      "acme-prod-key",
		KeyHash:   hex.EncodeToString(acmeKeyHash[:]),
		Scopes:    corestore.StringSliceJSON{"bot:read"},
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme api_key: %v", err)
	}

	if err := cStore.OIDCProviders().Put(acmeCtx, corestore.OIDCProvider{
		ID:           cat.ParamIDs["providerId"],
		AccountID:    AccountAcmeID,
		IDP:          "okta",
		Issuer:       "https://acme.okta.test",
		ClientID:     "acme-client-id",
		RedirectURIs: corestore.StringSliceJSON{"https://hugo.localtest.me/auth/callback"},
		Enabled:      true,
	}); err != nil {
		t.Fatalf("seed acme oidc_provider: %v", err)
	}

	if err := cStore.PushTokens().Put(acmeCtx, corestore.PushToken{
		ID:        cat.ParamIDs["tokenId"],
		AccountID: AccountAcmeID,
		UserID:    UserAcmeOwnerID,
		Platform:  "ios",
		Token:     "acme-apns-token-001",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme push_token: %v", err)
	}

	pubKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ver := "0.1.0.0.dev"
	if err := dStore.Devices.Put(acmeCtx, devicesstore.Device{
		ID:        cat.ParamIDs["deviceId"],
		AccountID: AccountAcmeID,
		Name:      "acme-host-01",
		Kind:      devicesstore.DeviceKindDesktop,
		PublicKey: pubKey,
		Version:   &ver,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme device: %v", err)
	}

	if err := bStore.Bots().Put(acmeCtx, botsstore.Bot{
		ID:           cat.ParamIDs["botId"],
		AccountID:    AccountAcmeID,
		Name:         "atlas",
		Instructions: "Acme Atlas confidential ops instructions.",
		Models:       botsstore.JSON(`{}`),
		Placement:    "local",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed acme bot: %v", err)
	}

	if err := dStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
		AccountID: AccountAcmeID,
		BotID:     cat.ParamIDs["botId"],
		DeviceID:  cat.ParamIDs["deviceId"],
		Fence:     1,
		ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed acme bot_lease: %v", err)
	}

	if err := bStore.Conversations().Put(acmeCtx, botsstore.Conversation{
		ID:        cat.ParamIDs["conversationId"],
		AccountID: AccountAcmeID,
		BotID:     strPtr(cat.ParamIDs["botId"]),
		Kind:      "direct",
		Title:     strPtr("Acme Confidential Roadmap"),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme conversation: %v", err)
	}

	if err := bStore.Runs().Put(acmeCtx, botsstore.Run{
		ID:             cat.ParamIDs["runId"],
		AccountID:      AccountAcmeID,
		ConversationID: cat.ParamIDs["conversationId"],
		BotID:          cat.ParamIDs["botId"],
		Origin:         "chat",
		Status:         "done",
		Fence:          1,
		StartedAt:      now,
	}); err != nil {
		t.Fatalf("seed acme run: %v", err)
	}

	if err := bStore.Channels().Put(acmeCtx, botsstore.Channel{
		ID:        cat.ParamIDs["channelId"],
		AccountID: AccountAcmeID,
		Name:      "acme-ops-channel",
		Routing:   "lead",
		Version:   1,
	}); err != nil {
		t.Fatalf("seed acme channel: %v", err)
	}

	if err := bStore.Assignments().Put(acmeCtx, botsstore.Assignment{
		ID:        cat.ParamIDs["id"],
		AccountID: AccountAcmeID,
		RootID:    cat.ParamIDs["id"],
		Depth:     0,
		Origin:    "person",
		Requester: botsstore.JSON(`{"kind":"user","id":"` + UserAcmeOwnerID + `"}`),
		Assignee:  botsstore.JSON(`{"kind":"bot","id":"` + cat.ParamIDs["botId"] + `"}`),
		Brief:     "Review Acme Q4 accounts",
		Mode:      "async",
		Status:    "open",
	}); err != nil {
		t.Fatalf("seed acme assignment: %v", err)
	}

	if err := appStore.Approvals().Put(acmeCtx, approvalsstore.Approval{
		ID:         cat.ParamIDs["approvalId"],
		AccountID:  AccountAcmeID,
		RunID:      cat.ParamIDs["runId"],
		ToolCallID: "01J0SEED000000000000TC0011",
		Kind:       "send",
		Summary:    "Send Acme Q1 Pipeline Update",
		Detail:     approvalsstore.JSONBytes(`{"tool":"send_email"}`),
		Status:     "open",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed acme approval: %v", err)
	}

	if err := rStore.Routines().Put(acmeCtx, routinesstore.Routine{
		ID:            cat.ParamIDs["routineId"],
		AccountID:     AccountAcmeID,
		BotID:         cat.ParamIDs["botId"],
		Name:          "Acme Morning Brief",
		Instruction:   "Compile Acme daily report",
		Model:         routinesstore.JSONB(`{}`),
		Enabled:       true,
		RememberItems: true,
		Retry:         "safe",
		Version:       1,
	}); err != nil {
		t.Fatalf("seed acme routine: %v", err)
	}
	if err := rStore.Runs().Put(acmeCtx, routinesstore.RoutineRun{
		FireID:      cat.ParamIDs["fireId"],
		AccountID:   AccountAcmeID,
		RoutineID:   cat.ParamIDs["routineId"],
		TriggerID:   "01J0SEED000000000000TRG001",
		ScheduledAt: now,
		Status:      "done",
		RunID:       strPtr(cat.ParamIDs["runId"]),
		DeviceID:    strPtr(cat.ParamIDs["deviceId"]),
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed acme routine_run: %v", err)
	}

	if err := mcpStore.Skills().Put(acmeCtx, mcpskills.Skill{
		ID:          cat.ParamIDs["skillId"],
		AccountID:   AccountAcmeID,
		BotID:       strPtr(cat.ParamIDs["botId"]),
		Name:        "acme-triage",
		Description: "Acme triage skill",
		Source:      "authored",
		Revision:    1,
		Digest:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ContentRef:  "inline:acme-triage",
		Enabled:     true,
	}); err != nil {
		t.Fatalf("seed acme skill: %v", err)
	}

	if err := mcpStore.MCPServers().Put(acmeCtx, mcpskills.MCPServer{
		ID:        cat.ParamIDs["serverId"],
		AccountID: AccountAcmeID,
		Name:      "acme-crm-mcp",
		Transport: "streamable_http",
		URL:       strPtr("https://mcp.acme.test"),
		RunsOn:    "cloud",
		Scope:     "account",
		Source:    "manual",
		Enabled:   true,
		Health:    strPtr("healthy"),
		Version:   1,
	}); err != nil {
		t.Fatalf("seed acme mcp_server: %v", err)
	}

	if err := mcpStore.PluginsInstalled().Put(acmeCtx, mcpskills.PluginInstalled{
		AccountID:   AccountAcmeID,
		Name:        cat.ParamIDs["name"],
		Version:     cat.ParamIDs["version"],
		Digest:      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Publisher:   strPtr("acme"),
		SignatureOK: true,
		Consent:     mcpskills.JSONRaw(`{}`),
		InstalledAt: now,
	}); err != nil {
		t.Fatalf("seed acme plugin: %v", err)
	}

	if err := mcpStore.TeachRecordings().Put(acmeCtx, mcpskills.TeachRecording{
		ID:        cat.ParamIDs["sessionId"],
		AccountID: AccountAcmeID,
		BotID:     cat.ParamIDs["botId"],
		Goal:      "Record Acme CRM triage workflow",
		Status:    "stopped",
		StartedAt: now,
		StoppedAt: &now,
	}); err != nil {
		t.Fatalf("seed acme teach_recording: %v", err)
	}

	// Knowledge entry seeded under canonical AccountAcmeID (note: seed/manifests/165-knowledge.yaml
	// carries a mismatched account_id; documented in docs/spec/GAP-REPORT.md).
	if err := capStore.Knowledge().Put(acmeCtx, ports.KnowledgeEntry{
		ID:        cat.ParamIDs["entryId"],
		AccountID: AccountAcmeID,
		Layer:     ports.KnowledgeLayerGlobal,
		ScopeID:   AccountAcmeID,
		Key:       "incident-playbook",
		Title:     "Acme Incident Playbook",
		Content:   "Confidential Acme runbook",
		Status:    ports.KnowledgeStatusActive,
		Rev:       1,
		UpdatedBy: UserAcmeOwnerID,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme knowledge_entry: %v", err)
	}

	if err := capStore.Credentials().Put(acmeCtx, capabilities.Credential{
		ID:           cat.ParamIDs["credentialId"],
		AccountID:    AccountAcmeID,
		Scope:        "account",
		Name:         "acme-crm-creds",
		Kind:         "login",
		SitePatterns: capabilities.JSONRaw(`["https://crm.acme.test"]`),
		Ciphertext:   []byte("encrypted-acme-secret"),
		DEKWrapped:   []byte("wrapped-dek"),
		KeyVersion:   "v1",
		AllowedTools: capabilities.JSONRaw(`["browser_fill"]`),
		CreatedBy:    UserAcmeOwnerID,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed acme credential: %v", err)
	}

	if err := mcpStore.Publishers().Put(acmeCtx, mcpskills.Publisher{
		ID:             cat.ParamIDs["publisherId"],
		AccountID:      AccountAcmeID,
		Namespace:      "acme",
		VerifiedDomain: strPtr("acme.test"),
		CreatedAt:      now,
	}); err != nil {
		t.Fatalf("seed acme publisher: %v", err)
	}
	if err := mcpStore.RegistryPlugins().Put(acmeCtx, mcpskills.RegistryPlugin{
		Name:        "acme/" + cat.ParamIDs["name"],
		PublisherID: cat.ParamIDs["publisherId"],
		Description: strPtr("Acme Private CRM Plugin"),
		Keywords:    mcpskills.NullableJSONRaw(`["crm"]`),
		Listing:     "private",
	}); err != nil {
		t.Fatalf("seed acme private registry_plugin: %v", err)
	}
	if err := mcpStore.RegistryVersions().Put(acmeCtx, mcpskills.RegistryVersion{
		Name:        "acme/" + cat.ParamIDs["name"],
		Version:     cat.ParamIDs["version"],
		Digest:      "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Signature:   []byte("acme-test-sig"),
		BlobSHA:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Permissions: mcpskills.JSONRaw(`[]`),
		PriceMicros: 0,
		PublishedAt: now,
	}); err != nil {
		t.Fatalf("seed acme registry_version: %v", err)
	}

	if err := compStore.Computers().Put(acmeCtx, computersstore.Computer{
		ID:        cat.ParamIDs["computerId"],
		AccountID: AccountAcmeID,
		Name:      "Atlas box",
		Provider:  "fake",
		Size:      "small",
		Region:    strPtr("us-east-1"),
		State:     "running",
		Role:      "bot",
		AlwaysOn:  true,
		DeviceID:  strPtr(cat.ParamIDs["deviceId"]),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme computer: %v", err)
	}

	if err := compStore.SignInRequests().Put(acmeCtx, computersstore.SignInRequest{
		ID:         cat.ParamIDs["requestId"],
		AccountID:  AccountAcmeID,
		ComputerID: cat.ParamIDs["computerId"],
		BotID:      cat.ParamIDs["botId"],
		Site:       "https://crm.acme.test/login",
		Status:     "open",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed acme sign_in_request: %v", err)
	}

	if err := bStore.MemoryFiles().Put(acmeCtx, botsstore.MemoryFile{
		AccountID: AccountAcmeID,
		BotID:     cat.ParamIDs["botId"],
		Path:      "MEMORY.md",
		Content:   "# Acme Secret Memory\n",
		Rev:       1,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme memory_file: %v", err)
	}

	// Seed a discovered integration row so decideDiscoveredIntegration hits a real Acme row.
	if err := pStore.DiscoveredIntegrations().Put(acmeCtx, prodcapstore.DiscoveredIntegration{
		ID:             cat.ParamIDs["id"],
		AccountID:      AccountAcmeID,
		Domain:         "crm.acme.test",
		EndpointURL:    "https://crm.acme.test/mcp",
		Protocol:       "well_known_mcp",
		OriginVerified: true,
		TrustTier:      "verified",
		Status:         "discovered",
		Metadata:       prodcapstore.JSONText(`{}`),
		DiscoveredAt:   now,
		ExpiresAt:      now.Add(24 * time.Hour),
	}); err != nil {
		t.Fatalf("seed acme discovered_integration: %v", err)
	}

	// Seed real Acme CR-010 model profile, account model policy override, and staged prompt.
	if err := mpStore.Profiles().Put(acmeCtx, modelselect.ModelProfile{
		ID:                     cat.ParamIDs["profileId"],
		AccountID:              AccountAcmeID,
		Scope:                  modelselect.ProfileScopeAccount,
		OwnerUserID:            UserAcmeOwnerID,
		Name:                   "Acme Adaptive NEON",
		Slug:                   "acme-adaptive-neon",
		Description:            "Seeded Acme isolation model profile",
		Instructions:           "use NEON model adjusting thinking based on complexity",
		FallbackModelRef:       "cloud:google/gemini-4-neon",
		DefaultReasoningEffort: modelselect.ReasoningEffortAuto,
		IsDefault:              true,
		Version:                1,
		CreatedAt:              now,
		UpdatedAt:              now,
	}); err != nil {
		t.Fatalf("seed acme model_profile: %v", err)
	}
	if err := mpStore.Policies().Put(acmeCtx, modelselect.AccountModelPolicy{
		ID:                     cat.ParamIDs["overrideId"],
		AccountID:              AccountAcmeID,
		RoleName:               "member",
		LockMode:               modelselect.LockModeCurated,
		DefaultCloudModel:      "cloud:google/gemini-4-neon",
		AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile},
		AllowCustomProfileText: true,
		AllowLocalBYOK:         true,
		MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
		MaxCostTier:            modelselect.CostTierFlagship,
		Version:                1,
		UpdatedBy:              UserAcmeOwnerID,
		UpdatedAt:              now,
	}); err != nil {
		t.Fatalf("seed acme account_model_policy override: %v", err)
	}
	if _, err := stagedStore.Put(acmeCtx, modelselect.StagedPrompt{
		SelectionID:     cat.ParamIDs["selectionId"],
		AccountID:       AccountAcmeID,
		BotID:           cat.ParamIDs["botId"],
		ConversationID:  cat.ParamIDs["conversationId"],
		ActorUserID:     UserAcmeOwnerID,
		ModeRequested:   modelselect.SelectionModeCloud,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortAuto,
		PromptPayload:   []byte(`{"text":"acme confidential staged prompt"}`),
		ContentType:     "application/json",
		CreatedAt:       now,
		ExpiresAt:       now.Add(15 * time.Minute),
	}, 15*time.Minute); err != nil {
		t.Fatalf("seed acme staged_prompt: %v", err)
	}
	if err := mpStore.Receipts().Put(acmeCtx, modelselect.SelectionReceipt{
		SelectionID:     cat.ParamIDs["selectionId"],
		AccountID:       AccountAcmeID,
		BotID:           cat.ParamIDs["botId"],
		ConversationID:  cat.ParamIDs["conversationId"],
		ActorUserID:     UserAcmeOwnerID,
		ModeRequested:   modelselect.SelectionModeCloud,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ProviderScope:   modelselect.ProviderScopeCloud,
		ReasoningEffort: modelselect.ReasoningEffortAuto,
		Complexity:      modelselect.ComplexityMedium,
		DecisionSource:  modelselect.DecisionSourceDirect,
		RationaleShort:  "seeded acme isolation selection receipt",
		RouterLatencyMS: 1,
		CreatedAt:       now,
	}); err != nil {
		t.Fatalf("seed acme selection_receipt: %v", err)
	}

	// Seed real pending Acme headless reauth_request so approveReauthRequest
	// exercises storetp.ErrCrossTenant rather than gorm.ErrRecordNotFound.
	if _, err := tpStore.Reauth.Create(acmeCtx, storetp.ReauthRequest{
		ID:            cat.ParamIDs["requestId"],
		AccountID:     AccountAcmeID,
		UserID:        UserAcmeOwnerID,
		TokenClass:    storetp.ClassCompanionDaemon,
		DeviceID:      strPtr(cat.ParamIDs["deviceId"]),
		ChallengeHash: storetp.HashSecret("acme-isolation-reauth-poll-secret"),
		Reason:        "seeded acme isolation reauth request",
		Status:        storetp.ReauthStatusPending,
		ExpiresAt:     now.Add(15 * time.Minute),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("seed acme reauth_request: %v", err)
	}

	// Seed real Acme CR-007 browser backend.
	if err := brwStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
		ID:               cat.ParamIDs["backendId"],
		AccountID:        AccountAcmeID,
		Name:             "acme-browserbase",
		Kind:             ports.BrowserBackendBrowserbaseMCP,
		RunsOn:           ports.BrowserRunsOnGateway,
		Enabled:          true,
		EndpointURL:      "https://hugo.localtest.me/fake/browser-mcp/browserbase",
		CredentialSource: ports.BrowserCredentialNone,
		Health:           ports.BrowserHealthHealthy,
		Version:          1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("seed acme browser_backend: %v", err)
	}

	// Seed real Acme CR-017 universal notification.
	if _, _, err := notifStore.CreateNotificationWithDeliveries(acmeCtx, notificationsstore.Notification{
		ID:          cat.ParamIDs["notificationId"],
		AccountID:   AccountAcmeID,
		Scope:       "account",
		SenderActor: "seed",
		Title:       "Acme Isolation Notification",
		Body:        "Confidential Acme notification body",
		Metadata:    notificationsstore.JSONMap{},
		Priority:    "normal",
		CreatedAt:   now,
	}, nil); err != nil {
		t.Fatalf("seed acme notification: %v", err)
	}
}
