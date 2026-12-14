package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestCR034_AC1_UsersCRUDAndOrgGovernancePolicies(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)
	installCR030Tables(t, env)
	tierStore, err := inferencetiers.New(inferencetiers.DialectSQLite, env.store.DB(), inferencetiers.WithClock(env.clock))
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := tierStore.EnsureSchema(context.Background()); err != nil {
		t.Fatalf("tierStore.EnsureSchema: %v", err)
	}

	// Non-operator personas must be denied 403 on new Users CRUD endpoints.
	for _, persona := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "viewer@acme.test"} {
		_, rec := env.do(http.MethodPost, "/api/v1/platform/users", persona, nil, map[string]any{
			"email":        "blocked@example.com",
			"display_name": "Blocked User",
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST /platform/users persona=%s status=%d want 403", persona, rec.Code)
		}
		_, rec = env.do(http.MethodPatch, "/api/v1/platform/users/"+acmeMemberUserID, persona, nil, map[string]any{
			"status": "suspended",
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("PATCH /platform/users persona=%s status=%d want 403", persona, rec.Code)
		}
	}

	// Create an Org with cloud_inference_enabled=false and allow_personal_byok=false.
	_, createOrgRec := env.do(http.MethodPost, "/api/v1/platform/orgs", "operator@hugo.test", nil, map[string]any{
		"name":                    "Governed Corp",
		"slug":                    "governed-corp",
		"plan_id":                 "pro",
		"kind":                    "org",
		"cloud_inference_enabled": false,
		"allow_personal_byok":     false,
	})
	if createOrgRec.Code != http.StatusCreated {
		t.Fatalf("POST /platform/orgs status=%d want 201 body=%s", createOrgRec.Code, createOrgRec.Body.String())
	}
	var createdOrg gen.PlatformOrg
	if err := json.Unmarshal(createOrgRec.Body.Bytes(), &createdOrg); err != nil {
		t.Fatalf("unmarshal created org: %v", err)
	}
	if createdOrg.CloudInferenceEnabled == nil || *createdOrg.CloudInferenceEnabled {
		t.Fatalf("expected cloud_inference_enabled=false on created org, got %v", createdOrg.CloudInferenceEnabled)
	}
	if createdOrg.AllowPersonalByok == nil || *createdOrg.AllowPersonalByok {
		t.Fatalf("expected allow_personal_byok=false on created org, got %v", createdOrg.AllowPersonalByok)
	}

	// PATCH Org to re-enable cloud_inference_enabled while keeping allow_personal_byok=false.
	_, patchOrgRec := env.do(http.MethodPatch, "/api/v1/platform/orgs/"+createdOrg.Id, "operator@hugo.test", nil, map[string]any{
		"cloud_inference_enabled": true,
		"allow_personal_byok":     false,
	})
	if patchOrgRec.Code != http.StatusOK {
		t.Fatalf("PATCH /platform/orgs status=%d want 200 body=%s", patchOrgRec.Code, patchOrgRec.Body.String())
	}
	var patchedOrg gen.PlatformOrg
	if err := json.Unmarshal(patchOrgRec.Body.Bytes(), &patchedOrg); err != nil {
		t.Fatalf("unmarshal patched org: %v", err)
	}
	if patchedOrg.CloudInferenceEnabled == nil || !*patchedOrg.CloudInferenceEnabled {
		t.Fatalf("expected cloud_inference_enabled=true after PATCH")
	}
	if patchedOrg.AllowPersonalByok == nil || *patchedOrg.AllowPersonalByok {
		t.Fatalf("expected allow_personal_byok=false after PATCH")
	}

	// Create a new Individual user and a new Org Member user via POST /api/v1/platform/users.
	_, indRec := env.do(http.MethodPost, "/api/v1/platform/users", "operator@hugo.test", nil, map[string]any{
		"email":           "solo.cr034@example.com",
		"display_name":    "Solo CR034",
		"membership_type": "individual",
	})
	if indRec.Code != http.StatusCreated {
		t.Fatalf("POST /platform/users individual status=%d want 201 body=%s", indRec.Code, indRec.Body.String())
	}
	var indUser gen.PlatformUser
	if err := json.Unmarshal(indRec.Body.Bytes(), &indUser); err != nil {
		t.Fatalf("unmarshal ind user: %v", err)
	}
	if indUser.MembershipType != gen.PlatformUserMembershipTypeIndividual {
		t.Fatalf("membership_type=%q want individual", indUser.MembershipType)
	}

	_, memRec := env.do(http.MethodPost, "/api/v1/platform/users", "operator@hugo.test", nil, map[string]any{
		"email":           "member.cr034@governed.test",
		"display_name":    "Governed Member",
		"membership_type": "member",
		"account_id":      createdOrg.Id,
		"role":            "admin",
	})
	if memRec.Code != http.StatusCreated {
		t.Fatalf("POST /platform/users member status=%d want 201 body=%s", memRec.Code, memRec.Body.String())
	}
	var memUser gen.PlatformUser
	if err := json.Unmarshal(memRec.Body.Bytes(), &memUser); err != nil {
		t.Fatalf("unmarshal member user: %v", err)
	}
	if memUser.MembershipType != gen.PlatformUserMembershipTypeMember {
		t.Fatalf("membership_type=%q want member", memUser.MembershipType)
	}

	// PATCH user display_name & status.
	_, updUserRec := env.do(http.MethodPatch, "/api/v1/platform/users/"+indUser.Id, "operator@hugo.test", nil, map[string]any{
		"display_name": "Solo Updated",
		"status":       "suspended",
	})
	if updUserRec.Code != http.StatusOK {
		t.Fatalf("PATCH /platform/users status=%d want 200 body=%s", updUserRec.Code, updUserRec.Body.String())
	}
	var updUser gen.PlatformUser
	if err := json.Unmarshal(updUserRec.Body.Bytes(), &updUser); err != nil {
		t.Fatalf("unmarshal updated user: %v", err)
	}
	if updUser.DisplayName != "Solo Updated" || updUser.Status != "suspended" {
		t.Fatalf("unexpected updated user: %+v", updUser)
	}

	// Filter GET /api/v1/platform/users by tenancy_type and org_id.
	_, byOrgRec := env.do(http.MethodGet, "/api/v1/platform/users?tenancy_type=member&org_id="+createdOrg.Id, "operator@hugo.test", nil, nil)
	if byOrgRec.Code != http.StatusOK {
		t.Fatalf("GET /platform/users?org_id status=%d want 200 body=%s", byOrgRec.Code, byOrgRec.Body.String())
	}
	var orgUsers gen.PlatformUserList
	if err := json.Unmarshal(byOrgRec.Body.Bytes(), &orgUsers); err != nil {
		t.Fatalf("unmarshal org users: %v", err)
	}
	if len(orgUsers.Items) != 1 || orgUsers.Items[0].Id != memUser.Id {
		t.Fatalf("expected exactly 1 member for org %s, got %+v", createdOrg.Id, orgUsers.Items)
	}
}

func TestCR034_AC2_PlanCloudInferenceModels(t *testing.T) {
	env := setupPlatformTestEnv(t)

	// Create plan with explicit subset of cloud_inference_models.
	payload := sampleCreatePlanPayload("starter-cr034", "Starter CR034", gen.PlatformPlanKindOrg, 1900, false)
	models := []string{"hugo/fast"}
	payload.Quotas.CloudInferenceModels = &models

	_, rec := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /platform/plans status=%d want 201 body=%s", rec.Code, rec.Body.String())
	}
	var created gen.PlatformPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal plan: %v", err)
	}
	if created.Quotas.CloudInferenceModels == nil || len(*created.Quotas.CloudInferenceModels) != 1 || (*created.Quotas.CloudInferenceModels)[0] != "hugo/fast" {
		t.Fatalf("expected cloud_inference_models=[hugo/fast], got %v", created.Quotas.CloudInferenceModels)
	}

	// Verify entitlements.Service resolves exact CloudInferenceModels and Configured flag.
	entSvc, err := entitlements.NewService(entitlements.Config{
		Accounts:  env.store.Accounts(),
		Plans:     env.plans,
		Overrides: fakes.NewMemoryRepo(func(o computers.EntitlementOverride) string { return o.AccountID + ":" + o.Key }),
		Computers: fakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID }),
		Clock:     env.clock,
	})
	if err != nil {
		t.Fatalf("entitlements.NewService: %v", err)
	}
	if err := env.store.DB().Exec(`UPDATE accounts SET plan_id = 'starter-cr034' WHERE id = ?`, acmeAccountID).Error; err != nil {
		t.Fatalf("assign plan to acme: %v", err)
	}
	ent, err := entSvc.Resolve(context.Background(), acmeAccountID)
	if err != nil {
		t.Fatalf("entitlements.Resolve: %v", err)
	}
	if !ent.HugoInferenceEnabled || !ent.CloudInferenceModelsConfigured || len(ent.CloudInferenceModels) != 1 || ent.CloudInferenceModels[0] != "hugo/fast" {
		t.Fatalf("unexpected resolved entitlements: %+v", ent)
	}
	// Regression: ResolveForMember must preserve HugoInferenceEnabled & CloudInferenceModels.
	entMember, err := entSvc.ResolveForMember(context.Background(), acmeAccountID, acmeOwnerID)
	if err != nil {
		t.Fatalf("entitlements.ResolveForMember: %v", err)
	}
	if !entMember.HugoInferenceEnabled || !entMember.CloudInferenceModelsConfigured || len(entMember.CloudInferenceModels) != 1 || entMember.CloudInferenceModels[0] != "hugo/fast" {
		t.Fatalf("ResolveForMember dropped Cloud Inference fields: %+v", entMember)
	}

	// Regression: creating a legacy plan omitting cloud_inference_models must stay unconstrained.
	legacyPayload := payload
	legacyPayload.Slug = "legacy-unconstrained"
	legacyPayload.DisplayName = "Legacy Unconstrained"
	legacyPayload.Quotas.CloudInferenceModels = nil
	_, legacyRec := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, legacyPayload)
	if legacyRec.Code != http.StatusCreated {
		t.Fatalf("POST legacy plan status=%d want 201 body=%s", legacyRec.Code, legacyRec.Body.String())
	}
	var legacyCreated gen.PlatformPlan
	if err := json.Unmarshal(legacyRec.Body.Bytes(), &legacyCreated); err != nil {
		t.Fatalf("unmarshal legacy plan: %v", err)
	}
	if legacyCreated.Quotas.CloudInferenceModels != nil {
		t.Fatalf("expected omitted cloud_inference_models to remain nil (unconstrained), got %v", *legacyCreated.Quotas.CloudInferenceModels)
	}

	// Patch plan to explicit empty list [] ("none") and verify configured=true with 0 models.
	emptyModels := []string{}
	quotasPatch := payload.Quotas
	quotasPatch.CloudInferenceModels = &emptyModels
	_, patchRec := env.do(http.MethodPatch, "/api/v1/platform/plans/"+created.Id, "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		Quotas: &quotasPatch,
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /platform/plans status=%d want 200 body=%s", patchRec.Code, patchRec.Body.String())
	}
	entEmpty, err := entSvc.Resolve(context.Background(), acmeAccountID)
	if err != nil {
		t.Fatalf("entitlements.Resolve after empty patch: %v", err)
	}
	if !entEmpty.CloudInferenceModelsConfigured || len(entEmpty.CloudInferenceModels) != 0 {
		t.Fatalf("expected configured=true with 0 cloud models, got %+v", entEmpty)
	}
}

func TestCR034_AC3_BifrostEnabledModels(t *testing.T) {
	bfEnv := setupBifrostHandlerTestEnv(t)

	for _, entry := range []ports.PriceEntry{
		{
			Model:               "hugo/fast",
			SKUKind:             ports.UsageKindLLM,
			Provider:            "openai",
			UpstreamModel:       "gpt-4o-mini",
			InputPerMTokMicros:  150000,
			OutputPerMTokMicros: 600000,
			Enabled:             true,
			EffectiveFrom:       bfEnv.clock.Now().UTC().Add(-time.Hour),
		},
		{
			Model:               "hugo/pro",
			SKUKind:             ports.UsageKindLLM,
			Provider:            "anthropic",
			UpstreamModel:       "claude-sonnet-4-6",
			InputPerMTokMicros:  3000000,
			OutputPerMTokMicros: 15000000,
			Enabled:             true,
			EffectiveFrom:       bfEnv.clock.Now().UTC().Add(-time.Hour),
		},
	} {
		if err := bfEnv.meter.UpsertPrice(context.Background(), entry); err != nil {
			t.Fatalf("UpsertPrice(%s): %v", entry.Model, err)
		}
	}

	// Tenant roles must receive 403 on GET & PUT /api/v1/platform/bifrost/models.
	for _, persona := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test"} {
		_, rec := bfEnv.do(http.MethodGet, "/api/v1/platform/bifrost/models", persona, nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET /bifrost/models persona=%s status=%d want 403", persona, rec.Code)
		}
		_, rec = bfEnv.do(http.MethodPut, "/api/v1/platform/bifrost/models", persona, nil, map[string]any{
			"enabled_models": []string{"hugo/fast"},
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("PUT /bifrost/models persona=%s status=%d want 403", persona, rec.Code)
		}
	}

	// Operator GET returns catalog with enabled_in_router flags.
	_, listRec := bfEnv.do(http.MethodGet, "/api/v1/platform/bifrost/models", "operator@hugo.test", nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /bifrost/models status=%d want 200 body=%s", listRec.Code, listRec.Body.String())
	}
	var listResp gen.PlatformBifrostModelList
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal bifrost models: %v", err)
	}
	if len(listResp.Items) == 0 {
		t.Fatalf("expected non-empty catalog models in GET /bifrost/models")
	}

	// Reject BYOK/local plane smuggling (including nested/case-shifted cloud: prefixes)
	// and omitted/null enabled_models on PUT /api/v1/platform/bifrost/models.
	for _, smuggled := range []string{
		"personal_byok:openai/gpt-4.1",
		"cloud:personal_byok:openai/gpt-4.1",
		"CLOUD:team_byok:openai/gpt-4.1",
		"org_byok:openai/gpt-4.1",
		"byok:openai/gpt-4.1",
		"tenant_byok:openai/gpt-4.1",
		"cloud:local:ollama/llama3",
	} {
		_, badRec := bfEnv.do(http.MethodPut, "/api/v1/platform/bifrost/models", "operator@hugo.test", nil, map[string]any{
			"enabled_models": []string{smuggled},
		})
		if badRec.Code != http.StatusBadRequest && badRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 400/422 for smuggled %q in Bifrost enabled_models, got %d body=%s", smuggled, badRec.Code, badRec.Body.String())
		}
	}
	_, omittedRec := bfEnv.do(http.MethodPut, "/api/v1/platform/bifrost/models", "operator@hugo.test", nil, map[string]any{
		"reason": "accidental omit must not wipe models",
	})
	if omittedRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when enabled_models is omitted, got %d body=%s", omittedRec.Code, omittedRec.Body.String())
	}

	// Restrict Bifrost Router to only the first catalog model.
	targetModel := listResp.Items[0].ModelId
	_, putRec := bfEnv.do(http.MethodPut, "/api/v1/platform/bifrost/models", "operator@hugo.test", nil, map[string]any{
		"enabled_models": []string{targetModel},
	})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /bifrost/models status=%d want 200 body=%s", putRec.Code, putRec.Body.String())
	}
	var putResp gen.PlatformBifrostModelList
	if err := json.Unmarshal(putRec.Body.Bytes(), &putResp); err != nil {
		t.Fatalf("unmarshal put bifrost models: %v", err)
	}
	if len(putResp.EnabledModels) != 1 || putResp.EnabledModels[0] != targetModel {
		t.Fatalf("expected enabled_models=[%s], got %v", targetModel, putResp.EnabledModels)
	}

	// Overview enabled_models & offered_models reflect the router-enabled subset.
	_, ovRec := bfEnv.do(http.MethodGet, "/api/v1/platform/bifrost/overview", "operator@hugo.test", nil, nil)
	if ovRec.Code != http.StatusOK {
		t.Fatalf("GET /bifrost/overview status=%d want 200 body=%s", ovRec.Code, ovRec.Body.String())
	}
	var ov gen.PlatformBifrostOverview
	if err := json.Unmarshal(ovRec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	if ov.EnabledModels == nil || len(*ov.EnabledModels) != 1 || (*ov.EnabledModels)[0] != targetModel {
		t.Fatalf("expected overview enabled_models=[%s], got %+v", targetModel, ov.EnabledModels)
	}
	var enabledCount int
	for _, m := range ov.OfferedModels {
		if m.Enabled != nil && *m.Enabled {
			enabledCount++
			if m.Id != targetModel {
				t.Fatalf("expected only %s enabled in overview offered_models, got %s", targetModel, m.Id)
			}
		}
	}
	if enabledCount != 1 {
		t.Fatalf("expected 1 enabled model in overview offered_models, got %d (%+v)", enabledCount, ov.OfferedModels)
	}

	// Disabling all models must serialize enabled_models as [] (not null) in overview JSON.
	_, emptyPutRec := bfEnv.do(http.MethodPut, "/api/v1/platform/bifrost/models", "operator@hugo.test", nil, map[string]any{
		"enabled_models": []string{},
	})
	if emptyPutRec.Code != http.StatusOK {
		t.Fatalf("PUT empty enabled_models status=%d want 200 body=%s", emptyPutRec.Code, emptyPutRec.Body.String())
	}
	_, emptyOvRec := bfEnv.do(http.MethodGet, "/api/v1/platform/bifrost/overview", "operator@hugo.test", nil, nil)
	if emptyOvRec.Code != http.StatusOK {
		t.Fatalf("GET /bifrost/overview (empty) status=%d want 200 body=%s", emptyOvRec.Code, emptyOvRec.Body.String())
	}
	if bytes.Contains(emptyOvRec.Body.Bytes(), []byte(`"enabled_models":null`)) {
		t.Fatalf("overview enabled_models serialized as null instead of []: %s", emptyOvRec.Body.String())
	}
}
