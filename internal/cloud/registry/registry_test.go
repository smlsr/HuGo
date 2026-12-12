// Acceptance tests for PLG-REGISTRY-API.
package registry_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeMemberID   = "01J00000000000000000000002"
	acmeApproverID = "01J00000000000000000000003"
	globexOwnerID  = "01J00000000000000000000009"
	platformOpID   = "01J00000000000000000000099"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	// sqliteRegistryTablesDDL mirrors the 4 cloud-only registry tables in
	// db/migrations/0006_mcp_skills_plugins.sql for SQLite integration tests.
	sqliteRegistryTablesDDL = `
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
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type registryFixture struct {
	app      *app.App
	router   http.Handler
	handler  *registry.Handler
	core     *corestore.Store
	mcpStore *mcpskills.Store
	appStore *approvals.Store
	blobs    *fakes.MemoryBlobs
	bus      *fakes.MemoryBus
	dns      *prodcapfake.MemoryDNSResolver
	auditor  *enforcer.MemoryAuditRecorder
	enforcer *enforcer.Enforcer
	clock    *fakes.FakeClock
	logs     *syncBuffer
}

func setupRegistryFixture(t *testing.T) *registryFixture {
	t.Helper()
	ctx := context.Background()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dbPath := filepath.Join(t.TempDir(), "registry.sqlite")
	migrator, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		_ = migrator.Close()
		t.Fatalf("migrator.Up: %v", err)
	}
	_ = migrator.Close()

	core, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	if err := core.DB().Exec(sqliteRegistryTablesDDL).Error; err != nil {
		t.Fatalf("create sqlite registry tables: %v", err)
	}

	mcpStore, err := mcpskills.NewFromGORM(mcpskills.DialectSQLite, core.DB(), mcpskills.WithClock(clk), mcpskills.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskills.NewFromGORM: %v", err)
	}

	appStore, err := approvals.OpenGORM(core.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	seedAccountsUsersAndRoles(t, ctx, core, clk)

	enf, err := enforcer.New(enforcer.Config{
		DB:     core.DB(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	auditor := enforcer.NewMemoryAuditRecorder()
	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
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

	memBlobs := fakes.NewMemoryBlobs(clk)
	memBus := fakes.NewMemoryBus(clk)
	memDNS := prodcapfake.NewDNSResolver()

	h, err := registry.NewHandler(registry.Config{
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
		DownloadSigner: func(_ context.Context, accountID, sha string, ttl time.Duration) (ports.SignedURL, error) {
			return ports.SignedURL{
				URL:       fmt.Sprintf("https://storage.localtest.me/blobs/accounts/%s/blobs/%s", accountID, sha),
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

	providers, err := telemetry.Setup(ctx, "hugo-cloud-test",
		telemetry.WithLogWriter(logBuf),
		telemetry.WithLogLevel(slog.LevelDebug),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithWarningWriter(io.Discard),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() { _ = providers.Shutdown(context.Background()) })

	a, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
	}, app.WithTelemetry(providers), app.WithClock(clk), app.WithRegistrations(func(a *app.App) {
		a.APIMiddlewares = append(a.APIMiddlewares, authMW.Handler)
		a.Server = registry.WrapServer(a.Server, h)
	}))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	return &registryFixture{
		app:      a,
		router:   a.Router,
		handler:  h,
		core:     core,
		mcpStore: mcpStore,
		appStore: appStore,
		blobs:    memBlobs,
		bus:      memBus,
		dns:      memDNS,
		auditor:  auditor,
		enforcer: enf,
		clock:    clk,
		logs:     logBuf,
	}
}

func seedAccountsUsersAndRoles(t *testing.T, ctx context.Context, core *corestore.Store, clk ports.Clock) {
	t.Helper()
	now := clk.Now().UTC()

	accts := []corestore.Account{
		{ID: acmeAccountID, Slug: "acme", Name: "Acme Corp", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Slug: "globex", Name: "Globex Corp", PlanID: "pro", CreatedAt: now},
	}
	for _, a := range accts {
		if err := core.Accounts().Put(ctx, a); err != nil {
			t.Fatalf("put account %s: %v", a.Slug, err)
		}
	}

	users := []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeMemberID, Email: "member@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeApproverID, Email: "approver@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: platformOpID, Email: "operator@hugo.test", AuthType: "sso", Status: "active", CreatedAt: now},
	}
	for _, u := range users {
		if err := core.Users().Put(ctx, u); err != nil {
			t.Fatalf("put user %s: %v", u.Email, err)
		}
	}

	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}

	roles := []struct {
		userID string
		role   string
		domain string
	}{
		{acmeOwnerID, "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{acmeMemberID, "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{acmeApproverID, "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{globexOwnerID, "role:owner", enforcer.DomainForAccount(globexAccountID)},
		{platformOpID, "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{platformOpID, "role:operator", enforcer.PlatformDomain},
	}
	for _, r := range roles {
		if err := core.DB().Exec(
			`INSERT INTO casbin_rule (ptype, v0, v1, v2, v3, v4, v5) VALUES ('g', ?, ?, ?, '', '', '')`,
			enforcer.SubjectForUser(r.userID), r.role, r.domain,
		).Error; err != nil {
			t.Fatalf("insert casbin role (%s, %s, %s): %v", r.userID, r.role, r.domain, err)
		}
	}
}

func mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	fixedNow := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Now:        func() time.Time { return fixedNow },
		TTL:        time.Hour,
	})
	if err != nil {
		t.Fatalf("dev.MintToken(%s, %s): %v", email, accountSlug, err)
	}
	return tok
}

func buildSignedPluginArchive(
	t *testing.T,
	pluginSlug, version, description string,
	keywords []string,
	priv ed25519.PrivateKey,
) (*bundle.Bundle, []byte, []byte) {
	t.Helper()
	manifest := map[string]any{
		"name":        pluginSlug,
		"version":     version,
		"description": description,
		"author":      "Acme Engineering",
		"license":     "MIT",
		"keywords":    keywords,
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal plugin.json: %v", err)
	}
	hugoBytes := []byte(`{"hugo":"1","permissions":{"sites":["https://api.acme.example"],"actionKinds":["read"]}}`)

	b, err := bundle.ReadFiles(pluginSlug+"@"+version, []bundle.InputFile{
		{Path: "plugin.json", Content: manifestBytes, Mode: 0o644},
		{Path: "hugo.json", Content: hugoBytes, Mode: 0o644},
	})
	if err != nil {
		t.Fatalf("bundle.ReadFiles: %v", err)
	}
	var archiveBuf bytes.Buffer
	if err := bundle.Pack(b, &archiveBuf); err != nil {
		t.Fatalf("bundle.Pack: %v", err)
	}
	sig, err := install.Sign(b, priv)
	if err != nil {
		t.Fatalf("install.Sign: %v", err)
	}
	return b, archiveBuf.Bytes(), sig
}

func doJSONRequest(
	t *testing.T,
	router http.Handler,
	method, path, token string,
	body any,
	headers map[string]string,
) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("json.Marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return req, rec
}

func claimVerifiedPublisherWithKey(
	t *testing.T,
	fx *registryFixture,
	ownerToken, accountID, namespace, domain string,
) (string, ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()

	// Step 1: Claim namespace and request DNS TXT challenge.
	_, claimRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", ownerToken, gen.ClaimPublisherJSONRequestBody{
		"namespace": namespace,
		"domain":    domain,
	}, nil)
	if claimRec.Code != http.StatusOK {
		t.Fatalf("claimPublisher status=%d body=%s", claimRec.Code, claimRec.Body.String())
	}
	var claimed gen.RegistryPlugin
	if err := json.Unmarshal(claimRec.Body.Bytes(), &claimed); err != nil {
		t.Fatalf("unmarshal claimPublisher: %v", err)
	}
	if claimed.PublisherId == nil || *claimed.PublisherId == "" {
		t.Fatalf("expected publisher_id in response: %s", claimRec.Body.String())
	}
	if claimed.Verified == nil || *claimed.Verified {
		t.Fatalf("expected verified=false before DNS TXT record is set")
	}
	if claimed.VerificationTxtHost == nil || *claimed.VerificationTxtHost != registry.VerificationTXTHost(domain) {
		t.Fatalf("verification_txt_host = %v, want %s", claimed.VerificationTxtHost, registry.VerificationTXTHost(domain))
	}
	expectedTXT := registry.VerificationTXTValue(accountID, namespace, domain)
	if claimed.VerificationTxtValue == nil || *claimed.VerificationTxtValue != expectedTXT {
		t.Fatalf("verification_txt_value = %v, want %s", claimed.VerificationTxtValue, expectedTXT)
	}

	// Step 2: Publish DNS TXT record and verify domain.
	fx.dns.SetTXT(*claimed.VerificationTxtHost, *claimed.VerificationTxtValue)
	_, verRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", ownerToken, gen.ClaimPublisherJSONRequestBody{
		"namespace":     namespace,
		"domain":        domain,
		"verify_domain": true,
	}, nil)
	if verRec.Code != http.StatusOK {
		t.Fatalf("verify domain status=%d body=%s", verRec.Code, verRec.Body.String())
	}
	var verified gen.RegistryPlugin
	if err := json.Unmarshal(verRec.Body.Bytes(), &verified); err != nil {
		t.Fatalf("unmarshal verified publisher: %v", err)
	}
	if verified.Verified == nil || !*verified.Verified || verified.VerifiedDomain == nil || *verified.VerifiedDomain != domain {
		t.Fatalf("expected verified=true and verified_domain=%s, got %+v", domain, verified)
	}

	// Step 3: Register an Ed25519 signing key (PEM encoded).
	pub, priv, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	pemBytes, err := install.EncodePublicKeyPEM(pub)
	if err != nil {
		t.Fatalf("EncodePublicKeyPEM: %v", err)
	}

	_, keyRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers/"+*claimed.PublisherId+"/keys", ownerToken, gen.AddPublisherKeyJSONRequestBody{
		"public_key": string(pemBytes),
	}, nil)
	if keyRec.Code != http.StatusOK {
		t.Fatalf("addPublisherKey status=%d body=%s", keyRec.Code, keyRec.Body.String())
	}
	var withKey gen.RegistryPlugin
	if err := json.Unmarshal(keyRec.Body.Bytes(), &withKey); err != nil {
		t.Fatalf("unmarshal addPublisherKey: %v", err)
	}
	if withKey.KeyId == nil || *withKey.KeyId == "" {
		t.Fatalf("expected key_id on addPublisherKey response")
	}

	return *claimed.PublisherId, pub, priv, *withKey.KeyId
}

// AC-1: Given a claimed namespace and key, when a signed bundle is published,
// then it appears in search and installs on a second account.
func TestAC1_PublishSearchAndInstallOnSecondAccount(t *testing.T) {
	fx := setupRegistryFixture(t)
	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	globexOwnerTok := mintToken(t, "owner@globex.test", "globex")

	pubID, pubKey, privKey, keyID := claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")

	// Confirm getMyPublisher reflects the verified publisher and key.
	_, meRec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/publishers/me", acmeOwnerTok, nil, nil)
	if meRec.Code != http.StatusOK {
		t.Fatalf("getMyPublisher status=%d body=%s", meRec.Code, meRec.Body.String())
	}
	var myPub gen.RegistryPlugin
	if err := json.Unmarshal(meRec.Body.Bytes(), &myPub); err != nil {
		t.Fatalf("unmarshal getMyPublisher: %v", err)
	}
	if myPub.PublisherId == nil || *myPub.PublisherId != pubID || myPub.Keys == nil || len(*myPub.Keys) != 1 {
		t.Fatalf("unexpected getMyPublisher response: %+v", myPub)
	}

	// Publish signed bundle v1.0.0 inline.
	b1, archive1, sig1 := buildSignedPluginArchive(t, "acme-crm", "1.0.0", "Acme CRM integration plugin", []string{"crm", "sales"}, privKey)
	_, pubRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archive1),
		"signature": base64.StdEncoding.EncodeToString(sig1),
		"listing":   "community",
	}, map[string]string{httpx.HeaderIdempotencyKey: "pub-acme-crm-1.0.0"})
	if pubRec.Code != http.StatusOK {
		t.Fatalf("publishPlugin status=%d body=%s", pubRec.Code, pubRec.Body.String())
	}
	var published gen.RegistryPlugin
	if err := json.Unmarshal(pubRec.Body.Bytes(), &published); err != nil {
		t.Fatalf("unmarshal publishPlugin: %v", err)
	}
	if published.Name == nil || *published.Name != "acme/acme-crm" {
		t.Fatalf("published name = %v, want acme/acme-crm", published.Name)
	}
	if published.Digest == nil || *published.Digest != b1.CanonicalDigest() {
		t.Fatalf("published digest = %v, want %s", published.Digest, b1.CanonicalDigest())
	}
	if published.KeyId == nil || *published.KeyId != keyID {
		t.Fatalf("published key_id = %v, want %s", published.KeyId, keyID)
	}
	sum1 := sha256.Sum256(archive1)
	if published.BlobSha == nil || *published.BlobSha != hex.EncodeToString(sum1[:]) {
		t.Fatalf("published blob_sha = %v, want %s", published.BlobSha, hex.EncodeToString(sum1[:]))
	}

	// Second account (`globex`) discovers the plugin via searchRegistry.
	_, searchRec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins?q=acme-crm&keyword=crm&publisher=acme", globexOwnerTok, nil, nil)
	if searchRec.Code != http.StatusOK {
		t.Fatalf("searchRegistry status=%d body=%s", searchRec.Code, searchRec.Body.String())
	}
	var searchBody struct {
		Items      []gen.RegistryPlugin `json:"items"`
		NextCursor *string              `json:"next_cursor,omitempty"`
	}
	if err := json.Unmarshal(searchRec.Body.Bytes(), &searchBody); err != nil {
		t.Fatalf("unmarshal searchRegistry: %v", err)
	}
	if len(searchBody.Items) != 1 || searchBody.Items[0].Name == nil || *searchBody.Items[0].Name != "acme/acme-crm" {
		t.Fatalf("searchRegistry items = %+v, want [acme/acme-crm]", searchBody.Items)
	}
	if searchBody.Items[0].Verified == nil || !*searchBody.Items[0].Verified {
		t.Fatalf("expected verified badge on search result")
	}

	// Second account fetches plugin detail and versions using percent-encoded `<namespace>/<plugin>`.
	encodedName := url.PathEscape("acme/acme-crm")
	_, getRec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+encodedName, globexOwnerTok, nil, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("getRegistryPlugin status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var detail gen.RegistryPlugin
	if err := json.Unmarshal(getRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal getRegistryPlugin: %v", err)
	}
	if detail.DownloadUrl == nil || *detail.DownloadUrl == "" {
		t.Fatalf("expected download_url on getRegistryPlugin response")
	}

	_, versRec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+encodedName+"/versions", globexOwnerTok, nil, nil)
	if versRec.Code != http.StatusOK {
		t.Fatalf("listRegistryVersions status=%d body=%s", versRec.Code, versRec.Body.String())
	}
	var versBody struct {
		Items []gen.RegistryPlugin `json:"items"`
	}
	if err := json.Unmarshal(versRec.Body.Bytes(), &versBody); err != nil {
		t.Fatalf("unmarshal listRegistryVersions: %v", err)
	}
	if len(versBody.Items) != 1 || versBody.Items[0].Version == nil || *versBody.Items[0].Version != "1.0.0" {
		t.Fatalf("listRegistryVersions items = %+v, want [1.0.0]", versBody.Items)
	}

	// Second account downloads bundle archive from registry and installs via PLG-INSTALL.
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	rc, rv, pubRow, err := fx.handler.OpenVersionBundle(globexCtx, "acme/acme-crm", "1.0.0")
	if err != nil {
		t.Fatalf("OpenVersionBundle(globex): %v", err)
	}
	defer rc.Close()

	downloadedBundle, err := bundle.ReadTarZst(rc)
	if err != nil {
		t.Fatalf("bundle.ReadTarZst(downloaded): %v", err)
	}

	auditRec := audit.New(fx.appStore.AuditChain(), audit.WithClock(fx.clock))
	installer, err := install.New(install.Config{
		Plugins:     fx.mcpStore.PluginsInstalled(),
		Revocations: &install.RegistryRevocationChecker{Versions: fx.mcpStore.RegistryVersions()},
		PluginDir:   t.TempDir(),
		Tx:          fx.mcpStore,
		Audit:       auditRec,
		Clock:       fx.clock,
	})
	if err != nil {
		t.Fatalf("install.New: %v", err)
	}

	card, err := installer.PreviewInstall(globexCtx, install.InstallRequest{
		Bundle:    downloadedBundle,
		Signature: rv.Signature,
		PublicKey: pubKey,
		Publisher: pubRow.Namespace,
		Verified:  pubRow.VerifiedDomain != nil && *pubRow.VerifiedDomain != "",
	})
	if err != nil {
		t.Fatalf("PreviewInstall(globex): %v", err)
	}
	if !card.Verified || card.Publisher != "acme" {
		t.Fatalf("install card verified=%v publisher=%s, want true/acme", card.Verified, card.Publisher)
	}

	res, err := installer.Install(globexCtx, install.InstallRequest{
		Bundle:    downloadedBundle,
		Signature: rv.Signature,
		PublicKey: pubKey,
		Publisher: pubRow.Namespace,
		Verified:  true,
		Consent:   install.ConsentFromCard(card, "user:"+globexOwnerID, false),
	})
	if err != nil {
		t.Fatalf("Installer.Install(globex): %v", err)
	}
	if !res.Plugin.SignatureOK || res.Plugin.Digest != b1.CanonicalDigest() || res.Plugin.AccountID != globexAccountID {
		t.Fatalf("unexpected installed plugin record: %+v", res.Plugin)
	}

	// Also verify publishing a second release (v1.1.0) via pre-uploaded blob_sha.
	_, archive2, sig2 := buildSignedPluginArchive(t, "acme-crm", "1.1.0", "Acme CRM integration plugin v1.1", []string{"crm"}, privKey)
	acmeBlobCtx := ports.WithAccount(context.Background(), acmeAccountID)
	blobInfo, err := fx.blobs.Put(acmeBlobCtx, bytes.NewReader(archive2), registry.PluginArchiveContentType)
	if err != nil {
		t.Fatalf("blobs.Put(v1.1.0): %v", err)
	}
	_, pub2Rec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"blob_sha":  blobInfo.SHA256,
		"signature": base64.StdEncoding.EncodeToString(sig2),
	}, nil)
	if pub2Rec.Code != http.StatusOK {
		t.Fatalf("publishPlugin(blob_sha) status=%d body=%s", pub2Rec.Code, pub2Rec.Body.String())
	}
	_, get2Rec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+encodedName, globexOwnerTok, nil, nil)
	var detail2 gen.RegistryPlugin
	_ = json.Unmarshal(get2Rec.Body.Bytes(), &detail2)
	if detail2.LatestVersion == nil || *detail2.LatestVersion != "1.1.0" {
		t.Fatalf("latest_version = %v, want 1.1.0", detail2.LatestVersion)
	}
}

// AC-2: Given a bundle signed by a key that is not the publisher's, when
// published, then the response is 422 bad_signature and nothing is persisted.
func TestAC2_WrongPublisherKeyReturns422BadSignature(t *testing.T) {
	fx := setupRegistryFixture(t)
	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")

	claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")

	// Generate an unrelated Ed25519 key pair that is NOT registered on publisher acme.
	_, wrongPriv, err := install.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair(wrong): %v", err)
	}
	b, archive, wrongSig := buildSignedPluginArchive(t, "evil-crm", "1.0.0", "Unsigned or wrong-key plugin", []string{"crm"}, wrongPriv)

	_, rec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archive),
		"signature": base64.StdEncoding.EncodeToString(wrongSig),
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong key publish status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, httpx.ContentTypeProblemJSON) {
		t.Fatalf("Content-Type = %q, want %q", ct, httpx.ContentTypeProblemJSON)
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal problem: %v", err)
	}
	if prob.Code != httpx.CodeBadSignature {
		t.Fatalf("problem.code = %q, want %q", prob.Code, httpx.CodeBadSignature)
	}

	// Verify nothing was persisted to blobs, registry_plugins, or registry_versions.
	sum := sha256.Sum256(archive)
	exists, err := fx.blobs.Exists(ports.WithAccount(context.Background(), acmeAccountID), hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatalf("blobs.Exists: %v", err)
	}
	if exists {
		t.Fatalf("rejected bundle blob must not be stored")
	}
	if _, err := fx.mcpStore.RegistryPlugins().Get(context.Background(), "acme/evil-crm"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("rejected plugin must not exist in registry_plugins; err=%v", err)
	}
	if _, err := fx.mcpStore.RegistryVersions().GetVersion(context.Background(), "acme/evil-crm", "1.0.0"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("rejected version must not exist in registry_versions; err=%v", err)
	}

	// Also verify missing signature and mismatched envelope digest return 422 bad_signature.
	_, missingSigRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archive),
	}, nil)
	if missingSigRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing signature status = %d, want 422", missingSigRec.Code)
	}
	var missingProb httpx.Problem
	_ = json.Unmarshal(missingSigRec.Body.Bytes(), &missingProb)
	if missingProb.Code != httpx.CodeBadSignature {
		t.Fatalf("missing signature code = %q, want bad_signature", missingProb.Code)
	}

	badEnv, _ := json.Marshal(install.SignatureEnvelope{
		Version:   1,
		Algorithm: install.SignatureAlgorithmEd25519,
		Digest:    "sha256:" + strings.Repeat("0", 64),
		Signature: base64.StdEncoding.EncodeToString(wrongSig),
	})
	_, badEnvRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archive),
		"signature": string(badEnv),
	}, nil)
	if badEnvRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("mismatched envelope digest status = %d, want 422 (digest=%s)", badEnvRec.Code, b.CanonicalDigest())
	}
}

// AC-3: All 8 registry operations are marked x-status: implemented with x-authz
// in api/openapi/hugo.v1.yaml and real HTTP responses validate strictly against
// the OpenAPI contract via kin-openapi.
func TestAC3_OpenAPISyncAndContractValidation(t *testing.T) {
	fx := setupRegistryFixture(t)
	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	acmeMemberTok := mintToken(t, "member@acme.test", "acme")

	specPath := filepath.Join("..", "..", "..", "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("OpenAPI doc validate: %v", err)
	}

	expectedOps := []struct {
		method string
		path   string
		opID   string
		act    string
	}{
		{http.MethodGet, "/api/v1/registry/plugins", "searchRegistry", "read"},
		{http.MethodGet, "/api/v1/registry/plugins/{name}", "getRegistryPlugin", "read"},
		{http.MethodGet, "/api/v1/registry/plugins/{name}/versions", "listRegistryVersions", "read"},
		{http.MethodPost, "/api/v1/registry/publish", "publishPlugin", "write"},
		{http.MethodGet, "/api/v1/registry/publishers/me", "getMyPublisher", "read"},
		{http.MethodPost, "/api/v1/registry/publishers", "claimPublisher", "admin"},
		{http.MethodPost, "/api/v1/registry/publishers/{publisherId}/keys", "addPublisherKey", "admin"},
		{http.MethodPost, "/api/v1/registry/plugins/{name}/versions/{version}/revoke", "revokeRegistryVersion", "admin"},
	}

	for _, exp := range expectedOps {
		item := doc.Paths.Find(exp.path)
		if item == nil {
			t.Fatalf("path %s missing from OpenAPI spec", exp.path)
		}
		op := item.GetOperation(exp.method)
		if op == nil {
			t.Fatalf("operation %s %s missing from OpenAPI spec", exp.method, exp.path)
		}
		if op.OperationID != exp.opID {
			t.Fatalf("%s %s operationId = %q, want %q", exp.method, exp.path, op.OperationID, exp.opID)
		}
		if got := op.Extensions["x-status"]; got != "implemented" {
			t.Fatalf("%s x-status = %v, want implemented", exp.opID, got)
		}
		rawAuthz, ok := op.Extensions["x-authz"].(map[string]any)
		if !ok || rawAuthz["obj"] != "registry" || rawAuthz["act"] != exp.act {
			t.Fatalf("%s x-authz = %v, want {obj: registry, act: %s}", exp.opID, op.Extensions["x-authz"], exp.act)
		}
	}

	validateExchange := func(label, specPattern string, pathParams map[string]string, req *http.Request, rec *httptest.ResponseRecorder) {
		t.Helper()
		item := doc.Paths.Find(specPattern)
		op := item.GetOperation(req.Method)
		route := &routers.Route{
			Spec:      doc,
			Path:      specPattern,
			PathItem:  item,
			Method:    req.Method,
			Operation: op,
		}
		reqVal := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
			Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		}
		respVal := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqVal,
			Status:                 rec.Code,
			Header:                 rec.Header().Clone(),
			Options:                &openapi3filter.Options{IncludeResponseStatus: true},
		}
		respVal.SetBodyBytes(rec.Body.Bytes())
		if err := openapi3filter.ValidateResponse(context.Background(), respVal); err != nil {
			t.Fatalf("[%s] OpenAPI response validation failed (status=%d body=%s): %v", label, rec.Code, rec.Body.String(), err)
		}
	}

	// 1. claimPublisher (200)
	req1, rec1 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", acmeOwnerTok, gen.ClaimPublisherJSONRequestBody{
		"namespace": "acme",
		"domain":    "acme.test",
	}, nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("claimPublisher status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	validateExchange("claimPublisher", "/api/v1/registry/publishers", nil, req1, rec1)
	var claimed gen.RegistryPlugin
	_ = json.Unmarshal(rec1.Body.Bytes(), &claimed)
	pubID := *claimed.PublisherId

	// 2. addPublisherKey (200)
	pubKey, privKey, _ := install.GenerateKeyPair()
	req2, rec2 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers/"+pubID+"/keys", acmeOwnerTok, gen.AddPublisherKeyJSONRequestBody{
		"public_key": base64.StdEncoding.EncodeToString(pubKey),
	}, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("addPublisherKey status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	validateExchange("addPublisherKey", "/api/v1/registry/publishers/{publisherId}/keys", map[string]string{"publisherId": pubID}, req2, rec2)

	// 3. getMyPublisher (200)
	req3, rec3 := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/publishers/me", acmeOwnerTok, nil, nil)
	if rec3.Code != http.StatusOK {
		t.Fatalf("getMyPublisher status=%d body=%s", rec3.Code, rec3.Body.String())
	}
	validateExchange("getMyPublisher", "/api/v1/registry/publishers/me", nil, req3, rec3)

	// 4. publishPlugin (200)
	_, archive, sig := buildSignedPluginArchive(t, "acme-crm", "1.0.0", "Contract test plugin", []string{"crm"}, privKey)
	req4, rec4 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archive),
		"signature": base64.StdEncoding.EncodeToString(sig),
	}, nil)
	if rec4.Code != http.StatusOK {
		t.Fatalf("publishPlugin status=%d body=%s", rec4.Code, rec4.Body.String())
	}
	validateExchange("publishPlugin", "/api/v1/registry/publish", nil, req4, rec4)

	// 5. searchRegistry (200)
	req5, rec5 := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins?q=acme", acmeOwnerTok, nil, nil)
	if rec5.Code != http.StatusOK {
		t.Fatalf("searchRegistry status=%d body=%s", rec5.Code, rec5.Body.String())
	}
	validateExchange("searchRegistry", "/api/v1/registry/plugins", nil, req5, rec5)

	// 6. getRegistryPlugin (200)
	encName := url.PathEscape("acme/acme-crm")
	req6, rec6 := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+encName, acmeOwnerTok, nil, nil)
	if rec6.Code != http.StatusOK {
		t.Fatalf("getRegistryPlugin status=%d body=%s", rec6.Code, rec6.Body.String())
	}
	validateExchange("getRegistryPlugin", "/api/v1/registry/plugins/{name}", map[string]string{"name": "acme/acme-crm"}, req6, rec6)

	// 7. listRegistryVersions (200)
	req7, rec7 := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+encName+"/versions", acmeOwnerTok, nil, nil)
	if rec7.Code != http.StatusOK {
		t.Fatalf("listRegistryVersions status=%d body=%s", rec7.Code, rec7.Body.String())
	}
	validateExchange("listRegistryVersions", "/api/v1/registry/plugins/{name}/versions", map[string]string{"name": "acme/acme-crm"}, req7, rec7)

	// 8. revokeRegistryVersion (200)
	req8, rec8 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/plugins/"+encName+"/versions/1.0.0/revoke", acmeOwnerTok, gen.RevokeRegistryVersionJSONRequestBody{
		"reason": "contract check revoke",
	}, nil)
	if rec8.Code != http.StatusOK {
		t.Fatalf("revokeRegistryVersion status=%d body=%s", rec8.Code, rec8.Body.String())
	}
	validateExchange("revokeRegistryVersion", "/api/v1/registry/plugins/{name}/versions/{version}/revoke", map[string]string{"name": "acme/acme-crm", "version": "1.0.0"}, req8, rec8)

	// Error contract checks: 403 forbidden + 422 bad_signature + 404 not_found.
	req403, rec403 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", acmeMemberTok, gen.ClaimPublisherJSONRequestBody{"namespace": "denied"}, nil)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("member claimPublisher status=%d, want 403", rec403.Code)
	}
	validateExchange("claimPublisher 403", "/api/v1/registry/publishers", nil, req403, rec403)

	req404, rec404 := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/missing-plugin", acmeOwnerTok, nil, nil)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("missing plugin status=%d, want 404", rec404.Code)
	}
	validateExchange("getRegistryPlugin 404", "/api/v1/registry/plugins/{name}", map[string]string{"name": "missing-plugin"}, req404, rec404)
}

// AC-4: Given seeded owner@acme.test, when it performs admin on registry in
// org acme, then Casbin allows it and the response is 2xx.
func TestAC4_SeededOwnerAllowedRegistryAdmin(t *testing.T) {
	fx := setupRegistryFixture(t)
	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	platformOpTok := mintToken(t, "operator@hugo.test", "acme")

	// owner@acme.test performs registry:admin (claimPublisher, addPublisherKey, revokeRegistryVersion).
	pubID, _, privKey, _ := claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")

	_, archive, sig := buildSignedPluginArchive(t, "acme-admin-test", "1.0.0", "Admin AC4 plugin", []string{"ops"}, privKey)
	_, pubRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archive),
		"signature": base64.StdEncoding.EncodeToString(sig),
	}, nil)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("owner publishPlugin status=%d body=%s", pubRec.Code, pubRec.Body.String())
	}

	_, revRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/plugins/"+url.PathEscape("acme/acme-admin-test")+"/versions/1.0.0/revoke", acmeOwnerTok, gen.RevokeRegistryVersionJSONRequestBody{
		"reason": "owner revocation",
	}, nil)
	if revRec.Code != http.StatusOK {
		t.Fatalf("owner revokeRegistryVersion status=%d body=%s", revRec.Code, revRec.Body.String())
	}

	// Tenant owner cannot publish curated `first_party` listing (403 via Casbin platform check).
	_, archiveFP, sigFP := buildSignedPluginArchive(t, "acme-first-party", "1.0.0", "Curated test", []string{"first"}, privKey)
	_, denyFP := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archiveFP),
		"signature": base64.StdEncoding.EncodeToString(sigFP),
		"listing":   "first_party",
	}, nil)
	if denyFP.Code != http.StatusForbidden {
		t.Fatalf("tenant owner first_party publish status=%d, want 403", denyFP.Code)
	}

	// Platform operator (granted `(*, registry, admin)` in policy.csv) IS allowed via Casbin.
	_, allowFP := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", platformOpTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archiveFP),
		"signature": base64.StdEncoding.EncodeToString(sigFP),
		"listing":   "first_party",
	}, nil)
	if allowFP.Code != http.StatusOK {
		t.Fatalf("platform operator first_party publish status=%d body=%s (pubID=%s)", allowFP.Code, allowFP.Body.String(), pubID)
	}

	// Tenant owner omitting `listing` on a subsequent version of an existing `first_party`
	// plugin is still refused with 403 (cannot mint unreviewed curated releases).
	_, archiveFP2, sigFP2 := buildSignedPluginArchive(t, "acme-first-party", "1.1.0", "Curated test v1.1", []string{"first"}, privKey)
	_, denyFP2 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archiveFP2),
		"signature": base64.StdEncoding.EncodeToString(sigFP2),
	}, nil)
	if denyFP2.Code != http.StatusForbidden {
		t.Fatalf("tenant owner subsequent publish on first_party plugin status=%d, want 403", denyFP2.Code)
	}
}

// AC-5: Given seeded member@acme.test without admin on registry, same call
// returns 403 application/problem+json forbidden and writes an audit row;
// given owner@globex.test addressing an acme registry, response is 404 without
// existence leak.
func TestAC5_SeededMemberForbiddenAndGlobex404(t *testing.T) {
	fx := setupRegistryFixture(t)
	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	acmeMemberTok := mintToken(t, "member@acme.test", "acme")
	acmeApproverTok := mintToken(t, "approver@acme.test", "acme")
	globexOwnerTok := mintToken(t, "owner@globex.test", "globex")

	acmePubID, _, acmePriv, _ := claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")

	// Publish one public plugin and one private plugin owned by acme.
	_, pubArch, pubSig := buildSignedPluginArchive(t, "acme-crm", "1.0.0", "Public CRM", []string{"crm"}, acmePriv)
	_, p1 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(pubArch),
		"signature": base64.StdEncoding.EncodeToString(pubSig),
		"listing":   "community",
	}, nil)
	if p1.Code != http.StatusOK {
		t.Fatalf("seed public plugin status=%d body=%s", p1.Code, p1.Body.String())
	}

	_, privArch, privSig := buildSignedPluginArchive(t, "acme-secret", "1.0.0", "Internal only", []string{"internal"}, acmePriv)
	_, p2 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(privArch),
		"signature": base64.StdEncoding.EncodeToString(privSig),
		"listing":   "private",
	}, nil)
	if p2.Code != http.StatusOK {
		t.Fatalf("seed private plugin status=%d body=%s", p2.Code, p2.Body.String())
	}

	// Publishing v1.1.0 of a private plugin without repeating `listing` preserves `private`.
	_, privArch2, privSig2 := buildSignedPluginArchive(t, "acme-secret", "1.1.0", "Internal only v1.1", []string{"internal"}, acmePriv)
	_, p2v2 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(privArch2),
		"signature": base64.StdEncoding.EncodeToString(privSig2),
	}, nil)
	if p2v2.Code != http.StatusOK {
		t.Fatalf("publish private v1.1.0 status=%d body=%s", p2v2.Code, p2v2.Body.String())
	}
	var privV2Resp gen.RegistryPlugin
	_ = json.Unmarshal(p2v2.Body.Bytes(), &privV2Resp)
	if privV2Resp.Listing == nil || *privV2Resp.Listing != "private" {
		t.Fatalf("subsequent private plugin version listing = %v, want private", privV2Resp.Listing)
	}

	fx.logs.Reset()
	beforeAudits := len(fx.auditor.Events())

	// 1. member@acme.test lacks registry:admin -> 403 problem+json forbidden + audit row.
	_, memClaim := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", acmeMemberTok, gen.ClaimPublisherJSONRequestBody{
		"namespace": "acme-sub",
	}, nil)
	if memClaim.Code != http.StatusForbidden {
		t.Fatalf("member claimPublisher status=%d, want 403; body=%s", memClaim.Code, memClaim.Body.String())
	}
	if ct := memClaim.Header().Get("Content-Type"); !strings.Contains(ct, httpx.ContentTypeProblemJSON) {
		t.Fatalf("403 Content-Type = %q, want %q", ct, httpx.ContentTypeProblemJSON)
	}
	var prob403 httpx.Problem
	_ = json.Unmarshal(memClaim.Body.Bytes(), &prob403)
	if prob403.Code != httpx.CodeForbidden {
		t.Fatalf("403 problem.code = %q, want %q", prob403.Code, httpx.CodeForbidden)
	}

	_, memRevoke := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/plugins/"+url.PathEscape("acme/acme-crm")+"/versions/1.0.0/revoke", acmeMemberTok, gen.RevokeRegistryVersionJSONRequestBody{}, nil)
	if memRevoke.Code != http.StatusForbidden {
		t.Fatalf("member revokeRegistryVersion status=%d, want 403", memRevoke.Code)
	}

	// member@acme.test DOES have registry:read and registry:write per policy.csv.
	_, memSearch := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins", acmeMemberTok, nil, nil)
	if memSearch.Code != http.StatusOK {
		t.Fatalf("member searchRegistry status=%d, want 200", memSearch.Code)
	}

	// approver@acme.test has NO registry permissions per policy.csv -> 403.
	_, appSearch := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins", acmeApproverTok, nil, nil)
	if appSearch.Code != http.StatusForbidden {
		t.Fatalf("approver searchRegistry status=%d, want 403", appSearch.Code)
	}

	// 2. owner@globex.test addressing acme's registry -> 404 without leaking existence.
	// 2a. Explicit X-Hugo-Account: acme header caught by authzenforcer middleware.
	_, gHeader := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", globexOwnerTok, gen.ClaimPublisherJSONRequestBody{
		"namespace": "globex",
	}, map[string]string{enforcer.HeaderTargetAccount: "acme"})
	if gHeader.Code != http.StatusNotFound {
		t.Fatalf("globex X-Hugo-Account=acme status=%d, want 404; body=%s", gHeader.Code, gHeader.Body.String())
	}

	// 2b. Adding/revoking key on acme's publisherId.
	extraPub, _, _ := install.GenerateKeyPair()
	_, gKey := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers/"+acmePubID+"/keys", globexOwnerTok, gen.AddPublisherKeyJSONRequestBody{
		"public_key": base64.StdEncoding.EncodeToString(extraPub),
	}, nil)
	if gKey.Code != http.StatusNotFound {
		t.Fatalf("globex addPublisherKey(acme) status=%d, want 404; body=%s", gKey.Code, gKey.Body.String())
	}

	// 2c. Revoking acme's published plugin version.
	_, gRev := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/plugins/"+url.PathEscape("acme/acme-crm")+"/versions/1.0.0/revoke", globexOwnerTok, gen.RevokeRegistryVersionJSONRequestBody{
		"reason": "hijack",
	}, nil)
	if gRev.Code != http.StatusNotFound {
		t.Fatalf("globex revokeRegistryVersion(acme) status=%d, want 404; body=%s", gRev.Code, gRev.Body.String())
	}

	// 2d. Publishing into acme's namespace.
	_, gPub := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", globexOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(pubArch),
		"signature": base64.StdEncoding.EncodeToString(pubSig),
	}, nil)
	if gPub.Code != http.StatusNotFound {
		t.Fatalf("globex publish into acme namespace status=%d, want 404; body=%s", gPub.Code, gPub.Body.String())
	}

	// 2e. Private plugin owned by acme is invisible to globex in search, get, and versions.
	_, gSearch := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins?q=acme-secret", globexOwnerTok, nil, nil)
	if gSearch.Code != http.StatusOK {
		t.Fatalf("globex search status=%d, want 200", gSearch.Code)
	}
	var gSearchBody struct {
		Items []gen.RegistryPlugin `json:"items"`
	}
	_ = json.Unmarshal(gSearch.Body.Bytes(), &gSearchBody)
	if len(gSearchBody.Items) != 0 {
		t.Fatalf("globex must not see acme private plugin in search, got %+v", gSearchBody.Items)
	}

	_, gPrivGet := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+url.PathEscape("acme/acme-secret"), globexOwnerTok, nil, nil)
	if gPrivGet.Code != http.StatusNotFound {
		t.Fatalf("globex getRegistryPlugin(private) status=%d, want 404", gPrivGet.Code)
	}
	_, gPrivVers := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+url.PathEscape("acme/acme-secret")+"/versions", globexOwnerTok, nil, nil)
	if gPrivVers.Code != http.StatusNotFound {
		t.Fatalf("globex listRegistryVersions(private) status=%d, want 404", gPrivVers.Code)
	}

	// Verify refusal audit rows were recorded and never leak emails or target tenant names.
	audits := fx.auditor.Events()[beforeAudits:]
	if len(audits) < 8 {
		t.Fatalf("expected >= 8 refusal audit events, got %d", len(audits))
	}
	for _, ev := range audits {
		if strings.Contains(ev.Actor, "@") || strings.Contains(ev.Target, "acme") || strings.Contains(ev.Target, "@") {
			t.Fatalf("audit event leaked email or target name: %+v", ev)
		}
	}

	logOut := fx.logs.String()
	for _, forbidden := range []string{"member@acme.test", "approver@acme.test", "owner@globex.test", "owner@acme.test", acmeMemberTok, globexOwnerTok} {
		if strings.Contains(logOut, forbidden) {
			t.Fatalf("logs leaked sensitive token/email %q:\n%s", forbidden, logOut)
		}
	}
}

// AC-6: Full hugo-cloud app.New with WireApp + dev.MintToken for owner@acme.test
// calling GET /api/v1/registry/plugins through the API router returns 2xx.
func TestAC6_HugoCloudWireAppWithDevToken(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "wire.sqlite")

	migrator, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		_ = migrator.Close()
		t.Fatalf("migrator.Up: %v", err)
	}
	_ = migrator.Close()

	core, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	if err := core.DB().Exec(sqliteRegistryTablesDDL).Error; err != nil {
		t.Fatalf("create sqlite registry tables: %v", err)
	}
	seedAccountsUsersAndRoles(t, ctx, core, clk)

	sec := fakes.NewMemorySecrets()
	_ = sec.Put(ctx, "env:SESSION_SIGNING_KEY", testSigningKeyHex)

	a, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
	}, app.WithClock(clk), app.WithSecrets(sec), app.WithTelemetryOptions(
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithWarningWriter(io.Discard),
	), app.WithRegistrations(
		func(a *app.App) {
			a.Repos.Register("core.store", core)
			a.Blobs = fakes.NewMemoryBlobs(clk)
			a.Repos.Register(registry.RepoNameDNS, prodcapfake.NewDNSResolver())
		},
		authzload.WireApp,
		enforcer.WireApp,
		registry.WireApp,
	))
	if err != nil {
		t.Fatalf("app.New(WireApp): %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	tok := mintToken(t, "owner@acme.test", "acme")
	_, rec := doJSONRequest(t, a.Router, http.MethodGet, "/api/v1/registry/plugins", tok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/registry/plugins via WireApp status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Hugo-Version") == "" || rec.Header().Get("X-Hugo-Commit") == "" {
		t.Fatalf("missing version headers: version=%q commit=%q", rec.Header().Get("X-Hugo-Version"), rec.Header().Get("X-Hugo-Commit"))
	}

	// Claim publisher via wired handler and verify persistence.
	_, claimRec := doJSONRequest(t, a.Router, http.MethodPost, "/api/v1/registry/publishers", tok, gen.ClaimPublisherJSONRequestBody{
		"namespace": "acme",
	}, nil)
	if claimRec.Code != http.StatusOK {
		t.Fatalf("claimPublisher via WireApp status=%d body=%s", claimRec.Code, claimRec.Body.String())
	}
}

// AC-7: Comprehensive edge cases — revoked version refused on install and
// disabled on SyncRevocations, key revocation blocks future publishes, DNS TXT
// verification error/success, Idempotency-Key replay & 409 conflict, cursor
// pagination + Link header, and structured plg.plg_registry_api logging.
func TestAC7_RevocationKeyRotationIdempotencyPaginationAndLogs(t *testing.T) {
	fx := setupRegistryFixture(t)
	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	globexOwnerTok := mintToken(t, "owner@globex.test", "globex")

	// 1. Strict DNS TXT verification failure when TXT record is missing or wrong.
	// Using an Idempotency-Key confirms transient 422 DNS failures are NOT cached
	// so retrying with the same key after DNS propagation succeeds.
	_, failDNS := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", acmeOwnerTok, gen.ClaimPublisherJSONRequestBody{
		"namespace":     "acme",
		"domain":        "acme.test",
		"verify_domain": true,
	}, map[string]string{httpx.HeaderIdempotencyKey: "dns-verify-retry"})
	if failDNS.Code != http.StatusUnprocessableEntity {
		t.Fatalf("verify_domain without TXT status=%d, want 422", failDNS.Code)
	}
	fx.dns.SetTXT("_hugo-publisher.acme.test", "hugo-publisher-verify=wrongtoken")
	_, wrongDNS := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", acmeOwnerTok, gen.ClaimPublisherJSONRequestBody{
		"namespace":     "acme",
		"domain":        "acme.test",
		"verify_domain": true,
	}, map[string]string{httpx.HeaderIdempotencyKey: "dns-verify-retry"})
	if wrongDNS.Code != http.StatusUnprocessableEntity {
		t.Fatalf("verify_domain with wrong TXT status=%d, want 422", wrongDNS.Code)
	}

	// Claim & verify publisher with key K1.
	pubID, pubK1, privK1, keyID1 := claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")

	// Retrying the exact same Idempotency-Key now that TXT is propagated succeeds 200
	// (confirming transient 422 responses were not cached).
	_, retryDNS := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", acmeOwnerTok, gen.ClaimPublisherJSONRequestBody{
		"namespace":     "acme",
		"domain":        "acme.test",
		"verify_domain": true,
	}, map[string]string{httpx.HeaderIdempotencyKey: "dns-verify-retry"})
	if retryDNS.Code != http.StatusOK {
		t.Fatalf("verify_domain retry after TXT propagation status=%d, want 200; body=%s", retryDNS.Code, retryDNS.Body.String())
	}

	// Duplicate namespace claimed by another account returns 409 conflict.
	_, dupNS := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers", globexOwnerTok, gen.ClaimPublisherJSONRequestBody{
		"namespace": "acme",
	}, nil)
	if dupNS.Code != http.StatusConflict {
		t.Fatalf("duplicate namespace status=%d, want 409", dupNS.Code)
	}

	// 2. Publish v1.0.0, install on globex, subscribe to bus `plugin.revoked`, then revoke v1.0.0.
	sub, err := fx.bus.Subscribe(context.Background(), string(gen.EventTypePluginRevoked))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer sub.Unsubscribe()

	b1, arch1, sig1 := buildSignedPluginArchive(t, "acme-rev", "1.0.0", "Revocable plugin", []string{"sec"}, privK1)
	_, pubRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(arch1),
		"signature": base64.StdEncoding.EncodeToString(sig1),
	}, map[string]string{httpx.HeaderIdempotencyKey: "idem-pub-1"})
	if pubRec.Code != http.StatusOK {
		t.Fatalf("publish v1.0.0 status=%d body=%s", pubRec.Code, pubRec.Body.String())
	}

	// Idempotency-Key replay with identical payload returns exact 200 without 409 conflict.
	_, replayRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(arch1),
		"signature": base64.StdEncoding.EncodeToString(sig1),
	}, map[string]string{httpx.HeaderIdempotencyKey: "idem-pub-1"})
	if replayRec.Code != http.StatusOK || replayRec.Body.String() != pubRec.Body.String() {
		t.Fatalf("idempotency replay mismatch: status=%d", replayRec.Code)
	}

	// Reusing Idempotency-Key with a different payload returns 409 idempotency_key_reuse.
	_, reuseRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace":   "acme",
		"bundle":      base64.StdEncoding.EncodeToString(arch1),
		"signature":   base64.StdEncoding.EncodeToString(sig1),
		"description": "mutated",
	}, map[string]string{httpx.HeaderIdempotencyKey: "idem-pub-1"})
	if reuseRec.Code != http.StatusConflict {
		t.Fatalf("idempotency reuse status=%d, want 409", reuseRec.Code)
	}
	var reuseProb httpx.Problem
	_ = json.Unmarshal(reuseRec.Body.Bytes(), &reuseProb)
	if reuseProb.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("idempotency reuse code=%q, want %q", reuseProb.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// Duplicate publish of same (name, version) without same idempotency key returns 409 conflict.
	_, dupVer := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(arch1),
		"signature": base64.StdEncoding.EncodeToString(sig1),
	}, nil)
	if dupVer.Code != http.StatusConflict {
		t.Fatalf("duplicate version publish status=%d, want 409", dupVer.Code)
	}

	// Install v1.0.0 on globex BEFORE revocation.
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	auditRec := audit.New(fx.appStore.AuditChain(), audit.WithClock(fx.clock))
	revChecker := &install.RegistryRevocationChecker{Versions: fx.mcpStore.RegistryVersions()}
	installer, err := install.New(install.Config{
		Plugins:     fx.mcpStore.PluginsInstalled(),
		Revocations: revChecker,
		PluginDir:   t.TempDir(),
		Tx:          fx.mcpStore,
		Audit:       auditRec,
		Clock:       fx.clock,
	})
	if err != nil {
		t.Fatalf("install.New: %v", err)
	}
	card, err := installer.PreviewInstall(globexCtx, install.InstallRequest{
		Bundle:    b1,
		Signature: sig1,
		PublicKey: pubK1,
		Publisher: "acme",
		Verified:  true,
	})
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if _, err := installer.Install(globexCtx, install.InstallRequest{
		Bundle:    b1,
		Signature: sig1,
		PublicKey: pubK1,
		Publisher: "acme",
		Verified:  true,
		Consent:   install.ConsentFromCard(card, "user:"+globexOwnerID, false),
	}); err != nil {
		t.Fatalf("Install before revoke: %v", err)
	}

	// Revoke v1.0.0 via HTTP API.
	fx.clock.Advance(5 * time.Minute)
	encRevName := url.PathEscape("acme/acme-rev")
	_, revRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/plugins/"+encRevName+"/versions/1.0.0/revoke", acmeOwnerTok, gen.RevokeRegistryVersionJSONRequestBody{
		"reason": "CVE-2026-0001",
	}, nil)
	if revRec.Code != http.StatusOK {
		t.Fatalf("revokeRegistryVersion status=%d body=%s", revRec.Code, revRec.Body.String())
	}
	var revResp gen.RegistryPlugin
	_ = json.Unmarshal(revRec.Body.Bytes(), &revResp)
	if revResp.Revoked == nil || !*revResp.Revoked || revResp.RevokedAt == nil || revResp.DownloadUrl != nil {
		t.Fatalf("unexpected revoke response: %+v", revResp)
	}

	// Verify plugin.revoked event arrived on Bus.
	select {
	case msg := <-sub.Messages():
		var ev gen.PluginRevokedEvent
		if err := json.Unmarshal(msg.Payload, &ev); err != nil {
			t.Fatalf("unmarshal plugin.revoked: %v", err)
		}
		if ev.Name != "acme/acme-rev" || ev.Version != "1.0.0" || ev.Digest != b1.CanonicalDigest() || ev.Reason != "CVE-2026-0001" {
			t.Fatalf("unexpected plugin.revoked event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for plugin.revoked bus message")
	}

	// Revoked version is refused by OpenVersionBundle and by Installer.Install on acme.
	if _, _, _, err := fx.handler.OpenVersionBundle(globexCtx, "acme/acme-rev", "1.0.0"); !errors.Is(err, install.ErrRevokedDigest) {
		t.Fatalf("OpenVersionBundle(revoked) err = %v, want ErrRevokedDigest", err)
	}
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if _, err := installer.Install(acmeCtx, install.InstallRequest{
		Bundle:    b1,
		Signature: sig1,
		PublicKey: pubK1,
		Publisher: "acme",
		Verified:  true,
		Consent:   install.ConsentFromCard(card, "user:"+acmeOwnerID, false),
	}); !errors.Is(err, install.ErrRevokedDigest) {
		t.Fatalf("Installer.Install(revoked) err = %v, want ErrRevokedDigest", err)
	}

	// SyncRevocations disables the already-installed revoked plugin on globex.
	syncRes, err := installer.SyncRevocations(globexCtx, install.SyncRevocationsRequest{Actor: "system"})
	if err != nil {
		t.Fatalf("SyncRevocations: %v", err)
	}
	if syncRes.Disabled != 1 {
		t.Fatalf("SyncRevocations disabled=%d, want 1", syncRes.Disabled)
	}

	// include_revoked=false hides revoked version from listRegistryVersions.
	_, activeVersRec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+encRevName+"/versions?include_revoked=false", acmeOwnerTok, nil, nil)
	var activeVersBody struct {
		Items []gen.RegistryPlugin `json:"items"`
	}
	_ = json.Unmarshal(activeVersRec.Body.Bytes(), &activeVersBody)
	if len(activeVersBody.Items) != 0 {
		t.Fatalf("include_revoked=false items=%d, want 0", len(activeVersBody.Items))
	}

	// 3. Key revocation: revoke K1, confirm publish signed by K1 fails 422 bad_signature,
	// register K2, confirm publish signed by K2 succeeds.
	_, revKeyRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers/"+pubID+"/keys", acmeOwnerTok, gen.AddPublisherKeyJSONRequestBody{
		"action": "revoke",
		"key_id": keyID1,
	}, nil)
	if revKeyRec.Code != http.StatusOK {
		t.Fatalf("revoke key status=%d body=%s", revKeyRec.Code, revKeyRec.Body.String())
	}
	var revKeyResp gen.RegistryPlugin
	_ = json.Unmarshal(revKeyRec.Body.Bytes(), &revKeyResp)
	if revKeyResp.Key == nil || !revKeyResp.Key.Revoked || revKeyResp.Key.RevokedAt == nil {
		t.Fatalf("expected revoked key in response: %+v", revKeyResp)
	}

	_, archOldKey, sigOldKey := buildSignedPluginArchive(t, "acme-rev", "1.0.1", "Signed by revoked key", []string{"sec"}, privK1)
	_, rejectedOldKey := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(archOldKey),
		"signature": base64.StdEncoding.EncodeToString(sigOldKey),
	}, nil)
	if rejectedOldKey.Code != http.StatusUnprocessableEntity {
		t.Fatalf("publish with revoked key status=%d, want 422", rejectedOldKey.Code)
	}

	pubK2, privK2, _ := install.GenerateKeyPair()
	_, addK2 := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publishers/"+pubID+"/keys", acmeOwnerTok, gen.AddPublisherKeyJSONRequestBody{
		"public_key": hex.EncodeToString(pubK2),
	}, nil)
	if addK2.Code != http.StatusOK {
		t.Fatalf("add K2 status=%d body=%s", addK2.Code, addK2.Body.String())
	}

	// Publish multiple plugins & SemVer versions (1.2.0 and 1.10.0) to test pagination + SemVer latest.
	for _, spec := range []struct {
		slug, ver string
	}{
		{"acme-alpha", "1.2.0"},
		{"acme-alpha", "1.10.0"},
		{"acme-beta", "1.0.0"},
		{"acme-gamma", "1.0.0"},
	} {
		_, a, s := buildSignedPluginArchive(t, spec.slug, spec.ver, "Plugin "+spec.slug, []string{"pag"}, privK2)
		_, r := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
			"namespace": "acme",
			"bundle":    base64.StdEncoding.EncodeToString(a),
			"signature": base64.StdEncoding.EncodeToString(s),
		}, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("publish %s@%s status=%d body=%s", spec.slug, spec.ver, r.Code, r.Body.String())
		}
	}

	// Verify SemVer precedence picks 1.10.0 over 1.2.0.
	_, alphaRec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins/"+url.PathEscape("acme/acme-alpha"), acmeOwnerTok, nil, nil)
	var alphaDetail gen.RegistryPlugin
	_ = json.Unmarshal(alphaRec.Body.Bytes(), &alphaDetail)
	if alphaDetail.LatestVersion == nil || *alphaDetail.LatestVersion != "1.10.0" {
		t.Fatalf("acme-alpha latest_version = %v, want 1.10.0", alphaDetail.LatestVersion)
	}

	// Cursor pagination across searchRegistry with limit=2 and RFC 8288 Link header.
	_, page1Rec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins?keyword=pag&limit=2", acmeOwnerTok, nil, nil)
	if page1Rec.Code != http.StatusOK {
		t.Fatalf("page1 status=%d", page1Rec.Code)
	}
	var page1 struct {
		Items      []gen.RegistryPlugin `json:"items"`
		NextCursor *string              `json:"next_cursor,omitempty"`
	}
	_ = json.Unmarshal(page1Rec.Body.Bytes(), &page1)
	if len(page1.Items) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("expected 2 items and next_cursor on page1, got %+v", page1)
	}
	if link := page1Rec.Header().Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link header, got %q", link)
	}

	_, page2Rec := doJSONRequest(t, fx.router, http.MethodGet, "/api/v1/registry/plugins?keyword=pag&limit=2&cursor="+url.QueryEscape(*page1.NextCursor), acmeOwnerTok, nil, nil)
	var page2 struct {
		Items      []gen.RegistryPlugin `json:"items"`
		NextCursor *string              `json:"next_cursor,omitempty"`
	}
	_ = json.Unmarshal(page2Rec.Body.Bytes(), &page2)
	if len(page2.Items) != 1 || page2.NextCursor != nil {
		t.Fatalf("expected 1 final item and nil next_cursor on page2, got %+v", page2)
	}

	// Verify structured log event `plg.plg_registry_api` carries required fields and no private key bytes.
	logText := fx.logs.String()
	if !strings.Contains(logText, `"msg":"plg.plg_registry_api"`) {
		t.Fatalf("expected plg.plg_registry_api structured logs, got:\n%s", logText)
	}
	if !strings.Contains(logText, `"account_id":"`+acmeAccountID+`"`) || !strings.Contains(logText, `"outcome":"published"`) {
		t.Fatalf("expected account_id and outcome attributes in plg.plg_registry_api logs")
	}
	if strings.Contains(logText, hex.EncodeToString(privK1)) || strings.Contains(logText, hex.EncodeToString(privK2)) {
		t.Fatalf("logs must never contain private key bytes")
	}
}
