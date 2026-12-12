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
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	cachemanager "github.com/hugo-ai/hugo/internal/cache/manager"
	storageapi "github.com/hugo-ai/hugo/internal/cloud/api/storage"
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
	if pol.CacheCapBytes != cachemanager.DefaultCompanionCapBytes || pol.DefaultTier != gen.Cloud || !pol.ProtectAuthProfiles {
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
