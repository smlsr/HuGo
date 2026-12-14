package render_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
)

func TestAC1_MustacheAndFlatAliasesRenderInCoreIdentity(t *testing.T) {
	t.Parallel()

	slot, ok := catalog.Lookup("core.identity")
	if !ok {
		t.Fatal("core.identity slot missing")
	}

	tmpl := "You are {{bot_name}} ({{ display_name }} / {{.BotName}} / {bot_name}) for {{org_name}} owned by {{owner_name}} on {{companion_name}} in {{routing_mode}} mode."
	if err := render.ValidateTemplate(slot, tmpl); err != nil {
		t.Fatalf("ValidateTemplate failed for mustache aliases: %v", err)
	}

	res, err := render.Render(slot, tmpl, map[string]any{
		"Bot": map[string]any{
			"Name":        "Muse Companion Validator",
			"DisplayName": "Muse Companion Validator",
		},
		"Account": map[string]any{
			"Name": "Individual Workspace",
		},
		"Owner": map[string]any{
			"Name": "Shawn Lewis",
		},
		"Companion": map[string]any{
			"Name": "Live VM Companion",
		},
		"Routing": map[string]any{
			"Mode": "auto",
		},
	}, nil)
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}

	want := "You are Muse Companion Validator (Muse Companion Validator / Muse Companion Validator / Muse Companion Validator) for Individual Workspace owned by Shawn Lewis on Live VM Companion in auto mode."
	if res.Text != want {
		t.Fatalf("rendered text mismatch:\ngot:  %q\nwant: %q", res.Text, want)
	}
	if leaks := interpolate.FindUnresolvedPlaceholders(res.Text); len(leaks) > 0 {
		t.Fatalf("unresolved placeholders found: %v", leaks)
	}
}

func TestAC2_ExplicitNilValuesNeverEmitNoValue(t *testing.T) {
	t.Parallel()

	slot, ok := catalog.Lookup("core.identity")
	if !ok {
		t.Fatal("core.identity slot missing")
	}

	res, err := render.Render(slot, slot.DefaultTemplate, map[string]any{
		"Bot": map[string]any{
			"Name":        nil,
			"DisplayName": nil,
			"Handle":      nil,
			"Title":       nil,
			"Description": nil,
		},
		"Account": map[string]any{
			"Name":        nil,
			"TenancyMode": nil,
		},
		"Owner": map[string]any{
			"Name":  nil,
			"Email": nil,
		},
		"Platform": map[string]any{
			"Name": "HuGo",
		},
	}, nil)
	if err != nil {
		t.Fatalf("Render with nil fields failed: %v", err)
	}
	if strings.Contains(res.Text, "<no value>") {
		t.Fatalf("rendered output leaked <no value>: %q", res.Text)
	}
	if !strings.Contains(res.Text, "You are HuGo Assistant on HuGo.") {
		t.Fatalf("expected clean fallback display name, got:\n%s", res.Text)
	}
}

func TestAC3_StrictValidatorStillRejectsUnknownAndUnfencedVariables(t *testing.T) {
	t.Parallel()

	slot, ok := catalog.Lookup("core.identity")
	if !ok {
		t.Fatal("core.identity slot missing")
	}

	if err := render.ValidateTemplate(slot, "Hello {{.NonExistentField}}"); !errors.Is(err, render.ErrUnknownVariable) {
		t.Fatalf("expected ErrUnknownVariable for unknown dot var, got: %v", err)
	}
	if err := render.ValidateTemplate(slot, "Hello {{completely_unknown_token}}"); err == nil {
		t.Fatalf("expected validation error for unknown mustache token, got nil")
	}

	fenceSlot, ok := catalog.Lookup("turn.fence")
	if !ok {
		t.Fatal("turn.fence slot missing")
	}
	if err := render.ValidateTemplate(fenceSlot, "Raw: {{.Payload}}"); !errors.Is(err, render.ErrUntrustedUnfenced) {
		t.Fatalf("expected ErrUntrustedUnfenced for unfenced untrusted var, got: %v", err)
	}
}

func TestAC4_NormalizeTemplateAliasesPreservesScopedDotAndProseSingleBrace(t *testing.T) {
	t.Parallel()

	slot := catalog.Slot{
		ID: "test.scoped",
		Vars: []catalog.SlotVar{
			{Name: ".Bot.DisplayName", Type: catalog.VarString, Trust: catalog.TrustTrusted},
			{Name: ".Items", Type: catalog.VarList, Trust: catalog.TrustTrusted},
			{Name: ".Payload", Type: catalog.VarString, Trust: catalog.TrustUntrusted},
		},
	}

	// Relative dot access inside range/with must remain untouched; bare mustache alias inside range becomes root $.
	scopedTmpl := "{{range .Items}}{{.Name}} by {{bot_name}}\n{{end}}{{with .Bot}}{{.Name}}{{end}}"
	norm := render.NormalizeTemplateAliases(slot, scopedTmpl)
	if !strings.Contains(norm, "{{range .Items}}{{.Name}} by {{$.Bot.DisplayName}}\n{{end}}") {
		t.Fatalf("scoped range rewrite corrupted relative dot or root alias: %q", norm)
	}
	if !strings.Contains(norm, "{{with .Bot}}{{.Name}}{{end}}") {
		t.Fatalf("scoped with rewrite corrupted relative dot: %q", norm)
	}

	// Arbitrary single-brace prose tokens like {Payload} must NOT be turned into unfenced template actions,
	// whereas explicit known alias {bot_name} normalizes cleanly.
	prose := "Use JSON literal {Payload} and greet {bot_name}."
	normProse := render.NormalizeTemplateAliases(slot, prose)
	if !strings.Contains(normProse, "{Payload}") {
		t.Fatalf("arbitrary single-brace prose token {Payload} was erroneously rewritten: %q", normProse)
	}
	if !strings.Contains(normProse, "{{.Bot.DisplayName}}") {
		t.Fatalf("explicit single-brace alias {bot_name} was not normalized: %q", normProse)
	}
	if err := render.ValidateTemplate(slot, prose); err != nil {
		t.Fatalf("prose with literal {Payload} should remain valid, got: %v", err)
	}

	// Single-brace tokens inside Go template actions/comments must NEVER be rewritten,
	// and `else` / `else with` scope transitions must track dot context accurately.
	actionWithBraces := `{{/* ignore {bot_name} in comment */}}{{printf "{bot_name}"}}{{with .Items}}{{.Name}} {bot_name}{{else}}{{bot_name}}{{end}}`
	normAction := render.NormalizeTemplateAliases(slot, actionWithBraces)
	if !strings.Contains(normAction, "{{/* ignore {bot_name} in comment */}}") {
		t.Fatalf("template comment containing {bot_name} was corrupted: %q", normAction)
	}
	if !strings.Contains(normAction, `{{printf "{bot_name}"}}`) {
		t.Fatalf("template action string literal containing {bot_name} was corrupted: %q", normAction)
	}
	if !strings.Contains(normAction, "{{with .Items}}{{.Name}} {{$.Bot.DisplayName}}{{else}}{{.Bot.DisplayName}}{{end}}") {
		t.Fatalf("else scope transition or scoped single-brace alias corrupted: %q", normAction)
	}

	// Nil nested list fields must remain iterable (zero iterations) instead of
	// being converted to "" and crashing {{range}}, while nil scalar outputs still
	// emit no "<no value>".
	listSlot := catalog.Slot{
		ID:       "test.nil.list",
		MaxBytes: 4096,
		Vars: []catalog.SlotVar{
			{Name: ".Bot.DisplayName", Type: catalog.VarString, Trust: catalog.TrustTrusted},
			{Name: ".Nested", Type: catalog.VarObject, Trust: catalog.TrustTrusted},
		},
	}
	res, err := render.Render(listSlot, "Bot={{.Bot.DisplayName}};Items={{range .Nested.Items}}{{.}}{{end}};Empty={{.Nested.Opt}}", map[string]any{
		"Bot": map[string]any{"DisplayName": "Muse"},
		"Nested": map[string]any{
			"Items": nil,
			"Opt":   nil,
		},
	}, nil)
	if err != nil {
		t.Fatalf("Render with nil nested list failed: %v", err)
	}
	if res.Text != "Bot=Muse;Items=;Empty=" {
		t.Fatalf("unexpected rendered text with nil nested list/scalar: %q", res.Text)
	}
}
