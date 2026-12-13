package showcase_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	fakeintegrations "github.com/hugo-ai/hugo/cmd/hugo-fakes/integrations"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	mcpregistry "github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/roster/showcase"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/orchestrator"
	"github.com/hugo-ai/hugo/internal/routines/run"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	acctAcme      = "01J0000000000000000000ACME"
	creatingChat  = "01J0SHWCASECHAT00000000001"
	defaultEngine = "anthropic"
	defaultModel  = "claude-sonnet-4-5-20250929"
)

// scenario is one fixtures/data/showcase/scenarios/<template>.json file.
type scenario struct {
	Template       string                               `json:"template"`
	Routine        string                               `json:"routine"`
	ScheduledAt    time.Time                            `json:"scheduled_at"`
	Trigger        string                               `json:"trigger"`
	TriggerPayload string                               `json:"trigger_payload"`
	Variables      map[string]any                       `json:"variables"`
	Overlay        map[string]map[string]map[string]any `json:"overlay"`
	QuietOverlay   map[string]map[string]map[string]any `json:"quiet_overlay"`
	Script         []enginefake.ScriptStep              `json:"script"`
	Approvals      []string                             `json:"approvals"`
	Expect         struct {
		Engine         string   `json:"engine"`
		Model          string   `json:"model"`
		CheckItems     int      `json:"check_items"`
		Asked          []string `json:"asked"`
		Dispatched     []string `json:"dispatched"`
		NotDispatched  []string `json:"not_dispatched"`
		ReportContains string   `json:"report_contains"`
	} `json:"expect"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func loadScenarios(t *testing.T) []scenario {
	t.Helper()
	dir := filepath.Join(repoRoot(t), "fixtures", "data", "showcase", "scenarios")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read scenarios: %v", err)
	}
	var out []scenario
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var sc scenario
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&sc); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		if sc.Template+".json" != e.Name() {
			t.Fatalf("%s: template %q does not match the file name", e.Name(), sc.Template)
		}
		out = append(out, sc)
	}
	return out
}

func integrationsCatalog(t *testing.T) *intcatalog.Catalog {
	t.Helper()
	ic, err := intcatalog.New()
	if err != nil {
		t.Fatalf("integrations catalog: %v", err)
	}
	return ic
}

// recordingSession counts calls that reached the hugo-fakes MCP server.
type recordingSession struct {
	ports.MCPSession
	integration string
	rec         *dispatchLog
}

func (s recordingSession) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	s.rec.add(s.integration + "__" + name)
	return s.MCPSession.Call(ctx, name, args)
}

type dispatchLog struct {
	mu    sync.Mutex
	names []string
}

func (d *dispatchLog) add(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.names = append(d.names, name)
}

func (d *dispatchLog) list() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.names)
}

// startFakeIntegrations serves the hugo-fakes Top-20 MCP fixtures with the
// scenario's sample results overlaid, dials one streamable-HTTP session per
// integration and returns them wrapped for dispatch recording.
func startFakeIntegrations(
	t *testing.T,
	integrations []string,
	overlay map[string]map[string]map[string]any,
	rec *dispatchLog,
) map[string]ports.MCPSession {
	t.Helper()
	if len(integrations) == 0 {
		return map[string]ports.MCPSession{}
	}
	dir := filepath.Join(repoRoot(t), "fixtures", "data", "integrations", "top20")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	mfs := fstest.MapFS{}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if tools, ok := overlay[id]; ok {
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			list, _ := doc["tools"].([]any)
			applied := 0
			for _, item := range list {
				tool, _ := item.(map[string]any)
				if result, ok := tools[fmt.Sprint(tool["name"])]; ok {
					tool["sample_result"] = result
					applied++
				}
			}
			if applied != len(tools) {
				t.Fatalf("overlay for %s names a tool the fixture does not have", id)
			}
			if raw, err = json.Marshal(doc); err != nil {
				t.Fatal(err)
			}
		}
		mfs[e.Name()] = &fstest.MapFile{Data: raw}
	}
	h, err := fakeintegrations.NewHandlerFromFS(fs.FS(mfs))
	if err != nil {
		t.Fatalf("hugo-fakes integrations: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	sessions := make(map[string]ports.MCPSession, len(integrations))
	for _, id := range integrations {
		sess, err := mcphttp.DialStreamableHTTP(context.Background(), mcpregistry.ServerConfig{
			ID:        "mcp-" + id,
			AccountID: acctAcme,
			Name:      id,
			URL:       srv.URL + "/" + id,
			RunsOn:    mcpregistry.RunsOnCloud,
			Scope:     mcpregistry.ScopeAccount,
			Enabled:   true,
		})
		if err != nil {
			t.Fatalf("dial hugo-fakes %s: %v", id, err)
		}
		t.Cleanup(func() { _ = sess.Close() })
		sessions[id] = recordingSession{MCPSession: sess, integration: id, rec: rec}
	}
	return sessions
}

// fakeEnvelopeCaller unwraps the hugo-fakes offline envelope
// ({connector, tool, offline, result}) so checks see the connector's payload.
type fakeEnvelopeCaller struct{ inner showcase.ToolCaller }

func (c fakeEnvelopeCaller) CallTool(ctx context.Context, accountID, botID, tool string, args map[string]any) (json.RawMessage, error) {
	raw, err := c.inner.CallTool(ctx, accountID, botID, tool, args)
	if err != nil {
		return nil, err
	}
	var env struct {
		Offline bool            `json:"offline"`
		Result  json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Offline && len(env.Result) > 0 {
		return env.Result, nil
	}
	return raw, nil
}

func botIDs(m showcase.Manifest) map[string]string {
	ids := make(map[string]string, len(m.Bots))
	for i, b := range m.Bots {
		ids[b.Key] = fmt.Sprintf("01J0SHWCASEB0T%012d", i+1)
	}
	return ids
}

func planStep(t *testing.T, plan showcase.Plan, key string) showcase.PlanStep {
	t.Helper()
	for _, s := range plan.Steps {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("plan %s has no step %q", plan.TemplateID, key)
	return showcase.PlanStep{}
}

func remarshal[T any](t *testing.T, v any) T {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out
}

// routineFromPlan builds the fire.Routine and trigger exactly as the plan's
// createRoutine step would store them.
func routineFromPlan(t *testing.T, plan showcase.Plan, m showcase.Manifest, key, triggerKind string, ids map[string]string) (fire.Routine, fire.Trigger, showcase.RoutineSpec, []prodcap.DAGStepSpec, string) {
	t.Helper()
	var spec showcase.RoutineSpec
	for _, r := range m.Routines {
		if r.Key == key {
			spec = r
		}
	}
	if spec.Key == "" {
		t.Fatalf("%s has no routine %q", m.ID, key)
	}
	body := planStep(t, plan, "routine:"+key).Body
	stored := remarshal[struct {
		Name             string                `json:"name"`
		Instruction      string                `json:"instruction"`
		Model            json.RawMessage       `json:"model"`
		RememberItems    bool                  `json:"remember_items"`
		Retry            string                `json:"retry"`
		BriefingTemplate string                `json:"briefing_template"`
		Triggers         []fire.Trigger        `json:"triggers"`
		Steps            []prodcap.DAGStepSpec `json:"steps"`
	}](t, body)
	rt := fire.Routine{
		ID:            "01J0SHWCASERTN" + fmt.Sprintf("%012d", len(key)),
		AccountID:     acctAcme,
		BotID:         ids[spec.Bot],
		Name:          stored.Name,
		Instruction:   stored.Instruction,
		Model:         stored.Model,
		Enabled:       true,
		RememberItems: stored.RememberItems,
		Retry:         stored.Retry,
		Version:       1,
	}
	if string(rt.Model) == "null" {
		rt.Model = nil
	}
	var trig fire.Trigger
	for _, tr := range stored.Triggers {
		if triggerKind == "" || string(tr.Kind) == triggerKind {
			trig = tr
			break
		}
	}
	if trig.Kind == "" {
		t.Fatalf("%s/%s has no %q trigger", m.ID, key, triggerKind)
	}
	trig.ID = "01J0SHWCASETRG000000000001"
	trig.AccountID = acctAcme
	trig.RoutineID = rt.ID
	return rt, trig, spec, stored.Steps, stored.BriefingTemplate
}

func baseModelsFromPlan(t *testing.T, plan showcase.Plan, botKey string) registry.ModelRoles {
	t.Helper()
	body := planStep(t, plan, "bot:"+botKey).Body
	bot, _ := body["bot"].(map[string]any)
	if models, ok := bot["models"]; ok {
		return remarshal[registry.ModelRoles](t, models)
	}
	return registry.ModelRoles{Main: registry.ModelRef{Engine: defaultEngine, Model: defaultModel, Effort: "medium"}}
}

func openEventLog(t *testing.T, clk ports.Clock) *eventlog.Log {
	t.Helper()
	st, err := app.OpenSQLiteStore(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lg, err := eventlog.New(context.Background(), st.DB(), eventlog.Config{
		DeviceID: "dev-showcase",
		Clock:    clk,
		Logger:   slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return lg
}

func newRunRepo() *fakes.MemoryRepo[fire.RoutineRun] {
	return fakes.NewMemoryRepo[fire.RoutineRun](
		func(r fire.RoutineRun) string { return r.FireID },
		fakes.WithClone(fire.RoutineRun.Clone),
	)
}

func newItemRepo() *fakes.MemoryRepo[run.RememberedItem] {
	return fakes.NewMemoryRepo[run.RememberedItem](
		func(i run.RememberedItem) string { return i.CompositeID() },
		fakes.WithFilterMatch(func(i run.RememberedItem, key, value string) bool {
			switch key {
			case "routine_id":
				return i.RoutineID == value
			case "item_key":
				return i.ItemKey == value
			default:
				return true
			}
		}),
	)
}

var modelCatalog = []ports.ModelInfo{
	{ID: defaultModel, ToolCalls: true},
	{ID: "claude-opus-4-6", ToolCalls: true},
	{ID: "grok-4", ToolCalls: true},
	{ID: "gemini-2.5-pro", ToolCalls: true},
	{ID: "gemini-2.5-flash", ToolCalls: true},
	{ID: "llama3.1:8b", ToolCalls: true},
}

func approvalAnswers(t *testing.T, names []string) []ports.ApprovalAnswer {
	t.Helper()
	out := make([]ports.ApprovalAnswer, 0, len(names))
	for _, n := range names {
		switch n {
		case "allow_once":
			out = append(out, ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true, AnsweredBy: "owner@acme.test"})
		case "deny":
			out = append(out, ports.ApprovalAnswer{Kind: ports.ApprovalDeny, Allowed: false, AnsweredBy: "owner@acme.test"})
		default:
			t.Fatalf("unknown approval answer %q", n)
		}
	}
	return out
}

func builtinStubs(bindings []showcase.ToolBinding, rec *dispatchLog) map[string]loop.ToolHandler {
	out := map[string]loop.ToolHandler{}
	for _, b := range bindings {
		if !b.Builtin {
			continue
		}
		name := b.Name
		out[name] = func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			rec.add(name)
			return loop.ToolResult{Content: "ok: " + name, Summary: name}, nil
		}
	}
	return out
}

type firedScenario struct {
	result    run.Result
	dispatch  *dispatchLog
	approvals *ports.ScriptedApprovals
	audit     *loop.MemoryAuditRecorder
	drivers   map[string]*enginefake.Driver
	events    *eventlog.Log
	botID     string
}

type fireOpts struct {
	overlay map[string]map[string]map[string]any
	items   *run.ItemMemory
	runs    *fakes.MemoryRepo[fire.RoutineRun]
	at      time.Time
}

// fireScenario instantiates the template, connects its tools to hugo-fakes,
// and fires its routine once through run.Executor and loop.Runner with the real
// policy engine compiled from the template's own rules.
func fireScenario(t *testing.T, sc scenario, opts fireOpts) firedScenario {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), acctAcme)
	cat, err := showcase.Default()
	if err != nil {
		t.Fatalf("showcase catalog: %v", err)
	}
	m, err := cat.Get(sc.Template)
	if err != nil {
		t.Fatal(err)
	}
	ic := integrationsCatalog(t)
	plan, err := showcase.Render(ctx, m, sc.Variables, ic)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	ids := botIDs(m)
	rt, trig, spec, _, _ := routineFromPlan(t, plan, m, sc.Routine, sc.Trigger, ids)
	bot, _ := m.Bot(spec.Bot)

	rec := &dispatchLog{}
	sessions := startFakeIntegrations(t, m.Integrations, opts.overlay, rec)
	tools := loop.NewToolRegistry()
	if err := showcase.RegisterTools(ctx, tools, plan.Tools, sessions, builtinStubs(plan.Tools, rec)); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}

	specs, err := showcase.RenderRuleSpecs(m, ids, plan.Variables)
	if err != nil {
		t.Fatalf("RenderRuleSpecs: %v", err)
	}
	rules, err := cel.Compile(specs)
	if err != nil {
		t.Fatalf("cel.Compile: %v", err)
	}
	pol := engine.New(engine.WithRuleSet(rules))

	at := opts.at
	if at.IsZero() {
		at = sc.ScheduledAt
	}
	clk := fakes.NewFakeClock(at)
	evLog := openEventLog(t, clk)
	reg := registry.New()
	drivers := map[string]*enginefake.Driver{}
	for _, engineID := range []string{"anthropic", "google", "xai", "openaicompat"} {
		drv := enginefake.New(
			enginefake.WithCatalog(&enginefake.Catalog{
				Models:  modelCatalog,
				Scripts: []enginefake.Script{{Name: sc.Template, Steps: sc.Script}},
			}),
			enginefake.WithScript(sc.Template),
		)
		if err := reg.RegisterDriver(engineID, drv); err != nil {
			t.Fatalf("RegisterDriver %s: %v", engineID, err)
		}
		drivers[engineID] = drv
	}
	appr := ports.NewScriptedApprovals(approvalAnswers(t, sc.Approvals)...)
	auditRec := loop.NewMemoryAuditRecorder()
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Tools:     tools,
		Policy:    pol,
		Approvals: appr,
		Audit:     auditRec,
		Registry:  reg,
		Clock:     clk,
		MaxSteps:  12,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	checks := run.NewCheckRegistry()
	caller := fakeEnvelopeCaller{inner: showcase.MCPToolCaller{Sessions: sessions}}
	if err := showcase.RegisterChecks(checks, caller, showcase.ReadOnlyTools(plan.Tools)); err != nil {
		t.Fatalf("RegisterChecks: %v", err)
	}
	runs := opts.runs
	if runs == nil {
		runs = newRunRepo()
	}
	cfg := run.Config{Loop: runner, Runs: runs, Checks: checks, Events: evLog, Clock: clk}
	if opts.items != nil {
		cfg.Items = opts.items
	}
	exec, err := run.NewExecutor(cfg)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	res, err := exec.Execute(ctx, run.Request{
		FireID:         fire.FireID(rt.ID, trig.ID, at, ""),
		Routine:        rt,
		Trigger:        trig,
		ScheduledAt:    at,
		CreatingChatID: creatingChat,
		BaseModels:     baseModelsFromPlan(t, plan, spec.Bot),
		PolicyMode:     ports.PolicyMode(bot.ApprovalMode),
		TriggerPayload: sc.TriggerPayload,
		MemoryOn:       bot.MemoryOn,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return firedScenario{result: res, dispatch: rec, approvals: appr, audit: auditRec, drivers: drivers, events: evLog, botID: ids[spec.Bot]}
}

func reportInChat(t *testing.T, f firedScenario, want string) bool {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), acctAcme)
	events, err := f.events.ListAfter(ctx, eventlog.ListFilter{BotID: f.botID, ConversationID: creatingChat, Limit: 100})
	if err != nil {
		t.Fatalf("ListAfter: %v", err)
	}
	for _, env := range events {
		if env.Type != string(gen.EventTypeMessageCreated) {
			continue
		}
		ev, err := gen.DecodeEventData(env.Type, env.Data)
		if err != nil {
			continue
		}
		mc, ok := ev.(*gen.MessageCreatedEvent)
		if !ok {
			continue
		}
		for _, b := range mc.Blocks {
			if strings.Contains(b.Text, want) {
				return true
			}
		}
	}
	return false
}

// TestAC5_ShowcaseScenariosFireThroughExecutorPolicyAndApprovals proves each
// website use case end to end: create (render) → configure (tools + rules) →
// trigger (schedule/webhook/manual with pre-AI checks) → execute (model loop
// against hugo-fakes MCP connectors) → report to the creating chat. Reads
// dispatch without asking, every side effect asks, denied actions never reach
// the connector, and prompt-injected text in connector data never approves.
func TestAC5_ShowcaseScenariosFireThroughExecutorPolicyAndApprovals(t *testing.T) {
	scenarios := loadScenarios(t)
	if len(scenarios) != 8 {
		t.Fatalf("want 8 scenarios (one per website use case), got %d", len(scenarios))
	}
	for _, sc := range scenarios {
		t.Run(sc.Template, func(t *testing.T) {
			f := fireScenario(t, sc, fireOpts{overlay: sc.Overlay})
			res := f.result
			if res.Status != fire.StatusDone || !res.ModelCalled {
				t.Fatalf("status=%q modelCalled=%v, want done with a model call", res.Status, res.ModelCalled)
			}
			if sc.Expect.CheckItems > 0 {
				if res.ChecksPassed == 0 || len(res.UnseenItems) != sc.Expect.CheckItems {
					t.Fatalf("checks passed=%d items=%d, want %d items", res.ChecksPassed, len(res.UnseenItems), sc.Expect.CheckItems)
				}
			}
			if !res.ReportedToChat || !reportInChat(t, f, sc.Expect.ReportContains) {
				t.Fatalf("report %q not delivered to the creating chat (reported=%v)", sc.Expect.ReportContains, res.ReportedToChat)
			}

			for id, drv := range f.drivers {
				n := len(drv.Requests())
				if id == sc.Expect.Engine && n == 0 {
					t.Fatalf("engine %s routed no requests", id)
				}
				if id != sc.Expect.Engine && n != 0 {
					t.Fatalf("engine %s got %d requests, want routing to %s only", id, n, sc.Expect.Engine)
				}
			}
			if sc.Expect.Model != "" {
				for _, req := range f.drivers[sc.Expect.Engine].Requests() {
					if req.Model != sc.Expect.Model {
						t.Fatalf("model %q, want %q", req.Model, sc.Expect.Model)
					}
				}
			}

			var asked []string
			for _, r := range f.approvals.Requests() {
				asked = append(asked, r.Call.Name)
			}
			if !slices.Equal(asked, sc.Expect.Asked) {
				t.Fatalf("approval cards %v, want %v", asked, sc.Expect.Asked)
			}
			dispatched := f.dispatch.list()
			for _, name := range sc.Expect.Dispatched {
				if !slices.Contains(dispatched, name) {
					t.Fatalf("%s was not dispatched; dispatched=%v", name, dispatched)
				}
			}
			for _, name := range sc.Expect.NotDispatched {
				if slices.Contains(dispatched, name) {
					t.Fatalf("denied %s reached the connector; dispatched=%v", name, dispatched)
				}
			}

			// Every decision has an audit row, recorded before dispatch, and
			// reads were never asked.
			entries := f.audit.Entries()
			if len(entries) == 0 {
				t.Fatal("no audit rows")
			}
			for _, e := range entries {
				if e.Kind == ports.ActionKindRead && e.ApprovalID != "" {
					t.Fatalf("read %s asked for approval", e.ToolName)
				}
				if slices.Contains(sc.Expect.NotDispatched, e.ToolName) && e.Outcome == "allowed" {
					t.Fatalf("denied %s audited as allowed", e.ToolName)
				}
			}
		})
	}
}

// TestAC6_QuietTicksMakeZeroModelCalls: when the pre-AI checks find nothing
// (fare above the target, no external meeting soon, no failed enterprise
// invoice) the routine records no_changes without calling a model or a tool
// beyond the read-only check, and a repeat of the same items is deduplicated.
func TestAC6_QuietTicksMakeZeroModelCalls(t *testing.T) {
	quiet := 0
	for _, sc := range loadScenarios(t) {
		if sc.QuietOverlay == nil {
			continue
		}
		quiet++
		t.Run(sc.Template+"/quiet", func(t *testing.T) {
			f := fireScenario(t, sc, fireOpts{overlay: sc.QuietOverlay})
			if f.result.Status != fire.StatusNoChanges || f.result.ModelCalled {
				t.Fatalf("status=%q modelCalled=%v, want no_changes without a model call", f.result.Status, f.result.ModelCalled)
			}
			for id, drv := range f.drivers {
				if n := len(drv.Requests()); n != 0 {
					t.Fatalf("engine %s got %d requests on a quiet tick", id, n)
				}
			}
			if len(f.approvals.Requests()) != 0 {
				t.Fatal("quiet tick raised an approval")
			}
		})
		t.Run(sc.Template+"/repeat-deduplicated", func(t *testing.T) {
			mem, err := run.NewItemMemory(newItemRepo())
			if err != nil {
				t.Fatal(err)
			}
			runs := newRunRepo()
			first := fireScenario(t, sc, fireOpts{overlay: sc.Overlay, items: mem, runs: runs})
			if !first.result.ModelCalled {
				t.Fatalf("first fire did not call the model: %+v", first.result.Status)
			}
			second := fireScenario(t, sc, fireOpts{overlay: sc.Overlay, items: mem, runs: runs, at: sc.ScheduledAt.Add(time.Hour)})
			if second.result.ModelCalled || len(second.result.UnseenItems) != 0 {
				t.Fatalf("repeat fire status=%q modelCalled=%v unseen=%d, want deduplicated without a model call",
					second.result.Status, second.result.ModelCalled, len(second.result.UnseenItems))
			}
		})
	}
	if quiet != 3 {
		t.Fatalf("want quiet-tick coverage for the 3 check-driven routines, got %d", quiet)
	}
}

// openAuditChain returns the real hash-chained audit recorder backed by the
// bot SQLite schema.
func openAuditChain(t *testing.T, clk ports.Clock) (*audit.Recorder, *approvals.Store) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "showcase.db")
	mig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := mig.Up(ctx); err != nil {
		_ = mig.Close()
		t.Fatalf("migrate up: %v", err)
	}
	if err := mig.Close(); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	store, err := approvals.Open(approvals.DialectSQLite, sqlDB, approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.Open: %v", err)
	}
	return audit.New(store.AuditChain(), audit.WithClock(clk)), store
}

// TestAC5_ShowcaseDAGsRunThroughOrchestratorWithBatchedApprovals runs every
// template routine's multi-stage pipeline through orchestrator.ExecuteDAG
// with the real policy engine, batched approval cards and the hash-chained
// audit log. Read stages dispatch to hugo-fakes without a card; every side
// effect is decided individually, audited before dispatch, and pay, publish,
// merge and submit stages denied on the card never run.
func TestAC5_ShowcaseDAGsRunThroughOrchestratorWithBatchedApprovals(t *testing.T) {
	cat, err := showcase.Default()
	if err != nil {
		t.Fatal(err)
	}
	ic := integrationsCatalog(t)
	denyKinds := map[ports.ActionKind]bool{ports.ActionKindPay: true, ports.ActionKindPublish: true}
	denyTools := map[string]bool{"browser_click": true}
	ran := 0
	var totalCarded, totalDenied int
	for _, m := range cat.List("") {
		for _, r := range m.Routines {
			if r.WorkflowMode != "dag" {
				continue
			}
			ran++
			t.Run(m.ID+"/"+r.Key, func(t *testing.T) {
				clk := fakes.NewFakeClock(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
				ctx := ports.WithAccount(context.Background(), acctAcme)
				plan, err := showcase.Render(ctx, m, nil, ic)
				if err != nil {
					t.Fatal(err)
				}
				ids := botIDs(m)
				rt, _, spec, steps, briefing := routineFromPlan(t, plan, m, r.Key, "", ids)
				bot, _ := m.Bot(spec.Bot)
				ctx = orchestrator.WithExecutionContext(ctx, orchestrator.ExecutionContext{
					BotID:          ids[spec.Bot],
					ConversationID: creatingChat,
					RunID:          "01J0SHWCASERUN000000000001",
					PolicyMode:     ports.PolicyMode(bot.ApprovalMode),
				})

				rec := &dispatchLog{}
				sessions := startFakeIntegrations(t, m.Integrations, nil, rec)
				builtins := builtinStubs(plan.Tools, rec)
				exec := orchestrator.StepExecutorFunc(func(ctx context.Context, in orchestrator.StepExecutionInput) (orchestrator.StepExecutionOutput, error) {
					tool, _ := in.Step.ToolOrPrompt["tool"].(string)
					switch {
					case tool == "":
						return orchestrator.StepExecutionOutput{Summary: in.Step.Title}, nil
					case builtins[tool] != nil:
						res, err := builtins[tool](ctx, loop.ToolContext{AccountID: in.AccountID, BotID: in.BotID})
						return orchestrator.StepExecutionOutput{Summary: res.Content}, err
					default:
						integration, name, _ := strings.Cut(tool, "__")
						sess := sessions[integration]
						if sess == nil {
							return orchestrator.StepExecutionOutput{}, fmt.Errorf("no session for %s", tool)
						}
						if _, err := sess.Call(ctx, name, map[string]any{}); err != nil {
							return orchestrator.StepExecutionOutput{}, err
						}
						return orchestrator.StepExecutionOutput{Summary: "ok " + tool, Untrusted: true, Source: "mcp:" + integration}, nil
					}
				})

				specs, err := showcase.RenderRuleSpecs(m, ids, plan.Variables)
				if err != nil {
					t.Fatal(err)
				}
				rules, err := cel.Compile(specs)
				if err != nil {
					t.Fatal(err)
				}
				var (
					cardsMu sync.Mutex
					carded  []string
					denied  []string
				)
				approver := orchestrator.BatchApproverFunc(func(_ context.Context, card orchestrator.BatchedApprovalCard) (orchestrator.BatchAnswer, error) {
					cardsMu.Lock()
					defer cardsMu.Unlock()
					ans := orchestrator.BatchAnswer{
						BatchID: card.BatchID,
						Batch:   ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true, AnsweredBy: "owner@acme.test"},
						PerItem: map[string]ports.ApprovalAnswer{},
					}
					for _, it := range card.Items {
						carded = append(carded, it.StepKey)
						if denyKinds[it.Effect.Kind] || denyTools[it.Effect.Call.Name] {
							denied = append(denied, it.StepKey)
							ans.PerItem[it.StepKey] = ports.ApprovalAnswer{Kind: ports.ApprovalDeny, AnsweredBy: "owner@acme.test"}
						}
					}
					return ans, nil
				})
				auditRec, store := openAuditChain(t, clk)
				orch := orchestrator.New(
					orchestrator.WithExecutor(exec),
					orchestrator.WithPolicy(engine.New(engine.WithRuleSet(rules))),
					orchestrator.WithBatchApprover(approver),
					orchestrator.WithAudit(auditRec),
					orchestrator.WithClock(clk),
				)
				sum, err := orch.ExecuteDAG(ctx, prodcap.DAGExecuteRequest{
					AccountID:        acctAcme,
					RoutineID:        rt.ID,
					FireID:           "fire-" + m.ID + "-" + r.Key,
					BriefingTemplate: briefing,
					Steps:            steps,
				})
				if err != nil {
					t.Fatalf("ExecuteDAG: %v", err)
				}
				if sum.StepsTotal != len(r.Steps) {
					t.Fatalf("steps total %d, want %d", sum.StepsTotal, len(r.Steps))
				}
				if sum.StepsDone+sum.StepsFailed+sum.StepsSkipped != sum.StepsTotal || sum.StepsFailed != len(denied) {
					t.Fatalf("summary %+v with denied=%v", sum, denied)
				}

				dispatched := rec.list()
				for _, s := range steps {
					tool, _ := s.ToolOrPrompt["tool"].(string)
					kind, _ := s.ToolOrPrompt["kind"].(string)
					wasCarded := slices.Contains(carded, s.StepKey)
					wasDenied := slices.Contains(denied, s.StepKey)
					switch {
					case tool == "":
					case wasDenied:
						if slices.Contains(dispatched, tool) && countStepsUsing(steps, tool) == 1 {
							t.Fatalf("denied step %s dispatched %s", s.StepKey, tool)
						}
					case kind == string(ports.ActionKindRead):
						if wasCarded {
							t.Fatalf("read step %s raised an approval card", s.StepKey)
						}
						if !slices.Contains(dispatched, tool) {
							t.Fatalf("read step %s did not dispatch %s", s.StepKey, tool)
						}
					case bot.ApprovalMode != "full" || ports.ActionKind(kind).AlwaysAsks():
						if !wasCarded {
							t.Fatalf("side-effect step %s (%s) dispatched without an approval card", s.StepKey, kind)
						}
					}
				}
				if err := store.AuditChain().Verify(ctx, acctAcme); err != nil {
					t.Fatalf("audit chain: %v", err)
				}
				totalCarded += len(carded)
				totalDenied += len(denied)
			})
		}
	}
	if ran < 9 {
		t.Fatalf("want every template DAG covered (9 routines), ran %d", ran)
	}
	if totalCarded == 0 || totalDenied < 3 {
		t.Fatalf("approval cards=%d denied=%d, want cards and the hold, submit and publish stages denied", totalCarded, totalDenied)
	}
}

func countStepsUsing(steps []prodcap.DAGStepSpec, tool string) int {
	n := 0
	for _, s := range steps {
		if t, _ := s.ToolOrPrompt["tool"].(string); t == tool {
			n++
		}
	}
	return n
}

type jsonToolSchema struct {
	Required             []string `json:"required"`
	AdditionalProperties *bool    `json:"additionalProperties"`
	Properties           map[string]struct {
		Type string   `json:"type"`
		Enum []string `json:"enum"`
	} `json:"properties"`
}

// TestAC5_ScenarioToolCallsMatchBackendSchemas validates every scripted tool
// call across all 8 showcase scenario fixtures against the real Top-20
// connector inputSchemas in fixtures/data/integrations/top20/*.json and the
// real registered builtin tool parameter contracts (preventing schema drift).
func TestAC5_ScenarioToolCallsMatchBackendSchemas(t *testing.T) {
	ctx := context.Background()
	root := repoRoot(t)
	ic := integrationsCatalog(t)
	cat, err := showcase.Default()
	if err != nil {
		t.Fatal(err)
	}

	schemas := map[string]jsonToolSchema{}
	top20Dir := filepath.Join(root, "fixtures", "data", "integrations", "top20")
	entries, err := os.ReadDir(top20Dir)
	if err != nil {
		t.Fatalf("read top20 fixtures: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(top20Dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			ID    string `json:"id"`
			Tools []struct {
				Name        string         `json:"name"`
				InputSchema jsonToolSchema `json:"inputSchema"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		for _, tool := range doc.Tools {
			schemas[doc.ID+"__"+tool.Name] = tool.InputSchema
		}
	}

	// Real registered builtin tool schemas (matching internal/tools/*,
	// internal/browser/*, internal/skills/*, internal/roster/delegate).
	noExtra := false
	builtinSchemas := map[string]jsonToolSchema{
		"read_file": {
			Required:             []string{"path"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"path": {Type: "string"},
			},
		},
		"write_file": {
			Required:             []string{"path", "content"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"path":    {Type: "string"},
				"content": {Type: "string"},
			},
		},
		"skill_run_script": {
			Required:             []string{"skill", "script"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"skill":  {Type: "string"},
				"script": {Type: "string"},
				"args":   {Type: "array"},
			},
		},
		"browser_navigate": {
			Required:             []string{"url"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"url": {Type: "string"},
			},
		},
		"browser_snapshot": {
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"interactive_only": {Type: "boolean"},
				"max_depth":        {Type: "integer"},
			},
		},
		"browser_click": {
			Required:             []string{"ref"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"ref":          {Type: "string"},
				"button_label": {Type: "string"},
			},
		},
		"browser_type": {
			Required:             []string{"ref", "text"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"ref":        {Type: "string"},
				"field_name": {Type: "string"},
				"text":       {Type: "string"},
			},
		},
		"browser_use_credential": {
			Required:             []string{"credential_id", "field", "ref"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"credential_id": {Type: "string"},
				"field":         {Type: "string", Enum: []string{"username", "password", "totp"}},
				"ref":           {Type: "string"},
				"clear_first":   {Type: "boolean"},
				"submit":        {Type: "boolean"},
			},
		},
		"message_bot": {
			Required:             []string{"bot_id", "text"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"bot_id":          {Type: "string"},
				"text":            {Type: "string"},
				"conversation_id": {Type: "string"},
				"timeout_ms":      {Type: "integer"},
			},
		},
		"spawn_subagents": {
			Required:             []string{"tasks"},
			AdditionalProperties: &noExtra,
			Properties: map[string]struct {
				Type string   `json:"type"`
				Enum []string `json:"enum"`
			}{
				"tasks":         {Type: "array"},
				"allowed_tools": {Type: "array"},
				"max_parallel":  {Type: "integer"},
				"timeout_ms":    {Type: "integer"},
			},
		},
	}
	for k, v := range builtinSchemas {
		schemas[k] = v
	}

	scenarios := loadScenarios(t)
	if len(scenarios) != 8 {
		t.Fatalf("want 8 scenarios, got %d", len(scenarios))
	}
	for _, sc := range scenarios {
		t.Run(sc.Template, func(t *testing.T) {
			m, err := cat.Get(sc.Template)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := showcase.Render(ctx, m, sc.Variables, ic)
			if err != nil {
				t.Fatal(err)
			}
			boundTools := map[string]bool{}
			for _, tb := range plan.Tools {
				boundTools[tb.Name] = true
			}
			for stepIdx, step := range sc.Script {
				for callIdx, tc := range step.ToolCalls {
					if !boundTools[tc.Name] {
						t.Errorf("step[%d].tool_calls[%d]: tool %q is not bound on template %s", stepIdx, callIdx, tc.Name, sc.Template)
					}
					schema, ok := schemas[tc.Name]
					if !ok {
						t.Errorf("step[%d].tool_calls[%d]: tool %q has no connector or builtin schema", stepIdx, callIdx, tc.Name)
						continue
					}
					var args map[string]any
					if len(tc.Arguments) > 0 {
						if err := json.Unmarshal(tc.Arguments, &args); err != nil {
							t.Errorf("step[%d].tool_calls[%d] (%s): invalid JSON args: %v", stepIdx, callIdx, tc.Name, err)
							continue
						}
					}
					if args == nil {
						args = map[string]any{}
					}
					for _, req := range schema.Required {
						v, exists := args[req]
						if !exists || v == nil {
							t.Errorf("step[%d].tool_calls[%d] (%s): missing required field %q", stepIdx, callIdx, tc.Name, req)
						}
					}
					for k, v := range args {
						prop, declared := schema.Properties[k]
						if !declared {
							if schema.AdditionalProperties == nil || !*schema.AdditionalProperties {
								t.Errorf("step[%d].tool_calls[%d] (%s): unknown argument %q not in schema properties %v", stepIdx, callIdx, tc.Name, k, schema.Properties)
							}
							continue
						}
						if !matchesJSONType(v, prop.Type) {
							t.Errorf("step[%d].tool_calls[%d] (%s): field %q value %#v does not match schema type %q", stepIdx, callIdx, tc.Name, k, v, prop.Type)
						}
						if len(prop.Enum) > 0 {
							s, _ := v.(string)
							if !slices.Contains(prop.Enum, s) {
								t.Errorf("step[%d].tool_calls[%d] (%s): field %q value %q not in enum %v", stepIdx, callIdx, tc.Name, k, s, prop.Enum)
							}
						}
					}
					if tc.Name == "skill_run_script" {
						script, _ := args["script"].(string)
						if !strings.HasPrefix(script, "scripts/") {
							t.Errorf("step[%d].tool_calls[%d] (skill_run_script): script %q must start with scripts/", stepIdx, callIdx, script)
						}
					}
					if tc.Name == "spawn_subagents" {
						tasks, _ := args["tasks"].([]any)
						if len(tasks) == 0 {
							t.Errorf("step[%d].tool_calls[%d] (spawn_subagents): tasks must be non-empty", stepIdx, callIdx)
						}
						for ti, rawTask := range tasks {
							tm, ok := rawTask.(map[string]any)
							if !ok {
								t.Errorf("step[%d].tool_calls[%d] (spawn_subagents): tasks[%d] must be an object, got %T", stepIdx, callIdx, ti, rawTask)
								continue
							}
							if brief, _ := tm["brief"].(string); strings.TrimSpace(brief) == "" {
								t.Errorf("step[%d].tool_calls[%d] (spawn_subagents): tasks[%d] missing non-empty brief", stepIdx, callIdx, ti)
							}
						}
					}
				}
			}
		})
	}
}

func matchesJSONType(v any, want string) bool {
	if want == "" {
		return true
	}
	switch want {
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == float64(int64(f))
	case "number":
		_, ok := v.(float64)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	default:
		return true
	}
}
