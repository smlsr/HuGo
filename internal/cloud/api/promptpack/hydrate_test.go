package promptpack_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/assemble"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	promptreg "github.com/hugo-ai/hugo/internal/agent/prompts/registry"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	promptpackapi "github.com/hugo-ai/hugo/internal/cloud/api/promptpack"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/promptrenders"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func setupHydratedPromptPackTest(t *testing.T) (http.Handler, *corestore.Store) {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC))

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     "file:" + t.TempDir() + "/hydrated.db?_pragma=foreign_keys(0)",
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })
	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}

	// Create minimal tenant tables matching cloud schema for prompt preview hydration.
	db := cStore.DB()
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS bots (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			instructions TEXT NOT NULL DEFAULT '',
			models TEXT NOT NULL DEFAULT '{}',
			computer_id TEXT,
			placement TEXT NOT NULL DEFAULT 'companion',
			approval_mode TEXT NOT NULL DEFAULT 'auto',
			handle TEXT,
			peer_card TEXT,
			owner_user_id TEXT,
			timezone TEXT,
			default_selection TEXT,
			deleted_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS computers (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			provider TEXT NOT NULL DEFAULT 'host'
		)`,
		`CREATE TABLE IF NOT EXISTS devices (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			kind TEXT NOT NULL,
			revoked_at DATETIME,
			last_seen_at DATETIME
		)`,
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("exec ddl: %v", err)
		}
	}

	// Seed accounts, users, companion device, and bot in acctAcme + a foreign bot in acctGlobex.
	if err := db.Exec(`INSERT OR REPLACE INTO accounts (id, slug, name, kind, plan_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		acctAcme, "live-e2e", "Live Companion E2E", "personal", "pro", clk.Now()).Error; err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	if err := db.Exec(`INSERT OR REPLACE INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ownerAcme, "live-companion-e2e@hugoai.smldev.net", "Shawn Lewis", "password", "active", clk.Now()).Error; err != nil {
		t.Fatalf("seed owner user: %v", err)
	}
	if err := db.Exec(`INSERT OR REPLACE INTO devices (id, account_id, name, kind, revoked_at, last_seen_at) VALUES (?, ?, ?, ?, NULL, ?)`,
		"01J0DEV0000000000000000001", acctAcme, "Live VM Companion", "companion", clk.Now()).Error; err != nil {
		t.Fatalf("seed companion device: %v", err)
	}
	if err := db.Exec(`INSERT OR REPLACE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, handle, peer_card, owner_user_id, timezone, default_selection) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		botAtlas,
		acctAcme,
		"Muse Companion Validator",
		"You are {{bot_name}} operating on {{companion_name}} for {{owner_name}} ({{tenancy_mode}}) in {{routing_mode}} mode.",
		`{"main":{"engine":"hugo","model":"auto"}}`,
		"companion",
		"auto",
		"muse-companion-validator",
		"Validates companion execution and prompt identity.",
		ownerAcme,
		"America/New_York",
		`{"selection_mode":"auto","mode":"cloud","reasoning_effort":"auto"}`,
	).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.Exec(`INSERT OR REPLACE INTO bots (id, account_id, name, instructions) VALUES (?, ?, ?, ?)`,
		"01J0SEED0000000000000B0T99", acctGlobex, "Secret Globex Bot", "Top secret globex instructions",
	).Error; err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	pStore, err := promptstore.NewFromGORM(db, promptstore.DialectSQLite, promptstore.WithClock(clk))
	if err != nil {
		t.Fatalf("promptstore: %v", err)
	}
	_ = pStore.AutoMigrate(ctx)

	rStore, err := promptrenders.NewFromGORM(db, promptrenders.DialectSQLite, promptrenders.WithClock(clk))
	if err != nil {
		t.Fatalf("promptrenders: %v", err)
	}
	_ = rStore.AutoMigrate(ctx)

	enf, err := authzenforcer.New(authzenforcer.Config{DB: db})
	if err != nil {
		t.Fatalf("enforcer: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(ownerAcme), "role:owner", authzenforcer.DomainForAccount(acctAcme))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(ownerGlob), "role:owner", authzenforcer.DomainForAccount(acctGlobex))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser("01J0SEED0000000000000ADM01"), "role:owner", authzenforcer.PlatformDomain)

	asm := assemble.New(assemble.Config{Resolver: promptreg.New(pStore), Clock: clk})
	h, err := promptpackapi.NewHandler(promptpackapi.Config{
		Assembler: asm,
		Renders:   rStore,
		DB:        db,
		Enforcer:  enf,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	r := chi.NewRouter()
	gen.HandlerFromMux(promptpackapi.WrapServer(gen.Unimplemented{}, h), r)
	return r, cStore
}

func TestAC1_PromptPreviewHydratesRealBotAndIdentityWithoutSampleVars(t *testing.T) {
	router, _ := setupHydratedPromptPackTest(t)

	// PromptStudioScreen.tsx sends NO sample_vars; preview must hydrate real DB entity fields.
	rr := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   botAtlas,
		"scenario": "chat",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}

	var resp gen.PromptPreviewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Timezone == nil || *resp.Timezone != "America/New_York" {
		t.Fatalf("expected hydrated bot timezone America/New_York, got %v", resp.Timezone)
	}

	var identityText, soulText, allText strings.Builder
	for _, b := range resp.Blocks {
		txt := ""
		if b.Text != nil {
			txt = *b.Text
		}
		allText.WriteString(txt)
		allText.WriteByte('\n')
		if b.SlotId == "core.identity" {
			identityText.WriteString(txt)
		}
		if b.SlotId == "core.soul" {
			soulText.WriteString(txt)
		}
		if b.SlotId == "ctx.task" && strings.TrimSpace(txt) != "" {
			t.Errorf("ctx.task should not render dangling empty task block in chat scenario: %q", txt)
		}
	}

	for _, want := range []string{
		"You are Muse Companion Validator (@muse-companion-validator) for Live Companion E2E (individual) on HuGo.",
		"Role: Validates companion execution and prompt identity.",
		"Owner: Shawn Lewis (live-companion-e2e@hugoai.smldev.net)",
		"Execution node: Live VM Companion (companion)",
		"Routing mode: auto (model: hugo/auto)",
	} {
		if !strings.Contains(identityText.String(), want) {
			t.Errorf("core.identity missing %q\ngot:\n%s", want, identityText.String())
		}
	}

	wantSoul := "You are Muse Companion Validator operating on Live VM Companion for Shawn Lewis (individual) in auto mode."
	if !strings.Contains(soulText.String(), wantSoul) {
		t.Errorf("core.soul did not interpolate SOUL.md placeholders:\ngot:  %q\nwant substring: %q", soulText.String(), wantSoul)
	}

	if leaks := interpolate.FindUnresolvedPlaceholders(allText.String()); len(leaks) > 0 {
		t.Errorf("prompt preview emitted unresolved placeholders: %v\nfull:\n%s", leaks, allText.String())
	}
}

func TestAC2_PromptPreviewSampleVarsOverrideHydratedValues(t *testing.T) {
	router, _ := setupHydratedPromptPackTest(t)

	rr := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   botAtlas,
		"scenario": "chat",
		"sample_vars": map[string]any{
			"Bot": map[string]any{
				"DisplayName": "Custom Override Bot",
			},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}

	var resp gen.PromptPreviewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	foundOverride := false
	for _, b := range resp.Blocks {
		if b.SlotId == "core.identity" && b.Text != nil && strings.Contains(*b.Text, "You are Custom Override Bot") {
			foundOverride = true
		}
	}
	if !foundOverride {
		t.Fatalf("expected sample_vars override to take precedence over hydrated DisplayName")
	}
}

func TestAC3_PromptPreviewCrossTenantBotNeverLeaks(t *testing.T) {
	router, _ := setupHydratedPromptPackTest(t)

	// acme owner requesting globex bot_id must NEVER see globex bot's name or instructions.
	rr := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   "01J0SEED0000000000000B0T99",
		"scenario": "chat",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if strings.Contains(body, "Secret Globex Bot") || strings.Contains(body, "Top secret globex instructions") {
		t.Fatalf("cross-tenant bot metadata leaked in prompt preview: %s", body)
	}
	if strings.Contains(body, "01J0SEED0000000000000B0T99") {
		t.Fatalf("raw foreign bot ULID should never be displayed as bot display name: %s", body)
	}
}

func TestAC4_SampleVarsBotNameOverrideAndCloudPlacementAndNullLastSeen(t *testing.T) {
	router, cStore := setupHydratedPromptPackTest(t)
	db := cStore.DB()

	// 1. Overriding only Bot.Name in sample_vars must override hydrated DisplayName.
	rr := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   botAtlas,
		"scenario": "chat",
		"sample_vars": map[string]any{
			"Bot": map[string]any{
				"Name": "Name-Only Preview Override",
			},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "You are Name-Only Preview Override") {
		t.Fatalf("expected sample_vars Bot.Name override to win over hydrated DisplayName, got: %s", rr.Body.String())
	}

	// 2. Cloud-placed bot without computer_id must resolve to HuGo Cloud (not an unrelated companion device),
	//    and CR-010 _default_selection persisted inside bots.models JSON must hydrate Routing.Mode = auto.
	if err := db.Exec(`INSERT INTO bots (id, account_id, name, handle, instructions, models, approval_mode, placement)
		VALUES ('01J0SEED0000000000000B0T02', ?, 'Cloud Only Bot', 'cloud-only', 'Running on {{companion_name}} in {{routing_mode}} mode', '{"_default_selection":{"mode":"cloud","reasoning_effort":"auto"}}', 'auto', 'cloud')`, acctAcme).Error; err != nil {
		t.Fatalf("insert cloud bot: %v", err)
	}
	rrCloud := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   "01J0SEED0000000000000B0T02",
		"scenario": "chat",
	})
	if rrCloud.Code != http.StatusOK {
		t.Fatalf("cloud bot preview status = %d, want 200; body=%s", rrCloud.Code, rrCloud.Body.String())
	}
	if !strings.Contains(rrCloud.Body.String(), "HuGo Cloud") || strings.Contains(rrCloud.Body.String(), "Live VM Companion") {
		t.Fatalf("cloud-placed bot should attribute HuGo Cloud rather than companion device: %s", rrCloud.Body.String())
	}
	if !strings.Contains(rrCloud.Body.String(), "Running on HuGo Cloud in auto mode") {
		t.Fatalf("_default_selection inside bots.models should hydrate routing_mode=auto: %s", rrCloud.Body.String())
	}

	// 3. Companion device with NULL last_seen_at must NOT sort ahead of connected companion device.
	if err := db.Exec(`INSERT INTO devices (id, account_id, name, kind, last_seen_at)
		VALUES ('01J0SEED0000000000000DEV02', ?, 'Never Connected Companion', 'companion', NULL)`, acctAcme).Error; err != nil {
		t.Fatalf("insert null-last-seen device: %v", err)
	}
	rrComp := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   botAtlas,
		"scenario": "chat",
	})
	if rrComp.Code != http.StatusOK {
		t.Fatalf("companion preview status = %d, want 200", rrComp.Code)
	}
	if !strings.Contains(rrComp.Body.String(), "Live VM Companion") {
		t.Fatalf("connected companion with non-NULL last_seen_at should win over NULL last_seen_at device: %s", rrComp.Body.String())
	}

	// 4. Cross-tenant preview authorized for a platform admin must hydrate from
	//    the context's target account rather than principal.AccountID.
	const acctBeta = "01J0SEED0000000000000000B2"
	const botBeta = "01J0SEED0000000000000B0T09"
	if err := db.Exec(`INSERT INTO accounts (id, slug, name, kind, plan_id, created_at) VALUES (?, 'beta', 'Beta Org', 'team', 'pro', ?)`, acctBeta, time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)).Error; err != nil {
		t.Fatalf("insert beta account: %v", err)
	}
	if err := db.Exec(`INSERT INTO bots (id, account_id, name, handle, instructions, models, approval_mode, placement)
		VALUES (?, ?, 'Beta Preview Bot', 'beta-bot', 'Served for {{org_name}}', '{"_default_selection":{"mode":"cloud","reasoning_effort":"auto"}}', 'auto', 'cloud')`, botBeta, acctBeta).Error; err != nil {
		t.Fatalf("insert beta bot: %v", err)
	}
	crossBody, _ := json.Marshal(map[string]any{
		"bot_id":   botBeta,
		"scenario": "chat",
	})
	crossReq := httptest.NewRequest(http.MethodPost, "/api/v1/prompt-preview", bytes.NewReader(crossBody))
	crossReq.Header.Set("Content-Type", "application/json")
	crossCtx := ports.WithAccount(crossReq.Context(), acctBeta)
	crossCtx = authzenforcer.WithPrincipal(crossCtx, authzenforcer.Principal{
		Subject:     authzenforcer.SubjectForUser("01J0SEED0000000000000ADM01"),
		UserID:      "01J0SEED0000000000000ADM01",
		AccountID:   acctAcme,
		AccountSlug: "acme",
	})
	crossReq = crossReq.WithContext(crossCtx)
	rrCross := httptest.NewRecorder()
	router.ServeHTTP(rrCross, crossReq)
	if rrCross.Code != http.StatusOK {
		t.Fatalf("cross-tenant preview status = %d, want 200; body=%s", rrCross.Code, rrCross.Body.String())
	}
	if !strings.Contains(rrCross.Body.String(), "You are Beta Preview Bot") || !strings.Contains(rrCross.Body.String(), "Served for Beta Org") {
		t.Fatalf("cross-tenant preview did not hydrate from context account %s: %s", acctBeta, rrCross.Body.String())
	}
}
