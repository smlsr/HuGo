package cache_test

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
	"testing"

	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	cachecmd "github.com/hugo-ai/hugo/cmd/hugo/cache"
	"github.com/hugo-ai/hugo/cmd/hugo/core"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	cachemanager "github.com/hugo-ai/hugo/internal/cache/manager"
	storageapi "github.com/hugo-ai/hugo/internal/cloud/api/storage"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	testAccountID = "01J0ACME000000000000000001"
	testDeviceID  = "01J0DEV0000000000000000001"
	testOwnerUID  = "01J0USR0000000000000000001"
	testOwnerTok  = "test-owner-token"
)

type staticAuthenticator struct {
	principal enforcer.Principal
	token     string
}

func (a *staticAuthenticator) Authenticate(_ context.Context, r *http.Request) (enforcer.Principal, error) {
	if r.Header.Get("Authorization") != "Bearer "+a.token {
		return enforcer.Principal{}, enforcer.ErrUnauthenticated
	}
	return a.principal, nil
}

type cliFixture struct {
	server  *httptest.Server
	manager *cachemanager.Manager
	authDir string
}

func shaOf(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func newCLIFixture(t *testing.T) *cliFixture {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "cli.db")

	coreDB, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreDB.Close() })
	if err := coreDB.Migrate(ctx); err != nil {
		t.Fatalf("coreDB.Migrate: %v", err)
	}
	sqlDB, err := coreDB.DB().DB()
	if err != nil {
		t.Fatalf("coreDB.DB().DB(): %v", err)
	}
	if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	st, err := storeprodcap.NewFromGORM(coreDB.DB(), storeprodcap.DialectSQLite)
	if err != nil {
		t.Fatalf("storeprodcap.NewFromGORM: %v", err)
	}
	if _, err := authzload.NewLoader(coreDB, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}

	cacheDir := filepath.Join(tmp, "cache")
	authDir := filepath.Join(tmp, cachemanager.ProtectedAuthProfilesDir)
	mgr, err := cachemanager.New(cachemanager.Config{
		Store:           st,
		CacheDir:        cacheDir,
		AuthProfilesDir: authDir,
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
		DB:     coreDB.DB(),
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	sub := enforcer.SubjectForUser(testOwnerUID)
	if _, err := enf.AddGroupingPolicy(ctx, sub, "role:owner", enforcer.DomainForAccount(testAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer: enf,
		Authenticator: &staticAuthenticator{
			token: testOwnerTok,
			principal: enforcer.Principal{
				Subject:   sub,
				UserID:    testOwnerUID,
				AccountID: testAccountID,
			},
		},
		Auditor: enforcer.NewMemoryAuditRecorder(),
		Logger:  slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(mw.Handler)
	gen.HandlerFromMux(storageapi.WrapServer(gen.Unimplemented{}, h), r)

	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	return &cliFixture{
		server:  srv,
		manager: mgr,
		authDir: authDir,
	}
}

func runCacheCmd(t *testing.T, serverURL string, jsonOut bool, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	deps := &core.Deps{
		Stdout: &stdout,
		Stderr: &stderr,
		Env:    map[string]string{},
		Options: &core.Options{
			Cloud: serverURL,
			Token: testOwnerTok,
			JSON:  jsonOut,
		},
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	}
	cmd := cachecmd.NewCommand(deps)
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
}

func TestAC3_HugoCacheCLIStatusSetCapPinUnpinClear(t *testing.T) {
	fx := newCLIFixture(t)
	ctx := ports.WithAccount(context.Background(), testAccountID)

	if _, err := fx.manager.PutPolicy(ctx, cachemanager.PolicyUpdate{
		DeviceID:      testDeviceID,
		DefaultTier:   prodcap.StorageTierHost,
		CacheCapBytes: cachemanager.DefaultHostCapBytes,
	}); err != nil {
		t.Fatalf("seed policy: %v", err)
	}

	pinSHA := shaOf("cli-pin-object")
	evictSHA := shaOf("cli-evict-object")
	for _, o := range []prodcap.StorageObject{
		{DeviceID: testDeviceID, BlobSHA: pinSHA, Category: prodcap.CategoryArtifacts, Tier: prodcap.StorageTierLocalCache, SizeBytes: 2048, CloudSynced: true},
		{DeviceID: testDeviceID, BlobSHA: evictSHA, Category: prodcap.CategoryBrowserCache, Tier: prodcap.StorageTierLocalCache, SizeBytes: 4096, CloudSynced: true},
	} {
		if _, err := fx.manager.WriteLocalObject(ctx, o, make([]byte, o.SizeBytes)); err != nil {
			t.Fatalf("WriteLocalObject: %v", err)
		}
	}

	// 1. `hugo cache status` (table + JSON).
	outTable, err := runCacheCmd(t, fx.server.URL, false, "status")
	if err != nil {
		t.Fatalf("hugo cache status (table): %v", err)
	}
	for _, want := range []string{"DEVICE", testDeviceID, "AUTH_PROFILES", "protected=true", "CATEGORY", "artifacts", "browser_cache"} {
		if !strings.Contains(outTable, want) {
			t.Fatalf("status table missing %q:\n%s", want, outTable)
		}
	}

	outJSON, err := runCacheCmd(t, fx.server.URL, true, "status")
	if err != nil {
		t.Fatalf("hugo cache status (json): %v", err)
	}
	var sum gen.StorageSummary
	if err := json.Unmarshal([]byte(outJSON), &sum); err != nil {
		t.Fatalf("unmarshal status json: %v\nraw=%s", err, outJSON)
	}
	if sum.DeviceId != testDeviceID || sum.LocalCacheBytes != 6144 || !sum.ProtectAuthProfiles || len(sum.Categories) != 6 {
		t.Fatalf("unexpected status json: %+v", sum)
	}

	// 2. `hugo cache set-cap 2GB` (JSON + table).
	capJSON, err := runCacheCmd(t, fx.server.URL, true, "set-cap", "2GB")
	if err != nil {
		t.Fatalf("hugo cache set-cap 2GB (json): %v", err)
	}
	var pol gen.StoragePolicy
	if err := json.Unmarshal([]byte(capJSON), &pol); err != nil {
		t.Fatalf("unmarshal set-cap json: %v", err)
	}
	if pol.CacheCapBytes != cachemanager.DefaultCompanionCapBytes || !pol.ProtectAuthProfiles {
		t.Fatalf("unexpected set-cap policy: %+v", pol)
	}
	capTable, err := runCacheCmd(t, fx.server.URL, false, "set-cap", "2GB")
	if err != nil {
		t.Fatalf("hugo cache set-cap 2GB (table): %v", err)
	}
	if !strings.Contains(capTable, "2.00 GiB") || !strings.Contains(capTable, "2147483648") {
		t.Fatalf("unexpected set-cap table:\n%s", capTable)
	}

	// 3. `hugo cache pin <sha>` (JSON).
	pinJSON, err := runCacheCmd(t, fx.server.URL, true, "pin", pinSHA)
	if err != nil {
		t.Fatalf("hugo cache pin: %v", err)
	}
	var pinnedObj gen.StorageObject
	if err := json.Unmarshal([]byte(pinJSON), &pinnedObj); err != nil {
		t.Fatalf("unmarshal pin json: %v", err)
	}
	if !pinnedObj.Pinned || pinnedObj.BlobSha != pinSHA {
		t.Fatalf("unexpected pin result: %+v", pinnedObj)
	}

	// 4. `hugo cache clear` (JSON + table) evicts only unpinned evictSHA, keeps pinned pinSHA!
	clearJSON, err := runCacheCmd(t, fx.server.URL, true, "clear")
	if err != nil {
		t.Fatalf("hugo cache clear: %v", err)
	}
	var clearRes gen.ClearLocalCacheResult
	if err := json.Unmarshal([]byte(clearJSON), &clearRes); err != nil {
		t.Fatalf("unmarshal clear json: %v", err)
	}
	if !clearRes.ProtectedAuthProfilesKept || clearRes.EvictedCount != 1 || clearRes.FreedBytes != 4096 || clearRes.SkippedPinned != 1 || clearRes.RemainingBytes != 2048 {
		t.Fatalf("unexpected clear result: %+v", clearRes)
	}

	// 5. `hugo cache unpin <sha>` (table).
	unpinTable, err := runCacheCmd(t, fx.server.URL, false, "unpin", pinSHA)
	if err != nil {
		t.Fatalf("hugo cache unpin: %v", err)
	}
	if !strings.Contains(unpinTable, "UNPINNED") || !strings.Contains(unpinTable, pinSHA) {
		t.Fatalf("unexpected unpin table:\n%s", unpinTable)
	}
}

func TestAC2_HugoCacheClearLeavesAuthProfilesIntact(t *testing.T) {
	fx := newCLIFixture(t)
	ctx := ports.WithAccount(context.Background(), testAccountID)

	authFile := filepath.Join(fx.authDir, "oauth-profile.db")
	wantBytes := []byte("browser-auth-profile-must-survive-cli-clear")
	if err := os.WriteFile(authFile, wantBytes, 0o600); err != nil {
		t.Fatalf("write auth file: %v", err)
	}

	if _, err := fx.manager.WriteLocalObject(ctx, prodcap.StorageObject{
		DeviceID:    testDeviceID,
		BlobSHA:     shaOf("cli-temp-log"),
		Category:    prodcap.CategoryLogsTemp,
		Tier:        prodcap.StorageTierLocalCache,
		SizeBytes:   1024,
		CloudSynced: true,
	}, make([]byte, 1024)); err != nil {
		t.Fatalf("WriteLocalObject: %v", err)
	}

	// Refuses --category browser_auth_profiles at CLI level before even calling API.
	if _, err := runCacheCmd(t, fx.server.URL, false, "clear", "--category", string(prodcap.ProtectedAuthProfilesCategory)); err == nil {
		t.Fatalf("expected error for --category browser_auth_profiles, got nil")
	}

	// Normal `hugo cache clear` clears logs_temp and leaves authFile 100% intact.
	out, err := runCacheCmd(t, fx.server.URL, false, "clear")
	if err != nil {
		t.Fatalf("hugo cache clear: %v", err)
	}
	if !strings.Contains(out, "kept") {
		t.Fatalf("expected auth profiles kept in output:\n%s", out)
	}
	got, err := os.ReadFile(authFile)
	if err != nil || string(got) != string(wantBytes) {
		t.Fatalf("browser_auth_profiles modified by hugo cache clear: err=%v", err)
	}
}

func TestCacheCLI_UsageErrorsNeverEchoSecrets(t *testing.T) {
	secrets := []string{
		"sk-live-super-secret-api-key-9876543210",
		"ghp_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
		"hugo_tok_secret_value_do_not_echo",
	}

	for _, secret := range secrets {
		cases := []struct {
			name string
			args []string
		}{
			{name: "set-cap_size", args: []string{"set-cap", secret}},
			{name: "set-cap_default_tier", args: []string{"set-cap", "2GB", "--default-tier", secret}},
			{name: "clear_category", args: []string{"clear", "--category", secret}},
			{name: "pin_sha", args: []string{"pin", secret}},
			{name: "unpin_sha", args: []string{"unpin", secret}},
			{name: "unknown_subcommand", args: []string{secret}},
			{name: "unknown_flag", args: []string{"set-cap", "--" + secret}},
		}
		for _, tc := range cases {
			t.Run(tc.name+"_"+secret[:8], func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				deps := &core.Deps{
					Stdout: &stdout,
					Stderr: &stderr,
					Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
				}
				cmd := cachecmd.NewCommand(deps)
				cmd.SetOut(&stdout)
				cmd.SetErr(&stderr)
				cmd.SetArgs(tc.args)
				err := cmd.Execute()
				if err == nil {
					t.Fatalf("expected UsageError for args %v, got nil", tc.args)
				}
				var usageErr *core.UsageError
				if !strings.Contains(err.Error(), "hugo cache") && !strings.Contains(err.Error(), "usage:") {
					t.Fatalf("expected usage error message, got %q", err.Error())
				}
				_ = usageErr
				combined := stdout.String() + "\n" + stderr.String() + "\n" + err.Error()
				if strings.Contains(combined, secret) {
					t.Fatalf("CLI output/error leaked raw secret argument %q in:\n%s", secret, combined)
				}
			})
		}
	}
}
