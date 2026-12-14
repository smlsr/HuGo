package assemble_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/pipeline/assemble"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

func TestAC5_StructBotAndPlatformVarsPreservedDuringNormalization(t *testing.T) {
	t.Parallel()

	type customPlatform struct {
		Name string
	}
	type customAccount struct {
		Name        string
		TenancyMode string
	}
	type customOwner struct {
		Name  string
		Email string
	}
	type customBot struct {
		Name         string
		DisplayName  string
		Handle       string
		Instructions string
	}

	a := assemble.New(assemble.Config{})
	pack, err := a.Assemble(context.Background(), assemble.Request{
		Scenario: assemble.ScenarioChat,
		Scope:    collab.PromptScope{BotID: "01J0SEED0000000000000B0T01"},
		Clock:    assemble.ClockInput{Now: time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)},
		Vars: map[string]any{
			"Platform": customPlatform{Name: "HuGo Enterprise"},
			"Account":  customAccount{Name: "Solo Space", TenancyMode: "personal"},
			"Owner":    customOwner{Name: "Shawn Lewis", Email: "shawn@example.test"},
			"Bot": customBot{
				Name:         "Struct Bot",
				DisplayName:  "Struct Bot Display",
				Handle:       "struct-bot",
				Instructions: "Hello from {{bot_name}} for {{owner_name}} ({{tenancy_mode}}) on {{platform_name}}.",
			},
		},
	})
	if err != nil {
		t.Fatalf("Assemble with struct vars failed: %v", err)
	}

	var identityText, soulText string
	for _, b := range pack.Blocks {
		if b.SlotID == "core.identity" {
			identityText = b.Text
		}
		if b.SlotID == "core.soul" {
			soulText = b.Text
		}
	}
	if !strings.Contains(identityText, "You are Struct Bot Display (@struct-bot) for Solo Space (individual) on HuGo Enterprise.") {
		t.Fatalf("struct Bot/Account/Platform fields were lost in core.identity:\n%s", identityText)
	}
	if !strings.Contains(soulText, "Hello from Struct Bot Display for Shawn Lewis (individual) on HuGo Enterprise.") {
		t.Fatalf("struct Owner/Account/Bot interpolation failed in core.soul:\n%s", soulText)
	}
}
