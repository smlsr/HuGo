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

func setupGenericPreviewFixture(t *testing.T, seedBots bool) (http.Handler, *promptstore.Store, *authzenforcer.Enforcer) {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC))

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     "file:" + t.TempDir() + "/generic-preview.db?_pragma=foreign_keys(0)",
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

	db := cStore.DB()
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS bots (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			instructions TEXT NOT NULL DEFAULT '',
			models TEXT NOT NULL DEFAULT '{}',
			computer_id TEXT,
			placement TEXT NOT NULL DEFAULT 'cloud',
			approval_mode TEXT NOT NULL DEFAULT 'normal',
			handle TEXT,
			peer_card TEXT,
			owner_user_id TEXT,
			timezone TEXT,
			default_selection TEXT,
			deleted_at DATETIME
		)`,
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("exec ddl: %v", err)
		}
	}

	if err := db.Exec(`INSERT OR REPLACE INTO accounts (id, slug, name, kind, plan_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		acctAcme, "fresh-personal", "Fresh Personal Workspace", "personal", "pro", clk.Now()).Error; err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	if err := db.Exec(`INSERT OR REPLACE INTO accounts (id, slug, name, kind, plan_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		acctGlobex, "globex", "Globex Secret Corp", "team", "pro", clk.Now()).Error; err != nil {
		t.Fatalf("seed globex account: %v", err)
	}
	if err := db.Exec(`INSERT OR REPLACE INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ownerAcme, "alex@fresh.test", "Alex New", "oidc", "active", clk.Now()).Error; err != nil {
		t.Fatalf("seed owner user: %v", err)
	}

	if seedBots {
		if err := db.Exec(`INSERT OR REPLACE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, handle, peer_card, owner_user_id, timezone, default_selection) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			botAtlas,
			acctAcme,
			"Atlas",
			"You are Atlas, the workspace operations bot.",
			`{"main":{"engine":"hugo","model":"auto"}}`,
			"cloud",
			"auto",
			"atlas",
			"Operations assistant for Acme.",
			ownerAcme,
			"America/New_York",
			`{"selection_mode":"auto","mode":"cloud","reasoning_effort":"auto"}`,
		).Error; err != nil {
			t.Fatalf("seed atlas bot: %v", err)
		}
	}

	pStore, err := promptstore.NewFromGORM(db, promptstore.DialectSQLite, promptstore.WithClock(clk))
	if err != nil {
		t.Fatalf("promptstore: %v", err)
	}
	if err := pStore.AutoMigrate(ctx); err != nil {
		t.Fatalf("promptstore AutoMigrate: %v", err)
	}

	rStore, err := promptrenders.NewFromGORM(db, promptrenders.DialectSQLite, promptrenders.WithClock(clk))
	if err != nil {
		t.Fatalf("promptrenders: %v", err)
	}
	if err := rStore.AutoMigrate(ctx); err != nil {
		t.Fatalf("promptrenders AutoMigrate: %v", err)
	}

	enf, err := authzenforcer.New(authzenforcer.Config{DB: db})
	if err != nil {
		t.Fatalf("enforcer: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(ownerAcme), "role:owner", authzenforcer.DomainForAccount(acctAcme))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(ownerGlob), "role:owner", authzenforcer.DomainForAccount(acctGlobex))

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
	return r, pStore, enf
}

// TestAC1_GenericPromptPreviewWithoutBots verifies CR-050 AC1:
// In a workspace with 0 bots, POST /api/v1/prompt-preview succeeds when bot_id
// is omitted, empty, or "generic" (case-insensitive), hydrating real workspace
// account/owner metadata alongside clean generic assistant defaults with zero
// unresolved placeholders.
func TestAC1_GenericPromptPreviewWithoutBots(t *testing.T) {
	router, _, _ := setupGenericPreviewFixture(t, false)

	cases := []struct {
		name string
		body map[string]any
	}{
		{name: "omitted bot_id", body: map[string]any{"scenario": "chat"}},
		{name: "empty bot_id", body: map[string]any{"bot_id": "", "scenario": "chat"}},
		{name: "generic sentinel", body: map[string]any{"bot_id": promptpackapi.GenericPreviewBotID, "scenario": "chat"}},
		{name: "uppercase GENERIC sentinel", body: map[string]any{"bot_id": "GENERIC", "scenario": "chat"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, tc.body)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
			}

			var resp gen.PromptPreviewResponse
			if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if resp.PackSha == "" {
				t.Fatal("expected non-empty pack_sha")
			}
			if resp.TotalEstimatedTokens == nil || *resp.TotalEstimatedTokens <= 0 {
				t.Fatalf("expected positive total_estimated_tokens, got %v", resp.TotalEstimatedTokens)
			}
			if len(resp.Blocks) == 0 {
				t.Fatal("expected rendered prompt blocks")
			}

			var identityText, soulText, allText strings.Builder
			for _, b := range resp.Blocks {
				if b.Text == nil {
					continue
				}
				allText.WriteString(*b.Text)
				allText.WriteByte('\n')
				switch b.SlotId {
				case "core.identity":
					identityText.WriteString(*b.Text)
				case "core.soul":
					soulText.WriteString(*b.Text)
				}
			}

			for _, want := range []string{
				"You are Generic Assistant (@generic) for Fresh Personal Workspace (individual) on HuGo.",
				"Role: General-purpose HuGo workspace assistant.",
				"Owner: Alex New (alex@fresh.test)",
				"Scenario: chat",
			} {
				if !strings.Contains(identityText.String(), want) {
					t.Errorf("core.identity missing %q\ngot:\n%s", want, identityText.String())
				}
			}
			if !strings.Contains(soulText.String(), "Assist workspace members clearly, accurately, and safely within workspace policy.") {
				t.Errorf("core.soul missing generic standing instructions, got:\n%s", soulText.String())
			}
			if leaks := interpolate.FindUnresolvedPlaceholders(allText.String()); len(leaks) > 0 {
				t.Errorf("generic prompt preview emitted unresolved placeholders: %v", leaks)
			}
		})
	}

	// Explicit sample_vars still override generic defaults cleanly.
	rrOverride := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   "generic",
		"scenario": "chat",
		"sample_vars": map[string]any{
			"Bot": map[string]any{"Name": "Sample Preview Override"},
		},
	})
	if rrOverride.Code != http.StatusOK {
		t.Fatalf("sample_vars status = %d, want 200; body=%s", rrOverride.Code, rrOverride.Body.String())
	}
	if !strings.Contains(rrOverride.Body.String(), "You are Sample Preview Override") {
		t.Fatalf("expected sample_vars override to win over Generic Assistant, got: %s", rrOverride.Body.String())
	}
}

// TestAC2_GenericVsBotPromptPreviewScopeLayering verifies CR-050 AC2:
// Generic preview resolves account/platform overrides without pulling any
// bot-specific overrides, while selecting a real workspace bot hydrates that
// bot's identity and applies its bot-scoped overrides.
func TestAC2_GenericVsBotPromptPreviewScopeLayering(t *testing.T) {
	router, pStore, _ := setupGenericPreviewFixture(t, true)
	acmeCtx := ports.WithAccount(context.Background(), acctAcme)

	acctDraft, err := pStore.CreateDraft(acmeCtx, promptstore.CreateDraftInput{
		ScopeKind: "account",
		ScopeID:   acctAcme,
		SlotID:    "core.org_rules",
		Mode:      "replace",
		Template:  "ACCOUNT_RULE_GENERIC_VISIBLE",
		Actor:     ownerAcme,
	})
	if err != nil {
		t.Fatalf("CreateDraft account: %v", err)
	}
	if _, err := pStore.Activate(acmeCtx, acctDraft.ID, nil, ownerAcme); err != nil {
		t.Fatalf("Activate account: %v", err)
	}

	botDraft, err := pStore.CreateDraft(acmeCtx, promptstore.CreateDraftInput{
		ScopeKind: "bot",
		ScopeID:   botAtlas,
		SlotID:    "turn.clock",
		Mode:      "append",
		Template:  "ATLAS_ONLY_CLOCK_OVERRIDE",
		Actor:     ownerAcme,
	})
	if err != nil {
		t.Fatalf("CreateDraft bot: %v", err)
	}
	if _, err := pStore.Activate(acmeCtx, botDraft.ID, nil, ownerAcme); err != nil {
		t.Fatalf("Activate bot: %v", err)
	}

	// 1. Generic preview includes account override, omits Atlas bot override, uses Generic Assistant identity.
	rrGeneric := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   "generic",
		"scenario": "chat",
	})
	if rrGeneric.Code != http.StatusOK {
		t.Fatalf("generic preview status = %d, want 200; body=%s", rrGeneric.Code, rrGeneric.Body.String())
	}
	genericBody := rrGeneric.Body.String()
	if !strings.Contains(genericBody, "You are Generic Assistant (@generic)") {
		t.Fatalf("generic preview missing Generic Assistant identity: %s", genericBody)
	}
	if !strings.Contains(genericBody, "ACCOUNT_RULE_GENERIC_VISIBLE") {
		t.Fatalf("generic preview missing account-level override: %s", genericBody)
	}
	if strings.Contains(genericBody, "ATLAS_ONLY_CLOCK_OVERRIDE") {
		t.Fatalf("generic preview must not include bot-scoped override: %s", genericBody)
	}

	// 2. Selecting Atlas bot includes both account override and Atlas bot override with Atlas identity.
	rrBot := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":   botAtlas,
		"scenario": "chat",
	})
	if rrBot.Code != http.StatusOK {
		t.Fatalf("bot preview status = %d, want 200; body=%s", rrBot.Code, rrBot.Body.String())
	}
	botBody := rrBot.Body.String()
	if !strings.Contains(botBody, "You are Atlas (@atlas)") {
		t.Fatalf("bot preview missing Atlas identity: %s", botBody)
	}
	if !strings.Contains(botBody, "ACCOUNT_RULE_GENERIC_VISIBLE") {
		t.Fatalf("bot preview missing account-level override: %s", botBody)
	}
	if !strings.Contains(botBody, "ATLAS_ONLY_CLOCK_OVERRIDE") {
		t.Fatalf("bot preview missing bot-scoped override: %s", botBody)
	}
}

// TestAC3_GenericPromptPreviewAuthzAndCrossTenant verifies CR-050 AC3:
// Casbin prompt:read allow (owner, viewer) returns 200, deny (approver without
// prompt:read) returns 403, and cross-tenant account access returns 404.
func TestAC3_GenericPromptPreviewAuthzAndCrossTenant(t *testing.T) {
	router, _, enf := setupGenericPreviewFixture(t, false)
	ctx := context.Background()

	const (
		viewerAcme   = "01J00000000000000000VIEW01"
		approverAcme = "01J00000000000000000APPR01"
	)
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(viewerAcme), "role:viewer", authzenforcer.DomainForAccount(acctAcme))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(approverAcme), "role:approver", authzenforcer.DomainForAccount(acctAcme))

	// Allow: viewer has prompt:read.
	rrAllow := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", viewerAcme, acctAcme, map[string]any{
		"bot_id":   "generic",
		"scenario": "chat",
	})
	if rrAllow.Code != http.StatusOK {
		t.Fatalf("viewer generic preview status = %d, want 200; body=%s", rrAllow.Code, rrAllow.Body.String())
	}

	// Deny: approver lacks prompt:read -> 403.
	rrDeny := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", approverAcme, acctAcme, map[string]any{
		"bot_id":   "generic",
		"scenario": "chat",
	})
	if rrDeny.Code != http.StatusForbidden {
		t.Fatalf("approver generic preview status = %d, want 403; body=%s", rrDeny.Code, rrDeny.Body.String())
	}

	// Cross-tenant: acme owner targeting globex account context -> 404 (no leakage).
	bodyBytes, _ := json.Marshal(map[string]any{"bot_id": "generic", "scenario": "chat"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/prompt-preview", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	reqCtx := ports.WithAccount(req.Context(), acctGlobex)
	reqCtx = authzenforcer.WithPrincipal(reqCtx, authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(ownerAcme),
		UserID:    ownerAcme,
		AccountID: acctAcme,
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req.WithContext(reqCtx))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant generic preview status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "Globex Secret Corp") {
		t.Fatalf("cross-tenant 404 leaked target workspace data: %s", rec.Body.String())
	}
}
