package devices_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/store/pipelineprompts"
)

// TestCR035_AC1_DeviceAttributionAndDetailsEndpoint proves CR-035 AC-1:
//   - Linked devices stamp and return human-readable creator & runner attribution
//     (`created_by_user_id`, `created_by_email`, `created_by_display_name`,
//     `run_by_user_id`, `run_by_email`, `run_by_display_name`) on list and detail endpoints.
//   - GET /api/v1/devices/{deviceId}/details returns current-period cost, active & recent
//     tasks, zero-filled UTC daily_series, and merged lifecycle/heartbeat/run history.
//   - Casbin enforces device:read (viewer allowed, unauthenticated 401) and cross-tenant
//     callers receive 404 Not Found.
func TestCR035_AC1_DeviceAttributionAndDetailsEndpoint(t *testing.T) {
	f := setupWiredApp(t)
	ctx := context.Background()

	// Ensure billing + pipeline prompt tables exist so details endpoint exercises real SQL joins.
	if err := meter.ApplySQLiteSchema(ctx, f.coreStore.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	ppStore := pipelineprompts.New(f.coreStore.DB(), f.clock)
	if err := ppStore.EnsureSchema(ctx); err != nil {
		t.Fatalf("pipelineprompts.EnsureSchema: %v", err)
	}
	pubRel, err := ppStore.Publish(ctx, pipelineprompts.PublishInput{
		PipelineConfig: pipelineprompts.DefaultConfig(),
		Stages:         pipelineprompts.DefaultStages(),
		ReleaseNotes:   "v1 test baseline",
		PublishedBy:    acmeOwnerID,
	})
	if err != nil {
		t.Fatalf("pipelineprompts.Publish: %v", err)
	}

	ownerTok := f.mintToken(t, "owner@acme.test", "acme")
	viewerTok := f.mintToken(t, "viewer@acme.test", "acme")
	globexTok := f.mintToken(t, "owner@globex.test", "globex")

	devID, _, _, _ := linkNewDevice(t, f, ownerTok, "acme-prod-node-01")

	// Seed a computer + bot + run + usage_ledger row attributed to this device.
	now := f.clock.Now().UTC()
	botID := "01J0CR350000000000000B0T01"
	compID := "01J0CR350000000000000CMP01"
	runID := "01J0CR350000000000000RVN01"
	convID := "01J0CR35000000000000C0NV01"

	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO computers (id, account_id, device_id, name, role, provider, size, always_on, state, created_at)
			 VALUES (?, ?, ?, 'Atlas Box', 'primary', 'docker', 'standard', 0, 'running', ?)`,
			[]any{compID, acmeAccountID, devID, now.Add(-48 * time.Hour)},
		},
		{
			`INSERT INTO bots (id, account_id, name, avatar, instructions, models, computer_id, placement, approval_mode, memory_on, version, created_at)
			 VALUES (?, ?, 'Atlas', 'atlas', 'You are Atlas', '{}', ?, 'local', 'ask', 1, 1, ?)`,
			[]any{botID, acmeAccountID, compID, now.Add(-48 * time.Hour)},
		},
		{
			`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at)
			 VALUES (?, ?, ?, 'direct', 'Fleet diagnostics', ?)`,
			[]any{convID, acmeAccountID, botID, now.Add(-2 * time.Hour)},
		},
		{
			`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
			 VALUES (?, ?, ?, ?, 'chat', 'running', 1, ?)`,
			[]any{runID, acmeAccountID, botID, convID, now.Add(-15 * time.Minute)},
		},
		{
			`INSERT INTO usage_ledger
			 (id, account_id, at, kind, model, input_tokens, output_tokens, total_tokens, cost_micros, billed_cost_micros, run_id, bot_id, user_id, computer_id, outcome, tags)
			 VALUES ('01J0CR350000000000000VSG01', ?, ?, 'llm', 'gpt-5', 1000, 500, 1500, 2500000, 2500000, ?, ?, ?, ?, 'ok', ?)`,
			[]any{acmeAccountID, now.Add(-10 * time.Minute), runID, botID, acmeOwnerID, compID, `{"device_id":"` + devID + `"}`},
		},
	} {
		if err := f.coreStore.DB().WithContext(ctx).Exec(stmt.sql, stmt.args...).Error; err != nil {
			t.Fatalf("seed %s: %v", stmt.sql[:36], err)
		}
	}

	// 1. List devices returns creator/runner display_name + email + cost + active tasks + pipeline version.
	rec := f.doJSON(t, http.MethodGet, "/api/v1/devices", ownerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/devices = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Items []gen.Device `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	var found *gen.Device
	for i := range listResp.Items {
		if listResp.Items[i].Id != nil && *listResp.Items[i].Id == devID {
			found = &listResp.Items[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("linked device %s missing from list", devID)
	}
	if found.CreatedByEmail == nil || string(*found.CreatedByEmail) != "owner@acme.test" {
		t.Fatalf("created_by_email = %v, want owner@acme.test", found.CreatedByEmail)
	}
	if found.CreatedByDisplayName == nil || *found.CreatedByDisplayName == "" {
		t.Fatalf("expected non-empty created_by_display_name")
	}
	if found.RunByEmail == nil || string(*found.RunByEmail) != "owner@acme.test" {
		t.Fatalf("run_by_email = %v, want owner@acme.test", found.RunByEmail)
	}
	if found.CurrentPeriodCostCents == nil || *found.CurrentPeriodCostCents != 250 {
		t.Fatalf("current_period_cost_cents = %v, want 250 ($2.50)", found.CurrentPeriodCostCents)
	}
	if found.ActiveTaskCount == nil || *found.ActiveTaskCount != 1 {
		t.Fatalf("active_task_count = %v, want 1", found.ActiveTaskCount)
	}
	if found.LatestPipelinePromptVersion == nil || *found.LatestPipelinePromptVersion != pubRel.Version {
		t.Fatalf("latest_pipeline_prompt_version = %v, want %d", found.LatestPipelinePromptVersion, pubRel.Version)
	}

	// 2. Details endpoint returns full server telemetry, tasks, 14-day series, and history.
	rec = f.doJSON(t, http.MethodGet, "/api/v1/devices/"+devID+"/details?days=14", ownerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/devices/%s/details = %d, want 200 (body=%s)", devID, rec.Code, rec.Body.String())
	}
	var details gen.DeviceDetailsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &details); err != nil {
		t.Fatalf("decode details: %v", err)
	}
	if len(details.DailySeries) != 14 {
		t.Fatalf("len(daily_series) = %d, want 14", len(details.DailySeries))
	}
	if details.CurrentCostCents != 250 {
		t.Fatalf("details.current_cost_cents = %d, want 250", details.CurrentCostCents)
	}
	if details.CurrentTokens != 1500 {
		t.Fatalf("details.current_tokens = %d, want 1500", details.CurrentTokens)
	}
	if len(details.CurrentTasks) != 1 || details.CurrentTasks[0].Id != runID {
		t.Fatalf("current_tasks = %+v, want 1 task %s", details.CurrentTasks, runID)
	}
	if details.CurrentTasks[0].BotName != "Atlas" {
		t.Fatalf("current_tasks[0].bot_name = %q, want Atlas", details.CurrentTasks[0].BotName)
	}
	if len(details.History) < 2 {
		t.Fatalf("expected >= 2 history events (lifecycle + task), got %d", len(details.History))
	}

	// 3. Casbin allow: viewer has device:read.
	rec = f.doJSON(t, http.MethodGet, "/api/v1/devices/"+devID+"/details", viewerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer GET details = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// 4. Unauthenticated -> 401.
	rec = f.doJSON(t, http.MethodGet, "/api/v1/devices/"+devID+"/details", "", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET details = %d, want 401", rec.Code)
	}

	// 5. Cross-tenant isolation -> 404 (not 403/200).
	rec = f.doJSON(t, http.MethodGet, "/api/v1/devices/"+devID+"/details", globexTok, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("globex GET acme device details = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}
}
