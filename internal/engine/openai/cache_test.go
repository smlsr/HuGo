package openai

import (
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestOpenAIStablePrefixAndPromptCacheKey(t *testing.T) {
	req := ports.TurnRequest{
		Model: "gpt-5.4",
		System: []ports.ContentBlock{
			{Kind: ports.BlockKindText, Text: "stable-1"},
			{Kind: ports.BlockKindText, Text: "stable-2", CacheControl: "ephemeral"},
			{Kind: ports.BlockKindText, Text: "volatile-1"},
		},
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hello")}},
		},
	}

	params, err := buildResponseParams(req)
	if err != nil {
		t.Fatalf("buildResponseParams: %v", err)
	}
	if !params.Instructions.Valid() {
		t.Fatalf("expected Instructions to be set")
	}
	if !strings.Contains(params.Instructions.Value, "stable-1") || !strings.Contains(params.Instructions.Value, "stable-2") {
		t.Fatalf("Instructions missing stable blocks: %q", params.Instructions.Value)
	}
	if strings.Contains(params.Instructions.Value, "volatile-1") {
		t.Fatalf("volatile block leaked into stable Instructions: %q", params.Instructions.Value)
	}
	if !params.PromptCacheKey.Valid() || !strings.HasPrefix(params.PromptCacheKey.Value, "hugo:") {
		t.Fatalf("PromptCacheKey = %v, want hugo:<hash>", params.PromptCacheKey)
	}
	// Volatile system block is prepended as a leading developer message before the user turn.
	if len(params.Input.OfInputItemList) != 2 {
		t.Fatalf("input item count = %d, want 2 (volatile developer + user)", len(params.Input.OfInputItemList))
	}
}
