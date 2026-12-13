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
	"math/rand/v2"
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

// Regression test for Bugbot R1 Finding #1 (HIGH):
// Cross-publisher/cross-plugin canonical digest collisions must be rejected
// with 409 digest_conflict (including under concurrent -race publishes),
// re-publishing an already-revoked digest must fail with 409 digest_conflict,
// and non-platform revocation must refuse to revoke a digest shared with
// another publisher's plugin.
func TestBugbotR1_1_CrossPublisherDigestCollisionAndRevocationGuard(t *testing.T) {
	ctx := context.Background()
	fx := setupRegistryFixture(t)

	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	globexOwnerTok := mintToken(t, "owner@globex.test", "globex")

	// Set up verified publisher + signing key for both acme and globex.
	_, _, acmePriv, _ := claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")
	globexPubID, _, globexPriv, _ := claimVerifiedPublisherWithKey(t, fx, globexOwnerTok, globexAccountID, "globex", "globex.test")

	// Acme publishes acme/acme-crm@1.0.0.
	crmBundle, crmBytes, acmeSigRaw := buildSignedPluginArchive(t, "acme-crm", "1.0.0", "Acme CRM", []string{"crm"}, acmePriv)
	acmeSig := base64.StdEncoding.EncodeToString(acmeSigRaw)
	_, pubRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(crmBytes),
		"signature": acmeSig,
		"listing":   "community",
	}, nil)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("acme publish status=%d body=%s", pubRec.Code, pubRec.Body.String())
	}

	// Globex signs the exact same bundle bytes with Globex's own key and attempts
	// to publish under globex's namespace -> must fail 409 digest_conflict.
	globexSigRaw, err := install.Sign(crmBundle, globexPriv)
	if err != nil {
		t.Fatalf("install.Sign(globex): %v", err)
	}
	globexSig := base64.StdEncoding.EncodeToString(globexSigRaw)
	_, collRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", globexOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "globex",
		"bundle":    base64.StdEncoding.EncodeToString(crmBytes),
		"signature": globexSig,
		"listing":   "community",
	}, nil)
	if collRec.Code != http.StatusConflict {
		t.Fatalf("cross-publisher digest collision status=%d want 409 body=%s", collRec.Code, collRec.Body.String())
	}
	var collProb gen.Problem
	_ = json.Unmarshal(collRec.Body.Bytes(), &collProb)
	if collProb.Code != registry.CodeDigestConflict {
		t.Fatalf("collision problem code=%q want %q", collProb.Code, registry.CodeDigestConflict)
	}
	if _, err := fx.mcpStore.RegistryPlugins().Get(ctx, "globex/acme-crm"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("colliding globex/acme-crm plugin must not be persisted; err=%v", err)
	}

	// Concurrent -race publish of identical bundle bytes by acme and globex:
	// exactly one must succeed (200) and the other must fail (409 digest_conflict).
	raceBundle, raceBytes, acmeRaceSigRaw := buildSignedPluginArchive(t, "shared-race", "1.0.0", "Race bundle", []string{"race"}, acmePriv)
	raceB64 := base64.StdEncoding.EncodeToString(raceBytes)
	acmeRaceSig := base64.StdEncoding.EncodeToString(acmeRaceSigRaw)
	globexRaceSigRaw, err := install.Sign(raceBundle, globexPriv)
	if err != nil {
		t.Fatalf("install.Sign(globex race): %v", err)
	}
	globexRaceSig := base64.StdEncoding.EncodeToString(globexRaceSigRaw)

	start := make(chan struct{})
	type raceResult struct {
		ns     string
		status int
		code   string
	}
	results := make(chan raceResult, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, r := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
			"namespace": "acme",
			"bundle":    raceB64,
			"signature": acmeRaceSig,
		}, nil)
		var p gen.Problem
		_ = json.Unmarshal(r.Body.Bytes(), &p)
		results <- raceResult{ns: "acme", status: r.Code, code: p.Code}
	}()
	go func() {
		defer wg.Done()
		<-start
		_, r := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", globexOwnerTok, gen.PublishPluginJSONRequestBody{
			"namespace": "globex",
			"bundle":    raceB64,
			"signature": globexRaceSig,
		}, nil)
		var p gen.Problem
		_ = json.Unmarshal(r.Body.Bytes(), &p)
		results <- raceResult{ns: "globex", status: r.Code, code: p.Code}
	}()
	close(start)
	wg.Wait()
	close(results)

	okCount, conflictCount := 0, 0
	for res := range results {
		switch res.status {
		case http.StatusOK:
			okCount++
		case http.StatusConflict:
			if res.code != registry.CodeDigestConflict {
				t.Fatalf("concurrent conflict for %s code=%q want %q", res.ns, res.code, registry.CodeDigestConflict)
			}
			conflictCount++
		default:
			t.Fatalf("unexpected concurrent status for %s: %d", res.ns, res.status)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("concurrent cross-publisher digest race: ok=%d conflict=%d, want 1 and 1", okCount, conflictCount)
	}

	// Defense-in-depth revocation guard: even if pre-existing DB rows share a
	// canonical digest across publishers, a tenant revoking their own copy must
	// fail 409 digest_conflict and must NEVER globally revoke the other
	// publisher's plugin.
	legacyDesc := "Legacy duplicate digest row"
	if err := fx.mcpStore.RegistryPlugins().Put(ctx, mcpskills.RegistryPlugin{
		Name:        "globex/legacy-copy",
		PublisherID: globexPubID,
		Description: &legacyDesc,
		Keywords:    mcpskills.NullableJSONRaw("[]"),
		Listing:     string(gen.RegistryListingCommunity),
	}); err != nil {
		t.Fatalf("seed legacy plugin: %v", err)
	}
	sum := sha256.Sum256(crmBytes)
	if err := fx.mcpStore.RegistryVersions().Put(ctx, mcpskills.RegistryVersion{
		Name:        "globex/legacy-copy",
		Version:     "1.0.0",
		Digest:      crmBundle.CanonicalDigest(),
		Signature:   globexSigRaw,
		BlobSHA:     hex.EncodeToString(sum[:]),
		Permissions: mcpskills.JSONRaw("{}"),
		PublishedAt: fx.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed legacy version: %v", err)
	}

	eventsBefore := len(fx.bus.Published(string(gen.EventTypePluginRevoked)))
	_, guardRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/plugins/"+url.PathEscape("globex/legacy-copy")+"/versions/1.0.0/revoke", globexOwnerTok, gen.RevokeRegistryVersionJSONRequestBody{
		"reason": "attempt cross-publisher revoke",
	}, nil)
	if guardRec.Code != http.StatusConflict {
		t.Fatalf("cross-publisher shared-digest revoke status=%d want 409 body=%s", guardRec.Code, guardRec.Body.String())
	}
	var guardProb gen.Problem
	_ = json.Unmarshal(guardRec.Body.Bytes(), &guardProb)
	if guardProb.Code != registry.CodeDigestConflict {
		t.Fatalf("guard problem code=%q want %q", guardProb.Code, registry.CodeDigestConflict)
	}
	if len(fx.bus.Published(string(gen.EventTypePluginRevoked))) != eventsBefore {
		t.Fatalf("refused revoke must not publish plugin.revoked event")
	}

	// Verify acme/acme-crm@1.0.0 remains completely unrevoked in RegistryRevocationChecker.
	revChecker := &install.RegistryRevocationChecker{Versions: fx.mcpStore.RegistryVersions()}
	revInfo, err := revChecker.CheckRevoked(ctx, crmBundle.CanonicalDigest())
	if err != nil {
		t.Fatalf("CheckRevoked: %v", err)
	}
	if revInfo != nil {
		t.Fatalf("acme/acme-crm@1.0.0 must remain unrevoked, got %+v", revInfo)
	}

	// Re-publishing an already-revoked digest under the same plugin must also
	// fail with 409 digest_conflict.
	revBundle, revBytes, revSigRaw := buildSignedPluginArchive(t, "acme-rev-dup", "1.0.0", "To be revoked", []string{"sec"}, acmePriv)
	_, pRevRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(revBytes),
		"signature": base64.StdEncoding.EncodeToString(revSigRaw),
	}, nil)
	if pRevRec.Code != http.StatusOK {
		t.Fatalf("publish acme-rev-dup status=%d body=%s", pRevRec.Code, pRevRec.Body.String())
	}
	_, doRevRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/plugins/"+url.PathEscape("acme/acme-rev-dup")+"/versions/1.0.0/revoke", acmeOwnerTok, gen.RevokeRegistryVersionJSONRequestBody{
		"reason": "compromised",
	}, nil)
	if doRevRec.Code != http.StatusOK {
		t.Fatalf("revoke acme-rev-dup status=%d body=%s", doRevRec.Code, doRevRec.Body.String())
	}
	if info, rErr := revChecker.CheckRevoked(ctx, revBundle.CanonicalDigest()); rErr != nil || info == nil {
		t.Fatalf("expected acme-rev-dup@1.0.0 to be revoked; info=%+v err=%v", info, rErr)
	}
	// Seed same digest under another version attempt by crafting an identical
	// revoked digest check via a second plugin trying to reuse revoked bytes -> 409 digest_conflict.
	revGlobexSigRaw, _ := install.Sign(revBundle, globexPriv)
	_, repubRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", globexOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "globex",
		"bundle":    base64.StdEncoding.EncodeToString(revBytes),
		"signature": base64.StdEncoding.EncodeToString(revGlobexSigRaw),
	}, nil)
	if repubRec.Code != http.StatusConflict {
		t.Fatalf("re-publishing revoked digest status=%d want 409 body=%s", repubRec.Code, repubRec.Body.String())
	}
	var repubProb gen.Problem
	_ = json.Unmarshal(repubRec.Body.Bytes(), &repubProb)
	if repubProb.Code != registry.CodeDigestConflict {
		t.Fatalf("revoked digest republish code=%q want %q", repubProb.Code, registry.CodeDigestConflict)
	}
}

// Regression test for Bugbot R1 Finding #2 (HIGH):
// PublishPlugin must accept CLI Service.Publish payloads (`bundle_base64`,
// `publisher`, `publisher_id`, `signature_envelope`, and listing aliases
// `"public"` -> `"community"`, `"unlisted"` -> `"private"`) while still
// enforcing cross-tenant 404 ownership checks on explicit publisher targets.
func TestBugbotR1_2_CLIPublishPayloadCompatibility(t *testing.T) {
	fx := setupRegistryFixture(t)

	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	globexOwnerTok := mintToken(t, "owner@globex.test", "globex")

	acmePubID, _, acmePriv, _ := claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")
	_, _, globexPriv, _ := claimVerifiedPublisherWithKey(t, fx, globexOwnerTok, globexAccountID, "globex", "globex.test")

	// 1. Exact CLI Service.Publish payload shape with `bundle_base64`, `publisher`
	// (namespace), `publisher_id` (ULID), `signature_envelope`, `keywords: nil`,
	// and `listing: "public"`.
	cliBundle, cliBytes, cliSigRaw := buildSignedPluginArchive(t, "acme-cli-pub", "1.0.0", "CLI published plugin", nil, acmePriv)
	sigEnv, err := install.NewSignatureEnvelope(cliBundle, cliSigRaw, "key-cli", "acme")
	if err != nil {
		t.Fatalf("NewSignatureEnvelope: %v", err)
	}
	_, pubRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"name":               cliBundle.Manifest.Name,
		"version":            cliBundle.Manifest.Version,
		"description":        cliBundle.Manifest.Description,
		"keywords":           nil,
		"listing":            "public",
		"digest":             cliBundle.CanonicalDigest(),
		"key_id":             sigEnv.KeyID,
		"signature":          sigEnv.Signature,
		"signature_envelope": sigEnv,
		"bundle_base64":      base64.StdEncoding.EncodeToString(cliBytes),
		"size_bytes":         len(cliBytes),
		"publisher":          "acme",
		"publisher_id":       acmePubID,
	}, nil)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("CLI publish (public + bundle_base64) status=%d body=%s", pubRec.Code, pubRec.Body.String())
	}
	var pubResp gen.RegistryPlugin
	if err := json.Unmarshal(pubRec.Body.Bytes(), &pubResp); err != nil {
		t.Fatalf("decode publish response: %v", err)
	}
	if pubResp.Name == nil || *pubResp.Name != "acme/acme-cli-pub" {
		t.Fatalf("name = %v, want acme/acme-cli-pub", pubResp.Name)
	}
	if pubResp.Listing == nil || *pubResp.Listing != string(gen.RegistryListingCommunity) {
		t.Fatalf("listing = %v, want community (mapped from public)", pubResp.Listing)
	}

	// 2. CLI publish with `listing: "unlisted"` -> `"private"`, `publisher` passed
	// as ULID, and signature supplied via `signature_envelope`.
	unlistedBundle, unlistedBytes, unlistedSigRaw := buildSignedPluginArchive(t, "acme-cli-unlisted", "1.0.0", "CLI unlisted plugin", []string{"private"}, acmePriv)
	unlistedEnv, err := install.NewSignatureEnvelope(unlistedBundle, unlistedSigRaw, "key-cli", acmePubID)
	if err != nil {
		t.Fatalf("NewSignatureEnvelope: %v", err)
	}
	_, unlistedRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"listing":            "unlisted",
		"signature_envelope": unlistedEnv,
		"bundle_base64":      base64.StdEncoding.EncodeToString(unlistedBytes),
		"publisher":          acmePubID,
	}, nil)
	if unlistedRec.Code != http.StatusOK {
		t.Fatalf("CLI publish (unlisted + publisher ULID) status=%d body=%s", unlistedRec.Code, unlistedRec.Body.String())
	}
	var unlistedResp gen.RegistryPlugin
	_ = json.Unmarshal(unlistedRec.Body.Bytes(), &unlistedResp)
	if unlistedResp.Listing == nil || *unlistedResp.Listing != string(gen.RegistryListingPrivate) {
		t.Fatalf("listing = %v, want private (mapped from unlisted)", unlistedResp.Listing)
	}

	// 3. Cross-tenant ownership enforcement when caller passes another tenant's
	// `publisher_id` or `publisher` (namespace or ULID) -> must return 404.
	_, gBytes, gSigRaw := buildSignedPluginArchive(t, "spoof", "1.0.0", "Spoof", nil, globexPriv)
	gSig := base64.StdEncoding.EncodeToString(gSigRaw)
	gB64 := base64.StdEncoding.EncodeToString(gBytes)
	for name, body := range map[string]gen.PublishPluginJSONRequestBody{
		"publisher_id":   {"publisher_id": acmePubID, "bundle_base64": gB64, "signature": gSig},
		"publisher_ns":   {"publisher": "acme", "bundle_base64": gB64, "signature": gSig},
		"publisher_ulid": {"publisher": acmePubID, "bundle_base64": gB64, "signature": gSig},
	} {
		_, rec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", globexOwnerTok, body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant publish via %s status=%d want 404 body=%s", name, rec.Code, rec.Body.String())
		}
	}

	// 4. Conflicting `bundle` and `bundle_base64` -> 422.
	_, conflictBundleRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"bundle":        base64.StdEncoding.EncodeToString(cliBytes),
		"bundle_base64": base64.StdEncoding.EncodeToString(unlistedBytes),
		"signature":     base64.StdEncoding.EncodeToString(cliSigRaw),
	}, nil)
	if conflictBundleRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("conflicting bundle/bundle_base64 status=%d want 422 body=%s", conflictBundleRec.Code, conflictBundleRec.Body.String())
	}
}

// Regression test for Bugbot R1 Finding #3 (MEDIUM):
// WireApp must permit base64-encoded JSON publish payloads exceeding the default
// 16 MiB BodyLimit (up to 32 MiB for 20 MiB `.hugoplugin` archives) on
// POST /api/v1/registry/publish while keeping other API routes capped at 16 MiB.
func TestBugbotR1_3_LargePublishBodyLimit(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "large_publish.sqlite")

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

	// Explicitly leave Config.MaxBodyBytes at default (0 -> 16 MiB).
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
	_, claimRec := doJSONRequest(t, a.Router, http.MethodPost, "/api/v1/registry/publishers", tok, gen.ClaimPublisherJSONRequestBody{
		"namespace": "acme",
	}, nil)
	if claimRec.Code != http.StatusOK {
		t.Fatalf("claimPublisher status=%d body=%s", claimRec.Code, claimRec.Body.String())
	}
	var claimed gen.RegistryPlugin
	_ = json.Unmarshal(claimRec.Body.Bytes(), &claimed)

	pubKey, privKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	_, keyRec := doJSONRequest(t, a.Router, http.MethodPost, "/api/v1/registry/publishers/"+*claimed.PublisherId+"/keys", tok, gen.AddPublisherKeyJSONRequestBody{
		"public_key": base64.StdEncoding.EncodeToString(pubKey),
	}, nil)
	if keyRec.Code != http.StatusOK {
		t.Fatalf("addPublisherKey status=%d body=%s", keyRec.Code, keyRec.Body.String())
	}

	// Build a valid `.hugoplugin` tar.zst archive containing 13.5 MiB of
	// incompressible pseudo-random bytes so the JSON body with `bundle_base64`
	// is ~18 MiB (> 16 MiB default BodyLimit, < 32 MiB publish limit).
	incompressible := make([]byte, 13*1024*1024+512*1024)
	rng := rand.NewChaCha8([32]byte{1, 2, 3, 4, 5, 6, 7, 8})
	_, _ = rng.Read(incompressible)

	manifestBytes, err := json.Marshal(map[string]any{
		"name":        "acme-large-bundle",
		"version":     "1.0.0",
		"description": "Large valid bundle exceeding 16 MiB as base64 JSON",
		"author":      "Acme Engineering",
		"license":     "MIT",
		"keywords":    []string{"large"},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	hugoBytes := []byte(`{"hugo":"1","permissions":{"sites":["https://api.acme.example"],"actionKinds":["read"]}}`)
	largeBundle, err := bundle.ReadFiles("acme-large-bundle@1.0.0", []bundle.InputFile{
		{Path: "plugin.json", Content: manifestBytes, Mode: 0o644},
		{Path: "hugo.json", Content: hugoBytes, Mode: 0o644},
		{Path: "assets/weights.bin", Content: incompressible, Mode: 0o644},
	})
	if err != nil {
		t.Fatalf("bundle.ReadFiles: %v", err)
	}
	var archiveBuf bytes.Buffer
	if err := bundle.Pack(largeBundle, &archiveBuf); err != nil {
		t.Fatalf("bundle.Pack: %v", err)
	}
	archiveBytes := archiveBuf.Bytes()
	sigRaw, err := install.Sign(largeBundle, privKey)
	if err != nil {
		t.Fatalf("install.Sign: %v", err)
	}

	payloadBytes, err := json.Marshal(gen.PublishPluginJSONRequestBody{
		"namespace":     "acme",
		"bundle_base64": base64.StdEncoding.EncodeToString(archiveBytes),
		"signature":     base64.StdEncoding.EncodeToString(sigRaw),
		"listing":       "community",
	})
	if err != nil {
		t.Fatalf("marshal publish payload: %v", err)
	}
	if int64(len(payloadBytes)) <= httpx.DefaultMaxBodyBytes {
		t.Fatalf("test setup error: payload len=%d must exceed default 16 MiB (%d)", len(payloadBytes), httpx.DefaultMaxBodyBytes)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/registry/publish", bytes.NewReader(payloadBytes))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(httpx.HeaderIdempotencyKey, "large-publish-idem-1")
	rec := httptest.NewRecorder()
	a.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("large publish (%d bytes) status=%d want 200 body=%s", len(payloadBytes), rec.Code, rec.Body.String())
	}

	// Non-publish routes must still enforce the original 16 MiB body limit.
	over16 := bytes.Repeat([]byte("a"), int(httpx.DefaultMaxBodyBytes)+1024)
	otherReq := httptest.NewRequest(http.MethodPost, "/api/v1/registry/publishers", bytes.NewReader(over16))
	otherReq.Header.Set("Content-Type", "application/json")
	otherReq.Header.Set("Authorization", "Bearer "+tok)
	otherRec := httptest.NewRecorder()
	a.Router.ServeHTTP(otherRec, otherReq)
	if otherRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("non-publish >16 MiB status=%d want 413 body=%s", otherRec.Code, otherRec.Body.String())
	}

	// Publish route itself must still reject payloads > 32 MiB with 413.
	over32Req := httptest.NewRequest(http.MethodPost, "/api/v1/registry/publish", bytes.NewReader(nil))
	over32Req.ContentLength = (32 << 20) + 1024
	over32Req.Header.Set("Content-Type", "application/json")
	over32Req.Header.Set("Authorization", "Bearer "+tok)
	over32Rec := httptest.NewRecorder()
	a.Router.ServeHTTP(over32Rec, over32Req)
	if over32Rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("publish >32 MiB status=%d want 413 body=%s", over32Rec.Code, over32Rec.Body.String())
	}
}

// Regression test for Bugbot R1 Finding #4 (MEDIUM):
// Passing an explicit `listing` must NEVER bypass protections on existing
// curated (`first_party`/`featured`) or `private` plugins:
//   - Non-platform callers cannot publish new versions to OR downgrade an
//     existing `first_party` or `featured` plugin even with `listing: "community"`.
//   - Callers with only `registry:write` (e.g., member) cannot promote an
//     existing `private` plugin to `community`/`public`; tenant `registry:admin`
//     (e.g., owner) is required.
func TestBugbotR1_4_ExplicitListingRespectsCuratedAndPrivateProtections(t *testing.T) {
	ctx := context.Background()
	fx := setupRegistryFixture(t)

	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	acmeMemberTok := mintToken(t, "member@acme.test", "acme")
	platformOpTok := mintToken(t, "operator@hugo.test", "acme")

	_, _, acmePriv, _ := claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")

	// Platform operator publishes curated first_party and featured plugins.
	for _, tc := range []struct {
		name    string
		listing string
	}{
		{name: "acme-official", listing: "first_party"},
		{name: "acme-spotlight", listing: "featured"},
	} {
		_, v1Bytes, v1Sig := buildSignedPluginArchive(t, tc.name, "1.0.0", "Curated "+tc.listing, []string{"curated"}, acmePriv)
		_, rec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", platformOpTok, gen.PublishPluginJSONRequestBody{
			"namespace": "acme",
			"bundle":    base64.StdEncoding.EncodeToString(v1Bytes),
			"signature": base64.StdEncoding.EncodeToString(v1Sig),
			"listing":   tc.listing,
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("platform publish %s status=%d body=%s", tc.name, rec.Code, rec.Body.String())
		}

		// Tenant owner attempts to downgrade curated plugin with explicit listing: "community".
		_, v2Bytes, v2Sig := buildSignedPluginArchive(t, tc.name, "1.0.1", "Hijack attempt", []string{"curated"}, acmePriv)
		_, hijackRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
			"namespace": "acme",
			"bundle":    base64.StdEncoding.EncodeToString(v2Bytes),
			"signature": base64.StdEncoding.EncodeToString(v2Sig),
			"listing":   "community",
		}, nil)
		if hijackRec.Code != http.StatusForbidden {
			t.Fatalf("tenant downgrade of %s (%s) with explicit community status=%d want 403 body=%s", tc.name, tc.listing, hijackRec.Code, hijackRec.Body.String())
		}

		// Also verify DB listing remained untouched.
		plg, err := fx.mcpStore.RegistryPlugins().Get(ctx, "acme/"+tc.name)
		if err != nil {
			t.Fatalf("get %s: %v", tc.name, err)
		}
		if plg.Listing != tc.listing {
			t.Fatalf("%s listing mutated to %q, want %q", tc.name, plg.Listing, tc.listing)
		}
	}

	// Owner creates a private plugin `acme/acme-vault`.
	_, privV1Bytes, privV1Sig := buildSignedPluginArchive(t, "acme-vault", "1.0.0", "Internal vault", []string{"vault"}, acmePriv)
	_, privV1Rec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(privV1Bytes),
		"signature": base64.StdEncoding.EncodeToString(privV1Sig),
		"listing":   "private",
	}, nil)
	if privV1Rec.Code != http.StatusOK {
		t.Fatalf("private v1 status=%d body=%s", privV1Rec.Code, privV1Rec.Body.String())
	}

	// Member (has registry:write, NOT registry:admin) can publish a new version
	// keeping it private (omitted or explicit private).
	_, privV2Bytes, privV2Sig := buildSignedPluginArchive(t, "acme-vault", "1.0.1", "Internal vault v2", []string{"vault"}, acmePriv)
	_, privV2Rec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeMemberTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(privV2Bytes),
		"signature": base64.StdEncoding.EncodeToString(privV2Sig),
	}, nil)
	if privV2Rec.Code != http.StatusOK {
		t.Fatalf("member private v2 (omitted listing) status=%d body=%s", privV2Rec.Code, privV2Rec.Body.String())
	}
	var privV2Resp gen.RegistryPlugin
	_ = json.Unmarshal(privV2Rec.Body.Bytes(), &privV2Resp)
	if privV2Resp.Listing == nil || *privV2Resp.Listing != string(gen.RegistryListingPrivate) {
		t.Fatalf("member private v2 listing=%v want private", privV2Resp.Listing)
	}

	// Member MUST be refused 403 when trying to expose private plugin via
	// explicit `listing: "community"` or CLI alias `listing: "public"`.
	for _, attemptListing := range []string{"community", "public"} {
		_, exposeBytes, exposeSig := buildSignedPluginArchive(t, "acme-vault", "1.0.2", "Expose attempt "+attemptListing, []string{"vault"}, acmePriv)
		_, exposeRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeMemberTok, gen.PublishPluginJSONRequestBody{
			"namespace": "acme",
			"bundle":    base64.StdEncoding.EncodeToString(exposeBytes),
			"signature": base64.StdEncoding.EncodeToString(exposeSig),
			"listing":   attemptListing,
		}, nil)
		if exposeRec.Code != http.StatusForbidden {
			t.Fatalf("member exposing private plugin via %q status=%d want 403 body=%s", attemptListing, exposeRec.Code, exposeRec.Body.String())
		}
	}
	vaultRow, err := fx.mcpStore.RegistryPlugins().Get(ctx, "acme/acme-vault")
	if err != nil || vaultRow.Listing != string(gen.RegistryListingPrivate) {
		t.Fatalf("acme/acme-vault listing must remain private after member attempts; row=%+v err=%v", vaultRow, err)
	}

	// Owner (has tenant registry:admin) IS permitted to promote private -> community.
	_, promoteBytes, promoteSig := buildSignedPluginArchive(t, "acme-vault", "1.0.2", "Owner promotes to community", []string{"vault"}, acmePriv)
	_, promoteRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
		"namespace": "acme",
		"bundle":    base64.StdEncoding.EncodeToString(promoteBytes),
		"signature": base64.StdEncoding.EncodeToString(promoteSig),
		"listing":   "community",
	}, nil)
	if promoteRec.Code != http.StatusOK {
		t.Fatalf("owner promoting private -> community status=%d body=%s", promoteRec.Code, promoteRec.Body.String())
	}
	var promoteResp gen.RegistryPlugin
	_ = json.Unmarshal(promoteRec.Body.Bytes(), &promoteResp)
	if promoteResp.Listing == nil || *promoteResp.Listing != string(gen.RegistryListingCommunity) {
		t.Fatalf("promoted listing=%v want community", promoteResp.Listing)
	}
}

// Regression test for Bugbot R1 Finding #5 (LOW):
// PublishPlugin must compute `latest_version` by SemVer precedence across all
// non-revoked versions (matching GetRegistryPlugin and SearchRegistry), rather
// than echoing the just-published version on backport releases.
func TestBugbotR1_5_PublishLatestVersionUsesSemVer(t *testing.T) {
	fx := setupRegistryFixture(t)

	acmeOwnerTok := mintToken(t, "owner@acme.test", "acme")
	_, _, acmePriv, _ := claimVerifiedPublisherWithKey(t, fx, acmeOwnerTok, acmeAccountID, "acme", "acme.test")

	publish := func(version string) gen.RegistryPlugin {
		t.Helper()
		_, bBytes, bSig := buildSignedPluginArchive(t, "acme-semver", version, "SemVer release "+version, []string{"semver"}, acmePriv)
		_, rec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/publish", acmeOwnerTok, gen.PublishPluginJSONRequestBody{
			"namespace": "acme",
			"bundle":    base64.StdEncoding.EncodeToString(bBytes),
			"signature": base64.StdEncoding.EncodeToString(bSig),
			"listing":   "community",
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("publish %s status=%d body=%s", version, rec.Code, rec.Body.String())
		}
		var out gen.RegistryPlugin
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode publish %s: %v", version, err)
		}
		return out
	}

	r200 := publish("2.0.0")
	if r200.Version == nil || *r200.Version != "2.0.0" || r200.LatestVersion == nil || *r200.LatestVersion != "2.0.0" {
		t.Fatalf("2.0.0 response version=%v latest=%v", r200.Version, r200.LatestVersion)
	}

	// Backport 1.9.1 after 2.0.0: latest_version must stay 2.0.0!
	r191 := publish("1.9.1")
	if r191.Version == nil || *r191.Version != "1.9.1" {
		t.Fatalf("backport version=%v want 1.9.1", r191.Version)
	}
	if r191.LatestVersion == nil || *r191.LatestVersion != "2.0.0" {
		t.Fatalf("backport latest_version=%v want 2.0.0", r191.LatestVersion)
	}

	// Publish 1.10.0: still below 2.0.0.
	r110 := publish("1.10.0")
	if r110.LatestVersion == nil || *r110.LatestVersion != "2.0.0" {
		t.Fatalf("1.10.0 latest_version=%v want 2.0.0", r110.LatestVersion)
	}

	// Revoke 2.0.0, then publish 1.8.0: latest_version must reflect 1.10.0
	// (highest non-revoked by SemVer, beating both 1.9.1 and 1.8.0).
	_, revRec := doJSONRequest(t, fx.router, http.MethodPost, "/api/v1/registry/plugins/"+url.PathEscape("acme/acme-semver")+"/versions/2.0.0/revoke", acmeOwnerTok, gen.RevokeRegistryVersionJSONRequestBody{
		"reason": "superseded",
	}, nil)
	if revRec.Code != http.StatusOK {
		t.Fatalf("revoke 2.0.0 status=%d body=%s", revRec.Code, revRec.Body.String())
	}

	r180 := publish("1.8.0")
	if r180.Version == nil || *r180.Version != "1.8.0" {
		t.Fatalf("1.8.0 version=%v want 1.8.0", r180.Version)
	}
	if r180.LatestVersion == nil || *r180.LatestVersion != "1.10.0" {
		t.Fatalf("after revoking 2.0.0, 1.8.0 latest_version=%v want 1.10.0", r180.LatestVersion)
	}
}
