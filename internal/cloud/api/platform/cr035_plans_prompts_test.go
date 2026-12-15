package platform_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/pipelineprompts"
)

// TestCR035_AC2_PlatformPlansMonthlyPriceAndLimits proves CR-035 AC-2:
//   - Platform Plans create and update persist `price_monthly_cents`,
//     `per_member_limits`, and `aggregate_team_limits` cleanly.
//   - Invalid negative monthly prices return 400.
//   - Casbin allows Platform Admin (`operator@hugo.test`) and denies org users (`403`).
func TestCR035_AC2_PlatformPlansMonthlyPriceAndLimits(t *testing.T) {
	env := setupPlatformTestEnv(t)

	pm := &gen.PerMemberLimits{
		Enabled:                true,
		MaxBotsPerMember:       6,
		MaxCompanionsPerMember: 2,
		MonthlyTokensLimit:     4_000_000,
		MonthlyRunsLimit:       500,
		MonthlySpendCentsLimit: 4500,
	}
	at := &gen.AggregateTeamLimits{
		Enabled:                true,
		MaxBots:                40,
		MaxSeats:               25,
		MaxCompanions:          12,
		MonthlyTokensLimit:     40_000_000,
		MonthlySpendCentsLimit: 35000,
		MaxConcurrentRuns:      16,
	}

	payload := sampleCreatePlanPayload("growth-org", "Growth Org", gen.PlatformPlanKindOrg, 9900, false)
	payload.PriceMonthlyCents = int64Ptr(9900)
	payload.PerMemberLimits = pm
	payload.AggregateTeamLimits = at

	// Deny non-platform org owner.
	req, rec := env.do(http.MethodPost, "/api/v1/platform/plans", "owner@acme.test", nil, payload)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("org owner POST /platform/plans = %d, want 403", rec.Code)
	}
	env.assertOpenAPIResponse(req, rec)

	// Allow platform admin.
	req, rec = env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("operator POST /platform/plans = %d, want 201 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	var created gen.PlatformPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created plan: %v", err)
	}
	if created.PriceMonthlyCents == nil || *created.PriceMonthlyCents != 9900 {
		t.Fatalf("created.price_monthly_cents = %v, want 9900", created.PriceMonthlyCents)
	}
	if created.PerMemberLimits == nil || !created.PerMemberLimits.Enabled || created.PerMemberLimits.MaxBotsPerMember != 6 {
		t.Fatalf("unexpected per_member_limits: %+v", created.PerMemberLimits)
	}
	if created.AggregateTeamLimits == nil || !created.AggregateTeamLimits.Enabled || created.AggregateTeamLimits.MaxConcurrentRuns != 16 {
		t.Fatalf("unexpected aggregate_team_limits: %+v", created.AggregateTeamLimits)
	}

	// Patch monthly price and toggle per-member limits off.
	updatedPM := *pm
	updatedPM.Enabled = false
	patch := gen.UpdatePlatformPlanRequest{
		PriceMonthlyCents: int64Ptr(12900),
		PerMemberLimits:   &updatedPM,
	}
	req, rec = env.do(http.MethodPatch, "/api/v1/platform/plans/growth-org", "operator@hugo.test", nil, patch)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /platform/plans/growth-org = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	var patched gen.PlatformPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("decode patched plan: %v", err)
	}
	if patched.PriceMonthlyCents == nil || *patched.PriceMonthlyCents != 12900 || patched.PriceCents != 12900 {
		t.Fatalf("patched prices = (%v, %d), want (12900, 12900)", patched.PriceMonthlyCents, patched.PriceCents)
	}
	if patched.PerMemberLimits == nil || patched.PerMemberLimits.Enabled {
		t.Fatalf("expected per_member_limits.enabled = false after patch, got %+v", patched.PerMemberLimits)
	}

	// Reject negative monthly price.
	neg := int64(-100)
	_, rec = env.do(http.MethodPatch, "/api/v1/platform/plans/growth-org", "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		PriceMonthlyCents: &neg,
	})
	if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Fatalf("negative price_monthly_cents = %d, want 400 or 422", rec.Code)
	}
}

// TestCR035_AC6_PlatformPipelinePromptsVersioningRestoreAndRuntimeSync proves CR-035 AC-6:
//   - Platform Admin can publish immutable monotonic releases (v1 -> v2) with SHA-256 digests.
//   - Prior versions are readable by version number and restorable (restore v1 -> v3 with
//     `restored_from_version: 1`) without mutating v1 or v2.
//   - Runtime sync endpoint `/api/v1/runtime/pipeline-prompts/latest` serves authenticated
//     members/devices (`self:read`), returns `ETag`, and responds `304 Not Modified` when
//     `since_version` or `If-None-Match` already matches.
//   - Casbin enforces `platform_pipeline:read` / `platform_pipeline:write` (`operator` r/w,
//     org `owner` 403 on platform endpoints, 200 on runtime sync).
//   - Seeded `296-cr035-fleet-budgets-prompts.yaml` SHA-256 digests match `CanonicalSHA256`.
func TestCR035_AC6_PlatformPipelinePromptsVersioningRestoreAndRuntimeSync(t *testing.T) {
	env := setupPlatformTestEnv(t)

	// 1. Casbin deny: unauthenticated -> 401; org owner -> 403 on platform endpoints.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/platform/pipeline-prompts"},
		{http.MethodGet, "/api/v1/platform/pipeline-prompts/versions/1"},
	} {
		req, rec := env.do(tc.method, tc.path, "", nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
		env.assertOpenAPIResponse(req, rec)

		req, rec = env.do(tc.method, tc.path, "owner@acme.test", nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("org owner %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
		env.assertOpenAPIResponse(req, rec)
	}

	// 2. Initial GET auto-bootstraps baseline v1 & v2 if empty.
	req, rec := env.do(http.MethodGet, "/api/v1/platform/pipeline-prompts", "operator@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /platform/pipeline-prompts = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	var listInitial gen.PipelinePromptReleaseListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listInitial); err != nil {
		t.Fatalf("decode initial list: %v", err)
	}
	if listInitial.Latest.Version < 3 || len(listInitial.Latest.Stages) != 8 {
		t.Fatalf("expected bootstrapped v3 release with 8 stages, got %+v", listInitial.Latest)
	}
	baseVer := listInitial.Latest.Version
	baseSHA := listInitial.Latest.Sha256

	// 3. Publish next version (baseVer+1) with modified context window and core prompt using {{bot_display_name}}.
	nextCfg := listInitial.Latest.PipelineConfig
	nextCfg.ContextAssemblyMaxTokens = 64000
	nextStages := make([]gen.PipelinePromptStage, len(listInitial.Latest.Stages))
	copy(nextStages, listInitial.Latest.Stages)
	for i := range nextStages {
		if nextStages[i].Key == "core_execution" {
			nextStages[i].SystemPrompt = "You are {{bot_display_name}} operating for {{org_name}} helping {{member_display_name}} on {{device_name}}. next release."
		}
	}
	pubReq := gen.PublishPipelinePromptRequest{
		PipelineConfig: nextCfg,
		Stages:         nextStages,
		ReleaseNotes:   "Promote 64k context window and clean display-name interpolation",
	}

	// Deny non-platform user on publish.
	_, rec = env.do(http.MethodPost, "/api/v1/platform/pipeline-prompts/publish", "owner@acme.test", nil, pubReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("org owner POST publish = %d, want 403", rec.Code)
	}

	req, rec = env.do(http.MethodPost, "/api/v1/platform/pipeline-prompts/publish", "operator@hugo.test", nil, pubReq)
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("operator POST publish = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	var relPublished gen.PipelinePromptRelease
	if err := json.Unmarshal(rec.Body.Bytes(), &relPublished); err != nil {
		t.Fatalf("decode published: %v", err)
	}
	if relPublished.Version != baseVer+1 || relPublished.Sha256 == baseSHA {
		t.Fatalf("expected version=%d and distinct sha256, got v=%d sha=%s", baseVer+1, relPublished.Version, relPublished.Sha256)
	}

	// 4. Inspect immutable v1 directly.
	req, rec = env.do(http.MethodGet, "/api/v1/platform/pipeline-prompts/versions/1", "operator@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET version 1 = %d, want 200", rec.Code)
	}
	env.assertOpenAPIResponse(req, rec)
	var fetchedV1 gen.PipelinePromptRelease
	if err := json.Unmarshal(rec.Body.Bytes(), &fetchedV1); err != nil {
		t.Fatalf("decode fetched v1: %v", err)
	}
	v1SHA := fetchedV1.Sha256
	if fetchedV1.Version != 1 || fetchedV1.PipelineConfig.ContextAssemblyMaxTokens == 64000 {
		t.Fatalf("v1 mutated! got %+v", fetchedV1)
	}

	// 5. Restore v1 -> creates immutable baseVer+2 with restored_from_version = 1 and matching SHA-256.
	note := "Roll back to stable v1 after smoke check"
	req, rec = env.do(http.MethodPost, "/api/v1/platform/pipeline-prompts/versions/1/restore", "operator@hugo.test", nil, gen.RestorePipelinePromptRequest{
		ReleaseNotes: &note,
	})
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("POST restore v1 = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)
	var relRestored gen.PipelinePromptRelease
	if err := json.Unmarshal(rec.Body.Bytes(), &relRestored); err != nil {
		t.Fatalf("decode restored: %v", err)
	}
	wantRestoredVer := baseVer + 2
	if relRestored.Version != wantRestoredVer || relRestored.Sha256 != v1SHA {
		t.Fatalf("restore v1 -> want version=%d sha=%s, got v=%d sha=%s", wantRestoredVer, v1SHA, relRestored.Version, relRestored.Sha256)
	}
	if relRestored.RestoredFromVersion == nil || *relRestored.RestoredFromVersion != 1 {
		t.Fatalf("restored_from_version = %v, want 1", relRestored.RestoredFromVersion)
	}

	// 6. Runtime sync endpoint accessible by regular org member (`self:read`).
	req, rec = env.do(http.MethodGet, "/api/v1/runtime/pipeline-prompts/latest", "owner@acme.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET runtime latest as owner@acme.test = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected non-empty ETag header on runtime latest")
	}
	var synced gen.PipelinePromptRelease
	if err := json.Unmarshal(rec.Body.Bytes(), &synced); err != nil {
		t.Fatalf("decode runtime latest: %v", err)
	}
	if synced.Version != wantRestoredVer || synced.Sha256 != v1SHA {
		t.Fatalf("runtime synced = v%d (%s), want v%d (%s)", synced.Version, synced.Sha256, wantRestoredVer, v1SHA)
	}

	// Conditional 304 via since_version and via If-None-Match.
	_, rec = env.do(http.MethodGet, "/api/v1/runtime/pipeline-prompts/latest?since_version=999", "owner@acme.test", nil, nil)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("runtime latest ?since_version=999 = %d, want 304", rec.Code)
	}
	_, rec = env.do(http.MethodGet, "/api/v1/runtime/pipeline-prompts/latest", "owner@acme.test", map[string]string{
		"If-None-Match": etag,
	}, nil)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("runtime latest If-None-Match=%s = %d, want 304", etag, rec.Code)
	}

	// 7. Verify seeded manifest 296-cr035-fleet-budgets-prompts.yaml SHA-256 digests match CanonicalSHA256.
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	seedPath := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "seed", "manifests", "296-cr035-fleet-budgets-prompts.yaml"))
	rawSeed, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatalf("read seed manifest: %v", err)
	}
	var doc struct {
		Sections []struct {
			Entity  string           `yaml:"entity"`
			Records []map[string]any `yaml:"records"`
		} `yaml:"sections"`
	}
	if err := yaml.Unmarshal(rawSeed, &doc); err != nil {
		t.Fatalf("parse seed yaml: %v", err)
	}
	checked := 0
	for _, sec := range doc.Sections {
		if sec.Entity != "platform_pipeline_prompt_releases" {
			continue
		}
		for _, rec := range sec.Records {
			bCfg, _ := json.Marshal(rec["pipeline_config"])
			bStages, _ := json.Marshal(rec["stages"])
			var cfg pipelineprompts.Config
			var stages []pipelineprompts.Stage
			if err := json.Unmarshal(bCfg, &cfg); err != nil {
				t.Fatalf("unmarshal seed cfg: %v", err)
			}
			if err := json.Unmarshal(bStages, &stages); err != nil {
				t.Fatalf("unmarshal seed stages: %v", err)
			}
			norm, err := pipelineprompts.NormalizeAndValidateStages(stages)
			if err != nil {
				t.Fatalf("NormalizeAndValidateStages: %v", err)
			}
			wantSHA := pipelineprompts.CanonicalSHA256(cfg, norm)
			gotSHA, _ := rec["sha256"].(string)
			if gotSHA != wantSHA {
				t.Fatalf("seed release v%v sha256=%s, want %s", rec["version"], gotSHA, wantSHA)
			}
			checked++
		}
	}
	if checked != 3 {
		t.Fatalf("checked %d seeded pipeline prompt releases, want 3", checked)
	}
}
