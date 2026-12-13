// Deliverable 4 for Ticket: VER-E2E-CORE.
// E2E-04 Plugins: pack examples/plugins/acme-crm, sign with Ed25519 (plus Q8
// bad-signature refusal writing nothing), publish to the real cloud registry as
// acme, discover and install on globex with consent, publish v1.5.0 with a new
// permission and confirm update asks again until re-consented, then revoke.
package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	mcpregistry "github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

const pluginsSQLiteRegistryDDL = `
CREATE TABLE IF NOT EXISTS publishers (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL REFERENCES accounts(id),
  namespace TEXT NOT NULL UNIQUE,
  verified_domain TEXT,
  created_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS publisher_keys (
  id TEXT PRIMARY KEY,
  publisher_id TEXT NOT NULL REFERENCES publishers(id),
  public_key BLOB NOT NULL,
  revoked_at DATETIME
);
CREATE TABLE IF NOT EXISTS registry_plugins (
  name TEXT PRIMARY KEY,
  publisher_id TEXT NOT NULL REFERENCES publishers(id),
  description TEXT,
  keywords TEXT,
  listing TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS registry_versions (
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
);
`

func cloneBundleFiles(b *bundle.Bundle) []bundle.InputFile {
	paths := make([]string, 0, len(b.Files))
	for p := range b.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]bundle.InputFile, 0, len(paths))
	for _, p := range paths {
		out = append(out, bundle.InputFile{Path: p, Content: append([]byte(nil), b.Files[p]...)})
	}
	return out
}

func replaceBundleFile(files []bundle.InputFile, relPath, content string) []bundle.InputFile {
	out := make([]bundle.InputFile, len(files))
	copy(out, files)
	for i := range out {
		if out[i].Path == relPath {
			out[i].Content = []byte(content)
			return out
		}
	}
	return append(out, bundle.InputFile{Path: relPath, Content: []byte(content)})
}

func runPluginsScenario(t *testing.T) ScenarioEvidence {
	t.Helper()
	ctx := context.Background()
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	now := time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	logger := newE2ELogger(io.Discard)

	// Boot real SQLite cloud registry + Casbin authz + JWT authenticator.
	dbPath := filepath.Join(t.TempDir(), "plugins-registry.sqlite")
	mig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := mig.Up(ctx); err != nil {
		_ = mig.Close()
		t.Fatalf("mig.Up: %v", err)
	}
	_ = mig.Close()

	core, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	if err := core.DB().Exec(pluginsSQLiteRegistryDDL).Error; err != nil {
		t.Fatalf("apply registry DDL: %v", err)
	}

	mcpStore, err := mcpskills.NewFromGORM(mcpskills.DialectSQLite, core.DB(), mcpskills.WithClock(clk), mcpskills.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskills.NewFromGORM: %v", err)
	}
	appStore, err := approvals.OpenGORM(core.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	_ = core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Slug: "acme", Name: "Acme Robotics", PlanID: "pro", CreatedAt: now})
	_ = core.Accounts().Put(ctx, corestore.Account{ID: globexAccountID, Slug: "globex", Name: "Globex", PlanID: "free", CreatedAt: now})
	_ = core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: acmeOwnerEmail, AuthType: "sso", Status: "active", CreatedAt: now})
	_ = core.Users().Put(ctx, corestore.User{ID: globexOwnerID, Email: globexEmail, AuthType: "sso", Status: "active", CreatedAt: now})
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault casbin: %v", err)
	}
	enf, err := enforcer.New(enforcer.Config{DB: core.DB(), Logger: logger})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	_, _ = enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID))
	_, _ = enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID))

	auditor := enforcer.NewMemoryAuditRecorder()
	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: e2eSigningKey,
		Env:        "local",
		Store:      core,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}
	authMW, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		AccountLookup: enforcer.NewCoreAccountLookup(core.Accounts()),
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	memBlobs := corefakes.NewMemoryBlobs(clk)
	memBus := corefakes.NewMemoryBus(clk)
	memDNS := prodcapfake.NewDNSResolver()

	publicResolver := bundle.ResolverFunc(func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})
	validateOpts := []bundle.ValidateOption{
		bundle.WithResolver(publicResolver),
		bundle.WithAllowedHosts("hugo.localtest.me"),
	}

	regHandler, err := registry.NewHandler(registry.Config{
		Publishers:    mcpStore.Publishers(),
		PublisherKeys: mcpStore.PublisherKeys(),
		Plugins:       mcpStore.RegistryPlugins(),
		Versions:      mcpStore.RegistryVersions(),
		Blobs:         memBlobs,
		Tx:            mcpStore,
		Bus:           memBus,
		DNS:           memDNS,
		Enforcer:      enf,
		Auditor:       auditor,
		ValidateOpts:  validateOpts,
		DownloadSigner: func(_ context.Context, accountID, sha string, ttl time.Duration) (ports.SignedURL, error) {
			return ports.SignedURL{
				URL:       fmt.Sprintf("https://hugo.localtest.me/blobs/accounts/%s/%s", accountID, sha),
				Method:    http.MethodGet,
				ExpiresAt: clk.Now().UTC().Add(ttl),
			}, nil
		},
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("registry.NewHandler: %v", err)
	}

	telProviders, err := telemetry.Setup(ctx, "hugo-e2e-plugins",
		telemetry.WithLogWriter(io.Discard),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithWarningWriter(io.Discard),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() { _ = telProviders.Shutdown(context.Background()) })

	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
	}, app.WithTelemetry(telProviders), app.WithClock(clk), app.WithRegistrations(func(a *app.App) {
		a.APIMiddlewares = append(a.APIMiddlewares, authMW.Handler)
		a.Server = registry.WrapServer(a.Server, regHandler)
	}))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	mintTok := func(email, slug string) string {
		tok, mErr := dev.MintToken(dev.MintOptions{
			User:       email,
			Account:    slug,
			Env:        "local",
			SigningKey: e2eSigningKey,
			Now:        clk.Now,
			TTL:        time.Hour,
		})
		if mErr != nil {
			t.Fatalf("MintToken(%s): %v", email, mErr)
		}
		return tok
	}
	acmeTok := mintTok(acmeOwnerEmail, "acme")
	globexTok := mintTok(globexEmail, "globex")

	doJSON := func(method, path, token string, body any, headers map[string]string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode %s %s: %v", method, path, err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, req)
		return rec
	}

	steps := make([]ScenarioStep, 0, 5)

	// --- Step 1 & 2: Pack examples/plugins/acme-crm & sign with Ed25519 ---
	exampleDir := filepath.Join(repoRootDir(t), "examples", "plugins", "acme-crm")
	bV1, err := bundle.ReadDir(exampleDir)
	if err != nil {
		t.Fatalf("bundle.ReadDir(acme-crm): %v", err)
	}
	if _, err := bundle.Validate(ctx, bV1, validateOpts...); err != nil {
		t.Fatalf("bundle.Validate(v1): %v", err)
	}
	var archV1Buf bytes.Buffer
	if err := bundle.Pack(bV1, &archV1Buf); err != nil {
		t.Fatalf("bundle.Pack(v1): %v", err)
	}
	archV1 := archV1Buf.Bytes()

	// Claim & DNS-verify publisher `acme`, register Ed25519 key, sign v1.4.0.
	claimRec := doJSON(http.MethodPost, "/api/v1/registry/publishers", acmeTok, gen.ClaimPublisherJSONRequestBody{
		"namespace": "acme",
		"domain":    "acme.test",
	}, nil)
	if claimRec.Code != http.StatusOK {
		t.Fatalf("claimPublisher status=%d body=%s", claimRec.Code, claimRec.Body.String())
	}
	var claimed gen.RegistryPlugin
	_ = json.Unmarshal(claimRec.Body.Bytes(), &claimed)
	memDNS.SetTXT(*claimed.VerificationTxtHost, *claimed.VerificationTxtValue)
	verRec := doJSON(http.MethodPost, "/api/v1/registry/publishers", acmeTok, gen.ClaimPublisherJSONRequestBody{
		"namespace":     "acme",
		"domain":        "acme.test",
		"verify_domain": true,
	}, nil)
	if verRec.Code != http.StatusOK {
		t.Fatalf("verify publisher domain status=%d body=%s", verRec.Code, verRec.Body.String())
	}

	pubKey, privKey, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	pemPub, err := install.EncodePublicKeyPEM(pubKey)
	if err != nil {
		t.Fatalf("EncodePublicKeyPEM: %v", err)
	}
	keyRec := doJSON(http.MethodPost, "/api/v1/registry/publishers/"+*claimed.PublisherId+"/keys", acmeTok, gen.AddPublisherKeyJSONRequestBody{
		"public_key": string(pemPub),
	}, nil)
	if keyRec.Code != http.StatusOK {
		t.Fatalf("addPublisherKey status=%d body=%s", keyRec.Code, keyRec.Body.String())
	}

	sigV1, err := install.Sign(bV1, privKey)
	if err != nil {
		t.Fatalf("install.Sign(v1): %v", err)
	}
	steps = append(steps, ScenarioStep{
		Name:   "pack_and_sign_bundle",
		Passed: true,
		Detail: map[string]any{"name": bV1.Manifest.Name, "version": bV1.Manifest.Version, "digest": bV1.CanonicalDigest(), "archive_bytes": len(archV1)},
	})

	// --- Step 3: Publish v1.4.0 to cloud registry as acme ---
	pubRec1 := doJSON(http.MethodPost, "/api/v1/registry/publish", acmeTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archV1),
		"signature": base64.StdEncoding.EncodeToString(sigV1),
		"listing":   "community",
	}, map[string]string{httpx.HeaderIdempotencyKey: "e2e-pub-acme-crm-1.4.0"})
	if pubRec1.Code != http.StatusOK {
		t.Fatalf("publish v1.4.0 status=%d body=%s", pubRec1.Code, pubRec1.Body.String())
	}
	steps = append(steps, ScenarioStep{
		Name:   "publish_to_registry",
		Passed: true,
		Detail: map[string]any{"plugin": "acme/acme-crm", "version": bV1.Manifest.Version},
	})

	// --- Step 4: Discover & install on globex (+ Q8 bad signature refusal) ---
	searchRec := doJSON(http.MethodGet, "/api/v1/registry/plugins?q=acme-crm&publisher=acme", globexTok, nil, nil)
	if searchRec.Code != http.StatusOK || !strings.Contains(searchRec.Body.String(), "acme/acme-crm") {
		t.Fatalf("globex searchRegistry status=%d body=%s", searchRec.Code, searchRec.Body.String())
	}

	rcV1, rvV1, pubRow, err := regHandler.OpenVersionBundle(globexCtx, "acme/acme-crm", bV1.Manifest.Version)
	if err != nil {
		t.Fatalf("OpenVersionBundle(globex, v1): %v", err)
	}
	dlV1, err := bundle.ReadTarZst(rcV1)
	_ = rcV1.Close()
	if err != nil {
		t.Fatalf("ReadTarZst(v1): %v", err)
	}

	// Build full globex local installer (MCP servers, skills, routines, audit, revocations).
	globexTx := corefakes.NewMemoryTx()
	globexPluginsRepo := corefakes.NewMemoryRepo[mcpskills.PluginInstalled](func(p mcpskills.PluginInstalled) string { return p.Name }, corefakes.WithTx[mcpskills.PluginInstalled](globexTx))
	globexMCPRepo := corefakes.NewMemoryRepo[mcpskills.MCPServer](
		func(s mcpskills.MCPServer) string { return s.ID },
		corefakes.WithTx[mcpskills.MCPServer](globexTx),
		corefakes.WithVersionCheck[mcpskills.MCPServer](func(s mcpskills.MCPServer) int64 { return s.Version }),
	)
	globexMCPMgr := mcpregistry.NewManager(mcpregistry.WithRepo(globexMCPRepo), mcpregistry.WithClock(clk))
	globexSkillsRepo := corefakes.NewMemoryRepo[mcpskills.Skill](
		func(s mcpskills.Skill) string { return s.ID },
		corefakes.WithTx[mcpskills.Skill](globexTx),
		corefakes.WithVersionCheck[mcpskills.Skill](func(s mcpskills.Skill) int64 { return int64(s.Revision) }),
	)
	globexRevsRepo := corefakes.NewMemoryRepo[mcpskills.SkillRevision](func(r mcpskills.SkillRevision) string { return mcpskills.EncodeSkillRevisionID(r.SkillID, r.Revision) }, corefakes.WithTx[mcpskills.SkillRevision](globexTx))
	globexSkillFiles := corefakes.NewMemorySkillFileRepo(clk, memBlobs)
	globexScriptAppr := corefakes.NewMemorySkillScriptApprovalRepo(clk)
	globexSkillStore, err := skillstore.New(skillstore.Config{
		Skills: globexSkillsRepo, Revisions: globexRevsRepo, Blobs: memBlobs,
		SkillFiles: globexSkillFiles, ScriptApprovals: globexScriptAppr,
		Tx: globexTx, Index: loader.NewIndex(), Clock: clk, Logger: logger,
	})
	if err != nil {
		t.Fatalf("skillstore.New(globex): %v", err)
	}
	globexRoutinesRepo := corefakes.NewMemoryRepo[routines.Routine](func(r routines.Routine) string { return r.ID }, corefakes.WithTx[routines.Routine](globexTx))
	globexTriggersRepo := corefakes.NewMemoryRepo[routines.RoutineTrigger](func(tr routines.RoutineTrigger) string { return tr.ID }, corefakes.WithTx[routines.RoutineTrigger](globexTx))
	globexAudit := audit.New(appStore.AuditChain(), audit.WithClock(clk), audit.WithLogger(logger))
	revChecker := &install.RegistryRevocationChecker{Versions: mcpStore.RegistryVersions()}

	globexInstaller, err := install.New(install.Config{
		Plugins:         globexPluginsRepo,
		MCPServers:      globexMCPMgr,
		Skills:          globexSkillStore,
		ScriptApprovals: globexScriptAppr,
		Routines:        globexRoutinesRepo,
		RoutineTriggers: globexTriggersRepo,
		Revocations:     revChecker,
		PluginDir:       t.TempDir(),
		DefaultBotID:    globexNovaBotID,
		ValidateOpts:    validateOpts,
		Tx:              globexTx,
		Bus:             memBus,
		Audit:           globexAudit,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("install.New(globex): %v", err)
	}

	// Q8 negative check: corrupted signature refused with ErrBadSignature writing nothing.
	badSig := append([]byte(nil), rvV1.Signature...)
	badSig[0] ^= 0xFF
	if _, err := globexInstaller.Install(globexCtx, install.InstallRequest{
		Bundle: dlV1, Signature: badSig, PublicKey: pubKey, Publisher: pubRow.Namespace, BotID: globexNovaBotID,
	}); !errors.Is(err, install.ErrBadSignature) {
		t.Fatalf("Q8 bad signature err = %v, want ErrBadSignature", err)
	}
	if list, _ := globexPluginsRepo.List(globexCtx, ports.ListOpts{}); len(list.Items) != 0 {
		t.Fatalf("Q8 bad signature must write nothing, got %d installed plugins", len(list.Items))
	}

	// Install v1.4.0 on globex with explicit consent.
	cardV1, err := globexInstaller.PreviewInstall(globexCtx, install.InstallRequest{
		Bundle: dlV1, Signature: rvV1.Signature, PublicKey: pubKey, Publisher: pubRow.Namespace, Verified: true,
	})
	if err != nil {
		t.Fatalf("PreviewInstall(globex, v1): %v", err)
	}
	resV1, err := globexInstaller.Install(globexCtx, install.InstallRequest{
		Bundle:    dlV1,
		Signature: rvV1.Signature,
		PublicKey: pubKey,
		Publisher: pubRow.Namespace,
		Verified:  true,
		BotID:     globexNovaBotID,
		Consent:   install.ConsentFromCard(cardV1, globexEmail, false),
	})
	if err != nil {
		t.Fatalf("Install(globex, v1): %v", err)
	}
	if resV1.Plugin.Version != bV1.Manifest.Version || len(resV1.Skills) == 0 || len(resV1.MCPServers) == 0 {
		t.Fatalf("unexpected v1 install result: ver=%s skills=%d mcp=%d", resV1.Plugin.Version, len(resV1.Skills), len(resV1.MCPServers))
	}
	steps = append(steps, ScenarioStep{
		Name:   "install_on_globex_and_q8_bad_sig_refused",
		Passed: true,
		Detail: map[string]any{"account_id": globexAccountID, "version": resV1.Plugin.Version, "skills": len(resV1.Skills), "mcp_servers": len(resV1.MCPServers)},
	})

	// --- Step 5: Publish v1.5.0 with expanded permissions -> update asks again -> re-consent succeeds -> revoke ---
	v2Files := cloneBundleFiles(bV1)
	v2Files = replaceBundleFile(v2Files, "plugin.json", strings.ReplaceAll(string(bV1.Files["plugin.json"]), `"1.4.0"`, `"1.5.0"`))
	v2Hugo, _ := json.Marshal(map[string]any{
		"hugo":           "1",
		"minHugoVersion": "0.1.0",
		"permissions": map[string]any{
			"sites":       []string{"hugo.localtest.me", "crm-api.example.com"},
			"actionKinds": []string{"read", "change", "send", "delete"},
			"secrets":     []map[string]string{{"name": "ACME_API_KEY", "label": "Acme API key"}},
		},
		"routines": []string{"routines/weekly-pipeline.yaml"},
	})
	v2Files = replaceBundleFile(v2Files, "hugo.json", string(v2Hugo))
	bV2, err := bundle.ReadFiles("acme-crm-1.5.0", v2Files)
	if err != nil {
		t.Fatalf("ReadFiles(v1.5.0): %v", err)
	}
	var archV2Buf bytes.Buffer
	if err := bundle.Pack(bV2, &archV2Buf); err != nil {
		t.Fatalf("bundle.Pack(v1.5.0): %v", err)
	}
	sigV2, err := install.Sign(bV2, privKey)
	if err != nil {
		t.Fatalf("install.Sign(v1.5.0): %v", err)
	}
	pubRec2 := doJSON(http.MethodPost, "/api/v1/registry/publish", acmeTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archV2Buf.Bytes()),
		"signature": base64.StdEncoding.EncodeToString(sigV2),
		"listing":   "community",
	}, map[string]string{httpx.HeaderIdempotencyKey: "e2e-pub-acme-crm-1.5.0"})
	if pubRec2.Code != http.StatusOK {
		t.Fatalf("publish v1.5.0 status=%d body=%s", pubRec2.Code, pubRec2.Body.String())
	}

	rcV2, rvV2, _, err := regHandler.OpenVersionBundle(globexCtx, "acme/acme-crm", "1.5.0")
	if err != nil {
		t.Fatalf("OpenVersionBundle(globex, 1.5.0): %v", err)
	}
	dlV2, err := bundle.ReadTarZst(rcV2)
	_ = rcV2.Close()
	if err != nil {
		t.Fatalf("ReadTarZst(1.5.0): %v", err)
	}

	updCard, err := globexInstaller.PreviewUpdate(globexCtx, install.UpdateRequest{
		Bundle: dlV2, Signature: rvV2.Signature, PublicKey: pubKey,
	})
	if err != nil {
		t.Fatalf("PreviewUpdate(1.5.0): %v", err)
	}
	if !updCard.RequiresConsent || len(updCard.Diff.AddedSites) != 1 || len(updCard.Diff.AddedActionKinds) != 1 {
		t.Fatalf("expected permission escalation diff requiring consent, got requires=%v diff=%+v", updCard.RequiresConsent, updCard.Diff)
	}

	// Update WITHOUT new consent MUST refuse with ErrPermissionEscalation / ErrConsentRequired.
	if _, err := globexInstaller.Update(globexCtx, install.UpdateRequest{
		Bundle: dlV2, Signature: rvV2.Signature, PublicKey: pubKey,
	}); !errors.Is(err, install.ErrPermissionEscalation) || !errors.Is(err, install.ErrConsentRequired) {
		t.Fatalf("expected ErrPermissionEscalation wrapping ErrConsentRequired, got %v", err)
	}

	// Supply fresh consent over expanded permissions -> update succeeds.
	resV2, err := globexInstaller.Update(globexCtx, install.UpdateRequest{
		Bundle:    dlV2,
		Signature: rvV2.Signature,
		PublicKey: pubKey,
		Consent:   install.ConsentFromCard(updCard.InstallCard, globexEmail, false),
	})
	if err != nil || resV2.Plugin.Version != "1.5.0" {
		t.Fatalf("Update(1.5.0) with fresh consent failed: err=%v res=%+v", err, resV2)
	}

	// Revoke v1.5.0 in registry and confirm OpenVersionBundle blocks revoked download.
	encPlugin := url.PathEscape("acme/acme-crm")
	revRec := doJSON(http.MethodPost, "/api/v1/registry/plugins/"+encPlugin+"/versions/1.5.0/revoke", acmeTok, gen.RevokeRegistryVersionJSONRequestBody{
		"reason": "e2e-revocation-check",
	}, nil)
	if revRec.Code != http.StatusOK {
		t.Fatalf("revoke v1.5.0 status=%d body=%s", revRec.Code, revRec.Body.String())
	}
	if _, _, _, err := regHandler.OpenVersionBundle(globexCtx, "acme/acme-crm", "1.5.0"); !errors.Is(err, install.ErrRevokedDigest) {
		t.Fatalf("OpenVersionBundle(revoked 1.5.0) err=%v, want ErrRevokedDigest", err)
	}

	steps = append(steps, ScenarioStep{
		Name:   "update_new_permission_asks_again_and_revoke",
		Passed: true,
		Detail: map[string]any{
			"added_sites":        updCard.Diff.AddedSites,
			"added_action_kinds": updCard.Diff.AddedActionKinds,
			"updated_version":    resV2.Plugin.Version,
			"revoked_verified":   true,
		},
	})

	return ScenarioEvidence{
		AccountID: globexAccountID,
		Persona:   globexEmail,
		Passed:    true,
		Steps:     steps,
	}
}
