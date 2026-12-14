package interpolate_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
)

func TestAC1_ResolveDisplayNameNeverShowsRawOpaqueIDAlone(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		displayName string
		botName     string
		handle      string
		want        string
	}{
		{
			name:        "prefers explicit display name",
			displayName: "Muse Companion Validator",
			botName:     "muse-companion-validator",
			handle:      "muse-companion",
			want:        "Muse Companion Validator",
		},
		{
			name:    "falls back to name when display name empty",
			botName: "Atlas Operations",
			handle:  "atlas",
			want:    "Atlas Operations",
		},
		{
			name:        "rejects raw ULID and falls back to handle",
			displayName: "01J0SEED0000000000000B0T01",
			botName:     "01J0SEED0000000000000B0T01",
			handle:      "@muse-validator",
			want:        "Muse Validator",
		},
		{
			name:    "rejects UUID and falls back to default",
			botName: "550e8400-e29b-41d4-a716-446655440000",
			want:    interpolate.DefaultDisplayName,
		},
		{
			name:    "rejects prefixed opaque ID",
			botName: "bot_01J0SEED0000000000000B0T",
			want:    interpolate.DefaultDisplayName,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := interpolate.ResolveDisplayName(tc.displayName, tc.botName, tc.handle)
			if got != tc.want {
				t.Fatalf("ResolveDisplayName(%q, %q, %q) = %q, want %q", tc.displayName, tc.botName, tc.handle, got, tc.want)
			}
		})
	}
}

func TestAC2_RenderIdentityBlockPopulatesAllFieldsCleanly(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 15, 30, 0, 0, time.UTC)
	id := interpolate.Identity{
		BotID:         "01J0SEED0000000000000B0T99",
		DisplayName:   "Muse Companion Validator",
		Name:          "Muse Companion Validator",
		Handle:        "@muse-companion",
		Title:         "Companion Engineering Assistant",
		Description:   "Validates companion workspace tasks and deterministic checklists.",
		AccountName:   "Live Companion E2E",
		TenancyMode:   "personal",
		OwnerName:     "Shawn Lewis",
		OwnerEmail:    "live-companion-e2e@hugoai.smldev.net",
		CompanionName: "Live VM Companion",
		CompanionKind: "companion",
		RoutingMode:   "auto",
		Model:         "auto",
		Scenario:      "companion",
	}.WithClock(now, "America/New_York")

	rendered := id.RenderIdentityBlock()
	for _, want := range []string{
		"## Identity",
		"You are Muse Companion Validator (@muse-companion), Companion Engineering Assistant for Live Companion E2E (individual) on HuGo.",
		"Role: Validates companion workspace tasks and deterministic checklists.",
		"Owner: Shawn Lewis (live-companion-e2e@hugoai.smldev.net)",
		"Execution node: Live VM Companion (companion)",
		"Routing mode: auto (model: auto)",
		"Scenario: companion",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("RenderIdentityBlock missing %q\nfull block:\n%s", want, rendered)
		}
	}
	// Per D-079, RenderIdentityBlock lives in the prompt-cached system prefix and must
	// NOT embed per-second clock timestamps (which remain available via ToTemplateVars).
	if strings.Contains(rendered, "Current time:") {
		t.Errorf("RenderIdentityBlock must stay prompt-cache stable and omit per-second Current time:\n%s", rendered)
	}
	if clockMap, ok := id.ToTemplateVars()["Clock"].(map[string]any); !ok || clockMap["TZ"] != "America/New_York" || clockMap["UTC"] != "2026-12-14T15:30:00Z" {
		t.Errorf("ToTemplateVars Clock missing expected timezone/UTC values: %#v", id.ToTemplateVars()["Clock"])
	}
	if strings.Contains(rendered, "01J0SEED0000000000000B0T99") {
		t.Errorf("RenderIdentityBlock leaked raw BotID ULID:\n%s", rendered)
	}
	if leaks := interpolate.FindUnresolvedPlaceholders(rendered); len(leaks) > 0 {
		t.Errorf("RenderIdentityBlock emitted unresolved placeholders: %v", leaks)
	}
}

func TestAC3_RenderTextSupportsMustacheGoAndSingleBraceWithZeroLeaks(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 15, 30, 0, 0, time.UTC)
	id := interpolate.Identity{
		DisplayName:   "Muse Companion Validator",
		Handle:        "muse-companion",
		Description:   "Engineering validation companion",
		AccountName:   "Individual Workspace",
		TenancyMode:   "individual",
		OwnerName:     "Alex Rivera",
		OwnerEmail:    "alex@example.test",
		CompanionName: "Test VM Companion",
		CompanionKind: "companion",
		RoutingMode:   "auto",
	}.WithClock(now, "UTC")

	raw := strings.Join([]string{
		"Identity: {{bot_name}} / {{ display_name }} / {{.Bot.Name}} / {{.BotName}} / {bot_name}",
		"Owner: {{user_name}} ({{owner_email}}) in {{org_name}} [{{tenancy_mode}}]",
		"Node: {{companion_name}} via {{routing_mode}} at {{current_time}} ({{timezone}})",
		"Missing token should vanish cleanly: [{{nonexistent_placeholder}}]",
		`JSON preserved: {"decision":"allow","count":3}`,
		"```go\n// code fence preserved: {{bot_name}}\n```",
	}, "\n")

	out := interpolate.RenderText(raw, id.ToTemplateVars())

	for _, want := range []string{
		"Identity: Muse Companion Validator / Muse Companion Validator / Muse Companion Validator / Muse Companion Validator / Muse Companion Validator",
		"Owner: Alex Rivera (alex@example.test) in Individual Workspace [individual]",
		"Node: Test VM Companion via auto at 2026-12-14T15:30:00Z (UTC)",
		"Missing token should vanish cleanly: []",
		`JSON preserved: {"decision":"allow","count":3}`,
		"// code fence preserved: {{bot_name}}",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("RenderText missing %q\nfull output:\n%s", want, out)
		}
	}
	if leaks := interpolate.FindUnresolvedPlaceholders(out); len(leaks) > 0 {
		t.Errorf("RenderText left unresolved placeholders outside code fences: %v\noutput:\n%s", leaks, out)
	}
}

func TestAC4_RoutingModeFromSelectionCoversMainAndCR037(t *testing.T) {
	t.Parallel()

	if got := interpolate.RoutingModeFromSelection("auto", "", "", ""); got != "auto" {
		t.Fatalf("CR-037 selection_mode=auto -> %q, want auto", got)
	}
	if got := interpolate.RoutingModeFromSelection("", "cloud", "auto", "hugo/auto"); got != "auto" {
		t.Fatalf("main cloud+auto -> %q, want auto", got)
	}
	if got := interpolate.RoutingModeFromSelection("", "profile", "medium", ""); got != "profile" {
		t.Fatalf("profile -> %q, want profile", got)
	}
	if got := interpolate.RoutingModeFromSelection("direct", "", "", "gemini-3-flash-preview"); got != "direct" {
		t.Fatalf("direct -> %q, want direct", got)
	}
	if got := interpolate.RoutingModeFromSelection("cloud", "", "auto", "gemini-3-flash-preview"); got != "auto" {
		t.Fatalf("selection_mode=cloud + reasoning_effort=auto -> %q, want auto", got)
	}
	if got := interpolate.RoutingModeFromSelection("cloud", "", "medium", "gemini-3-flash-preview"); got != "cloud" {
		t.Fatalf("selection_mode=cloud + reasoning_effort=medium -> %q, want cloud", got)
	}
	if got := interpolate.ParseRoutingFromModelsJSON(`{"_default_selection":{"mode":"cloud","reasoning_effort":"auto"}}`, "", "gemini-3-flash-preview"); got != "auto" {
		t.Fatalf("ParseRoutingFromModelsJSON cloud+auto -> %q, want auto", got)
	}
	if got := interpolate.ParseRoutingFromModelsJSON(`{"_default_selection":{"selection_mode":"profile","mode":"profile"}}`, "", ""); got != "profile" {
		t.Fatalf("ParseRoutingFromModelsJSON profile -> %q, want profile", got)
	}
	if got := interpolate.ParseRoutingFromModelsJSON(`{"main":{"model":"scripted/atlas-test"}}`, "", "scripted/atlas-test"); got != "direct" {
		t.Fatalf("ParseRoutingFromModelsJSON fallback direct -> %q, want direct", got)
	}
}

func TestAC5_NamespacePlaceholdersAndRestURLPathsSafe(t *testing.T) {
	t.Parallel()

	id := interpolate.Identity{
		BotID:       "01J0SEED0000000000000B0T99",
		DisplayName: "Muse Validator",
		AccountID:   "01J0SEED000000000000000099",
		AccountName: "Solo Space",
		OwnerName:   "Shawn Lewis",
		Model:       "gemini-3-flash-preview",
	}.WithClock(time.Date(2026, 12, 14, 15, 30, 0, 0, time.UTC), "UTC")

	raw := "Call https://api.example.com/users/{username}/reports/{date}?m={model} and inline `{bot_name}`. Namespace leak check: [{{Bot}}][{{Account}}]. Valid: {bot_name}."
	out := interpolate.RenderText(raw, id.ToTemplateVars())

	if !strings.Contains(out, "https://api.example.com/users/{username}/reports/{date}?m={model}") {
		t.Fatalf("generic single-brace REST path params were corrupted:\n%s", out)
	}
	if !strings.Contains(out, "inline `{bot_name}`") {
		t.Fatalf("inline backtick code span was corrupted:\n%s", out)
	}
	if strings.Contains(out, "map[") || strings.Contains(out, "01J0SEED0000000000000B0T99") || strings.Contains(out, "01J0SEED000000000000000099") {
		t.Fatalf("namespace placeholder leaked Go map or raw ULIDs:\n%s", out)
	}
	if !strings.Contains(out, "Valid: Muse Validator.") {
		t.Fatalf("explicit identity single-brace alias failed:\n%s", out)
	}
	if leaks := interpolate.FindUnresolvedPlaceholders(out); len(leaks) > 0 {
		t.Fatalf("FindUnresolvedPlaceholders falsely flagged REST URL or inline code: %v", leaks)
	}
}
