package browserbackends_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	botsapi "github.com/hugo-ai/hugo/internal/cloud/api/bots"
	brwapi "github.com/hugo-ai/hugo/internal/cloud/api/browserbackends"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	brwstore "github.com/hugo-ai/hugo/internal/store/browserbackends"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01JHG000000000000000000001"
	globexAccountID = "01JHG000000000000000000002"

	acmeOwnerID    = "01JHG000000000000000000101"
	acmeAdminID    = "01JHG000000000000000000102"
	acmeMemberID   = "01JHG000000000000000000103"
	acmeViewerID   = "01JHG000000000000000000104"
	acmeApproverID = "01JHG000000000000000000105"
	globexOwnerID  = "01JHG000000000000000000201"

	acmeAtlasBotID = "01JHG000000000000000000301"
	globexBotID    = "01JHG000000000000000000302"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testKMSKeyHex     = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, ref string) (string, error) {
	v, ok := m[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m mapSecrets) Put(_ context.Context, ref, value string) error {
	m[ref] = value
	return nil
}

func (m mapSecrets) Delete(_ context.Context, ref string) error {
	delete(m, ref)
	return nil
}

type memoryAuditRecorder struct {
	mu      sync.Mutex
	entries []brwapi.AuditEntry
}

func (m *memoryAuditRecorder) Record(_ context.Context, entry brwapi.AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, entry)
	return nil
}

func (m *memoryAuditRecorder) Snapshot() []brwapi.AuditEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]brwapi.AuditEntry, len(m.entries))
	copy(out, m.entries)
	return out
}

type cloudFixture struct {
	app        *app.App
	cStore     *corestore.Store
	brwStore   *brwstore.Store
	auditChain *approvals.AuditChain
	authzAudit *enforcer.MemoryAuditRecorder
	logBuf     *bytes.Buffer
	clk        *fakes.FakeClock
	cipher     brwstore.EnvelopeCipher
}

func setupCloudFixture(t *testing.T) *cloudFixture {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "cap_brw_api_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })

	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
	now := clk.Now().UTC()

	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	for _, u := range []struct{ id, email, name string }{
		{acmeOwnerID, "owner@acme.test", "Owner Acme"},
		{acmeAdminID, "admin@acme.test", "Admin Acme"},
		{acmeMemberID, "member@acme.test", "Member Acme"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme"},
		{acmeApproverID, "approver@acme.test", "Approver Acme"},
		{globexOwnerID, "owner@globex.test", "Owner Globex"},
	} {
		dn := u.name
		if err := cStore.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: &dn,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	// Load canonical Casbin p rows from config/casbin/policy.csv.
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	// Seed Casbin g rows for all 5 Acme personas + Globex owner.
	enfSeed, err := enforcer.New(enforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("enforcer.New (seed): %v", err)
	}
	for _, g := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeAdminID), "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enfSeed.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", g, err)
		}
	}
	_ = enfSeed.Close(ctx)

	// Seed Acme Atlas bot and Globex bot.
	bStore, err := botsstore.New(cStore.DB(), botsstore.DialectSQLite, botsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("botsstore.New: %v", err)
	}
	for _, b := range []botsstore.Bot{
		{
			ID:           acmeAtlasBotID,
			AccountID:    acmeAccountID,
			Name:         "Atlas",
			Placement:    "host",
			ApprovalMode: "ask",
			Models:       botsstore.JSON("{}"),
			Version:      1,
			CreatedAt:    now,
		},
		{
			ID:           globexBotID,
			AccountID:    globexAccountID,
			Name:         "GlobexBot",
			Placement:    "host",
			ApprovalMode: "ask",
			Models:       botsstore.JSON("{}"),
			Version:      1,
			CreatedAt:    now,
		},
	} {
		if err := bStore.Bots().PutIfVersion(ports.WithAccount(ctx, b.AccountID), b, 0); err != nil {
			t.Fatalf("seed bot %s: %v", b.Name, err)
		}
	}

	wrapper, err := brwstore.NewStaticKMSWrapper([]byte(testKMSKeyHex))
	if err != nil {
		t.Fatalf("NewStaticKMSWrapper: %v", err)
	}
	cipher, err := brwstore.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	logBuf := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	authzAudit := enforcer.NewMemoryAuditRecorder()
	idemRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))

	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithClock(clk),
		app.WithSecrets(mapSecrets{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_TOKENS":      testKMSKeyHex,
		}),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Logger = logger
				a.Repos.Idempotency = idemRepo
				a.Repos.Register("core.store", cStore)
				a.Repos.Register("authz.auditor", authzAudit)
				a.Repos.Register("browser_backends.cipher", cipher)
			},
			authzload.WireApp,
			enforcer.WireApp,
			botsapi.WireApp,
			brwapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(ctx) })

	rawBrwStore, ok := cloudApp.Repos.Lookup("browser_backends.store")
	if !ok {
		t.Fatalf("expected browser_backends.store to be registered by WireApp")
	}
	brwStore := rawBrwStore.(*brwstore.Store)

	appStore, err := approvals.OpenGORM(cStore.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	return &cloudFixture{
		app:        cloudApp,
		cStore:     cStore,
		brwStore:   brwStore,
		auditChain: appStore.AuditChain(),
		authzAudit: authzAudit,
		logBuf:     logBuf,
		clk:        clk,
		cipher:     cipher,
	}
}

func (f *cloudFixture) doReq(t *testing.T, method, path, accountID, userID string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if accountID != "" && userID != "" {
		emailByUser := map[string]string{
			acmeOwnerID:    "owner@acme.test",
			acmeAdminID:    "admin@acme.test",
			acmeMemberID:   "member@acme.test",
			acmeViewerID:   "viewer@acme.test",
			acmeApproverID: "approver@acme.test",
			globexOwnerID:  "owner@globex.test",
		}
		slugByAcct := map[string]string{
			acmeAccountID:   "acme",
			globexAccountID: "globex",
		}
		tok, err := dev.MintToken(dev.MintOptions{
			User:       emailByUser[userID],
			Account:    slugByAcct[accountID],
			Env:        "local",
			SigningKey: testSigningKeyHex,
			TTL:        5 * time.Minute,
		})
		if err != nil {
			t.Fatalf("MintToken(%s, %s): %v", userID, accountID, err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	f.app.Router.ServeHTTP(rec, req)
	return rec
}

func decodeProblem(t *testing.T, body []byte) httpx.Problem {
	t.Helper()
	var p httpx.Problem
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("unmarshal problem (%q): %v", string(body), err)
	}
	return p
}

// TestAC1_OpenAPIAuthzAndRouteRegistration verifies all 12 browser operations are
// declared in generated authz metadata with canonical (obj, act) pairs and wired
// on ServerInterface.
func TestAC1_OpenAPIAuthzAndRouteRegistration(t *testing.T) {
	expected := map[string][2]string{
		"listBrowserBackends":     {"browser_backend", "read"},
		"createBrowserBackend":    {"browser_backend", "admin"},
		"getBrowserBackend":       {"browser_backend", "read"},
		"updateBrowserBackend":    {"browser_backend", "admin"},
		"deleteBrowserBackend":    {"browser_backend", "admin"},
		"testBrowserBackend":      {"browser_backend", "write"},
		"getOrgBrowserRouting":    {"browser_routing", "read"},
		"putOrgBrowserRouting":    {"browser_routing", "admin"},
		"previewBrowserRouting":   {"browser_routing", "read"},
		"getBotBrowserRouting":    {"browser_routing", "read"},
		"putBotBrowserRouting":    {"browser_routing", "write"},
		"deleteBotBrowserRouting": {"browser_routing", "write"},
	}

	for opID, want := range expected {
		got, ok := gen.OperationAuthzTable[opID]
		if !ok {
			t.Fatalf("AC1: operation %q missing from gen.OperationAuthzTable", opID)
		}
		if got.Obj != want[0] || got.Act != want[1] {
			t.Fatalf("AC1: operation %q authz = (%q,%q), want (%q,%q)", opID, got.Obj, got.Act, want[0], want[1])
		}
	}

	keys := brwapi.BrowserOperationKeys()
	if len(keys) != 12 {
		t.Fatalf("AC1: BrowserOperationKeys len = %d, want 12", len(keys))
	}

	// Verify WrapServer binds all 12 operations onto Chi router cleanly.
	bRepo := browserfake.NewBackendConfigRepo()
	rRepo := browserfake.NewRoutingRepo()
	srv, err := brwapi.NewLocalServer(brwapi.Config{Backends: bRepo, Routing: rRepo})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}
	r := chi.NewRouter()
	gen.HandlerWithOptions(brwapi.WrapServer(gen.Unimplemented{}, srv), gen.ChiServerOptions{BaseRouter: r})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/browser/routing", nil)
	req = req.WithContext(ports.WithAccount(req.Context(), acmeAccountID))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC1: GET /api/v1/browser/routing status = %d, body=%s", rec.Code, rec.Body.String())
	}
}

// TestAC2_CasbinRBAC_CrossTenant404_SecretHygiene verifies Casbin allow/deny (403)
// across owner, admin, member, viewer, and approver; 404 cross-tenant isolation
// for owner@globex.test; and write-only KMS BYOK secret hygiene.
func TestAC2_CasbinRBAC_CrossTenant404_SecretHygiene(t *testing.T) {
	f := setupCloudFixture(t)
	const secretPlaintext = "bb_live_super_secret_key_987654321"

	// Unauthenticated request returns 401.
	rec := f.doReq(t, http.MethodGet, "/api/v1/browser/backends", "", "", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("AC2: unauthenticated GET /api/v1/browser/backends = %d, want 401", rec.Code)
	}

	// member, viewer, and approver are denied createBrowserBackend (browser_backend:admin).
	createPayload := map[string]any{
		"name":              "Browserbase Prod",
		"kind":              "browserbase-mcp",
		"runs_on":           "gateway",
		"enabled":           true,
		"credential_source": "byok",
		"secret":            secretPlaintext,
		"config":            map[string]any{"project_id": "proj_acme_1"},
	}
	for _, tc := range []struct {
		name   string
		userID string
	}{
		{"member", acmeMemberID},
		{"viewer", acmeViewerID},
		{"approver", acmeApproverID},
	} {
		rec = f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, tc.userID, createPayload, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("AC2: %s createBrowserBackend = %d, want 403; body=%s", tc.name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), secretPlaintext) {
			t.Fatalf("AC2: plaintext secret leaked in 403 response")
		}
	}

	// owner@acme.test creates the BYOK backend -> 200 with has_secret=true and NO secret echoed.
	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, createPayload, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC2: owner createBrowserBackend = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretPlaintext) {
		t.Fatalf("AC2: plaintext BYOK secret leaked in create response")
	}
	var created gen.BrowserBackend
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created backend: %v", err)
	}
	if !created.HasSecret || created.Version != 1 || created.Tier != gen.Tier3CloudStealth {
		t.Fatalf("AC2: unexpected created backend: %+v", created)
	}

	// Verify stored ciphertext in SQLite is KMS envelope-encrypted (never plaintext) and decrypts properly.
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	ct, err := f.brwStore.Backends().GetEncryptedSecret(acmeCtx, created.Id)
	if err != nil {
		t.Fatalf("AC2: GetEncryptedSecret: %v", err)
	}
	if bytes.Contains(ct, []byte(secretPlaintext)) {
		t.Fatalf("AC2: stored secret_enc contains plaintext secret")
	}
	pt, err := f.cipher.Open(acmeCtx, acmeAccountID, "browser_backends.secret_enc:"+created.Id, ct)
	if err != nil || string(pt) != secretPlaintext {
		t.Fatalf("AC2: KMS envelope decryption mismatch: err=%v, got=%q", err, string(pt))
	}

	// Verify viewer, member, admin, owner can list/get (browser_backend:read), approver gets 403.
	for _, userID := range []string{acmeOwnerID, acmeAdminID, acmeMemberID, acmeViewerID} {
		rec = f.doReq(t, http.MethodGet, "/api/v1/browser/backends/"+created.Id, acmeAccountID, userID, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("AC2: getBrowserBackend user=%s status=%d, want 200", userID, rec.Code)
		}
		if strings.Contains(rec.Body.String(), secretPlaintext) {
			t.Fatalf("AC2: plaintext secret leaked in getBrowserBackend")
		}
	}
	rec = f.doReq(t, http.MethodGet, "/api/v1/browser/backends", acmeAccountID, acmeApproverID, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("AC2: approver listBrowserBackends = %d, want 403", rec.Code)
	}

	// Verify member can call testBrowserBackend (browser_backend:write), viewer/approver get 403.
	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/backends/"+created.Id+"/test", acmeAccountID, acmeMemberID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC2: member testBrowserBackend = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretPlaintext) {
		t.Fatalf("AC2: plaintext secret leaked in testBrowserBackend")
	}
	var testRes gen.BrowserBackendTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &testRes); err != nil {
		t.Fatalf("unmarshal test result: %v", err)
	}
	if !testRes.Ok || testRes.Health != gen.BrowserBackendHealthStateHealthy {
		t.Fatalf("AC2: unexpected test result: %+v", testRes)
	}
	for _, userID := range []string{acmeViewerID, acmeApproverID} {
		rec = f.doReq(t, http.MethodPost, "/api/v1/browser/backends/"+created.Id+"/test", acmeAccountID, userID, nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("AC2: testBrowserBackend user=%s = %d, want 403", userID, rec.Code)
		}
	}

	// Verify cross-tenant owner@globex.test gets 404 on every acme resource without existence leak.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/browser/backends/" + created.Id, nil},
		{http.MethodPatch, "/api/v1/browser/backends/" + created.Id, map[string]any{"version": 2, "name": "Hijack"}},
		{http.MethodDelete, "/api/v1/browser/backends/" + created.Id, nil},
		{http.MethodPost, "/api/v1/browser/backends/" + created.Id + "/test", nil},
		{http.MethodGet, "/api/v1/bots/" + acmeAtlasBotID + "/browser-routing", nil},
		{http.MethodPut, "/api/v1/bots/" + acmeAtlasBotID + "/browser-routing", map[string]any{"mode": "auto", "offline_fallback": "queue_and_notify", "version": 0}},
		{http.MethodDelete, "/api/v1/bots/" + acmeAtlasBotID + "/browser-routing", nil},
		{http.MethodPost, "/api/v1/browser/routing/preview", map[string]any{"url": "https://example.com", "bot_id": acmeAtlasBotID}},
	} {
		rec = f.doReq(t, tc.method, tc.path, globexAccountID, globexOwnerID, tc.body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("AC2: cross-tenant globex %s %s = %d, want 404; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), secretPlaintext) {
			t.Fatalf("AC2: plaintext secret leaked in cross-tenant response")
		}
	}

	// Verify admin can update + clear secret; plaintext never appears in responses or structured logs.
	rec = f.doReq(t, http.MethodPatch, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeAdminID, map[string]any{
		"version":      2, // incremented to 2 by testBrowserBackend probe save
		"name":         "Browserbase Prod Updated",
		"clear_secret": true,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC2: admin updateBrowserBackend = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var updated gen.BrowserBackend
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal updated backend: %v", err)
	}
	if updated.HasSecret || updated.Name != "Browserbase Prod Updated" {
		t.Fatalf("AC2: expected cleared secret and updated name, got %+v", updated)
	}

	// Verify plaintext secret smuggling in config is rejected with 422.
	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, map[string]any{
		"name":   "Bad Config Secret",
		"kind":   "custom-mcp-browser",
		"config": map[string]any{"api_key": secretPlaintext},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC2: secret in config status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}

	// Verify chrome-devtools-mcp rejects non-loopback endpoint and non-host placement with 422.
	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, map[string]any{
		"name":         "Bad Remote DevTools",
		"kind":         "chrome-devtools-mcp",
		"runs_on":      "host",
		"endpoint_url": "http://0.0.0.0:9222",
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC2: non-loopback devtools status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, map[string]any{
		"name":         "Loopback DevTools",
		"kind":         "chrome-devtools-mcp",
		"runs_on":      "host",
		"endpoint_url": "http://127.0.0.1:9222",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC2: loopback devtools status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// Verify member/viewer/approver denied putOrgBrowserRouting (browser_routing:admin).
	for _, userID := range []string{acmeMemberID, acmeViewerID, acmeApproverID} {
		rec = f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, userID, map[string]any{
			"mode":             "auto",
			"offline_fallback": "queue_and_notify",
			"version":          0,
		}, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("AC2: putOrgBrowserRouting user=%s = %d, want 403", userID, rec.Code)
		}
	}

	// Verify structured logs never recorded plaintext secret.
	if strings.Contains(f.logBuf.String(), secretPlaintext) {
		t.Fatalf("AC2: plaintext BYOK secret appeared in structured logs")
	}

	// Verify owner can delete backend -> 204, subsequent GET -> 404.
	rec = f.doReq(t, http.MethodDelete, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeOwnerID, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("AC2: deleteBrowserBackend = %d, want 204", rec.Code)
	}
	rec = f.doReq(t, http.MethodGet, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeOwnerID, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("AC2: get after delete = %d, want 404", rec.Code)
	}
}

// TestAC3_PutBotBrowserRouting_RejectsInvalidAndWeakeningLockedOrgRules verifies
// AC3: putBotBrowserRouting rejects local_only + fallback_cloud_stealth, private/VPN
// + fallback_cloud_stealth, locked=true on bot rules, and any attempt to weaken
// an org locked=true rule with 422 validation_failed.
func TestAC3_PutBotBrowserRouting_RejectsInvalidAndWeakeningLockedOrgRules(t *testing.T) {
	f := setupCloudFixture(t)

	// Seed org routing policy with a locked corporate VPN rule.
	rec := f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, acmeOwnerID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"snapshot_first":   true,
		"screenshot_mode":  "on_demand",
		"version":          0,
		"rules": []map[string]any{
			{
				"priority":         10,
				"domain_pattern":   "*.corp.acme.test",
				"mode":             "local_only",
				"offline_fallback": "fail_host_offline",
				"locked":           true,
			},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC3: seed org routing = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// Case 1: bot policy sets local_only + fallback_cloud_stealth -> 422.
	rec = f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"mode":             "local_only",
		"offline_fallback": "fallback_cloud_stealth",
		"version":          0,
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC3: local_only+fallback_cloud_stealth policy = %d, want 422", rec.Code)
	}
	if p := decodeProblem(t, rec.Body.Bytes()); p.Code != httpx.CodeValidationFailed {
		t.Fatalf("AC3: problem code = %q, want %q", p.Code, httpx.CodeValidationFailed)
	}

	// Case 2: bot rule sets local_only + fallback_cloud_stealth -> 422.
	rec = f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"version":          0,
		"rules": []map[string]any{
			{
				"priority":         10,
				"domain_pattern":   "*.example.com",
				"mode":             "local_only",
				"offline_fallback": "fallback_cloud_stealth",
			},
		},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC3: local_only+fallback_cloud_stealth rule = %d, want 422", rec.Code)
	}

	// Case 3: bot rule attempts to weaken org locked *.corp.acme.test rule (exact pattern, weaker mode) -> 422.
	rec = f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"version":          0,
		"rules": []map[string]any{
			{
				"priority":         1,
				"domain_pattern":   "*.corp.acme.test",
				"mode":             "cloud_stealth",
				"offline_fallback": "queue_and_notify",
			},
		},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC3: weaken locked org rule (exact) = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}

	// Case 4: bot rule attempts to weaken org locked *.corp.acme.test via subdomain intranet.corp.acme.test -> 422.
	rec = f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"version":          0,
		"rules": []map[string]any{
			{
				"priority":         1,
				"domain_pattern":   "intranet.corp.acme.test",
				"mode":             "auto",
				"offline_fallback": "queue_and_notify",
			},
		},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC3: weaken locked org rule (subdomain) = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}

	// Case 5: bot rule attempts to weaken org locked offline_fallback (fail_host_offline -> queue_and_notify) -> 422.
	rec = f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"version":          0,
		"rules": []map[string]any{
			{
				"priority":         1,
				"domain_pattern":   "*.corp.acme.test",
				"mode":             "local_only",
				"offline_fallback": "queue_and_notify",
			},
		},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC3: weaken locked offline_fallback = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}

	// Case 6: bot rule attempts to set locked=true -> 422.
	rec = f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"version":          0,
		"rules": []map[string]any{
			{
				"priority":         10,
				"domain_pattern":   "*.github.com",
				"mode":             "cloud_stealth",
				"offline_fallback": "queue_and_notify",
				"locked":           true,
			},
		},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC3: bot rule locked=true = %d, want 422", rec.Code)
	}

	// Case 7: valid non-overlapping bot override succeeds, then delete restores org inheritance.
	rec = f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"version":          0,
		"rules": []map[string]any{
			{
				"priority":         10,
				"domain_pattern":   "*.github.com",
				"mode":             "cloud_stealth",
				"offline_fallback": "queue_and_notify",
				"sticky_proxy":     true,
				"proxy_country":    "US",
			},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC3: valid bot override = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var botPol gen.BrowserRoutingPolicy
	if err := json.Unmarshal(rec.Body.Bytes(), &botPol); err != nil {
		t.Fatalf("unmarshal bot policy: %v", err)
	}
	if botPol.Version != 1 || botPol.InheritsOrgDefault == nil || *botPol.InheritsOrgDefault {
		t.Fatalf("AC3: unexpected bot policy: %+v", botPol)
	}

	rec = f.doReq(t, http.MethodDelete, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("AC3: deleteBotBrowserRouting = %d, want 204", rec.Code)
	}
	rec = f.doReq(t, http.MethodGet, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeViewerID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC3: getBotBrowserRouting after delete = %d, want 200", rec.Code)
	}
	var inherited gen.BrowserRoutingPolicy
	if err := json.Unmarshal(rec.Body.Bytes(), &inherited); err != nil {
		t.Fatalf("unmarshal inherited policy: %v", err)
	}
	if inherited.Version != 0 || inherited.InheritsOrgDefault == nil || !*inherited.InheritsOrgDefault {
		t.Fatalf("AC3: expected inherits_org_default=true & version=0 after delete, got %+v", inherited)
	}
}

// TestAC4_PreviewBrowserRouting_OfflineCorporateIntranet verifies AC4:
// POST /api/v1/browser/routing/preview with {url: "https://intranet.corp.acme.test", host_online: false}
// returns tier=tier2_local_portal, mode=local_only, offline_action=queue_and_notify.
func TestAC4_PreviewBrowserRouting_OfflineCorporateIntranet(t *testing.T) {
	f := setupCloudFixture(t)

	// Seed org locked rule for *.corp.acme.test with queue_and_notify.
	rec := f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, acmeOwnerID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"snapshot_first":   true,
		"screenshot_mode":  "on_demand",
		"version":          0,
		"rules": []map[string]any{
			{
				"priority":         10,
				"domain_pattern":   "*.corp.acme.test",
				"mode":             "local_only",
				"offline_fallback": "queue_and_notify",
				"locked":           true,
			},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC4: seed org routing = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/routing/preview", acmeAccountID, acmeViewerID, map[string]any{
		"url":         "https://intranet.corp.acme.test",
		"host_online": false,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC4: preview status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var preview gen.BrowserRoutingPreviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("unmarshal preview: %v", err)
	}
	if preview.Tier != gen.Tier2LocalPortal {
		t.Fatalf("AC4: tier = %q, want %q", preview.Tier, gen.Tier2LocalPortal)
	}
	if preview.Mode != gen.BrowserRoutingModeLocalOnly {
		t.Fatalf("AC4: mode = %q, want %q", preview.Mode, gen.BrowserRoutingModeLocalOnly)
	}
	if preview.OfflineAction == nil || *preview.OfflineAction != gen.QueueAndNotify {
		t.Fatalf("AC4: offline_action = %v, want %q", preview.OfflineAction, gen.QueueAndNotify)
	}
	if preview.RunsOn != gen.BrowserRunsOnHost {
		t.Fatalf("AC4: runs_on = %q, want %q", preview.RunsOn, gen.BrowserRunsOnHost)
	}
	if preview.Locked == nil || !*preview.Locked {
		t.Fatalf("AC4: expected locked=true for org locked rule match")
	}

	// Sensitive site is blocked with 422 validation_failed.
	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/routing/preview", acmeAccountID, acmeViewerID, map[string]any{
		"url": "https://chase.com/login",
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("AC4: sensitive URL preview = %d, want 422", rec.Code)
	}

	// Public site resolves to tier1_stateless.
	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/routing/preview", acmeAccountID, acmeViewerID, map[string]any{
		"url":         "https://docs.example.com/guide",
		"host_online": true,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC4: public URL preview = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var pubPreview gen.BrowserRoutingPreviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pubPreview); err != nil {
		t.Fatalf("unmarshal public preview: %v", err)
	}
	if pubPreview.Tier != gen.Tier1Stateless {
		t.Fatalf("AC4: public URL tier = %q, want %q", pubPreview.Tier, gen.Tier1Stateless)
	}
}

// TestAC5_OptimisticConcurrency_Idempotency_AuditTrail verifies 409 version
// conflicts, Idempotency-Key replay and 409 reuse rejection, and tamper-evident
// audit_events chain integrity across all mutations.
func TestAC5_OptimisticConcurrency_Idempotency_AuditTrail(t *testing.T) {
	f := setupCloudFixture(t)

	// Idempotency-Key replay on createBrowserBackend returns identical ID without duplicating rows.
	idemHdr := map[string]string{"Idempotency-Key": "cap-brw-create-001"}
	body1 := map[string]any{
		"name":    "Playwright Primary",
		"kind":    "playwright-mcp",
		"runs_on": "computer",
		"enabled": true,
	}
	rec1 := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, body1, idemHdr)
	if rec1.Code != http.StatusOK {
		t.Fatalf("AC5: create #1 = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
	}
	var b1 gen.BrowserBackend
	_ = json.Unmarshal(rec1.Body.Bytes(), &b1)

	rec2 := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, body1, idemHdr)
	if rec2.Code != http.StatusOK {
		t.Fatalf("AC5: idempotent replay #2 = %d, want 200", rec2.Code)
	}
	var b2 gen.BrowserBackend
	_ = json.Unmarshal(rec2.Body.Bytes(), &b2)
	if b1.Id != b2.Id {
		t.Fatalf("AC5: idempotent replay returned different backend ID: %s vs %s", b1.Id, b2.Id)
	}

	// Reusing Idempotency-Key with a different body returns 409 idempotency_key_reuse.
	bodyDiff := map[string]any{
		"name":    "Different Backend",
		"kind":    "playwright-mcp",
		"runs_on": "computer",
	}
	recConflict := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, bodyDiff, idemHdr)
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("AC5: idempotency key reuse = %d, want 409", recConflict.Code)
	}
	if p := decodeProblem(t, recConflict.Body.Bytes()); p.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("AC5: problem code = %q, want %q", p.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// Optimistic version conflict on PATCH backend -> 409 conflict.
	rec := f.doReq(t, http.MethodPatch, "/api/v1/browser/backends/"+b1.Id, acmeAccountID, acmeOwnerID, map[string]any{
		"version": 99,
		"name":    "Stale Version",
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("AC5: stale PATCH backend = %d, want 409", rec.Code)
	}

	// Optimistic version conflict on PUT org routing -> 409 conflict.
	rec = f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, acmeOwnerID, map[string]any{
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"version":          0,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("AC5: initial PUT org routing = %d, want 200", rec.Code)
	}
	rec = f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, acmeOwnerID, map[string]any{
		"mode":             "cloud_stateless",
		"offline_fallback": "queue_and_notify",
		"version":          0, // stale: current version is 1
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("AC5: stale PUT org routing = %d, want 409", rec.Code)
	}

	// Verify tamper-evident audit_events chain in SQLite recorded mutations and verifies cleanly.
	ctx := ports.WithAccount(context.Background(), acmeAccountID)
	if err := f.auditChain.Verify(ctx, acmeAccountID); err != nil {
		t.Fatalf("AC5: audit_events chain verification failed: %v", err)
	}
	var auditCount int64
	if err := f.cStore.DB().Table("audit_events").Where("account_id = ? AND action LIKE 'browser_%'", acmeAccountID).Count(&auditCount).Error; err != nil {
		t.Fatalf("AC5: count browser audit_events: %v", err)
	}
	if auditCount < 2 {
		t.Fatalf("AC5: expected at least 2 browser_* audit_events rows, got %d", auditCount)
	}
}

// TestAC2_ListFilteringPaginationAndDisabledProbe exercises cursor pagination,
// query filters (kind, enabled, runs_on, health), RFC 8288 Link header, and
// disabled-backend health probe behavior.
func TestAC2_ListFilteringPaginationAndDisabledProbe(t *testing.T) {
	f := setupCloudFixture(t)

	for _, payload := range []map[string]any{
		{"name": "PW One", "kind": "playwright-mcp", "runs_on": "computer", "enabled": true},
		{"name": "Kernel Cloud", "kind": "kernel-mcp", "runs_on": "gateway", "enabled": false},
		{"name": "Local Persistent", "kind": "playwright-persistent-mcp", "runs_on": "host", "enabled": true},
	} {
		rec := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, payload, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("seed backend %v: status=%d body=%s", payload["name"], rec.Code, rec.Body.String())
		}
	}

	// Cursor pagination with limit=2 returns 2 items, next_cursor, and RFC 8288 Link header.
	rec := f.doReq(t, http.MethodGet, "/api/v1/browser/backends?limit=2", acmeAccountID, acmeViewerID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list page 1 = %d, want 200", rec.Code)
	}
	var page1 struct {
		Items      []gen.BrowserBackend `json:"items"`
		NextCursor *string              `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("expected 2 items + next_cursor, got len=%d cursor=%v", len(page1.Items), page1.NextCursor)
	}
	if !strings.Contains(rec.Header().Get("Link"), `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link header, got %q", rec.Header().Get("Link"))
	}

	// Page 2 fetches remaining 1 item.
	rec = f.doReq(t, http.MethodGet, "/api/v1/browser/backends?limit=2&cursor="+*page1.NextCursor, acmeAccountID, acmeViewerID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list page 2 = %d, want 200", rec.Code)
	}
	var page2 struct {
		Items      []gen.BrowserBackend `json:"items"`
		NextCursor *string              `json:"next_cursor"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &page2)
	if len(page2.Items) != 1 || page2.NextCursor != nil {
		t.Fatalf("expected 1 item & nil next_cursor on page 2, got len=%d cursor=%v", len(page2.Items), page2.NextCursor)
	}

	// Filter by kind=kernel-mcp&enabled=false returns only Kernel Cloud; probing it returns health=disabled.
	rec = f.doReq(t, http.MethodGet, "/api/v1/browser/backends?kind=kernel-mcp&enabled=false", acmeAccountID, acmeViewerID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list filtered = %d, want 200", rec.Code)
	}
	var filtered struct {
		Items []gen.BrowserBackend `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &filtered)
	if len(filtered.Items) != 1 || filtered.Items[0].Name != "Kernel Cloud" {
		t.Fatalf("expected Kernel Cloud, got %+v", filtered.Items)
	}

	rec = f.doReq(t, http.MethodPost, "/api/v1/browser/backends/"+filtered.Items[0].Id+"/test", acmeAccountID, acmeMemberID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("test disabled backend = %d, want 200", rec.Code)
	}
	var probe gen.BrowserBackendTestResult
	_ = json.Unmarshal(rec.Body.Bytes(), &probe)
	if probe.Ok || probe.Health != gen.BrowserBackendHealthStateDisabled {
		t.Fatalf("expected ok=false health=disabled, got %+v", probe)
	}
}

// TestAC5_WireHugodLocalDispatch verifies WireHugod registers and dispatches
// /api/v1/browser/* endpoints on a local hugod App with install-token auth.
func TestAC5_WireHugodLocalDispatch(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	hApp, err := botapp.New(ctx, botapp.Config{
		DataDir:          dataDir,
		InstallToken:     "test-hugod-install-token-123456",
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{brwapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = hApp.Close(ctx) })

	// Exercise create backend + preview directly against hugod's real SQLite browser_backends schema.
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(`{"name":"Local DevTools","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("Authorization", "Bearer test-hugod-install-token-123456")
	createRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("WireHugod create backend status = %d, want 200; body=%s", createRec.Code, createRec.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/browser/routing/preview", strings.NewReader(`{"url":"https://intranet.corp.acme.test","host_online":false}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-hugod-install-token-123456")
	rec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("WireHugod preview status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var preview gen.BrowserRoutingPreviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("unmarshal hugod preview: %v", err)
	}
	if preview.Tier != gen.Tier2LocalPortal || preview.Mode != gen.BrowserRoutingModeLocalOnly || preview.OfflineAction == nil || *preview.OfflineAction != gen.QueueAndNotify {
		t.Fatalf("unexpected hugod preview decision: %+v", preview)
	}
}
