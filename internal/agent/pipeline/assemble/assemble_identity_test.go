package assemble_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/pipeline/assemble"
	"github.com/hugo-ai/hugo/internal/agent/prompts"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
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

type inspectVarsResolver struct {
	inner collab.PromptResolver
	seen  map[string]any
}

func (r *inspectVarsResolver) Render(ctx context.Context, scope collab.PromptScope, slotID string, vars map[string]any) (collab.RenderedSlot, error) {
	if r.seen == nil {
		r.seen = map[string]any{}
	}
	if v, ok := vars["When"]; ok {
		r.seen["When"] = v
	}
	if v, ok := vars["ExternalNote"]; ok {
		r.seen["ExternalNote"] = v
	}
	return r.inner.Render(ctx, scope, slotID, vars)
}

func TestAC6_NonNamespaceTimeAndUntrustedVarsNotFlattened(t *testing.T) {
	t.Parallel()

	when := time.Date(2026, 12, 14, 17, 45, 0, 0, time.UTC)
	note := render.Untrusted{Value: "external untrusted payload", Source: "webhook"}
	res := &inspectVarsResolver{inner: prompts.NewDefaultResolver()}
	a := assemble.New(assemble.Config{Resolver: res})

	_, err := a.Assemble(context.Background(), assemble.Request{
		Scenario: assemble.ScenarioChat,
		Scope:    collab.PromptScope{BotID: "01J0SEED0000000000000B0T01"},
		Clock:    assemble.ClockInput{Now: when},
		Vars: map[string]any{
			"When":         when,
			"ExternalNote": note,
			"Bot": map[string]any{
				"Name": "Muse Companion Validator",
			},
		},
	})
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}

	gotWhen, ok := res.seen["When"].(time.Time)
	if !ok || !gotWhen.Equal(when) {
		t.Fatalf("When var corrupted during normalization: got %T (%#v), want time.Time %v", res.seen["When"], res.seen["When"], when)
	}
	gotNote, ok := res.seen["ExternalNote"].(render.Untrusted)
	if !ok || gotNote != note {
		t.Fatalf("ExternalNote var corrupted during normalization: got %T (%#v), want render.Untrusted %+v", res.seen["ExternalNote"], res.seen["ExternalNote"], note)
	}

	// Scalar Bot string (e.g., router.engagement declaring .Bot as string) must
	// never be overwritten with a map during normalization.
	scalarPack, err := a.Assemble(context.Background(), assemble.Request{
		Scenario: assemble.ScenarioSideCall,
		SlotIDs:  []string{"router.engagement"},
		Scope:    collab.PromptScope{BotID: "01J0SEED0000000000000B0T01"},
		Clock:    assemble.ClockInput{Now: when},
		Vars: map[string]any{
			"Bot":     "Muse Companion Validator",
			"Channel": "general",
			"Message": render.Untrusted{Value: "Hey Muse, can you check this?", Source: "channel"},
		},
	})
	if err != nil {
		t.Fatalf("Assemble scalar Bot failed: %v", err)
	}
	if len(scalarPack.Blocks) == 0 || !strings.Contains(scalarPack.Blocks[0].Text, "Muse Companion Validator") || strings.Contains(scalarPack.Blocks[0].Text, "map[") {
		t.Fatalf("scalar Bot was corrupted during normalization: %+v", scalarPack.Blocks)
	}
}
