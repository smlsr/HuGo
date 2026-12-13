package anthropic

import (
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestCacheControlEphemeralBreakpoint(t *testing.T) {
	req := ports.TurnRequest{
		Model: "claude-sonnet-4-6",
		System: []ports.ContentBlock{
			{Kind: ports.BlockKindText, Text: "stable-1"},
			{Kind: ports.BlockKindText, Text: "stable-2", CacheControl: "ephemeral"},
			{Kind: ports.BlockKindText, Text: "volatile-1"},
		},
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hello")}},
		},
	}

	params, err := mapTurnRequest(req)
	if err != nil {
		t.Fatalf("mapTurnRequest: %v", err)
	}
	if len(params.System) != 3 {
		t.Fatalf("system block count = %d, want 3", len(params.System))
	}
	if params.System[0].CacheControl.Type != "" {
		t.Errorf("stable-1 should not have cache_control, got %q", params.System[0].CacheControl.Type)
	}
	if params.System[1].CacheControl.Type != "ephemeral" {
		t.Errorf("stable-2 cache_control.type = %q, want ephemeral", params.System[1].CacheControl.Type)
	}
	if params.System[2].CacheControl.Type != "" {
		t.Errorf("volatile-1 should not have cache_control, got %q", params.System[2].CacheControl.Type)
	}
}
