package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cachemanager "github.com/hugo-ai/hugo/internal/cache/manager"
	storageapi "github.com/hugo-ai/hugo/internal/cloud/api/storage"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	acmeAccountID   = "01J0ACME000000000000000001"
	globexAccountID = "01J0GLBX000000000000000002"
	acmeDevice1     = "01J0DEV0000000000000000001"
	globexDevice1   = "01J0DEV0000000000000000003"
)

type testAuthenticator struct {
	tokens map[string]enforcer.Principal
}

func (a *testAuthenticator) Authenticate(_ context.Context, r *http.Request) (enforcer.Principal, error) {
	hdr := r.Header.Get("Authorization")
	if len(hdr) <= len("Bearer ") {
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}
	tok := hdr[len("Bearer "):]
	p, ok := a.tokens[tok]
	if !ok {
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}
	return p, nil
}

type storageFixture struct {
	manager *cachemanager.Manager
	handler *storageapi.Handler
	router  http.Handler
	authDir string
}

func shaOf(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func newStorageFixture(t *testing.T) *storageFixture {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "storage_api.db")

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
	sqlDB, err := core.DB().DB()
	if err != nil {
		t.Fatalf("core.DB().DB(): %v", err)
	}
	if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	st, err := storeprodcap.NewFromGORM(core.DB(), storeprodcap.DialectSQLite)
	if err != nil {
		t.Fatalf("storeprodcap.NewFromGORM: %v", err)
	}
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault policy.csv: %v", err)
	}

	cacheDir := filepath.Join(tmp, "cache")
	authDir := filepath.Join(tmp, cachemanager.ProtectedAuthProfilesDir)
	mgr, err := cachemanager.New(cachemanager.Config{
		Store:           st,
		CacheDir:        cacheDir,
		AuthProfilesDir: authDir,
		IsHost:          false,
		Logger:          slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("cachemanager.New: %v", err)
	}
	if err := mgr.EnsureLayout(); err != nil {
		t.Fatalf("EnsureLayout: %v", err)
	}

	h, err := storageapi.NewHandler(storageapi.Config{
		Manager: mgr,
		Logger:  slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("storageapi.NewHandler: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:     st.DB(),
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	users := []struct {
		token  string
		userID string
		acctID string
		role   string
		isOp   bool
	}{
		{"acme-owner", "01J0USR0000000000000000001", acmeAccountID, "role:owner", false},
		{"acme-admin", "01J0USR0000000000000000002", acmeAccountID, "role:admin", false},
		{"acme-member", "01J0USR0000000000000000003", acmeAccountID, "role:member", false},
		{"acme-approver", "01J0USR0000000000000000004", acmeAccountID, "role:approver", false},
		{"acme-viewer", "01J0USR0000000000000000005", acmeAccountID, "role:viewer", false},
		{"acme-operator", "01J0USR0000000000000000006", acmeAccountID, "role:operator", true},
		{"globex-owner", "01J0USR0000000000000000007", globexAccountID, "role:owner", false},
	}
	tokens := make(map[string]enforcer.Principal, len(users))
	for _, u := range users {
		sub := enforcer.SubjectForUser(u.userID)
		dom := enforcer.DomainForAccount(u.acctID)
		if u.isOp {
			dom = "platform"
		}
		if _, err := enf.AddGroupingPolicy(ctx, sub, u.role, dom); err != nil {
			t.Fatalf("AddGroupingPolicy(%s, %s, %s): %v", sub, u.role, dom, err)
		}
		tokens[u.token] = enforcer.Principal{
			Subject:   sub,
			UserID:    u.userID,
			AccountID: u.acctID,
		}
	}
	authn := &testAuthenticator{tokens: tokens}
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Auditor:       enforcer.NewMemoryAuditRecorder(),
		Logger:        slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(mw.Handler)
	gen.HandlerFromMux(storageapi.WrapServer(gen.Unimplemented{}, h), r)

	return &storageFixture{
		manager: mgr,
		handler: h,
		router:  r,
		authDir: authDir,
	}
}

func doReq(t *testing.T, router http.Handler, method, target, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		buf = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, target, buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestAC2_CasbinPoliciesAndCrossTenant404(t *testing.T) {
	fx := newStorageFixture(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)

	acmeSHA := shaOf("acme-pinned-artifact")
	if _, err := fx.manager.PutPolicy(acmeCtx, cachemanager.PolicyUpdate{
		DeviceID:      acmeDevice1,
		DefaultTier:   prodcap.StorageTierCloud,
		CacheCapBytes: cachemanager.DefaultCompanionCapBytes,
	}); err != nil {
		t.Fatalf("seed acme policy: %v", err)
	}
	if _, err := fx.manager.TrackObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    acmeDevice1,
		BlobSHA:     acmeSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   4096,
		Pinned:      false,
		CloudSynced: true,
	}); err != nil {
		t.Fatalf("seed acme object: %v", err)
	}
	if _, err := fx.manager.PutPolicy(globexCtx, cachemanager.PolicyUpdate{
		DeviceID:      globexDevice1,
		DefaultTier:   prodcap.StorageTierCloud,
		CacheCapBytes: cachemanager.DefaultCompanionCapBytes,
	}); err != nil {
		t.Fatalf("seed globex policy: %v", err)
	}

	// 1. Unauthenticated returns 401.
	if rec := doReq(t, fx.router, http.MethodGet, "/api/v1/storage/summary", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /storage/summary = %d, want 401", rec.Code)
	}

	// 2. storage:read -> owner, admin, member, approver, viewer allow; operator deny (403).
	for _, tc := range []struct {
		token string
		want  int
	}{
		{"acme-owner", http.StatusOK},
		{"acme-admin", http.StatusOK},
		{"acme-member", http.StatusOK},
		{"acme-approver", http.StatusOK},
		{"acme-viewer", http.StatusOK},
		{"acme-operator", http.StatusForbidden},
	} {
		if rec := doReq(t, fx.router, http.MethodGet, "/api/v1/storage/summary?device_id="+acmeDevice1, tc.token, nil); rec.Code != tc.want {
			t.Fatalf("GET /storage/summary as %s = %d, want %d; body=%s", tc.token, rec.Code, tc.want, rec.Body.String())
		}
		if rec := doReq(t, fx.router, http.MethodGet, "/api/v1/storage/objects?device_id="+acmeDevice1, tc.token, nil); rec.Code != tc.want {
			t.Fatalf("GET /storage/objects as %s = %d, want %d; body=%s", tc.token, rec.Code, tc.want, rec.Body.String())
		}
	}

	// 3. storage:admin on PUT /api/v1/storage/policy -> owner & admin allow; member/approver/viewer/operator deny (403).
	policyBody := map[string]any{
		"device_id":       acmeDevice1,
		"default_tier":    "cloud",
		"cache_cap_bytes": cachemanager.DefaultCompanionCapBytes,
	}
	for _, tc := range []struct {
		token string
		want  int
	}{
		{"acme-owner", http.StatusOK},
		{"acme-admin", http.StatusOK},
		{"acme-member", http.StatusForbidden},
		{"acme-approver", http.StatusForbidden},
		{"acme-viewer", http.StatusForbidden},
		{"acme-operator", http.StatusForbidden},
	} {
		if rec := doReq(t, fx.router, http.MethodPut, "/api/v1/storage/policy", tc.token, policyBody); rec.Code != tc.want {
			t.Fatalf("PUT /storage/policy as %s = %d, want %d; body=%s", tc.token, rec.Code, tc.want, rec.Body.String())
		}
	}

	// 4. storage:write on pin/unpin/clear -> owner, admin, member allow; approver, viewer, operator deny (403).
	for _, tc := range []struct {
		token string
		want  int
	}{
		{"acme-owner", http.StatusOK},
		{"acme-admin", http.StatusOK},
		{"acme-member", http.StatusOK},
		{"acme-approver", http.StatusForbidden},
		{"acme-viewer", http.StatusForbidden},
		{"acme-operator", http.StatusForbidden},
	} {
		if rec := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+acmeSHA+"/pin", tc.token, map[string]any{"device_id": acmeDevice1}); rec.Code != tc.want {
			t.Fatalf("POST /objects/{sha}/pin as %s = %d, want %d; body=%s", tc.token, rec.Code, tc.want, rec.Body.String())
		}
		if rec := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+acmeSHA+"/unpin", tc.token, map[string]any{"device_id": acmeDevice1}); rec.Code != tc.want {
			t.Fatalf("POST /objects/{sha}/unpin as %s = %d, want %d; body=%s", tc.token, rec.Code, tc.want, rec.Body.String())
		}
	}
	for _, tc := range []struct {
		token string
		want  int
	}{
		{"acme-approver", http.StatusForbidden},
		{"acme-viewer", http.StatusForbidden},
		{"acme-operator", http.StatusForbidden},
	} {
		if rec := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/cache/clear", tc.token, map[string]any{"device_id": acmeDevice1}); rec.Code != tc.want {
			t.Fatalf("POST /cache/clear as %s = %d, want %d", tc.token, rec.Code, tc.want)
		}
	}

	// 5. Cross-tenant isolation: Globex owner probing Acme's device/objects gets 404 everywhere.
	crossChecks := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/storage/summary?device_id=" + acmeDevice1, nil},
		{http.MethodGet, "/api/v1/storage/objects?device_id=" + acmeDevice1, nil},
		{http.MethodPut, "/api/v1/storage/policy", map[string]any{"device_id": acmeDevice1, "cache_cap_bytes": 1024}},
		{http.MethodPost, "/api/v1/storage/objects/" + acmeSHA + "/pin", map[string]any{"device_id": acmeDevice1}},
		{http.MethodPost, "/api/v1/storage/objects/" + acmeSHA + "/unpin", map[string]any{"device_id": acmeDevice1}},
		{http.MethodPost, "/api/v1/storage/objects/" + acmeSHA + "/pin", nil},
		{http.MethodPost, "/api/v1/storage/cache/clear", map[string]any{"device_id": acmeDevice1}},
	}
	for _, cc := range crossChecks {
		rec := doReq(t, fx.router, cc.method, cc.path, "globex-owner", cc.body)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant %s %s = %d, want 404; body=%s", cc.method, cc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestAC2_ClearLocalCacheProtectsBrowserAuthProfiles(t *testing.T) {
	fx := newStorageFixture(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	authFile := filepath.Join(fx.authDir, "chromium-cookies.db")
	authContent := []byte("session-token-cookies-must-never-be-deleted")
	if err := os.WriteFile(authFile, authContent, 0o600); err != nil {
		t.Fatalf("write auth file: %v", err)
	}

	evictableSHA := shaOf("api-clear-evictable")
	pinnedSHA := shaOf("api-clear-pinned")
	if _, err := fx.manager.WriteLocalObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    acmeDevice1,
		BlobSHA:     evictableSHA,
		Category:    prodcap.CategoryBrowserCache,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   512,
		Pinned:      false,
		CloudSynced: true,
	}, make([]byte, 512)); err != nil {
		t.Fatalf("WriteLocalObject evictable: %v", err)
	}
	if _, err := fx.manager.WriteLocalObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    acmeDevice1,
		BlobSHA:     pinnedSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   256,
		Pinned:      true,
		CloudSynced: true,
	}, make([]byte, 256)); err != nil {
		t.Fatalf("WriteLocalObject pinned: %v", err)
	}

	// Explicitly targeting browser_auth_profiles returns 422 validation_failed.
	rec422 := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/cache/clear", "acme-owner", map[string]any{
		"device_id":  acmeDevice1,
		"categories": []string{string(prodcap.ProtectedAuthProfilesCategory)},
	})
	if rec422.Code != http.StatusUnprocessableEntity {
		t.Fatalf("clear browser_auth_profiles = %d, want 422; body=%s", rec422.Code, rec422.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rec422.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal problem: %v", err)
	}
	if prob.Code != httpx.CodeValidationFailed {
		t.Fatalf("problem code = %q, want %q", prob.Code, httpx.CodeValidationFailed)
	}

	// Safe clear removes evictable local_cache items, keeps pinned, keeps browser_auth_profiles intact.
	recOK := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/cache/clear", "acme-owner", map[string]any{
		"device_id": acmeDevice1,
	})
	if recOK.Code != http.StatusOK {
		t.Fatalf("POST /cache/clear = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
	}
	var res gen.ClearLocalCacheResult
	if err := json.Unmarshal(recOK.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal clear result: %v", err)
	}
	if !res.ProtectedAuthProfilesKept || res.EvictedCount != 1 || res.FreedBytes != 512 || res.SkippedPinned != 1 || res.RemainingBytes != 256 {
		t.Fatalf("unexpected clear result: %+v", res)
	}

	gotAuth, err := os.ReadFile(authFile)
	if err != nil || string(gotAuth) != string(authContent) {
		t.Fatalf("browser_auth_profiles altered by ClearLocalCache API: err=%v", err)
	}
}

func TestAC1_StorageSummaryPolicyPinUnpinAndObjectFiltering(t *testing.T) {
	fx := newStorageFixture(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	base := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	// Update policy to 2 GiB via PUT /api/v1/storage/policy.
	recPut := doReq(t, fx.router, http.MethodPut, "/api/v1/storage/policy", "acme-owner", map[string]any{
		"device_id":       acmeDevice1,
		"default_tier":    "cloud",
		"cache_cap_bytes": cachemanager.DefaultCompanionCapBytes,
	})
	if recPut.Code != http.StatusOK {
		t.Fatalf("PUT /storage/policy = %d, want 200; body=%s", recPut.Code, recPut.Body.String())
	}
	var pol gen.StoragePolicy
	if err := json.Unmarshal(recPut.Body.Bytes(), &pol); err != nil {
		t.Fatalf("unmarshal policy: %v", err)
	}
	if pol.CacheCapBytes != cachemanager.DefaultCompanionCapBytes || pol.DefaultTier != gen.StorageTierCloud || !pol.ProtectAuthProfiles {
		t.Fatalf("unexpected policy: %+v", pol)
	}

	sha1 := shaOf("obj-1")
	sha2 := shaOf("obj-2")
	for _, o := range []prodcap.StorageObject{
		{DeviceID: acmeDevice1, BlobSHA: sha1, Category: prodcap.CategoryArtifacts, Tier: prodcap.StorageTierLocalCache, SizeBytes: 1000, CloudSynced: true, LastAccessedAt: base},
		{DeviceID: acmeDevice1, BlobSHA: sha2, Category: prodcap.CategoryRecordings, Tier: prodcap.StorageTierCloud, SizeBytes: 2000, CloudSynced: true, LastAccessedAt: base.Add(time.Minute)},
	} {
		if _, err := fx.manager.TrackObject(acmeCtx, o); err != nil {
			t.Fatalf("TrackObject: %v", err)
		}
	}

	// Pin sha1 via POST /api/v1/storage/objects/{sha}/pin.
	recPin := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sha1+"/pin", "acme-member", map[string]any{
		"device_id": acmeDevice1,
	})
	if recPin.Code != http.StatusOK {
		t.Fatalf("POST /pin = %d, want 200; body=%s", recPin.Code, recPin.Body.String())
	}
	var pinnedObj gen.StorageObject
	if err := json.Unmarshal(recPin.Body.Bytes(), &pinnedObj); err != nil {
		t.Fatalf("unmarshal pinned obj: %v", err)
	}
	if !pinnedObj.Pinned {
		t.Fatalf("expected pinned=true")
	}

	// Summary reflects all 6 categories, pinned bytes, and total bytes.
	recSum := doReq(t, fx.router, http.MethodGet, "/api/v1/storage/summary?device_id="+acmeDevice1, "acme-viewer", nil)
	if recSum.Code != http.StatusOK {
		t.Fatalf("GET /summary = %d, want 200; body=%s", recSum.Code, recSum.Body.String())
	}
	var sum gen.StorageSummary
	if err := json.Unmarshal(recSum.Body.Bytes(), &sum); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if sum.TotalBytes != 3000 || sum.LocalCacheBytes != 1000 || sum.PinnedBytes != 1000 || sum.EvictableBytes != 0 || len(sum.Categories) != 6 || !sum.ProtectAuthProfiles {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	// List with filters: pinned=true returns only sha1.
	recList := doReq(t, fx.router, http.MethodGet, "/api/v1/storage/objects?device_id="+acmeDevice1+"&pinned=true&category=artifacts", "acme-viewer", nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("GET /objects = %d, want 200; body=%s", recList.Code, recList.Body.String())
	}
	var list gen.StorageObjectList
	if err := json.Unmarshal(recList.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].BlobSha != sha1 {
		t.Fatalf("unexpected filtered objects: %+v", list.Items)
	}

	// Unpin sha1.
	recUnpin := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sha1+"/unpin", "acme-member", map[string]any{
		"device_id": acmeDevice1,
	})
	if recUnpin.Code != http.StatusOK {
		t.Fatalf("POST /unpin = %d, want 200; body=%s", recUnpin.Code, recUnpin.Body.String())
	}
	var unpinnedObj gen.StorageObject
	if err := json.Unmarshal(recUnpin.Body.Bytes(), &unpinnedObj); err != nil {
		t.Fatalf("unmarshal unpinned obj: %v", err)
	}
	if unpinnedObj.Pinned {
		t.Fatalf("expected pinned=false after unpin")
	}
}

// --- Round 1 Bugbot Regression Tests (Findings #1, #2, #3, #4, #7) ---

type stubBaseServer struct {
	gen.Unimplemented
	calledListBots bool
}

func (s *stubBaseServer) ListBots(w http.ResponseWriter, _ *http.Request, _ gen.ListBotsParams) {
	s.calledListBots = true
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"items":[]}`))
}

func TestBugbot1_WireAppNeverLeavesEmbeddedServerInterfaceNil(t *testing.T) {
	ctx := context.Background()

	openCloudApp := func(t *testing.T, base gen.ServerInterface) *cloudapp.App {
		t.Helper()
		tmp := t.TempDir()
		core, err := corestore.Open(ctx, corestore.Config{
			Dialect: corestore.DialectSQLite,
			DSN:     filepath.Join(tmp, "cloud.db"),
		})
		if err != nil {
			t.Fatalf("corestore.Open: %v", err)
		}
		t.Cleanup(func() { _ = core.Close() })
		if err := core.Migrate(ctx); err != nil {
			t.Fatalf("core.Migrate: %v", err)
		}
		sqlDB, err := core.DB().DB()
		if err != nil {
			t.Fatalf("core.DB().DB(): %v", err)
		}
		if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
			t.Fatalf("MigrateSQLite: %v", err)
		}
		repos := cloudapp.NewRepos()
		repos.Register("core.store", core)
		return &cloudapp.App{
			Config: cloudapp.Config{Role: cloudapp.RoleAPI},
			Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
			Clock:  ports.RealClock{},
			Repos:  repos,
			Server: base,
		}
	}

	t.Run("nil_base_server_direct_and_http_non_storage_route", func(t *testing.T) {
		a := openCloudApp(t, nil)
		storageapi.WireApp(a)
		if a.Server == nil {
			t.Fatalf("WireApp did not set a.Server")
		}

		// Direct invocation of a non-storage method must NOT nil-deref even before HTTP middlewares run.
		directRec := httptest.NewRecorder()
		directReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		a.Server.ListBots(directRec, directReq, gen.ListBotsParams{})
		if directRec.Code != http.StatusNotImplemented {
			t.Fatalf("direct non-storage route status = %d, want 501", directRec.Code)
		}

		// HTTP dispatch through registered APIMiddlewares + Chi router under concurrency (-race).
		r := chi.NewRouter()
		for _, mw := range a.APIMiddlewares {
			r.Use(mw)
		}
		gen.HandlerFromMux(a.Server, r)

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
				r.ServeHTTP(rec, req)
				if rec.Code != http.StatusNotImplemented {
					t.Errorf("concurrent non-storage route status = %d, want 501", rec.Code)
				}
			}()
		}
		wg.Wait()
	})

	t.Run("existing_base_server_preserved_on_non_storage_route", func(t *testing.T) {
		base := &stubBaseServer{}
		a := openCloudApp(t, base)
		storageapi.WireApp(a)

		r := chi.NewRouter()
		gen.HandlerFromMux(a.Server, r)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !base.calledListBots {
			t.Fatalf("delegated base ListBots status=%d called=%v, want 200 & true", rec.Code, base.calledListBots)
		}
	})
}

func TestBugbot2_WireHugodEnforcesAuthorizationAndTenantContext(t *testing.T) {
	ctx := context.Background()

	t.Run("wired_with_localapi_enforces_tunnel_scopes_and_preserves_account", func(t *testing.T) {
		a, err := botapp.New(ctx, botapp.Config{
			DataDir:          t.TempDir(),
			SQLiteDSN:        ":memory:",
			DisableTelemetry: true,
			Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
			Registrars: []func(*botapp.App) error{
				localapi.Wire,
				cachemanager.WireApp,
				storageapi.WireHugod,
			},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(ctx) })

		// 1. Tunnel request without X-Hugo-Actor fails closed with 401.
		unauthReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/storage/summary", nil)
		unauthReq = unauthReq.WithContext(botapp.WithTransport(unauthReq.Context(), botapp.TransportTunnel))
		unauthRec := httptest.NewRecorder()
		a.Router().ServeHTTP(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated tunnel GET /summary = %d, want 401; body=%s", unauthRec.Code, unauthRec.Body.String())
		}

		// 2. Tunnel caller with only storage:read gets 200 on GET /summary,
		//    403 on storage:write (POST /cache/clear), and 403 on storage:admin (PUT /policy).
		readReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/storage/summary", nil)
		readReq = readReq.WithContext(botapp.WithTransport(readReq.Context(), botapp.TransportTunnel))
		readReq.Header.Set(localapi.HeaderActor, "usr_reader")
		readReq.Header.Set(localapi.HeaderAccount, globexAccountID)
		readReq.Header.Set(localapi.HeaderScopes, "storage:read")
		readRec := httptest.NewRecorder()
		a.Router().ServeHTTP(readRec, readReq)
		if readRec.Code != http.StatusOK {
			t.Fatalf("tunnel storage:read GET /summary = %d, want 200; body=%s", readRec.Code, readRec.Body.String())
		}

		clearDeniedReq := httptest.NewRequest(http.MethodPost, "http://hugod.local/api/v1/storage/cache/clear", bytes.NewBufferString(`{}`))
		clearDeniedReq = clearDeniedReq.WithContext(botapp.WithTransport(clearDeniedReq.Context(), botapp.TransportTunnel))
		clearDeniedReq.Header.Set("Content-Type", "application/json")
		clearDeniedReq.Header.Set(localapi.HeaderActor, "usr_reader")
		clearDeniedReq.Header.Set(localapi.HeaderAccount, globexAccountID)
		clearDeniedReq.Header.Set(localapi.HeaderScopes, "storage:read")
		clearDeniedRec := httptest.NewRecorder()
		a.Router().ServeHTTP(clearDeniedRec, clearDeniedReq)
		if clearDeniedRec.Code != http.StatusForbidden {
			t.Fatalf("tunnel storage:read POST /cache/clear = %d, want 403; body=%s", clearDeniedRec.Code, clearDeniedRec.Body.String())
		}

		adminDeniedReq := httptest.NewRequest(http.MethodPut, "http://hugod.local/api/v1/storage/policy", bytes.NewBufferString(`{"device_id":"`+globexDevice1+`","cache_cap_bytes":1073741824}`))
		adminDeniedReq = adminDeniedReq.WithContext(botapp.WithTransport(adminDeniedReq.Context(), botapp.TransportTunnel))
		adminDeniedReq.Header.Set("Content-Type", "application/json")
		adminDeniedReq.Header.Set(localapi.HeaderActor, "usr_writer")
		adminDeniedReq.Header.Set(localapi.HeaderAccount, globexAccountID)
		adminDeniedReq.Header.Set(localapi.HeaderScopes, "storage:read storage:write")
		adminDeniedRec := httptest.NewRecorder()
		a.Router().ServeHTTP(adminDeniedRec, adminDeniedReq)
		if adminDeniedRec.Code != http.StatusForbidden {
			t.Fatalf("tunnel storage:write PUT /policy = %d, want 403; body=%s", adminDeniedRec.Code, adminDeniedRec.Body.String())
		}

		// 3. Tunnel caller with storage:admin + X-Hugo-Account=globex persists policy
		//    under globex (NOT overwritten to localapi.DefaultAccountID).
		putReq := httptest.NewRequest(http.MethodPut, "http://hugod.local/api/v1/storage/policy", bytes.NewBufferString(`{"device_id":"`+globexDevice1+`","cache_cap_bytes":1073741824}`))
		putReq = putReq.WithContext(botapp.WithTransport(putReq.Context(), botapp.TransportTunnel))
		putReq.Header.Set("Content-Type", "application/json")
		putReq.Header.Set(localapi.HeaderActor, "usr_admin")
		putReq.Header.Set(localapi.HeaderAccount, globexAccountID)
		putReq.Header.Set(localapi.HeaderScopes, "storage:admin")
		putRec := httptest.NewRecorder()
		a.Router().ServeHTTP(putRec, putReq)
		if putRec.Code != http.StatusOK {
			t.Fatalf("tunnel storage:admin PUT /policy = %d, want 200; body=%s", putRec.Code, putRec.Body.String())
		}

		// Local owner (default account) must receive 404 when probing globex's device,
		// proving the tunnel PUT was stored under globexAccountID, not overwritten to default!
		probeReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/storage/summary?device_id="+globexDevice1, nil)
		probeReq = probeReq.WithContext(botapp.WithTransport(probeReq.Context(), botapp.TransportSocket))
		probeReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
		probeRec := httptest.NewRecorder()
		a.Router().ServeHTTP(probeRec, probeReq)
		if probeRec.Code != http.StatusNotFound {
			t.Fatalf("local owner probing globex device = %d, want 404; body=%s", probeRec.Code, probeRec.Body.String())
		}

		// 4. Local socket install owner succeeds on admin PUT for its own device.
		localPutReq := httptest.NewRequest(http.MethodPut, "http://hugod.local/api/v1/storage/policy", bytes.NewBufferString(`{"device_id":"`+acmeDevice1+`","cache_cap_bytes":2147483648}`))
		localPutReq = localPutReq.WithContext(botapp.WithTransport(localPutReq.Context(), botapp.TransportSocket))
		localPutReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
		localPutReq.Header.Set("Content-Type", "application/json")
		localPutRec := httptest.NewRecorder()
		a.Router().ServeHTTP(localPutRec, localPutReq)
		if localPutRec.Code != http.StatusOK {
			t.Fatalf("local owner PUT /policy = %d, want 200; body=%s", localPutRec.Code, localPutRec.Body.String())
		}
	})

	t.Run("unwired_localapi_fails_closed_on_tunnel_transport", func(t *testing.T) {
		a, err := botapp.New(ctx, botapp.Config{
			DataDir:          t.TempDir(),
			SQLiteDSN:        ":memory:",
			DisableTelemetry: true,
			Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
			Registrars: []func(*botapp.App) error{
				cachemanager.WireApp,
				storageapi.WireHugod,
			},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(ctx) })

		req := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/storage/summary", nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		req.Header.Set(localapi.HeaderActor, "spoofed")
		req.Header.Set(localapi.HeaderAccount, globexAccountID)
		req.Header.Set(localapi.HeaderScopes, "storage:admin")
		rec := httptest.NewRecorder()
		a.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("tunnel request without localapi.Wire = %d, want 401; body=%s", rec.Code, rec.Body.String())
		}
	})
}

type stubDeviceLookup struct {
	ownedByOther map[string]map[string]bool
	defaultByAcc map[string]string
}

func (l *stubDeviceLookup) DeviceOwnedByOtherTenant(_ context.Context, accountID, deviceID string) (bool, error) {
	if m, ok := l.ownedByOther[accountID]; ok {
		return m[deviceID], nil
	}
	return false, nil
}

func (l *stubDeviceLookup) DefaultDeviceForAccount(_ context.Context, accountID string) (string, error) {
	return l.defaultByAcc[accountID], nil
}

func TestBugbot3_DefaultDeviceFallbackIsTenantScoped(t *testing.T) {
	fx := newStorageFixture(t)
	initechAccountID := "01J0INIT000000000000000003"
	umbrellaAccountID := "01J0UMBR000000000000000004"

	lookup := &stubDeviceLookup{
		defaultByAcc: map[string]string{
			globexAccountID: globexDevice1,
		},
	}
	h, err := storageapi.NewHandler(storageapi.Config{
		Manager:      fx.manager,
		DeviceLookup: lookup,
		Logger:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	// 1. Globex has a device in the relational devices table (no storage_policies yet) -> resolves globexDevice1.
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	globexResp, err := h.GetStorageSummary(globexCtx, gen.GetStorageSummaryRequestObject{})
	if err != nil {
		t.Fatalf("globex GetStorageSummary: %v", err)
	}
	globex200, ok := globexResp.(gen.GetStorageSummary200JSONResponse)
	if !ok {
		t.Fatalf("globex response = %T, want 200", globexResp)
	}
	if globex200.Body.DeviceId != globexDevice1 {
		t.Fatalf("globex default device = %q, want %q from devices table", globex200.Body.DeviceId, globexDevice1)
	}

	// 2. Tenants with NO devices, policies, or objects get distinct, valid, deterministic
	//    tenant-scoped fallback ULIDs — NEVER colliding with Acme's 01J0DEV0000000000000000001 or each other.
	initResp1, err := h.GetStorageSummary(ports.WithAccount(context.Background(), initechAccountID), gen.GetStorageSummaryRequestObject{})
	if err != nil {
		t.Fatalf("initech GetStorageSummary #1: %v", err)
	}
	initResp2, err := h.GetStorageSummary(ports.WithAccount(context.Background(), initechAccountID), gen.GetStorageSummaryRequestObject{})
	if err != nil {
		t.Fatalf("initech GetStorageSummary #2: %v", err)
	}
	umbResp, err := h.GetStorageSummary(ports.WithAccount(context.Background(), umbrellaAccountID), gen.GetStorageSummaryRequestObject{})
	if err != nil {
		t.Fatalf("umbrella GetStorageSummary: %v", err)
	}

	initDev1 := initResp1.(gen.GetStorageSummary200JSONResponse).Body.DeviceId
	initDev2 := initResp2.(gen.GetStorageSummary200JSONResponse).Body.DeviceId
	umbDev := umbResp.(gen.GetStorageSummary200JSONResponse).Body.DeviceId

	if len(initDev1) != 26 || len(umbDev) != 26 {
		t.Fatalf("fallback device IDs must be 26-char ULIDs, got %q and %q", initDev1, umbDev)
	}
	if initDev1 != initDev2 {
		t.Fatalf("fallback device ID not deterministic for same tenant: %q vs %q", initDev1, initDev2)
	}
	if initDev1 == acmeDevice1 || umbDev == acmeDevice1 {
		t.Fatalf("fallback device ID collided with Acme's hardcoded ULID: init=%q umb=%q", initDev1, umbDev)
	}
	if initDev1 == umbDev {
		t.Fatalf("fallback device IDs collided across tenants: both got %q", initDev1)
	}

	// 3. Real SQLite `devices` table via WireApp: skips revoked device, selects caller tenant's active device.
	t.Run("sql_devices_table_active_row_and_skips_revoked", func(t *testing.T) {
		ctx := context.Background()
		tmp := t.TempDir()
		core, err := corestore.Open(ctx, corestore.Config{
			Dialect: corestore.DialectSQLite,
			DSN:     filepath.Join(tmp, "devices_lookup.db"),
		})
		if err != nil {
			t.Fatalf("corestore.Open: %v", err)
		}
		t.Cleanup(func() { _ = core.Close() })
		if err := core.Migrate(ctx); err != nil {
			t.Fatalf("core.Migrate: %v", err)
		}
		sqlDB, err := core.DB().DB()
		if err != nil {
			t.Fatalf("core.DB().DB(): %v", err)
		}
		if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
			t.Fatalf("MigrateSQLite: %v", err)
		}
		// Create devices table matching 0002_devices_sync.sql / 0001_bot.sql.
		if err := core.DB().Exec(`CREATE TABLE IF NOT EXISTS devices (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			kind TEXT NOT NULL,
			public_key BLOB NOT NULL,
			revoked_at DATETIME,
			created_at DATETIME NOT NULL
		)`).Error; err != nil {
			t.Fatalf("create devices table: %v", err)
		}
		revokedDev := "01J0DEV0000000000000000002"
		activeDev := "01J0DEV0000000000000000008"
		now := time.Now().UTC()
		if err := core.DB().Exec(`INSERT INTO devices (id, account_id, name, kind, public_key, revoked_at, created_at) VALUES (?, ?, 'revoked', 'desktop', X'01', ?, ?)`,
			revokedDev, globexAccountID, now, now).Error; err != nil {
			t.Fatalf("insert revoked device: %v", err)
		}
		if err := core.DB().Exec(`INSERT INTO devices (id, account_id, name, kind, public_key, revoked_at, created_at) VALUES (?, ?, 'active', 'desktop', X'02', NULL, ?)`,
			activeDev, globexAccountID, now).Error; err != nil {
			t.Fatalf("insert active device: %v", err)
		}

		repos := cloudapp.NewRepos()
		repos.Register("core.store", core)
		a := &cloudapp.App{
			Config: cloudapp.Config{Role: cloudapp.RoleAPI},
			Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
			Clock:  ports.RealClock{},
			Repos:  repos,
		}
		storageapi.WireApp(a)
		r := chi.NewRouter()
		for _, mw := range a.APIMiddlewares {
			r.Use(mw)
		}
		gen.HandlerFromMux(a.Server, r)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/storage/summary", nil)
		req = req.WithContext(ports.WithAccount(req.Context(), globexAccountID))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /summary = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var sum gen.StorageSummary
		if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if sum.DeviceId != activeDev {
			t.Fatalf("sqlDeviceLookup selected %q, want active device %q (skipping revoked %q)", sum.DeviceId, activeDev, revokedDev)
		}
	})
}

func doReqWithHeaders(t *testing.T, router http.Handler, method, path, token string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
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
	return rec
}

func TestBugbot4_MutatingEndpointsHonorIdempotencyKey(t *testing.T) {
	fx := newStorageFixture(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	sha := shaOf("idem-target-object")
	if _, err := fx.manager.WriteLocalObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    acmeDevice1,
		BlobSHA:     sha,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   512,
		CloudSynced: true,
	}, make([]byte, 512)); err != nil {
		t.Fatalf("WriteLocalObject: %v", err)
	}

	// 1. PUT /storage/policy: replay same key+payload -> 200 identical; reused key+different payload -> 409; invalid/oversized key -> 400.
	policyPayload1 := map[string]any{"device_id": acmeDevice1, "default_tier": "cloud", "cache_cap_bytes": int64(2 << 30)}
	policyPayload2 := map[string]any{"device_id": acmeDevice1, "default_tier": "host", "cache_cap_bytes": int64(4 << 30)}

	rec1 := doReqWithHeaders(t, fx.router, http.MethodPut, "/api/v1/storage/policy", "acme-owner", policyPayload1, map[string]string{
		httpx.HeaderIdempotencyKey: "storage-put-policy-key-1",
	})
	if rec1.Code != http.StatusOK {
		t.Fatalf("PUT #1 = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
	}
	rec2 := doReqWithHeaders(t, fx.router, http.MethodPut, "/api/v1/storage/policy", "acme-owner", policyPayload1, map[string]string{
		httpx.HeaderIdempotencyKey: "storage-put-policy-key-1",
	})
	if rec2.Code != http.StatusOK || rec2.Body.String() != rec1.Body.String() {
		t.Fatalf("PUT replay mismatch: code=%d body=%s want=%s", rec2.Code, rec2.Body.String(), rec1.Body.String())
	}
	recConflict := doReqWithHeaders(t, fx.router, http.MethodPut, "/api/v1/storage/policy", "acme-owner", policyPayload2, map[string]string{
		httpx.HeaderIdempotencyKey: "storage-put-policy-key-1",
	})
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("PUT conflicting payload reuse = %d, want 409; body=%s", recConflict.Code, recConflict.Body.String())
	}
	recOversized := doReqWithHeaders(t, fx.router, http.MethodPut, "/api/v1/storage/policy", "acme-owner", policyPayload1, map[string]string{
		httpx.HeaderIdempotencyKey: strings.Repeat("k", httpx.MaxIdempotencyKeyLength+1),
	})
	if recOversized.Code != http.StatusBadRequest {
		t.Fatalf("PUT oversized Idempotency-Key = %d, want 400; body=%s", recOversized.Code, recOversized.Body.String())
	}

	// Cross-tenant isolation: globex using the exact same Idempotency-Key succeeds with its own payload.
	recGlobex := doReqWithHeaders(t, fx.router, http.MethodPut, "/api/v1/storage/policy", "globex-owner",
		map[string]any{"device_id": globexDevice1, "default_tier": "host", "cache_cap_bytes": int64(3 << 30)},
		map[string]string{httpx.HeaderIdempotencyKey: "storage-put-policy-key-1"},
	)
	if recGlobex.Code != http.StatusOK {
		t.Fatalf("globex independent Idempotency-Key = %d, want 200; body=%s", recGlobex.Code, recGlobex.Body.String())
	}

	// 2. POST /objects/{sha}/pin & /unpin: replay + 409 conflict on payload mismatch.
	pinRec1 := doReqWithHeaders(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sha+"/pin", "acme-member",
		map[string]any{"device_id": acmeDevice1}, map[string]string{httpx.HeaderIdempotencyKey: "pin-key-1"})
	if pinRec1.Code != http.StatusOK {
		t.Fatalf("POST /pin #1 = %d, want 200; body=%s", pinRec1.Code, pinRec1.Body.String())
	}
	pinRec2 := doReqWithHeaders(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sha+"/pin", "acme-member",
		map[string]any{"device_id": acmeDevice1}, map[string]string{httpx.HeaderIdempotencyKey: "pin-key-1"})
	if pinRec2.Code != http.StatusOK || pinRec2.Body.String() != pinRec1.Body.String() {
		t.Fatalf("POST /pin replay mismatch: code=%d", pinRec2.Code)
	}
	pinConflict := doReqWithHeaders(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sha+"/pin", "acme-member",
		map[string]any{"device_id": "01J0DEV0000000000000000002"}, map[string]string{httpx.HeaderIdempotencyKey: "pin-key-1"})
	if pinConflict.Code != http.StatusConflict {
		t.Fatalf("POST /pin key reuse conflict = %d, want 409; body=%s", pinConflict.Code, pinConflict.Body.String())
	}

	unpinRec1 := doReqWithHeaders(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sha+"/unpin", "acme-member",
		map[string]any{"device_id": acmeDevice1}, map[string]string{httpx.HeaderIdempotencyKey: "unpin-key-1"})
	if unpinRec1.Code != http.StatusOK {
		t.Fatalf("POST /unpin #1 = %d, want 200; body=%s", unpinRec1.Code, unpinRec1.Body.String())
	}
	unpinConflict := doReqWithHeaders(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sha+"/unpin", "acme-member",
		map[string]any{"device_id": "01J0DEV0000000000000000002"}, map[string]string{httpx.HeaderIdempotencyKey: "unpin-key-1"})
	if unpinConflict.Code != http.StatusConflict {
		t.Fatalf("POST /unpin key reuse conflict = %d, want 409; body=%s", unpinConflict.Code, unpinConflict.Body.String())
	}

	// 3. POST /cache/clear: second call with identical Idempotency-Key replays the
	//    exact EvictedCount=1 & FreedBytes=512 response instead of returning 0!
	clearBody := map[string]any{"device_id": acmeDevice1}
	clearRec1 := doReqWithHeaders(t, fx.router, http.MethodPost, "/api/v1/storage/cache/clear", "acme-member", clearBody,
		map[string]string{httpx.HeaderIdempotencyKey: "clear-key-1"})
	if clearRec1.Code != http.StatusOK {
		t.Fatalf("POST /cache/clear #1 = %d, want 200; body=%s", clearRec1.Code, clearRec1.Body.String())
	}
	var clearRes1 gen.ClearLocalCacheResult
	if err := json.Unmarshal(clearRec1.Body.Bytes(), &clearRes1); err != nil {
		t.Fatalf("unmarshal clear #1: %v", err)
	}
	if clearRes1.EvictedCount != 1 || clearRes1.FreedBytes != 512 {
		t.Fatalf("clear #1 unexpected: %+v", clearRes1)
	}

	clearRec2 := doReqWithHeaders(t, fx.router, http.MethodPost, "/api/v1/storage/cache/clear", "acme-member", clearBody,
		map[string]string{httpx.HeaderIdempotencyKey: "clear-key-1"})
	if clearRec2.Code != http.StatusOK || clearRec2.Body.String() != clearRec1.Body.String() {
		t.Fatalf("POST /cache/clear replay failed: code=%d body=%s want=%s", clearRec2.Code, clearRec2.Body.String(), clearRec1.Body.String())
	}
	clearConflict := doReqWithHeaders(t, fx.router, http.MethodPost, "/api/v1/storage/cache/clear", "acme-member",
		map[string]any{"device_id": acmeDevice1, "categories": []string{"artifacts"}},
		map[string]string{httpx.HeaderIdempotencyKey: "clear-key-1"})
	if clearConflict.Code != http.StatusConflict {
		t.Fatalf("POST /cache/clear key reuse conflict = %d, want 409; body=%s", clearConflict.Code, clearConflict.Body.String())
	}
}

func TestBugbot7_PinAndUnpinUseConsistentDefaultDevice(t *testing.T) {
	fx := newStorageFixture(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	// Device B has a lexicographically SMALLER device_id and object ID than default device A,
	// so an unconstrained FindObjectBySHA(ctx, "", sha) would pick device B first!
	defaultDevA := "01J0DEV0000000000000000009"
	secondaryDevB := "01J0DEV0000000000000000001"

	// Give defaultDevA a persisted policy so ResolveDefaultDeviceID selects defaultDevA
	// (the exact same default device used by GET /summary and POST /cache/clear).
	if _, err := fx.manager.PutPolicy(acmeCtx, cachemanager.PolicyUpdate{
		DeviceID:      defaultDevA,
		DefaultTier:   prodcap.StorageTierCloud,
		CacheCapBytes: cachemanager.DefaultCompanionCapBytes,
	}); err != nil {
		t.Fatalf("PutPolicy(defaultDevA): %v", err)
	}

	sharedSHA := shaOf("present-on-both-devices")
	onlyOnBSHA := shaOf("present-only-on-secondary-device")

	// Track on secondaryDevB FIRST so its ULID/row order precedes defaultDevA.
	if _, err := fx.manager.TrackObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    secondaryDevB,
		BlobSHA:     sharedSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   1024,
		CloudSynced: true,
	}); err != nil {
		t.Fatalf("TrackObject(secondaryDevB, sharedSHA): %v", err)
	}
	if _, err := fx.manager.TrackObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    defaultDevA,
		BlobSHA:     sharedSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   1024,
		CloudSynced: true,
	}); err != nil {
		t.Fatalf("TrackObject(defaultDevA, sharedSHA): %v", err)
	}
	if _, err := fx.manager.TrackObject(acmeCtx, prodcap.StorageObject{
		DeviceID:    secondaryDevB,
		BlobSHA:     onlyOnBSHA,
		Category:    prodcap.CategoryArtifacts,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   2048,
		CloudSynced: true,
	}); err != nil {
		t.Fatalf("TrackObject(secondaryDevB, onlyOnBSHA): %v", err)
	}

	// Verify GET /summary without device_id targets defaultDevA.
	sumRec := doReq(t, fx.router, http.MethodGet, "/api/v1/storage/summary", "acme-viewer", nil)
	if sumRec.Code != http.StatusOK {
		t.Fatalf("GET /summary = %d, want 200", sumRec.Code)
	}
	var sum gen.StorageSummary
	if err := json.Unmarshal(sumRec.Body.Bytes(), &sum); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if sum.DeviceId != defaultDevA {
		t.Fatalf("GET /summary default device = %q, want %q", sum.DeviceId, defaultDevA)
	}

	// 1. POST /objects/{sharedSHA}/pin with omitted device_id MUST pin defaultDevA (NOT secondaryDevB!).
	pinRec := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sharedSHA+"/pin", "acme-member", map[string]any{})
	if pinRec.Code != http.StatusOK {
		t.Fatalf("POST /pin(sharedSHA) = %d, want 200; body=%s", pinRec.Code, pinRec.Body.String())
	}
	var pinned gen.StorageObject
	if err := json.Unmarshal(pinRec.Body.Bytes(), &pinned); err != nil {
		t.Fatalf("unmarshal pinned: %v", err)
	}
	if pinned.DeviceId != defaultDevA || !pinned.Pinned {
		t.Fatalf("POST /pin targeted device %q (pinned=%v), want default device %q", pinned.DeviceId, pinned.Pinned, defaultDevA)
	}

	// Confirm secondaryDevB copy remains unpinned.
	secObj, err := fx.manager.FindObjectBySHA(acmeCtx, secondaryDevB, sharedSHA)
	if err != nil {
		t.Fatalf("FindObjectBySHA(secondaryDevB): %v", err)
	}
	if secObj.Pinned {
		t.Fatalf("expected secondaryDevB copy to remain unpinned when default device had object")
	}

	// 2. POST /objects/{sharedSHA}/unpin with omitted device_id MUST unpin defaultDevA.
	unpinRec := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+sharedSHA+"/unpin", "acme-member", map[string]any{})
	if unpinRec.Code != http.StatusOK {
		t.Fatalf("POST /unpin(sharedSHA) = %d, want 200; body=%s", unpinRec.Code, unpinRec.Body.String())
	}
	var unpinned gen.StorageObject
	if err := json.Unmarshal(unpinRec.Body.Bytes(), &unpinned); err != nil {
		t.Fatalf("unmarshal unpinned: %v", err)
	}
	if unpinned.DeviceId != defaultDevA || unpinned.Pinned {
		t.Fatalf("POST /unpin targeted device %q (pinned=%v), want default device %q", unpinned.DeviceId, unpinned.Pinned, defaultDevA)
	}

	// 3. Fallback: when SHA is absent on defaultDevA, omitted device_id falls back cleanly to secondaryDevB.
	fbRec := doReq(t, fx.router, http.MethodPost, "/api/v1/storage/objects/"+onlyOnBSHA+"/pin", "acme-member", map[string]any{})
	if fbRec.Code != http.StatusOK {
		t.Fatalf("POST /pin(onlyOnBSHA) fallback = %d, want 200; body=%s", fbRec.Code, fbRec.Body.String())
	}
	var fbPinned gen.StorageObject
	if err := json.Unmarshal(fbRec.Body.Bytes(), &fbPinned); err != nil {
		t.Fatalf("unmarshal fallback pinned: %v", err)
	}
	if fbPinned.DeviceId != secondaryDevB || !fbPinned.Pinned {
		t.Fatalf("fallback pin targeted device %q (pinned=%v), want %q", fbPinned.DeviceId, fbPinned.Pinned, secondaryDevB)
	}
}
