package prompts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	promptreg "github.com/hugo-ai/hugo/internal/agent/prompts/registry"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	promptpackapi "github.com/hugo-ai/hugo/internal/cloud/api/promptpack"
	promptsapi "github.com/hugo-ai/hugo/internal/cloud/api/prompts"
	"github.com/hugo-ai/hugo/internal/httpx"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcctAcme   = "01J0000000000000000000ACME"
	testAcctGlobex = "01J0000000000000000000GLOB"
	testOwnerAcme  = "01J00000000000000000ACME01"
	testMemberAcme = "01J00000000000000000ACME03"
	testViewerAcme = "01J00000000000000000ACME04"
	testOwnerGlob  = "01J00000000000000000GLOB01"
	testOperator   = "01J00000000000000000PLAT01"
	testBotAtlas   = "01J0SEED0000000000000B0T01"
)

type recordingAuditSink struct {
	mu      sync.Mutex
	entries []policyaudit.Entry
}

func (r *recordingAuditSink) Record(_ context.Context, entry policyaudit.Entry) (approvals.AuditEvent, error) {
	r.mu.Lock()
	r.entries = append(r.entries, entry)
	r.mu.Unlock()
	return approvals.AuditEvent{}, nil
}

type testEnv struct {
	store    *promptstore.Store
	resolver *promptreg.Resolver
	handler  *promptsapi.Handler
	router   http.Handler
	bus      *fakes.MemoryBus
	audit    *recordingAuditSink
	clk      *fakes.FakeClock
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     "file:" + t.TempDir() + "/prompts.db?_pragma=foreign_keys(1)",
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })
	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("cStore.Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load policy.csv: %v", err)
	}

	store, err := promptstore.NewFromGORM(cStore.DB(), promptstore.DialectSQLite, promptstore.WithClock(clk))
	if err != nil {
		t.Fatalf("NewFromGORM: %v", err)
	}
	if err := store.AutoMigrate(ctx); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	enf, err := authzenforcer.New(authzenforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(testOwnerAcme), "role:owner", authzenforcer.DomainForAccount(testAcctAcme))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(testMemberAcme), "role:member", authzenforcer.DomainForAccount(testAcctAcme))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(testViewerAcme), "role:viewer", authzenforcer.DomainForAccount(testAcctAcme))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(testOwnerGlob), "role:owner", authzenforcer.DomainForAccount(testAcctGlobex))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(testOperator), "role:operator", authzenforcer.PlatformDomain)

	bus := fakes.NewMemoryBus(clk)
	auditSink := &recordingAuditSink{}
	idemRepo := fakes.NewMemoryRepo(
		httpx.IdempotencyRecordID,
		fakes.WithClone(httpx.CloneIdempotencyRecord),
	)
	res := promptreg.New(store)
	h, err := promptsapi.NewHandler(promptsapi.Config{
		Store:           store,
		Resolver:        res,
		Bus:             bus,
		Audit:           auditSink,
		IdempotencyRepo: idemRepo,
		Enforcer:        enf,
		Clock:           clk,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerFromMux(promptsapi.WrapServer(gen.Unimplemented{}, h), r)

	return &testEnv{
		store:    store,
		resolver: res,
		handler:  h,
		router:   r,
		bus:      bus,
		audit:    auditSink,
		clk:      clk,
	}
}

func (e *testEnv) doJSONWithHeaders(t *testing.T, method, path string, p authzenforcer.Principal, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req = req.WithContext(authzenforcer.WithPrincipal(req.Context(), p))
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) doJSON(t *testing.T, method, path string, p authzenforcer.Principal, body any) *httptest.ResponseRecorder {
	return e.doJSONWithHeaders(t, method, path, p, body, nil)
}

func acmeOwner() authzenforcer.Principal {
	return authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(testOwnerAcme),
		UserID:    testOwnerAcme,
		AccountID: testAcctAcme,
	}
}

func acmeMember() authzenforcer.Principal {
	return authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(testMemberAcme),
		UserID:    testMemberAcme,
		AccountID: testAcctAcme,
	}
}

func acmeViewer() authzenforcer.Principal {
	return authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(testViewerAcme),
		UserID:    testViewerAcme,
		AccountID: testAcctAcme,
	}
}

func globexOwner() authzenforcer.Principal {
	return authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(testOwnerGlob),
		UserID:    testOwnerGlob,
		AccountID: testAcctGlobex,
	}
}

func platformOp() authzenforcer.Principal {
	return authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(testOperator),
		UserID:    testOperator,
		AccountID: "01J0000000000000000000PLAT",
	}
}

// TestAC1_OverrideResolutionAccountAndBot verifies AC1: an account override
// and a bot override for the same slot resolve so the bot override wins and
// effective reports both layers (plus builtin platform base).
func TestAC1_OverrideResolutionAccountAndBot(t *testing.T) {
	env := newTestEnv(t)

	// 1. Account override (replace) on turn.clock.
	rec := env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides", acmeOwner(), map[string]any{
		"scope_kind": "account",
		"scope_id":   "",
		"slot_id":    "turn.clock",
		"mode":       "replace",
		"template":   "Account clock: {{.Clock.TZ}}",
		"note":       "account clock rule",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create account override status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var acctOv gen.PromptOverride
	_ = json.Unmarshal(rec.Body.Bytes(), &acctOv)

	rec = env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides/"+acctOv.Id+"/activate", acmeOwner(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate account override status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 2. Bot override (replace) on turn.clock for atlas.
	rec = env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides", acmeOwner(), map[string]any{
		"scope_kind": "bot",
		"scope_id":   testBotAtlas,
		"slot_id":    "turn.clock",
		"mode":       "replace",
		"template":   "Atlas clock ({{.Clock.TZ}}): business hours 09:00-17:00",
		"note":       "atlas clock rule",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create bot override status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var botOv gen.PromptOverride
	_ = json.Unmarshal(rec.Body.Bytes(), &botOv)

	rec = env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides/"+botOv.Id+"/activate", acmeOwner(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate bot override status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 3. GET /api/v1/prompt-slots/turn.clock/effective?bot_id=... reports both layers and bot wins.
	rec = env.doJSON(t, http.MethodGet, "/api/v1/prompt-slots/turn.clock/effective?bot_id="+testBotAtlas, acmeOwner(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getEffectivePromptSlot status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var eff gen.PromptEffectiveSlot
	_ = json.Unmarshal(rec.Body.Bytes(), &eff)
	if eff.Template == nil || !strings.Contains(*eff.Template, "Atlas clock") {
		t.Fatalf("expected bot override to win, got template = %v", eff.Template)
	}
	if len(eff.Layers) != 3 {
		t.Fatalf("expected 3 layers (builtin platform + account + bot), got %d: %+v", len(eff.Layers), eff.Layers)
	}
	if eff.Layers[1].Level != "account" || eff.Layers[2].Level != "bot" {
		t.Fatalf("unexpected layer order: %+v", eff.Layers)
	}

	// 4. DB-backed collab.PromptResolver renders the winning bot override.
	ctx := ports.WithAccount(context.Background(), testAcctAcme)
	rendered, err := env.resolver.Render(ctx, collab.PromptScope{BotID: testBotAtlas}, "turn.clock", map[string]any{
		"Clock": map[string]any{"TZ": "America/New_York"},
	})
	if err != nil {
		t.Fatalf("resolver.Render: %v", err)
	}
	if rendered.Text != "Atlas clock (America/New_York): business hours 09:00-17:00" {
		t.Fatalf("rendered text = %q", rendered.Text)
	}
}

// TestAC2_RevertVersionPreservesHistory verifies AC2: reverting an override
// from revision 3 to revision 1 makes revision 4 active with the exact text
// of revision 1 while preserving all 4 immutable revisions in history.
func TestAC2_RevertVersionPreservesHistory(t *testing.T) {
	env := newTestEnv(t)

	// Rev 1 (draft).
	rec := env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides", acmeOwner(), map[string]any{
		"scope_kind": "bot",
		"scope_id":   testBotAtlas,
		"slot_id":    "turn.clock",
		"mode":       "append",
		"template":   "Rev1 wording ({{.Clock.TZ}}).",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rev1 status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var ov gen.PromptOverride
	_ = json.Unmarshal(rec.Body.Bytes(), &ov)
	if ov.Version != 1 {
		t.Fatalf("initial version = %d, want 1", ov.Version)
	}

	// Rev 2 (edit draft with expected_version=1).
	rec = env.doJSON(t, http.MethodPatch, "/api/v1/prompt-overrides/"+ov.Id, acmeOwner(), map[string]any{
		"template":         "Rev2 wording ({{.Clock.TZ}}).",
		"expected_version": 1,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch rev2 status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// Optimistic concurrency conflict check: stale expected_version=1 returns 409.
	conflictRec := env.doJSON(t, http.MethodPatch, "/api/v1/prompt-overrides/"+ov.Id, acmeOwner(), map[string]any{
		"template":         "Stale edit",
		"expected_version": 1,
	})
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("stale expected_version status = %d, want 409", conflictRec.Code)
	}

	// Rev 3 (activate).
	rec = env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides/"+ov.Id+"/activate", acmeOwner(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate rev3 status = %d, body = %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ov)
	if ov.Version != 3 || ov.Status != "active" {
		t.Fatalf("after activate: version=%d status=%s, want 3/active", ov.Version, ov.Status)
	}

	// Revert to rev 1 -> rev 4 active with rev 1 text.
	rec = env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides/"+ov.Id+"/revert", acmeOwner(), map[string]any{
		"version": 1,
		"note":    "revert to rev 1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("revert status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var reverted gen.PromptOverride
	_ = json.Unmarshal(rec.Body.Bytes(), &reverted)
	if reverted.Version != 4 || reverted.Status != "active" {
		t.Fatalf("reverted version=%d status=%s, want 4/active", reverted.Version, reverted.Status)
	}
	if reverted.Template == nil || *reverted.Template != "Rev1 wording ({{.Clock.TZ}})." {
		t.Fatalf("reverted template = %v, want rev 1 text", reverted.Template)
	}

	// Revision history keeps all 4 revisions (newest first: 4, 3, 2, 1).
	rec = env.doJSON(t, http.MethodGet, "/api/v1/prompt-overrides/"+ov.Id+"/revisions", acmeOwner(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list revisions status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var revList gen.PromptOverrideRevisionList
	_ = json.Unmarshal(rec.Body.Bytes(), &revList)
	if len(revList.Items) != 4 {
		t.Fatalf("revisions count = %d, want 4", len(revList.Items))
	}
	if revList.Items[0].Version != 4 || revList.Items[3].Version != 1 {
		t.Fatalf("unexpected revision order: %+v", revList.Items)
	}
}

// TestAC3_RBACAndCrossTenantIsolation verifies AC3: caller without prompt:write
// gets 403, cross-tenant override id gets 404, and platform ops require operator.
func TestAC3_RBACAndCrossTenantIsolation(t *testing.T) {
	env := newTestEnv(t)

	// Viewer has prompt:read (200 on listPromptSlots), NOT prompt:write (403 on create).
	if rec := env.doJSON(t, http.MethodGet, "/api/v1/prompt-slots", acmeViewer(), nil); rec.Code != http.StatusOK {
		t.Fatalf("viewer listPromptSlots status = %d, want 200", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides", acmeViewer(), map[string]any{
		"scope_kind": "bot",
		"scope_id":   testBotAtlas,
		"slot_id":    "turn.clock",
		"mode":       "append",
		"template":   "Viewer attempt",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer createPromptOverride status = %d, want 403", rec.Code)
	}

	// Member has prompt:write (can create bot override) but NOT prompt:admin (403 on account scope or locked slot).
	if rec := env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides", acmeMember(), map[string]any{
		"scope_kind": "account",
		"scope_id":   "",
		"slot_id":    "core.org_rules",
		"mode":       "append",
		"template":   "Member account attempt",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("member account override status = %d, want 403", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides", acmeMember(), map[string]any{
		"scope_kind": "bot",
		"scope_id":   testBotAtlas,
		"slot_id":    "core.safety",
		"mode":       "append",
		"template":   "Member locked slot attempt",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("member locked slot override status = %d, want 403", rec.Code)
	}

	// Owner creates an override in acme.
	rec := env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides", acmeOwner(), map[string]any{
		"scope_kind": "bot",
		"scope_id":   testBotAtlas,
		"slot_id":    "turn.clock",
		"mode":       "append",
		"template":   "Acme private rule",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("acme create status = %d", rec.Code)
	}
	var acmeOv gen.PromptOverride
	_ = json.Unmarshal(rec.Body.Bytes(), &acmeOv)

	// Globex owner attempting to read/edit/activate/archive/revert acme override gets 404.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/prompt-overrides/" + acmeOv.Id, nil},
		{http.MethodPatch, "/api/v1/prompt-overrides/" + acmeOv.Id, map[string]any{"template": "hijack"}},
		{http.MethodPost, "/api/v1/prompt-overrides/" + acmeOv.Id + "/activate", nil},
		{http.MethodDelete, "/api/v1/prompt-overrides/" + acmeOv.Id, nil},
		{http.MethodGet, "/api/v1/prompt-overrides/" + acmeOv.Id + "/revisions", nil},
		{http.MethodPost, "/api/v1/prompt-overrides/" + acmeOv.Id + "/revert", map[string]any{"version": 1}},
	} {
		cross := env.doJSON(t, tc.method, tc.path, globexOwner(), tc.body)
		if cross.Code != http.StatusNotFound {
			t.Errorf("cross-tenant %s %s status = %d, want 404", tc.method, tc.path, cross.Code)
		}
	}

	// Platform endpoints: acme owner gets 403, platform operator gets 200.
	if rec := env.doJSON(t, http.MethodPut, "/api/v1/platform/prompt-overrides/core.model_guidance", acmeOwner(), map[string]any{
		"mode":     "append",
		"template": "Non-operator attempt",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("non-operator putPlatformPromptOverride status = %d, want 403", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPut, "/api/v1/platform/prompt-overrides/core.model_guidance", platformOp(), map[string]any{
		"mode":     "append",
		"template": "Platform operator guidance.",
	}); rec.Code != http.StatusOK {
		t.Fatalf("operator putPlatformPromptOverride status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := env.doJSON(t, http.MethodGet, "/api/v1/platform/prompt-overrides", platformOp(), nil); rec.Code != http.StatusOK {
		t.Fatalf("operator listPlatformPromptOverrides status = %d", rec.Code)
	}
}

// TestAC4_SecretScrubberRefuses422 verifies AC4: saving a template containing
// secret-looking material fails with 422 problem+json and persists nothing.
func TestAC4_SecretScrubberRefuses422(t *testing.T) {
	env := newTestEnv(t)

	rec := env.doJSON(t, http.MethodPost, "/api/v1/prompt-overrides", acmeOwner(), map[string]any{
		"scope_kind": "bot",
		"scope_id":   testBotAtlas,
		"slot_id":    "turn.clock",
		"mode":       "append",
		"template":   "Always call API with sk-ant-api03-SUPERSECRETVALUE1234567890",
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("secret template status = %d, want 422; body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}

	// Verify nothing was stored in the database.
	listRec := env.doJSON(t, http.MethodGet, "/api/v1/prompt-overrides", acmeOwner(), nil)
	var list gen.PromptOverrideList
	_ = json.Unmarshal(listRec.Body.Bytes(), &list)
	if len(list.Items) != 0 {
		t.Fatalf("expected 0 stored overrides after 422 refusal, got %d", len(list.Items))
	}
}

func TestPlatformPutWithIdempotencyKey(t *testing.T) {
	env := newTestEnv(t)
	body := map[string]any{
		"mode":     "append",
		"template": "Platform operator guidance for idempotent PUT.",
	}
	headers := map[string]string{httpx.HeaderIdempotencyKey: "platform-put-idem-001"}

	rec1 := env.doJSONWithHeaders(t, http.MethodPut, "/api/v1/platform/prompt-overrides/core.model_guidance", platformOp(), body, headers)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first PUT status = %d, want 200; body = %s", rec1.Code, rec1.Body.String())
	}
	var ov1 gen.PromptOverride
	if err := json.Unmarshal(rec1.Body.Bytes(), &ov1); err != nil {
		t.Fatalf("decode first response: %v", err)
	}

	// Replay with identical Idempotency-Key returns cached response without bumping version.
	rec2 := env.doJSONWithHeaders(t, http.MethodPut, "/api/v1/platform/prompt-overrides/core.model_guidance", platformOp(), body, headers)
	if rec2.Code != http.StatusOK {
		t.Fatalf("replay PUT status = %d, want 200; body = %s", rec2.Code, rec2.Body.String())
	}
	var ov2 gen.PromptOverride
	if err := json.Unmarshal(rec2.Body.Bytes(), &ov2); err != nil {
		t.Fatalf("decode replay response: %v", err)
	}
	if ov1.Id != ov2.Id || ov1.Version != ov2.Version {
		t.Fatalf("idempotent replay did not return same override: %+v vs %+v", ov1, ov2)
	}

	// Audit entry must carry a non-wildcard account ("platform", never "*").
	env.audit.mu.Lock()
	entries := append([]policyaudit.Entry(nil), env.audit.entries...)
	env.audit.mu.Unlock()
	if len(entries) != 1 {
		t.Fatalf("expected exactly 1 audit entry across original+replay, got %d", len(entries))
	}
	if entries[0].AccountID == "" || entries[0].AccountID == "*" {
		t.Fatalf("platform audit account must not be empty or wildcard; got %q", entries[0].AccountID)
	}
}

func TestIdempotencyKey128CharsAccepted(t *testing.T) {
	env := newTestEnv(t)
	key128 := strings.Repeat("K", httpx.MaxIdempotencyKeyLength)
	body := map[string]any{
		"scope_kind": "bot",
		"scope_id":   testBotAtlas,
		"slot_id":    "turn.clock",
		"mode":       "append",
		"template":   "128-char idempotency key test",
	}
	headers := map[string]string{httpx.HeaderIdempotencyKey: key128}

	rec1 := env.doJSONWithHeaders(t, http.MethodPost, "/api/v1/prompt-overrides", acmeOwner(), body, headers)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("128-char Idempotency-Key status = %d, want 201; body = %s", rec1.Code, rec1.Body.String())
	}
	rec2 := env.doJSONWithHeaders(t, http.MethodPost, "/api/v1/prompt-overrides", acmeOwner(), body, headers)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("128-char Idempotency-Key replay status = %d, want 201; body = %s", rec2.Code, rec2.Body.String())
	}
	if rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("replay body mismatch:\n1: %s\n2: %s", rec1.Body.String(), rec2.Body.String())
	}
}

func TestIdempotencyKeyWhitespaceRejected(t *testing.T) {
	env := newTestEnv(t)
	body := map[string]any{
		"scope_kind": "bot",
		"scope_id":   testBotAtlas,
		"slot_id":    "turn.clock",
		"mode":       "append",
		"template":   "Whitespace key rejection test",
	}

	for _, tc := range []struct {
		name string
		key  string
	}{
		{"whitespace_only", "   "},
		{"embedded_space", "bad key value"},
		{"too_long_129", strings.Repeat("x", httpx.MaxIdempotencyKeyLength+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.doJSONWithHeaders(t, http.MethodPost, "/api/v1/prompt-overrides", acmeOwner(), body, map[string]string{
				httpx.HeaderIdempotencyKey: tc.key,
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("key %q status = %d, want 400; body = %s", tc.key, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestWireHugodRegistersBundle(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)

	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		DisableTelemetry: true,
		InstallToken:     "test-hugod-token",
		Clock:            clk,
		Bus:              bus,
		Registrars: []func(*botapp.App) error{
			promptsapi.WireHugod,
			promptpackapi.WireHugod,
		},
	})
	if err != nil {
		t.Fatalf("botapp.New with WireHugod: %v", err)
	}

	bundle := promptsapi.ForHugodApp(a)
	if bundle == nil || bundle.Store == nil || bundle.Resolver == nil {
		t.Fatalf("ForHugodApp(a) = %+v, want non-nil Store and Resolver", bundle)
	}
	renders := promptpackapi.RendersForHugodApp(a)
	if renders == nil {
		t.Fatalf("RendersForHugodApp(a) = nil, want non-nil *promptrenders.Store")
	}

	if err := a.Close(ctx); err != nil {
		t.Fatalf("a.Close: %v", err)
	}
	if promptsapi.ForHugodApp(a) != nil {
		t.Fatalf("ForHugodApp(a) was not cleaned up on Close")
	}
	if promptpackapi.RendersForHugodApp(a) != nil {
		t.Fatalf("RendersForHugodApp(a) was not cleaned up on Close")
	}
}
