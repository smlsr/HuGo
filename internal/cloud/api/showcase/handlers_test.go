// Tests for CAP-SHOWCASE-TASKS: the showcase template API (AC3) and applying
// every rendered plan through the real bots, channels, routines and policies
// APIs as owner@acme.test (AC4).
package showcase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botsapi "github.com/hugo-ai/hugo/internal/cloud/api/bots"
	channelsapi "github.com/hugo-ai/hugo/internal/cloud/api/channels"
	policiesapi "github.com/hugo-ai/hugo/internal/cloud/api/policies"
	routinesapi "github.com/hugo-ai/hugo/internal/cloud/api/routines"
	showcaseapi "github.com/hugo-ai/hugo/internal/cloud/api/showcase"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	rostershowcase "github.com/hugo-ai/hugo/internal/roster/showcase"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiharness "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	acmeAccountID   = "01J0000000000000000000ACME"
	globexAccountID = "01J0000000000000000000G1BX"

	acmeOwnerID    = "01J0000000000000000ACME0WN"
	acmeAdminID    = "01J0000000000000000ACMEADM"
	acmeMemberID   = "01J0000000000000000ACMEMEM"
	acmeViewerID   = "01J0000000000000000ACMEVWR"
	acmeApproverID = "01J0000000000000000ACMEAPR"
	globexOwnerID  = "01J0000000000000000G1BX0WN"
)

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, ref string) (string, error) {
	v, ok := m[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m mapSecrets) Put(_ context.Context, ref, val string) error {
	m[ref] = val
	return nil
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fixture struct {
	server *httptest.Server
	logBuf *syncBuffer
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "api_showcase_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate Up: %v", err)
	}
	_ = runner.Close()

	cStore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })
	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if err := cStore.DB().AutoMigrate(&devices.BotLease{}); err != nil {
		t.Fatalf("AutoMigrate BotLease: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	now := clk.Now().UTC()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}
	for _, u := range []struct{ id, email string }{
		{acmeOwnerID, "owner@acme.test"},
		{acmeAdminID, "admin@acme.test"},
		{acmeMemberID, "member@acme.test"},
		{acmeViewerID, "viewer@acme.test"},
		{acmeApproverID, "approver@acme.test"},
		{globexOwnerID, "owner@globex.test"},
	} {
		name := u.email
		if err := cStore.Users().Put(ctx, corestore.User{
			ID: u.id, Email: u.email, DisplayName: &name, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}
	enfSeed, err := enforcer.New(enforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	for _, g := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeAdminID), "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enfSeed.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", g, err)
		}
	}
	_ = enfSeed.Close(ctx)

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	idemRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))

	cloudApp, err := app.New(ctx, app.Config{Role: app.RoleAPI, Env: "local", BaseURL: "https://hugo.localtest.me"},
		app.WithClock(clk),
		app.WithSecrets(mapSecrets{"env:SESSION_SIGNING_KEY": testSigningKeyHex}),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Logger = logger
				a.Bus = fakes.NewMemoryBus(clk)
				a.Repos.Idempotency = idemRepo
				a.Repos.Register("core.store", cStore)
				a.Repos.Register("authz.auditor", enforcer.NewMemoryAuditRecorder())
			},
			authzload.WireApp,
			enforcer.WireApp,
			botsapi.WireApp,
			channelsapi.WireApp,
			routinesapi.WireApp,
			policiesapi.WireApp,
			showcaseapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })
	srv := httptest.NewServer(cloudApp.Router)
	t.Cleanup(srv.Close)
	return &fixture{server: srv, logBuf: logBuf}
}

func mintToken(t *testing.T, email, account string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User: email, Account: account, Env: "local", SigningKey: testSigningKeyHex, TTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(%s): %v", email, err)
	}
	return tok
}

func doJSON(t *testing.T, srv *httptest.Server, method, path, token string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, srv.URL+path, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, data
}

func genClient(t *testing.T, srv *httptest.Server, token string) gen.ClientInterface {
	t.Helper()
	c, err := gen.NewClient(srv.URL,
		gen.WithHTTPClient(srv.Client()),
		gen.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", "Bearer "+token)
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("gen.NewClient: %v", err)
	}
	return c
}

// TestAC3_ShowcaseContractCasesAndCasbinMatrix runs tests/plan/cases/api/showcase.yaml
// through the API harness (OpenAPI schema validation, allow for
// owner/admin/member/viewer, 403 for approver) and checks the payloads.
func TestAC3_ShowcaseContractCasesAndCasbinMatrix(t *testing.T) {
	fx := setup(t)
	root := repoRoot(t)
	specs, err := apiharness.LoadCasesFile(filepath.Join(root, "tests", "plan", "cases", "api", "showcase.yaml"))
	if err != nil {
		t.Fatalf("LoadCasesFile: %v", err)
	}
	expanded, err := apiharness.ExpandCases(specs, filepath.Join(root, "fixtures", "data", "idp", "users.yaml"), "", "")
	if err != nil {
		t.Fatalf("ExpandCases: %v", err)
	}
	res, err := apiharness.RunExpanded(context.Background(), expanded, apiharness.RunnerOptions{
		BaseURL:    fx.server.URL,
		Env:        "local",
		HTTPClient: fx.server.Client(),
		TokenMintFunc: func(email, account string) (string, error) {
			return dev.MintToken(dev.MintOptions{User: email, Account: account, Env: "local", SigningKey: testSigningKeyHex, TTL: 5 * time.Minute})
		},
	})
	if err != nil {
		t.Fatalf("RunExpanded: %v", err)
	}
	if len(res.Cases) == 0 {
		t.Fatalf("no showcase contract cases ran")
	}
	for _, r := range res.Cases {
		if r.Status != "pass" {
			t.Errorf("case %s (%s %s) status=%s actual=%d err=%s schema=%v", r.ID, r.Method, r.URL, r.Status, r.ActualStatus, r.Error, r.SchemaErrors)
		}
	}

	cat, err := rostershowcase.Default()
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	owner := mintToken(t, "owner@acme.test", "acme")

	status, body := doJSON(t, fx.server, http.MethodGet, "/api/v1/showcase-templates", owner, nil)
	if status != http.StatusOK {
		t.Fatalf("list status=%d body=%s", status, body)
	}
	var list struct {
		Items []gen.ShowcaseTemplateSummary `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	var wantIDs, gotIDs []string
	for _, m := range cat.List("") {
		wantIDs = append(wantIDs, m.ID)
	}
	realms := map[gen.ShowcaseRealm]bool{}
	for _, it := range list.Items {
		gotIDs = append(gotIDs, it.Id)
		realms[it.Realm] = true
		if it.BotCount < 1 || it.RoutineCount < 1 || it.Headline == "" {
			t.Errorf("summary %s incomplete: %+v", it.Id, it)
		}
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("list order = %v, want %v", gotIDs, wantIDs)
	}
	for _, r := range []gen.ShowcaseRealm{"at_home", "at_work", "for_builders", "for_founders"} {
		if !realms[r] {
			t.Errorf("realm %s missing from list", r)
		}
	}

	status, body = doJSON(t, fx.server, http.MethodGet, "/api/v1/showcase-templates?realm=for_founders", owner, nil)
	if status != http.StatusOK {
		t.Fatalf("realm list status=%d", status)
	}
	list.Items = nil
	_ = json.Unmarshal(body, &list)
	for _, it := range list.Items {
		if it.Realm != "for_founders" {
			t.Errorf("realm filter leaked %s (%s)", it.Id, it.Realm)
		}
	}

	status, body = doJSON(t, fx.server, http.MethodGet, "/api/v1/showcase-templates/work-expenses", owner, nil)
	if status != http.StatusOK {
		t.Fatalf("get status=%d body=%s", status, body)
	}
	var tpl gen.ShowcaseTemplate
	if err := json.Unmarshal(body, &tpl); err != nil {
		t.Fatalf("decode template: %v", err)
	}
	if len(tpl.Tools) == 0 || len(tpl.Routines) == 0 || len(tpl.PolicyRules) == 0 || tpl.Website.Headline == "" {
		t.Fatalf("template payload incomplete: tools=%d routines=%d rules=%d", len(tpl.Tools), len(tpl.Routines), len(tpl.PolicyRules))
	}
	for _, tool := range tpl.Tools {
		if tool.Kind == "" || tool.Name == "" {
			t.Errorf("tool binding without kind or name: %+v", tool)
		}
	}

	status, body = doJSON(t, fx.server, http.MethodPost, "/api/v1/showcase-templates/founder-ops/plan", owner,
		map[string]any{"variables": map[string]any{"churn_alert_count": "five"}})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("mistyped variable status=%d body=%s, want 422", status, body)
	}
	status, _ = doJSON(t, fx.server, http.MethodPost, "/api/v1/showcase-templates/founder-ops/plan", owner,
		map[string]any{"variables": map[string]any{}, "unexpected": true})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unknown body field status=%d, want 422", status)
	}
	status, body = doJSON(t, fx.server, http.MethodPost, "/api/v1/showcase-templates/founder-ops/plan", owner,
		map[string]any{"variables": map[string]any{"competitors": "SENTINEL-COMPETITOR-7731"}})
	if status != http.StatusOK || !strings.Contains(string(body), "SENTINEL-COMPETITOR-7731") {
		t.Fatalf("override not rendered: status=%d", status)
	}

	for _, path := range []string{"/api/v1/showcase-templates", "/api/v1/showcase-templates/home-morning"} {
		if status, _ := doJSON(t, fx.server, http.MethodGet, path, "", nil); status != http.StatusUnauthorized {
			t.Errorf("anonymous GET %s status=%d, want 401", path, status)
		}
	}
	if strings.Contains(fx.logBuf.String(), "SENTINEL-COMPETITOR-7731") {
		t.Fatalf("plan input content leaked into logs")
	}
	if !strings.Contains(fx.logBuf.String(), `"msg":"api.api_showcase"`) {
		t.Fatalf("showcase operations were not logged")
	}
}

// TestAC4_EveryPlanAppliesThroughRealAPIsAsAcmeOwner instantiates every
// template from its API-rendered plan with the generated client, then reads
// back the created bots, routines, channel and policy rules, proves an
// Idempotency-Key replay creates nothing new, and that another tenant gets 404.
func TestAC4_EveryPlanAppliesThroughRealAPIsAsAcmeOwner(t *testing.T) {
	fx := setup(t)
	cat, err := rostershowcase.Default()
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	owner := mintToken(t, "owner@acme.test", "acme")
	globex := mintToken(t, "owner@globex.test", "globex")
	client := rostershowcase.NewGenClient(genClient(t, fx.server, owner))
	ctx := context.Background()

	for _, m := range cat.List("") {
		t.Run(m.ID, func(t *testing.T) {
			status, body := doJSON(t, fx.server, http.MethodPost, "/api/v1/showcase-templates/"+m.ID+"/plan", owner, map[string]any{})
			if status != http.StatusOK {
				t.Fatalf("plan status=%d body=%s", status, body)
			}
			var plan rostershowcase.Plan
			if err := json.Unmarshal(body, &plan); err != nil {
				t.Fatalf("decode plan: %v", err)
			}
			exec, err := rostershowcase.NewExecutor(client, "ac4-"+m.ID)
			if err != nil {
				t.Fatalf("NewExecutor: %v", err)
			}
			res, err := exec.Apply(ctx, plan)
			if err != nil {
				t.Fatalf("Apply: %v (partial %+v)", err, res)
			}
			if len(res.Bots) != len(m.Bots) || len(res.Routines) != len(m.Routines) {
				t.Fatalf("created bots=%d routines=%d, want %d/%d", len(res.Bots), len(res.Routines), len(m.Bots), len(m.Routines))
			}

			for key, botID := range res.Bots {
				status, body := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots/"+botID, owner, nil)
				if status != http.StatusOK {
					t.Fatalf("getBot %s status=%d body=%s", key, status, body)
				}
				var bot gen.Bot
				_ = json.Unmarshal(body, &bot)
				spec, _ := m.Bot(key)
				if bot.Name == nil || *bot.Name != spec.Name {
					t.Errorf("bot %s name=%v, want %q", key, bot.Name, spec.Name)
				}
				if bot.ApprovalMode == nil || string(*bot.ApprovalMode) != spec.ApprovalMode {
					t.Errorf("bot %s approval_mode=%v, want %q", key, bot.ApprovalMode, spec.ApprovalMode)
				}
				if strings.Contains(string(body), `"credential"`) {
					t.Errorf("bot %s carries a credential grant: %s", key, body)
				}
				if status, _ := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots/"+botID, globex, nil); status != http.StatusNotFound {
					t.Errorf("globex getBot %s status=%d, want 404", key, status)
				}
			}

			for _, r := range m.Routines {
				botID := res.Bots[r.Bot]
				status, body := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots/"+botID+"/routines", owner, nil)
				if status != http.StatusOK {
					t.Fatalf("listRoutines status=%d body=%s", status, body)
				}
				if !strings.Contains(string(body), res.Routines[r.Key]) {
					t.Errorf("routine %s (%s) not listed for bot %s", r.Key, res.Routines[r.Key], r.Bot)
				}
			}

			if m.Channel != nil {
				if res.ChannelID == "" {
					t.Fatalf("channel not created")
				}
				if status, body := doJSON(t, fx.server, http.MethodGet, "/api/v1/channels/"+res.ChannelID, owner, nil); status != http.StatusOK {
					t.Fatalf("getChannel status=%d body=%s", status, body)
				}
			}

			status, body = doJSON(t, fx.server, http.MethodGet, "/api/v1/policies", owner, nil)
			if status != http.StatusOK {
				t.Fatalf("getPolicyRules status=%d body=%s", status, body)
			}
			for _, rule := range m.PolicyRules {
				want := rostershowcase.RuleID(m.ID, rule.RuleID, res.Bots[rule.Bot])
				if !strings.Contains(string(body), want) {
					t.Errorf("policy rule %s missing", want)
				}
			}

			replay, err := exec.Apply(ctx, plan)
			if err != nil {
				t.Fatalf("replay Apply: %v", err)
			}
			for key, id := range res.Bots {
				if replay.Bots[key] != id {
					t.Errorf("replay created a second bot %s: %s != %s", key, replay.Bots[key], id)
				}
			}
			for key, id := range res.Routines {
				if replay.Routines[key] != id {
					t.Errorf("replay created a second routine %s: %s != %s", key, replay.Routines[key], id)
				}
			}
		})
	}
}

type stubAuthorizer struct {
	allow bool
}

func (s stubAuthorizer) Enforce(_ context.Context, _, _, _, _ string) (bool, error) {
	return s.allow, nil
}

// TestAC3_RegressionAuthzWireAndInputValidation verifies Finding #23 (RoleAPI-only
// wiring + handler-level fail-closed Casbin enforcement), Finding #27 (reject
// null / trailing JSON on plan), and Finding #28 (strict realm enum on list).
func TestAC3_RegressionAuthzWireAndInputValidation(t *testing.T) {
	fx := setup(t)
	owner := mintToken(t, "owner@acme.test", "acme")

	t.Run("non-API roles skip WireApp without warnings", func(t *testing.T) {
		for _, role := range []app.Role{app.RoleScheduler, app.RoleWorker} {
			buf := &syncBuffer{}
			logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
			a, err := app.New(context.Background(), app.Config{Role: role, Env: "local", BaseURL: "https://hugo.localtest.me"},
				app.WithRegistrations(
					func(a *app.App) { a.Logger = logger },
					showcaseapi.WireApp,
				),
			)
			if err != nil {
				t.Fatalf("app.New(%s): %v", role, err)
			}
			_ = a.Close(context.Background())
			if strings.Contains(buf.String(), `"api.api_showcase"`) || strings.Contains(buf.String(), "enforcer_missing") {
				t.Fatalf("role %s logged unexpected showcase warning: %s", role, buf.String())
			}
		}
	})

	t.Run("direct Handler enforces authz fail-closed without middleware", func(t *testing.T) {
		cat, err := rostershowcase.Default()
		if err != nil {
			t.Fatal(err)
		}
		ic, err := intcatalog.New()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := showcaseapi.NewHandler(showcaseapi.Config{Catalog: cat, Integrations: ic}); err == nil {
			t.Fatal("NewHandler accepted nil Authorizer")
		}
		denyH, err := showcaseapi.NewHandler(showcaseapi.Config{Catalog: cat, Integrations: ic, Authorizer: stubAuthorizer{allow: false}})
		if err != nil {
			t.Fatal(err)
		}
		allowH, err := showcaseapi.NewHandler(showcaseapi.Config{Catalog: cat, Integrations: ic, Authorizer: stubAuthorizer{allow: true}})
		if err != nil {
			t.Fatal(err)
		}

		// No principal -> 401
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/showcase-templates", nil)
		allowH.ListShowcaseTemplates(rec, req, gen.ListShowcaseTemplatesParams{})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("missing principal status=%d, want 401", rec.Code)
		}

		// Cross-tenant mismatch -> 404
		rec = httptest.NewRecorder()
		ctx := ports.WithAccount(context.Background(), globexAccountID)
		ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{Subject: "user:" + acmeOwnerID, AccountID: acmeAccountID})
		req = httptest.NewRequest(http.MethodGet, "/api/v1/showcase-templates", nil).WithContext(ctx)
		allowH.ListShowcaseTemplates(rec, req, gen.ListShowcaseTemplatesParams{})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant mismatch status=%d, want 404", rec.Code)
		}

		// Authorizer denies -> 403
		rec = httptest.NewRecorder()
		ctx = ports.WithAccount(context.Background(), acmeAccountID)
		ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{Subject: "user:" + acmeApproverID, AccountID: acmeAccountID})
		req = httptest.NewRequest(http.MethodGet, "/api/v1/showcase-templates", nil).WithContext(ctx)
		denyH.ListShowcaseTemplates(rec, req, gen.ListShowcaseTemplatesParams{})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("denied principal status=%d, want 403", rec.Code)
		}

		// Authorizer allows -> 200
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/api/v1/showcase-templates", nil).WithContext(ctx)
		allowH.ListShowcaseTemplates(rec, req, gen.ListShowcaseTemplatesParams{})
		if rec.Code != http.StatusOK {
			t.Fatalf("allowed principal status=%d, want 200", rec.Code)
		}
	})

	t.Run("plan rejects null and trailing JSON bodies with 422", func(t *testing.T) {
		for name, rawBody := range map[string]string{
			"null literal":     "null",
			"array literal":    "[]",
			"trailing object":  `{} {"variables":{}}`,
			"trailing garbage": `{"variables":{}} true`,
		} {
			req, err := http.NewRequest(http.MethodPost, fx.server.URL+"/api/v1/showcase-templates/founder-ops/plan", strings.NewReader(rawBody))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+owner)
			resp, err := fx.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Errorf("%s: status=%d, want 422", name, resp.StatusCode)
			}
		}
	})

	t.Run("list rejects loose realm labels outside the OpenAPI enum with 422", func(t *testing.T) {
		for _, bad := range []string{"AT+HOME", "for-builders", "At+Work", "invalid"} {
			status, _ := doJSON(t, fx.server, http.MethodGet, "/api/v1/showcase-templates?realm="+bad, owner, nil)
			if status != http.StatusUnprocessableEntity {
				t.Errorf("realm=%s status=%d, want 422", bad, status)
			}
		}
	})
}

// TestAC4_RegressionMemberPreflightAndPolicy409Resume verifies Finding #13
// (member without policy:admin fails preflight with 403 and zero created bots)
// and N4 (re-applying with a new scope resumes cleanly across 409 conflict
// when identical rules already exist).
func TestAC4_RegressionMemberPreflightAndPolicy409Resume(t *testing.T) {
	fx := setup(t)
	ctx := context.Background()
	owner := mintToken(t, "owner@acme.test", "acme")
	member := mintToken(t, "member@acme.test", "acme")

	t.Run("member without policy:admin fails preflight with zero created bots", func(t *testing.T) {
		status, body := doJSON(t, fx.server, http.MethodPost, "/api/v1/showcase-templates/builder-pr-squad/plan", member, map[string]any{})
		if status != http.StatusOK {
			t.Fatalf("member plan status=%d body=%s", status, body)
		}
		var plan rostershowcase.Plan
		if err := json.Unmarshal(body, &plan); err != nil {
			t.Fatal(err)
		}
		memberClient := rostershowcase.NewGenClient(genClient(t, fx.server, member))
		exec, err := rostershowcase.NewExecutor(memberClient, "member-preflight-1")
		if err != nil {
			t.Fatal(err)
		}
		res, err := exec.Apply(ctx, plan)
		if err == nil {
			t.Fatal("expected member Apply to fail preflight with 403")
		}
		if len(res.Bots) != 0 || len(res.Routines) != 0 || res.ChannelID != "" {
			t.Fatalf("member Apply created partial resources: %+v", res)
		}
		status, botsBody := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots", owner, nil)
		if status != http.StatusOK {
			t.Fatalf("list bots status=%d", status)
		}
		if strings.Contains(string(botsBody), "PR Lead") || strings.Contains(string(botsBody), "CI Triage") {
			t.Fatalf("orphaned bots left in DB after member preflight failure: %s", botsBody)
		}
	})

	t.Run("putPolicyRules 409 resumes idempotently when rules already match", func(t *testing.T) {
		status, body := doJSON(t, fx.server, http.MethodPost, "/api/v1/showcase-templates/home-morning/plan", owner, map[string]any{})
		if status != http.StatusOK {
			t.Fatalf("plan status=%d", status)
		}
		var plan rostershowcase.Plan
		if err := json.Unmarshal(body, &plan); err != nil {
			t.Fatal(err)
		}
		ownerClient := rostershowcase.NewGenClient(genClient(t, fx.server, owner))
		exec1, _ := rostershowcase.NewExecutor(ownerClient, "resume-first")
		res1, err := exec1.Apply(ctx, plan)
		if err != nil {
			t.Fatalf("first Apply: %v", err)
		}
		if len(res1.PolicyRules) == 0 {
			t.Fatal("first Apply created no policy rules")
		}
		// Simulate re-running putPolicyRules with the same bound bot IDs after
		// idempotency cache expiry (new scope triggers HTTP 409 from base_version:0).
		policyStep := plan.Steps[1]
		if policyStep.Operation != rostershowcase.OpPutPolicyRules {
			t.Fatalf("expected step 1 to be putPolicyRules, got %s", policyStep.Operation)
		}
		boundRulesPlan := rostershowcase.Plan{
			TemplateID: plan.TemplateID,
			Steps:      []rostershowcase.PlanStep{plan.Steps[0], policyStep},
		}
		// Reuse step 0's idempotency key via a wrapper that returns the same bot ID
		// while giving putPolicyRules a brand new Idempotency-Key.
		sameBotClient := &rebindBotIDClient{GenClient: ownerClient, fixedBotID: res1.Bots["chief"]}
		exec2, _ := rostershowcase.NewExecutor(sameBotClient, "resume-after-expiry")
		res2, err := exec2.Apply(ctx, boundRulesPlan)
		if err != nil {
			t.Fatalf("409 resume Apply failed: %v", err)
		}
		if !slices.Equal(res2.PolicyRules, res1.PolicyRules) {
			t.Fatalf("resumed rules=%v, want %v", res2.PolicyRules, res1.PolicyRules)
		}
	})
}

type rebindBotIDClient struct {
	*rostershowcase.GenClient
	fixedBotID string
}

func (c *rebindBotIDClient) Do(ctx context.Context, step rostershowcase.PlanStep, body []byte, key string) (int, []byte, error) {
	if step.Operation == rostershowcase.OpImportBot {
		return http.StatusOK, []byte(`{"id":"` + c.fixedBotID + `"}`), nil
	}
	return c.GenClient.Do(ctx, step, body, key)
}
