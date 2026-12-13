package registry_test

import (
	"context"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	"github.com/hugo-ai/hugo/internal/agent/prompts/registry"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

type stubOverrideReader struct {
	mu        sync.Mutex
	overrides []promptstore.PromptOverride
	onList    func()
	calls     int
}

func (r *stubOverrideReader) ListActiveForResolution(_ context.Context, _ string, _ collab.PromptScope, _ string) ([]promptstore.PromptOverride, error) {
	r.mu.Lock()
	r.calls++
	hook := r.onList
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]promptstore.PromptOverride, len(r.overrides))
	copy(out, r.overrides)
	return out, nil
}

func (r *stubOverrideReader) GetByIDs(_ context.Context, _ []string) ([]promptstore.PromptOverride, error) {
	return nil, nil
}

func TestResolverDeepMergeVarsNoCacheMutation(t *testing.T) {
	acct := "01J0000000000000000000ACME"
	botID := "01J0SEED0000000000000B0T01"
	reader := &stubOverrideReader{
		overrides: []promptstore.PromptOverride{
			{
				ID:          "01J0OV00000000000000000001",
				AccountID:   &acct,
				ScopeKind:   string(catalog.ScopeAccount),
				ScopeID:     "",
				SlotID:      "core.identity",
				Mode:        "append",
				Template:    "Account rule for {{.Bot.Name}} ({{.Bot.Handle}}).",
				VarsDefault: `{"Bot":{"Name":"AccountAtlas","Handle":"atlas-acct"}}`,
				Status:      promptstore.StatusActive,
				Version:     1,
				Checksum:    "chk-acct",
			},
			{
				ID:          "01J0OV00000000000000000002",
				AccountID:   &acct,
				ScopeKind:   string(catalog.ScopeBot),
				ScopeID:     botID,
				SlotID:      "core.identity",
				Mode:        "append",
				Template:    "Bot note.",
				VarsDefault: `{"Bot":{"Name":"BotAtlas"}}`,
				Status:      promptstore.StatusActive,
				Version:     1,
				Checksum:    "chk-bot",
			},
		},
	}

	res := registry.New(reader, registry.WithOverridesEnabled(true))
	ctx := ports.WithAccount(context.Background(), acct)
	scope := collab.PromptScope{BotID: botID}

	// 1. Deep-merge across account + bot preserves sibling keys inside nested maps.
	eff1, err := res.ResolveEffective(ctx, scope, "core.identity")
	if err != nil {
		t.Fatalf("ResolveEffective #1: %v", err)
	}
	botMap, ok := eff1.VarsDefault["Bot"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested Bot map in VarsDefault, got %T", eff1.VarsDefault["Bot"])
	}
	if botMap["Name"] != "BotAtlas" || botMap["Handle"] != "atlas-acct" {
		t.Fatalf("deep-merge failed: got %+v, want Name=BotAtlas Handle=atlas-acct", botMap)
	}

	// Mutating the returned nested map MUST NOT corrupt the resolver cache!
	botMap["Name"] = "CORRUPTED"
	botMap["Injected"] = "evil"

	// 2. Render with runtime nested override MUST also NOT corrupt the resolver cache!
	rendered1, err := res.Render(ctx, scope, "core.identity", map[string]any{
		"Bot": map[string]any{"Name": "RuntimeAtlas"},
	})
	if err != nil {
		t.Fatalf("Render #1: %v", err)
	}
	if rendered1.Text == "" {
		t.Fatal("expected non-empty render")
	}

	// 3. Re-fetching from cache MUST still see clean deep-merged defaults.
	eff2, err := res.ResolveEffective(ctx, scope, "core.identity")
	if err != nil {
		t.Fatalf("ResolveEffective #2: %v", err)
	}
	botMap2 := eff2.VarsDefault["Bot"].(map[string]any)
	if botMap2["Name"] != "BotAtlas" || botMap2["Handle"] != "atlas-acct" {
		t.Fatalf("resolver cache was mutated! got %+v", botMap2)
	}
	if _, leaked := botMap2["Injected"]; leaked {
		t.Fatalf("caller mutation leaked into resolver cache: %+v", botMap2)
	}
}

func TestResolverInvalidateDuringLoadNotCached(t *testing.T) {
	acct := "01J0000000000000000000ACME"
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	reader := &stubOverrideReader{
		overrides: []promptstore.PromptOverride{
			{
				ID:        "01J0OV00000000000000000010",
				AccountID: &acct,
				ScopeKind: string(catalog.ScopeAccount),
				SlotID:    "core.org_rules",
				Mode:      "append",
				Template:  "STALE_V1",
				Status:    promptstore.StatusActive,
				Version:   1,
				Checksum:  "v1",
			},
		},
	}
	reader.onList = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}

	res := registry.New(reader, registry.WithOverridesEnabled(true))
	ctx := ports.WithAccount(context.Background(), acct)
	scope := collab.PromptScope{}

	done := make(chan registry.EffectiveSlot, 1)
	go func() {
		eff, err := res.ResolveEffective(ctx, scope, "core.org_rules")
		if err != nil {
			t.Errorf("in-flight ResolveEffective: %v", err)
		}
		done <- eff
	}()

	// Wait for load #1 to enter DB call, then mutate DB to V2 and Invalidate while load #1 is in-flight.
	<-entered
	reader.mu.Lock()
	reader.overrides[0].Template = "FRESH_V2"
	reader.overrides[0].Version = 2
	reader.overrides[0].Checksum = "v2"
	reader.mu.Unlock()
	res.Invalidate(acct, "core.org_rules")
	close(release)

	<-done

	// Next ResolveEffective MUST miss cache (stale V1 was NOT cached because gen changed) and load V2!
	eff2, err := res.ResolveEffective(ctx, scope, "core.org_rules")
	if err != nil {
		t.Fatalf("ResolveEffective after invalidate: %v", err)
	}
	if eff2.Layers[len(eff2.Layers)-1].Version != 2 {
		t.Fatalf("stale result was cached across Invalidate! got version=%d, want 2", eff2.Layers[len(eff2.Layers)-1].Version)
	}
	reader.mu.Lock()
	calls := reader.calls
	reader.mu.Unlock()
	if calls != 2 {
		t.Fatalf("expected 2 reader calls (second bypassing uncached stale load), got %d", calls)
	}
}
