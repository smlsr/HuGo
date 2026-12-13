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
	"time"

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
// bots first, then the channel, routines and the policy rules, with each step's
// authorization and every `{{vars.*}}` resolved.
func TestAC1_PlanRendersEveryCreationStepInOrder(t *testing.T) {
	ctx := context.Background()
	ic := integrationsCatalog(t)
	order := map[showcase.Operation]int{showcase.OpImportBot: 0, showcase.OpCreateChannel: 1, showcase.OpCreateRoutine: 2, showcase.OpPutPolicyRules: 3}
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
	if api.bodies[3]["lead_bot_id"] != res.Bots["lead"] {
		t.Fatalf("channel lead %v, want %s", api.bodies[3]["lead_bot_id"], res.Bots["lead"])
	}
	if api.steps[4].PathParams["botId"] != res.Bots["lead"] {
		t.Fatalf("routine created on %q, want lead %s", api.steps[4].PathParams["botId"], res.Bots["lead"])
	}
	for _, id := range res.PolicyRules {
		if !strings.HasPrefix(id, "showcase.builder-pr-squad.") {
			t.Fatalf("rule id %q", id)
		}
	}
	rules, _ := json.Marshal(api.bodies[5])
	for _, id := range res.Bots {
		if !strings.Contains(string(rules), `action.bot == \"`+id+`\"`) {
			t.Fatalf("rules not scoped to created bot %s: %s", id, rules)
		}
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
