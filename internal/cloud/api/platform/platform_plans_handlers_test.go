package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func strPtr(s string) *string { return &s }
func int64Ptr(v int64) *int64 { return &v }
func boolPtr(b bool) *bool    { return &b }

func sampleCreatePlanPayload(slug, displayName string, kind gen.PlatformPlanKind, priceCents int64, isDefault bool) gen.CreatePlatformPlanRequest {
	desc := "Managed plan for " + displayName
	tier := slug
	currency := "USD"
	interval := gen.Month
	status := gen.PlatformPlanStatusActive
	isPublic := true
	return gen.CreatePlatformPlanRequest{
		Slug:            slug,
		DisplayName:     displayName,
		Description:     &desc,
		Kind:            kind,
		Tier:            &tier,
		PriceCents:      &priceCents,
		Currency:        &currency,
		BillingInterval: &interval,
		Status:          &status,
		IsDefault:       &isDefault,
		IsPublic:        &isPublic,
		Quotas: gen.PlatformPlanQuotas{
			MaxBots:              25,
			MaxSeats:             15,
			MaxCompanions:        5,
			MaxAlwaysOn:          2,
			ComputerHoursPerMo:   250,
			MaxRoutinesPerBot:    75,
			MonthlyTokenLimit:    20000000,
			MonthlySpendLimitUsd: 150,
			InferenceCreditUsd:   100,
			StorageGb:            200,
			AllowedSizes:         []gen.PlatformPlanQuotasAllowedSizes{gen.Small, gen.Standard},
			AllowedProviders:     []gen.PlatformPlanQuotasAllowedProviders{gen.PlatformPlanQuotasAllowedProvidersDocker, gen.PlatformPlanQuotasAllowedProvidersE2b},
			HugoInferenceEnabled: true,
		},
	}
}

func TestAC1_PlatformPlansCasbinAllowAndDeny(t *testing.T) {
	env := setupPlatformTestEnv(t)

	// Unauthenticated callers -> 401 on GET, POST, PATCH.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/platform/plans", nil},
		{http.MethodPost, "/api/v1/platform/plans", sampleCreatePlanPayload("starter", "Starter", gen.PlatformPlanKindPersonal, 1500, false)},
		{http.MethodPatch, "/api/v1/platform/plans/pro", gen.UpdatePlatformPlanRequest{DisplayName: strPtr("Pro Plus")}},
	} {
		req, rec := env.do(tc.method, tc.path, "", nil, tc.body)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s unauthenticated = %d, want 401 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		env.assertOpenAPIResponse(req, rec)
	}

	// Non-Platform-Admin (org owner) -> 403 Forbidden on GET, POST, PATCH.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/platform/plans", nil},
		{http.MethodPost, "/api/v1/platform/plans", sampleCreatePlanPayload("starter", "Starter", gen.PlatformPlanKindPersonal, 1500, false)},
		{http.MethodPatch, "/api/v1/platform/plans/pro", gen.UpdatePlatformPlanRequest{DisplayName: strPtr("Pro Plus")}},
	} {
		req, rec := env.do(tc.method, tc.path, "owner@acme.test", nil, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s as owner@acme.test = %d, want 403 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		env.assertOpenAPIResponse(req, rec)
	}

	// Platform Admin (operator@hugo.test) -> allowed (200 on GET).
	req, rec := env.do(http.MethodGet, "/api/v1/platform/plans", "operator@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/platform/plans as operator = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)
}

func TestAC2_ListPlatformPlansCountsFiltersAndPagination(t *testing.T) {
	env := setupPlatformTestEnv(t)
	ctx := context.Background()

	// Seed an archived org plan so we can verify active/archived counts and filters.
	archivedEnt := computers.JSON(`{
		"description": "Legacy deprecated plan",
		"kind": "org",
		"tier": "legacy",
		"price_cents": 4900,
		"currency": "USD",
		"billing_interval": "month",
		"status": "archived",
		"is_default": false,
		"is_public": false,
		"max_bots": 5,
		"max_seats": 3,
		"max_companions": 1,
		"max_always_on": 0,
		"computer_hours_per_mo": 10,
		"max_routines_per_bot": 10,
		"monthly_token_limit": 500000,
		"monthly_spend_limit_usd": 20,
		"inference_credit_usd": 20,
		"storage_gb": 10,
		"allowed_sizes": ["small"],
		"allowed_providers": ["docker"],
		"hugo_inference_enabled": false
	}`)
	if err := env.plans.Put(ctx, computers.Plan{ID: "legacy-org", Name: "Legacy Org", Entitlements: archivedEnt}); err != nil {
		t.Fatalf("seed legacy-org plan: %v", err)
	}

	req, rec := env.do(http.MethodGet, "/api/v1/platform/plans", "operator@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/platform/plans = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	var listResp gen.PlatformPlanListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if listResp.TotalCount == nil || *listResp.TotalCount != 4 {
		t.Fatalf("total_count = %v, want 4", listResp.TotalCount)
	}
	if listResp.ActiveCount == nil || *listResp.ActiveCount != 3 {
		t.Fatalf("active_count = %v, want 3", listResp.ActiveCount)
	}
	if listResp.ArchivedCount == nil || *listResp.ArchivedCount != 1 {
		t.Fatalf("archived_count = %v, want 1", listResp.ArchivedCount)
	}

	byID := make(map[string]gen.PlatformPlan, len(listResp.Items))
	for _, item := range listResp.Items {
		byID[item.Id] = item
	}
	if byID["pro"].AccountCount != 1 {
		t.Fatalf("pro account_count = %d, want 1 (acme)", byID["pro"].AccountCount)
	}
	if byID["free"].AccountCount != 1 {
		t.Fatalf("free account_count = %d, want 1 (globex)", byID["free"].AccountCount)
	}
	if byID["legacy-org"].Status != gen.PlatformPlanStatusArchived {
		t.Fatalf("legacy-org status = %q, want archived", byID["legacy-org"].Status)
	}
	if byID["legacy-org"].Quotas.HugoInferenceEnabled {
		t.Fatalf("legacy-org hugo_inference_enabled = true, want false")
	}

	// Filter status=archived&kind=org.
	req2, rec2 := env.do(http.MethodGet, "/api/v1/platform/plans?status=archived&kind=org", "operator@hugo.test", nil, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET filtered plans = %d, want 200", rec2.Code)
	}
	env.assertOpenAPIResponse(req2, rec2)
	var archivedResp gen.PlatformPlanListResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &archivedResp); err != nil {
		t.Fatalf("decode archived response: %v", err)
	}
	if len(archivedResp.Items) != 1 || archivedResp.Items[0].Id != "legacy-org" {
		t.Fatalf("archived org items = %+v, want [legacy-org]", archivedResp.Items)
	}

	// Pagination limit=2 + cursor.
	req3, rec3 := env.do(http.MethodGet, "/api/v1/platform/plans?limit=2", "operator@hugo.test", nil, nil)
	if rec3.Code != http.StatusOK {
		t.Fatalf("GET page 1 = %d, want 200", rec3.Code)
	}
	env.assertOpenAPIResponse(req3, rec3)
	var page1 gen.PlatformPlanListResponse
	if err := json.Unmarshal(rec3.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("page1 len=%d next_cursor=%v, want 2 items + cursor", len(page1.Items), page1.NextCursor)
	}
	req4, rec4 := env.do(http.MethodGet, "/api/v1/platform/plans?limit=2&cursor="+*page1.NextCursor, "operator@hugo.test", nil, nil)
	if rec4.Code != http.StatusOK {
		t.Fatalf("GET page 2 = %d, want 200", rec4.Code)
	}
	env.assertOpenAPIResponse(req4, rec4)
	var page2 gen.PlatformPlanListResponse
	if err := json.Unmarshal(rec4.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if len(page2.Items) != 2 {
		t.Fatalf("page2 len=%d, want 2", len(page2.Items))
	}
}

func TestAC3_CreatePlatformPlanValidationDefaultSwapIdempotencyAndAudit(t *testing.T) {
	env := setupPlatformTestEnv(t)
	ctx := context.Background()

	// Seed an initial default org plan so we can verify default swap.
	initialOrg := sampleCreatePlanPayload("team-alpha", "Team Alpha", gen.PlatformPlanKindOrg, 9900, true)
	req0, rec0 := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", map[string]string{
		"Idempotency-Key": "plan-create-team-alpha",
	}, initialOrg)
	if rec0.Code != http.StatusCreated {
		t.Fatalf("POST team-alpha = %d, want 201 (body=%s)", rec0.Code, rec0.Body.String())
	}
	env.assertOpenAPIResponse(req0, rec0)
	if loc := rec0.Header().Get("Location"); loc != "/api/v1/platform/plans/team-alpha" {
		t.Fatalf("Location = %q, want /api/v1/platform/plans/team-alpha", loc)
	}
	var createdAlpha gen.PlatformPlan
	if err := json.Unmarshal(rec0.Body.Bytes(), &createdAlpha); err != nil {
		t.Fatalf("decode createdAlpha: %v", err)
	}
	if !createdAlpha.IsDefault || createdAlpha.AuditId == nil || *createdAlpha.AuditId == "" {
		t.Fatalf("expected is_default=true and non-empty audit_id, got %+v", createdAlpha)
	}

	// Idempotent replay with same Idempotency-Key returns same 201 body without 409.
	_, recReplay := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", map[string]string{
		"Idempotency-Key": "plan-create-team-alpha",
	}, initialOrg)
	if recReplay.Code != http.StatusCreated {
		t.Fatalf("idempotent replay = %d, want 201 (body=%s)", recReplay.Code, recReplay.Body.String())
	}

	// Duplicate slug with new key -> 409 Conflict.
	reqDup, recDup := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, initialOrg)
	if recDup.Code != http.StatusConflict {
		t.Fatalf("duplicate slug = %d, want 409 (body=%s)", recDup.Code, recDup.Body.String())
	}
	env.assertOpenAPIResponse(reqDup, recDup)

	// Invalid payload: archived + is_default -> 422.
	badArchivedDefault := sampleCreatePlanPayload("bad-archived", "Bad Archived", gen.PlatformPlanKindPersonal, 0, true)
	archived := gen.PlatformPlanStatusArchived
	badArchivedDefault.Status = &archived
	reqBad, recBad := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, badArchivedDefault)
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("archived+default = %d, want 422 (body=%s)", recBad.Code, recBad.Body.String())
	}
	env.assertOpenAPIResponse(reqBad, recBad)

	// Create a second default org plan -> clears is_default on team-alpha atomically.
	secondOrg := sampleCreatePlanPayload("team-beta", "Team Beta", gen.PlatformPlanKindOrg, 14900, true)
	reqBeta, recBeta := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, secondOrg)
	if recBeta.Code != http.StatusCreated {
		t.Fatalf("POST team-beta = %d, want 201 (body=%s)", recBeta.Code, recBeta.Body.String())
	}
	env.assertOpenAPIResponse(reqBeta, recBeta)

	// Verify team-alpha is no longer default, while team-beta is default.
	_, recList := env.do(http.MethodGet, "/api/v1/platform/plans?kind=org", "operator@hugo.test", nil, nil)
	var orgPlans gen.PlatformPlanListResponse
	if err := json.Unmarshal(recList.Body.Bytes(), &orgPlans); err != nil {
		t.Fatalf("decode orgPlans: %v", err)
	}
	defaults := 0
	for _, p := range orgPlans.Items {
		if p.Id == "team-alpha" && p.IsDefault {
			t.Fatalf("team-alpha should have had is_default cleared")
		}
		if p.Id == "team-beta" && !p.IsDefault {
			t.Fatalf("team-beta should be default")
		}
		if p.IsDefault {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("org default plans = %d, want 1", defaults)
	}

	// Verify audit chain recorded platform.plan.create events.
	events, err := env.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("list audit events: %v", err)
	}
	foundCreate := 0
	for _, ev := range events.Items {
		if ev.Action == "platform.plan.create" {
			foundCreate++
		}
	}
	if foundCreate < 2 {
		t.Fatalf("platform.plan.create audit events = %d, want >= 2", foundCreate)
	}
}

func TestAC4_UpdateAndArchivePlatformPlanNonDestructiveAndAudit(t *testing.T) {
	env := setupPlatformTestEnv(t)
	ctx := context.Background()

	// Unknown plan -> 404.
	req404, rec404 := env.do(http.MethodPatch, "/api/v1/platform/plans/does-not-exist", "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		DisplayName: strPtr("Ghost"),
	})
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("PATCH unknown plan = %d, want 404 (body=%s)", rec404.Code, rec404.Body.String())
	}
	env.assertOpenAPIResponse(req404, rec404)

	// Mark `pro` (which has 1 active account: acme) as default personal plan and update pricing/quotas.
	newQuotas := gen.PlatformPlanQuotas{
		MaxBots:              20,
		MaxSeats:             8,
		MaxCompanions:        4,
		MaxAlwaysOn:          2,
		ComputerHoursPerMo:   180,
		MaxRoutinesPerBot:    60,
		MonthlyTokenLimit:    12000000,
		MonthlySpendLimitUsd: 90,
		InferenceCreditUsd:   90,
		StorageGb:            100,
		AllowedSizes:         []gen.PlatformPlanQuotasAllowedSizes{gen.Small, gen.Standard},
		AllowedProviders:     []gen.PlatformPlanQuotasAllowedProviders{gen.PlatformPlanQuotasAllowedProvidersDocker, gen.PlatformPlanQuotasAllowedProvidersFly},
		HugoInferenceEnabled: true,
	}
	reqPatch, recPatch := env.do(http.MethodPatch, "/api/v1/platform/plans/pro", "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		DisplayName: strPtr("Pro Updated"),
		Description: strPtr("Expanded Pro quotas"),
		PriceCents:  int64Ptr(3900),
		IsDefault:   boolPtr(true),
		Quotas:      &newQuotas,
	})
	if recPatch.Code != http.StatusOK {
		t.Fatalf("PATCH pro = %d, want 200 (body=%s)", recPatch.Code, recPatch.Body.String())
	}
	env.assertOpenAPIResponse(reqPatch, recPatch)

	var updatedPro gen.PlatformPlan
	if err := json.Unmarshal(recPatch.Body.Bytes(), &updatedPro); err != nil {
		t.Fatalf("decode updatedPro: %v", err)
	}
	if updatedPro.DisplayName != "Pro Updated" || updatedPro.PriceCents != 3900 || !updatedPro.IsDefault || updatedPro.AccountCount != 1 {
		t.Fatalf("unexpected updatedPro: %+v", updatedPro)
	}
	if updatedPro.AuditId == nil || *updatedPro.AuditId == "" {
		t.Fatalf("expected non-empty audit_id on PATCH")
	}

	// Verify unknown custom entitlement keys from earlier seed (`always_on`) were preserved in JSONB.
	storedRow, err := env.plans.Get(ctx, "pro")
	if err != nil {
		t.Fatalf("get stored pro: %v", err)
	}
	var rawEnt map[string]any
	if err := json.Unmarshal(storedRow.Entitlements, &rawEnt); err != nil {
		t.Fatalf("unmarshal stored entitlements: %v", err)
	}
	if rawEnt["always_on"] != true {
		t.Fatalf("expected legacy entitlement key always_on=true to be preserved, got %v", rawEnt["always_on"])
	}

	// Explicitly sending status=archived + is_default=true -> 422.
	archived := gen.PlatformPlanStatusArchived
	reqBadArch, recBadArch := env.do(http.MethodPatch, "/api/v1/platform/plans/pro", "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		Status:    &archived,
		IsDefault: boolPtr(true),
	})
	if recBadArch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH archived+default = %d, want 422 (body=%s)", recBadArch.Code, recBadArch.Body.String())
	}
	env.assertOpenAPIResponse(reqBadArch, recBadArch)

	// Archiving referenced `pro` plan (account_count == 1) succeeds non-destructively and clears is_default.
	reqArch, recArch := env.do(http.MethodPatch, "/api/v1/platform/plans/pro", "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		Status: &archived,
	})
	if recArch.Code != http.StatusOK {
		t.Fatalf("PATCH archive pro = %d, want 200 (body=%s)", recArch.Code, recArch.Body.String())
	}
	env.assertOpenAPIResponse(reqArch, recArch)

	var archivedPro gen.PlatformPlan
	if err := json.Unmarshal(recArch.Body.Bytes(), &archivedPro); err != nil {
		t.Fatalf("decode archivedPro: %v", err)
	}
	if archivedPro.Status != gen.PlatformPlanStatusArchived || archivedPro.IsDefault || archivedPro.AccountCount != 1 {
		t.Fatalf("unexpected archivedPro: %+v", archivedPro)
	}

	// Reactivate `pro` cleanly.
	active := gen.PlatformPlanStatusActive
	reqAct, recAct := env.do(http.MethodPatch, "/api/v1/platform/plans/pro", "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		Status: &active,
	})
	if recAct.Code != http.StatusOK {
		t.Fatalf("PATCH reactivate pro = %d, want 200 (body=%s)", recAct.Code, recAct.Body.String())
	}
	env.assertOpenAPIResponse(reqAct, recAct)

	// Audit chain contains platform.plan.update rows.
	events, err := env.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("list audit events: %v", err)
	}
	foundUpdate := 0
	for _, ev := range events.Items {
		if ev.Action == "platform.plan.update" {
			foundUpdate++
		}
	}
	if foundUpdate < 3 {
		t.Fatalf("platform.plan.update audit events = %d, want >= 3", foundUpdate)
	}
}

func TestAC5_WireAppSQLitePlanAccountCountsAndTx(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	dbPath := filepath.Join(t.TempDir(), "wire_plans_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	if err := store.DB().WithContext(ctx).Exec(`
		CREATE TABLE IF NOT EXISTS plans (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			entitlements TEXT NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create plans table: %v", err)
	}
	compStore, err := computers.NewStore(store.DB(), computers.DialectSQLite)
	if err != nil {
		t.Fatalf("computers.NewStore: %v", err)
	}
	if err := compStore.Plans().Put(ctx, computers.Plan{
		ID:           "pro",
		Name:         "Pro",
		Entitlements: computers.JSON(`{"kind":"personal","status":"active","price_cents":2900,"max_bots":10,"max_seats":5,"max_companions":3,"max_always_on":1}`),
	}); err != nil {
		t.Fatalf("seed pro plan: %v", err)
	}
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	a, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		ServiceName: "hugo-cloud-api",
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	a.Clock = clk
	a.Repos.Register("core.store", store)

	enf, err := enforcer.New(enforcer.Config{DB: store.DB(), Clock: clk})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	if _, err := enf.AddPolicy(ctx, "role:operator", "*", "platform_plan", "read", "allow"); err != nil {
		t.Fatalf("AddPolicy read: %v", err)
	}
	if _, err := enf.AddPolicy(ctx, "role:operator", "*", "platform_plan", "write", "allow"); err != nil {
		t.Fatalf("AddPolicy write: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(operatorUserID), "role:operator", enforcer.PlatformDomain); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}
	a.Enforcer = enf

	platformapi.WireApp(a)

	// Invoke ListPlatformPlans directly on wired a.Server with operator principal.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/platform/plans", nil)
	req = req.WithContext(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
		Subject: enforcer.SubjectForUser(operatorUserID),
		UserID:  operatorUserID,
	}))
	rec := httptest.NewRecorder()
	a.Server.ListPlatformPlans(rec, req, gen.ListPlatformPlansParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("wired ListPlatformPlans = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var resp gen.PlatformPlanListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode wired resp: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Id != "pro" || resp.Items[0].AccountCount != 2 {
		t.Fatalf("wired plans = %+v, want pro with account_count=2", resp.Items)
	}

	// Verify audit chain persisted in SQLite on POST via dbPlanRepo.RunPlanUpdateTx.
	bodyBytes, err := json.Marshal(sampleCreatePlanPayload("scale", "Scale", gen.PlatformPlanKindOrg, 19900, true))
	if err != nil {
		t.Fatalf("marshal scale: %v", err)
	}
	reqPost := httptest.NewRequest(http.MethodPost, "/api/v1/platform/plans", bytesReader(bodyBytes))
	reqPost.Header.Set("Content-Type", "application/json")
	reqPost = reqPost.WithContext(enforcer.WithPrincipal(reqPost.Context(), enforcer.Principal{
		Subject: enforcer.SubjectForUser(operatorUserID),
		UserID:  operatorUserID,
	}))
	recPost := httptest.NewRecorder()
	a.Server.CreatePlatformPlan(recPost, reqPost, gen.CreatePlatformPlanParams{})
	if recPost.Code != http.StatusCreated {
		t.Fatalf("wired CreatePlatformPlan = %d, want 201 (body=%s)", recPost.Code, recPost.Body.String())
	}

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	audPage, err := appStore.AuditEvents().List(ports.WithAccount(ctx, "00000000000000000000000000"), ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("list sqlite audit: %v", err)
	}
	if len(audPage.Items) == 0 || audPage.Items[0].Action != "platform.plan.create" {
		t.Fatalf("expected transactional audit row platform.plan.create, got %+v", audPage.Items)
	}
}

func bytesReader(b []byte) *bytes.Reader {
	return bytes.NewReader(b)
}

func TestAC6_PlatformPlanReasonValidationAuditAndPreRegisteredPlanRepoTx(t *testing.T) {
	env := setupPlatformTestEnv(t)
	ctx := context.Background()

	// Oversized reason (> 500 chars) must fail validation with 422 on POST and PATCH.
	tooLong := strings.Repeat("r", 501)
	badCreate := sampleCreatePlanPayload("reason-too-long", "Reason Too Long", gen.PlatformPlanKindOrg, 1000, false)
	badCreate.Reason = &tooLong
	reqBadPost, recBadPost := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, badCreate)
	if recBadPost.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST oversized reason = %d, want 422 (body=%s)", recBadPost.Code, recBadPost.Body.String())
	}
	env.assertOpenAPIResponse(reqBadPost, recBadPost)

	reqBadPatch, recBadPatch := env.do(http.MethodPatch, "/api/v1/platform/plans/pro", "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		Reason: &tooLong,
	})
	if recBadPatch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH oversized reason = %d, want 422 (body=%s)", recBadPatch.Code, recBadPatch.Body.String())
	}
	env.assertOpenAPIResponse(reqBadPatch, recBadPatch)

	// Valid reason is persisted in tamper-evident audit_events.target.
	goodReason := "Annual Q4 enterprise pricing rollout"
	goodCreate := sampleCreatePlanPayload("enterprise-q4", "Enterprise Q4", gen.PlatformPlanKindOrg, 29900, false)
	goodCreate.Reason = &goodReason
	reqGood, recGood := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, goodCreate)
	if recGood.Code != http.StatusCreated {
		t.Fatalf("POST with reason = %d, want 201 (body=%s)", recGood.Code, recGood.Body.String())
	}
	env.assertOpenAPIResponse(reqGood, recGood)

	events, err := env.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("list audit events: %v", err)
	}
	foundReason := false
	for _, ev := range events.Items {
		if ev.Action == "platform.plan.create" && ev.Target != nil && strings.Contains(*ev.Target, goodReason) {
			foundReason = true
			break
		}
	}
	if !foundReason {
		t.Fatalf("expected audit_events.target to record reason %q", goodReason)
	}

	// Verify WireApp wraps a pre-registered *computers.PlanRepository (like entitlements.WireApp)
	// in the transactional dbPlanRepo wrapper so mutations write atomic audit rows.
	now := time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	dbPath := filepath.Join(t.TempDir(), "wire_prereg_plans.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	store, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if err := store.DB().WithContext(ctx).Exec(`
		CREATE TABLE IF NOT EXISTS plans (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			entitlements TEXT NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create plans table: %v", err)
	}
	compStore, err := computers.NewStore(store.DB(), computers.DialectSQLite)
	if err != nil {
		t.Fatalf("computers.NewStore: %v", err)
	}

	a, err := app.New(ctx, app.Config{Role: app.RoleAPI, Env: "local", ServiceName: "hugo-cloud-api"})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	a.Clock = clk
	a.Repos.Register("core.store", store)
	// Simulate production cmd/hugo-cloud/wire.go ordering:
	// 1. wireCloudPolicy registers *approvals.AuditChain under approvals.audit_chain
	// 2. entitlements.WireApp registers *computers.PlanRepository under computers.plans
	// 3. platformapi.WireApp wraps *computers.PlanRepository in transactional dbPlanRepo.
	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	a.Repos.Register(platformapi.RepoKeyAuditChain, appStore.AuditChain())
	a.Repos.Register(platformapi.RepoKeyPlans, compStore.Plans())

	enf, err := enforcer.New(enforcer.Config{DB: store.DB(), Clock: clk})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	_, _ = enf.AddPolicy(ctx, "role:operator", "*", "platform_plan", "write", "allow")
	_, _ = enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(operatorUserID), "role:operator", enforcer.PlatformDomain)
	a.Enforcer = enf

	platformapi.WireApp(a)

	bodyBytes, err := json.Marshal(sampleCreatePlanPayload("wired-tx", "Wired Tx", gen.PlatformPlanKindOrg, 5000, true))
	if err != nil {
		t.Fatalf("marshal wired-tx: %v", err)
	}
	reqPost := httptest.NewRequest(http.MethodPost, "/api/v1/platform/plans", bytesReader(bodyBytes))
	reqPost.Header.Set("Content-Type", "application/json")
	reqPost = reqPost.WithContext(enforcer.WithPrincipal(reqPost.Context(), enforcer.Principal{
		Subject: enforcer.SubjectForUser(operatorUserID),
		UserID:  operatorUserID,
	}))
	recPost := httptest.NewRecorder()
	a.Server.CreatePlatformPlan(recPost, reqPost, gen.CreatePlatformPlanParams{})
	if recPost.Code != http.StatusCreated {
		t.Fatalf("pre-registered repo CreatePlatformPlan = %d, want 201 (body=%s)", recPost.Code, recPost.Body.String())
	}

	audPage, err := appStore.AuditEvents().List(ports.WithAccount(ctx, "00000000000000000000000000"), ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("list sqlite audit: %v", err)
	}
	if len(audPage.Items) == 0 || audPage.Items[0].Action != "platform.plan.create" {
		t.Fatalf("expected atomic transactional audit row platform.plan.create, got %+v", audPage.Items)
	}
}

func TestAC7_KeysetCursorResilienceAndStrictCreateEnumValidation(t *testing.T) {
	env := setupPlatformTestEnv(t)

	// Empty/whitespace currency, billing_interval, and status must fail with 422 on POST.
	emptyStr := "   "
	badCurr := sampleCreatePlanPayload("bad-curr", "Bad Curr", gen.PlatformPlanKindOrg, 1000, false)
	badCurr.Currency = &emptyStr
	reqC, recC := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, badCurr)
	if recC.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST empty currency = %d, want 422 (body=%s)", recC.Code, recC.Body.String())
	}
	env.assertOpenAPIResponse(reqC, recC)

	emptyInterval := gen.PlatformPlanBillingInterval(" ")
	badInt := sampleCreatePlanPayload("bad-int", "Bad Int", gen.PlatformPlanKindOrg, 1000, false)
	badInt.BillingInterval = &emptyInterval
	reqI, recI := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, badInt)
	if recI.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST empty billing_interval = %d, want 422 (body=%s)", recI.Code, recI.Body.String())
	}
	env.assertOpenAPIResponse(reqI, recI)

	emptyStatus := gen.PlatformPlanStatus("")
	badSt := sampleCreatePlanPayload("bad-st", "Bad St", gen.PlatformPlanKindOrg, 1000, false)
	badSt.Status = &emptyStatus
	reqS, recS := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, badSt)
	if recS.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST empty status = %d, want 422 (body=%s)", recS.Code, recS.Body.String())
	}
	env.assertOpenAPIResponse(reqS, recS)

	// Keyset cursor pagination must continue cleanly even if the page-1 boundary plan
	// is archived (removed from status=active filter) before page 2 is fetched.
	reqP1, recP1 := env.do(http.MethodGet, "/api/v1/platform/plans?status=active&limit=1", "operator@hugo.test", nil, nil)
	if recP1.Code != http.StatusOK {
		t.Fatalf("GET page 1 = %d, want 200 (body=%s)", recP1.Code, recP1.Body.String())
	}
	env.assertOpenAPIResponse(reqP1, recP1)
	var page1 gen.PlatformPlanListResponse
	if err := json.Unmarshal(recP1.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(page1.Items) != 1 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("expected 1 item + next_cursor on page 1, got %+v", page1)
	}

	// Archive the boundary item from page 1.
	archived := gen.PlatformPlanStatusArchived
	isDefFalse := false
	reqArch, recArch := env.do(http.MethodPatch, "/api/v1/platform/plans/"+page1.Items[0].Id, "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		Status:    &archived,
		IsDefault: &isDefFalse,
	})
	if recArch.Code != http.StatusOK {
		t.Fatalf("PATCH archive boundary plan = %d, want 200 (body=%s)", recArch.Code, recArch.Body.String())
	}
	env.assertOpenAPIResponse(reqArch, recArch)

	// Fetch page 2 with the old cursor — must still yield the next active plan instead of truncating.
	reqP2, recP2 := env.do(http.MethodGet, "/api/v1/platform/plans?status=active&limit=1&cursor="+*page1.NextCursor, "operator@hugo.test", nil, nil)
	if recP2.Code != http.StatusOK {
		t.Fatalf("GET page 2 after archive = %d, want 200 (body=%s)", recP2.Code, recP2.Body.String())
	}
	env.assertOpenAPIResponse(reqP2, recP2)
	var page2 gen.PlatformPlanListResponse
	if err := json.Unmarshal(recP2.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.Items[0].Id == page1.Items[0].Id {
		t.Fatalf("expected next active plan on page 2, got %+v", page2.Items)
	}

	// Legacy plan missing max_routines_per_bot must report default 50 and preserve it on partial PATCH,
	// and int64 values above 2^53 must round-trip without float64 precision loss.
	const highPrecisionTokens int64 = 9007199254740995 // 2^53 + 3
	if err := env.plans.Put(context.Background(), computers.Plan{
		ID:           "legacy-plan",
		Name:         "Legacy Plan",
		Entitlements: computers.JSON(`{"max_bots":5,"monthly_token_limit":9007199254740995}`),
	}); err != nil {
		t.Fatalf("seed legacy-plan: %v", err)
	}
	newDisplay := "Legacy Plan Renamed"
	reqLeg, recLeg := env.do(http.MethodPatch, "/api/v1/platform/plans/legacy-plan", "operator@hugo.test", nil, gen.UpdatePlatformPlanRequest{
		DisplayName: &newDisplay,
	})
	if recLeg.Code != http.StatusOK {
		t.Fatalf("PATCH legacy-plan = %d, want 200 (body=%s)", recLeg.Code, recLeg.Body.String())
	}
	env.assertOpenAPIResponse(reqLeg, recLeg)
	var patchedLegacy gen.PlatformPlan
	if err := json.Unmarshal(recLeg.Body.Bytes(), &patchedLegacy); err != nil {
		t.Fatalf("decode legacy-plan: %v", err)
	}
	if patchedLegacy.Quotas.MaxRoutinesPerBot != 50 {
		t.Fatalf("legacy-plan max_routines_per_bot = %d, want 50", patchedLegacy.Quotas.MaxRoutinesPerBot)
	}
	if patchedLegacy.Quotas.MonthlyTokenLimit != highPrecisionTokens {
		t.Fatalf("legacy-plan monthly_token_limit = %d, want %d", patchedLegacy.Quotas.MonthlyTokenLimit, highPrecisionTokens)
	}

	// Empty request body on POST and PATCH must return 400 Bad Request, not 500.
	reqEmptyPost, recEmptyPost := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test", nil, nil)
	if recEmptyPost.Code != http.StatusBadRequest {
		t.Fatalf("POST empty body = %d, want 400 (body=%s)", recEmptyPost.Code, recEmptyPost.Body.String())
	}
	env.assertOpenAPIResponse(reqEmptyPost, recEmptyPost)

	reqEmptyPatch, recEmptyPatch := env.do(http.MethodPatch, "/api/v1/platform/plans/pro", "operator@hugo.test", nil, nil)
	if recEmptyPatch.Code != http.StatusBadRequest {
		t.Fatalf("PATCH empty body = %d, want 400 (body=%s)", recEmptyPatch.Code, recEmptyPatch.Body.String())
	}
	env.assertOpenAPIResponse(reqEmptyPatch, recEmptyPatch)
}
