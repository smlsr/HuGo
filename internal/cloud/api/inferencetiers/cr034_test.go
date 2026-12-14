package inferencetiers_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/load"
	inferencetiersapi "github.com/hugo-ai/hugo/internal/cloud/api/inferencetiers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/internal/vault"
)

func TestCR034_AC4_FourLayerCloudFunnelAndOrgPersonalByokEnforcement(t *testing.T) {
	ctx := context.Background()
	clk := fixedClk{t: time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)}
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "cr034_tiers.db"),
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	db := cs.DB()

	if err := db.Exec(`INSERT INTO accounts(id, slug, name, kind, plan_id, created_at) VALUES
		(?, 'acme', 'Acme Corp', 'org', 'pro', '2026-12-13T00:00:00Z'),
		(?, 'globex', 'Globex Solo', 'personal', 'free', '2026-12-13T00:00:00Z')`, acmeAcctID, globexAcctID).Error; err != nil {
		t.Fatalf("insert accounts: %v", err)
	}
	if err := db.Exec(`INSERT INTO users(id, email, display_name, auth_type, status, created_at) VALUES
		(?, 'admin@acme.test', 'Acme Admin', 'oidc', 'active', '2026-12-13T00:00:00Z'),
		(?, 'member@acme.test', 'Acme Member', 'oidc', 'active', '2026-12-13T00:00:00Z'),
		(?, 'owner@globex.test', 'Globex Owner', 'oidc', 'active', '2026-12-13T00:00:00Z')`,
		acmeAdminID, acmeMemberID, globexOwnID).Error; err != nil {
		t.Fatalf("insert users: %v", err)
	}

	// Seed real plans + platform_config_revisions tables to exercise all 4 governance layers.
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS plans (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		entitlements TEXT NOT NULL DEFAULT '{}'
	)`).Error; err != nil {
		t.Fatalf("create plans: %v", err)
	}
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS platform_config_revisions (
		id TEXT PRIMARY KEY,
		component TEXT NOT NULL,
		revision INTEGER NOT NULL,
		metadata TEXT NOT NULL DEFAULT '{}'
	)`).Error; err != nil {
		t.Fatalf("create platform_config_revisions: %v", err)
	}
	// Layer 1 (Bifrost Router): enable hugo/fast and hugo/pro (exclude hugo/reasoning).
	if err := db.Exec(`INSERT INTO platform_config_revisions(id, component, revision, metadata)
		VALUES ('cfg-bf-1', 'bifrost', 1, '{"enabled_models":["hugo/fast","hugo/pro"]}')`).Error; err != nil {
		t.Fatalf("insert bifrost config revision: %v", err)
	}
	// Layer 2 (Plan 'pro'): allow only hugo/fast on pro plan.
	if err := db.Exec(`INSERT INTO plans(id, name, entitlements)
		VALUES ('pro', 'Pro', '{"hugo_inference_enabled":true,"cloud_inference_models":["hugo/fast"]}')`).Error; err != nil {
		t.Fatalf("insert pro plan: %v", err)
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("test-kek-v1", map[string][]byte{"test-kek-v1": raw[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(ring.Close)
	cipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	store, err := inferencetiers.New(inferencetiers.DialectSQLite, db, inferencetiers.WithClock(clk), inferencetiers.WithCipher(cipher))
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	if _, err := load.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default casbin policy: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: db, Clock: clk})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	domAcme := authzenforcer.DomainForAccount(acmeAcctID)
	domGlobex := authzenforcer.DomainForAccount(globexAcctID)
	for _, g := range [][]string{
		{"user:" + acmeAdminID, "role:admin", domAcme},
		{"user:" + acmeMemberID, "role:member", domAcme},
		{"user:" + globexOwnID, "role:owner", domGlobex},
	} {
		if _, err := enf.Synced().AddGroupingPolicy(g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy(%v): %v", g, err)
		}
	}

	handler, err := inferencetiersapi.New(inferencetiersapi.Config{
		Store:    store,
		DB:       db,
		Enforcer: enf,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("inferencetiersapi.New: %v", err)
	}

	// Layer 1 check: hugo/reasoning is not enabled on Bifrost -> ErrModelNotEnabledInBifrost.
	if err := store.EvaluateOrgInferenceAccess(ctx, acmeAcctID, "cloud:hugo/reasoning", nil); !errors.Is(err, inferencetiers.ErrModelNotEnabledInBifrost) {
		t.Fatalf("expected ErrModelNotEnabledInBifrost for hugo/reasoning, got %v", err)
	}
	// Layer 2 check: hugo/pro is on Bifrost but NOT on Pro plan -> ErrModelNotEnabledInPlan.
	if err := store.EvaluateOrgInferenceAccess(ctx, acmeAcctID, "cloud:hugo/pro", nil); !errors.Is(err, inferencetiers.ErrModelNotEnabledInPlan) {
		t.Fatalf("expected ErrModelNotEnabledInPlan for hugo/pro, got %v", err)
	}
	// Allowed intersection: hugo/fast passes Layers 1 & 2!
	if err := store.EvaluateOrgInferenceAccess(ctx, acmeAcctID, "cloud:hugo/fast", nil); err != nil {
		t.Fatalf("expected hugo/fast allowed, got %v", err)
	}

	// Member creates personal key while allow_personal_byok=true.
	apiKeyVal := "sk-member-personal-secret-1234"
	createKeyBody, _ := json.Marshal(gen.CreateByokKeyRequest{
		Provider: gen.ByokProviderOpenai,
		Label:    "Member Personal Key",
		ApiKey:   &apiKeyVal,
	})
	req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/keys", bytes.NewReader(createKeyBody)), acmeAcctID, acmeMemberID)
	rec := httptest.NewRecorder()
	handler.CreateMyByokKey(rec, req, gen.CreateMyByokKeyParams{})
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateMyByokKey while allowed status=%d want 201 body=%s", rec.Code, rec.Body.String())
	}
	var createdKey gen.UserByokKey
	if err := json.Unmarshal(rec.Body.Bytes(), &createdKey); err != nil {
		t.Fatalf("unmarshal key: %v", err)
	}

	// Org Admin disables BOTH cloud_inference_enabled and allow_personal_byok via PUT /api/v1/team/inference.
	cloudOff := false
	personalOff := false
	putBody, _ := json.Marshal(gen.PutTeamInferenceConfigRequest{
		CloudInferenceEnabled: &cloudOff,
		AllowPersonalByok:     &personalOff,
		TeamTokenEnabled:      true,
		TeamByokEnabled:       true,
		MonthlyBudgetMicros:   100_000_000,
		EnabledModels:         []string{"cloud:hugo/fast"},
	})
	putReq := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/inference", bytes.NewReader(putBody)), acmeAcctID, acmeAdminID)
	putRec := httptest.NewRecorder()
	handler.PutTeamInferenceConfig(putRec, putReq, gen.PutTeamInferenceConfigParams{})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PutTeamInferenceConfig status=%d want 200 body=%s", putRec.Code, putRec.Body.String())
	}

	// Layer 3 check: Org cloud_inference_enabled=false -> ErrOrgCloudInferenceDisabled.
	if err := store.EvaluateOrgInferenceAccess(ctx, acmeAcctID, "cloud:hugo/fast", nil); !errors.Is(err, inferencetiers.ErrOrgCloudInferenceDisabled) {
		t.Fatalf("expected ErrOrgCloudInferenceDisabled, got %v", err)
	}

	// Member GET /api/v1/me/available-models reflects personal_tokens_allowed=false & cloud_inference_enabled=false!
	availReq := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/available-models", nil), acmeAcctID, acmeMemberID)
	availRec := httptest.NewRecorder()
	handler.ListMyAvailableModels(availRec, availReq)
	if availRec.Code != http.StatusOK {
		t.Fatalf("ListMyAvailableModels status=%d want 200 body=%s", availRec.Code, availRec.Body.String())
	}
	var avail gen.AvailableModelsResponse
	if err := json.Unmarshal(availRec.Body.Bytes(), &avail); err != nil {
		t.Fatalf("unmarshal available models: %v", err)
	}
	if avail.PersonalTokensAllowed == nil || *avail.PersonalTokensAllowed {
		t.Fatalf("expected personal_tokens_allowed=false")
	}
	if avail.CloudInferenceEnabled == nil || *avail.CloudInferenceEnabled {
		t.Fatalf("expected cloud_inference_enabled=false")
	}
	if len(avail.PersonalByok) != 0 || len(avail.HugoInference) != 0 {
		t.Fatalf("expected empty personal_byok and hugo_inference when disabled, got personal=%d hugo=%d", len(avail.PersonalByok), len(avail.HugoInference))
	}

	// Member attempts to create, rotate, or add personal BYOK model -> 403 Forbidden!
	req2 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/keys", bytes.NewReader(createKeyBody)), acmeAcctID, acmeMemberID)
	rec2 := httptest.NewRecorder()
	handler.CreateMyByokKey(rec2, req2, gen.CreateMyByokKeyParams{})
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("CreateMyByokKey when org disabled status=%d want 403 body=%s", rec2.Code, rec2.Body.String())
	}

	rotKey := "sk-new-secret-9999"
	rotBody, _ := json.Marshal(gen.RotateByokKeyRequest{ApiKey: &rotKey})
	rotReq := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/keys/"+createdKey.Id+"/rotate", bytes.NewReader(rotBody)), acmeAcctID, acmeMemberID)
	rotRec := httptest.NewRecorder()
	handler.RotateMyByokKey(rotRec, rotReq, createdKey.Id, gen.RotateMyByokKeyParams{})
	if rotRec.Code != http.StatusForbidden {
		t.Fatalf("RotateMyByokKey when org disabled status=%d want 403 body=%s", rotRec.Code, rotRec.Body.String())
	}

	modBody, _ := json.Marshal(gen.CreateUserByokModelRequest{
		KeyId:       createdKey.Id,
		ModelId:     "gpt-4.1",
		DisplayName: "Blocked Personal GPT",
	})
	modReq := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/models", bytes.NewReader(modBody)), acmeAcctID, acmeMemberID)
	modRec := httptest.NewRecorder()
	handler.CreateMyByokModel(modRec, modReq, gen.CreateMyByokModelParams{})
	if modRec.Code != http.StatusForbidden {
		t.Fatalf("CreateMyByokModel when org disabled status=%d want 403 body=%s", modRec.Code, modRec.Body.String())
	}

	// Revoking existing personal key STILL succeeds for member cleanup.
	delReq := withPrincipal(httptest.NewRequest(http.MethodDelete, "/api/v1/me/byok/keys/"+createdKey.Id, nil), acmeAcctID, acmeMemberID)
	delRec := httptest.NewRecorder()
	handler.RevokeMyByokKey(delRec, delReq, createdKey.Id, gen.RevokeMyByokKeyParams{})
	if delRec.Code != http.StatusOK {
		t.Fatalf("RevokeMyByokKey cleanup status=%d want 200 body=%s", delRec.Code, delRec.Body.String())
	}

	// Individual (personal account) user is UNAFFECTED by Acme's Org policy.
	soloReq := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/byok/keys", bytes.NewReader(createKeyBody)), globexAcctID, globexOwnID)
	soloRec := httptest.NewRecorder()
	handler.CreateMyByokKey(soloRec, soloReq, gen.CreateMyByokKeyParams{})
	if soloRec.Code != http.StatusCreated {
		t.Fatalf("Individual account CreateMyByokKey status=%d want 201 body=%s", soloRec.Code, soloRec.Body.String())
	}

	// Regression: UpsertOrgGovernancePolicy on a fresh Org with NO prior policy row
	// must NOT block Plan∩Bifrost Cloud Inference models with an empty allowlist!
	const freshOrgID = "01J0000000000000000FRESH01"
	if err := db.Exec(`INSERT INTO accounts(id, slug, name, kind, plan_id, created_at) VALUES (?, 'fresh-org', 'Fresh Org', 'org', 'pro', CURRENT_TIMESTAMP)`, freshOrgID).Error; err != nil {
		t.Fatalf("insert fresh org: %v", err)
	}
	allowPersonalFalse := false
	cloudTrue := true
	if _, err := store.UpsertOrgGovernancePolicy(ctx, freshOrgID, &cloudTrue, &allowPersonalFalse, "operator@hugo.test"); err != nil {
		t.Fatalf("UpsertOrgGovernancePolicy(fresh): %v", err)
	}
	if err := store.EvaluateOrgInferenceAccess(ctx, freshOrgID, "cloud:hugo/fast", nil); err != nil {
		t.Fatalf("fresh org with governance defaults must allow Plan∩Bifrost model hugo/fast, got %v", err)
	}
	if err := store.EvaluatePersonalByokAllowed(ctx, freshOrgID); !errors.Is(err, inferencetiers.ErrPersonalByokDisabledByOrg) {
		t.Fatalf("fresh org with allow_personal_byok=false must deny Personal BYOK, got %v", err)
	}
	// Regression: GET /api/v1/team/inference on an unrestricted fresh org must return
	// effective enabled_models matching available_catalog_models so a read-modify-write
	// PUT touching another field does not accidentally send enabled_models=[] and wipe
	// Cloud Inference access.
	if _, err := enf.Synced().AddGroupingPolicy("user:01J00000000000000FRESHOWN", "role:owner", authzenforcer.DomainForAccount(freshOrgID)); err != nil {
		t.Fatalf("AddGroupingPolicy(fresh): %v", err)
	}
	freshGetReq := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/team/inference", nil), freshOrgID, "01J00000000000000FRESHOWN")
	freshGetRec := httptest.NewRecorder()
	handler.GetTeamInferenceConfig(freshGetRec, freshGetReq)
	if freshGetRec.Code != http.StatusOK {
		t.Fatalf("fresh org GetTeamInferenceConfig status=%d want 200 body=%s", freshGetRec.Code, freshGetRec.Body.String())
	}
	var freshCfg gen.TeamInferenceConfig
	if err := json.Unmarshal(freshGetRec.Body.Bytes(), &freshCfg); err != nil {
		t.Fatalf("unmarshal fresh team config: %v", err)
	}
	if len(freshCfg.EnabledModels) == 0 {
		t.Fatalf("expected unrestricted fresh org GET /api/v1/team/inference to populate effective enabled_models, got empty (catalog=%d)", len(freshCfg.AvailableCatalogModels))
	}
	// Regression: updating governance flags on an Org WITH an existing Org Admin
	// allowlist must preserve its enabled_models intact.
	if _, err := store.PutTeamPolicy(ctx, inferencetiers.TeamInferencePolicy{
		AccountID:             freshOrgID,
		TeamTokenEnabled:      true,
		TeamByokEnabled:       true,
		CloudInferenceEnabled: inferencetiers.BoolPtr(true),
		AllowPersonalByok:     inferencetiers.BoolPtr(false),
		EnabledModels:         []string{"cloud:hugo/fast"},
		UpdatedBy:             "org-admin@fresh.test",
	}, nil); err != nil {
		t.Fatalf("PutTeamPolicy(fresh): %v", err)
	}
	allowPersonalTrue := true
	updatedGov, err := store.UpsertOrgGovernancePolicy(ctx, freshOrgID, nil, &allowPersonalTrue, "operator@hugo.test")
	if err != nil {
		t.Fatalf("UpsertOrgGovernancePolicy(update): %v", err)
	}
	if !updatedGov.IsPersonalByokAllowed() || !updatedGov.IsCloudInferenceEnabled() || len(updatedGov.EnabledModels) != 1 || updatedGov.EnabledModels[0] != "cloud:hugo/fast" {
		t.Fatalf("expected preserved enabled_models=[cloud:hugo/fast] & updated allow_personal_byok=true, got %+v", updatedGov)
	}
}
