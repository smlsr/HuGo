package provideradmin_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	"github.com/ttec-digital-humanify/ssokit/provider"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/auth/provideradmin"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID   = "01J00000000000000000000001"
	acmeAdminID   = "01J00000000000000000000002"
	acmeMemberID  = "01J00000000000000000000003"
	globexOwnerID = "01J00000000000000000000009"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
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

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, ref string) (string, error) {
	if v, ok := m[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (m mapSecrets) Put(_ context.Context, ref, value string) error {
	m[ref] = value
	return nil
}

type multiAuditRecorder struct {
	recorders []enforcer.AuditRecorder
}

func (m multiAuditRecorder) RecordAuthzRefusal(ctx context.Context, ev enforcer.RefusalAuditEvent) error {
	for _, r := range m.recorders {
		if r == nil {
			continue
		}
		if err := r.RecordAuthzRefusal(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

type testFixture struct {
	app           *app.App
	store         *corestore.Store
	providerStore *authproviders.Store
	auditChain    *approvals.AuditChain
	memAuditor    *enforcer.MemoryAuditRecorder
	enforcer      *enforcer.Enforcer
	logBuf        *syncBuffer
	logger        *slog.Logger
}

type fixtureOpts struct {
	probeClient       *http.Client
	probeTimeout      time.Duration
	allowLoopbackHTTP bool
	probeResolver     provideradmin.ProbeResolver
}

func setupCloudFixture(t *testing.T, probeClient *http.Client, probeTimeout time.Duration) *testFixture {
	t.Helper()
	return setupCloudFixtureWithOpts(t, fixtureOpts{
		probeClient:       probeClient,
		probeTimeout:      probeTimeout,
		allowLoopbackHTTP: true,
	})
}

func setupStrictCloudFixture(t *testing.T, opts fixtureOpts) *testFixture {
	t.Helper()
	opts.allowLoopbackHTTP = false
	return setupCloudFixtureWithOpts(t, opts)
}

func setupCloudFixtureWithOpts(t *testing.T, opts fixtureOpts) *testFixture {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "provideradmin_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cs.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	ownerAcmeName := "Owner Acme"
	adminAcmeName := "Admin Acme"
	memberAcmeName := "Member Acme"
	ownerGlobexName := "Owner Globex"
	for _, user := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeAdminID, Email: "admin@acme.test", DisplayName: &adminAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeMemberID, Email: "member@acme.test", DisplayName: &memberAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", DisplayName: &ownerGlobexName, AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := cs.Users().Put(ctx, user); err != nil {
			t.Fatalf("seed user %s: %v", user.Email, err)
		}
	}

	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	appStore, err := approvals.OpenGORM(cs.DB())
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	memAuditor := enforcer.NewMemoryAuditRecorder()
	combinedAuditor := multiAuditRecorder{
		recorders: []enforcer.AuditRecorder{
			enforcer.NewAuditChainAdapter(appStore.AuditChain()),
			memAuditor,
		},
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	secrets := mapSecrets{
		"env:SESSION_SIGNING_KEY":    testSigningKeyHex,
		"env:FAKE_IDP_CLIENT_SECRET": "fake-idp-secret-value-never-leak",
		"gsm:oidc-fake-secret":       "gsm-secret-value-never-leak",
	}

	// Mirror cmd/hugo-cloud/wire.go registration order: provideradmin.WireApp is
	// registered right after authproviders.WireApp and BEFORE authzenforcer.WireApp.
	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(secrets),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Logger = logger
				a.Repos.Register("core.store", cs)
				a.Repos.Register(provideradmin.RepoKeyAuditor, combinedAuditor)
				if opts.probeClient != nil {
					a.Repos.Register(provideradmin.RepoKeyProbeHTTPClient, opts.probeClient)
				}
				if opts.probeTimeout > 0 {
					a.Repos.Register(provideradmin.RepoKeyProbeTimeout, opts.probeTimeout)
				}
				if opts.allowLoopbackHTTP {
					a.Repos.Register(provideradmin.RepoKeyAllowLoopbackHTTP, true)
				}
				if opts.probeResolver != nil {
					a.Repos.Register(provideradmin.RepoKeyProbeResolver, opts.probeResolver)
				}
			},
			authproviders.WireApp,
			provideradmin.WireApp,
			enforcer.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	enf, ok := cloudApp.Enforcer.(*enforcer.Enforcer)
	if !ok || enf == nil {
		t.Fatalf("expected *enforcer.Enforcer wired onto cloudApp.Enforcer")
	}

	for _, grant := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeAdminID), "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", grant, err)
		}
	}

	rawProv, ok := cloudApp.Repos.Lookup(authproviders.RepoKeyProviderStore)
	if !ok {
		t.Fatalf("expected auth.provider_store registered on cloudApp.Repos")
	}
	provStore, ok := rawProv.(*authproviders.Store)
	if !ok {
		t.Fatalf("expected *authproviders.Store, got %T", rawProv)
	}

	return &testFixture{
		app:           cloudApp,
		store:         cs,
		providerStore: provStore,
		auditChain:    appStore.AuditChain(),
		memAuditor:    memAuditor,
		enforcer:      enf,
		logBuf:        logBuf,
		logger:        logger,
	}
}

func startFakeIDPServer(t *testing.T) (issuerURL string, hitCount *atomic.Int64) {
	t.Helper()
	root := findRepoRoot(t)
	usersPath := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")
	dir, err := idp.LoadUsersFile(usersPath)
	if err != nil {
		t.Fatalf("idp.LoadUsersFile(%s): %v", usersPath, err)
	}
	signer, err := idp.DefaultSigner()
	if err != nil {
		t.Fatalf("idp.DefaultSigner: %v", err)
	}

	var hits atomic.Int64
	var idpHandler http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		idpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	issuer := srv.URL + "/fake/idp"
	h, err := idp.NewHandler(idp.Config{
		Directory: dir,
		Signer:    signer,
		Issuer:    issuer,
		MountPath: "/fake/idp",
	})
	if err != nil {
		t.Fatalf("idp.NewHandler: %v", err)
	}
	idpHandler = h
	return issuer, &hits
}

func mintToken(t *testing.T, email, account string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    account,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

func doReq(t *testing.T, h http.Handler, method, target, token string, body any, extraHeaders map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			bodyReader = strings.NewReader(v)
		case []byte:
			bodyReader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			bodyReader = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, target, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func assertNoSecretLeak(t *testing.T, label, payload string, forbidden ...string) {
	t.Helper()
	if strings.Contains(payload, `"secret_ref"`) || strings.Contains(payload, `"client_secret"`) || strings.Contains(payload, `"account_id"`) {
		t.Errorf("%s leaked sensitive JSON key in body: %s", label, payload)
	}
	for _, needle := range forbidden {
		if needle != "" && strings.Contains(payload, needle) {
			t.Errorf("%s leaked forbidden secret substring %q", label, needle)
		}
	}
}

func assertNoSecretLeakInLogs(t *testing.T, logs string, forbidden ...string) {
	t.Helper()
	if strings.Contains(logs, `"secret_ref"`) || strings.Contains(logs, `"client_secret"`) {
		t.Errorf("structured logs leaked sensitive key in logs: %s", logs)
	}
	for _, needle := range forbidden {
		if needle != "" && strings.Contains(logs, needle) {
			t.Errorf("structured logs leaked forbidden secret substring %q", needle)
		}
	}
}

// TestAC1_ValidProviderPointsAtFakeIdPReportsDiscoveryAndJWKSReachable verifies AC-1:
// Given a valid OIDC provider record pointing at the fake IdP, when testOidcProvider
// is called, then it reports discovery and JWKS reachable, CRUD/pagination/idempotency
// work cleanly, and secret_ref / client secrets never appear in any response or log.
func TestAC1_ValidProviderPointsAtFakeIdPReportsDiscoveryAndJWKSReachable(t *testing.T) {
	fakeIssuer, hits := startFakeIDPServer(t)
	fx := setupCloudFixture(t, nil, 0)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	const (
		secretRef1 = "env:FAKE_IDP_CLIENT_SECRET"
		secretRef2 = "gsm:oidc-fake-secret"
	)

	// 1. Create provider pointing at fake IdP with write-only secret_ref.
	createRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":           "fake",
		"issuer":        fakeIssuer,
		"client_id":     "hugo-web",
		"redirect_uris": []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"secret_ref":    secretRef1,
		"enabled":       true,
	}, map[string]string{
		httpx.HeaderIdempotencyKey: "create-fake-idp-001",
	})
	if createRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/oidc-providers status = %d, want 200; body=%s", createRec.Code, createRec.Body.String())
	}
	assertNoSecretLeak(t, "create response", createRec.Body.String(), secretRef1, "FAKE_IDP_CLIENT_SECRET", acmeAccountID)

	var created gen.OidcProvider
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.Id == nil || len(*created.Id) != 26 {
		t.Fatalf("created.Id = %v, want 26-char ULID", created.Id)
	}
	if created.Idp == nil || *created.Idp != "fake" {
		t.Fatalf("created.Idp = %v, want fake", created.Idp)
	}
	if created.Issuer == nil || *created.Issuer != fakeIssuer {
		t.Fatalf("created.Issuer = %v, want %s", created.Issuer, fakeIssuer)
	}
	if created.Enabled == nil || !*created.Enabled {
		t.Fatalf("created.Enabled = %v, want true", created.Enabled)
	}

	// Idempotency replay returns identical provider ID without duplicating.
	replayRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":           "fake",
		"issuer":        fakeIssuer,
		"client_id":     "hugo-web",
		"redirect_uris": []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"secret_ref":    secretRef1,
		"enabled":       true,
	}, map[string]string{
		httpx.HeaderIdempotencyKey: "create-fake-idp-001",
	})
	if replayRec.Code != http.StatusOK {
		t.Fatalf("idempotent replay status = %d, want 200; body=%s", replayRec.Code, replayRec.Body.String())
	}
	var replayed gen.OidcProvider
	if err := json.Unmarshal(replayRec.Body.Bytes(), &replayed); err != nil {
		t.Fatalf("decode replay response: %v", err)
	}
	if replayed.Id == nil || *replayed.Id != *created.Id {
		t.Fatalf("replayed.Id = %v, want %s", replayed.Id, *created.Id)
	}

	// Reusing Idempotency-Key with a different payload returns 409 idempotency_key_reuse.
	reuseRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":       "okta",
		"issuer":    fakeIssuer,
		"client_id": "different-client",
	}, map[string]string{
		httpx.HeaderIdempotencyKey: "create-fake-idp-001",
	})
	if reuseRec.Code != http.StatusConflict {
		t.Fatalf("idempotency key reuse status = %d, want 409; body=%s", reuseRec.Code, reuseRec.Body.String())
	}

	// 2. Call testOidcProvider against the fake IdP -> discovery & JWKS reachable!
	testRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+*created.Id+":test", ownerTok, map[string]any{}, nil)
	if testRec.Code != http.StatusOK {
		t.Fatalf("POST :test status = %d, want 200; body=%s", testRec.Code, testRec.Body.String())
	}
	assertNoSecretLeak(t, "test response", testRec.Body.String(), secretRef1, "FAKE_IDP_CLIENT_SECRET", acmeAccountID)

	var probeRes gen.OidcProviderTestResult
	if err := json.Unmarshal(testRec.Body.Bytes(), &probeRes); err != nil {
		t.Fatalf("decode testOidcProvider response: %v", err)
	}
	if probeRes.Reachable == nil || !*probeRes.Reachable {
		t.Fatalf("probeRes.Reachable = %v, want true", probeRes.Reachable)
	}
	if probeRes.DiscoveryReachable == nil || !*probeRes.DiscoveryReachable {
		t.Fatalf("probeRes.DiscoveryReachable = %v, want true", probeRes.DiscoveryReachable)
	}
	if probeRes.JwksReachable == nil || !*probeRes.JwksReachable {
		t.Fatalf("probeRes.JwksReachable = %v, want true", probeRes.JwksReachable)
	}
	if probeRes.CheckedAt == nil || probeRes.CheckedAt.IsZero() {
		t.Fatalf("probeRes.CheckedAt = %v, want non-zero timestamp", probeRes.CheckedAt)
	}
	if probeRes.LatencyMs == nil || *probeRes.LatencyMs < 0 {
		t.Fatalf("probeRes.LatencyMs = %v, want >= 0", probeRes.LatencyMs)
	}
	if hits.Load() < 2 {
		t.Fatalf("expected at least 2 HTTP hits to fake IdP (discovery + JWKS), got %d", hits.Load())
	}

	// Empty request body on :test is also accepted.
	emptyTestRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+*created.Id+":test", ownerTok, nil, nil)
	if emptyTestRec.Code != http.StatusOK {
		t.Fatalf("POST :test with empty body status = %d, want 200; body=%s", emptyTestRec.Code, emptyTestRec.Body.String())
	}

	// 3. Duplicate enabled provider for the same idp fails with 409 conflict.
	dupRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":           "fake",
		"issuer":        fakeIssuer,
		"client_id":     "hugo-web-2",
		"redirect_uris": []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"enabled":       true,
	}, nil)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate enabled idp status = %d, want 409; body=%s", dupRec.Code, dupRec.Body.String())
	}

	// 4. PATCH updates secret_ref and enabled flag without ever returning secret_ref.
	patchRec := doReq(t, fx.app.Router, http.MethodPatch, "/api/v1/oidc-providers/"+*created.Id, ownerTok, map[string]any{
		"secret_ref": secretRef2,
		"enabled":    false,
	}, nil)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d, want 200; body=%s", patchRec.Code, patchRec.Body.String())
	}
	assertNoSecretLeak(t, "patch response", patchRec.Body.String(), secretRef1, secretRef2, "oidc-fake-secret", acmeAccountID)

	var patched gen.OidcProvider
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("decode patch response: %v", err)
	}
	if patched.Enabled == nil || *patched.Enabled {
		t.Fatalf("patched.Enabled = %v, want false", patched.Enabled)
	}

	// Verify secret_ref was persisted in the store even though never returned in API JSON.
	stored, err := fx.providerStore.Get(ports.WithAccount(context.Background(), acmeAccountID), *created.Id)
	if err != nil {
		t.Fatalf("providerStore.Get: %v", err)
	}
	if stored.SecretRef != secretRef2 {
		t.Fatalf("stored.SecretRef = %q, want %q", stored.SecretRef, secretRef2)
	}

	// 5. Create a second provider and verify cursor pagination + Link header.
	secondRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":           "okta",
		"issuer":        fakeIssuer,
		"client_id":     "okta-client",
		"redirect_uris": []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"enabled":       true,
	}, nil)
	if secondRec.Code != http.StatusOK {
		t.Fatalf("create second provider status = %d, want 200; body=%s", secondRec.Code, secondRec.Body.String())
	}

	page1Rec := doReq(t, fx.app.Router, http.MethodGet, "/api/v1/oidc-providers?limit=1", ownerTok, nil, nil)
	if page1Rec.Code != http.StatusOK {
		t.Fatalf("list page 1 status = %d, want 200; body=%s", page1Rec.Code, page1Rec.Body.String())
	}
	assertNoSecretLeak(t, "list page 1", page1Rec.Body.String(), secretRef1, secretRef2, acmeAccountID)
	var page1 gen.OidcProviderList
	if err := json.Unmarshal(page1Rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode list page 1: %v", err)
	}
	if len(page1.Items) != 1 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("page 1 = %+v, want 1 item and non-empty next_cursor", page1)
	}
	if link := page1Rec.Header().Get(httpx.HeaderLink); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("page 1 Link header = %q, want rel=\"next\"", link)
	}

	page2Rec := doReq(t, fx.app.Router, http.MethodGet, "/api/v1/oidc-providers?limit=1&cursor="+url.QueryEscape(*page1.NextCursor), ownerTok, nil, nil)
	if page2Rec.Code != http.StatusOK {
		t.Fatalf("list page 2 status = %d, want 200; body=%s", page2Rec.Code, page2Rec.Body.String())
	}
	var page2 gen.OidcProviderList
	if err := json.Unmarshal(page2Rec.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode list page 2: %v", err)
	}
	if len(page2.Items) != 1 || page2.NextCursor != nil {
		t.Fatalf("page 2 = %+v, want 1 item and nil next_cursor", page2)
	}
	if *page1.Items[0].Id == *page2.Items[0].Id {
		t.Fatalf("expected distinct provider IDs across pages, both returned %s", *page1.Items[0].Id)
	}

	// Structured logs must contain auth.auth_provider_api and NEVER contain secret_ref or secret values.
	logs := fx.logBuf.String()
	if !strings.Contains(logs, provideradmin.LogEvent) {
		t.Errorf("expected structured logs to contain %q", provideradmin.LogEvent)
	}
	assertNoSecretLeakInLogs(t, logs, secretRef1, secretRef2, "FAKE_IDP_CLIENT_SECRET", "oidc-fake-secret")
}

// TestAC2_UnreachableOrSlowIssuerReturns503UpstreamUnavailable verifies AC-2:
// Given an issuer URL that does not answer within the 5s probe bound (or is
// unreachable / serves broken discovery or JWKS), testOidcProvider returns
// 503 upstream_unavailable (application/problem+json), and invalid provider
// inputs return 422 validation_failed with JSON pointers without leaking secrets.
func TestAC2_UnreachableOrSlowIssuerReturns503UpstreamUnavailable(t *testing.T) {
	if provideradmin.DefaultProbeTimeout != 5*time.Second {
		t.Fatalf("DefaultProbeTimeout = %s, want 5s", provideradmin.DefaultProbeTimeout)
	}

	t.Run("timeout_bounded_returns_503_upstream_unavailable", func(t *testing.T) {
		release := make(chan struct{})
		hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		t.Cleanup(func() {
			close(release)
			hanging.Close()
		})

		const testTimeout = 150 * time.Millisecond
		fx := setupCloudFixture(t, nil, testTimeout)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		saved, err := fx.providerStore.Put(ports.WithAccount(context.Background(), acmeAccountID), provider.Provider{
			Org:          acmeAccountID,
			IDP:          "slow-idp",
			Issuer:       hanging.URL,
			ClientID:     "hugo-web",
			RedirectURIs: []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
			Enabled:      false,
		})
		if err != nil {
			t.Fatalf("seed slow provider: %v", err)
		}

		start := time.Now()
		rec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+saved.ID+":test", ownerTok, map[string]any{}, nil)
		elapsed := time.Since(start)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("hanging issuer status = %d, want 503; body=%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
			t.Fatalf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("probe took %s, expected bounded cancellation near %s", elapsed, testTimeout)
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("decode problem: %v", err)
		}
		if prob.Status != http.StatusServiceUnavailable || prob.Code != httpx.CodeUpstreamUnavailable {
			t.Fatalf("problem = %+v, want status=503 code=%s", prob, httpx.CodeUpstreamUnavailable)
		}
	})

	t.Run("unreachable_issuer_and_broken_jwks_return_503_upstream_unavailable", func(t *testing.T) {
		// 1. Closed server (immediate connection refused under default 5s timeout).
		closedSrv := httptest.NewServer(http.NewServeMux())
		closedURL := closedSrv.URL
		closedSrv.Close()

		// 2. Server with valid discovery JSON pointing to broken JWKS (HTTP 500).
		var brokenURL string
		brokenJWKS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer":                 brokenURL,
					"authorization_endpoint": brokenURL + "/authorize",
					"token_endpoint":         brokenURL + "/token",
					"jwks_uri":               brokenURL + "/jwks",
				})
			case "/jwks":
				w.WriteHeader(http.StatusInternalServerError)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		brokenURL = brokenJWKS.URL
		t.Cleanup(brokenJWKS.Close)

		fx := setupCloudFixture(t, nil, 0)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		acctCtx := ports.WithAccount(context.Background(), acmeAccountID)

		for _, tc := range []struct {
			name   string
			idp    string
			issuer string
		}{
			{"unreachable_port", "down-idp", closedURL},
			{"broken_jwks", "broken-jwks", brokenURL},
		} {
			saved, err := fx.providerStore.Put(acctCtx, provider.Provider{
				Org:          acmeAccountID,
				IDP:          tc.idp,
				Issuer:       tc.issuer,
				ClientID:     "hugo-web",
				RedirectURIs: []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
				Enabled:      false,
			})
			if err != nil {
				t.Fatalf("seed %s: %v", tc.name, err)
			}
			rec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+saved.ID+":test", ownerTok, map[string]any{}, nil)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s status = %d, want 503; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("%s decode problem: %v", tc.name, err)
			}
			if prob.Code != httpx.CodeUpstreamUnavailable {
				t.Fatalf("%s code = %q, want %q", tc.name, prob.Code, httpx.CodeUpstreamUnavailable)
			}
		}
	})

	t.Run("validation_errors_return_422_with_json_pointer_and_scrub_secrets", func(t *testing.T) {
		fx := setupCloudFixture(t, nil, 0)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		cases := []struct {
			name        string
			payload     map[string]any
			wantPointer string
			neverEcho   string
		}{
			{
				name: "invalid_idp",
				payload: map[string]any{
					"idp":       "INVALID IDP!",
					"issuer":    "https://idp.example.test",
					"client_id": "cid",
				},
				wantPointer: "/idp",
			},
			{
				name: "invalid_issuer",
				payload: map[string]any{
					"idp":       "okta",
					"issuer":    "not-a-url",
					"client_id": "cid",
				},
				wantPointer: "/issuer",
			},
			{
				name: "missing_client_id",
				payload: map[string]any{
					"idp":    "okta",
					"issuer": "https://idp.example.test",
				},
				wantPointer: "/client_id",
			},
			{
				name: "invalid_redirect_uri",
				payload: map[string]any{
					"idp":           "okta",
					"issuer":        "https://idp.example.test",
					"client_id":     "cid",
					"redirect_uris": []string{"javascript:alert(1)"},
				},
				wantPointer: "/redirect_uris",
			},
			{
				name: "raw_secret_in_secret_ref",
				payload: map[string]any{
					"idp":        "okta",
					"issuer":     "https://idp.example.test",
					"client_id":  "cid",
					"secret_ref": "sk-raw-secret-never-echo-12345",
				},
				wantPointer: "/secret_ref",
				neverEcho:   "sk-raw-secret-never-echo-12345",
			},
			{
				name: "raw_client_secret_field",
				payload: map[string]any{
					"idp":           "okta",
					"issuer":        "https://idp.example.test",
					"client_id":     "cid",
					"client_secret": "raw-client-secret-never-echo-67890",
				},
				wantPointer: "/client_secret",
				neverEcho:   "raw-client-secret-never-echo-67890",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, tc.payload, nil)
				if rec.Code != http.StatusUnprocessableEntity {
					t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
				}
				if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
					t.Fatalf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
				}
				var prob httpx.Problem
				if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
					t.Fatalf("decode problem: %v", err)
				}
				if prob.Code != httpx.CodeValidationFailed {
					t.Fatalf("code = %q, want %q", prob.Code, httpx.CodeValidationFailed)
				}
				if prob.Pointer != tc.wantPointer {
					t.Fatalf("pointer = %q, want %q (body=%s)", prob.Pointer, tc.wantPointer, rec.Body.String())
				}
				if tc.neverEcho != "" {
					if strings.Contains(rec.Body.String(), tc.neverEcho) {
						t.Fatalf("response echoed forbidden secret %q", tc.neverEcho)
					}
					if strings.Contains(fx.logBuf.String(), tc.neverEcho) {
						t.Fatalf("logs echoed forbidden secret %q", tc.neverEcho)
					}
				}
			})
		}
	})
}

// TestAC3_OpenAPISyncAndContractValidation verifies AC-3:
// All four OIDC provider admin operations are x-status: implemented with
// x-authz: {obj: oidc_provider, act: admin}, and real responses from the wired
// hugo-cloud API pass kin-openapi OpenAPI contract validation.
func TestAC3_OpenAPISyncAndContractValidation(t *testing.T) {
	doc, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	specRouter := newTestSpecRouter(doc)

	type opCheck struct {
		method string
		path   string
		opID   string
	}
	for _, want := range []opCheck{
		{http.MethodGet, "/api/v1/oidc-providers", "listOidcProviders"},
		{http.MethodPost, "/api/v1/oidc-providers", "createOidcProvider"},
		{http.MethodPatch, "/api/v1/oidc-providers/{providerId}", "updateOidcProvider"},
		{http.MethodPost, "/api/v1/oidc-providers/{providerId}:test", "testOidcProvider"},
	} {
		pi := doc.Paths.Find(want.path)
		if pi == nil {
			t.Fatalf("missing OpenAPI path %s", want.path)
		}
		op := pi.GetOperation(want.method)
		if op == nil {
			t.Fatalf("missing OpenAPI operation %s %s", want.method, want.path)
		}
		if !strings.EqualFold(op.OperationID, want.opID) {
			t.Errorf("%s %s embedded operationId = %q, want %q (case-insensitive)", want.method, want.path, op.OperationID, want.opID)
		}
		if status, _ := op.Extensions["x-status"].(string); status != "implemented" {
			t.Errorf("%s %s x-status = %v, want implemented", want.method, want.path, op.Extensions["x-status"])
		}
		if ticket, _ := op.Extensions["x-ticket"].(string); ticket != "AUTH-PROVIDER-API" {
			t.Errorf("%s %s x-ticket = %v, want AUTH-PROVIDER-API", want.method, want.path, op.Extensions["x-ticket"])
		}
		entry, ok := gen.LookupRouteAuthz(want.method, want.path)
		if !ok || entry.OperationID != want.opID || entry.Obj != provideradmin.AuthzObj || entry.Act != provideradmin.AuthzAct {
			t.Errorf("LookupRouteAuthz(%s, %s) = (%+v, %v), want op=%s obj=%s act=%s", want.method, want.path, entry, ok, want.opID, provideradmin.AuthzObj, provideradmin.AuthzAct)
		}
	}

	fakeIssuer, _ := startFakeIDPServer(t)
	fx := setupCloudFixture(t, nil, 0)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	memberTok := mintToken(t, "member@acme.test", "acme")

	validateResp := func(name, method, target, token string, body any, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var rawBody []byte
		if body != nil {
			var err error
			rawBody, err = json.Marshal(body)
			if err != nil {
				t.Fatalf("%s marshal body: %v", name, err)
			}
		}
		req := httptest.NewRequest(method, target, bytes.NewReader(rawBody))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		fx.app.Router.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("%s: status = %d, want %d; body=%s", name, rec.Code, wantStatus, rec.Body.String())
		}

		// Validate response against bundled OpenAPI spec via kin-openapi.
		valReq := httptest.NewRequest(method, target, bytes.NewReader(rawBody))
		if body != nil {
			valReq.Header.Set("Content-Type", "application/json")
		}
		route, pathParams, err := specRouter.FindRoute(valReq)
		if err != nil {
			t.Fatalf("%s FindRoute: %v", name, err)
		}
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: &openapi3filter.RequestValidationInput{
				Request:    valReq,
				PathParams: pathParams,
				Route:      route,
				Options: &openapi3filter.Options{
					AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
				},
			},
			Status: rec.Code,
			Header: rec.Header(),
			Body:   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
			t.Fatalf("%s OpenAPI response validation failed: %v\nbody=%s", name, err, rec.Body.String())
		}
		return rec
	}

	validateResp("list_empty_200", http.MethodGet, "/api/v1/oidc-providers", ownerTok, nil, http.StatusOK)
	validateResp("list_unauth_401", http.MethodGet, "/api/v1/oidc-providers", "", nil, http.StatusUnauthorized)
	validateResp("list_member_403", http.MethodGet, "/api/v1/oidc-providers", memberTok, nil, http.StatusForbidden)

	createRec := validateResp("create_200", http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":           "fake",
		"issuer":        fakeIssuer,
		"client_id":     "hugo-web",
		"redirect_uris": []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"secret_ref":    "env:FAKE_IDP_CLIENT_SECRET",
		"enabled":       true,
	}, http.StatusOK)
	var created gen.OidcProvider
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)

	validateResp("create_invalid_422", http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":    "bad idp",
		"issuer": "not-a-url",
	}, http.StatusUnprocessableEntity)
	validateResp("patch_200", http.MethodPatch, "/api/v1/oidc-providers/"+*created.Id, ownerTok, map[string]any{
		"enabled": true,
	}, http.StatusOK)
	validateResp("patch_missing_404", http.MethodPatch, "/api/v1/oidc-providers/01J00000000000000000000099", ownerTok, map[string]any{
		"enabled": false,
	}, http.StatusNotFound)
	validateResp("test_200", http.MethodPost, "/api/v1/oidc-providers/"+*created.Id+":test", ownerTok, map[string]any{}, http.StatusOK)
}

// TestAC4_CasbinAllowSeededOwnerAndAdminAcme verifies AC-4:
// Seeded owner@acme.test (and admin@acme.test) performing admin on oidc_provider
// in acme is allowed by Casbin and receives 2xx responses across all four routes.
func TestAC4_CasbinAllowSeededOwnerAndAdminAcme(t *testing.T) {
	fakeIssuer, _ := startFakeIDPServer(t)
	fx := setupCloudFixture(t, nil, 0)

	for _, email := range []string{"owner@acme.test", "admin@acme.test"} {
		t.Run(email, func(t *testing.T) {
			tok := mintToken(t, email, "acme")

			listRec := doReq(t, fx.app.Router, http.MethodGet, "/api/v1/oidc-providers", tok, nil, nil)
			if listRec.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/oidc-providers status = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
			}

			idpSlug := "fake-" + strings.Split(email, "@")[0]
			createRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", tok, map[string]any{
				"idp":           idpSlug,
				"issuer":        fakeIssuer,
				"client_id":     "hugo-web",
				"redirect_uris": []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
				"enabled":       true,
			}, nil)
			if createRec.Code != http.StatusOK {
				t.Fatalf("POST /api/v1/oidc-providers status = %d, want 200; body=%s", createRec.Code, createRec.Body.String())
			}
			var created gen.OidcProvider
			if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
				t.Fatalf("decode created: %v", err)
			}

			patchRec := doReq(t, fx.app.Router, http.MethodPatch, "/api/v1/oidc-providers/"+*created.Id, tok, map[string]any{
				"enabled": false,
			}, nil)
			if patchRec.Code != http.StatusOK {
				t.Fatalf("PATCH status = %d, want 200; body=%s", patchRec.Code, patchRec.Body.String())
			}

			testRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+*created.Id+":test", tok, map[string]any{}, nil)
			if testRec.Code != http.StatusOK {
				t.Fatalf("POST :test status = %d, want 200; body=%s", testRec.Code, testRec.Body.String())
			}
		})
	}
}

// TestAC5_CasbinDenyMember403AndCrossTenantGlobex404WithEmailFreeAudit verifies AC-5:
//   - Seeded member@acme.test receives 403 forbidden across all 4 endpoints (both
//     through enforcer.Middleware and direct Handler enforcement).
//   - Seeded owner@globex.test addressing an acme provider receives 404 not_found
//     (no existence leak, never probes acme's issuer) and records an email-free
//     refusal audit row.
//   - NewHandler and WireApp fail closed when !LocalMode && Enforcer == nil.
func TestAC5_CasbinDenyMember403AndCrossTenantGlobex404WithEmailFreeAudit(t *testing.T) {
	fakeIssuer, hits := startFakeIDPServer(t)
	fx := setupCloudFixture(t, nil, 0)

	ownerAcmeTok := mintToken(t, "owner@acme.test", "acme")
	memberAcmeTok := mintToken(t, "member@acme.test", "acme")
	ownerGlobexTok := mintToken(t, "owner@globex.test", "globex")

	// Seed an acme provider as owner@acme.test.
	createRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerAcmeTok, map[string]any{
		"idp":           "acme-sso",
		"issuer":        fakeIssuer,
		"client_id":     "acme-client",
		"redirect_uris": []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"secret_ref":    "env:FAKE_IDP_CLIENT_SECRET",
		"enabled":       true,
	}, nil)
	if createRec.Code != http.StatusOK {
		t.Fatalf("seed acme provider failed: status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	var acmeProvider gen.OidcProvider
	_ = json.Unmarshal(createRec.Body.Bytes(), &acmeProvider)
	acmeProviderID := *acmeProvider.Id
	hitsBeforeCrossTenant := hits.Load()

	// 1. member@acme.test receives 403 application/problem+json forbidden on all 4 routes.
	memberCalls := []struct {
		method string
		target string
		body   any
	}{
		{http.MethodGet, "/api/v1/oidc-providers", nil},
		{http.MethodPost, "/api/v1/oidc-providers", map[string]any{"idp": "okta", "issuer": fakeIssuer, "client_id": "x"}},
		{http.MethodPatch, "/api/v1/oidc-providers/" + acmeProviderID, map[string]any{"enabled": false}},
		{http.MethodPost, "/api/v1/oidc-providers/" + acmeProviderID + ":test", map[string]any{}},
	}
	for _, tc := range memberCalls {
		rec := doReq(t, fx.app.Router, tc.method, tc.target, memberAcmeTok, tc.body, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("member %s %s status = %d, want 403; body=%s", tc.method, tc.target, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
			t.Fatalf("member %s %s Content-Type = %q, want %s", tc.method, tc.target, ct, httpx.ContentTypeProblemJSON)
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("decode member problem: %v", err)
		}
		if prob.Code != httpx.CodeForbidden {
			t.Fatalf("member %s %s code = %q, want %q", tc.method, tc.target, prob.Code, httpx.CodeForbidden)
		}
	}

	// Direct Handler invocation (bypassing enforcer.Middleware) still denies member@acme.test via Casbin.
	directMemAudit := enforcer.NewMemoryAuditRecorder()
	directHandler, err := provideradmin.NewHandler(provideradmin.Config{
		Store:    fx.providerStore,
		Enforcer: fx.enforcer,
		Auditor:  directMemAudit,
		Logger:   fx.logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	directReq := httptest.NewRequest(http.MethodGet, "/api/v1/oidc-providers", nil)
	directReq = directReq.WithContext(enforcer.WithPrincipal(directReq.Context(), enforcer.Principal{
		Subject:     enforcer.SubjectForUser(acmeMemberID),
		UserID:      acmeMemberID,
		Email:       "member@acme.test",
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}))
	directRec := httptest.NewRecorder()
	directHandler.ListOidcProviders(directRec, directReq, gen.ListOidcProvidersParams{})
	if directRec.Code != http.StatusForbidden {
		t.Fatalf("direct handler member status = %d, want 403; body=%s", directRec.Code, directRec.Body.String())
	}
	if len(directMemAudit.Events()) != 1 {
		t.Fatalf("expected 1 direct refusal audit event, got %d", len(directMemAudit.Events()))
	}
	if strings.Contains(directMemAudit.Events()[0].Actor, "@") {
		t.Fatalf("direct refusal audit leaked email in actor: %q", directMemAudit.Events()[0].Actor)
	}

	// 2. owner@globex.test cannot list acme's providers.
	globexList := doReq(t, fx.app.Router, http.MethodGet, "/api/v1/oidc-providers", ownerGlobexTok, nil, nil)
	if globexList.Code != http.StatusOK {
		t.Fatalf("globex list status = %d, want 200; body=%s", globexList.Code, globexList.Body.String())
	}
	var gl gen.OidcProviderList
	_ = json.Unmarshal(globexList.Body.Bytes(), &gl)
	if len(gl.Items) != 0 {
		t.Fatalf("globex list leaked %d provider(s) from acme", len(gl.Items))
	}

	// 3. owner@globex.test PATCH and :test on acme's providerId -> 404 not_found + email-free refusal audit.
	auditBefore := len(fx.memAuditor.Events())

	globexPatch := doReq(t, fx.app.Router, http.MethodPatch, "/api/v1/oidc-providers/"+acmeProviderID, ownerGlobexTok, map[string]any{
		"enabled": false,
	}, nil)
	if globexPatch.Code != http.StatusNotFound {
		t.Fatalf("globex PATCH acme provider status = %d, want 404; body=%s", globexPatch.Code, globexPatch.Body.String())
	}
	var pPatch httpx.Problem
	_ = json.Unmarshal(globexPatch.Body.Bytes(), &pPatch)
	if pPatch.Code != httpx.CodeNotFound {
		t.Fatalf("globex PATCH code = %q, want %q", pPatch.Code, httpx.CodeNotFound)
	}

	globexTest := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+acmeProviderID+":test", ownerGlobexTok, map[string]any{}, nil)
	if globexTest.Code != http.StatusNotFound {
		t.Fatalf("globex :test acme provider status = %d, want 404; body=%s", globexTest.Code, globexTest.Body.String())
	}
	var pTest httpx.Problem
	_ = json.Unmarshal(globexTest.Body.Bytes(), &pTest)
	if pTest.Code != httpx.CodeNotFound {
		t.Fatalf("globex :test code = %q, want %q", pTest.Code, httpx.CodeNotFound)
	}

	// Cross-tenant :test must NEVER probe acme's issuer URL.
	if hits.Load() != hitsBeforeCrossTenant {
		t.Fatalf("cross-tenant :test probed acme issuer (%d hits -> %d hits)", hitsBeforeCrossTenant, hits.Load())
	}

	// Cross-tenant response body must match nonexistent ID response (zero existence leak).
	missingPatch := doReq(t, fx.app.Router, http.MethodPatch, "/api/v1/oidc-providers/01J00000000000000000000099", ownerGlobexTok, map[string]any{
		"enabled": false,
	}, nil)
	var pMissing httpx.Problem
	_ = json.Unmarshal(missingPatch.Body.Bytes(), &pMissing)
	if pPatch.Code != pMissing.Code || pPatch.Detail != pMissing.Detail || pPatch.Status != pMissing.Status {
		t.Fatalf("cross-tenant 404 differed from missing 404: cross=%+v missing=%+v", pPatch, pMissing)
	}

	// Verify email-free, target-name-free refusal audit rows recorded in memory AND audit_events chain.
	events := fx.memAuditor.Events()[auditBefore:]
	if len(events) < 2 {
		t.Fatalf("expected >= 2 cross-tenant refusal audit events, got %d", len(events))
	}
	for _, ev := range events {
		if ev.Status != http.StatusNotFound || ev.Obj != provideradmin.AuthzObj || ev.Act != provideradmin.AuthzAct {
			t.Errorf("unexpected cross-tenant refusal audit event: %+v", ev)
		}
		if strings.Contains(ev.Actor, "@") || strings.Contains(ev.Target, acmeProviderID) || strings.Contains(ev.Target, "acme") {
			t.Errorf("refusal audit leaked email or target identity: %+v", ev)
		}
	}

	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	if err := fx.auditChain.Verify(globexCtx, globexAccountID); err != nil {
		t.Fatalf("auditChain.Verify(globex): %v", err)
	}
	var chainRows []approvals.AuditEvent
	if err := fx.store.DB().Table("audit_events").Where("account_id = ?", globexAccountID).Order("id ASC").Find(&chainRows).Error; err != nil {
		t.Fatalf("query audit_events(globex): %v", err)
	}
	if len(chainRows) < 2 {
		t.Fatalf("expected >= 2 hash-chained refusal audit rows in globex audit_events, got %d", len(chainRows))
	}
	for _, row := range chainRows {
		if strings.Contains(row.Actor, "@") {
			t.Errorf("audit_events row leaked email in actor: %q", row.Actor)
		}
		if row.Target != nil && (strings.Contains(*row.Target, acmeProviderID) || strings.Contains(*row.Target, "acme")) {
			t.Errorf("audit_events row leaked target identity: %q", *row.Target)
		}
	}

	// Structured logs must NEVER contain refused caller emails.
	logs := fx.logBuf.String()
	for _, forbiddenEmail := range []string{"member@acme.test", "owner@globex.test"} {
		if strings.Contains(logs, forbiddenEmail) {
			t.Errorf("structured logs leaked refused email %q", forbiddenEmail)
		}
	}

	// 4. Fail-closed verification: NewHandler and WireApp MUST fail closed if !LocalMode && Enforcer == nil.
	t.Run("fail_closed_without_enforcer", func(t *testing.T) {
		if _, err := provideradmin.NewHandler(provideradmin.Config{
			Store:     fx.providerStore,
			LocalMode: false,
			Enforcer:  nil,
		}); err == nil {
			t.Fatalf("NewHandler(!LocalMode, nil Enforcer) = nil error, want fail-closed error")
		}

		// WireApp without authzenforcer.WireApp (a.Enforcer == nil) fails closed on every request.
		unwiredApp, err := app.New(context.Background(), app.Config{
			Role:    app.RoleAPI,
			Env:     "prod",
			BaseURL: "https://hugo.localtest.me",
		},
			app.WithSecrets(mapSecrets{}),
			app.WithRegistrations(
				func(a *app.App) {
					a.Repos.Register("core.store", fx.store)
				},
				authproviders.WireApp,
				provideradmin.WireApp,
				// Intentionally omit authzenforcer.WireApp so a.Enforcer == nil.
			),
		)
		if err != nil {
			t.Fatalf("app.New(unwired enforcer): %v", err)
		}
		t.Cleanup(func() { _ = unwiredApp.Close(context.Background()) })

		for _, tc := range []struct {
			method string
			target string
			body   any
		}{
			{http.MethodGet, "/api/v1/oidc-providers", nil},
			{http.MethodPost, "/api/v1/oidc-providers", map[string]any{"idp": "okta", "issuer": fakeIssuer, "client_id": "x"}},
			{http.MethodPatch, "/api/v1/oidc-providers/" + acmeProviderID, map[string]any{"enabled": false}},
			{http.MethodPost, "/api/v1/oidc-providers/" + acmeProviderID + ":test", map[string]any{}},
		} {
			rec := doReq(t, unwiredApp.Router, tc.method, tc.target, ownerAcmeTok, tc.body, nil)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("fail-closed WireApp %s %s status = %d, want 503; body=%s", tc.method, tc.target, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("fail-closed WireApp Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
			}
		}
	})
}

// TestAC6_VerifySeededPersonaThroughIngressProxy verifies AC-6 (Verify AC):
// Mints a token via `hugo dev token --user owner@acme.test`, calls
// GET/POST/:test on /api/v1/oidc-providers through a TLS ingress reverse proxy
// fronting hugo-cloud API, and confirms documented 2xx bodies + persisted side effect.
func TestAC6_VerifySeededPersonaThroughIngressProxy(t *testing.T) {
	fakeIssuer, _ := startFakeIDPServer(t)
	fx := setupCloudFixture(t, nil, 0)

	// Mint token using the real `hugo dev token` CLI entrypoint.
	var stdout, stderr bytes.Buffer
	code := dev.RunToken(
		context.Background(),
		[]string{"--user", "owner@acme.test", "--account", "acme"},
		&stdout,
		&stderr,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testSigningKeyHex,
		},
	)
	if code != 0 {
		t.Fatalf("hugo dev token failed (exit %d): %s", code, stderr.String())
	}
	token := strings.TrimSpace(stdout.String())
	if token == "" {
		t.Fatalf("hugo dev token returned empty token")
	}

	// Stand up hugo-cloud API behind a TLS ingress reverse proxy (modeling https://hugo.localtest.me).
	backend := httptest.NewServer(fx.app.Router)
	t.Cleanup(backend.Close)
	backendURL, _ := url.Parse(backend.URL)

	ingress := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(backendURL))
	t.Cleanup(ingress.Close)

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // hermetic httptest TLS ingress
		},
	}

	// 1. GET /api/v1/oidc-providers through ingress -> 200 {"items":[]}
	getReq, _ := http.NewRequest(http.MethodGet, ingress.URL+"/api/v1/oidc-providers", nil)
	getReq.Header.Set("Authorization", "Bearer "+token)
	getResp, err := client.Do(getReq)
	if err != nil {
		t.Fatalf("ingress GET /api/v1/oidc-providers: %v", err)
	}
	getBody, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("ingress GET status = %d, want 200; body=%s", getResp.StatusCode, string(getBody))
	}
	if getResp.Header.Get("X-Hugo-Version") == "" || getResp.Header.Get("X-Hugo-Commit") == "" {
		t.Fatalf("missing version headers on ingress GET response: %v", getResp.Header)
	}

	// 2. POST /api/v1/oidc-providers through ingress -> 200 created provider (side effect).
	createPayload, _ := json.Marshal(map[string]any{
		"idp":           "fake",
		"issuer":        fakeIssuer,
		"client_id":     "hugo-web",
		"redirect_uris": []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"secret_ref":    "env:FAKE_IDP_CLIENT_SECRET",
		"enabled":       true,
	})
	postReq, _ := http.NewRequest(http.MethodPost, ingress.URL+"/api/v1/oidc-providers", bytes.NewReader(createPayload))
	postReq.Header.Set("Authorization", "Bearer "+token)
	postReq.Header.Set("Content-Type", "application/json")
	postResp, err := client.Do(postReq)
	if err != nil {
		t.Fatalf("ingress POST /api/v1/oidc-providers: %v", err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("ingress POST status = %d, want 200; body=%s", postResp.StatusCode, string(postBody))
	}
	assertNoSecretLeak(t, "ingress create response", string(postBody), "FAKE_IDP_CLIENT_SECRET", acmeAccountID)

	var created gen.OidcProvider
	if err := json.Unmarshal(postBody, &created); err != nil || created.Id == nil {
		t.Fatalf("decode ingress created provider: err=%v body=%s", err, string(postBody))
	}

	// 3. Re-read GET /api/v1/oidc-providers through ingress to confirm side effect persisted.
	getReq2, _ := http.NewRequest(http.MethodGet, ingress.URL+"/api/v1/oidc-providers", nil)
	getReq2.Header.Set("Authorization", "Bearer "+token)
	getResp2, err := client.Do(getReq2)
	if err != nil {
		t.Fatalf("ingress GET 2: %v", err)
	}
	getBody2, _ := io.ReadAll(getResp2.Body)
	_ = getResp2.Body.Close()
	var list gen.OidcProviderList
	if err := json.Unmarshal(getBody2, &list); err != nil {
		t.Fatalf("decode ingress list: %v", err)
	}
	if len(list.Items) != 1 || *list.Items[0].Id != *created.Id {
		t.Fatalf("persisted list = %+v, want 1 item with id=%s", list.Items, *created.Id)
	}

	// 4. POST /api/v1/oidc-providers/{id}:test through ingress -> 200 reachable=true.
	testReq, _ := http.NewRequest(http.MethodPost, ingress.URL+"/api/v1/oidc-providers/"+*created.Id+":test", strings.NewReader("{}"))
	testReq.Header.Set("Authorization", "Bearer "+token)
	testReq.Header.Set("Content-Type", "application/json")
	testResp, err := client.Do(testReq)
	if err != nil {
		t.Fatalf("ingress POST :test: %v", err)
	}
	testBody, _ := io.ReadAll(testResp.Body)
	_ = testResp.Body.Close()
	if testResp.StatusCode != http.StatusOK {
		t.Fatalf("ingress POST :test status = %d, want 200; body=%s", testResp.StatusCode, string(testBody))
	}
	var probe gen.OidcProviderTestResult
	if err := json.Unmarshal(testBody, &probe); err != nil {
		t.Fatalf("decode ingress probe: %v", err)
	}
	if probe.Reachable == nil || !*probe.Reachable || probe.DiscoveryReachable == nil || !*probe.DiscoveryReachable || probe.JwksReachable == nil || !*probe.JwksReachable {
		t.Fatalf("ingress probe = %+v, want reachable/discovery_reachable/jwks_reachable all true", probe)
	}
}

// TestAC7_CleanCheckoutAndNFR1Compliance verifies AC-7 and NFR-1:
// Zero forbidden telemetry SDKs, zero hand-written role checks (`if role ==`),
// zero direct OIDC/OAuth2 imports outside ssokit, LocalMode test opt-in works,
// and cmd/hugo-cloud/wire.go wires provideradmin.WireApp adjacent to authproviders.WireApp.
func TestAC7_CleanCheckoutAndNFR1Compliance(t *testing.T) {
	root := findRepoRoot(t)

	// 1. Static NFR-1 scan across all non-test Go files in internal/auth/provideradmin/.
	pkgDir := filepath.Join(root, "internal", "auth", "provideradmin")
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", pkgDir, err)
	}
	forbidden := []string{
		"gopkg.in/DataDog",
		"github.com/DataDog",
		"github.com/prometheus/client_golang",
		"statsd",
		"github.com/coreos/go-oidc",
		"golang.org/x/oauth2",
		"if role ==",
		`role == "owner"`,
		`role == "admin"`,
		`role == "member"`,
		`role == "viewer"`,
		`role == "approver"`,
		`role == "operator"`,
	}
	checked := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		checked++
		raw, err := os.ReadFile(filepath.Join(pkgDir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		src := string(raw)
		for _, bad := range forbidden {
			if strings.Contains(src, bad) {
				t.Errorf("%s contains forbidden pattern %q", e.Name(), bad)
			}
		}
	}
	if checked == 0 {
		t.Fatalf("expected at least 1 non-test Go file in internal/auth/provideradmin")
	}

	// 2. Verify cmd/hugo-cloud/wire.go registers provideradmin.WireApp right after authproviders.WireApp.
	wireBytes, err := os.ReadFile(filepath.Join(root, "cmd", "hugo-cloud", "wire.go"))
	if err != nil {
		t.Fatalf("read cmd/hugo-cloud/wire.go: %v", err)
	}
	wireSrc := string(wireBytes)
	if !strings.Contains(wireSrc, "register(authproviders.WireApp)\n\tregister(provideradmin.WireApp)") {
		t.Errorf("expected register(provideradmin.WireApp) immediately after register(authproviders.WireApp) in cmd/hugo-cloud/wire.go")
	}

	// 3. Explicit LocalMode=true allows construction without Enforcer for isolated local/unit tests.
	memStore := &inMemoryProviderStore{}
	localHandler, err := provideradmin.NewHandler(provideradmin.Config{
		Store:     memStore,
		LocalMode: true,
	})
	if err != nil {
		t.Fatalf("NewHandler(LocalMode=true): %v", err)
	}
	srv := provideradmin.WrapServer(nil, localHandler)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/oidc-providers", nil)
	req = req.WithContext(ports.WithAccount(req.Context(), acmeAccountID))
	rec := httptest.NewRecorder()
	srv.ListOidcProviders(rec, req, gen.ListOidcProvidersParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("LocalMode ListOidcProviders status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

type inMemoryProviderStore struct {
	mu    sync.Mutex
	items map[string]provider.Provider
}

func (s *inMemoryProviderStore) List(ctx context.Context) ([]provider.Provider, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]provider.Provider, 0)
	for _, item := range s.items {
		if item.Org == acct {
			out = append(out, item)
		}
	}
	return out, nil
}

func (s *inMemoryProviderStore) Get(ctx context.Context, id string) (provider.Provider, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return provider.Provider{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[id]
	if !ok || item.Org != acct {
		return provider.Provider{}, provider.ErrNotFound
	}
	return item, nil
}

func (s *inMemoryProviderStore) Put(ctx context.Context, p provider.Provider) (provider.Provider, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return provider.Provider{}, err
	}
	p.Org = acct
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = make(map[string]provider.Provider)
	}
	s.items[p.ID] = p
	return p, nil
}

func (s *inMemoryProviderStore) EnabledByIDP(ctx context.Context, idpName string) (provider.Provider, error) {
	acct, _ := ports.AccountFromContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.items {
		if item.IDP == idpName && item.Enabled && (acct == "" || item.Org == acct) {
			return item, nil
		}
	}
	return provider.Provider{}, provider.ErrNotFound
}

func findRepoRoot(t testing.TB) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", wd)
		}
		dir = parent
	}
}

type testSpecRouteEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type testSpecRouter struct {
	doc       *openapi3.T
	mux       *chi.Mux
	byPattern map[string]testSpecRouteEntry
}

func newTestSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]testSpecRouteEntry)
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for pathTemplate, pathItem := range doc.Paths.Map() {
		if pathItem == nil {
			continue
		}
		for method, op := range pathItem.Operations() {
			if op == nil {
				continue
			}
			m := strings.ToUpper(method)
			mux.Method(m, pathTemplate, noop)
			byPattern[m+" "+pathTemplate] = testSpecRouteEntry{
				pathTemplate: pathTemplate,
				pathItem:     pathItem,
				method:       m,
				operation:    op,
			}
		}
	}
	return &testSpecRouter{doc: doc, mux: mux, byPattern: byPattern}
}

func (r *testSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	method := strings.ToUpper(req.Method)
	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	entry, ok := r.byPattern[method+" "+rctx.RoutePattern()]
	if !ok {
		return nil, nil, routers.ErrPathNotFound
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		if i < len(rctx.URLParams.Values) {
			params[k] = rctx.URLParams.Values[i]
		}
	}
	return &routers.Route{
		Spec:      r.doc,
		Path:      entry.pathTemplate,
		PathItem:  entry.pathItem,
		Method:    entry.method,
		Operation: entry.operation,
	}, params, nil
}

type staticProbeResolver struct {
	mu      sync.Mutex
	records map[string][]netip.Addr
	calls   []string
}

func (r *staticProbeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, host)
	if addrs, ok := r.records[strings.ToLower(strings.TrimSuffix(host, "."))]; ok {
		return append([]netip.Addr(nil), addrs...), nil
	}
	return nil, context.DeadlineExceeded
}

func TestBugbotR1_HTTPSAndSSRFProbeGuards(t *testing.T) {
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	t.Run("default_strict_rejects_http_issuer_and_redirect_uris_including_loopback", func(t *testing.T) {
		fx := setupStrictCloudFixture(t, fixtureOpts{})

		for _, tc := range []struct {
			name        string
			payload     map[string]any
			wantPointer string
		}{
			{
				name: "http_public_issuer",
				payload: map[string]any{
					"idp":           "okta",
					"issuer":        "http://idp.example.com",
					"client_id":     "cid",
					"redirect_uris": []string{"https://hugo.localtest.me/auth/callback"},
				},
				wantPointer: "/issuer",
			},
			{
				name: "http_loopback_ip_issuer_blocked_without_opt_in",
				payload: map[string]any{
					"idp":           "fake",
					"issuer":        "http://127.0.0.1:9999",
					"client_id":     "cid",
					"redirect_uris": []string{"https://hugo.localtest.me/auth/callback"},
				},
				wantPointer: "/issuer",
			},
			{
				name: "http_localhost_issuer_blocked_without_opt_in",
				payload: map[string]any{
					"idp":           "fake",
					"issuer":        "http://localhost:9999",
					"client_id":     "cid",
					"redirect_uris": []string{"https://hugo.localtest.me/auth/callback"},
				},
				wantPointer: "/issuer",
			},
			{
				name: "http_redirect_uri_blocked_without_opt_in",
				payload: map[string]any{
					"idp":           "okta",
					"issuer":        "https://idp.example.com",
					"client_id":     "cid",
					"redirect_uris": []string{"https://hugo.localtest.me/cb", "http://127.0.0.1:9999/cb"},
				},
				wantPointer: "/redirect_uris/1",
			},
			{
				name: "http_public_redirect_uri_blocked",
				payload: map[string]any{
					"idp":           "okta",
					"issuer":        "https://idp.example.com",
					"client_id":     "cid",
					"redirect_uris": []string{"http://app.example.com/cb"},
				},
				wantPointer: "/redirect_uris/0",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, tc.payload, nil)
				if rec.Code != http.StatusUnprocessableEntity {
					t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
				}
				var prob httpx.Problem
				if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
					t.Fatalf("decode problem: %v", err)
				}
				if prob.Code != httpx.CodeValidationFailed || prob.Pointer != tc.wantPointer {
					t.Fatalf("problem = %+v, want code=%q pointer=%q", prob, httpx.CodeValidationFailed, tc.wantPointer)
				}
			})
		}
	})

	t.Run("default_strict_blocks_loopback_private_metadata_cgnat_multicast_unspecified_and_dns_rebind", func(t *testing.T) {
		var loopbackHits atomic.Int32
		tlsLoopback := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			loopbackHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer tlsLoopback.Close()

		resolver := &staticProbeResolver{
			records: map[string][]netip.Addr{
				"imds.rebind.example":    {netip.MustParseAddr("169.254.169.254")},
				"private.rebind.example": {netip.MustParseAddr("10.0.0.5")},
				"cgnat.rebind.example":   {netip.MustParseAddr("100.64.0.10")},
				"loop.rebind.example":    {netip.MustParseAddr("127.0.0.1")},
				"split.rebind.example":   {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("169.254.169.254")},
			},
		}
		fx := setupStrictCloudFixture(t, fixtureOpts{
			probeClient:   tlsLoopback.Client(),
			probeTimeout:  1500 * time.Millisecond,
			probeResolver: resolver,
		})

		blockedIssuers := []string{
			tlsLoopback.URL,
			"https://169.254.169.254",
			"https://10.0.0.1",
			"https://172.16.0.1",
			"https://192.168.1.1",
			"https://100.64.0.1",
			"https://[::ffff:169.254.169.254]",
			"https://0.0.0.0",
			"https://224.0.0.1",
			"https://metadata.google.internal",
			"https://2852039166",
			"https://0xa9fea9fe",
			"https://imds.rebind.example",
			"https://private.rebind.example",
			"https://cgnat.rebind.example",
			"https://loop.rebind.example",
			"https://split.rebind.example",
		}

		for i, iss := range blockedIssuers {
			rec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
				"idp":           "ssrf-" + string(rune('a'+i)),
				"issuer":        iss,
				"client_id":     "cid-ssrf",
				"redirect_uris": []string{"https://hugo.localtest.me/auth/callback"},
				"enabled":       false,
			}, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("create(%s) status = %d, want 200; body=%s", iss, rec.Code, rec.Body.String())
			}
			var created gen.OidcProvider
			if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
				t.Fatalf("decode created: %v", err)
			}

			probeRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+*created.Id+":test", ownerTok, map[string]any{}, nil)
			if probeRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("test(%s) status = %d, want 503 upstream_unavailable; body=%s", iss, probeRec.Code, probeRec.Body.String())
			}
			var prob httpx.Problem
			if err := json.Unmarshal(probeRec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if prob.Code != httpx.CodeUpstreamUnavailable {
				t.Fatalf("test(%s) code = %q, want %q", iss, prob.Code, httpx.CodeUpstreamUnavailable)
			}
		}

		if got := loopbackHits.Load(); got != 0 {
			t.Fatalf("strict SSRF guard allowed %d requests to reach loopback TLS server, want 0", got)
		}
	})

	t.Run("redirects_and_jwks_uri_to_metadata_or_private_or_downgrade_blocked_even_with_loopback_opt_in", func(t *testing.T) {
		fx := setupCloudFixture(t, nil, 1500*time.Millisecond)

		// Even with AllowLoopbackHTTP=true, non-loopback http:// must still be rejected.
		nonLoopbackHTTP := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
			"idp":           "badhttp",
			"issuer":        "http://idp.example.com",
			"client_id":     "cid",
			"redirect_uris": []string{"https://hugo.localtest.me/cb"},
		}, nil)
		if nonLoopbackHTTP.Code != http.StatusUnprocessableEntity {
			t.Fatalf("non-loopback http issuer status = %d, want 422", nonLoopbackHTTP.Code)
		}

		// 1. Discovery redirects to AWS/GCP cloud metadata IP.
		redirMeta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		}))
		defer redirMeta.Close()

		// 2. Discovery redirects to RFC1918 private IP.
		redirPrivate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://10.0.0.1/internal", http.StatusFound)
		}))
		defer redirPrivate.Close()

		// 3. Discovery returns a malicious jwks_uri pointing at cloud metadata.
		var badJWKSIssuer string
		badJWKS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":   badJWKSIssuer,
				"jwks_uri": "http://169.254.169.254/latest/meta-data/iam/security-credentials/",
			})
		}))
		defer badJWKS.Close()
		badJWKSIssuer = badJWKS.URL

		// 4. Discovery returns a malicious jwks_uri with embedded userinfo.
		var userinfoJWKSIssuer string
		userinfoJWKS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":   userinfoJWKSIssuer,
				"jwks_uri": "https://user:secret@127.0.0.1:443/jwks",
			})
		}))
		defer userinfoJWKS.Close()
		userinfoJWKSIssuer = userinfoJWKS.URL

		// 5. HTTPS discovery downgrading via redirect to HTTP loopback.
		httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer httpTarget.Close()
		tlsDowngrade := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, httpTarget.URL+"/.well-known/openid-configuration", http.StatusFound)
		}))
		defer tlsDowngrade.Close()

		fxTLS := setupCloudFixture(t, tlsDowngrade.Client(), 1500*time.Millisecond)

		for idx, tc := range []struct {
			name string
			fx   *testFixture
			url  string
		}{
			{"redirect_metadata", fx, redirMeta.URL},
			{"redirect_private", fx, redirPrivate.URL},
			{"jwks_metadata", fx, badJWKS.URL},
			{"jwks_userinfo", fx, userinfoJWKS.URL},
			{"https_to_http_downgrade", fxTLS, tlsDowngrade.URL},
		} {
			t.Run(tc.name, func(t *testing.T) {
				createRec := doReq(t, tc.fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
					"idp":           "evil-" + string(rune('a'+idx)),
					"issuer":        tc.url,
					"client_id":     "cid-evil",
					"redirect_uris": []string{"https://hugo.localtest.me/cb"},
					"enabled":       false,
				}, nil)
				if createRec.Code != http.StatusOK {
					t.Fatalf("create status = %d, want 200; body=%s", createRec.Code, createRec.Body.String())
				}
				var created gen.OidcProvider
				if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
					t.Fatalf("decode: %v", err)
				}
				probeRec := doReq(t, tc.fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+*created.Id+":test", ownerTok, map[string]any{}, nil)
				if probeRec.Code != http.StatusServiceUnavailable {
					t.Fatalf("probe(%s) status = %d, want 503; body=%s", tc.name, probeRec.Code, probeRec.Body.String())
				}
				var prob httpx.Problem
				if err := json.Unmarshal(probeRec.Body.Bytes(), &prob); err != nil {
					t.Fatalf("decode problem: %v", err)
				}
				if prob.Code != httpx.CodeUpstreamUnavailable {
					t.Fatalf("probe(%s) code = %q, want %q", tc.name, prob.Code, httpx.CodeUpstreamUnavailable)
				}
			})
		}
	})
}

func TestBugbotR1_IdempotencyScopedPerPrincipalAndStrictHeaderValidation(t *testing.T) {
	fx := setupCloudFixture(t, nil, 0)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	adminTok := mintToken(t, "admin@acme.test", "acme")
	memberTok := mintToken(t, "member@acme.test", "acme")

	const sharedKey = "shared-principal-scoped-key-1"

	// 1. owner@acme.test creates a provider with Idempotency-Key.
	ownerPayload := map[string]any{
		"idp":           "fake",
		"issuer":        "https://idp-owner.example.test",
		"client_id":     "owner-client",
		"redirect_uris": []string{"https://hugo.localtest.me/cb"},
		"enabled":       false,
	}
	ownerRec1 := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, ownerPayload, map[string]string{
		httpx.HeaderIdempotencyKey: sharedKey,
	})
	if ownerRec1.Code != http.StatusOK {
		t.Fatalf("owner create status = %d, want 200; body=%s", ownerRec1.Code, ownerRec1.Body.String())
	}
	var ownerProv1 gen.OidcProvider
	if err := json.Unmarshal(ownerRec1.Body.Bytes(), &ownerProv1); err != nil {
		t.Fatalf("decode owner provider: %v", err)
	}

	// 2. admin@acme.test (different principal, SAME acme tenant!) sends the SAME
	// Idempotency-Key with a DIFFERENT payload -> must NOT replay owner's response
	// and must NOT collide with 409 idempotency_key_reuse.
	adminPayload := map[string]any{
		"idp":           "okta",
		"issuer":        "https://idp-admin.example.test",
		"client_id":     "admin-client",
		"redirect_uris": []string{"https://hugo.localtest.me/cb"},
		"enabled":       false,
	}
	adminRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", adminTok, adminPayload, map[string]string{
		httpx.HeaderIdempotencyKey: sharedKey,
	})
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin create with same Idempotency-Key status = %d, want 200 (principal-scoped); body=%s", adminRec.Code, adminRec.Body.String())
	}
	var adminProv gen.OidcProvider
	if err := json.Unmarshal(adminRec.Body.Bytes(), &adminProv); err != nil {
		t.Fatalf("decode admin provider: %v", err)
	}
	if *adminProv.Id == *ownerProv1.Id || *adminProv.Idp != "okta" {
		t.Fatalf("admin leaked/replayed owner idempotency record: owner=%+v admin=%+v", ownerProv1, adminProv)
	}

	// 3. owner@acme.test retrying same key+payload replays ownerProv1 cleanly.
	ownerRec2 := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, ownerPayload, map[string]string{
		httpx.HeaderIdempotencyKey: sharedKey,
	})
	if ownerRec2.Code != http.StatusOK {
		t.Fatalf("owner replay status = %d, want 200", ownerRec2.Code)
	}
	var ownerProv2 gen.OidcProvider
	if err := json.Unmarshal(ownerRec2.Body.Bytes(), &ownerProv2); err != nil {
		t.Fatalf("decode owner replay: %v", err)
	}
	if *ownerProv2.Id != *ownerProv1.Id {
		t.Fatalf("owner replay created new id %s, want %s", *ownerProv2.Id, *ownerProv1.Id)
	}

	// 4. owner@acme.test reusing same key with DIFFERENT payload gets 409 idempotency_key_reuse.
	ownerConflict := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, adminPayload, map[string]string{
		httpx.HeaderIdempotencyKey: sharedKey,
	})
	if ownerConflict.Code != http.StatusConflict {
		t.Fatalf("owner conflict status = %d, want 409; body=%s", ownerConflict.Code, ownerConflict.Body.String())
	}

	// 5. member@acme.test sending owner's Idempotency-Key fails Casbin FIRST with 403.
	memberRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", memberTok, ownerPayload, map[string]string{
		httpx.HeaderIdempotencyKey: sharedKey,
	})
	if memberRec.Code != http.StatusForbidden {
		t.Fatalf("member with owner's Idempotency-Key status = %d, want 403; body=%s", memberRec.Code, memberRec.Body.String())
	}

	// 6. Whitespace-only, empty, and duplicate Idempotency-Key headers MUST return 400 (never silently bypass).
	for _, tc := range []struct {
		name        string
		values      []string
		wantPointer string
	}{
		{"whitespace_only", []string{"   \t  "}, "/header/Idempotency-Key"},
		{"empty_header_present", []string{""}, "/header/Idempotency-Key"},
		{"multiple_headers", []string{"key-a", "key-b"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{
				"idp":           "entra",
				"issuer":        "https://idp-ws.example.test",
				"client_id":     "ws-client",
				"redirect_uris": []string{"https://hugo.localtest.me/cb"},
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/oidc-providers", bytes.NewReader(raw))
			req.Header.Set("Authorization", "Bearer "+ownerTok)
			req.Header.Set("Content-Type", "application/json")
			for _, v := range tc.values {
				req.Header.Add(httpx.HeaderIdempotencyKey, v)
			}
			rec := httptest.NewRecorder()
			fx.app.Router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if prob.Code != httpx.CodeInvalidRequest {
				t.Fatalf("%s problem = %+v, want code=%q", tc.name, prob, httpx.CodeInvalidRequest)
			}
			if tc.wantPointer != "" && prob.Pointer != tc.wantPointer {
				t.Fatalf("%s pointer = %q, want %q", tc.name, prob.Pointer, tc.wantPointer)
			}
		})
	}
}

func TestBugbotR1_RejectEmbeddedURLUserinfo(t *testing.T) {
	fx := setupCloudFixture(t, nil, 0)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// 1. Create with embedded credentials in issuer -> 422 /issuer, secret never echoed.
	const issuerSecret = "embedded-issuer-secret-xyz987"
	recIssuer := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":           "okta",
		"issuer":        "https://admin:" + issuerSecret + "@idp.example.com",
		"client_id":     "cid",
		"redirect_uris": []string{"https://hugo.localtest.me/cb"},
	}, nil)
	if recIssuer.Code != http.StatusUnprocessableEntity {
		t.Fatalf("issuer userinfo status = %d, want 422; body=%s", recIssuer.Code, recIssuer.Body.String())
	}
	var probIssuer httpx.Problem
	if err := json.Unmarshal(recIssuer.Body.Bytes(), &probIssuer); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if probIssuer.Code != httpx.CodeValidationFailed || probIssuer.Pointer != "/issuer" {
		t.Fatalf("issuer userinfo problem = %+v, want 422 /issuer", probIssuer)
	}
	assertNoSecretLeak(t, "issuer userinfo response", recIssuer.Body.String(), issuerSecret)
	assertNoSecretLeakInLogs(t, fx.logBuf.String(), issuerSecret)

	// 2. Create with embedded credentials in redirect_uris[1] -> 422 /redirect_uris/1, secret never echoed.
	const redirSecret = "embedded-redirect-secret-abc321"
	recRedir := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":       "okta",
		"issuer":    "https://idp.example.com",
		"client_id": "cid",
		"redirect_uris": []string{
			"https://hugo.localtest.me/cb",
			"https://bot:" + redirSecret + "@app.example.com/cb",
		},
	}, nil)
	if recRedir.Code != http.StatusUnprocessableEntity {
		t.Fatalf("redirect_uris userinfo status = %d, want 422; body=%s", recRedir.Code, recRedir.Body.String())
	}
	var probRedir httpx.Problem
	if err := json.Unmarshal(recRedir.Body.Bytes(), &probRedir); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if probRedir.Code != httpx.CodeValidationFailed || probRedir.Pointer != "/redirect_uris/1" {
		t.Fatalf("redirect_uris userinfo problem = %+v, want 422 /redirect_uris/1", probRedir)
	}
	assertNoSecretLeak(t, "redirect userinfo response", recRedir.Body.String(), redirSecret)
	assertNoSecretLeakInLogs(t, fx.logBuf.String(), redirSecret)

	// 3. PATCH attempting to inject userinfo into a valid record -> 422.
	validCreate := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":           "okta",
		"issuer":        "https://idp.example.com",
		"client_id":     "cid",
		"redirect_uris": []string{"https://hugo.localtest.me/cb"},
	}, nil)
	if validCreate.Code != http.StatusOK {
		t.Fatalf("valid create status = %d, want 200", validCreate.Code)
	}
	var created gen.OidcProvider
	_ = json.Unmarshal(validCreate.Body.Bytes(), &created)

	patchBad := doReq(t, fx.app.Router, http.MethodPatch, "/api/v1/oidc-providers/"+*created.Id, ownerTok, map[string]any{
		"issuer": "https://user:patchsecret@idp.example.com",
	}, nil)
	if patchBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("patch issuer userinfo status = %d, want 422; body=%s", patchBad.Code, patchBad.Body.String())
	}
	assertNoSecretLeak(t, "patch userinfo response", patchBad.Body.String(), "patchsecret")

	// 4. Pre-existing stored row with embedded issuer credentials -> testOidcProvider refuses with 422 /issuer and makes ZERO outbound requests.
	var outboundHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outboundHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	parsedTarget, _ := url.Parse(target.URL)
	parsedTarget.User = url.UserPassword("leaked", "storedsecret")

	storedID := "01J00000000000000000000999"
	_, err := fx.providerStore.Put(ports.WithAccount(context.Background(), acmeAccountID), provider.Provider{
		ID:           storedID,
		Org:          acmeAccountID,
		IDP:          "legacy",
		Issuer:       parsedTarget.String(),
		ClientID:     "cid",
		RedirectURIs: []string{"https://hugo.localtest.me/cb"},
		Enabled:      false,
	})
	if err != nil {
		t.Fatalf("seed legacy provider with userinfo: %v", err)
	}

	probeRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers/"+storedID+":test", ownerTok, map[string]any{}, nil)
	if probeRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("probe stored userinfo issuer status = %d, want 422; body=%s", probeRec.Code, probeRec.Body.String())
	}
	var probProbe httpx.Problem
	_ = json.Unmarshal(probeRec.Body.Bytes(), &probProbe)
	if probProbe.Code != httpx.CodeValidationFailed || probProbe.Pointer != "/issuer" {
		t.Fatalf("probe userinfo problem = %+v, want 422 /issuer", probProbe)
	}
	if outboundHits.Load() != 0 {
		t.Fatalf("probe made %d outbound requests with embedded credentials, want 0", outboundHits.Load())
	}
	assertNoSecretLeak(t, "probe userinfo response", probeRec.Body.String(), "storedsecret")
	assertNoSecretLeakInLogs(t, fx.logBuf.String(), "storedsecret")
}

func TestCR023_PatchPausedGoogleProviderPreservesSentinelUnlessExplicitDisable(t *testing.T) {
	fx := setupCloudFixture(t, nil, 0)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	vaultValues := map[string]string{
		authproviders.GoogleOIDCClientIDSecretName: "kms-google-cid-http",
		authproviders.GoogleOIDCClientSecretName:   "kms-google-secret-http-v1",
	}
	fx.providerStore.SetPlatformSecretResolver(func(_ context.Context, name string) (string, error) {
		if v, ok := vaultValues[name]; ok {
			return v, nil
		}
		return "", ports.ErrNotFound
	})

	createRec := doReq(t, fx.app.Router, http.MethodPost, "/api/v1/oidc-providers", ownerTok, map[string]any{
		"idp":           "google",
		"issuer":        authproviders.CanonicalGoogleIssuer,
		"client_id":     "kms-google-cid-http",
		"redirect_uris": []string{"https://hugoai.smldev.net/api/v1/auth/sso/callback"},
		"enabled":       true,
	}, nil)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create google status = %d, want 200; body=%s", createRec.Code, createRec.Body.String())
	}
	var created gen.OidcProvider
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	provID := *created.Id

	// 1. Revoke KMS CLIENT_SECRET -> canonical Google row pauses.
	delete(vaultValues, authproviders.GoogleOIDCClientSecretName)
	if err := fx.providerStore.ReconcileGoogleOIDC(context.Background(), authproviders.GoogleOIDCReconcileOptions{
		SecretName: authproviders.GoogleOIDCClientSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke #1): %v", err)
	}

	// 2. Partial PATCH without `enabled` updates redirect_uris while keeping
	// the revocation sentinel intact.
	newRedirect := "https://hugoai.smldev.net/api/v1/auth/sso/callback-updated"
	patchPartial := doReq(t, fx.app.Router, http.MethodPatch, "/api/v1/oidc-providers/"+provID, ownerTok, map[string]any{
		"redirect_uris": []string{newRedirect},
	}, nil)
	if patchPartial.Code != http.StatusOK {
		t.Fatalf("partial PATCH status = %d, want 200; body=%s", patchPartial.Code, patchPartial.Body.String())
	}
	var afterPartial gen.OidcProvider
	if err := json.Unmarshal(patchPartial.Body.Bytes(), &afterPartial); err != nil {
		t.Fatalf("decode afterPartial: %v", err)
	}
	if afterPartial.Enabled == nil || *afterPartial.Enabled {
		t.Fatalf("expected enabled=false after partial PATCH while paused, got %+v", afterPartial.Enabled)
	}

	// Re-creating the secret re-enables the provider and keeps the updated redirect_uri.
	vaultValues[authproviders.GoogleOIDCClientSecretName] = "kms-google-secret-http-v2"
	if err := fx.providerStore.ReconcileGoogleOIDC(context.Background(), authproviders.GoogleOIDCReconcileOptions{
		SecretName: authproviders.GoogleOIDCClientSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(recreate #1): %v", err)
	}
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	reEnabled, err := fx.providerStore.Get(acctCtx, provID)
	if err != nil {
		t.Fatalf("Get reEnabled: %v", err)
	}
	if !reEnabled.Enabled || len(reEnabled.RedirectURIs) != 1 || reEnabled.RedirectURIs[0] != newRedirect {
		t.Fatalf("reEnabled = %+v, want enabled=true redirect=%q", reEnabled, newRedirect)
	}

	// 3. Revoke again, then send explicit PATCH {"enabled": false} -> clears
	// revocation sentinel so recreating the secret keeps the provider disabled.
	delete(vaultValues, authproviders.GoogleOIDCClientSecretName)
	if err := fx.providerStore.ReconcileGoogleOIDC(context.Background(), authproviders.GoogleOIDCReconcileOptions{
		SecretName: authproviders.GoogleOIDCClientSecretName,
		Revoked:    true,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(revoke #2): %v", err)
	}
	patchDisable := doReq(t, fx.app.Router, http.MethodPatch, "/api/v1/oidc-providers/"+provID, ownerTok, map[string]any{
		"enabled": false,
	}, nil)
	if patchDisable.Code != http.StatusOK {
		t.Fatalf("explicit disable PATCH status = %d, want 200; body=%s", patchDisable.Code, patchDisable.Body.String())
	}

	vaultValues[authproviders.GoogleOIDCClientSecretName] = "kms-google-secret-http-v3"
	if err := fx.providerStore.ReconcileGoogleOIDC(context.Background(), authproviders.GoogleOIDCReconcileOptions{
		SecretName: authproviders.GoogleOIDCClientSecretName,
	}); err != nil {
		t.Fatalf("ReconcileGoogleOIDC(recreate #2): %v", err)
	}
	stillDisabled, err := fx.providerStore.Get(acctCtx, provID)
	if err != nil {
		t.Fatalf("Get stillDisabled: %v", err)
	}
	if stillDisabled.Enabled {
		t.Fatal("expected provider explicitly disabled via PATCH {\"enabled\": false} to stay disabled after secret recreation")
	}
}
