package bots_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	botsapi "github.com/hugo-ai/hugo/internal/cloud/api/bots"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

type recordingAuditor struct {
	mu     sync.Mutex
	events []enforcer.RefusalAuditEvent
}

func (a *recordingAuditor) RecordAuthzRefusal(_ context.Context, ev enforcer.RefusalAuditEvent) error {
	a.mu.Lock()
	a.events = append(a.events, ev)
	a.mu.Unlock()
	return nil
}

func (a *recordingAuditor) snapshot() []enforcer.RefusalAuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]enforcer.RefusalAuditEvent, len(a.events))
	copy(out, a.events)
	return out
}

type capturingForwarder struct {
	mu       sync.Mutex
	deviceID string
	body     []byte
	headers  http.Header
	calls    int
}

func (f *capturingForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls++
	f.deviceID = deviceID
	f.body = raw
	f.headers = r.Header.Clone()
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"forwarded":true}`))
	return nil
}

type staticDeviceResolver struct {
	deviceID string
	err      error
}

func (d staticDeviceResolver) ResolveDevice(_ context.Context, _ botsstore.Bot) (string, error) {
	return d.deviceID, d.err
}

type staticEntitlementChecker struct {
	limit int
}

func (c staticEntitlementChecker) CheckMaxBots(_ context.Context, _ string, activeBotCount int) (int, bool, error) {
	if c.limit <= 0 {
		return 0, false, nil
	}
	return c.limit, activeBotCount >= c.limit, nil
}

type failingCommands struct {
	err   error
	calls atomic.Int64
}

func (f *failingCommands) Enqueue(_ context.Context, _, _ string, _ json.RawMessage) (ports.Command, error) {
	f.calls.Add(1)
	return ports.Command{}, f.err
}

// plainGrantRepo wraps a MemoryRepo without exposing ListByBot / ReplaceForBot
// AND deliberately ignores repo-side Filter["bot_id"] to exercise paginated
// Go-side fallback loops.
type plainGrantRepo struct {
	inner *fakes.MemoryRepo[botsstore.BotGrant]
}

func (r *plainGrantRepo) Get(ctx context.Context, id string) (botsstore.BotGrant, error) {
	return r.inner.Get(ctx, id)
}
func (r *plainGrantRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[botsstore.BotGrant], error) {
	opts.Filter = nil
	return r.inner.List(ctx, opts)
}
func (r *plainGrantRepo) Put(ctx context.Context, item botsstore.BotGrant) error {
	return r.inner.Put(ctx, item)
}
func (r *plainGrantRepo) Delete(ctx context.Context, id string) error {
	return r.inner.Delete(ctx, id)
}

// nonVersionedBotRepo wraps MemoryRepo without exposing VersionedRepo so we can
// test fallback optimistic concurrency checks and deterministic error mapping.
type nonVersionedBotRepo struct {
	inner     *fakes.MemoryRepo[botsstore.Bot]
	forcedErr error
}

func (r *nonVersionedBotRepo) Get(ctx context.Context, id string) (botsstore.Bot, error) {
	return r.inner.Get(ctx, id)
}
func (r *nonVersionedBotRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[botsstore.Bot], error) {
	return r.inner.List(ctx, opts)
}
func (r *nonVersionedBotRepo) Put(ctx context.Context, item botsstore.Bot) error {
	if r.forcedErr != nil {
		return r.forcedErr
	}
	return r.inner.Put(ctx, item)
}
func (r *nonVersionedBotRepo) Delete(ctx context.Context, id string) error {
	if r.forcedErr != nil {
		return r.forcedErr
	}
	return r.inner.Delete(ctx, id)
}

// TestBugbotR1_01_CasbinFailClosedDomainAndAudit verifies Finding #1:
//   - Cloud server fails closed (503) when enforcer is nil.
//   - Cloud server fails closed (401) when principal is absent.
//   - Cross-tenant mismatch is rejected FIRST via RejectCrossTenant (404 + audit).
//   - Unauthorized caller in domain `acct:<id>` gets 403 + RecordAuthzRefusal audit.
//   - WireApp lazily resolves Enforcer & Forwarder registered AFTER botsapi.WireApp.
func TestBugbotR1_01_CasbinFailClosedDomainAndAudit(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
	botRepo := fakes.NewMemoryRepo(
		func(b botsstore.Bot) string { return b.ID },
		fakes.WithVersionCheck(func(b botsstore.Bot) int64 { return b.Version }),
	)
	grantRepo := fakes.NewMemoryRepo(func(g botsstore.BotGrant) string { return g.ID })

	// 1. Nil enforcer in cloud mode -> fail closed 503.
	srvNoEnf, err := botsapi.NewServer(botsapi.Config{
		Bots:   botRepo,
		Grants: grantRepo,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil).
		WithContext(ports.WithAccount(ctx, acmeAccountID))
	srvNoEnf.ListBots(rec, req, gen.ListBotsParams{})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil enforcer status=%d want 503; body=%s", rec.Code, rec.Body.String())
	}

	// Build real Casbin enforcer backed by seeded SQLite casbin_rule + config/casbin/policy.csv.
	fx := setupSeededCloudApp(t, nil)
	rawEnf, ok := fx.cloudApp.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("authz.enforcer missing from seeded cloudApp")
	}
	enf := rawEnf.(*enforcer.Enforcer)
	aud := &recordingAuditor{}
	srv, err := botsapi.NewServer(botsapi.Config{
		Bots:     botRepo,
		Grants:   grantRepo,
		Enforcer: enf,
		Auditor:  aud,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewServer with enforcer: %v", err)
	}

	// 2. Missing principal -> 401.
	rec401 := httptest.NewRecorder()
	req401 := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil).
		WithContext(ports.WithAccount(ctx, acmeAccountID))
	srv.ListBots(rec401, req401, gen.ListBotsParams{})
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("missing principal status=%d want 401", rec401.Code)
	}

	// 3. Cross-tenant mismatch -> RejectCrossTenant 404 + audit.
	rec404 := httptest.NewRecorder()
	crossCtx := ports.WithAccount(ctx, acmeAccountID)
	crossCtx = enforcer.WithPrincipal(crossCtx, enforcer.Principal{
		Subject:   enforcer.SubjectForUser(acmeViewerID),
		UserID:    acmeViewerID,
		AccountID: globexAccountID,
	})
	req404 := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil).WithContext(crossCtx)
	srv.ListBots(rec404, req404, gen.ListBotsParams{})
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant principal mismatch status=%d want 404; body=%s", rec404.Code, rec404.Body.String())
	}

	// 4. Viewer allowed on bot:read in domain acct:<acme>, denied 403 + audit on bot:write.
	viewerCtx := ports.WithAccount(ctx, acmeAccountID)
	viewerCtx = enforcer.WithPrincipal(viewerCtx, enforcer.Principal{
		Subject:   enforcer.SubjectForUser(acmeViewerID),
		UserID:    acmeViewerID,
		AccountID: acmeAccountID,
	})
	recRead := httptest.NewRecorder()
	srv.ListBots(recRead, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil).WithContext(viewerCtx), gen.ListBotsParams{})
	if recRead.Code != http.StatusOK {
		t.Fatalf("viewer ListBots in acct:<id> domain status=%d want 200; body=%s", recRead.Code, recRead.Body.String())
	}

	recWrite := httptest.NewRecorder()
	reqWrite := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"Denied"}`)).WithContext(viewerCtx)
	srv.CreateBot(recWrite, reqWrite, gen.CreateBotParams{})
	if recWrite.Code != http.StatusForbidden {
		t.Fatalf("viewer CreateBot status=%d want 403; body=%s", recWrite.Code, recWrite.Body.String())
	}

	events := aud.snapshot()
	var sawCrossTenant, sawCasbinDeny bool
	for _, ev := range events {
		if ev.Reason == "cross_tenant" && ev.Status == http.StatusNotFound {
			sawCrossTenant = true
		}
		if ev.Reason == "casbin_deny" && ev.Status == http.StatusForbidden {
			sawCasbinDeny = true
		}
	}
	if !sawCrossTenant || !sawCasbinDeny {
		t.Fatalf("expected both cross_tenant and casbin_deny audit events; got %+v", events)
	}

	// 5. Lazy WireApp: botsapi.WireApp registered BEFORE authz.enforcer and Forwarder.
	lateFwd := &capturingForwarder{}
	lateApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("bots.bots", botRepo)
				a.Repos.Register("bots.grants", grantRepo)
			},
			botsapi.WireApp,
			func(a *app.App) {
				// Registered AFTER botsapi.WireApp!
				a.Repos.Register("authz.enforcer", enf)
				a.Forwarder = lateFwd
			},
		),
	)
	if err != nil {
		t.Fatalf("app.New lazy wiring: %v", err)
	}
	t.Cleanup(func() { _ = lateApp.Close(context.Background()) })

	recLazy := httptest.NewRecorder()
	lateApp.Server.ListBots(recLazy, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil).WithContext(viewerCtx), gen.ListBotsParams{})
	if recLazy.Code != http.StatusOK {
		t.Fatalf("lazy WireApp ListBots status=%d want 200; body=%s", recLazy.Code, recLazy.Body.String())
	}
}

// TestBugbotR1_02_RoleScopedModelPolicyStripsPrefixAndMultiRole verifies Finding #2:
//   - Casbin `role:` prefix is stripped before resolving role-scoped model policies.
//   - Multi-role callers evaluate policies across ALL assigned roles.
func TestBugbotR1_02_RoleScopedModelPolicyStripsPrefixAndMultiRole(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	// Add a role-scoped policy ONLY for "member" (not "owner" or "admin").
	memberPol := modelselect.DefaultUnrestrictedPolicy(acmeAccountID)
	memberPol.ID = "01J000000000000000P01R01E1"
	memberPol.RoleName = "member"
	memberPol.LockMode = modelselect.LockModeCloudAutoOnly
	memberPol.Version = 1
	if err := fx.modelPolicies.PutIfVersion(acmeCtx, memberPol, 0); err != nil {
		t.Fatalf("PutIfVersion member policy: %v", err)
	}

	// 1. member@acme.test carries Casbin role "role:member" -> manual mode must be denied 403!
	memberTok := mintToken(t, "member@acme.test", "acme")
	resp, raw := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", memberTok, nil, map[string]any{
		"name": "Member Manual Attempt",
		"default_selection": map[string]any{
			"mode":      "manual",
			"model_ref": "cloud:anthropic/claude-sonnet-4-6",
		},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("role-scoped member policy bypassed: status=%d want 403; body=%s", resp.StatusCode, string(raw))
	}
	var prob httpx.Problem
	_ = json.Unmarshal(raw, &prob)
	if prob.Code != botsapi.CodeModelPolicyViolation {
		t.Fatalf("problem code=%q want %q", prob.Code, botsapi.CodeModelPolicyViolation)
	}

	// 2. owner@acme.test (no member role) is allowed manual mode.
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	ownerResp, ownerRaw := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{
		"name": "Owner Manual Allowed",
		"default_selection": map[string]any{
			"mode":      "manual",
			"model_ref": "cloud:anthropic/claude-sonnet-4-6",
		},
	})
	if ownerResp.StatusCode != http.StatusOK {
		t.Fatalf("owner without member policy status=%d want 200; body=%s", ownerResp.StatusCode, string(ownerRaw))
	}

	// 3. Multi-role user: give admin@acme.test BOTH role:admin AND role:member in Casbin.
	//    Even though role:admin is listed first, the role:member policy must STILL be enforced!
	rawEnf, ok := fx.cloudApp.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("authz.enforcer missing")
	}
	enf := rawEnf.(*enforcer.Enforcer)
	if _, err := enf.Synced().AddGroupingPolicy(enforcer.SubjectForUser(acmeAdminID), "role:member", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy multi-role: %v", err)
	}
	adminTok := mintToken(t, "admin@acme.test", "acme")
	multiResp, multiRaw := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", adminTok, nil, map[string]any{
		"name": "Multi-Role Manual Attempt",
		"default_selection": map[string]any{
			"mode":      "manual",
			"model_ref": "cloud:anthropic/claude-sonnet-4-6",
		},
	})
	if multiResp.StatusCode != http.StatusForbidden {
		t.Fatalf("multi-role policy bypassed: status=%d want 403; body=%s", multiResp.StatusCode, string(multiRaw))
	}
}

// TestBugbotR1_03_CR010ProfileLockedOmittedNullAndPrivateUserProfile verifies Finding #3:
//   - Omitting or passing null `default_selection` on CreateBot / ImportBot / UpdateBot
//     cannot bypass `LockModeProfileLocked`.
//   - Nil ModelProfiles fails closed (503) when a profile_id is supplied.
//   - Private `ProfileScopeUser` profile owned by another user in the same tenant returns 404.
func TestBugbotR1_03_CR010ProfileLockedOmittedNullAndPrivateUserProfile(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	memberTok := mintToken(t, "member@acme.test", "acme")

	// 1. Seed a private user-scoped profile owned by owner@acme.test.
	const acmeProfileID = "prof-acme-adaptive"
	privateProfID := "01J00000000000000000PR0F01"
	if err := fx.modelProfiles.PutIfVersion(acmeCtx, modelselect.ModelProfile{
		ID:                     privateProfID,
		AccountID:              acmeAccountID,
		Scope:                  modelselect.ProfileScopeUser,
		OwnerUserID:            acmeOwnerID,
		Slug:                   "owner-private",
		Name:                   "Owner Private Profile",
		Instructions:           "concise",
		FallbackModelRef:       "cloud:google/gemini-4-neon",
		DefaultReasoningEffort: modelselect.ReasoningEffortAuto,
		Version:                1,
	}, 0); err != nil {
		t.Fatalf("PutIfVersion private profile: %v", err)
	}

	// member@acme.test referencing owner's private ProfileScopeUser -> 404!
	privDenyResp, privDenyRaw := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", memberTok, nil, map[string]any{
		"name": "Steal Private Profile",
		"default_selection": map[string]any{
			"mode":       "profile",
			"profile_id": privateProfID,
		},
	})
	if privDenyResp.StatusCode != http.StatusNotFound {
		t.Fatalf("other user referencing private ProfileScopeUser status=%d want 404; body=%s", privDenyResp.StatusCode, string(privDenyRaw))
	}

	// owner@acme.test referencing own ProfileScopeUser -> 200 OK!
	privAllowResp, privAllowRaw := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{
		"name": "Owner Private Profile Bot",
		"default_selection": map[string]any{
			"mode":       "profile",
			"profile_id": privateProfID,
		},
	})
	if privAllowResp.StatusCode != http.StatusOK {
		t.Fatalf("owner referencing own private ProfileScopeUser status=%d want 200; body=%s", privAllowResp.StatusCode, string(privAllowRaw))
	}
	var ownedBot gen.Bot
	_ = json.Unmarshal(privAllowRaw, &ownedBot)

	// 2. Lock account policy to profile_locked (mandating acmeProfileID).
	//    Replace the seeded default account policy ("pol-acme-default") so
	//    ResolveEffectivePolicy sees the single account-level profile_locked row.
	_ = fx.modelPolicies.Delete(acmeCtx, "pol-acme-default")
	lockPol := modelselect.DefaultUnrestrictedPolicy(acmeAccountID)
	lockPol.ID = "01J000000000000000P0110CK1"
	lockPol.LockMode = modelselect.LockModeProfileLocked
	lockPol.LockedProfileID = acmeProfileID
	lockPol.Version = 1
	if err := fx.modelPolicies.PutIfVersion(acmeCtx, lockPol, 0); err != nil {
		t.Fatalf("PutIfVersion profile_locked: %v", err)
	}

	// CreateBot omitting default_selection -> 403 model_policy_violation!
	rOmit, bOmit := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{
		"name": "Omit Default Selection",
	})
	if rOmit.StatusCode != http.StatusForbidden {
		t.Fatalf("CreateBot omitted default_selection under profile_locked status=%d want 403; body=%s", rOmit.StatusCode, string(bOmit))
	}

	// CreateBot with null default_selection -> 403 model_policy_violation!
	rNull, bNull := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{
		"name":              "Null Default Selection",
		"default_selection": nil,
	})
	if rNull.StatusCode != http.StatusForbidden {
		t.Fatalf("CreateBot null default_selection under profile_locked status=%d want 403; body=%s", rNull.StatusCode, string(bNull))
	}

	// ImportBot omitting default_selection -> 403 model_policy_violation!
	rImp, bImp := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/import", ownerTok, nil, map[string]any{
		"name": "Import Omit Default Selection",
	})
	if rImp.StatusCode != http.StatusForbidden {
		t.Fatalf("ImportBot omitted default_selection under profile_locked status=%d want 403; body=%s", rImp.StatusCode, string(bImp))
	}

	// UpdateBot clearing default_selection to null -> 403 model_policy_violation!
	rUpdNull, bUpdNull := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+*ownedBot.Id, ownerTok, nil, map[string]any{
		"default_selection": nil,
	})
	if rUpdNull.StatusCode != http.StatusForbidden {
		t.Fatalf("UpdateBot null default_selection under profile_locked status=%d want 403; body=%s", rUpdNull.StatusCode, string(bUpdNull))
	}

	// CreateBot supplying mandated locked profile -> 200 OK!
	rMandated, bMandated := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{
		"name": "Mandated Profile Bot",
		"default_selection": map[string]any{
			"mode":       "profile",
			"profile_id": acmeProfileID,
		},
	})
	if rMandated.StatusCode != http.StatusOK {
		t.Fatalf("CreateBot mandated profile status=%d want 200; body=%s", rMandated.StatusCode, string(bMandated))
	}

	// 3. Nil ModelProfiles fails closed (503) when profile_id is supplied.
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
	botRepo := fakes.NewMemoryRepo(
		func(b botsstore.Bot) string { return b.ID },
		fakes.WithVersionCheck(func(b botsstore.Bot) int64 { return b.Version }),
	)
	localSrv, err := botsapi.NewLocalServer(botsapi.Config{
		Bots:          botRepo,
		Grants:        fakes.NewMemoryRepo(func(g botsstore.BotGrant) string { return g.ID }),
		ModelProfiles: nil,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}
	rec503 := httptest.NewRecorder()
	req503 := httptest.NewRequest(http.MethodPost, "/api/v1/bots",
		strings.NewReader(`{"name":"NoProfileRepo","default_selection":{"mode":"profile","profile_id":"`+acmeProfileID+`"}}`)).
		WithContext(acmeCtx)
	localSrv.CreateBot(rec503, req503, gen.CreateBotParams{})
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil ModelProfiles with profile_id status=%d want 503; body=%s", rec503.Code, rec503.Body.String())
	}
}

// TestBugbotR1_04_PostAuthzPrincipalScopedIdempotency verifies Finding #4:
//   - Idempotency runs strictly AFTER Casbin + CR-010 authz.
//   - Keys are scoped per (accountID, principalID, method, path, key) so Principal B
//     in the same tenant NEVER replays Principal A's response.
//   - 401/403 responses are NEVER cached or leaked across principals.
func TestBugbotR1_04_PostAuthzPrincipalScopedIdempotency(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	adminTok := mintToken(t, "admin@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")

	const sharedKey = "idem-principal-isolation-1"

	// 1. Owner creates bot with sharedKey -> 200 OK.
	r1, b1 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: sharedKey},
		map[string]any{"name": "Owner Scoped Bot"})
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("owner create status=%d want 200; body=%s", r1.StatusCode, string(b1))
	}
	var botA gen.Bot
	_ = json.Unmarshal(b1, &botA)

	// 2. Viewer (no bot:write!) sending the SAME Idempotency-Key MUST get 403 (never leak owner's 200!).
	rViewer, bViewer := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", viewerTok,
		map[string]string{httpx.HeaderIdempotencyKey: sharedKey},
		map[string]any{"name": "Owner Scoped Bot"})
	if rViewer.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer with owner's Idempotency-Key status=%d want 403; body=%s", rViewer.StatusCode, string(bViewer))
	}

	// 3. Admin (different principal in SAME tenant) using SAME Idempotency-Key creates a distinct bot.
	rAdmin, bAdmin := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", adminTok,
		map[string]string{httpx.HeaderIdempotencyKey: sharedKey},
		map[string]any{"name": "Admin Scoped Bot"})
	if rAdmin.StatusCode != http.StatusOK {
		t.Fatalf("admin create with same key status=%d want 200; body=%s", rAdmin.StatusCode, string(bAdmin))
	}
	var botB gen.Bot
	_ = json.Unmarshal(bAdmin, &botB)
	if *botA.Id == *botB.Id {
		t.Fatalf("idempotency leaked response across tenant principals: both got bot ID %s", *botA.Id)
	}

	// 4. Owner replaying same key with same body gets exact botA replay; different body -> 409.
	rReplay, bReplay := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: sharedKey},
		map[string]any{"name": "Owner Scoped Bot"})
	if rReplay.StatusCode != http.StatusOK || !bytes.Equal(b1, bReplay) {
		t.Fatalf("owner replay mismatch: status=%d body=%s", rReplay.StatusCode, string(bReplay))
	}
	rReuse, _ := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: sharedKey},
		map[string]any{"name": "Tampered Payload"})
	if rReuse.StatusCode != http.StatusConflict {
		t.Fatalf("owner key reuse conflict status=%d want 409", rReuse.StatusCode)
	}

	// 5. Verify 403 policy violation is NOT cached in idempotency.
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	_ = fx.modelPolicies.Delete(acmeCtx, "pol-acme-default")
	denyPol := modelselect.DefaultUnrestrictedPolicy(acmeAccountID)
	denyPol.ID = "01J000000000000000P01CACH1"
	denyPol.LockMode = modelselect.LockModeCloudAutoOnly
	denyPol.Version = 1
	if err := fx.modelPolicies.PutIfVersion(acmeCtx, denyPol, 0); err != nil {
		t.Fatalf("PutIfVersion deny policy: %v", err)
	}
	const policyKey = "idem-not-cached-on-403"
	rDeny, bDeny := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: policyKey},
		map[string]any{"name": "Policy Blocked", "default_selection": map[string]any{"mode": "manual", "model_ref": "cloud:anthropic/claude-sonnet-4-6"}})
	if rDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("policy deny status=%d want 403; body=%s", rDeny.StatusCode, string(bDeny))
	}
	// Lift policy and retry with same key -> must now SUCCEED 200 (proving 403 was not cached).
	_ = fx.modelPolicies.Delete(acmeCtx, "01J000000000000000P01CACH1")
	rAllow, bAllow := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: policyKey},
		map[string]any{"name": "Policy Blocked", "default_selection": map[string]any{"mode": "manual", "model_ref": "cloud:anthropic/claude-sonnet-4-6"}})
	if rAllow.StatusCode != http.StatusOK {
		t.Fatalf("retry after lifting 403 policy status=%d want 200; body=%s", rAllow.StatusCode, string(bAllow))
	}
}

// TestBugbotR1_05_MaxBotsEntitlementLimit verifies Finding #5:
//   - CreateBot and ImportBot enforce MaxBots entitlement ceiling (both injected checker
//     and real DB plans + account_entitlement_overrides) returning 403 `bot_limit`.
func TestBugbotR1_05_MaxBotsEntitlementLimit(t *testing.T) {
	// Part A: Injected EntitlementChecker with limit=2 (seeded acme starts with 1 bot: Atlas).
	fx := setupSeededCloudApp(t, nil)
	fx.cloudApp.Repos.Register("entitlements.checker", staticEntitlementChecker{limit: 2})
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// Bot #2 succeeds.
	r2, b2 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{"name": "Bot Two"})
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("create bot #2 status=%d want 200; body=%s", r2.StatusCode, string(b2))
	}

	// Bot #3 via CreateBot -> 403 bot_limit.
	r3, b3 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{"name": "Bot Three"})
	if r3.StatusCode != http.StatusForbidden {
		t.Fatalf("create bot #3 status=%d want 403; body=%s", r3.StatusCode, string(b3))
	}
	var prob3 httpx.Problem
	_ = json.Unmarshal(b3, &prob3)
	if prob3.Code != botsapi.CodeBotLimit {
		t.Fatalf("create bot #3 problem code=%q want %q", prob3.Code, botsapi.CodeBotLimit)
	}

	// Bot #3 via ImportBot -> 403 bot_limit.
	rImp, bImp := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/import", ownerTok, nil, map[string]any{"name": "Import Three"})
	if rImp.StatusCode != http.StatusForbidden {
		t.Fatalf("import bot #3 status=%d want 403; body=%s", rImp.StatusCode, string(bImp))
	}
	var probImp httpx.Problem
	_ = json.Unmarshal(bImp, &probImp)
	if probImp.Code != botsapi.CodeBotLimit {
		t.Fatalf("import bot #3 problem code=%q want %q", probImp.Code, botsapi.CodeBotLimit)
	}

	// Part B: DB-backed plans + account_entitlement_overrides via default storeEntitlementChecker.
	fxDB := setupSeededCloudApp(t, nil)
	db := fxDB.coreStore.DB()
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS plans (id TEXT PRIMARY KEY, name TEXT NOT NULL, entitlements TEXT NOT NULL)`).Error; err != nil {
		t.Fatalf("create plans table: %v", err)
	}
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS account_entitlement_overrides (account_id TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, set_by TEXT NOT NULL, reason TEXT NOT NULL, set_at DATETIME NOT NULL, PRIMARY KEY (account_id, key))`).Error; err != nil {
		t.Fatalf("create overrides table: %v", err)
	}
	if err := db.Exec(`INSERT OR REPLACE INTO plans (id, name, entitlements) VALUES ('starter', 'Starter', '{"max_bots": 1}')`).Error; err != nil {
		t.Fatalf("insert starter plan: %v", err)
	}
	if err := db.Exec(`UPDATE accounts SET plan_id = 'starter' WHERE id = ?`, acmeAccountID).Error; err != nil {
		t.Fatalf("update account plan_id: %v", err)
	}

	// Seeded Atlas already consumes 1/1 -> CreateBot must fail with 403 bot_limit.
	rPlanLimit, bPlanLimit := doJSON(t, fxDB.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{"name": "Plan Blocked"})
	if rPlanLimit.StatusCode != http.StatusForbidden {
		t.Fatalf("plan max_bots=1 status=%d want 403; body=%s", rPlanLimit.StatusCode, string(bPlanLimit))
	}
	var probPlan httpx.Problem
	_ = json.Unmarshal(bPlanLimit, &probPlan)
	if probPlan.Code != botsapi.CodeBotLimit {
		t.Fatalf("plan limit problem code=%q want %q", probPlan.Code, botsapi.CodeBotLimit)
	}

	// Add account_entitlement_overrides max_bots=5 -> CreateBot now succeeds!
	if err := db.Exec(`INSERT INTO account_entitlement_overrides (account_id, key, value, set_by, reason, set_at) VALUES (?, 'max_bots', '5', 'ops@hugo.test', 'upgrade', CURRENT_TIMESTAMP)`, acmeAccountID).Error; err != nil {
		t.Fatalf("insert override: %v", err)
	}
	rOverrideOK, bOverrideOK := doJSON(t, fxDB.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{"name": "Override Allowed"})
	if rOverrideOK.StatusCode != http.StatusOK {
		t.Fatalf("override max_bots=5 status=%d want 200; body=%s", rOverrideOK.StatusCode, string(bOverrideOK))
	}
}

// TestBugbotR1_06_TargetResolutionDeviceResolverLeaseExpiryRevocationPlacement verifies Finding #6:
//   - DeviceResolver takes precedence (and skips revoked targets).
//   - Expired, zero-fence, cross-tenant, or revoked-device leases are ignored.
//   - `cloud` placement never falls back to arbitrary host devices.
//   - `companion` placement resolves strictly via bot.ComputerID -> computers.device_id.
//   - Multi-page device listing with revoked:"false" finds active device past page 1.
func TestBugbotR1_06_TargetResolutionDeviceResolverLeaseExpiryRevocationPlacement(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	botRepo := fakes.NewMemoryRepo(
		func(b botsstore.Bot) string { return b.ID },
		fakes.WithVersionCheck(func(b botsstore.Bot) int64 { return b.Version }),
	)
	grantRepo := fakes.NewMemoryRepo(func(g botsstore.BotGrant) string { return g.ID })
	devRepo := fakes.NewMemoryRepo(func(d devices.Device) string { return d.ID })
	leaseRepo := fakes.NewMemoryRepo(func(l devices.BotLease) string { return l.BotID })
	compRepo := fakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
	cmdPort := fakes.NewMemoryCommands(clk)

	revokedAt := now.Add(-time.Hour)
	revokedDevID := "01J0000000000000000DEVREV1"
	hostDevID := "01J0000000000000000DEVHST1"
	compDevID := "01J0000000000000000DEVCMP1"
	compID := "01J0000000000000000C0MP001"
	resolverDevID := "01J0000000000000000DEVRS11"

	_ = devRepo.Put(acmeCtx, devices.Device{ID: revokedDevID, AccountID: acmeAccountID, Kind: devices.DeviceKindDesktop, RevokedAt: &revokedAt})
	_ = devRepo.Put(acmeCtx, devices.Device{ID: compDevID, AccountID: acmeAccountID, Kind: devices.DeviceKindCompanion})
	_ = devRepo.Put(acmeCtx, devices.Device{ID: resolverDevID, AccountID: acmeAccountID, Kind: devices.DeviceKindDesktop})
	// Insert >200 revoked devices before adding the active host device to prove multi-page scanning.
	for i := 0; i < 205; i++ {
		id := fmt.Sprintf("01J0000000000000000R%06d", i)
		_ = devRepo.Put(acmeCtx, devices.Device{ID: id, AccountID: acmeAccountID, Kind: devices.DeviceKindDesktop, RevokedAt: &revokedAt})
	}
	_ = devRepo.Put(acmeCtx, devices.Device{ID: hostDevID, AccountID: acmeAccountID, Kind: devices.DeviceKindDesktop})
	_ = compRepo.Put(acmeCtx, computers.Computer{ID: compID, AccountID: acmeAccountID, Name: "comp-1", DeviceID: &compDevID})

	srv, err := botsapi.NewLocalServer(botsapi.Config{
		Bots:      botRepo,
		Grants:    grantRepo,
		Devices:   devRepo,
		Leases:    leaseRepo,
		Computers: compRepo,
		Commands:  cmdPort,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}

	// 1. Placement = "cloud" must NOT fall back to arbitrary host device (CommandCseq == nil).
	recCloud := httptest.NewRecorder()
	srv.CreateBot(recCloud, httptest.NewRequest(http.MethodPost, "/api/v1/bots",
		strings.NewReader(`{"name":"Cloud Bot","placement":"cloud"}`)).WithContext(acmeCtx), gen.CreateBotParams{})
	if recCloud.Code != http.StatusOK {
		t.Fatalf("cloud bot create status=%d body=%s", recCloud.Code, recCloud.Body.String())
	}
	var cloudBot gen.Bot
	_ = json.Unmarshal(recCloud.Body.Bytes(), &cloudBot)
	if cloudBot.CommandCseq != nil {
		t.Fatalf("cloud placement unexpectedly enqueued command cseq=%d onto host device", *cloudBot.CommandCseq)
	}

	// 2. Placement = "companion" with computer_id resolves strictly to compDevID (via computers.device_id).
	recComp := httptest.NewRecorder()
	srv.CreateBot(recComp, httptest.NewRequest(http.MethodPost, "/api/v1/bots",
		strings.NewReader(`{"name":"Companion Bot","placement":"companion","computer_id":"`+compID+`"}`)).WithContext(acmeCtx), gen.CreateBotParams{})
	if recComp.Code != http.StatusOK {
		t.Fatalf("companion bot create status=%d body=%s", recComp.Code, recComp.Body.String())
	}
	if len(cmdPort.List(acmeAccountID, compDevID)) != 1 {
		t.Fatalf("companion bot expected 1 command on %s, got %d", compDevID, len(cmdPort.List(acmeAccountID, compDevID)))
	}

	// 3. Placement = "companion" WITHOUT computer_id does NOT fall back to hostDevID.
	recCompNoID := httptest.NewRecorder()
	srv.CreateBot(recCompNoID, httptest.NewRequest(http.MethodPost, "/api/v1/bots",
		strings.NewReader(`{"name":"Companion No Computer","placement":"companion"}`)).WithContext(acmeCtx), gen.CreateBotParams{})
	var compNoID gen.Bot
	_ = json.Unmarshal(recCompNoID.Body.Bytes(), &compNoID)
	if compNoID.CommandCseq != nil {
		t.Fatalf("companion bot without computer_id should not route to arbitrary host; got cseq=%d", *compNoID.CommandCseq)
	}

	// 4. Expired lease + revoked-device lease are ignored; host bot paginates past >200 revoked devices to hostDevID.
	hostBotID := "01J0000000000000000B0THST1"
	_ = botRepo.Put(acmeCtx, botsstore.Bot{
		ID:           hostBotID,
		AccountID:    acmeAccountID,
		Name:         "Host Bot",
		Placement:    "host",
		ApprovalMode: "ask",
		Version:      1,
		CreatedAt:    now,
	})
	_ = leaseRepo.Put(acmeCtx, devices.BotLease{
		BotID:     hostBotID,
		AccountID: acmeAccountID,
		DeviceID:  revokedDevID,
		Fence:     2,
		ExpiresAt: now.Add(time.Hour), // active TTL, but device is REVOKED!
	})
	recHost := httptest.NewRecorder()
	srv.UpdateBot(recHost, httptest.NewRequest(http.MethodPatch, "/api/v1/bots/"+hostBotID,
		strings.NewReader(`{"name":"Host Bot Updated"}`)).WithContext(acmeCtx), hostBotID, gen.UpdateBotParams{})
	if recHost.Code != http.StatusOK {
		t.Fatalf("host bot update status=%d body=%s", recHost.Code, recHost.Body.String())
	}
	if len(cmdPort.List(acmeAccountID, revokedDevID)) != 0 {
		t.Fatalf("revoked leased device received command!")
	}
	if len(cmdPort.List(acmeAccountID, hostDevID)) != 1 {
		t.Fatalf("host bot should paginate past 205 revoked devices to %s; got %d commands", hostDevID, len(cmdPort.List(acmeAccountID, hostDevID)))
	}

	// Expired lease on compDevID for cloud bot is ignored too.
	_ = leaseRepo.Put(acmeCtx, devices.BotLease{
		BotID:     *cloudBot.Id,
		AccountID: acmeAccountID,
		DeviceID:  compDevID,
		Fence:     3,
		ExpiresAt: now.Add(-time.Second), // EXPIRED!
	})
	recExp := httptest.NewRecorder()
	srv.UpdateBot(recExp, httptest.NewRequest(http.MethodPatch, "/api/v1/bots/"+*cloudBot.Id,
		strings.NewReader(`{"name":"Cloud Bot v2"}`)).WithContext(acmeCtx), *cloudBot.Id, gen.UpdateBotParams{})
	var updCloud gen.Bot
	_ = json.Unmarshal(recExp.Body.Bytes(), &updCloud)
	if updCloud.CommandCseq != nil {
		t.Fatalf("expired lease was used for command queueing: cseq=%d", *updCloud.CommandCseq)
	}

	// 5. DeviceResolver takes precedence over placement & leases.
	srvRes, err := botsapi.NewLocalServer(botsapi.Config{
		Bots:           botRepo,
		Grants:         grantRepo,
		Devices:        devRepo,
		Leases:         leaseRepo,
		DeviceResolver: staticDeviceResolver{deviceID: resolverDevID},
		Commands:       cmdPort,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("NewLocalServer resolver: %v", err)
	}
	recRes := httptest.NewRecorder()
	srvRes.CreateBot(recRes, httptest.NewRequest(http.MethodPost, "/api/v1/bots",
		strings.NewReader(`{"name":"Resolved Bot","placement":"cloud"}`)).WithContext(acmeCtx), gen.CreateBotParams{})
	if len(cmdPort.List(acmeAccountID, resolverDevID)) != 1 {
		t.Fatalf("DeviceResolver target %s expected 1 command, got %d", resolverDevID, len(cmdPort.List(acmeAccountID, resolverDevID)))
	}
}

// TestBugbotR1_07_AtomicEnqueueRollbackAndConcurrentOrder verifies Finding #7:
//   - Failing command enqueue rolls back DB write atomically (never drops errors).
//   - Concurrent PATCH updates serialize per-bot so cseq strictly matches Version order.
//   - Non-versioned BotRepo still enforces optimistic concurrency in updateBotRecord.
func TestBugbotR1_07_AtomicEnqueueRollbackAndConcurrentOrder(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// 1. Failing Commands port rolls back CreateBot atomically.
	failCmds := &failingCommands{err: errors.New("command queue unavailable")}
	fx.cloudApp.Commands = failCmds
	createID := "01J0000000000000000R011BK1"
	respFail, _ := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{
		"id":   createID,
		"name": "Must Roll Back",
	})
	if respFail.StatusCode < 500 {
		t.Fatalf("expected 5xx when command enqueue fails, got %d", respFail.StatusCode)
	}
	if failCmds.calls.Load() == 0 {
		t.Fatalf("expected failing Commands.Enqueue to be called")
	}
	// Bot MUST NOT exist in DB after rollback!
	getResp, _ := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots/"+createID, ownerTok, nil, nil)
	if getResp.StatusCode != http.StatusNotFound {
		t.Fatalf("rolled-back bot still exists in DB: GET status=%d want 404", getResp.StatusCode)
	}

	// 2. Concurrent updates serialize per-bot so command cseq order strictly matches Version order.
	fxConc := setupSeededCloudApp(t, nil)
	const workers = 6
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			r, raw := doJSON(t, fxConc.server, http.MethodPatch, "/api/v1/bots/"+acmeAtlasBotID, ownerTok, nil, map[string]any{
				"name": fmt.Sprintf("Atlas Concurrent %d", n),
			})
			if r.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("worker %d status=%d body=%s", n, r.StatusCode, string(raw))
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	cmds, err := fxConc.devicesStore.Commands.ListPending(acmeCtx, acmeHostDevID, 50)
	if err != nil {
		t.Fatalf("ListPending: %v", err)
	}
	if len(cmds) != workers {
		t.Fatalf("expected %d queued update commands, got %d", workers, len(cmds))
	}
	var prevVersion int64
	var prevCSeq int64
	for _, c := range cmds {
		var p botsapi.BotUpdatePayload
		if err := json.Unmarshal(c.Payload, &p); err != nil {
			t.Fatalf("unmarshal payload cseq=%d: %v", c.CSeq, err)
		}
		if c.CSeq <= prevCSeq || p.Bot.Version <= prevVersion {
			t.Fatalf("cseq/version ordering violated: prev=(cseq=%d,v=%d) curr=(cseq=%d,v=%d)", prevCSeq, prevVersion, c.CSeq, p.Bot.Version)
		}
		prevCSeq = c.CSeq
		prevVersion = p.Bot.Version
	}

	// 3. Non-versioned BotRepo still enforces base_version check inside updateBotRecord.
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	nvRepo := &nonVersionedBotRepo{inner: fakes.NewMemoryRepo(func(b botsstore.Bot) string { return b.ID })}
	nvBotID := botsstore.NewULID(clk)
	_ = nvRepo.Put(acmeCtx, botsstore.Bot{ID: nvBotID, AccountID: acmeAccountID, Name: "NV", Version: 3})
	nvSrv, err := botsapi.NewLocalServer(botsapi.Config{
		Bots:   nvRepo,
		Grants: fakes.NewMemoryRepo(func(g botsstore.BotGrant) string { return g.ID }),
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}
	recConflict := httptest.NewRecorder()
	nvSrv.UpdateBot(recConflict, httptest.NewRequest(http.MethodPatch, "/api/v1/bots/"+nvBotID,
		strings.NewReader(`{"name":"Stale","base_version":1}`)).WithContext(acmeCtx), nvBotID, gen.UpdateBotParams{})
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("non-versioned repo stale base_version status=%d want 409; body=%s", recConflict.Code, recConflict.Body.String())
	}
}

// TestBugbotR1_08_LiveForwarderRestoresBodyAndScrubsAuthHeaders verifies Finding #8:
//   - Live forwarding restores drained r.Body, strips Authorization & Cookie,
//     and binds verified X-Hugo-Account and X-Hugo-Actor headers.
func TestBugbotR1_08_LiveForwarderRestoresBodyAndScrubsAuthHeaders(t *testing.T) {
	fwd := &capturingForwarder{}
	fx := setupSeededCloudApp(t, nil)
	fx.cloudApp.Forwarder = fwd
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	resp, raw := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+acmeAtlasBotID, ownerTok,
		map[string]string{
			botsapi.HeaderForwardMode: "live",
			"Cookie":                  "hugo_session=top-secret-cookie",
		},
		map[string]any{"name": "Forwarded Intact Body"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("live forward status=%d want 200; body=%s", resp.StatusCode, string(raw))
	}

	fwd.mu.Lock()
	defer fwd.mu.Unlock()
	if fwd.calls != 1 {
		t.Fatalf("forwarder calls=%d want 1", fwd.calls)
	}
	if !strings.Contains(string(fwd.body), "Forwarded Intact Body") {
		t.Fatalf("forwarded body was drained/corrupted: %q", string(fwd.body))
	}
	if got := fwd.headers.Get("Authorization"); got != "" {
		t.Fatalf("Authorization header leaked to forwarded request: %q", got)
	}
	if got := fwd.headers.Get("Cookie"); got != "" {
		t.Fatalf("Cookie header leaked to forwarded request: %q", got)
	}
	if got := fwd.headers.Get("X-Hugo-Account"); got != acmeAccountID {
		t.Fatalf("X-Hugo-Account=%q want %q", got, acmeAccountID)
	}
	if got := fwd.headers.Get("X-Hugo-Actor"); got == "" {
		t.Fatalf("expected non-empty verified X-Hugo-Actor header")
	}
}

// TestBugbotR1_09_MultiPagePaginationAndNilGrantsFailClosed verifies Finding #9:
//   - listBotGrants / replaceBotGrants paginate past 200 grants (up to 256).
//   - findUniqueBotByName paginates past 200 bots.
//   - ImportBot fails closed (503) when Grants == nil and grants are supplied.
func TestBugbotR1_09_MultiPagePaginationAndNilGrantsFailClosed(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	botRepo := fakes.NewMemoryRepo(
		func(b botsstore.Bot) string { return b.ID },
		fakes.WithVersionCheck(func(b botsstore.Bot) int64 { return b.Version }),
	)
	rawGrants := fakes.NewMemoryRepo(func(g botsstore.BotGrant) string { return g.ID })
	grantRepo := &plainGrantRepo{inner: rawGrants}

	// Seed 205 bots so target named bot sits on page 2 (>200).
	for i := 0; i < 204; i++ {
		id := fmt.Sprintf("01J0000000000000000B%06d", i)
		_ = botRepo.Put(acmeCtx, botsstore.Bot{
			ID: id, AccountID: acmeAccountID, Name: fmt.Sprintf("Filler %03d", i),
			Placement: "host", ApprovalMode: "ask", Version: 1,
		})
	}
	pageTwoBotID := "01J9999999999999999PAGE200"
	_ = botRepo.Put(acmeCtx, botsstore.Bot{
		ID: pageTwoBotID, AccountID: acmeAccountID, Name: "Page-Two-Target",
		Placement: "host", ApprovalMode: "ask", Version: 1,
	})

	// Seed 220 grants on pageTwoBotID (> MaxPageLimit=200).
	for i := 0; i < 220; i++ {
		gid := fmt.Sprintf("01J0000000000000000G%06d", i)
		_ = rawGrants.Put(acmeCtx, botsstore.BotGrant{
			ID: gid, AccountID: acmeAccountID, BotID: pageTwoBotID,
			Kind: "skill", Ref: fmt.Sprintf("skill-%03d", i),
		})
	}

	srv, err := botsapi.NewLocalServer(botsapi.Config{
		Bots:   botRepo,
		Grants: grantRepo,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}

	// 1. Lookup by unique name across page boundary (>200 bots).
	recName := httptest.NewRecorder()
	srv.GetBot(recName, httptest.NewRequest(http.MethodGet, "/api/v1/bots/page-two-target", nil).WithContext(acmeCtx), "page-two-target")
	if recName.Code != http.StatusOK {
		t.Fatalf("findUniqueBotByName across pages status=%d want 200; body=%s", recName.Code, recName.Body.String())
	}

	// 2. GetBotGrants returns ALL 220 grants across pages (not truncated at 200).
	recGrants := httptest.NewRecorder()
	srv.GetBotGrants(recGrants, httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+pageTwoBotID+"/grants", nil).WithContext(acmeCtx), pageTwoBotID)
	if recGrants.Code != http.StatusOK {
		t.Fatalf("GetBotGrants status=%d want 200", recGrants.Code)
	}
	var gotBot gen.Bot
	_ = json.Unmarshal(recGrants.Body.Bytes(), &gotBot)
	if gotBot.Grants == nil || len(*gotBot.Grants) != 220 {
		t.Fatalf("GetBotGrants count=%d want 220", func() int {
			if gotBot.Grants == nil {
				return -1
			}
			return len(*gotBot.Grants)
		}())
	}

	// 3. PutBotGrants deletes ALL 220 old grants across pages and replaces with 2 new grants.
	recPut := httptest.NewRecorder()
	srv.PutBotGrants(recPut, httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+pageTwoBotID+"/grants",
		strings.NewReader(`{"grants":[{"kind":"skill","ref":"fresh-1"},{"kind":"mcp","ref":"fresh-2"}]}`)).WithContext(acmeCtx),
		pageTwoBotID, gen.PutBotGrantsParams{})
	if recPut.Code != http.StatusOK {
		t.Fatalf("PutBotGrants status=%d body=%s", recPut.Code, recPut.Body.String())
	}
	recAfter := httptest.NewRecorder()
	srv.GetBotGrants(recAfter, httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+pageTwoBotID+"/grants", nil).WithContext(acmeCtx), pageTwoBotID)
	var afterBot gen.Bot
	_ = json.Unmarshal(recAfter.Body.Bytes(), &afterBot)
	if afterBot.Grants == nil || len(*afterBot.Grants) != 2 {
		t.Fatalf("after paginated replace expected 2 grants, got %+v", afterBot.Grants)
	}

	// 4. ImportBot with Grants == nil and non-empty grants fails closed (503).
	srvNilGrants, err := botsapi.NewLocalServer(botsapi.Config{
		Bots:   botRepo,
		Grants: nil,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("NewLocalServer nil grants: %v", err)
	}
	recNil := httptest.NewRecorder()
	srvNilGrants.ImportBot(recNil, httptest.NewRequest(http.MethodPost, "/api/v1/bots/import",
		strings.NewReader(`{"name":"Import With Grants","grants":[{"kind":"skill","ref":"brief"}]}`)).WithContext(acmeCtx),
		gen.ImportBotParams{})
	if recNil.Code != http.StatusServiceUnavailable {
		t.Fatalf("ImportBot with nil grants repo status=%d want 503; body=%s", recNil.Code, recNil.Body.String())
	}
}

// TestBugbotR1_10_ListBotsOpenAPIFilterParams verifies Finding #10:
//   - GET /api/v1/bots declares placement, approval_mode, name, computer_id, memory_on
//     query parameters in OpenAPI and enforces query validation in ListBots.
func TestBugbotR1_10_ListBotsOpenAPIFilterParams(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	op := spec.Paths.Find("/api/v1/bots").Get
	found := make(map[string]bool)
	for _, p := range op.Parameters {
		if p != nil && p.Value != nil && p.Value.In == "query" {
			found[p.Value.Name] = true
		}
	}
	for _, want := range []string{"cursor", "limit", "placement", "approval_mode", "name", "computer_id", "memory_on"} {
		if !found[want] {
			t.Errorf("GET /api/v1/bots missing OpenAPI query parameter %q", want)
		}
	}

	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// Valid filters return 200 and match seeded Atlas.
	rOK, bOK := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots?placement=host&memory_on=true&name=Atlas", ownerTok, nil, nil)
	if rOK.StatusCode != http.StatusOK {
		t.Fatalf("ListBots valid filters status=%d want 200; body=%s", rOK.StatusCode, string(bOK))
	}
	var listResp struct {
		Items []gen.Bot `json:"items"`
	}
	_ = json.Unmarshal(bOK, &listResp)
	if len(listResp.Items) != 1 || *listResp.Items[0].Id != acmeAtlasBotID {
		t.Fatalf("filtered list unexpected items: %+v", listResp.Items)
	}

	// Invalid filter value returns 400 invalid_request.
	rBad, _ := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots?placement=mars", ownerTok, nil, nil)
	if rBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid placement filter status=%d want 400", rBad.StatusCode)
	}
	rBadBool, _ := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots?memory_on=maybe", ownerTok, nil, nil)
	if rBadBool.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid memory_on filter status=%d want 400", rBadBool.StatusCode)
	}
}

// TestBugbotR1_11_to_15_AppliersHardening verifies Findings #11, #12, #13, #14, and #15.
func TestBugbotR1_11_to_15_AppliersHardening(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC))
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	// Finding #15a: RegisterAppliers rejects nil Grants.
	if err := botsapi.RegisterAppliers(fakes.NewMemoryAppliers(), botsapi.ApplierDeps{
		Bots:   fakes.NewMemoryRepo(func(b botsstore.Bot) string { return b.ID }),
		Grants: nil,
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("RegisterAppliers(Grants:nil) err=%v want ErrInvalidInput", err)
	}

	// Setup applier with real SQLite botsstore so soft-delete resurrection is tested against SQL!
	fx := setupSeededCloudApp(t, nil)
	rawStore, _ := fx.cloudApp.Repos.Lookup("bots.store")
	sqlBotStore := rawStore.(*botsstore.Store)

	reg := fakes.NewMemoryAppliers()
	if err := botsapi.RegisterAppliers(reg, botsapi.ApplierDeps{
		Bots:   sqlBotStore.Bots(),
		Grants: sqlBotStore.BotGrants(),
		Tx:     sqlBotStore,
		Clock:  clk,
	}); err != nil {
		t.Fatalf("RegisterAppliers sql: %v", err)
	}

	apply := func(applyCtx context.Context, cmd ports.Command) (ports.CommandResult, error) {
		return reg.Apply(applyCtx, cmd)
	}
	mustMarshal := func(v any) json.RawMessage {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	// Finding #11: Cross-tenant cmd.AccountID (with whitespace) or p.Bot.AccountID mismatch -> Rejected!
	botID := botsstore.NewULID(clk)
	resCrossCmd, err := apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: "  " + globexAccountID + "  ",
		Type:      botsapi.CmdBotCreate,
		Payload: mustMarshal(botsapi.BotCreatePayload{
			Bot: botsstore.Bot{ID: botID, AccountID: acmeAccountID, Name: "Cross Cmd", Placement: "host", ApprovalMode: "ask", Models: botsstore.JSON("{}"), Version: 1},
		}),
	})
	if err != nil || !resCrossCmd.Rejected || resCrossCmd.Reason != "account_mismatch" {
		t.Fatalf("cross-tenant cmd.AccountID got res=%+v err=%v; want Rejected(account_mismatch)", resCrossCmd, err)
	}

	resCrossPayload, err := apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		Type:      botsapi.CmdBotCreate,
		Payload: mustMarshal(botsapi.BotCreatePayload{
			Bot: botsstore.Bot{ID: botID, AccountID: globexAccountID, Name: "Cross Payload", Placement: "host", ApprovalMode: "ask", Models: botsstore.JSON("{}"), Version: 1},
		}),
	})
	if err != nil || !resCrossPayload.Rejected || resCrossPayload.Reason != "account_mismatch" {
		t.Fatalf("cross-tenant p.Bot.AccountID got res=%+v err=%v; want Rejected(account_mismatch)", resCrossPayload, err)
	}

	// Finding #12a: CmdBotImport strips credential & secret grants and scrubs secret model keys.
	importID := botsstore.NewULID(clk)
	resImp, err := apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		Type:      botsapi.CmdBotImport,
		Payload: mustMarshal(botsapi.BotImportPayload{
			Bot: botsstore.Bot{
				ID: importID, AccountID: acmeAccountID, Name: "Imported Safe",
				Placement: "host", ApprovalMode: "ask",
				Models:  botsstore.JSON(`{"primary":"claude","api_key":"sk-secret"}`),
				Version: 1,
			},
			Grants: []botsstore.BotGrant{
				{Kind: "skill", Ref: "brief"},
				{Kind: "credential", Ref: "stripe-prod"},
				{Kind: "SECRET", Ref: "openai-key"},
			},
		}),
	})
	if err != nil || resImp.Rejected {
		t.Fatalf("CmdBotImport failed: res=%+v err=%v", resImp, err)
	}
	impGrants, err := sqlBotStore.BotGrants().ListByBot(acmeCtx, importID)
	if err != nil || len(impGrants) != 1 || impGrants[0].Kind != "skill" || impGrants[0].ID == "" {
		t.Fatalf("imported grants expected only non-secret grant with ULID, got %+v err=%v", impGrants, err)
	}
	impBot, _ := sqlBotStore.Bots().Get(acmeCtx, importID)
	if strings.Contains(string(impBot.Models), "sk-secret") {
		t.Fatalf("imported bot models leaked secret: %s", string(impBot.Models))
	}

	// Advance imported bot to v2.
	resUpd, err := apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		Type:      botsapi.CmdBotUpdate,
		Payload: mustMarshal(botsapi.BotUpdatePayload{
			Bot: botsstore.Bot{
				ID: importID, AccountID: acmeAccountID, Name: "Imported v2",
				Placement: "host", ApprovalMode: "auto", Models: botsstore.JSON("{}"), Version: 2,
			},
			BaseVersion: 1,
		}),
	})
	if err != nil || resUpd.Rejected {
		t.Fatalf("CmdBotUpdate to v2 failed: res=%+v err=%v", resUpd, err)
	}

	// Finding #12b: Replayed v1 CmdBotImport / CmdBotCreate MUST NOT overwrite v2!
	resStaleImp, err := apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		Type:      botsapi.CmdBotImport,
		Payload: mustMarshal(botsapi.BotImportPayload{
			Bot: botsstore.Bot{
				ID: importID, AccountID: acmeAccountID, Name: "Stale v1 Overwrite",
				Placement: "host", ApprovalMode: "ask", Models: botsstore.JSON("{}"), Version: 1,
			},
		}),
	})
	if err != nil || resStaleImp.Rejected {
		t.Fatalf("stale v1 import replay should be idempotent no-op: res=%+v err=%v", resStaleImp, err)
	}
	curImp, _ := sqlBotStore.Bots().Get(acmeCtx, importID)
	if curImp.Version != 2 || curImp.Name != "Imported v2" {
		t.Fatalf("stale CmdBotImport overwrote v2 bot: got v=%d name=%q", curImp.Version, curImp.Name)
	}

	// Finding #14: applyDelete with mismatched BaseVersion -> permanently rejected (version_conflict).
	resDelStale, err := apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		Type:      botsapi.CmdBotDelete,
		Payload:   mustMarshal(botsapi.BotDeletePayload{BotID: importID, BaseVersion: 1}),
	})
	if err != nil || !resDelStale.Rejected || resDelStale.Reason != "version_conflict" {
		t.Fatalf("applyDelete stale BaseVersion got res=%+v err=%v; want Rejected(version_conflict)", resDelStale, err)
	}
	// Matching BaseVersion: 2 deletes cleanly.
	resDelOK, err := apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		Type:      botsapi.CmdBotDelete,
		Payload:   mustMarshal(botsapi.BotDeletePayload{BotID: importID, BaseVersion: 2}),
	})
	if err != nil || resDelOK.Rejected {
		t.Fatalf("applyDelete matching BaseVersion failed: res=%+v err=%v", resDelOK, err)
	}

	// Finding #12c: Replayed CmdBotCreate / CmdBotImport on a soft-deleted bot (even on a FRESH applier
	// instance simulating process restart!) MUST NOT resurrect the soft-deleted bot!
	freshReg := fakes.NewMemoryAppliers()
	_ = botsapi.RegisterAppliers(freshReg, botsapi.ApplierDeps{
		Bots:   sqlBotStore.Bots(),
		Grants: sqlBotStore.BotGrants(),
		Tx:     sqlBotStore,
		Clock:  clk,
	})
	resResurrect, err := freshReg.Apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		Type:      botsapi.CmdBotCreate,
		Payload: mustMarshal(botsapi.BotCreatePayload{
			Bot: botsstore.Bot{
				ID: importID, AccountID: acmeAccountID, Name: "Resurrected",
				Placement: "host", ApprovalMode: "ask", Models: botsstore.JSON("{}"), Version: 1,
			},
		}),
	})
	if err != nil || !resResurrect.Rejected {
		t.Fatalf("replayed CmdBotCreate resurrected soft-deleted bot: res=%+v err=%v", resResurrect, err)
	}

	// Finding #13: Deterministic ErrConflict / ErrInvalidInput map to permanent Rejected:true, nil err!
	for _, tc := range []struct {
		name      string
		cmdType   string
		forcedErr error
		wantReas  string
	}{
		{"create_conflict", botsapi.CmdBotCreate, ports.ErrConflict, "bot_deleted_or_exists"},
		{"create_invalid_input", botsapi.CmdBotCreate, ports.ErrInvalidInput, "invalid_payload"},
		{"update_conflict", botsapi.CmdBotUpdate, ports.ErrConflict, "version_conflict"},
		{"update_invalid_input", botsapi.CmdBotUpdate, ports.ErrInvalidInput, "invalid_payload"},
	} {
		t.Run("deterministic_"+tc.name, func(t *testing.T) {
			seedInner := fakes.NewMemoryRepo(func(b botsstore.Bot) string { return b.ID })
			botID := botsstore.NewULID(clk)
			if tc.cmdType == botsapi.CmdBotUpdate {
				_ = seedInner.Put(acmeCtx, botsstore.Bot{ID: botID, AccountID: acmeAccountID, Name: "Existing", Version: 1})
			}
			nvBots := &nonVersionedBotRepo{
				inner:     seedInner,
				forcedErr: tc.forcedErr,
			}
			errReg := fakes.NewMemoryAppliers()
			_ = botsapi.RegisterAppliers(errReg, botsapi.ApplierDeps{
				Bots:   nvBots,
				Grants: fakes.NewMemoryRepo(func(g botsstore.BotGrant) string { return g.ID }),
				Clock:  clk,
			})
			var payload []byte
			if tc.cmdType == botsapi.CmdBotCreate {
				payload = mustMarshal(botsapi.BotCreatePayload{
					Bot: botsstore.Bot{ID: botID, AccountID: acmeAccountID, Name: "Det", Version: 1},
				})
			} else {
				payload = mustMarshal(botsapi.BotUpdatePayload{
					BaseVersion: 1,
					Bot:         botsstore.Bot{ID: botID, AccountID: acmeAccountID, Name: "DetUpd", Version: 2},
				})
			}
			res, aerr := errReg.Apply(acmeCtx, ports.Command{
				DeviceID:  acmeHostDevID,
				AccountID: acmeAccountID,
				Type:      tc.cmdType,
				Payload:   payload,
			})
			if aerr != nil {
				t.Fatalf("expected nil transient err for %v, got %v", tc.forcedErr, aerr)
			}
			if !res.Rejected || res.Reason != tc.wantReas {
				t.Fatalf("got res=%+v want Rejected(%s)", res, tc.wantReas)
			}
		})
	}

	// Finding #15b: Paginated replaceGrants (>200 old grants) + empty BotGrant.ID auto-ULID + Go-side BotID filtering.
	pagBots := fakes.NewMemoryRepo(
		func(b botsstore.Bot) string { return b.ID },
		fakes.WithVersionCheck(func(b botsstore.Bot) int64 { return b.Version }),
	)
	rawPagGrants := fakes.NewMemoryRepo(func(g botsstore.BotGrant) string { return g.ID })
	pagGrants := &plainGrantRepo{inner: rawPagGrants}

	targetBot := botsstore.NewULID(clk)
	otherBot := botsstore.NewULID(clk)
	_ = pagBots.Put(acmeCtx, botsstore.Bot{ID: targetBot, AccountID: acmeAccountID, Name: "PagBot", Version: 1})
	_ = pagBots.Put(acmeCtx, botsstore.Bot{ID: otherBot, AccountID: acmeAccountID, Name: "OtherBot", Version: 1})
	// 215 old grants on targetBot + 1 grant on otherBot (which must NOT be touched!).
	for i := 0; i < 215; i++ {
		_ = rawPagGrants.Put(acmeCtx, botsstore.BotGrant{
			ID: fmt.Sprintf("01J0000000000000000T%06d", i), AccountID: acmeAccountID, BotID: targetBot,
			Kind: "skill", Ref: fmt.Sprintf("old-%03d", i),
		})
	}
	_ = rawPagGrants.Put(acmeCtx, botsstore.BotGrant{
		ID: "01J0000000000000000000THRB", AccountID: acmeAccountID, BotID: otherBot,
		Kind: "skill", Ref: "keep-me",
	})

	pagReg := fakes.NewMemoryAppliers()
	_ = botsapi.RegisterAppliers(pagReg, botsapi.ApplierDeps{
		Bots:   pagBots,
		Grants: pagGrants,
		Clock:  clk,
	})
	resPag, err := pagReg.Apply(acmeCtx, ports.Command{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		Type:      botsapi.CmdBotGrantsPut,
		Payload: mustMarshal(botsapi.BotGrantsPayload{
			BotID:       targetBot,
			BaseVersion: 1,
			Version:     2,
			Grants: []botsstore.BotGrant{
				{ID: "", Kind: "mcp", Ref: "github"}, // empty ID -> auto-populated ULID!
			},
		}),
	})
	if err != nil || resPag.Rejected {
		t.Fatalf("paginated CmdBotGrantsPut failed: res=%+v err=%v", resPag, err)
	}
	// Verify targetBot has exactly 1 grant with valid non-empty ID, and otherBot kept its grant!
	allAfter, _ := rawPagGrants.List(acmeCtx, ports.ListOpts{Limit: ports.MaxPageLimit})
	if len(allAfter.Items) != 2 {
		t.Fatalf("expected 2 total grants (1 target + 1 other), got %d", len(allAfter.Items))
	}
	var sawTarget, sawOther bool
	for _, g := range allAfter.Items {
		if g.BotID == targetBot {
			sawTarget = true
			if len(g.ID) != 26 || g.Ref != "github" {
				t.Fatalf("target grant missing auto-ULID or ref: %+v", g)
			}
		}
		if g.BotID == otherBot && g.Ref == "keep-me" {
			sawOther = true
		}
	}
	if !sawTarget || !sawOther {
		t.Fatalf("expected both target and other grants intact: sawTarget=%v sawOther=%v", sawTarget, sawOther)
	}
}
