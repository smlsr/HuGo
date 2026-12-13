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
	"github.com/hugo-ai/hugo/internal/agent/pipeline"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/assemble"
	promptreg "github.com/hugo-ai/hugo/internal/agent/prompts/registry"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	promptpackapi "github.com/hugo-ai/hugo/internal/cloud/api/promptpack"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/promptrenders"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J0000000000000000000GLOB"
	ownerAcme  = "01J00000000000000000ACME01"
	ownerGlob  = "01J00000000000000000GLOB01"
	botAtlas   = "01J0SEED0000000000000B0T01"
)

func setupPromptPackTest(t *testing.T) (http.Handler, *promptstore.Store, *promptrenders.Store, *assemble.Assembler) {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     "file:" + t.TempDir() + "/pack.db?_pragma=foreign_keys(1)",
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

	pStore, err := promptstore.NewFromGORM(cStore.DB(), promptstore.DialectSQLite, promptstore.WithClock(clk))
	if err != nil {
		t.Fatalf("promptstore: %v", err)
	}
	if err := pStore.AutoMigrate(ctx); err != nil {
		t.Fatalf("promptstore AutoMigrate: %v", err)
	}

	rStore, err := promptrenders.NewFromGORM(cStore.DB(), promptrenders.DialectSQLite, promptrenders.WithClock(clk))
	if err != nil {
		t.Fatalf("promptrenders: %v", err)
	}
	if err := rStore.AutoMigrate(ctx); err != nil {
		t.Fatalf("promptrenders AutoMigrate: %v", err)
	}

	// Add prompt_pack_sha and pipeline_trace columns to test runs table if present.
	_ = cStore.DB().Exec(`CREATE TABLE IF NOT EXISTS runs (
		id TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		bot_id TEXT NOT NULL,
		prompt_pack_sha TEXT,
		pipeline_trace TEXT,
		created_at DATETIME NOT NULL
	)`).Error

	enf, err := authzenforcer.New(authzenforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("enforcer: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(ownerAcme), "role:owner", authzenforcer.DomainForAccount(acctAcme))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(ownerGlob), "role:owner", authzenforcer.DomainForAccount(acctGlobex))

	res := promptreg.New(pStore)
	asm := assemble.New(assemble.Config{Resolver: res, Clock: clk})
	h, err := promptpackapi.NewHandler(promptpackapi.Config{
		Assembler: asm,
		Renders:   rStore,
		Enforcer:  enf,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerFromMux(promptpackapi.WrapServer(gen.Unimplemented{}, h), r)
	return r, pStore, rStore, asm
}

func doReq(t *testing.T, router http.Handler, method, path string, userID, acctID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(userID),
		UserID:    userID,
		AccountID: acctID,
	}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// TestAC4_RunPromptPackCrossTenant404 verifies AC4: GET /api/v1/runs/{runId}/prompt-pack
// returns the recorded pack metadata and stage traces (no raw prompt text) for
// the owning tenant and 404 for another tenant; POST /api/v1/prompt-preview
// overlays a draft override in dry-run mode without invoking any model.
func TestAC4_RunPromptPackCrossTenant404(t *testing.T) {
	router, pStore, rStore, asm := setupPromptPackTest(t)

	acmeCtx := ports.WithAccount(context.Background(), acctAcme)
	runID := "01J0RUN0000000000000000404"

	pack, err := asm.Assemble(acmeCtx, assemble.Request{
		Scenario: assemble.ScenarioChat,
		Scope:    collab.PromptScope{BotID: botAtlas},
		Clock:    assemble.ClockInput{Now: time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC), BotTimezone: "America/New_York"},
		Vars: map[string]any{
			"Bot": map[string]any{"Name": "Atlas", "Handle": "atlas"},
		},
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}

	traces := []pipeline.StageTrace{
		{Stage: pipeline.StageHydrate, Outcome: pipeline.OutcomeOK, DurationMs: 4, SlotCount: 2},
		{Stage: pipeline.StageAssemble, Outcome: pipeline.OutcomeOK, DurationMs: 2, SlotCount: len(pack.Blocks)},
	}
	if err := rStore.RecordPack(acmeCtx, runID, pack, traces); err != nil {
		t.Fatalf("RecordPack: %v", err)
	}

	// Owning tenant (acme) gets 200 with metadata blocks and zero raw prompt text persisted.
	rec := doReq(t, router, http.MethodGet, "/api/v1/runs/"+runID+"/prompt-pack", ownerAcme, acctAcme, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("acme GetRunPromptPack status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got gen.RunPromptPack
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal RunPromptPack: %v", err)
	}
	if got.RunId != runID || len(got.Blocks) == 0 {
		t.Fatalf("unexpected RunPromptPack: %+v", got)
	}
	for _, b := range got.Blocks {
		if b.Text != nil && *b.Text != "" {
			t.Errorf("prompt_renders must not persist/expose raw payload text on block %s", b.SlotId)
		}
		if b.Checksum == nil || *b.Checksum == "" {
			t.Errorf("block %s missing checksum", b.SlotId)
		}
	}

	// Cross-tenant (globex) MUST get 404.
	cross := doReq(t, router, http.MethodGet, "/api/v1/runs/"+runID+"/prompt-pack", ownerGlob, acctGlobex, nil)
	if cross.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GetRunPromptPack status = %d, want 404", cross.Code)
	}

	// Preview with draft_override_ids overlays a draft override in dry-run mode.
	draft, err := pStore.CreateDraft(acmeCtx, promptstore.CreateDraftInput{
		ScopeKind: "bot",
		ScopeID:   botAtlas,
		SlotID:    "turn.clock",
		Mode:      "append",
		Template:  "PREVIEW_DRAFT_OVERLAY_MARKER ({{.Clock.TZ}})",
		Actor:     ownerAcme,
	})
	if err != nil {
		t.Fatalf("CreateDraft: %v", err)
	}

	prevRec := doReq(t, router, http.MethodPost, "/api/v1/prompt-preview", ownerAcme, acctAcme, map[string]any{
		"bot_id":             botAtlas,
		"scenario":           "chat",
		"timezone":           "America/New_York",
		"draft_override_ids": []string{draft.ID},
		"sample_vars": map[string]any{
			"Bot": map[string]any{"Name": "Atlas", "Handle": "atlas"},
		},
	})
	if prevRec.Code != http.StatusOK {
		t.Fatalf("PreviewPromptAssembly status = %d, body = %s", prevRec.Code, prevRec.Body.String())
	}
	var prevResp gen.PromptPreviewResponse
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prevResp); err != nil {
		t.Fatalf("unmarshal preview: %v", err)
	}
	if prevResp.PackSha == "" || prevResp.Timezone == nil || *prevResp.Timezone != "America/New_York" {
		t.Fatalf("unexpected preview metadata: sha=%q tz=%v", prevResp.PackSha, prevResp.Timezone)
	}
	foundDraft := false
	for _, b := range prevResp.Blocks {
		if b.SlotId == "turn.clock" && b.Text != nil && strings.Contains(*b.Text, "PREVIEW_DRAFT_OVERLAY_MARKER (America/New_York)") {
			foundDraft = true
		}
	}
	if !foundDraft {
		t.Fatalf("draft override was not overlaid in PreviewPromptAssembly")
	}
}
