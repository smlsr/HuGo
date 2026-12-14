package jevrouting_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	jevroutingapi "github.com/hugo-ai/hugo/internal/cloud/api/jevrouting"
	"github.com/hugo-ai/hugo/internal/cloud/jev"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	jevroutingstore "github.com/hugo-ai/hugo/internal/store/jevrouting"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"gorm.io/gorm"
)

const (
	acmeAcctID   = "01J0000000000000000000ACME"
	betaAcctID   = "01J0000000000000000000BETA"
	globexAcctID = "01J0000000000000000000GLOB"

	operatorUserID = "01J00000000000000000OPER01"
	acmeOwnerID    = "01J00000000000000000ACME01"
	acmeAdminID    = "01J00000000000000000ACME02"
	acmeMemberID   = "01J00000000000000000ACME03"
	acmeViewerID   = "01J00000000000000000ACME04"
	acmeApprID     = "01J00000000000000000ACME05"
	betaOwnerID    = "01J00000000000000000BETA01"
	globexOwnerID  = "01J00000000000000000GLOB01"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }
func (c fixedClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.t.Add(d)
	return ch
}

type testHarness struct {
	db                   *gorm.DB
	handler              *jevroutingapi.Handler
	jevStore             *jevroutingstore.Store
	tierStore            *inferencetiers.Store
	billingStore         *storebilling.Store
	meter                *meter.Meter
	engine               *jev.Engine
	platformAdmin        *platformadmin.Store
	enforcer             *authzenforcer.Enforcer
	clk                  fixedClock
	autoProfileID        string
	costSavingsProfileID string
}

func newHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()
	clk := fixedClock{t: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "jev-routing.db"),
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
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}

	if err := db.Exec(`INSERT INTO accounts(id, slug, name, kind, plan_id, created_at) VALUES
		(?, 'acme', 'Acme Corp', 'org', 'pro', '2026-12-14T00:00:00Z'),
		(?, 'beta', 'Beta Org', 'org', 'pro', '2026-12-14T00:00:00Z'),
		(?, 'globex', 'Globex Solo', 'personal', 'free', '2026-12-14T00:00:00Z')`,
		acmeAcctID, betaAcctID, globexAcctID).Error; err != nil {
		t.Fatalf("insert accounts: %v", err)
	}
	if err := db.Exec(`INSERT INTO users(id, email, display_name, auth_type, status, created_at) VALUES
		(?, 'operator@hugo.test', 'Platform Operator', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'owner@acme.test', 'Acme Owner', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'admin@acme.test', 'Acme Admin', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'member@acme.test', 'Acme Member', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'viewer@acme.test', 'Acme Viewer', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'approver@acme.test', 'Acme Approver', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'owner@beta.test', 'Beta Owner', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'owner@globex.test', 'Globex Solo User', 'oidc', 'active', '2026-12-14T00:00:00Z')`,
		operatorUserID, acmeOwnerID, acmeAdminID, acmeMemberID, acmeViewerID, acmeApprID, betaOwnerID, globexOwnerID).Error; err != nil {
		t.Fatalf("insert users: %v", err)
	}

	// Billing store + real Meter sharing the same SQLite DB.
	bStore, err := storebilling.New(storebilling.DialectSQLite, db, storebilling.WithClock(clk))
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	if err := bStore.MigrateSQLite(ctx); err != nil {
		t.Fatalf("bStore.MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, db); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	m, err := meter.New(bStore, meter.WithClock(clk))
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}

	// Seed credit balances so SettleInference succeeds natively.
	for _, acctID := range []string{acmeAcctID, betaAcctID, globexAcctID} {
		actx := ports.WithAccount(ctx, acctID)
		if err := bStore.CreditBalances().Put(actx, storebilling.CreditBalance{
			AccountID:      acctID,
			BalanceMicros:  50_000_000,
			ReservedMicros: 0,
			UpdatedAt:      clk.Now(),
		}); err != nil {
			t.Fatalf("seed credit balance %s: %v", acctID, err)
		}
	}

	// Inference tiers store (for Team BYOK + Personal BYOK keys and models).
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
	tStore, err := inferencetiers.New(inferencetiers.DialectSQLite, db, inferencetiers.WithClock(clk), inferencetiers.WithCipher(cipher))
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := tStore.EnsureSchema(ctx); err != nil {
		t.Fatalf("tStore.EnsureSchema: %v", err)
	}

	// JEV routing store.
	jStore, err := jevroutingstore.New(jevroutingstore.DialectSQLite, db, jevroutingstore.WithClock(clk))
	if err != nil {
		t.Fatalf("jevroutingstore.New: %v", err)
	}
	if err := jStore.EnsureSchema(ctx); err != nil {
		t.Fatalf("jStore.EnsureSchema: %v", err)
	}

	// Seed Platform JEV settings (syncs price_list SKU jev-decision-dip) and default Platform profiles.
	if _, err := jStore.UpsertPlatformSettings(ctx, jevroutingstore.UpsertPlatformSettingsInput{
		Enabled:                 true,
		ClassifierModel:         "gemini-2.5-flash",
		DipFeeMicros:            500,
		IncludeClassifierTokens: ptrBool(true),
		UpdatedBy:               operatorUserID,
	}); err != nil {
		t.Fatalf("UpsertPlatformSettings: %v", err)
	}

	autoProf, err := jStore.CreateProfile(ctx, jevroutingstore.CreateProfileInput{
		Scope: jevroutingstore.ScopePlatform, Slug: "auto", DisplayName: "Auto",
		Description: "Adaptive JEV routing across all eligible models.", Enabled: true, IsSystem: true,
		CostWeight: 34, QualityWeight: 33, LatencyWeight: 33, SimpleMaxChars: 400, ComplexMinChars: 1800,
		MaxCostTier:  jevroutingstore.MaxCostTierFlagship,
		RoutingRules: jevroutingstore.RoutingRules{PreferToolsModel: true, PreferReasoningModel: true},
		Actor:        operatorUserID,
	})
	if err != nil {
		t.Fatalf("seed Auto profile: %v", err)
	}
	costProf, err := jStore.CreateProfile(ctx, jevroutingstore.CreateProfileInput{
		Scope: jevroutingstore.ScopePlatform, Slug: "cost-savings", DisplayName: "Cost Savings",
		Description: "Prioritizes economy and BYOK models to minimize completion spend.", Enabled: true,
		CostWeight: 85, QualityWeight: 10, LatencyWeight: 5, SimpleMaxChars: 800, ComplexMinChars: 4000,
		MaxCostTier:  jevroutingstore.MaxCostTierStandard,
		RoutingRules: jevroutingstore.RoutingRules{PreferBYOK: true},
		Actor:        operatorUserID,
	})
	if err != nil {
		t.Fatalf("seed Cost Savings profile: %v", err)
	}
	for _, extra := range []jevroutingstore.CreateProfileInput{
		{
			Scope: jevroutingstore.ScopePlatform, Slug: "balanced", DisplayName: "Balanced",
			Description: "Balanced cost/quality/latency routing.", Enabled: true,
			CostWeight: 35, QualityWeight: 40, LatencyWeight: 25, SimpleMaxChars: 500, ComplexMinChars: 2000,
			MaxCostTier: jevroutingstore.MaxCostTierStandard, Actor: operatorUserID,
		},
		{
			Scope: jevroutingstore.ScopePlatform, Slug: "deep-reasoning", DisplayName: "Deep Reasoning",
			Description: "Prioritizes flagship reasoning models.", Enabled: true,
			CostWeight: 5, QualityWeight: 90, LatencyWeight: 5, SimpleMaxChars: 120, ComplexMinChars: 500,
			MaxCostTier:  jevroutingstore.MaxCostTierFlagship,
			RoutingRules: jevroutingstore.RoutingRules{PreferReasoningModel: true},
			Actor:        operatorUserID,
		},
	} {
		if _, err := jStore.CreateProfile(ctx, extra); err != nil {
			t.Fatalf("seed profile %s: %v", extra.Slug, err)
		}
	}

	// Seed Acme Team BYOK key + enabled BYOK model, AND Acme Member Personal BYOK key + custom model.
	acmeCtx := ports.WithAccount(ctx, acmeAcctID)
	if _, err := tStore.CreateTeamByokKey(acmeCtx, acmeAcctID, acmeAdminID, "openai", "Acme Team OpenAI", "", "sk-proj-team-test-key"); err != nil {
		t.Fatalf("CreateTeamByokKey: %v", err)
	}
	if _, err := tStore.PutTeamPolicy(acmeCtx, inferencetiers.TeamInferencePolicy{
		AccountID:        acmeAcctID,
		TeamTokenEnabled: true,
		TeamByokEnabled:  true,
		EnabledModels:    []string{"google/gemini-2.5-flash", "anthropic/claude-sonnet-4-6", "team_byok:openai/gpt-4o-mini"},
		UpdatedBy:        acmeAdminID,
	}, nil); err != nil {
		t.Fatalf("PutTeamPolicy: %v", err)
	}

	persKey, err := tStore.CreateUserByokKey(acmeCtx, acmeAcctID, acmeMemberID, "anthropic", "Member Personal Anthropic", "", "sk-ant-personal-test-key")
	if err != nil {
		t.Fatalf("CreateUserByokKey: %v", err)
	}
	if _, err := tStore.CreateUserByokModel(acmeCtx, inferencetiers.UserByokModel{
		AccountID:     acmeAcctID,
		UserID:        acmeMemberID,
		KeyID:         persKey.ID,
		Provider:      "anthropic",
		ModelID:       "claude-sonnet-4-6",
		DisplayName:   "My Personal Claude Sonnet",
		SupportsTools: true,
		ContextWindow: 200000,
		Enabled:       true,
	}); err != nil {
		t.Fatalf("CreateUserByokModel: %v", err)
	}

	// Platform admin audit store + tenant approvals audit chain.
	if err := platformadmin.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("platformadmin.ApplySQLiteSchema: %v", err)
	}
	paStore, err := platformadmin.NewFromGORM(db, platformadmin.DialectSQLite, platformadmin.WithClock(clk))
	if err != nil {
		t.Fatalf("platformadmin.NewFromGORM: %v", err)
	}
	appStore, err := approvals.OpenGORM(db, approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	// Real Casbin enforcer loaded from config/casbin/policy.csv.
	if _, err := load.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault policy: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: db, Clock: clk})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	domAcme := authzenforcer.DomainForAccount(acmeAcctID)
	domBeta := authzenforcer.DomainForAccount(betaAcctID)
	domGlobex := authzenforcer.DomainForAccount(globexAcctID)
	for _, g := range [][]string{
		{"user:" + operatorUserID, "role:operator", "*"},
		{"user:" + acmeOwnerID, "role:owner", domAcme},
		{"user:" + acmeAdminID, "role:admin", domAcme},
		{"user:" + acmeMemberID, "role:member", domAcme},
		{"user:" + acmeViewerID, "role:viewer", domAcme},
		{"user:" + acmeApprID, "role:approver", domAcme},
		{"user:" + betaOwnerID, "role:owner", domBeta},
		{"user:" + globexOwnerID, "role:owner", domGlobex},
	} {
		if _, err := enf.Synced().AddGroupingPolicy(g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy(%v): %v", g, err)
		}
	}

	eng, err := jev.New(jev.Config{
		Store:      jStore,
		TiersStore: tStore,
		Prices:     m,
		Meter:      m,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("jev.New: %v", err)
	}

	h, err := jevroutingapi.New(jevroutingapi.Config{
		Store:              jStore,
		Engine:             eng,
		Prices:             m,
		Enforcer:           enf,
		Auditor:            appStore.AuditChain(),
		PlatformAdminStore: paStore,
		PlatformAuditor:    paStore.Audit(),
		Clock:              clk,
	})
	if err != nil {
		t.Fatalf("jevroutingapi.New: %v", err)
	}

	return &testHarness{
		db:                   db,
		handler:              h,
		jevStore:             jStore,
		tierStore:            tStore,
		billingStore:         bStore,
		meter:                m,
		engine:               eng,
		platformAdmin:        paStore,
		enforcer:             enf,
		clk:                  clk,
		autoProfileID:        autoProf.ID,
		costSavingsProfileID: costProf.ID,
	}
}

func withPrincipal(req *http.Request, acctID, userID string) *http.Request {
	ctx := ports.WithAccount(req.Context(), acctID)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
		Subject:   "user:" + userID,
		AccountID: acctID,
		UserID:    userID,
	})
	return req.WithContext(ctx)
}

func countDipLedgerRows(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	if err := db.Raw(`SELECT COUNT(*) FROM usage_ledger WHERE sku = ?`, jevroutingstore.DefaultDipSKU).Scan(&n).Error; err != nil {
		t.Fatalf("count dip rows: %v", err)
	}
	return n
}

// =============================================================================
// AC1: Auto & Custom Profile ("Cost Savings") invoke JEV prompt inspection and
//      BILL THE MANDATORY JEV DIP EVEN WHEN THE CHOSEN MODEL USES TEAM BYOK OR
//      PERSONAL BYOK.
// =============================================================================

func TestCR037_AC1_AutoAndCostSavingsBillDipEvenOnBYOK(t *testing.T) {
	h := newHarness(t)

	// 1. Call POST /api/v1/inference/jev/decide with "Cost Savings" profile preferring BYOK
	//    on a short prompt so Team BYOK (openai/gpt-4o-mini) wins.
	body1, _ := json.Marshal(gen.JevDecideRequest{
		SelectionMode: gen.JevSelectionModeProfile,
		ProfileId:     ptrStr(h.costSavingsProfileID),
		Prompt:        ptrStr("Summarize this 3-line status update cleanly."),
	})
	req1 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/jev/decide", bytes.NewReader(body1)), acmeAcctID, acmeMemberID)
	rec1 := httptest.NewRecorder()
	h.handler.DecideJevModel(rec1, req1, gen.DecideJevModelParams{})
	if rec1.Code != http.StatusOK {
		t.Fatalf("decide cost-savings status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var resp1 gen.JevDecideResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode resp1: %v", err)
	}
	if !resp1.JevInvoked {
		t.Fatalf("expected jev_invoked=true for Cost Savings profile")
	}
	if resp1.KeySource != gen.JevKeySourceTeamByok {
		t.Fatalf("expected Cost Savings with prefer_byok to pick team_byok, got key_source=%q model=%q", resp1.KeySource, resp1.ResolvedModel)
	}
	if resp1.CompletionBillingSource != gen.JevCompletionBillingSourceTenantByok {
		t.Fatalf("expected completion_billing_source=tenant_byok, got %q", resp1.CompletionBillingSource)
	}
	if !resp1.DipBilled || resp1.DipCostMicros <= 0 {
		t.Fatalf("MUST bill JEV dip even when Team BYOK is selected: dip_billed=%v dip_cost_micros=%d", resp1.DipBilled, resp1.DipCostMicros)
	}
	if resp1.UsageLedgerId == nil || *resp1.UsageLedgerId == "" {
		t.Fatalf("expected non-empty usage_ledger_id for billed BYOK dip")
	}

	// Verify the underlying usage_ledger row is billed to HuGo Cloud with jev_dip tags.
	var ledgerRow struct {
		HostedBy         string
		SKU              string
		BilledCostMicros int64
		Tags             string
	}
	if err := h.db.Raw(`SELECT hosted_by, sku, billed_cost_micros, tags FROM usage_ledger WHERE id = ?`, *resp1.UsageLedgerId).Scan(&ledgerRow).Error; err != nil {
		t.Fatalf("query usage_ledger: %v", err)
	}
	if ledgerRow.HostedBy != "hugo_cloud" || ledgerRow.SKU != "jev-decision-dip" || ledgerRow.BilledCostMicros <= 0 {
		t.Fatalf("unexpected usage_ledger row: %+v", ledgerRow)
	}
	if !strings.Contains(ledgerRow.Tags, `"usage_kind":"jev_dip"`) || !strings.Contains(ledgerRow.Tags, `"resolved_key_tier":"team_byok"`) {
		t.Fatalf("missing expected JEV dip tags in usage_ledger: %s", ledgerRow.Tags)
	}

	// 2. Create a Personal profile targeting caller's Personal BYOK model and verify JEV dip is ALSO billed.
	createPersBody, _ := json.Marshal(gen.CreateJevRoutingProfileRequest{
		Slug:            "my-personal-claude",
		DisplayName:     "My Personal Claude Profile",
		Enabled:         ptrBool(true),
		CostWeight:      ptrInt(10),
		QualityWeight:   ptrInt(85),
		LatencyWeight:   ptrInt(5),
		MaxCostTier:     ptrMaxTier(gen.JevMaxCostTierFlagship),
		CandidateModels: &[]string{"personal_byok:anthropic/claude-sonnet-4-6"},
		RoutingRules:    &gen.JevRoutingRules{PreferByok: ptrBool(true)},
	})
	reqCreate := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/jev/profiles", bytes.NewReader(createPersBody)), acmeAcctID, acmeMemberID)
	recCreate := httptest.NewRecorder()
	h.handler.CreateMyJevProfile(recCreate, reqCreate, gen.CreateMyJevProfileParams{})
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create personal profile status=%d body=%s", recCreate.Code, recCreate.Body.String())
	}
	var persProfile gen.JevRoutingProfile
	_ = json.Unmarshal(recCreate.Body.Bytes(), &persProfile)

	body2, _ := json.Marshal(gen.JevDecideRequest{
		SelectionMode: gen.JevSelectionModeProfile,
		ProfileId:     ptrStr(persProfile.Id),
		Prompt:        ptrStr("Architect a distributed multi-region consensus algorithm with formal safety proofs."),
	})
	req2 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/jev/decide", bytes.NewReader(body2)), acmeAcctID, acmeMemberID)
	rec2 := httptest.NewRecorder()
	h.handler.DecideJevModel(rec2, req2, gen.DecideJevModelParams{})
	if rec2.Code != http.StatusOK {
		t.Fatalf("decide personal BYOK profile status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var resp2 gen.JevDecideResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2.KeySource != gen.JevKeySourcePersonalByok || resp2.CompletionBillingSource != gen.JevCompletionBillingSourcePersonalByok {
		t.Fatalf("expected personal_byok resolution, got key_source=%q billing=%q", resp2.KeySource, resp2.CompletionBillingSource)
	}
	if !resp2.DipBilled || resp2.DipCostMicros <= 0 {
		t.Fatalf("MUST bill JEV dip even when Personal BYOK is selected: dip_billed=%v dip_cost_micros=%d", resp2.DipBilled, resp2.DipCostMicros)
	}

	// 3. Call Auto mode on standalone Globex account (only Cloud Bifrost eligible) and verify Cloud dip billed.
	body3, _ := json.Marshal(gen.JevDecideRequest{
		SelectionMode: gen.JevSelectionModeAuto,
		Prompt:        ptrStr("Draft a concise release checklist."),
	})
	req3 := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/jev/decide", bytes.NewReader(body3)), globexAcctID, globexOwnerID)
	rec3 := httptest.NewRecorder()
	h.handler.DecideJevModel(rec3, req3, gen.DecideJevModelParams{})
	if rec3.Code != http.StatusOK {
		t.Fatalf("decide auto cloud status=%d body=%s", rec3.Code, rec3.Body.String())
	}
	var resp3 gen.JevDecideResponse
	_ = json.Unmarshal(rec3.Body.Bytes(), &resp3)
	if !resp3.JevInvoked || !resp3.DipBilled || resp3.KeySource != gen.JevKeySourceCloudBifrost {
		t.Fatalf("expected auto cloud bifrost dip billed, got %+v", resp3)
	}

	// 4. Verify Platform Admin overview metrics accurately aggregate all 3 dips (2 BYOK + 1 Cloud).
	reqOverview := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/platform/jev", nil), acmeAcctID, operatorUserID)
	recOverview := httptest.NewRecorder()
	h.handler.GetPlatformJevConfig(recOverview, reqOverview)
	if recOverview.Code != http.StatusOK {
		t.Fatalf("GET /platform/jev status=%d body=%s", recOverview.Code, recOverview.Body.String())
	}
	var overview gen.PlatformJevOverview
	_ = json.Unmarshal(recOverview.Body.Bytes(), &overview)
	if overview.Metrics.TotalDips != 3 ||
		overview.Metrics.ByokDipsBilled != 2 ||
		overview.Metrics.TeamByokDipsBilled != 1 ||
		overview.Metrics.PersonalByokDipsBilled != 1 ||
		overview.Metrics.CloudDipsBilled != 1 ||
		overview.Metrics.TotalDipRevenueMicros <= 0 {
		t.Fatalf("unexpected dip metrics: %+v", overview.Metrics)
	}
}

// =============================================================================
// AC2: Direct model selection (`selection_mode = "direct"`) bypasses JEV and
//      records ZERO dip charge across Cloud, Team BYOK, and Personal BYOK!
// =============================================================================

func TestCR037_AC2_DirectModelSelectionAvoidsJevAndBillsZeroDip(t *testing.T) {
	h := newHarness(t)

	cases := []struct {
		name     string
		modelRef string
		wantKey  gen.JevKeySource
		wantSrc  gen.JevCompletionBillingSource
	}{
		{"cloud_direct", "cloud:google/gemini-2.5-flash", gen.JevKeySourceCloudBifrost, gen.JevCompletionBillingSourceHugoCloud},
		{"team_byok_direct", "team_byok:openai/gpt-4o-mini", gen.JevKeySourceTeamByok, gen.JevCompletionBillingSourceTenantByok},
		{"personal_byok_direct", "personal_byok:anthropic/claude-sonnet-4-6", gen.JevKeySourcePersonalByok, gen.JevCompletionBillingSourcePersonalByok},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(gen.JevDecideRequest{
				SelectionMode:  gen.JevSelectionModeDirect,
				DirectModelRef: ptrStr(tc.modelRef),
				Prompt:         ptrStr("Write a Go unit test for our scheduler."),
			})
			req := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/inference/jev/decide", bytes.NewReader(body)), acmeAcctID, acmeMemberID)
			rec := httptest.NewRecorder()
			h.handler.DecideJevModel(rec, req, gen.DecideJevModelParams{})
			if rec.Code != http.StatusOK {
				t.Fatalf("direct %s status=%d body=%s", tc.name, rec.Code, rec.Body.String())
			}
			var resp gen.JevDecideResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			if resp.JevInvoked {
				t.Fatalf("expected jev_invoked=false for direct model")
			}
			if resp.DipBilled || resp.DipCostMicros != 0 {
				t.Fatalf("expected zero dip billing for direct model, got billed=%v cost=%d", resp.DipBilled, resp.DipCostMicros)
			}
			if resp.UsageLedgerId != nil {
				t.Fatalf("expected nil usage_ledger_id for direct model, got %v", *resp.UsageLedgerId)
			}
			if resp.KeySource != tc.wantKey || resp.CompletionBillingSource != tc.wantSrc {
				t.Fatalf("key_source=%q billing=%q, want %q/%q", resp.KeySource, resp.CompletionBillingSource, tc.wantKey, tc.wantSrc)
			}
		})
	}

	if n := countDipLedgerRows(t, h.db); n != 0 {
		t.Fatalf("expected 0 jev-decision-dip usage_ledger rows after direct selections, got %d", n)
	}
}

// =============================================================================
// AC3: Platform JEV Settings + price_list sync + Platform Profile CRUD +
//      System Auto Protection + Platform Audit Chain + Casbin Allow/Deny.
// =============================================================================

func TestCR037_AC3_PlatformJevSettingsPriceListSyncCrudAuditAndCasbin(t *testing.T) {
	h := newHarness(t)

	// Casbin DENY for non-operators (owner, admin, member, viewer, approver).
	for _, uid := range []string{acmeOwnerID, acmeAdminID, acmeMemberID, acmeViewerID, acmeApprID} {
		req := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/platform/jev", nil), acmeAcctID, uid)
		rec := httptest.NewRecorder()
		h.handler.GetPlatformJevConfig(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-operator %s GET /platform/jev status=%d, want 403", uid, rec.Code)
		}
	}

	// Operator updates Platform JEV settings (dip_fee_micros: 500 -> 1250).
	putBody, _ := json.Marshal(gen.PutPlatformJevSettingsRequest{
		Enabled:                 true,
		ClassifierModel:         "gemini-3-flash",
		DipFeeMicros:            1250,
		IncludeClassifierTokens: ptrBool(false),
		Reason:                  ptrStr("Update per-dip rate to $1.25 / 1k dips"),
	})
	reqPut := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/platform/jev/settings", bytes.NewReader(putBody)), acmeAcctID, operatorUserID)
	recPut := httptest.NewRecorder()
	h.handler.PutPlatformJevSettings(recPut, reqPut, gen.PutPlatformJevSettingsParams{})
	if recPut.Code != http.StatusOK {
		t.Fatalf("PUT /platform/jev/settings status=%d body=%s", recPut.Code, recPut.Body.String())
	}

	// Confirm price_list row jev-decision-dip was synced atomically!
	var unitPrice int64
	if err := h.db.Raw(`SELECT unit_price_micros FROM price_list WHERE model = ?`, jevroutingstore.DefaultDipSKU).Scan(&unitPrice).Error; err != nil {
		t.Fatalf("query price_list: %v", err)
	}
	if unitPrice != 1250 {
		t.Fatalf("price_list unit_price_micros = %d, want 1250", unitPrice)
	}

	// Platform profile CRUD: create -> patch -> delete.
	createBody, _ := json.Marshal(gen.CreateJevRoutingProfileRequest{
		Slug:          "enterprise-compliance",
		DisplayName:   "Enterprise Compliance",
		Description:   ptrStr("Routes sensitive prompts to enterprise-approved models."),
		CostWeight:    ptrInt(20),
		QualityWeight: ptrInt(70),
		LatencyWeight: ptrInt(10),
		MaxCostTier:   ptrMaxTier(gen.JevMaxCostTierFlagship),
	})
	reqCreate := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/platform/jev/profiles", bytes.NewReader(createBody)), acmeAcctID, operatorUserID)
	recCreate := httptest.NewRecorder()
	h.handler.CreatePlatformJevProfile(recCreate, reqCreate, gen.CreatePlatformJevProfileParams{})
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("POST /platform/jev/profiles status=%d body=%s", recCreate.Code, recCreate.Body.String())
	}
	var created gen.JevRoutingProfile
	_ = json.Unmarshal(recCreate.Body.Bytes(), &created)

	patchBody, _ := json.Marshal(gen.UpdateJevRoutingProfileRequest{
		DisplayName: ptrStr("Enterprise Compliance v2"),
		Enabled:     ptrBool(false),
	})
	reqPatch := withPrincipal(httptest.NewRequest(http.MethodPatch, "/api/v1/platform/jev/profiles/"+created.Id, bytes.NewReader(patchBody)), acmeAcctID, operatorUserID)
	recPatch := httptest.NewRecorder()
	h.handler.UpdatePlatformJevProfile(recPatch, reqPatch, created.Id, gen.UpdatePlatformJevProfileParams{})
	if recPatch.Code != http.StatusOK {
		t.Fatalf("PATCH /platform/jev/profiles status=%d body=%s", recPatch.Code, recPatch.Body.String())
	}

	reqDel := withPrincipal(httptest.NewRequest(http.MethodDelete, "/api/v1/platform/jev/profiles/"+created.Id, nil), acmeAcctID, operatorUserID)
	recDel := httptest.NewRecorder()
	h.handler.DeletePlatformJevProfile(recDel, reqDel, created.Id)
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("DELETE /platform/jev/profiles status=%d body=%s", recDel.Code, recDel.Body.String())
	}

	// System Auto profile CANNOT be deleted (409).
	reqDelAuto := withPrincipal(httptest.NewRequest(http.MethodDelete, "/api/v1/platform/jev/profiles/"+h.autoProfileID, nil), acmeAcctID, operatorUserID)
	recDelAuto := httptest.NewRecorder()
	h.handler.DeletePlatformJevProfile(recDelAuto, reqDelAuto, h.autoProfileID)
	if recDelAuto.Code != http.StatusConflict {
		t.Fatalf("DELETE system Auto profile status=%d, want 409", recDelAuto.Code)
	}

	// Verify platform_admin_audit hash chain remains valid!
	checked, err := h.platformAdmin.Audit().VerifyChain(context.Background())
	if err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	if checked == 0 {
		t.Fatalf("expected non-zero platform_admin_audit entries, got %d", checked)
	}
}

// =============================================================================
// AC4: Team/Org JEV Governance, Profile CRUD, Org-only Enforcement, Casbin
//      Allow/Deny, and Cross-Tenant 404 Isolation.
// =============================================================================

func TestCR037_AC4_TeamJevPolicyProfileCrudOrgOnlyAndTenantIsolation(t *testing.T) {
	h := newHarness(t)

	// Standalone personal account (globex) gets 403 team_jev_org_required.
	reqPers := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/team/jev", nil), globexAcctID, globexOwnerID)
	recPers := httptest.NewRecorder()
	h.handler.GetTeamJevConfig(recPers, reqPers)
	if recPers.Code != http.StatusForbidden || !strings.Contains(recPers.Body.String(), jevroutingapi.CodeTeamJevOrgRequired) {
		t.Fatalf("personal account GET /team/jev status=%d body=%s", recPers.Code, recPers.Body.String())
	}

	// Casbin allow/deny: member & viewer can read (200), cannot write (403); approver cannot read (403).
	for _, uid := range []string{acmeMemberID, acmeViewerID} {
		reqGet := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/team/jev", nil), acmeAcctID, uid)
		recGet := httptest.NewRecorder()
		h.handler.GetTeamJevConfig(recGet, reqGet)
		if recGet.Code != http.StatusOK {
			t.Fatalf("role user %s GET /team/jev status=%d, want 200", uid, recGet.Code)
		}
		putBody, _ := json.Marshal(gen.PutTeamJevPolicyRequest{AllowPersonalRoutingProfiles: false})
		reqPut := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/jev/policy", bytes.NewReader(putBody)), acmeAcctID, uid)
		recPut := httptest.NewRecorder()
		h.handler.PutTeamJevPolicy(recPut, reqPut, gen.PutTeamJevPolicyParams{})
		if recPut.Code != http.StatusForbidden {
			t.Fatalf("role user %s PUT /team/jev/policy status=%d, want 403", uid, recPut.Code)
		}
	}
	reqAppr := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/team/jev", nil), acmeAcctID, acmeApprID)
	recAppr := httptest.NewRecorder()
	h.handler.GetTeamJevConfig(recAppr, reqAppr)
	if recAppr.Code != http.StatusForbidden {
		t.Fatalf("approver GET /team/jev status=%d, want 403", recAppr.Code)
	}

	// Acme Admin creates a Team-Specific Custom Profile ("Acme Cost Savings").
	createBody, _ := json.Marshal(gen.CreateJevRoutingProfileRequest{
		Slug:          "acme-cost-savings",
		DisplayName:   "Acme Cost Savings",
		CostWeight:    ptrInt(80),
		QualityWeight: ptrInt(15),
		LatencyWeight: ptrInt(5),
		MaxCostTier:   ptrMaxTier(gen.JevMaxCostTierStandard),
		RoutingRules:  &gen.JevRoutingRules{PreferByok: ptrBool(true)},
	})
	reqCreate := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/team/jev/profiles", bytes.NewReader(createBody)), acmeAcctID, acmeAdminID)
	recCreate := httptest.NewRecorder()
	h.handler.CreateTeamJevProfile(recCreate, reqCreate, gen.CreateTeamJevProfileParams{})
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("POST /team/jev/profiles status=%d body=%s", recCreate.Code, recCreate.Body.String())
	}
	var teamProf gen.JevRoutingProfile
	_ = json.Unmarshal(recCreate.Body.Bytes(), &teamProf)

	// Cross-tenant isolation: Beta Owner trying to PATCH or DELETE Acme's Team profile gets 404!
	patchBody, _ := json.Marshal(gen.UpdateJevRoutingProfileRequest{DisplayName: ptrStr("Hijacked")})
	reqCross := withPrincipal(httptest.NewRequest(http.MethodPatch, "/api/v1/team/jev/profiles/"+teamProf.Id, bytes.NewReader(patchBody)), betaAcctID, betaOwnerID)
	recCross := httptest.NewRecorder()
	h.handler.UpdateTeamJevProfile(recCross, reqCross, teamProf.Id, gen.UpdateTeamJevProfileParams{})
	if recCross.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant PATCH status=%d, want 404", recCross.Code)
	}
	reqCrossDel := withPrincipal(httptest.NewRequest(http.MethodDelete, "/api/v1/team/jev/profiles/"+teamProf.Id, nil), betaAcctID, betaOwnerID)
	recCrossDel := httptest.NewRecorder()
	h.handler.DeleteTeamJevProfile(recCrossDel, reqCrossDel, teamProf.Id)
	if recCrossDel.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant DELETE status=%d, want 404", recCrossDel.Code)
	}
}

// =============================================================================
// AC5: Individual Custom JEV Profiles + Org `allow_personal_routing_profiles`
//      Gating (403 when disabled by Team) + Cross-User 404 Isolation.
// =============================================================================

func TestCR037_AC5_IndividualJevProfilesAndTeamPolicyGating(t *testing.T) {
	h := newHarness(t)

	// 1. Standalone individual account (globex) can create & delete personal profiles unconditionally.
	soloBody, _ := json.Marshal(gen.CreateJevRoutingProfileRequest{
		Slug:          "solo-fast-coding",
		DisplayName:   "Solo Fast Coding",
		CostWeight:    ptrInt(30),
		QualityWeight: ptrInt(50),
		LatencyWeight: ptrInt(20),
		MaxCostTier:   ptrMaxTier(gen.JevMaxCostTierStandard),
	})
	reqSolo := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/jev/profiles", bytes.NewReader(soloBody)), globexAcctID, globexOwnerID)
	recSolo := httptest.NewRecorder()
	h.handler.CreateMyJevProfile(recSolo, reqSolo, gen.CreateMyJevProfileParams{})
	if recSolo.Code != http.StatusCreated {
		t.Fatalf("solo POST /me/jev/profiles status=%d body=%s", recSolo.Code, recSolo.Body.String())
	}

	// 2. Org member (acmeMemberID) creates a personal profile while allow_personal_routing_profiles is true.
	memBody, _ := json.Marshal(gen.CreateJevRoutingProfileRequest{
		Slug:          "member-research",
		DisplayName:   "Member Research",
		CostWeight:    ptrInt(20),
		QualityWeight: ptrInt(70),
		LatencyWeight: ptrInt(10),
		MaxCostTier:   ptrMaxTier(gen.JevMaxCostTierFlagship),
	})
	reqMem := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/jev/profiles", bytes.NewReader(memBody)), acmeAcctID, acmeMemberID)
	recMem := httptest.NewRecorder()
	h.handler.CreateMyJevProfile(recMem, reqMem, gen.CreateMyJevProfileParams{})
	if recMem.Code != http.StatusCreated {
		t.Fatalf("member POST /me/jev/profiles (allowed) status=%d body=%s", recMem.Code, recMem.Body.String())
	}
	var memProf gen.JevRoutingProfile
	_ = json.Unmarshal(recMem.Body.Bytes(), &memProf)

	// 3. Cross-user isolation: another user in the same org (acmeOwnerID) trying to delete memProf gets 404!
	reqOtherUser := withPrincipal(httptest.NewRequest(http.MethodDelete, "/api/v1/me/jev/profiles/"+memProf.Id, nil), acmeAcctID, acmeOwnerID)
	recOtherUser := httptest.NewRecorder()
	h.handler.DeleteMyJevProfile(recOtherUser, reqOtherUser, memProf.Id)
	if recOtherUser.Code != http.StatusNotFound {
		t.Fatalf("cross-user DELETE personal profile status=%d, want 404", recOtherUser.Code)
	}

	// 4. Org Admin DISABLES allow_personal_routing_profiles -> member receives 403 on create/update/delete!
	polBody, _ := json.Marshal(gen.PutTeamJevPolicyRequest{
		AllowPersonalRoutingProfiles: false,
		EnabledPlatformProfileIds:    []string{h.autoProfileID, h.costSavingsProfileID},
	})
	reqPol := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/jev/policy", bytes.NewReader(polBody)), acmeAcctID, acmeAdminID)
	recPol := httptest.NewRecorder()
	h.handler.PutTeamJevPolicy(recPol, reqPol, gen.PutTeamJevPolicyParams{})
	if recPol.Code != http.StatusOK {
		t.Fatalf("PUT /team/jev/policy status=%d body=%s", recPol.Code, recPol.Body.String())
	}

	// GET /me/jev reports can_manage_personal_profiles = false and only the 2 enabled Platform profiles.
	reqMy := withPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/me/jev", nil), acmeAcctID, acmeMemberID)
	recMy := httptest.NewRecorder()
	h.handler.GetMyJevRoutingConfig(recMy, reqMy)
	if recMy.Code != http.StatusOK {
		t.Fatalf("GET /me/jev status=%d body=%s", recMy.Code, recMy.Body.String())
	}
	var myCfg gen.MyJevRoutingConfig
	_ = json.Unmarshal(recMy.Body.Bytes(), &myCfg)
	if myCfg.CanManagePersonalProfiles {
		t.Fatalf("expected can_manage_personal_profiles=false after Team policy disabled it")
	}
	if len(myCfg.PlatformProfiles) != 2 {
		t.Fatalf("expected 2 enabled platform profiles for member, got %d", len(myCfg.PlatformProfiles))
	}

	// POST /me/jev/profiles returns 403 personal_jev_profiles_disabled_by_team!
	blockedBody, _ := json.Marshal(gen.CreateJevRoutingProfileRequest{
		Slug:        "blocked-profile",
		DisplayName: "Blocked Profile",
		MaxCostTier: ptrMaxTier(gen.JevMaxCostTierEconomy),
	})
	reqBlocked := withPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/me/jev/profiles", bytes.NewReader(blockedBody)), acmeAcctID, acmeMemberID)
	recBlocked := httptest.NewRecorder()
	h.handler.CreateMyJevProfile(recBlocked, reqBlocked, gen.CreateMyJevProfileParams{})
	if recBlocked.Code != http.StatusForbidden || !strings.Contains(recBlocked.Body.String(), jevroutingapi.CodePersonalProfilesDisabled) {
		t.Fatalf("blocked POST /me/jev/profiles status=%d body=%s", recBlocked.Code, recBlocked.Body.String())
	}
}

// =============================================================================
// AC6: Dry-run vs Live Decisioning & Idempotency — Dry-run previews estimated
//      dip without writing usage_ledger; live Auto/Profile calls bill once per
//      idempotency key; Direct selections never write usage_ledger.
// =============================================================================

func TestCR037_AC6_DryRunAndIdempotentDipBilling(t *testing.T) {
	h := newHarness(t)

	ctx := ports.WithAccount(context.Background(), acmeAcctID)

	// 1. Dry-run Auto returns estimated dip cost WITHOUT creating a usage_ledger row.
	dryRes, err := h.engine.Decide(ctx, jev.DecideInput{
		AccountID:     acmeAcctID,
		UserID:        acmeMemberID,
		SelectionMode: jev.SelectionModeAuto,
		Prompt:        "Analyze quarterly metrics.",
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("dry-run Decide: %v", err)
	}
	if !dryRes.JevInvoked || dryRes.DipBilled || dryRes.DipCostMicros <= 0 {
		t.Fatalf("expected dry-run jev_invoked=true, dip_billed=false, estimated dip_cost_micros>0, got %+v", dryRes)
	}
	if n := countDipLedgerRows(t, h.db); n != 0 {
		t.Fatalf("dry-run MUST NOT insert usage_ledger rows, got %d", n)
	}

	// 2. Live Auto call with same IdempotencyKey twice bills exactly ONCE!
	liveIn := jev.DecideInput{
		AccountID:      acmeAcctID,
		UserID:         acmeMemberID,
		SelectionMode:  jev.SelectionModeProfile,
		ProfileID:      h.costSavingsProfileID,
		Prompt:         "Short triage reply for BYOK.",
		IdempotencyKey: "jev-dip-idem-ac6-001",
	}
	res1, err := h.engine.Decide(ctx, liveIn)
	if err != nil {
		t.Fatalf("live Decide #1: %v", err)
	}
	res2, err := h.engine.Decide(ctx, liveIn)
	if err != nil {
		t.Fatalf("live Decide #2: %v", err)
	}
	if !res1.DipBilled || !res2.DipBilled || res1.UsageLedgerID == "" || res1.UsageLedgerID != res2.UsageLedgerID {
		t.Fatalf("expected idempotent single dip charge, got res1=%+v res2=%+v", res1, res2)
	}
	if n := countDipLedgerRows(t, h.db); n != 1 {
		t.Fatalf("expected exactly 1 usage_ledger row after idempotent replay, got %d", n)
	}

	// 3. Direct selection never writes usage_ledger.
	directRes, err := h.engine.Decide(ctx, jev.DecideInput{
		AccountID:      acmeAcctID,
		UserID:         acmeMemberID,
		SelectionMode:  jev.SelectionModeDirect,
		DirectModelRef: "team_byok:openai/gpt-4o-mini",
		Prompt:         "Direct call bypasses JEV.",
	})
	if err != nil {
		t.Fatalf("direct Decide: %v", err)
	}
	if directRes.JevInvoked || directRes.DipBilled || directRes.DipCostMicros != 0 {
		t.Fatalf("direct MUST bypass JEV with zero dip, got %+v", directRes)
	}
	if n := countDipLedgerRows(t, h.db); n != 1 {
		t.Fatalf("direct call must not add ledger rows, still want 1, got %d", n)
	}
}

func TestCR037_BugbotRegressionGuards(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// 1. UpsertTeamPolicy rejects overlong default_profile_id, cross-tenant profile IDs,
	//    and non-platform enabled_platform_profile_ids with HTTP 400 (never 500).
	betaProf, err := h.jevStore.CreateProfile(ctx, jevroutingstore.CreateProfileInput{
		Scope: jevroutingstore.ScopeTeam, AccountID: betaAcctID,
		Slug: "beta-secret", DisplayName: "Beta Secret", Enabled: true,
		CostWeight: 50, QualityWeight: 30, LatencyWeight: 20,
		SimpleMaxChars: 300, ComplexMinChars: 1200, MaxCostTier: jevroutingstore.MaxCostTierStandard,
		Actor: betaOwnerID,
	})
	if err != nil {
		t.Fatalf("seed beta profile: %v", err)
	}
	for _, tc := range []struct {
		name string
		body gen.PutTeamJevPolicyRequest
	}{
		{
			name: "overlong_default_profile_id",
			body: gen.PutTeamJevPolicyRequest{
				AllowPersonalRoutingProfiles: true,
				EnabledPlatformProfileIds:    []string{h.autoProfileID},
				DefaultProfileId:             ptrStr("01J000000000000000000000000000000000TOOLONG"),
			},
		},
		{
			name: "cross_tenant_default_profile_id",
			body: gen.PutTeamJevPolicyRequest{
				AllowPersonalRoutingProfiles: true,
				EnabledPlatformProfileIds:    []string{h.autoProfileID},
				DefaultProfileId:             ptrStr(betaProf.ID),
			},
		},
		{
			name: "non_platform_enabled_platform_id",
			body: gen.PutTeamJevPolicyRequest{
				AllowPersonalRoutingProfiles: true,
				EnabledPlatformProfileIds:    []string{betaProf.ID},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.body)
			req := withPrincipal(httptest.NewRequest(http.MethodPut, "/api/v1/team/jev/policy", bytes.NewReader(raw)), acmeAcctID, acmeAdminID)
			rec := httptest.NewRecorder()
			h.handler.PutTeamJevPolicy(rec, req, gen.PutTeamJevPolicyParams{})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s status=%d want 400; body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// 2. AggregateDipMetrics handles NULL sku on a jev_dip-tagged usage_ledger row without error.
	if err := h.db.Exec(
		`INSERT INTO usage_ledger (
			id, account_id, at, kind, model, cost_micros, billed_cost_micros, provider_cost_micros,
			markup_micros, estimated_provider_cost_micros, sku, hosted_by, outcome, tags
		) VALUES (?, ?, ?, 'router', 'gemini-2.5-flash', 500, 500, 500, 0, 0, NULL, 'hugo_cloud', 'ok', ?)`,
		"01J000000000000000NULLSKU1",
		acmeAcctID,
		h.clk.Now().UTC(),
		`{"usage_kind":"jev_dip","resolved_key_tier":"team_byok"}`,
	).Error; err != nil {
		t.Fatalf("insert NULL sku dip row: %v", err)
	}
	agg, err := h.jevStore.AggregateDipMetrics(ctx)
	if err != nil {
		t.Fatalf("AggregateDipMetrics with NULL sku failed: %v", err)
	}
	if agg.TotalDips != 1 || agg.TeamByokDipsBilled != 1 || agg.TotalDipRevenueMicros != 500 {
		t.Fatalf("unexpected AggregateDipMetrics: %+v", agg)
	}

	// 3. Empty Org enabled_models allowlist denies ALL Cloud and Team BYOK candidates.
	acmeCtx := ports.WithAccount(ctx, acmeAcctID)
	if _, err := h.tierStore.PutTeamPolicy(acmeCtx, inferencetiers.TeamInferencePolicy{
		AccountID:        acmeAcctID,
		TeamTokenEnabled: true,
		TeamByokEnabled:  true,
		EnabledModels:    []string{},
		UpdatedBy:        acmeAdminID,
	}, nil); err != nil {
		t.Fatalf("PutTeamPolicy empty allowlist: %v", err)
	}
	if _, err := h.engine.Decide(ctx, jev.DecideInput{
		AccountID:     acmeAcctID,
		UserID:        acmeOwnerID,
		SelectionMode: jev.SelectionModeAuto,
		Prompt:        "Hello",
		DryRun:        true,
	}); !errors.Is(err, jev.ErrNoEligibleCandidates) {
		t.Fatalf("empty allowlist must yield ErrNoEligibleCandidates, got %v", err)
	}

	// 4. Dry-run and live dip billing stay identical with non-zero default markup AND
	//    include_classifier_tokens=false never misattributes markup to token cost.
	markupMeter, err := meter.New(h.billingStore, meter.WithClock(h.clk), meter.WithDefaultMarkupBPS(2000)) // 20% markup
	if err != nil {
		t.Fatalf("meter.New markup: %v", err)
	}
	if _, err := h.tierStore.PutTeamPolicy(acmeCtx, inferencetiers.TeamInferencePolicy{
		AccountID:        acmeAcctID,
		TeamTokenEnabled: true,
		TeamByokEnabled:  true,
		EnabledModels:    []string{"google/gemini-2.5-flash"},
		UpdatedBy:        acmeAdminID,
	}, nil); err != nil {
		t.Fatalf("restore allowlist: %v", err)
	}
	if _, err := h.jevStore.UpsertPlatformSettings(ctx, jevroutingstore.UpsertPlatformSettingsInput{
		Enabled:                 true,
		ClassifierModel:         "gemini-2.5-flash",
		DipFeeMicros:            500,
		IncludeClassifierTokens: ptrBool(false),
		UpdatedBy:               operatorUserID,
	}); err != nil {
		t.Fatalf("UpsertPlatformSettings include_classifier_tokens=false: %v", err)
	}
	markupEng, err := jev.New(jev.Config{
		Store:      h.jevStore,
		TiersStore: h.tierStore,
		Prices:     markupMeter,
		Meter:      markupMeter,
		Clock:      h.clk,
	})
	if err != nil {
		t.Fatalf("jev.New markupEng: %v", err)
	}
	dryRes, err := markupEng.Decide(ctx, jev.DecideInput{
		AccountID:     acmeAcctID,
		UserID:        acmeOwnerID,
		SelectionMode: jev.SelectionModeAuto,
		Prompt:        "Check dry-run vs live markup consistency.",
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("markup dry-run Decide: %v", err)
	}
	liveRes, err := markupEng.Decide(ctx, jev.DecideInput{
		AccountID:      acmeAcctID,
		UserID:         acmeOwnerID,
		SelectionMode:  jev.SelectionModeAuto,
		Prompt:         "Check dry-run vs live markup consistency.",
		IdempotencyKey: "markup-parity-1",
	})
	if err != nil {
		t.Fatalf("markup live Decide: %v", err)
	}
	// 500 base + 20% markup = 600 micros; classifier_token_cost_micros MUST be 0!
	if dryRes.DipCostMicros != 600 || liveRes.DipCostMicros != 600 ||
		dryRes.ClassifierTokenCostMicros != 0 || liveRes.ClassifierTokenCostMicros != 0 ||
		dryRes.DipFeeMicros != 600 || liveRes.DipFeeMicros != 600 {
		t.Fatalf("markup dry/live parity broken: dry=%+v live=%+v", dryRes, liveRes)
	}
}

func ptrStr(s string) *string                             { return &s }
func ptrBool(b bool) *bool                                { return &b }
func ptrInt(i int32) *int32                               { return &i }
func ptrMaxTier(t gen.JevMaxCostTier) *gen.JevMaxCostTier { return &t }
