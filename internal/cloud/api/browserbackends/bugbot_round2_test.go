package browserbackends_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	browserrouter "github.com/hugo-ai/hugo/internal/browser/router"
	brwapi "github.com/hugo-ai/hugo/internal/cloud/api/browserbackends"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestBugbotR2_01_ProductionAuditAdapterWritesAuditBeforeMutation verifies
// Round 2 Finding #1 on hugo-cloud's real approvalsAuditAdapter (separateTx):
//   - If audit_events cannot be appended, POST /api/v1/browser/backends,
//     PUT /api/v1/browser/routing, and DELETE /api/v1/browser/backends/{id}
//     fail closed with 500 BEFORE committing any mutation (0 orphaned writes).
//   - Retrying the same Idempotency-Key after audit_events recovers succeeds
//     cleanly and commits both the audit_events row and the mutation.
//   - Pre-checked 409 conflicts do not write phantom audit_events rows.
func TestBugbotR2_01_ProductionAuditAdapterWritesAuditBeforeMutation(t *testing.T) {
	f := setupCloudFixture(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)

	// Seed one existing backend first while audit_events is healthy so we can
	// also test that DELETE fails closed before deleting when audit fails.
	seedRec := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, map[string]any{
		"name":         "Existing Backend",
		"kind":         "chrome-devtools-mcp",
		"runs_on":      "host",
		"endpoint_url": "http://127.0.0.1:9222",
	}, nil)
	if seedRec.Code != http.StatusOK {
		t.Fatalf("seed backend = %d, want 200; body=%s", seedRec.Code, seedRec.Body.String())
	}
	var existing gen.BrowserBackend
	_ = json.Unmarshal(seedRec.Body.Bytes(), &existing)

	// Pre-checked 409 version conflict on PATCH must NOT append a phantom audit row.
	var beforeConflictCount int64
	if err := f.cStore.DB().Table("audit_events").Where("account_id = ?", acmeAccountID).Count(&beforeConflictCount).Error; err != nil {
		t.Fatalf("count audit_events before conflict: %v", err)
	}
	conflictRec := f.doReq(t, http.MethodPatch, "/api/v1/browser/backends/"+existing.Id, acmeAccountID, acmeOwnerID, map[string]any{
		"version": existing.Version + 99,
		"name":    "Stale Version",
	}, nil)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("stale PATCH = %d, want 409; body=%s", conflictRec.Code, conflictRec.Body.String())
	}
	var afterConflictCount int64
	if err := f.cStore.DB().Table("audit_events").Where("account_id = ?", acmeAccountID).Count(&afterConflictCount).Error; err != nil {
		t.Fatalf("count audit_events after conflict: %v", err)
	}
	if afterConflictCount != beforeConflictCount {
		t.Fatalf("stale 409 conflict wrote phantom audit row: before=%d after=%d", beforeConflictCount, afterConflictCount)
	}

	// Simulate an audit_events outage by renaming audit_events temporarily.
	if err := f.cStore.DB().Exec(`ALTER TABLE audit_events RENAME TO audit_events_offline`).Error; err != nil {
		t.Fatalf("disable audit_events table: %v", err)
	}

	// 1. CreateBrowserBackend with Idempotency-Key must fail with 500 BEFORE inserting.
	createHeaders := map[string]string{"Idempotency-Key": "r2-audit-outage-create"}
	createPayload := map[string]any{
		"name":         "Must Not Commit Without Audit",
		"kind":         "chrome-devtools-mcp",
		"runs_on":      "host",
		"endpoint_url": "http://127.0.0.1:9222",
	}
	failCreate := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, createPayload, createHeaders)
	if failCreate.Code != http.StatusInternalServerError {
		t.Fatalf("create during audit outage = %d, want 500; body=%s", failCreate.Code, failCreate.Body.String())
	}

	// Verify only the original seeded backend exists (the failed create never committed!).
	page, err := f.brwStore.Backends().List(ctx, ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("list backends after failed create: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != existing.Id {
		t.Fatalf("mutation committed despite audit failure: got %d backends (%+v), want only %s", len(page.Items), page.Items, existing.Id)
	}

	// 2. PutOrgBrowserRouting during audit outage must fail with 500 BEFORE writing policy.
	failPutOrg := f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, acmeOwnerID, map[string]any{
		"version":          0,
		"mode":             "local_only",
		"offline_fallback": "fail_host_offline",
	}, nil)
	if failPutOrg.Code != http.StatusInternalServerError {
		t.Fatalf("put org routing during audit outage = %d, want 500; body=%s", failPutOrg.Code, failPutOrg.Body.String())
	}
	if _, gerr := f.brwStore.Routing().GetOrgPolicy(ctx); gerr != ports.ErrNotFound {
		t.Fatalf("org routing policy committed despite audit failure: err=%v, want ErrNotFound", gerr)
	}

	// 3. DeleteBrowserBackend during audit outage must fail with 500 BEFORE deleting existing backend.
	failDel := f.doReq(t, http.MethodDelete, "/api/v1/browser/backends/"+existing.Id, acmeAccountID, acmeOwnerID, nil, nil)
	if failDel.Code != http.StatusInternalServerError {
		t.Fatalf("delete during audit outage = %d, want 500; body=%s", failDel.Code, failDel.Body.String())
	}
	if _, gerr := f.brwStore.Backends().Get(ctx, existing.Id); gerr != nil {
		t.Fatalf("existing backend deleted despite audit failure: %v", gerr)
	}

	// Restore audit_events and retry the exact same Idempotency-Key create: must succeed cleanly.
	if err := f.cStore.DB().Exec(`ALTER TABLE audit_events_offline RENAME TO audit_events`).Error; err != nil {
		t.Fatalf("restore audit_events table: %v", err)
	}
	retryCreate := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, createPayload, createHeaders)
	if retryCreate.Code != http.StatusOK {
		t.Fatalf("idempotency retry after audit recovery = %d, want 200; body=%s", retryCreate.Code, retryCreate.Body.String())
	}
	var created gen.BrowserBackend
	_ = json.Unmarshal(retryCreate.Body.Bytes(), &created)

	// Verify both the new backend and its hash-chained audit_events row exist and chain verifies.
	if err := f.auditChain.Verify(ctx, acmeAccountID); err != nil {
		t.Fatalf("auditChain.Verify after recovery failed: %v", err)
	}
	var createAuditCount int64
	if err := f.cStore.DB().Table("audit_events").
		Where("account_id = ? AND action = 'browser_backend.create' AND target = ?", acmeAccountID, created.Id).
		Count(&createAuditCount).Error; err != nil {
		t.Fatalf("count create audit row: %v", err)
	}
	if createAuditCount != 1 {
		t.Fatalf("expected 1 browser_backend.create audit row for %s, got %d", created.Id, createAuditCount)
	}
}

// TestBugbotR2_01_HugodProductionAuditAdapterWritesAuditFirst verifies Round 2
// Finding #1 on hugod's single-connection SQLite (MaxOpenConns=1) WireHugod:
// mutations fail closed with 0 committed rows when audit_events is unavailable
// or ctx is canceled, and succeed with zero SQLite deadlock when healthy.
func TestBugbotR2_01_HugodProductionAuditAdapterWritesAuditFirst(t *testing.T) {
	const installTok = "test-hugod-install-token-r201"
	ctx := context.Background()

	hApp, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		InstallToken:     installTok,
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{localapi.Wire, brwapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = hApp.Close(ctx) })

	// 1. Pre-canceled request context must fail closed BEFORE committing to SQLite.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	canceledReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(`{"name":"Canceled","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`))
	canceledReq = canceledReq.WithContext(cancelCtx)
	canceledReq.Header.Set("Content-Type", "application/json")
	canceledReq.Header.Set("Authorization", "Bearer "+installTok)
	canceledRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(canceledRec, canceledReq)
	if canceledRec.Code == http.StatusOK {
		t.Fatalf("canceled request must not return 200; body=%s", canceledRec.Body.String())
	}

	var backendCount int
	if err := hApp.Store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM browser_backends`).Scan(&backendCount); err != nil {
		t.Fatalf("count browser_backends: %v", err)
	}
	if backendCount != 0 {
		t.Fatalf("expected 0 browser_backends after canceled request, got %d", backendCount)
	}

	// 2. Rename audit_events to simulate audit write failure -> 500 with 0 committed rows.
	if _, err := hApp.Store.DB().ExecContext(ctx, `ALTER TABLE audit_events RENAME TO audit_events_offline`); err != nil {
		t.Fatalf("disable hugod audit_events: %v", err)
	}
	failReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(`{"name":"No Audit","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`))
	failReq.Header.Set("Content-Type", "application/json")
	failReq.Header.Set("Authorization", "Bearer "+installTok)
	failRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusInternalServerError {
		t.Fatalf("hugod create during audit outage = %d, want 500; body=%s", failRec.Code, failRec.Body.String())
	}
	if err := hApp.Store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM browser_backends`).Scan(&backendCount); err != nil {
		t.Fatalf("count browser_backends after outage: %v", err)
	}
	if backendCount != 0 {
		t.Fatalf("hugod committed backend without audit_events row: got %d rows", backendCount)
	}

	// 3. Restore audit_events -> mutation succeeds cleanly with zero SQLite deadlock.
	if _, err := hApp.Store.DB().ExecContext(ctx, `ALTER TABLE audit_events_offline RENAME TO audit_events`); err != nil {
		t.Fatalf("restore hugod audit_events: %v", err)
	}
	okReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(`{"name":"Healthy Audit First","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`))
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("Authorization", "Bearer "+installTok)
	okRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("hugod healthy create = %d, want 200; body=%s", okRec.Code, okRec.Body.String())
	}
}

// TestBugbotR2_02_HugodResolvesLiveBrowserRouterFromApp verifies Round 2
// Finding #2 end-to-end on a real hugod botapp.App:
//   - WireHugod lazily resolves browserrouter.FromApp(a) at request time (even
//     when WireHugod registers before browserrouter.WireWithPolicy), so
//     POST /api/v1/browser/routing/preview runs against the live daemon Router
//     (which honors BROWSER_DEFAULT_MODE and SQLite policies).
//   - SetHugodRouter(a, override) still takes precedence over browserrouter.FromApp(a)
//     for unit tests, and clearing it restores browserrouter.FromApp(a).
//   - When both SetHugodRouter and browserrouter.FromApp(a) are nil, WireHugod
//     avoids a typed-nil interface panic and falls back cleanly to defaultRouter.
func TestBugbotR2_02_HugodResolvesLiveBrowserRouterFromApp(t *testing.T) {
	// BROWSER_DEFAULT_MODE is honored ONLY by the live browserrouter.Router;
	// browserfake.NewRouter ignores it and always defaults to mode=auto.
	t.Setenv(browserrouter.EnvDefaultMode, string(ports.BrowserRoutingModeCloudStealth))

	const installTok = "test-hugod-install-token-r202"
	ctx := context.Background()

	// Register WireHugod BEFORE browserrouter.WireWithPolicy to prove lazy
	// request-time resolution works regardless of registrar order.
	hApp, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		InstallToken:     installTok,
		DisableTelemetry: true,
		Registrars: []func(*botapp.App) error{
			localapi.Wire,
			brwapi.WireHugod,
			func(a *botapp.App) error {
				return browserrouter.WireWithPolicy(a, ports.AllowAllPolicy{})
			},
		},
	})
	if err != nil {
		t.Fatalf("botapp.New(live router): %v", err)
	}
	t.Cleanup(func() { _ = hApp.Close(ctx) })

	if browserrouter.FromApp(hApp) == nil {
		t.Fatal("expected browserrouter.FromApp(hApp) != nil after WireWithPolicy")
	}

	preview := func(app *botapp.App, tok, url string) gen.BrowserRoutingPreviewResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/browser/routing/preview", strings.NewReader(`{"url":"`+url+`","host_online":true}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		app.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("preview = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var out gen.BrowserRoutingPreviewResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode preview: %v", err)
		}
		return out
	}

	// 1. Live browserrouter.FromApp(hApp) is used without calling SetHugodRouter:
	//    it honors BROWSER_DEFAULT_MODE=cloud_stealth -> tier3_cloud_stealth.
	liveResp := preview(hApp, installTok, "https://example.com/app")
	if liveResp.Mode != gen.BrowserRoutingModeCloudStealth || liveResp.Tier != gen.Tier3CloudStealth {
		t.Fatalf("expected live browserrouter.FromApp to honor BROWSER_DEFAULT_MODE=cloud_stealth, got mode=%q tier=%q reason=%v", liveResp.Mode, liveResp.Tier, liveResp.Reason)
	}

	// 2. Live browserrouter.FromApp(hApp) also evaluates persisted org routing
	//    rules written via PUT /api/v1/browser/routing on the same hugod SQLite DB.
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/browser/routing", strings.NewReader(`{
		"version": 0,
		"mode": "local_only",
		"offline_fallback": "fail_host_offline",
		"rules": [
			{"priority": 10, "domain_pattern": "*.corp.internal", "mode": "local_only", "offline_fallback": "fail_host_offline", "locked": true}
		]
	}`))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("Authorization", "Bearer "+installTok)
	putRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("put org routing = %d, want 200; body=%s", putRec.Code, putRec.Body.String())
	}
	ruleResp := preview(hApp, installTok, "https://portal.corp.internal/login")
	if ruleResp.Mode != gen.BrowserRoutingModeLocalOnly || ruleResp.MatchedScope == nil || *ruleResp.MatchedScope != browserrouter.ScopeOrgLockedRule {
		t.Fatalf("expected live browserrouter to match org_locked_rule in local_only mode, got mode=%q scope=%v", ruleResp.Mode, ruleResp.MatchedScope)
	}

	// 3. Explicit SetHugodRouter override takes precedence over browserrouter.FromApp(hApp).
	brwapi.SetHugodRouter(hApp, stubBrowserRouter{reason: "test-override-precedence"})
	overrideResp := preview(hApp, installTok, "https://example.com/app")
	if overrideResp.Reason == nil || *overrideResp.Reason != "test-override-precedence" {
		t.Fatalf("expected SetHugodRouter override to take precedence, got reason=%v", overrideResp.Reason)
	}

	// 4. Clearing SetHugodRouter restores live browserrouter.FromApp(hApp).
	brwapi.SetHugodRouter(hApp, nil)
	restoredResp := preview(hApp, installTok, "https://portal.corp.internal/login")
	if restoredResp.MatchedScope == nil || *restoredResp.MatchedScope != browserrouter.ScopeOrgLockedRule {
		t.Fatalf("expected clearing SetHugodRouter to restore live browserrouter.FromApp, got scope=%v", restoredResp.MatchedScope)
	}

	// 5. Fallback when BOTH SetHugodRouter and browserrouter.FromApp are nil
	//    must NOT panic on typed-nil *browserrouter.Router and must fall back
	//    to defaultRouter (browserfake.NewRouter, which defaults to mode=auto).
	fallbackTok := "test-hugod-install-token-r202-fallback"
	fallbackApp, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		InstallToken:     fallbackTok,
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{localapi.Wire, brwapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New(fallback): %v", err)
	}
	t.Cleanup(func() { _ = fallbackApp.Close(ctx) })

	if browserrouter.FromApp(fallbackApp) != nil {
		t.Fatal("expected browserrouter.FromApp(fallbackApp) == nil")
	}
	fbResp := preview(fallbackApp, fallbackTok, "https://example.com/app")
	if fbResp.Mode != gen.BrowserRoutingModeAuto {
		t.Fatalf("expected fallback defaultRouter to return mode=auto when FromApp is nil, got mode=%q", fbResp.Mode)
	}
}
