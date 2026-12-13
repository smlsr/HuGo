package showcase_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	"github.com/hugo-ai/hugo/internal/roster/showcase"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/run"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type websiteScenario struct {
	ID           string   `json:"id"`
	Realm        string   `json:"realm"`
	TimeTag      string   `json:"timeTag"`
	Headline     string   `json:"headline"`
	Ask          string   `json:"ask"`
	WhatHugoDoes []string `json:"whatHugoDoes"`
	HumanControl string   `json:"humanControl"`
	Outcome      string   `json:"outcome"`
	ToolsUsed    []string `json:"toolsUsed"`
}

func loadWebsiteSnapshot(t *testing.T) []websiteScenario {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "fixtures", "data", "showcase", "hugo-web-scenarios.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Source struct {
			Repo   string `json:"repo"`
			Commit string `json:"commit"`
		} `json:"source"`
		Scenarios []websiteScenario `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Source.Repo != "smlsr/HuGo-Web" || len(doc.Source.Commit) != 40 {
		t.Fatalf("snapshot source %+v", doc.Source)
	}
	return doc.Scenarios
}

func defaultCatalog(t *testing.T) *showcase.Catalog {
	t.Helper()
	cat, err := showcase.Default()
	if err != nil {
		t.Fatalf("showcase.Default: %v", err)
	}
	return cat
}

// TestAC1_CatalogMatchesWebsiteUseCasesVerbatim: every AT HOME, AT WORK, FOR
// BUILDERS and FOR FOUNDERS use case on hugo.smldev.net has exactly one
// template carrying its copy verbatim, in the website's order.
func TestAC1_CatalogMatchesWebsiteUseCasesVerbatim(t *testing.T) {
	realmOf := map[string]showcase.Realm{
		"At Home":      showcase.RealmAtHome,
		"At Work":      showcase.RealmAtWork,
		"For Builders": showcase.RealmForBuilders,
		"For Founders": showcase.RealmForFounders,
	}
	cat := defaultCatalog(t)
	site := loadWebsiteSnapshot(t)
	if len(site) != len(cat.List("")) {
		t.Fatalf("website has %d use cases, catalog has %d templates", len(site), len(cat.List("")))
	}
	perRealm := map[showcase.Realm][]string{}
	for _, ws := range site {
		realm, ok := realmOf[ws.Realm]
		if !ok {
			t.Fatalf("unknown website realm %q", ws.Realm)
		}
		perRealm[realm] = append(perRealm[realm], ws.ID)
		m, err := cat.Get(ws.ID)
		if err != nil {
			t.Fatalf("website use case %q has no template: %v", ws.ID, err)
		}
		w := m.Website
		switch {
		case m.Realm != realm:
			t.Errorf("%s realm %q, website %q", ws.ID, m.Realm, realm)
		case w.Headline != ws.Headline, w.Ask != ws.Ask, w.HumanControl != ws.HumanControl, w.Outcome != ws.Outcome, w.TimeTag != ws.TimeTag:
			t.Errorf("%s copy drifted from the website", ws.ID)
		case !slices.Equal(w.WhatHugoDoes, ws.WhatHugoDoes), !slices.Equal(w.ToolsUsed, ws.ToolsUsed):
			t.Errorf("%s what-HuGo-does or tools drifted from the website", ws.ID)
		}
	}
	for _, realm := range showcase.Realms() {
		var got []string
		for _, m := range cat.List(realm) {
			got = append(got, m.ID)
		}
		if len(got) == 0 || !slices.Equal(got, perRealm[realm]) {
			t.Errorf("realm %s templates %v, website order %v", realm, got, perRealm[realm])
		}
	}
}

// TestAC2_EveryTemplateValidatesAndGatesItsSideEffects re-validates every
// embedded template and checks the safety invariants directly: every
// non-read tool is gated (ask mode, an always-ask kind or an explicit ask rule
// scoped to the bot), and no template grants a credential or secret.
func TestAC2_EveryTemplateValidatesAndGatesItsSideEffects(t *testing.T) {
	ctx := context.Background()
	ic := integrationsCatalog(t)
	for _, m := range defaultCatalog(t).List("") {
		t.Run(m.ID, func(t *testing.T) {
			if err := showcase.Validate(ctx, m, ic); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			for _, b := range m.Bots {
				for _, g := range b.Grants {
					if g.Kind == "credential" || g.Kind == "secret" {
						t.Fatalf("bot %s grants %s", b.Key, g.Kind)
					}
				}
			}
			if len(m.PolicyRules) == 0 {
				t.Fatal("template ships no policy rules")
			}
			for _, r := range m.PolicyRules {
				if r.Then != "ask" && r.Then != "deny" {
					t.Fatalf("rule %s widens permissions (%s)", r.RuleID, r.Then)
				}
				if !strings.Contains(r.WhenCEL, `action.bot == "{{bot.id}}"`) {
					t.Fatalf("rule %s is not scoped to its bot", r.RuleID)
				}
			}
			if len(m.Gaps) == 0 {
				t.Fatal("template lists no gaps; every showcase template records what HuGo still lacks")
			}
		})
	}
}

func mustParse(t *testing.T, id string) showcase.Manifest {
	t.Helper()
	raw, err := showcase.EmbeddedFS().(interface {
		ReadFile(string) ([]byte, error)
	}).ReadFile("manifests/" + id + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := showcase.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestAC2_InvalidTemplatesAreRejected covers the validator's refusals.
func TestAC2_InvalidTemplatesAreRejected(t *testing.T) {
	ctx := context.Background()
	ic := integrationsCatalog(t)
	cases := []struct {
		name   string
		id     string
		mutate func(m *showcase.Manifest)
		want   string
	}{
		{"unknown connector tool", "founder-ops", func(m *showcase.Manifest) {
			m.Tools = append(m.Tools, showcase.ToolRef{Integration: "stripe", Tool: "wire_money", Purpose: "x"})
		}, "wire_money"},
		{"step kind weaker than the tool", "work-sales-dossier", func(m *showcase.Manifest) {
			for i, s := range m.Routines[0].Steps {
				if s.StepKey == "deliver" {
					m.Routines[0].Steps[i].ToolOrPrompt["kind"] = "change"
				}
			}
		}, "deliver"},
		{"full-mode bot with an ungated ask tool", "builder-pr-squad", func(m *showcase.Manifest) {
			m.PolicyRules = m.PolicyRules[:0]
		}, "gated"},
		{"credential grant", "home-travel", func(m *showcase.Manifest) {
			m.Bots[0].Grants = append(m.Bots[0].Grants, showcase.GrantSpec{Kind: "credential", Ref: "delta.com"})
		}, "credential"},
		{"bad cron", "founder-ops", func(m *showcase.Manifest) {
			m.Routines[0].Triggers[0].Spec["cron"] = "61 * * * *"
		}, "nightly-revenue"},
		{"write tool as a pre-AI check", "founder-ops", func(m *showcase.Manifest) {
			checks := m.Routines[0].Triggers[0].Spec["checks"].([]any)
			checks[0].(map[string]any)["config"].(map[string]any)["tool"] = "stripe__create_charge"
		}, "read-only"},
		{"dag cycle", "home-morning", func(m *showcase.Manifest) {
			m.Routines[0].Steps[0].DependsOn = []string{"compile"}
		}, "weekday-brief"},
		{"unknown variable token", "home-morning", func(m *showcase.Manifest) {
			m.Bots[0].Instructions += " {{vars.nope}}"
		}, "nope"},
		{"rule not scoped to its bot", "founder-ops", func(m *showcase.Manifest) {
			m.PolicyRules[0].WhenCEL = `action.kind == "pay"`
		}, "bot.id"},
		{"rule widens permissions", "founder-ops", func(m *showcase.Manifest) {
			m.PolicyRules[0].Then = "allow"
		}, "allow"},
		{"realm", "founder-ops", func(m *showcase.Manifest) { m.Realm = "elsewhere" }, "realm"},
		{"gap id", "founder-ops", func(m *showcase.Manifest) { m.Gaps = []string{"GAP-1"} }, "GAP-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := mustParse(t, tc.id)
			tc.mutate(&m)
			err := showcase.Validate(ctx, m, ic)
			if err == nil {
				t.Fatal("Validate accepted an invalid template")
			}
			if !errors.Is(err, showcase.ErrInvalidManifest) || !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("error %v does not wrap ErrInvalidManifest/ErrInvalidInput", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}

	t.Run("unknown yaml field", func(t *testing.T) {
		if _, err := showcase.Parse([]byte("schema_version: 1\nid: x\nsurprise: true\n")); err == nil {
			t.Fatal("Parse accepted an unknown field")
		}
	})
	t.Run("unknown template", func(t *testing.T) {
		_, err := defaultCatalog(t).Get("nope")
		if !errors.Is(err, showcase.ErrNotFound) || !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get(nope) = %v", err)
		}
	})
}

// TestAC1_PlanRendersEveryCreationStepInOrder: the one-click plan creates
// bots first, then org policy rules, then the channel and routines (D-077),
// with each step's authorization and every `{{vars.*}}` resolved.
func TestAC1_PlanRendersEveryCreationStepInOrder(t *testing.T) {
	ctx := context.Background()
	ic := integrationsCatalog(t)
	order := map[showcase.Operation]int{
		showcase.OpImportBot:      0,
		showcase.OpPutPolicyRules: 1,
		showcase.OpCreateChannel:  2,
		showcase.OpCreateRoutine:  3,
	}
	for _, m := range defaultCatalog(t).List("") {
		t.Run(m.ID, func(t *testing.T) {
			plan, err := showcase.Render(ctx, m, nil, ic)
			if err != nil {
				t.Fatal(err)
			}
			last := -1
			counts := map[showcase.Operation]int{}
			for _, s := range plan.Steps {
				if order[s.Operation] < last {
					t.Fatalf("step %s out of order", s.Key)
				}
				last = order[s.Operation]
				counts[s.Operation]++
				if s.Authz.Obj == "" || s.Authz.Act == "" || s.Method == "" || !strings.HasPrefix(s.Path, "/api/v1/") {
					t.Fatalf("step %s lacks route or authz: %+v", s.Key, s)
				}
				raw, _ := json.Marshal(s.Body)
				if strings.Contains(string(raw), "{{vars.") || strings.Contains(string(raw), "{{bot.id}}") {
					t.Fatalf("step %s has unresolved tokens: %s", s.Key, raw)
				}
			}
			if counts[showcase.OpImportBot] != len(m.Bots) || counts[showcase.OpCreateRoutine] != len(m.Routines) || counts[showcase.OpPutPolicyRules] != 1 {
				t.Fatalf("step counts %v", counts)
			}
			if (m.Channel != nil) != (counts[showcase.OpCreateChannel] == 1) {
				t.Fatalf("channel step mismatch: %v", counts)
			}
			raw, _ := json.Marshal(plan.Prerequisites)
			if strings.Contains(string(raw), "{{") {
				t.Fatalf("prerequisites have unresolved tokens: %s", raw)
			}
		})
	}
}

func TestAC1_VariableOverridesAreTypedAndCELSafe(t *testing.T) {
	ctx := context.Background()
	ic := integrationsCatalog(t)
	cat := defaultCatalog(t)
	founder, _ := cat.Get("founder-ops")
	plan, err := showcase.Render(ctx, founder, map[string]any{"enterprise_invoice_min_usd": "2500", "churn_alert_count": 5.0}, ic)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	raw, _ := json.Marshal(plan.Steps)
	if !strings.Contains(string(raw), `"threshold":2500`) || !strings.Contains(string(raw), `"min_items":5`) {
		t.Fatalf("typed overrides not applied to checks: %s", raw)
	}
	for name, overrides := range map[string]map[string]any{
		"unknown variable": {"nope": "x"},
		"wrong type":       {"churn_alert_count": "many"},
		"fraction for int": {"churn_alert_count": 2.5},
		"empty string":     {"competitors": "  "},
	} {
		if _, err := showcase.Render(ctx, founder, overrides, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Errorf("%s: Render = %v, want ErrInvalidManifest", name, err)
		}
	}
	expenses, _ := cat.Get("work-expenses")
	injection := map[string]any{"portal_domain": `acme.test") || true || ("`}
	if _, err := showcase.Render(ctx, expenses, injection, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
		t.Fatalf("CEL injection through a variable was accepted: %v", err)
	}
	if _, err := showcase.RenderRuleSpecs(expenses, map[string]string{"clerk": "01J0SHWCASEB0T000000000001"}, injection); err == nil {
		t.Fatal("RenderRuleSpecs accepted a CEL injection")
	}
}

// fakeAPI is a showcase.Client that records requests and mints ids.
type fakeAPI struct {
	steps  []showcase.PlanStep
	bodies []map[string]any
	keys   []string
	failAt string
}

func (f *fakeAPI) Do(_ context.Context, step showcase.PlanStep, body []byte, key string) (int, []byte, error) {
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		return 0, nil, err
	}
	f.steps = append(f.steps, step)
	f.bodies = append(f.bodies, decoded)
	f.keys = append(f.keys, key)
	if step.Key == f.failAt {
		return 403, []byte(`{"code":"forbidden"}`), nil
	}
	switch step.Operation {
	case showcase.OpPutPolicyRules:
		rules, _ := decoded["rules"].([]any)
		items := make([]map[string]any, 0, len(rules))
		for _, r := range rules {
			items = append(items, map[string]any{"rule_id": r.(map[string]any)["rule_id"]})
		}
		out, _ := json.Marshal(map[string]any{"items": items})
		return 200, out, nil
	default:
		return 201, []byte(fmt.Sprintf(`{"id":"01J0CREATED%015d"}`, len(f.steps))), nil
	}
}

// TestAC1_ApplyBindsCreatedIDsIntoLaterSteps: the programmatic path (API, CLI)
// creates the squad's bots, wires their ids into delegate grants, the channel
// and routine paths, and scopes the policy rules to the created bots.
func TestAC1_ApplyBindsCreatedIDsIntoLaterSteps(t *testing.T) {
	ctx := context.Background()
	m, _ := defaultCatalog(t).Get("builder-pr-squad")
	plan, err := showcase.Render(ctx, m, map[string]any{"repos": "acme/robot-api"}, integrationsCatalog(t))
	if err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{}
	exec, err := showcase.NewExecutor(api, "click-1")
	if err != nil {
		t.Fatal(err)
	}
	res, err := exec.Apply(ctx, plan)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(res.Bots) != 3 || res.ChannelID == "" || len(res.Routines) != 1 || len(res.PolicyRules) != 3 {
		t.Fatalf("result %+v", res)
	}
	all, _ := json.Marshal(api.bodies)
	if strings.Contains(string(all), "{{") {
		t.Fatalf("unbound references reached the API: %s", all)
	}
	lead := api.bodies[2]
	grants, _ := json.Marshal(lead["grants"])
	if !strings.Contains(string(grants), res.Bots["db-bot"]) || !strings.Contains(string(grants), res.Bots["ci-triage"]) {
		t.Fatalf("lead delegate grants not bound: %s", grants)
	}
	for _, id := range res.PolicyRules {
		if !strings.HasPrefix(id, "showcase.builder-pr-squad.") {
			t.Fatalf("rule id %q", id)
		}
	}
	rawRules, _ := api.bodies[3]["rules"].([]any)
	for _, id := range res.Bots {
		matched := false
		prefix := `action.bot == "` + id + `" && (`
		for _, rr := range rawRules {
			if rm, ok := rr.(map[string]any); ok {
				if wc, _ := rm["when_cel"].(string); strings.HasPrefix(wc, prefix) {
					matched = true
					break
				}
			}
		}
		if !matched {
			t.Fatalf("rules not wrapped and scoped to created bot %s: %+v", id, rawRules)
		}
	}
	if api.bodies[4]["lead_bot_id"] != res.Bots["lead"] {
		t.Fatalf("channel lead %v, want %s", api.bodies[4]["lead_bot_id"], res.Bots["lead"])
	}
	if api.steps[5].PathParams["botId"] != res.Bots["lead"] {
		t.Fatalf("routine created on %q, want lead %s", api.steps[5].PathParams["botId"], res.Bots["lead"])
	}
	for i, k := range api.keys {
		if k != "click-1:builder-pr-squad:"+plan.Steps[i].Key {
			t.Fatalf("idempotency key %q", k)
		}
	}

	t.Run("failure returns the partial result", func(t *testing.T) {
		api := &fakeAPI{failAt: "channel"}
		exec, _ := showcase.NewExecutor(api, "click-2")
		res, err := exec.Apply(ctx, plan)
		var apiErr *showcase.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != 403 || apiErr.Step != "channel" {
			t.Fatalf("Apply error %v", err)
		}
		if len(res.Bots) != 3 || res.ChannelID != "" {
			t.Fatalf("partial result %+v", res)
		}
	})
	t.Run("executor requires a client and scope", func(t *testing.T) {
		if _, err := showcase.NewExecutor(nil, "x"); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatal(err)
		}
		if _, err := showcase.NewExecutor(&fakeAPI{}, " "); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatal(err)
		}
	})
}

// TestAC5_SchedulesComputeTheWebsiteCadence: each schedule trigger parses
// with the cloud scheduler and fires at the cadence the website promises.
func TestAC5_SchedulesComputeTheWebsiteCadence(t *testing.T) {
	ctx := context.Background()
	ic := integrationsCatalog(t)
	ny, _ := time.LoadLocation("America/New_York")
	after := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) // Saturday
	want := map[string][]time.Time{
		"home-morning/weekday-brief":       {time.Date(2026, 12, 14, 6, 45, 0, 0, ny), time.Date(2026, 12, 15, 6, 45, 0, 0, ny)},
		"home-travel/fare-watch":           {time.Date(2026, 12, 12, 8, 0, 0, 0, ny), time.Date(2026, 12, 12, 9, 0, 0, 0, ny)},
		"work-sales-dossier/pre-meeting":   {time.Date(2026, 12, 14, 7, 0, 0, 0, ny), time.Date(2026, 12, 14, 7, 15, 0, 0, ny)},
		"work-expenses/friday-expenses":    {time.Date(2026, 12, 18, 16, 0, 0, 0, ny), time.Date(2026, 12, 25, 16, 0, 0, 0, ny)},
		"builder-pr-squad/overnight-watch": {time.Date(2026, 12, 13, 0, 0, 0, 0, ny), time.Date(2026, 12, 13, 1, 0, 0, 0, ny)},
		"founder-ops/nightly-revenue":      {time.Date(2026, 12, 13, 2, 0, 0, 0, ny), time.Date(2026, 12, 14, 2, 0, 0, 0, ny)},
	}
	seen := 0
	for _, m := range defaultCatalog(t).List("") {
		plan, err := showcase.Render(ctx, m, nil, ic)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range m.Routines {
			body := planStep(t, plan, "routine:"+r.Key).Body
			triggers, _ := body["triggers"].([]any)
			for _, raw := range triggers {
				tr := raw.(map[string]any)
				if tr["kind"] != string(fire.TriggerSchedule) {
					continue
				}
				specJSON, _ := json.Marshal(tr["spec"])
				sched, err := cloud.ParseScheduleSpec(specJSON)
				if err != nil {
					t.Fatalf("%s/%s: %v", m.ID, r.Key, err)
				}
				exp, ok := want[m.ID+"/"+r.Key]
				if !ok {
					if _, ok := sched.Next(after); !ok {
						t.Fatalf("%s/%s never fires", m.ID, r.Key)
					}
					continue
				}
				seen++
				got := sched.NextTimes(len(exp), after)
				for i := range exp {
					if !got[i].Equal(exp[i]) {
						t.Fatalf("%s/%s fire %d = %s, want %s", m.ID, r.Key, i, got[i], exp[i])
					}
				}
			}
		}
	}
	if seen != len(want) {
		t.Fatalf("checked %d schedules, want %d", seen, len(want))
	}
}

type staticCaller map[string]string

func (s staticCaller) CallTool(_ context.Context, _, _, tool string, _ map[string]any) (json.RawMessage, error) {
	raw, ok := s[tool]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return json.RawMessage(raw), nil
}

func evalCheck(t *testing.T, caller showcase.ToolCaller, readOnly func(string) bool, kind string, config string, at time.Time) (run.CheckOutcome, error) {
	t.Helper()
	reg := run.NewCheckRegistry()
	if err := showcase.RegisterChecks(reg, caller, readOnly); err != nil {
		t.Fatal(err)
	}
	checker, ok := reg.Lookup(kind)
	if !ok {
		t.Fatalf("check %s not registered", kind)
	}
	return checker.RunCheck(context.Background(), run.CheckInput{
		AccountID:   acctAcme,
		Routine:     fire.Routine{ID: "r1", BotID: "b1"},
		ScheduledAt: at,
		Spec:        run.CheckSpec{Kind: kind, Config: json.RawMessage(config)},
	})
}

func TestAC6_UpcomingEventsCheckFindsExternalMeetingsInWindow(t *testing.T) {
	at := time.Date(2026, 12, 14, 14, 45, 0, 0, time.UTC)
	readOnly := func(tool string) bool { return tool == "calendar__list_events" }
	caller := staticCaller{"calendar__list_events": `{"events":[
		{"id":"in-window-external","title":"Globex","start":"2026-12-14T15:10:00Z","attendees":[{"email":"a@acme.test"},{"email":"b@globex.test"}]},
		{"id":"in-window-internal","title":"Standup","start":"2026-12-14T15:00:00Z","attendees":[{"email":"a@acme.test"}]},
		{"id":"too-late","title":"Later","start":"2026-12-14T16:00:00Z","attendees":[{"email":"b@globex.test"}]},
		{"id":"past","title":"Past","start":"2026-12-14T14:30:00Z","attendees":[{"email":"b@globex.test"}]}]}`}
	cfg := `{"tool":"calendar__list_events","lead_minutes":15,"window_minutes":15,"internal_domains":["acme.test"],"require_external":true}`
	out, err := evalCheck(t, caller, readOnly, showcase.CheckUpcomingEvents, cfg, at)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Passed || len(out.Items) != 1 || out.Items[0].Key != "event:in-window-external" {
		t.Fatalf("outcome %+v", out)
	}
	if _, err := evalCheck(t, caller, func(string) bool { return false }, showcase.CheckUpcomingEvents, cfg, at); err == nil {
		t.Fatal("check ran a tool that is not a read-only binding")
	}
	if _, err := evalCheck(t, caller, readOnly, showcase.CheckUpcomingEvents, `{"tool":"calendar__list_events","lead_minutes":15,"window_minutes":15,"extra":1}`, at); err == nil {
		t.Fatal("unknown config field accepted")
	}
}

func TestAC6_ConnectorThresholdCheckComparesAndKeysByValue(t *testing.T) {
	readOnly := func(tool string) bool { return tool == "web__fetch_page" }
	caller := staticCaller{"web__fetch_page": `{"fares":[
		{"id":"f1","route":"JFK-FCO","price_usd":742,"nonstop":true},
		{"id":"f2","route":"JFK-ATL-FCO","price_usd":610,"nonstop":false},
		{"id":"f3","route":"JFK-FCO late","price_usd":800,"nonstop":true}]}`}
	cfg := `{"tool":"web__fetch_page","items_path":"fares","key_field":"id","value_field":"price_usd","op":"lt","threshold":780,"match":{"nonstop":true},"summary_field":"route"}`
	out, err := evalCheck(t, caller, readOnly, showcase.CheckConnectorThreshold, cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !out.Passed || len(out.Items) != 1 || out.Items[0].Key != "f1@742" {
		t.Fatalf("outcome %+v", out)
	}
	minItems := strings.Replace(cfg, `"op":"lt"`, `"op":"lt","min_items":2`, 1)
	if out, _ := evalCheck(t, caller, readOnly, showcase.CheckConnectorThreshold, minItems, time.Now()); out.Passed {
		t.Fatal("min_items not enforced")
	}
	for _, bad := range []string{
		strings.Replace(cfg, `"op":"lt"`, `"op":"like"`, 1),
		strings.Replace(cfg, `"items_path":"fares"`, `"items_path":"missing"`, 1),
	} {
		if _, err := evalCheck(t, caller, readOnly, showcase.CheckConnectorThreshold, bad, time.Now()); err == nil {
			t.Fatalf("bad config accepted: %s", bad)
		}
	}
}

func catalogWithBlockedTool(t *testing.T, integrationID, toolName string) *intcatalog.Catalog {
	t.Helper()
	dir := filepath.Join(repoRoot(t), "internal", "integrations", "catalog", "manifests")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read integration manifests: %v", err)
	}
	mfs := fstest.MapFS{}
	patched := false
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if e.Name() == integrationID+".yaml" {
			lines := strings.Split(string(raw), "\n")
			inTool := false
			for i, line := range lines {
				trimmed := strings.TrimSpace(line)
				if trimmed == "- name: "+toolName {
					inTool = true
					continue
				}
				if inTool && strings.HasPrefix(trimmed, "- name: ") {
					inTool = false
				}
				if inTool && strings.HasPrefix(trimmed, "policy:") {
					lines[i] = strings.Replace(line, trimmed, "policy: block", 1)
					patched = true
					inTool = false
				}
				if strings.HasPrefix(trimmed, toolName+":") {
					lines[i] = strings.Replace(line, trimmed, toolName+": block", 1)
				}
			}
			raw = []byte(strings.Join(lines, "\n"))
		}
		mfs[e.Name()] = &fstest.MapFile{Data: raw}
	}
	if !patched {
		t.Fatalf("did not patch policy_default for %s.%s", integrationID, toolName)
	}
	cat, err := intcatalog.LoadFromFS(mfs)
	if err != nil {
		t.Fatalf("LoadFromFS with blocked tool: %v", err)
	}
	return cat
}

// TestAC2_RegressionValidatorHardening covers the Bugbot Round 1 & Opus consult
// safety invariants: delegate tools as ActionKindShare, unregistered builtins,
// duplicate rule_ids, raw CEL disjunction bot isolation, DAG side_effects and
// alias fields, multi-origin checkGated, ToolPolicyBlock rejection, template
// token injection in VarString, post-render validation, ReadOnlyTools single
// source of truth, and RenderRuleSpecs default/botID enforcement.
func TestAC2_RegressionValidatorHardening(t *testing.T) {
	ctx := context.Background()
	ic := integrationsCatalog(t)

	t.Run("delegate tools resolve as ActionKindShare (AlwaysAsks)", func(t *testing.T) {
		for _, pair := range []struct{ tpl, tool string }{
			{"builder-pr-squad", "message_bot"},
			{"work-research-pdf", "spawn_subagents"},
		} {
			m := mustParse(t, pair.tpl)
			tools, err := showcase.ResolveTools(ctx, m, ic)
			if err != nil {
				t.Fatalf("%s ResolveTools: %v", pair.tpl, err)
			}
			found := false
			for _, tb := range tools {
				if tb.Name == pair.tool {
					found = true
					if tb.Kind != ports.ActionKindShare || !tb.Kind.AlwaysAsks() {
						t.Fatalf("%s tool %s kind=%q, want share (AlwaysAsks)", pair.tpl, pair.tool, tb.Kind)
					}
				}
			}
			if !found {
				t.Fatalf("%s missing resolved tool %s", pair.tpl, pair.tool)
			}
		}
	})

	t.Run("blocked connector tool is rejected", func(t *testing.T) {
		m := mustParse(t, "founder-ops")
		blocked := catalogWithBlockedTool(t, "stripe", "create_charge")
		if _, err := showcase.ResolveTools(ctx, m, blocked); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("ResolveTools accepted blocked tool: %v", err)
		}
		if err := showcase.Validate(ctx, m, blocked); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("Validate accepted blocked tool: %v", err)
		}
	})

	t.Run("unregistered builtin tools are rejected", func(t *testing.T) {
		for _, bad := range []string{"browser_open", "browser_screenshot", "browser_extract", "credential_use", "file_read", "file_write", "web_search", "web_fetch"} {
			m := mustParse(t, "home-finances")
			m.Tools = append(m.Tools, showcase.ToolRef{Builtin: bad, Purpose: "x"})
			if err := showcase.Validate(ctx, m, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
				t.Errorf("Validate accepted unregistered builtin %q: %v", bad, err)
			}
		}
	})

	t.Run("duplicate manifest rule_id is rejected", func(t *testing.T) {
		m := mustParse(t, "builder-pr-squad")
		m.PolicyRules[1].RuleID = m.PolicyRules[0].RuleID
		if err := showcase.Validate(ctx, m, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("Validate accepted duplicate rule_id: %v", err)
		}
	})

	t.Run("unparenthesized CEL disjunction escaping bot scope is rejected", func(t *testing.T) {
		m := mustParse(t, "builder-pr-squad")
		m.PolicyRules[0].WhenCEL = `action.bot == "{{bot.id}}" && action.tool == "github__merge_pull_request" || action.tool == "github__create_release"`
		if err := showcase.Validate(ctx, m, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("Validate accepted bot-scope-escaping disjunction: %v", err)
		}
	})

	t.Run("origin-restricted policy rule fails full-mode gating check", func(t *testing.T) {
		m := mustParse(t, "builder-pr-squad")
		m.PolicyRules[0].WhenCEL = `action.bot == "{{bot.id}}" && action.origin == "routine" && (action.tool == "github__merge_pull_request" || action.tool == "github__create_release" || action.tool == "github__create_commit")`
		if err := showcase.Validate(ctx, m, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("Validate accepted origin-restricted gating rule: %v", err)
		}
	})

	t.Run("DAG side_effects aliases, unknown kinds, read_only lies and compiler tools rejected", func(t *testing.T) {
		badCases := []struct {
			name   string
			id     string
			mutate func(*showcase.Manifest)
		}{
			{"side_effects array weaker kind", "work-sales-dossier", func(m *showcase.Manifest) {
				m.Routines[0].Steps[0].ToolOrPrompt["side_effects"] = []any{
					map[string]any{"tool": "mail__send_message", "kind": "change"},
				}
			}},
			{"tool_name alias with weaker kind", "work-sales-dossier", func(m *showcase.Manifest) {
				m.Routines[0].Steps[0].ToolOrPrompt = map[string]any{"tool_name": "mail__send_message", "kind": "change"}
			}},
			{"action_kind invalid", "work-sales-dossier", func(m *showcase.Manifest) {
				m.Routines[0].Steps[0].ToolOrPrompt = map[string]any{"tool": "mail__send_message", "action_kind": "teleport"}
			}},
			{"read_only true on mutating tool", "work-sales-dossier", func(m *showcase.Manifest) {
				m.Routines[0].Steps[len(m.Routines[0].Steps)-1].ToolOrPrompt["read_only"] = true
			}},
			{"always-ask kind mismatch (pay marked as share)", "founder-ops", func(m *showcase.Manifest) {
				m.Routines[0].Steps[0].ToolOrPrompt = map[string]any{"tool": "stripe__create_charge", "kind": "share"}
			}},
			{"compiler step carrying a tool", "home-morning", func(m *showcase.Manifest) {
				for i, s := range m.Routines[0].Steps {
					if s.StepKey == "compile" {
						m.Routines[0].Steps[i].ToolOrPrompt["kind"] = "compiler"
						m.Routines[0].Steps[i].ToolOrPrompt["tool"] = "mail__send_message"
					}
				}
			}},
			{"unknown tool_or_prompt key", "home-morning", func(m *showcase.Manifest) {
				m.Routines[0].Steps[0].ToolOrPrompt["surprise"] = true
			}},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				m := mustParse(t, tc.id)
				tc.mutate(&m)
				if err := showcase.Validate(ctx, m, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
					t.Fatalf("Validate accepted %s: %v", tc.name, err)
				}
			})
		}
	})

	t.Run("builtin read_file rejected in pre-AI check via ReadOnlyTools", func(t *testing.T) {
		m := mustParse(t, "home-finances")
		tools, err := showcase.ResolveTools(ctx, m, ic)
		if err != nil {
			t.Fatal(err)
		}
		isRO := showcase.ReadOnlyTools(tools)
		if isRO("read_file") {
			t.Fatal("ReadOnlyTools allowed builtin read_file in pre-AI checks")
		}
		morningTools, err := showcase.ResolveTools(ctx, mustParse(t, "home-morning"), ic)
		if err != nil {
			t.Fatal(err)
		}
		if !showcase.ReadOnlyTools(morningTools)("mail__search_messages") {
			t.Fatal("ReadOnlyTools rejected read-only connector tool mail__search_messages")
		}
		m.Routines[0].Triggers[0].Spec["checks"] = []any{
			map[string]any{"kind": showcase.CheckConnectorThreshold, "config": map[string]any{
				"tool": "read_file", "items_path": "items", "key_field": "id", "value_field": "n", "op": "gt", "threshold": 1,
			}},
		}
		if err := showcase.Validate(ctx, m, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("Validate accepted builtin read_file in pre-AI check: %v", err)
		}
	})

	t.Run("template delimiters in string override and bad timezone fail Render", func(t *testing.T) {
		m := mustParse(t, "home-morning")
		if _, err := showcase.Render(ctx, m, map[string]any{"timezone": "{{bots.helper.id}}"}, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("Render accepted {{ token in string override: %v", err)
		}
		if _, err := showcase.Render(ctx, m, map[string]any{"timezone": "Not/A_Real_Zone"}, ic); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("Render accepted invalid timezone override: %v", err)
		}
	})

	t.Run("RenderRuleSpecs merges defaults, wraps bot isolation, and rejects missing bot IDs", func(t *testing.T) {
		m := mustParse(t, "work-expenses")
		if _, err := showcase.RenderRuleSpecs(m, map[string]string{}, nil); !errors.Is(err, showcase.ErrInvalidManifest) {
			t.Fatalf("RenderRuleSpecs accepted missing botID: %v", err)
		}
		specs, err := showcase.RenderRuleSpecs(m, map[string]string{"clerk": "01J0SHWCASEB0T000000000001"}, nil)
		if err != nil {
			t.Fatalf("RenderRuleSpecs with nil overrides: %v", err)
		}
		if len(specs) == 0 || !strings.HasPrefix(specs[0].When, `action.bot == "01J0SHWCASEB0T000000000001" && (`) {
			t.Fatalf("RenderRuleSpecs did not wrap bot isolation: %+v", specs)
		}
		if strings.Contains(specs[0].When, "{{") {
			t.Fatalf("RenderRuleSpecs left unresolved vars with nil overrides: %s", specs[0].When)
		}
	})
}

type richFakeAPI struct {
	fakeAPI
	preflightStatus int
	preflightCalled bool
	activated       []struct{ botID, mode, key string }
	activateStatus  int
	policyStatus    int
	policyResp      string
	storedRules     []showcase.StoredPolicyRule
}

func (r *richFakeAPI) PreflightPolicyAdmin(_ context.Context, key string) (int, []byte, error) {
	r.preflightCalled = true
	r.keys = append(r.keys, key)
	if r.preflightStatus != 0 {
		return r.preflightStatus, []byte(`{"code":"forbidden"}`), nil
	}
	return 200, []byte(`{"decision":"allow"}`), nil
}

func (r *richFakeAPI) UpdateBot(_ context.Context, botID string, body []byte, key string) (int, []byte, error) {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	mode, _ := m["approval_mode"].(string)
	r.activated = append(r.activated, struct{ botID, mode, key string }{botID, mode, key})
	if r.activateStatus != 0 {
		return r.activateStatus, []byte(`{"code":"error"}`), nil
	}
	return 200, []byte(`{"id":"` + botID + `"}`), nil
}

func (r *richFakeAPI) ListOrgPolicyRules(_ context.Context) ([]showcase.StoredPolicyRule, error) {
	return r.storedRules, nil
}

func (r *richFakeAPI) Do(ctx context.Context, step showcase.PlanStep, body []byte, key string) (int, []byte, error) {
	if step.Operation == showcase.OpPutPolicyRules && r.policyStatus != 0 {
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		r.steps = append(r.steps, step)
		r.bodies = append(r.bodies, decoded)
		r.keys = append(r.keys, key)
		resp := r.policyResp
		if resp == "" {
			resp = `{"code":"conflict"}`
		}
		return r.policyStatus, []byte(resp), nil
	}
	return r.fakeAPI.Do(ctx, step, body, key)
}

// TestAC1_RegressionExecutorSafetyOrderAndResume verifies D-077 preflight,
// two-phase bot activation, Idempotency-Key validation, ruleID deduplication,
// and 409 resume verification.
func TestAC1_RegressionExecutorSafetyOrderAndResume(t *testing.T) {
	ctx := context.Background()
	m := mustParse(t, "builder-pr-squad")
	plan, err := showcase.Render(ctx, m, nil, integrationsCatalog(t))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("preflight 403 aborts before creating any resources", func(t *testing.T) {
		api := &richFakeAPI{preflightStatus: 403}
		exec, err := showcase.NewExecutor(api, "preflight-deny")
		if err != nil {
			t.Fatal(err)
		}
		res, err := exec.Apply(ctx, plan)
		var apiErr *showcase.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != 403 || apiErr.Step != "policy_preflight" {
			t.Fatalf("got err=%v, want 403 policy_preflight", err)
		}
		if !api.preflightCalled || len(api.steps) != 0 || len(res.Bots) != 0 || len(res.Routines) != 0 {
			t.Fatalf("expected zero mutation steps after preflight failure: steps=%d res=%+v", len(api.steps), res)
		}
	})

	t.Run("putPolicyRules failure leaves full bots in ask mode and creates no routines", func(t *testing.T) {
		api := &richFakeAPI{policyStatus: 500}
		exec, _ := showcase.NewExecutor(api, "policy-fail")
		res, err := exec.Apply(ctx, plan)
		if err == nil {
			t.Fatal("expected putPolicyRules failure")
		}
		if len(res.Bots) != 3 || res.ChannelID != "" || len(res.Routines) != 0 {
			t.Fatalf("unexpected partial state: %+v", res)
		}
		if len(api.activated) != 0 {
			t.Fatalf("bots activated despite failed putPolicyRules: %+v", api.activated)
		}
		for i := 0; i < 3; i++ {
			botObj := api.bodies[i]["bot"].(map[string]any)
			if botObj["approval_mode"] != "ask" {
				t.Fatalf("bot %d imported with mode %v, want temporary ask", i, botObj["approval_mode"])
			}
		}
	})

	t.Run("two-phase activation upgrades full bots right after putPolicyRules", func(t *testing.T) {
		api := &richFakeAPI{}
		exec, _ := showcase.NewExecutor(api, "two-phase-ok")
		res, err := exec.Apply(ctx, plan)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if len(api.activated) != 3 {
			t.Fatalf("activated=%d, want 3 full-mode bots", len(api.activated))
		}
		for _, a := range api.activated {
			if a.mode != "full" || !strings.HasSuffix(a.key, ":activate") {
				t.Fatalf("unexpected activation %+v", a)
			}
		}
		if len(res.Routines) != 1 || res.ChannelID == "" {
			t.Fatalf("result incomplete: %+v", res)
		}
	})

	t.Run("ruleIDs deduplicates overlapping items, rules, and rule_id fields", func(t *testing.T) {
		api := &richFakeAPI{
			policyStatus: 200,
			policyResp:   `{"rule_id":"r1","items":[{"rule_id":"r1"},{"rule_id":"r2"}],"rules":[{"rule_id":"r2"},{"rule_id":"r3"}]}`,
		}
		exec, _ := showcase.NewExecutor(api, "dedup-rules")
		res, err := exec.Apply(ctx, plan)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if !slices.Equal(res.PolicyRules, []string{"r1", "r2", "r3"}) {
			t.Fatalf("PolicyRules=%v, want [r1 r2 r3]", res.PolicyRules)
		}
	})

	t.Run("409 on putPolicyRules resumes iff stored rules match identically", func(t *testing.T) {
		// First capture the exact rendered rules from a normal run.
		probe := &richFakeAPI{}
		probeExec, _ := showcase.NewExecutor(probe, "probe-1")
		if _, err := probeExec.Apply(ctx, plan); err != nil {
			t.Fatal(err)
		}
		var stored []showcase.StoredPolicyRule
		for _, raw := range probe.bodies[3]["rules"].([]any) {
			rm := raw.(map[string]any)
			granted, _ := rm["granted_on_kind_card"].(bool)
			stored = append(stored, showcase.StoredPolicyRule{
				Scope:             rm["scope"].(string),
				RuleID:            rm["rule_id"].(string),
				WhenCEL:           rm["when_cel"].(string),
				Then:              rm["then"].(string),
				Reason:            rm["reason"].(string),
				GrantedOnKindCard: granted,
			})
		}

		// Identical rules -> 409 treated as idempotent success.
		same := &richFakeAPI{policyStatus: 409, storedRules: stored}
		execSame, _ := showcase.NewExecutor(same, "resume-ok")
		res, err := execSame.Apply(ctx, plan)
		if err != nil {
			t.Fatalf("identical 409 resume failed: %v", err)
		}
		if len(res.PolicyRules) != len(stored) {
			t.Fatalf("resumed rules=%v, want %d", res.PolicyRules, len(stored))
		}

		// Drifted rule -> 409 fails closed.
		drifted := slices.Clone(stored)
		drifted[0].Then = "allow"
		diff := &richFakeAPI{policyStatus: 409, storedRules: drifted}
		execDiff, _ := showcase.NewExecutor(diff, "resume-drift")
		if _, err := execDiff.Apply(ctx, plan); err == nil {
			t.Fatal("drifted 409 resume was accepted")
		}
	})

	t.Run("idempotency scope validation rejects invalid chars and overlong composed keys", func(t *testing.T) {
		for _, bad := range []string{"", "has space", "bad\nkey", "café", strings.Repeat("a", 129)} {
			if _, err := showcase.NewExecutor(&fakeAPI{}, bad); !errors.Is(err, ports.ErrInvalidInput) {
				t.Errorf("NewExecutor accepted bad scope %q: %v", bad, err)
			}
		}
		overlong := strings.Repeat("x", 110)
		if err := showcase.ValidateScope(overlong, plan); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("ValidateScope accepted overlong composed key: %v", err)
		}
		api := &fakeAPI{}
		exec, err := showcase.NewExecutor(api, overlong)
		if err != nil {
			t.Fatalf("NewExecutor(%d chars) unexpectedly rejected base scope: %v", len(overlong), err)
		}
		if _, err := exec.Apply(ctx, plan); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Apply accepted overlong composed key: %v", err)
		}
		if len(api.steps) != 0 {
			t.Fatalf("Apply sent %d calls despite invalid composed key", len(api.steps))
		}
	})
}
