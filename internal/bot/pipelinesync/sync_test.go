package pipelinesync_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/pipelinesync"
	"github.com/hugo-ai/hugo/internal/store/pipelineprompts"
)

func toGenStage(s pipelineprompts.Stage) gen.PipelinePromptStage {
	return gen.PipelinePromptStage{
		Key:          s.Key,
		Title:        s.Title,
		Description:  s.Description,
		Order:        s.Order,
		Enabled:      s.Enabled,
		ModelRole:    gen.PipelinePromptStageModelRole(s.ModelRole),
		SystemPrompt: s.SystemPrompt,
		MaxTokens:    s.MaxTokens,
	}
}

func toGenConfig(c pipelineprompts.Config) gen.PipelineConfig {
	return gen.PipelineConfig{
		PreAiSafetyEnabled:       c.PreAISafetyEnabled,
		ContextAssemblyMaxTokens: c.ContextAssemblyMaxTokens,
		ToolPolicyStrict:         c.ToolPolicyStrict,
		CompactionTriggerTokens:  c.CompactionTriggerTokens,
		ReflectionEnabled:        c.ReflectionEnabled,
		SyncIntervalSeconds:      c.SyncIntervalSeconds,
	}
}

// TestCR035_AC6_PipelineSyncPullsLatest304VerifiesDigestAndRendersCleanVariables proves CR-035 AC-6
// plus clean variable interpolation (human-readable bot display name, never raw ULIDs, zero
// `<no value>` or unresolved `{{...}}` placeholders):
//   - Client fetches v1, writes 0600 local cache, returns 304 on unchanged poll, pulls v2 on update.
//   - Client rejects a tampered SHA-256 payload and retains last-known-good v2.
//   - RenderStage interpolates human-readable bot_display_name / org_name / member_display_name /
//     device_name with zero raw ULIDs, zero `<no value>`, and zero unresolved `{{...}}`.
func TestCR035_AC6_PipelineSyncPullsLatest304VerifiesDigestAndRendersCleanVariables(t *testing.T) {
	ctx := context.Background()

	v1Cfg := pipelineprompts.DefaultConfig()
	v1Stages := pipelineprompts.DefaultStages()
	v1SHA := pipelineprompts.CanonicalSHA256(v1Cfg, v1Stages)

	v2Cfg := v1Cfg
	v2Cfg.ContextAssemblyMaxTokens = 48000
	v2Stages := pipelineprompts.DefaultStages()
	v2Stages[2].SystemPrompt = "You are {{bot_display_name}}, serving {{org_name}} for {{member_display_name}} on {{device_name}}. Extra {{unknown_placeholder}} stripped."
	v2SHA := pipelineprompts.CanonicalSHA256(v2Cfg, v2Stages)

	var mode atomic.Int32 // 1 = v1, 2 = v2, 3 = tampered v3

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/runtime/pipeline-prompts/latest" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-runtime-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var (
			ver    int64
			sha    string
			cfg    pipelineprompts.Config
			stages []pipelineprompts.Stage
		)
		switch mode.Load() {
		case 1:
			ver, sha, cfg, stages = 1, v1SHA, v1Cfg, v1Stages
		case 2:
			ver, sha, cfg, stages = 2, v2SHA, v2Cfg, v2Stages
		default:
			ver, sha, cfg, stages = 3, strings.Repeat("0", 64), v2Cfg, v2Stages
		}
		etag := pipelineprompts.ETag(pipelineprompts.Release{Version: ver, SHA256: sha})
		if r.Header.Get("If-None-Match") == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		genStages := make([]gen.PipelinePromptStage, 0, len(stages))
		for _, st := range stages {
			genStages = append(genStages, toGenStage(st))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		_ = json.NewEncoder(w).Encode(gen.PipelinePromptRelease{
			Version:        ver,
			Sha256:         sha,
			PipelineConfig: toGenConfig(cfg),
			Stages:         genStages,
			ReleaseNotes:   "sync test",
			PublishedAt:    time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
		})
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	cachePath := filepath.Join(dataDir, pipelinesync.CacheFilename)
	client := pipelinesync.NewClient(pipelinesync.Config{
		BaseURL:    srv.URL,
		TokenFn:    func() string { return "test-runtime-token" },
		DataDir:    dataDir,
		HTTPClient: srv.Client(),
	})

	// 1. Pull v1 -> updated=true, cached on disk with 0600 permissions.
	mode.Store(1)
	_, updated, err := client.SyncOnce(ctx)
	if err != nil || !updated {
		t.Fatalf("SyncOnce v1: updated=%v err=%v, want true/nil", updated, err)
	}
	if got, ok := client.Current(); !ok || got.Version != 1 || got.SHA256 != v1SHA {
		t.Fatalf("Current after v1 = v%d (%s) ok=%v", got.Version, got.SHA256, ok)
	}
	fi, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("stat cache: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode = %o, want 0600", fi.Mode().Perm())
	}

	// 2. Poll again while still on v1 -> 304 Not Modified, updated=false.
	_, updated, err = client.SyncOnce(ctx)
	if err != nil || updated {
		t.Fatalf("SyncOnce v1 repeat: updated=%v err=%v, want false/nil", updated, err)
	}

	// 3. Server publishes v2 -> client pulls v2 cleanly.
	mode.Store(2)
	_, updated, err = client.SyncOnce(ctx)
	if err != nil || !updated {
		t.Fatalf("SyncOnce v2: updated=%v err=%v, want true/nil", updated, err)
	}
	if got, ok := client.Current(); !ok || got.Version != 2 || got.PipelineConfig.ContextAssemblyMaxTokens != 48000 {
		t.Fatalf("Current after v2 = %+v ok=%v", got, ok)
	}

	// 4. Tampered SHA-256 on v3 -> rejected and client keeps last-known-good v2!
	mode.Store(3)
	_, updated, err = client.SyncOnce(ctx)
	if err == nil || updated {
		t.Fatalf("tampered v3 should fail verification: updated=%v err=%v", updated, err)
	}
	if got, ok := client.Current(); !ok || got.Version != 2 {
		t.Fatalf("client version after tampered v3 = %d (ok=%v), want 2 preserved", got.Version, ok)
	}

	// 5. RenderStage preserves human-readable bot_display_name (never raw ULID), zero <no value>, zero {{...}}.
	rawULID := "01J0SEED0000000000000B0T01"
	rendered, ok := client.RenderStage("core_execution", pipelineprompts.RenderVars{
		BotDisplayName:    "Atlas",
		BotHandle:         "atlas",
		OrgName:           "Acme Robotics",
		MemberDisplayName: "Alice Owner",
		DeviceName:        "acme-host-01",
	})
	if !ok {
		t.Fatalf("RenderStage(core_execution) returned ok=false")
	}
	for _, want := range []string{"Atlas", "Acme Robotics", "Alice Owner", "acme-host-01"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered prompt missing %q: %q", want, rendered)
		}
	}
	for _, forbidden := range []string{rawULID, "<no value>", "{{", "}}"} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("rendered prompt leaked forbidden token %q: %q", forbidden, rendered)
		}
	}

	// Also prove RenderPrompt rejects raw ULIDs passed as BotDisplayName and falls back cleanly to BotHandle / "HuGo".
	fallback := pipelineprompts.RenderPrompt("You are {{bot_display_name}} in {{org_name}}.", pipelineprompts.RenderVars{
		BotDisplayName: rawULID,
		BotHandle:      "Atlas",
		OrgName:        "Acme Robotics",
	})
	if strings.Contains(fallback, rawULID) || strings.Contains(fallback, "{{") || strings.Contains(fallback, "<no value>") {
		t.Fatalf("RenderPrompt leaked raw ULID or placeholder on fallback: %q", fallback)
	}
	if !strings.Contains(fallback, "Atlas") {
		t.Fatalf("expected clean fallback 'Atlas' when BotDisplayName was a raw ULID, got %q", fallback)
	}

	// Regression: complex/malformed template expressions like pipes or empty braces never leak raw {{...}}.
	complexRendered := pipelineprompts.RenderPrompt("Hi {{bot_display_name}} {{ .bot_display_name | title }} {{}} {{ unknown var }}.", pipelineprompts.RenderVars{
		BotDisplayName: "Atlas",
	})
	if strings.Contains(complexRendered, "{{") || strings.Contains(complexRendered, "}}") || strings.Contains(complexRendered, "<no value>") {
		t.Fatalf("RenderPrompt leaked malformed template tokens: %q", complexRendered)
	}
	if !strings.Contains(complexRendered, "Atlas") {
		t.Fatalf("RenderPrompt dropped valid bot_display_name alongside malformed tokens: %q", complexRendered)
	}

	// 6. Fresh client reloads cached v2 from disk without hitting the server.
	reloaded := pipelinesync.NewClient(pipelinesync.Config{
		BaseURL: srv.URL,
		DataDir: dataDir,
	})
	if got, ok := reloaded.Current(); !ok || got.Version != 2 || got.SHA256 != v2SHA {
		t.Fatalf("reloaded cache = v%d (%s) ok=%v, want v2 (%s)", got.Version, got.SHA256, ok, v2SHA)
	}
}
