package skills_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	"go.yaml.in/yaml/v4"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	skillsapi "github.com/hugo-ai/hugo/internal/cloud/api/skills"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	skillfiles "github.com/hugo-ai/hugo/internal/skills/files"
	"github.com/hugo-ai/hugo/internal/skills/importer"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000009"

	acmeAtlasBotID  = "01J0000000000000000000B0T1"
	globexBotID     = "01J0000000000000000000B0T2"
	acmeDeviceID    = "01J0000000000000000000DEV1"
	testSigningKey  = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	pinnedCommitSHA = "0123456789abcdef0123456789abcdef01234567"
)

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fakeForwarder struct {
	mu       sync.Mutex
	offline  bool
	calls    int
	lastDev  string
	response func(w http.ResponseWriter, r *http.Request)
}

func (f *fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.mu.Lock()
	f.calls++
	f.lastDev = deviceID
	offline := f.offline
	respFn := f.response
	f.mu.Unlock()

	if offline {
		return ports.ErrBotOffline
	}
	if respFn != nil {
		respFn(w, r)
		return nil
	}
	_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"valid":  true,
		"mode":   "live",
		"output": "live bot execution ok",
	})
	return nil
}

type fakeGitHubClient struct {
	defaultBranch string
	commitSHA     string
	tree          importer.GitHubTree
	blobs         map[string][]byte
}

func (c *fakeGitHubClient) DefaultBranch(_ context.Context, _, _ string) (string, error) {
	if c.defaultBranch == "" {
		return "main", nil
	}
	return c.defaultBranch, nil
}

func (c *fakeGitHubClient) ResolveCommit(_ context.Context, _, _, _ string) (string, error) {
	return c.commitSHA, nil
}

func (c *fakeGitHubClient) GetTree(_ context.Context, _, _, _ string) (importer.GitHubTree, error) {
	return c.tree, nil
}

func (c *fakeGitHubClient) GetBlob(_ context.Context, _, _, blobSHA string, _ int64) ([]byte, error) {
	data, ok := c.blobs[blobSHA]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), data...), nil
}

type testEnv struct {
	t           *testing.T
	core        *corestore.Store
	mcpStore    *mcpskills.Store
	capStore    *capabilities.Store
	botsStore   *bots.Store
	enforcer    *enforcer.Enforcer
	blobs       *fakes.MemoryBlobs
	commands    *fakes.MemoryCommands
	idempotency *fakes.MemoryRepo[httpx.IdempotencyRecord]
	forwarder   *fakeForwarder
	handler     *skillsapi.Handler
	router      chi.Router
	spec        *openapi3.T
	clock       *fakes.FakeClock
	logBuf      *syncBuf
}

func setupTestEnv(t *testing.T, withForwarder bool) *testEnv {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "api_skills_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	core, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })

	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	blobs := fakes.NewMemoryBlobs(clk)
	commands := fakes.NewMemoryCommands(clk)
	idemRepo := fakes.NewMemoryRepo(func(rec httpx.IdempotencyRecord) string { return rec.Key })

	mcpStore, err := mcpskills.NewFromGORM(mcpskills.DialectSQLite, core.DB(), mcpskills.WithClock(clk))
	if err != nil {
		t.Fatalf("mcpskills.NewFromGORM: %v", err)
	}
	capStore, err := capabilities.NewFromGORM(core.DB(), capabilities.DialectSQLite, capabilities.WithClock(clk), capabilities.WithBlobs(blobs))
	if err != nil {
		t.Fatalf("capabilities.NewFromGORM: %v", err)
	}
	botsStore, err := bots.New(core.DB(), bots.DialectSQLite, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	now := clk.Now().UTC()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := core.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	users := []struct {
		id    string
		email string
		name  string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme"},
		{acmeAdminID, "admin@acme.test", "Admin Acme"},
		{acmeMemberID, "member@acme.test", "Member Acme"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme"},
		{acmeApproverID, "approver@acme.test", "Approver Acme"},
		{globexOwnerID, "owner@globex.test", "Owner Globex"},
	}
	for _, u := range users {
		dn := u.name
		if err := core.Users().Put(ctx, corestore.User{
			ID: u.id, Email: u.email, DisplayName: &dn, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	// Seed bots `atlas` in acme and `globex-bot` in globex.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := botsStore.Bots().Put(acmeCtx, bots.Bot{
		ID:           acmeAtlasBotID,
		AccountID:    acmeAccountID,
		Name:         "Atlas",
		Instructions: "Assist Acme Robotics.",
		Models:       bots.JSON(`{}`),
		Placement:    "local",
		ApprovalMode: "supervised",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed acme bot atlas: %v", err)
	}
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if err := botsStore.Bots().Put(globexCtx, bots.Bot{
		ID:           globexBotID,
		AccountID:    globexAccountID,
		Name:         "Globex Bot",
		Instructions: "Assist Globex Corp.",
		Models:       bots.JSON(`{}`),
		Placement:    "local",
		ApprovalMode: "supervised",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	logBuf := &syncBuf{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	enf, err := enforcer.New(enforcer.Config{
		DB:     core.DB(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, g := range [][3]string{
		{"user:" + acmeOwnerID, "role:owner", "acct:" + acmeAccountID},
		{"user:" + acmeAdminID, "role:admin", "acct:" + acmeAccountID},
		{"user:" + acmeMemberID, "role:member", "acct:" + acmeAccountID},
		{"user:" + acmeViewerID, "role:viewer", "acct:" + acmeAccountID},
		{"user:" + acmeApproverID, "role:approver", "acct:" + acmeAccountID},
		{"user:" + globexOwnerID, "role:owner", "acct:" + globexAccountID},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("add grouping policy %v: %v", g, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKey,
		Env:        "ci",
		Store:      core,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          spec,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	ghSkillMD := "---\nname: gh-invoice\ndescription: Imported invoice skill\n---\n\nParse invoices from GitHub bundle.\n"
	ghScript := "print('from github')\n"
	ghClient := &fakeGitHubClient{
		defaultBranch: "main",
		commitSHA:     pinnedCommitSHA,
		tree: importer.GitHubTree{
			SHA: pinnedCommitSHA,
			Entries: []importer.GitHubTreeEntry{
				{Path: "invoice/SKILL.md", Mode: "100644", Type: "blob", SHA: "blob-skill-md", Size: int64(len(ghSkillMD))},
				{Path: "invoice/scripts/parse.py", Mode: "100755", Type: "blob", SHA: "blob-script-py", Size: int64(len(ghScript))},
			},
		},
		blobs: map[string][]byte{
			"blob-skill-md":  []byte(ghSkillMD),
			"blob-script-py": []byte(ghScript),
		},
	}

	var fwd *fakeForwarder
	var fwdPort ports.Forwarder
	var devResolver skillsapi.DeviceResolver
	if withForwarder {
		fwd = &fakeForwarder{}
		fwdPort = fwd
		devResolver = skillsapi.DeviceResolverFunc(func(_ context.Context, _, _ string) (string, error) {
			return acmeDeviceID, nil
		})
	}

	h, err := skillsapi.New(skillsapi.Config{
		Skills:          mcpStore.Skills(),
		Revisions:       mcpStore.SkillRevisions(),
		Blobs:           blobs,
		SkillFiles:      capStore.SkillFiles(),
		ScriptApprovals: capStore.SkillScriptApprovals(),
		Grants:          botsStore.BotGrants(),
		Bots:            botsStore.Bots(),
		Commands:        commands,
		Forwarder:       fwdPort,
		DeviceResolver:  devResolver,
		GitHubClient:    ghClient,
		Idempotency:     idemRepo,
		Tx:              mcpStore,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("skillsapi.New: %v", err)
	}

	meHandler := enforcer.NewMeHandler(enf, logger)
	srv := skillsapi.WrapServer(enforcer.WrapServer(gen.Unimplemented{}, meHandler), h)

	r := chi.NewRouter()
	gen.MountPlanned(r, srv,
		gen.WithPlannedSpec(spec),
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
	)

	return &testEnv{
		t:           t,
		core:        core,
		mcpStore:    mcpStore,
		capStore:    capStore,
		botsStore:   botsStore,
		enforcer:    enf,
		blobs:       blobs,
		commands:    commands,
		idempotency: idemRepo,
		forwarder:   fwd,
		handler:     h,
		router:      r,
		spec:        spec,
		clock:       clk,
		logBuf:      logBuf,
	}
}

func (e *testEnv) token(email, accountSlug string) string {
	e.t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		Env:        "ci",
		SigningKey: testSigningKey,
		Now:        e.clock.Now,
		TTL:        time.Hour,
	})
	if err != nil {
		e.t.Fatalf("dev.MintToken(%s): %v", email, err)
	}
	return tok
}

func (e *testEnv) do(method, target, token string, body any, extraHeaders ...map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var bodyReader io.Reader
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal request body: %v", err)
		}
		bodyReader = bytes.NewReader(rawBody)
	}
	req := httptest.NewRequest(method, target, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, hdrs := range extraHeaders {
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) validateOpenAPIResponse(method, target string, rec *httptest.ResponseRecorder) {
	e.t.Helper()
	specRouter := newChiSpecRouter(e.spec)
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+target, nil)
	route, pathParams, err := specRouter.FindRoute(req)
	if err != nil {
		e.t.Fatalf("FindRoute(%s %s): %v", method, target, err)
	}
	res := rec.Result()
	defer res.Body.Close()
	bodyBytes, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatalf("read response body: %v", err)
	}
	input := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
		},
		Status: res.StatusCode,
		Header: res.Header,
		Body:   io.NopCloser(bytes.NewReader(bodyBytes)),
		Options: &openapi3filter.Options{
			ExcludeRequestBody:    true,
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), input); err != nil {
		e.t.Fatalf("OpenAPI response contract violation for %s %s (status %d): %v\nbody: %s", method, target, res.StatusCode, err, string(bodyBytes))
	}
}

type chiSpecEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	op           *openapi3.Operation
}

type chiSpecRouter struct {
	doc   *openapi3.T
	mux   *chi.Mux
	byKey map[string]chiSpecEntry
}

func newChiSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byKey := make(map[string]chiSpecEntry)
	if doc != nil && doc.Paths != nil {
		for tmpl, item := range doc.Paths.Map() {
			if item == nil {
				continue
			}
			for m, op := range item.Operations() {
				if op == nil {
					continue
				}
				um := strings.ToUpper(m)
				mux.Method(um, tmpl, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
				byKey[um+" "+tmpl] = chiSpecEntry{
					pathTemplate: tmpl,
					pathItem:     item,
					method:       um,
					op:           op,
				}
			}
		}
	}
	return &chiSpecRouter{doc: doc, mux: mux, byKey: byKey}
}

func (r *chiSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, req.Method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	tmpl := rctx.RoutePattern()
	entry, ok := r.byKey[strings.ToUpper(req.Method)+" "+tmpl]
	if !ok {
		return nil, nil, routers.ErrMethodNotAllowed
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		if i < len(rctx.URLParams.Values) {
			params[k] = rctx.URLParams.Values[i]
		}
	}
	return &routers.Route{
		Spec:      r.doc,
		Path:      entry.pathTemplate,
		PathItem:  entry.pathItem,
		Method:    entry.method,
		Operation: entry.op,
	}, params, nil
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode JSON (status %d): %v\nbody: %s", rec.Code, err, rec.Body.String())
	}
	return out
}

const sampleSkillMD = "---\nname: invoice-triage\ndescription: Triage incoming vendor invoices\n---\n\nInspect invoice headers and summarize line items.\n"
const sampleSkillMDv2 = "---\nname: invoice-triage\ndescription: Triage incoming vendor invoices v2\n---\n\nInspect headers, validate totals, and summarize line items.\n"

// TestAC1_AllSkillsOperationsAllowedPersonasAndCR003Bundle verifies AC-1:
// Given seeded org acme, all 9 base skills operations plus the 8 CR-003
// multi-file bundle, digest-pinned script consent, and per-bot attach/detach
// operations succeed for allowed personas, return OpenAPI-valid JSON, and
// round-trip file bytes, revisions, digests, and approvals cleanly.
func TestAC1_AllSkillsOperationsAllowedPersonasAndCR003Bundle(t *testing.T) {
	env := setupTestEnv(t, false)
	ownerTok := env.token("owner@acme.test", "acme")
	adminTok := env.token("admin@acme.test", "acme")
	memberTok := env.token("member@acme.test", "acme")
	viewerTok := env.token("viewer@acme.test", "acme")

	// 1. createSkill (member)
	rec := env.do(http.MethodPost, "/api/v1/skills", memberTok, map[string]any{
		"source":   "authored",
		"enabled":  true,
		"skill_md": sampleSkillMD,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("createSkill status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPost, "/api/v1/skills", rec)
	created := decodeBody[gen.Skill](t, rec)
	if created.Id == nil || *created.Id == "" || created.Revision == nil || *created.Revision != 1 {
		t.Fatalf("unexpected created skill: %+v", created)
	}
	skillID := *created.Id

	// 2. listSkills (viewer)
	rec = env.do(http.MethodGet, "/api/v1/skills", viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listSkills status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodGet, "/api/v1/skills", rec)
	listResp := decodeBody[struct {
		Items []gen.Skill `json:"items"`
	}](t, rec)
	if len(listResp.Items) != 1 || *listResp.Items[0].Id != skillID {
		t.Fatalf("listSkills items = %+v, want [%s]", listResp.Items, skillID)
	}

	// 3. getSkill (viewer)
	rec = env.do(http.MethodGet, "/api/v1/skills/"+skillID, viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getSkill status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodGet, "/api/v1/skills/"+skillID, rec)

	// 4. CR-003 putSkillFile: member uploads scripts/summarize.py and references/schema.md
	pyBody := "#!/usr/bin/env python3\nprint('summarize ok')\n"
	rec = env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", memberTok, map[string]any{
		"path":         "scripts/summarize.py",
		"content":      pyBody,
		"encoding":     "utf8",
		"content_type": "text/x-python",
		"executable":   true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("putSkillFile(scripts/summarize.py) status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", rec)
	putPy := decodeBody[gen.SkillFilePutResponse](t, rec)
	if putPy.Revision == nil || *putPy.Revision != 2 {
		t.Fatalf("revision after first putSkillFile = %v, want 2", putPy.Revision)
	}
	pySum := sha256.Sum256([]byte(pyBody))
	pyHex := hex.EncodeToString(pySum[:])
	if putPy.File == nil || putPy.File.Sha256 == nil || *putPy.File.Sha256 != pyHex {
		t.Fatalf("script sha256 = %v, want %s", putPy.File, pyHex)
	}

	refBody := "# Invoice Schema\n\n- `vendor`: string\n- `total_cents`: integer\n"
	rec = env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", memberTok, map[string]any{
		"path":         "references/schema.md",
		"content":      refBody,
		"encoding":     "utf8",
		"content_type": "text/markdown; charset=utf-8",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("putSkillFile(references/schema.md) status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	putRef := decodeBody[gen.SkillFilePutResponse](t, rec)
	if putRef.Revision == nil || *putRef.Revision != 3 {
		t.Fatalf("revision after second putSkillFile = %v, want 3", putRef.Revision)
	}

	// Binary asset round-trip via base64 encoding.
	binBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0xFF}
	rec = env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", memberTok, map[string]any{
		"path":     "assets/logo.png",
		"content":  base64.StdEncoding.EncodeToString(binBytes),
		"encoding": "base64",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("putSkillFile(assets/logo.png) status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// 5. listSkillFiles + deterministic bundle digest check
	rec = env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/files", viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listSkillFiles status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodGet, "/api/v1/skills/"+skillID+"/files", rec)
	filesResp := decodeBody[struct {
		Items        []gen.SkillFile `json:"items"`
		Revision     int             `json:"revision"`
		BundleDigest string          `json:"bundle_digest"`
	}](t, rec)
	if filesResp.Revision != 4 || len(filesResp.Items) != 4 {
		t.Fatalf("listSkillFiles rev=%d count=%d, want rev=4 count=4", filesResp.Revision, len(filesResp.Items))
	}
	if !strings.HasPrefix(filesResp.BundleDigest, "sha256:") {
		t.Fatalf("bundle_digest = %q, want sha256:...", filesResp.BundleDigest)
	}

	// 6. getSkillFile exact byte round-trip (UTF-8 and binary base64)
	rec = env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/files/content?path=scripts/summarize.py", viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getSkillFile(scripts/summarize.py) status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodGet, "/api/v1/skills/"+skillID+"/files/content?path=scripts/summarize.py", rec)
	gotPy := decodeBody[gen.SkillFileContent](t, rec)
	if gotPy.Content == nil || *gotPy.Content != pyBody || *gotPy.Sha256 != pyHex {
		t.Fatalf("getSkillFile(scripts/summarize.py) content/sha mismatch: %+v", gotPy)
	}

	rec = env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/files/content?path=assets/logo.png", viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getSkillFile(assets/logo.png) status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	gotBin := decodeBody[gen.SkillFileContent](t, rec)
	if gotBin.Encoding == nil || *gotBin.Encoding != gen.SkillFileContentEncodingBase64 {
		t.Fatalf("binary asset encoding = %v, want base64", gotBin.Encoding)
	}
	decodedBin, err := base64.StdEncoding.DecodeString(*gotBin.Content)
	if err != nil || !bytes.Equal(decodedBin, binBytes) {
		t.Fatalf("binary asset round-trip mismatch: got %x want %x (err=%v)", decodedBin, binBytes, err)
	}

	// 7. attachBotSkill (member attaches account skill to bot `atlas`) + listSkills?bot_id=atlas
	rec = env.do(http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/skills/"+skillID, memberTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("attachBotSkill status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/skills/"+skillID, rec)
	att := decodeBody[gen.BotSkillAttachment](t, rec)
	if att.Attached == nil || !*att.Attached || *att.BotId != acmeAtlasBotID || *att.SkillId != skillID {
		t.Fatalf("unexpected attachBotSkill response: %+v", att)
	}

	rec = env.do(http.MethodGet, "/api/v1/skills?bot_id="+acmeAtlasBotID, viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listSkills?bot_id=atlas status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	botSkills := decodeBody[struct {
		Items []gen.Skill `json:"items"`
	}](t, rec)
	if len(botSkills.Items) != 1 || *botSkills.Items[0].Id != skillID {
		t.Fatalf("listSkills?bot_id=atlas = %+v, want [%s]", botSkills.Items, skillID)
	}

	// 8. approveSkillScript (admin allowed; wrong digest -> 409; exact digest -> 200)
	rec = env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", adminTok, map[string]any{
		"script_path":   "scripts/summarize.py",
		"script_sha256": strings.Repeat("0", 64),
		"runtime":       "python3",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("approveSkillScript wrong digest status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}

	rec = env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", adminTok, map[string]any{
		"script_path":   "scripts/summarize.py",
		"script_sha256": pyHex,
		"runtime":       "python3",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("approveSkillScript status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", rec)
	approval := decodeBody[gen.SkillScriptApproval](t, rec)
	if approval.Id == nil || *approval.ScriptSha256 != pyHex {
		t.Fatalf("unexpected approval: %+v", approval)
	}

	// listSkillFiles now reflects approval.approved = true
	rec = env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/files", viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listSkillFiles after approval status = %d, want 200", rec.Code)
	}
	filesAfterApprove := decodeBody[struct {
		Items []gen.SkillFile `json:"items"`
	}](t, rec)
	approvedSeen := false
	for _, f := range filesAfterApprove.Items {
		if f.Path != nil && *f.Path == "scripts/summarize.py" && f.Approval != nil && f.Approval.Approved != nil && *f.Approval.Approved {
			approvedSeen = true
		}
	}
	if !approvedSeen {
		t.Fatalf("expected scripts/summarize.py to show approval.approved=true in listSkillFiles")
	}

	// 9. revokeSkillScriptApproval (owner allowed -> 204)
	rec = env.do(http.MethodDelete, "/api/v1/skills/"+skillID+"/scripts/approvals/"+*approval.Id, ownerTok, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revokeSkillScriptApproval status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}

	// 10. deleteSkillFile (member deletes references/schema.md -> rev 5)
	rec = env.do(http.MethodDelete, "/api/v1/skills/"+skillID+"/files/content?path=references/schema.md", memberTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("deleteSkillFile status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodDelete, "/api/v1/skills/"+skillID+"/files/content?path=references/schema.md", rec)
	delFile := decodeBody[gen.SkillFileDeleteResponse](t, rec)
	if delFile.Revision == nil || *delFile.Revision != 5 || *delFile.DeletedPath != "references/schema.md" {
		t.Fatalf("unexpected deleteSkillFile response: %+v", delFile)
	}

	// 11. putSkill (owner updates SKILL.md -> rev 6)
	rec = env.do(http.MethodPut, "/api/v1/skills/"+skillID, ownerTok, map[string]any{
		"base_revision": 5,
		"enabled":       true,
		"skill_md":      sampleSkillMDv2,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("putSkill status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPut, "/api/v1/skills/"+skillID, rec)
	updated := decodeBody[gen.Skill](t, rec)
	if *updated.Revision != 6 {
		t.Fatalf("putSkill revision = %d, want 6", *updated.Revision)
	}

	// 12. listSkillRevisions (viewer)
	rec = env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/revisions", viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listSkillRevisions status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodGet, "/api/v1/skills/"+skillID+"/revisions", rec)
	revs := decodeBody[struct {
		Items []gen.SkillRevision `json:"items"`
	}](t, rec)
	if len(revs.Items) != 6 {
		t.Fatalf("listSkillRevisions count = %d, want 6", len(revs.Items))
	}

	// 13. rollbackSkill (owner rolls back to revision 3 with scripts/summarize.py & references/schema.md -> rev 7)
	rec = env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/rollback", ownerTok, map[string]any{
		"target_revision": 3,
		"base_revision":   6,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("rollbackSkill status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPost, "/api/v1/skills/"+skillID+"/rollback", rec)
	rolled := decodeBody[gen.Skill](t, rec)
	if *rolled.Revision != 7 || *rolled.Digest != *putRef.BundleDigest {
		t.Fatalf("rollbackSkill got rev=%d digest=%s, want rev=7 digest=%s", *rolled.Revision, *rolled.Digest, *putRef.BundleDigest)
	}

	// 14. testSkill (validate mode -> 200)
	rec = env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/test", memberTok, map[string]any{
		"mode": "validate",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("testSkill status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPost, "/api/v1/skills/"+skillID+"/test", rec)
	tested := decodeBody[gen.SkillTestResponse](t, rec)
	if tested.Ok == nil || !*tested.Ok || tested.Valid == nil || !*tested.Valid {
		t.Fatalf("testSkill unexpected result: %+v", tested)
	}

	// 15. importSkill (preview + pinned commit import)
	rec = env.do(http.MethodPost, "/api/v1/skills/import", memberTok, map[string]any{
		"url":     "https://github.com/acme/skills/tree/main/invoice",
		"preview": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("importSkill(preview) status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPost, "/api/v1/skills/import", rec)
	prevResp := decodeBody[gen.SkillImportResponse](t, rec)
	if prevResp.CommitSha == nil || *prevResp.CommitSha != pinnedCommitSHA || !*prevResp.ScriptsUnapproved {
		t.Fatalf("unexpected import preview response: %+v", prevResp)
	}

	rec = env.do(http.MethodPost, "/api/v1/skills/import", memberTok, map[string]any{
		"url":        "https://github.com/acme/skills/tree/main/invoice",
		"commit_sha": pinnedCommitSHA,
		"preview":    false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("importSkill(add) status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.validateOpenAPIResponse(http.MethodPost, "/api/v1/skills/import", rec)
	impResp := decodeBody[gen.SkillImportResponse](t, rec)
	if impResp.Id == nil || *impResp.Id == "" || !*impResp.ScriptsUnapproved {
		t.Fatalf("unexpected import add response: %+v", impResp)
	}

	// 16. detachBotSkill (member -> 204, idempotent)
	rec = env.do(http.MethodDelete, "/api/v1/bots/"+acmeAtlasBotID+"/skills/"+skillID, memberTok, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("detachBotSkill status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}

	// 17. deleteSkill (owner -> 204)
	rec = env.do(http.MethodDelete, "/api/v1/skills/"+skillID, ownerTok, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("deleteSkill status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}

	// Verify structured log event api.api_skills emitted without secrets/tokens.
	logs := env.logBuf.String()
	if !strings.Contains(logs, `"msg":"api.api_skills"`) {
		t.Fatalf("expected structured api.api_skills log event, got:\n%s", logs)
	}
	if strings.Contains(logs, ownerTok) || strings.Contains(logs, memberTok) {
		t.Fatalf("bearer token leaked into logs")
	}
}

// TestAC2_ValidationErrors422WithJSONPointer verifies AC-2:
// Given invalid inputs on writes/file operations, responses are 422
// application/problem+json with an accurate RFC 6901 JSON pointer.
func TestAC2_ValidationErrors422WithJSONPointer(t *testing.T) {
	env := setupTestEnv(t, false)
	ownerTok := env.token("owner@acme.test", "acme")
	memberTok := env.token("member@acme.test", "acme")

	// Seed one valid skill for skill-scoped validation tests.
	rec := env.do(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"source":   "authored",
		"skill_md": sampleSkillMD,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("seed skill failed: %d %s", rec.Code, rec.Body.String())
	}
	skillID := *decodeBody[gen.Skill](t, rec).Id

	assert422 := func(name, method, target, tok string, body any, wantPointer string) {
		t.Helper()
		r := env.do(method, target, tok, body)
		if r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status = %d, want 422; body=%s", name, r.Code, r.Body.String())
		}
		if ct := r.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
			t.Fatalf("%s: Content-Type = %q, want %s", name, ct, httpx.ContentTypeProblemJSON)
		}
		prob := decodeBody[httpx.Problem](t, r)
		if prob.Pointer != wantPointer {
			t.Fatalf("%s: pointer = %q, want %q (problem=%+v)", name, prob.Pointer, wantPointer, prob)
		}
	}

	assert422("create missing SKILL.md", http.MethodPost, "/api/v1/skills", memberTok, map[string]any{"source": "authored"}, "/skill_md")
	assert422("create invalid frontmatter", http.MethodPost, "/api/v1/skills", memberTok, map[string]any{"skill_md": "no frontmatter here"}, "/skill_md")
	assert422("create invalid source", http.MethodPost, "/api/v1/skills", memberTok, map[string]any{"source": "bogus", "skill_md": sampleSkillMD}, "/source")
	assert422("create invalid scope", http.MethodPost, "/api/v1/skills", memberTok, map[string]any{"scope": "global", "skill_md": sampleSkillMD}, "/scope")
	assert422("import missing url", http.MethodPost, "/api/v1/skills/import", memberTok, map[string]any{"preview": true}, "/url")
	assert422("import non-github url", http.MethodPost, "/api/v1/skills/import", memberTok, map[string]any{"url": "http://evil.invalid/repo"}, "/url")
	assert422("put empty body", http.MethodPut, "/api/v1/skills/"+skillID, memberTok, map[string]any{}, "/skill_md")
	assert422("rollback missing target_revision", http.MethodPost, "/api/v1/skills/"+skillID+"/rollback", memberTok, map[string]any{}, "/target_revision")
	assert422("test invalid mode", http.MethodPost, "/api/v1/skills/"+skillID+"/test", memberTok, map[string]any{"mode": "shell"}, "/mode")

	// CR-003 path traversal & >10 MiB bundle rejection & SKILL.md delete refusal.
	assert422("putSkillFile path traversal", http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", memberTok, map[string]any{
		"path": "../escape.py", "content": "print(1)",
	}, "/path")
	assert422("putSkillFile outside allowlist", http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", memberTok, map[string]any{
		"path": "secrets/creds.txt", "content": "nope",
	}, "/path")
	assert422("getSkillFile path traversal", http.MethodGet, "/api/v1/skills/"+skillID+"/files/content?path=../../etc/passwd", memberTok, nil, "/path")
	assert422("deleteSkillFile refuses SKILL.md", http.MethodDelete, "/api/v1/skills/"+skillID+"/files/content?path=SKILL.md", memberTok, nil, "/path")

	oversized := strings.Repeat("A", int(skillfiles.MaxBundleBytes)+1)
	assert422("putSkillFile >10MiB rejected", http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", memberTok, map[string]any{
		"path": "references/huge.md", "content": oversized,
	}, "/content")

	assert422("approveSkillScript invalid path", http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", ownerTok, map[string]any{
		"script_path": "references/not-a-script.md", "script_sha256": strings.Repeat("a", 64), "runtime": "python3",
	}, "/script_path")
	assert422("approveSkillScript invalid runtime", http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", ownerTok, map[string]any{
		"script_path": "scripts/run.py", "script_sha256": strings.Repeat("a", 64), "runtime": "ruby",
	}, "/runtime")

	// Defect #1 (TOCTOU prevention): script_sha256 MUST be non-empty valid hex SHA-256.
	putScriptRec := env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", ownerTok, map[string]any{
		"path": "scripts/check.py", "content": "print('checked')\n", "executable": true,
	})
	if putScriptRec.Code != http.StatusOK {
		t.Fatalf("seed check.py: %d %s", putScriptRec.Code, putScriptRec.Body.String())
	}
	assert422("approveSkillScript omitted script_sha256", http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", ownerTok, map[string]any{
		"script_path": "scripts/check.py", "runtime": "python3",
	}, "/script_sha256")
	assert422("approveSkillScript blank script_sha256", http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", ownerTok, map[string]any{
		"script_path": "scripts/check.py", "script_sha256": "   ", "runtime": "python3",
	}, "/script_sha256")
	assert422("approveSkillScript malformed script_sha256", http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", ownerTok, map[string]any{
		"script_path": "scripts/check.py", "script_sha256": "not-a-valid-sha256", "runtime": "python3",
	}, "/script_sha256")
	mismatchRec := env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", ownerTok, map[string]any{
		"script_path": "scripts/check.py", "script_sha256": strings.Repeat("0", 64), "runtime": "python3",
	})
	if mismatchRec.Code != http.StatusConflict {
		t.Fatalf("approveSkillScript mismatched digest = %d, want 409; body=%s", mismatchRec.Code, mismatchRec.Body.String())
	}

	// Optimistic concurrency CAS mismatch returns 409 Conflict.
	rec = env.do(http.MethodPut, "/api/v1/skills/"+skillID, memberTok, map[string]any{
		"base_revision": 99,
		"skill_md":      sampleSkillMDv2,
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("CAS mismatch status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
}

// TestAC3_OpenAPISpecOperationsImplementedAndContractMatches verifies AC-3:
// api/openapi/hugo.v1.yaml defines all 17 skills operations marked
// x-status: implemented and x-ticket: API-SKILLS with exact Casbin x-authz rules.
func TestAC3_OpenAPISpecOperationsImplementedAndContractMatches(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	ops := gen.OperationsFromSpec(spec)

	expected := map[gen.OperationKey]struct {
		opID string
		obj  string
		act  string
	}{
		{Method: http.MethodGet, Path: "/api/v1/skills"}:                                             {"listSkills", "skill", "read"},
		{Method: http.MethodPost, Path: "/api/v1/skills"}:                                            {"createSkill", "skill", "write"},
		{Method: http.MethodPost, Path: "/api/v1/skills/import"}:                                     {"importSkill", "skill", "write"},
		{Method: http.MethodGet, Path: "/api/v1/skills/{skillId}"}:                                   {"getSkill", "skill", "read"},
		{Method: http.MethodPut, Path: "/api/v1/skills/{skillId}"}:                                   {"putSkill", "skill", "write"},
		{Method: http.MethodDelete, Path: "/api/v1/skills/{skillId}"}:                                {"deleteSkill", "skill", "write"},
		{Method: http.MethodGet, Path: "/api/v1/skills/{skillId}/revisions"}:                         {"listSkillRevisions", "skill", "read"},
		{Method: http.MethodPost, Path: "/api/v1/skills/{skillId}/rollback"}:                         {"rollbackSkill", "skill", "write"},
		{Method: http.MethodPost, Path: "/api/v1/skills/{skillId}/test"}:                             {"testSkill", "skill", "write"},
		{Method: http.MethodGet, Path: "/api/v1/skills/{skillId}/files"}:                             {"listSkillFiles", "skill", "read"},
		{Method: http.MethodGet, Path: "/api/v1/skills/{skillId}/files/content"}:                     {"getSkillFile", "skill", "read"},
		{Method: http.MethodPut, Path: "/api/v1/skills/{skillId}/files/content"}:                     {"putSkillFile", "skill", "write"},
		{Method: http.MethodDelete, Path: "/api/v1/skills/{skillId}/files/content"}:                  {"deleteSkillFile", "skill", "write"},
		{Method: http.MethodPost, Path: "/api/v1/skills/{skillId}/scripts/approvals"}:                {"approveSkillScript", "skill", "admin"},
		{Method: http.MethodDelete, Path: "/api/v1/skills/{skillId}/scripts/approvals/{approvalId}"}: {"revokeSkillScriptApproval", "skill", "admin"},
		{Method: http.MethodPut, Path: "/api/v1/bots/{botId}/skills/{skillId}"}:                      {"attachBotSkill", "skill", "write"},
		{Method: http.MethodDelete, Path: "/api/v1/bots/{botId}/skills/{skillId}"}:                   {"detachBotSkill", "skill", "write"},
	}

	for key, want := range expected {
		op, ok := ops[key]
		if !ok {
			t.Fatalf("missing OpenAPI operation %s %s", key.Method, key.Path)
		}
		if !strings.EqualFold(op.OperationID, want.opID) {
			t.Fatalf("%s %s operationId = %q, want %q (case-insensitive embedded spec)", key.Method, key.Path, op.OperationID, want.opID)
		}
		if op.Status != "implemented" {
			t.Fatalf("%s x-status = %q, want implemented", want.opID, op.Status)
		}
		if op.Ticket != "API-SKILLS" {
			t.Fatalf("%s x-ticket = %q, want API-SKILLS", want.opID, op.Ticket)
		}
		rule, ok := gen.OperationAuthzTable[want.opID]
		if !ok {
			t.Fatalf("%s missing from generated OperationAuthzTable", want.opID)
		}
		if rule.OperationID != want.opID {
			t.Fatalf("OperationAuthzTable[%q].OperationID = %q", want.opID, rule.OperationID)
		}
		if rule.Obj != want.obj || rule.Act != want.act {
			t.Fatalf("%s x-authz = (%s,%s), want (%s,%s)", want.opID, rule.Obj, rule.Act, want.obj, want.act)
		}
	}
}

// TestAC4_CasbinAllowReadWriteAdminForAcmePersonas verifies AC-4:
// Given seeded owner@acme.test (and admin/member/viewer per Casbin policy),
// performing allowed actions on `skill` in org `acme` passes Casbin enforcement.
func TestAC4_CasbinAllowReadWriteAdminForAcmePersonas(t *testing.T) {
	env := setupTestEnv(t, false)
	ownerTok := env.token("owner@acme.test", "acme")
	viewerTok := env.token("viewer@acme.test", "acme")

	// owner@acme.test reads skills -> 200
	rec := env.do(http.MethodGet, "/api/v1/skills", ownerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner@acme.test GET /api/v1/skills = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// owner@acme.test creates skill -> 200
	rec = env.do(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"skill_md": sampleSkillMD,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner@acme.test POST /api/v1/skills = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	skillID := *decodeBody[gen.Skill](t, rec).Id

	// viewer@acme.test reads skill -> 200
	rec = env.do(http.MethodGet, "/api/v1/skills/"+skillID, viewerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer@acme.test GET /api/v1/skills/{id} = %d, want 200", rec.Code)
	}
}

// TestAC5_CasbinDeny403AndCrossTenant404 verifies AC-5:
// Same-tenant callers lacking Casbin permission (approver on skill:read, viewer
// on skill:write, member on skill:admin) receive 403; cross-tenant callers
// (owner@globex.test) receive 404 on every acme object and never see acme data.
func TestAC5_CasbinDeny403AndCrossTenant404(t *testing.T) {
	env := setupTestEnv(t, false)
	ownerTok := env.token("owner@acme.test", "acme")
	memberTok := env.token("member@acme.test", "acme")
	viewerTok := env.token("viewer@acme.test", "acme")
	approverTok := env.token("approver@acme.test", "acme")
	globexTok := env.token("owner@globex.test", "globex")

	// Seed acme skill with script + approval.
	rec := env.do(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"skill_md": sampleSkillMD,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("seed acme skill: %d %s", rec.Code, rec.Body.String())
	}
	skillID := *decodeBody[gen.Skill](t, rec).Id

	scriptBody := "print('ok')\n"
	scriptSum := sha256.Sum256([]byte(scriptBody))
	scriptHex := hex.EncodeToString(scriptSum[:])
	rec = env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", ownerTok, map[string]any{
		"path": "scripts/summarize.py", "content": scriptBody, "executable": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("seed script file: %d %s", rec.Code, rec.Body.String())
	}
	rec = env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", ownerTok, map[string]any{
		"script_path": "scripts/summarize.py", "script_sha256": scriptHex, "runtime": "python3",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("seed script approval: %d %s", rec.Code, rec.Body.String())
	}
	approvalID := *decodeBody[gen.SkillScriptApproval](t, rec).Id

	// 1. approver@acme.test lacks skill:read -> 403 on all read endpoints
	for _, path := range []string{
		"/api/v1/skills",
		"/api/v1/skills/" + skillID,
		"/api/v1/skills/" + skillID + "/revisions",
		"/api/v1/skills/" + skillID + "/files",
		"/api/v1/skills/" + skillID + "/files/content?path=SKILL.md",
	} {
		r := env.do(http.MethodGet, path, approverTok, nil)
		if r.Code != http.StatusForbidden {
			t.Fatalf("approver GET %s = %d, want 403; body=%s", path, r.Code, r.Body.String())
		}
	}

	// 2. viewer@acme.test lacks skill:write -> 403 on all write endpoints
	writeCases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/skills", map[string]any{"skill_md": sampleSkillMD}},
		{http.MethodPost, "/api/v1/skills/import", map[string]any{"url": "https://github.com/acme/skills"}},
		{http.MethodPut, "/api/v1/skills/" + skillID, map[string]any{"skill_md": sampleSkillMDv2}},
		{http.MethodDelete, "/api/v1/skills/" + skillID, nil},
		{http.MethodPost, "/api/v1/skills/" + skillID + "/rollback", map[string]any{"target_revision": 1}},
		{http.MethodPost, "/api/v1/skills/" + skillID + "/test", map[string]any{"mode": "validate"}},
		{http.MethodPut, "/api/v1/skills/" + skillID + "/files/content", map[string]any{"path": "references/a.md", "content": "hi"}},
		{http.MethodDelete, "/api/v1/skills/" + skillID + "/files/content?path=scripts/summarize.py", nil},
		{http.MethodPut, "/api/v1/bots/" + acmeAtlasBotID + "/skills/" + skillID, nil},
		{http.MethodDelete, "/api/v1/bots/" + acmeAtlasBotID + "/skills/" + skillID, nil},
	}
	for _, tc := range writeCases {
		r := env.do(tc.method, tc.path, viewerTok, tc.body)
		if r.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s = %d, want 403; body=%s", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// 3. member@acme.test lacks skill:admin -> 403 on script approval & revoke
	r := env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", memberTok, map[string]any{
		"script_path": "scripts/summarize.py", "runtime": "python3",
	})
	if r.Code != http.StatusForbidden {
		t.Fatalf("member approveSkillScript = %d, want 403; body=%s", r.Code, r.Body.String())
	}
	r = env.do(http.MethodDelete, "/api/v1/skills/"+skillID+"/scripts/approvals/"+approvalID, memberTok, nil)
	if r.Code != http.StatusForbidden {
		t.Fatalf("member revokeSkillScriptApproval = %d, want 403; body=%s", r.Code, r.Body.String())
	}

	// 4. owner@globex.test cross-tenant isolation -> 404 on every acme object & empty list
	rec = env.do(http.MethodGet, "/api/v1/skills", globexTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("globex listSkills = %d, want 200", rec.Code)
	}
	globexList := decodeBody[struct {
		Items []gen.Skill `json:"items"`
	}](t, rec)
	if len(globexList.Items) != 0 {
		t.Fatalf("globex listSkills leaked %d acme skills", len(globexList.Items))
	}

	crossTenantCases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/skills/" + skillID, nil},
		{http.MethodPut, "/api/v1/skills/" + skillID, map[string]any{"skill_md": sampleSkillMDv2}},
		{http.MethodDelete, "/api/v1/skills/" + skillID, nil},
		{http.MethodGet, "/api/v1/skills/" + skillID + "/revisions", nil},
		{http.MethodPost, "/api/v1/skills/" + skillID + "/rollback", map[string]any{"target_revision": 1}},
		{http.MethodPost, "/api/v1/skills/" + skillID + "/test", map[string]any{"mode": "validate"}},
		{http.MethodGet, "/api/v1/skills/" + skillID + "/files", nil},
		{http.MethodGet, "/api/v1/skills/" + skillID + "/files/content?path=SKILL.md", nil},
		{http.MethodPut, "/api/v1/skills/" + skillID + "/files/content", map[string]any{"path": "references/leak.md", "content": "x"}},
		{http.MethodDelete, "/api/v1/skills/" + skillID + "/files/content?path=scripts/summarize.py", nil},
		{http.MethodPost, "/api/v1/skills/" + skillID + "/scripts/approvals", map[string]any{"script_path": "scripts/summarize.py", "runtime": "python3"}},
		{http.MethodDelete, "/api/v1/skills/" + skillID + "/scripts/approvals/" + approvalID, nil},
		{http.MethodPut, "/api/v1/bots/" + globexBotID + "/skills/" + skillID, nil},
		{http.MethodDelete, "/api/v1/bots/" + globexBotID + "/skills/" + skillID, nil},
		{http.MethodPut, "/api/v1/bots/" + acmeAtlasBotID + "/skills/" + skillID, nil},
	}
	for _, tc := range crossTenantCases {
		res := env.do(tc.method, tc.path, globexTok, tc.body)
		if res.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant globex %s %s = %d, want 404; body=%s", tc.method, tc.path, res.Code, res.Body.String())
		}
	}
}

// TestAC6_VerifyTokenFlowOfflineQueueAndForward503 verifies AC-6:
// Token minted for owner@acme.test calls GET /api/v1/skills (200 JSON +
// X-Hugo-Version), config writes enqueue cloud-to-bot commands when offline,
// testSkill forwards live (200) or returns 503 bot_offline when bot is offline,
// and Idempotency-Key replays without duplicating mutations.
func TestAC6_VerifyTokenFlowOfflineQueueAndForward503(t *testing.T) {
	env := setupTestEnv(t, true)
	ownerTok := env.token("owner@acme.test", "acme")

	// Mint token flow (matches AC-6 Verify: GET /api/v1/skills with owner@acme.test token).
	rec := env.do(http.MethodGet, "/api/v1/skills", ownerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/skills = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Hugo-Version") == "" {
		t.Fatalf("expected X-Hugo-Version header on response")
	}

	// Idempotent createSkill enqueues skill.create exactly once.
	idemHeader := map[string]string{"Idempotency-Key": "create-skill-idem-001"}
	rec1 := env.do(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"bot_id":   acmeAtlasBotID,
		"skill_md": sampleSkillMD,
	}, idemHeader)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first createSkill = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
	}
	rec2 := env.do(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"bot_id":   acmeAtlasBotID,
		"skill_md": sampleSkillMD,
	}, idemHeader)
	if rec2.Code != http.StatusOK || rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("idempotent replay mismatch: %d %s vs %d %s", rec1.Code, rec1.Body.String(), rec2.Code, rec2.Body.String())
	}
	skillID := *decodeBody[gen.Skill](t, rec1).Id

	// Trigger additional config writes to verify offline command queueing.
	runPy := "print('run')\n"
	runSum := sha256.Sum256([]byte(runPy))
	runHex := hex.EncodeToString(runSum[:])
	_ = env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", ownerTok, map[string]any{
		"path": "scripts/run.py", "content": runPy, "executable": true,
	})
	apRec := env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", ownerTok, map[string]any{
		"script_path": "scripts/run.py", "script_sha256": runHex, "runtime": "python3",
	})
	if apRec.Code != http.StatusOK {
		t.Fatalf("approveSkillScript = %d, want 200; body=%s", apRec.Code, apRec.Body.String())
	}
	apID := *decodeBody[gen.SkillScriptApproval](t, apRec).Id
	_ = env.do(http.MethodDelete, "/api/v1/skills/"+skillID+"/scripts/approvals/"+apID, ownerTok, nil)
	_ = env.do(http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/skills/"+skillID, ownerTok, nil)
	_ = env.do(http.MethodDelete, "/api/v1/bots/"+acmeAtlasBotID+"/skills/"+skillID, ownerTok, nil)

	queued := env.commands.List(acmeAccountID, acmeDeviceID)
	wantTypes := []string{
		skillsapi.CmdSkillCreate,
		skillsapi.CmdSkillFilePut,
		skillsapi.CmdSkillScriptApprove,
		skillsapi.CmdSkillScriptRevoke,
		skillsapi.CmdSkillBotAttach,
		skillsapi.CmdSkillBotDetach,
	}
	if len(queued) != len(wantTypes) {
		t.Fatalf("queued commands count = %d, want %d (%v)", len(queued), len(wantTypes), queued)
	}
	for i, wantType := range wantTypes {
		if queued[i].Type != wantType {
			t.Fatalf("queued[%d].Type = %q, want %q", i, queued[i].Type, wantType)
		}
	}

	// testSkill with online bot forwards live via ports.Forwarder.
	rec = env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/test", ownerTok, map[string]any{
		"mode": "live",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("online testSkill = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if env.forwarder.calls != 1 || env.forwarder.lastDev != acmeDeviceID {
		t.Fatalf("forwarder calls=%d dev=%q, want 1 %s", env.forwarder.calls, env.forwarder.lastDev, acmeDeviceID)
	}

	// testSkill with offline bot returns 503 problem+json code=bot_offline.
	env.forwarder.offline = true
	rec = env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/test", ownerTok, map[string]any{
		"mode": "live",
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline testSkill = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	prob := decodeBody[httpx.Problem](t, rec)
	if prob.Code != httpx.CodeBotOffline {
		t.Fatalf("offline problem code = %q, want %q", prob.Code, httpx.CodeBotOffline)
	}
}

// TestAC7_LocalHandlerBotAppliersAndWireCloud verifies AC-7:
// Local bot-side handler (hugod), all 10 bot-side command appliers (including
// idempotent replay and validation rejection), and hugo-cloud WireCloud
// composition with authzenforcer.WireApp all work cleanly from a clean checkout.
func TestAC7_LocalHandlerBotAppliersAndWireCloud(t *testing.T) {
	ctx := context.Background()
	env := setupTestEnv(t, false)

	// 1. Local handler serves requests directly with ports.WithAccount (no cloud commands).
	localH, err := skillsapi.NewLocalHandler(skillsapi.Config{
		Skills:          env.mcpStore.Skills(),
		Revisions:       env.mcpStore.SkillRevisions(),
		Blobs:           env.blobs,
		SkillFiles:      env.capStore.SkillFiles(),
		ScriptApprovals: env.capStore.SkillScriptApprovals(),
		Grants:          env.botsStore.BotGrants(),
		Bots:            env.botsStore.Bots(),
		Commands:        env.commands,
		Clock:           env.clock,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}

	localReq := httptest.NewRequest(http.MethodPost, "/api/v1/skills", bytes.NewBufferString(`{"skill_md":"---\nname: local-skill\ndescription: Local bot skill\n---\n\nRun locally.\n"}`))
	localReq = localReq.WithContext(ports.WithAccount(ctx, acmeAccountID))
	localRec := httptest.NewRecorder()
	localH.CreateSkill(localRec, localReq, gen.CreateSkillParams{})
	if localRec.Code != http.StatusOK {
		t.Fatalf("local CreateSkill = %d, want 200; body=%s", localRec.Code, localRec.Body.String())
	}
	localSkillID := *decodeBody[gen.Skill](t, localRec).Id
	if len(env.commands.List(acmeAccountID, acmeDeviceID)) != 0 {
		t.Fatalf("local mode must not enqueue cloud commands")
	}

	// Local testSkill executes locally without needing a Forwarder.
	testReq := httptest.NewRequest(http.MethodPost, "/api/v1/skills/"+localSkillID+"/test", bytes.NewBufferString(`{"mode":"live"}`))
	testReq = testReq.WithContext(ports.WithAccount(ctx, acmeAccountID))
	testRec := httptest.NewRecorder()
	localH.TestSkill(testRec, testReq, localSkillID, gen.TestSkillParams{})
	if testRec.Code != http.StatusOK {
		t.Fatalf("local TestSkill = %d, want 200; body=%s", testRec.Code, testRec.Body.String())
	}

	// 2. RegisterAppliers registers all 10 bot-side appliers and handles idempotent replay.
	appliers := fakes.NewMemoryAppliers()
	if err := skillsapi.RegisterAppliers(appliers, localH); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	pyContent := "print('applied')\n"
	pySum := sha256.Sum256([]byte(pyContent))
	pyHex := hex.EncodeToString(pySum[:])

	putPayload, _ := json.Marshal(skillsapi.FilePutCommandPayload{
		SkillID:     localSkillID,
		Path:        "scripts/applied.py",
		ContentB64:  base64.StdEncoding.EncodeToString([]byte(pyContent)),
		ContentType: "text/x-python",
		Executable:  true,
		Author:      acmeOwnerID,
	})
	putCmd := ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      1,
		AccountID: acmeAccountID,
		Type:      skillsapi.CmdSkillFilePut,
		Payload:   putPayload,
	}
	res1, err := appliers.Apply(ctx, putCmd)
	if err != nil || res1.Rejected {
		t.Fatalf("apply skill.file.put #1: res=%+v err=%v", res1, err)
	}
	// Replay identical command -> idempotent no-op without extra revision bump.
	res2, err := appliers.Apply(ctx, putCmd)
	if err != nil || res2.Rejected || string(res1.Data) != string(res2.Data) {
		t.Fatalf("apply skill.file.put replay: res1=%+v res2=%+v err=%v", res1, res2, err)
	}

	// Apply script approve, script revoke, bot attach, bot detach, and file delete.
	approvalID := mcpskills.NewULID()
	approvePayload, _ := json.Marshal(skillsapi.ScriptApproveCommandPayload{
		ApprovalID:   approvalID,
		SkillID:      localSkillID,
		ScriptPath:   "scripts/applied.py",
		ScriptSHA256: pyHex,
		Runtime:      "python3",
		ApprovedBy:   acmeOwnerID,
		ApprovedAt:   env.clock.Now(),
	})
	if res, err := appliers.Apply(ctx, ports.Command{
		DeviceID: acmeDeviceID, CSeq: 2, AccountID: acmeAccountID,
		Type: skillsapi.CmdSkillScriptApprove, Payload: approvePayload,
	}); err != nil || res.Rejected {
		t.Fatalf("apply skill.script.approve: res=%+v err=%v", res, err)
	}

	revokePayload, _ := json.Marshal(skillsapi.ScriptRevokeCommandPayload{
		ApprovalID: approvalID, SkillID: localSkillID, RevokedAt: env.clock.Now(),
	})
	if res, err := appliers.Apply(ctx, ports.Command{
		DeviceID: acmeDeviceID, CSeq: 3, AccountID: acmeAccountID,
		Type: skillsapi.CmdSkillScriptRevoke, Payload: revokePayload,
	}); err != nil || res.Rejected {
		t.Fatalf("apply skill.script.revoke: res=%+v err=%v", res, err)
	}

	attachPayload, _ := json.Marshal(skillsapi.BotAttachCommandPayload{
		BotID: acmeAtlasBotID, SkillID: localSkillID, Author: acmeOwnerID,
	})
	if res, err := appliers.Apply(ctx, ports.Command{
		DeviceID: acmeDeviceID, CSeq: 4, AccountID: acmeAccountID,
		Type: skillsapi.CmdSkillBotAttach, Payload: attachPayload,
	}); err != nil || res.Rejected {
		t.Fatalf("apply skill.bot.attach: res=%+v err=%v", res, err)
	}

	detachPayload, _ := json.Marshal(skillsapi.BotDetachCommandPayload{
		BotID: acmeAtlasBotID, SkillID: localSkillID, Author: acmeOwnerID,
	})
	if res, err := appliers.Apply(ctx, ports.Command{
		DeviceID: acmeDeviceID, CSeq: 5, AccountID: acmeAccountID,
		Type: skillsapi.CmdSkillBotDetach, Payload: detachPayload,
	}); err != nil || res.Rejected {
		t.Fatalf("apply skill.bot.detach: res=%+v err=%v", res, err)
	}

	delPayload, _ := json.Marshal(skillsapi.FileDeleteCommandPayload{
		SkillID: localSkillID, Path: "scripts/applied.py", Author: acmeOwnerID,
	})
	if res, err := appliers.Apply(ctx, ports.Command{
		DeviceID: acmeDeviceID, CSeq: 6, AccountID: acmeAccountID,
		Type: skillsapi.CmdSkillFileDelete, Payload: delPayload,
	}); err != nil || res.Rejected {
		t.Fatalf("apply skill.file.delete: res=%+v err=%v", res, err)
	}

	// Path traversal payload is permanently rejected (Rejected: true, err: nil).
	badPayload, _ := json.Marshal(skillsapi.FilePutCommandPayload{
		SkillID: localSkillID, Path: "../evil.sh", ContentB64: base64.StdEncoding.EncodeToString([]byte("nope")),
	})
	badRes, err := appliers.Apply(ctx, ports.Command{
		DeviceID: acmeDeviceID, CSeq: 7, AccountID: acmeAccountID,
		Type: skillsapi.CmdSkillFilePut, Payload: badPayload,
	})
	if err != nil || !badRes.Rejected {
		t.Fatalf("traversal command should be permanently rejected: res=%+v err=%v", badRes, err)
	}

	// 3. WireCloud composes onto app.App alongside authzenforcer.WireApp cleanly.
	cloudApp, err := app.New(ctx, app.Config{
		Role: app.RoleAPI,
		Env:  "ci",
	},
		app.WithSecrets(fakes.NewMemorySecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKey,
		})),
		app.WithClock(env.clock),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", env.core)
				a.Repos.Register("skills", env.mcpStore.Skills())
				a.Repos.Register("skill_revisions", env.mcpStore.SkillRevisions())
				a.Repos.Register(capabilities.RepoNameSkillFiles, env.capStore.SkillFiles())
				a.Repos.Register(capabilities.RepoNameSkillScriptApprovals, env.capStore.SkillScriptApprovals())
			},
			enforcer.WireApp,
			skillsapi.WireCloud,
		),
	)
	if err != nil {
		t.Fatalf("app.New with WireCloud: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	ownerTok := env.token("owner@acme.test", "acme")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/skills", nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	rec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("WireCloud GET /api/v1/skills = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// /api/v1/me still delegates cleanly to authzenforcer's wrapped meServer.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+ownerTok)
	meRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("WireCloud GET /api/v1/me = %d, want 200; body=%s", meRec.Code, meRec.Body.String())
	}

	// Unimplemented planned route still returns 501.
	planReq := httptest.NewRequest(http.MethodGet, "/api/v1/computers", nil)
	planReq.Header.Set("Authorization", "Bearer "+ownerTok)
	planRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(planRec, planReq)
	if planRec.Code != http.StatusNotImplemented {
		t.Fatalf("WireCloud GET /api/v1/computers = %d, want 501; body=%s", planRec.Code, planRec.Body.String())
	}
}

// TestAC1_BotSkillCursorPaginationDifferentNameAndIDOrder verifies cursor
// pagination on GET /api/v1/skills?bot_id=... when ULID ID order differs from
// alphabetical skill name order across both bot-owned and grant-attached skills.
func TestAC1_BotSkillCursorPaginationDifferentNameAndIDOrder(t *testing.T) {
	env := setupTestEnv(t, false)
	ownerTok := env.token("owner@acme.test", "acme")

	skillMDWithName := func(name string) string {
		return fmt.Sprintf("---\nname: %s\ndescription: Skill %s\n---\n\n## Inputs\nNone.\n\n## Steps\n1. Run.\n\n## How to check\nDone.\n\n## Return\nOK.\n\n## If something fails\nStop.\n", name, name)
	}

	// Create 4 skills in creation order (strictly increasing ULIDs) whose
	// alphabetical names are deliberately out of ULID order:
	//   zulu-triage (bot-owned) < alpha-audit (grant-attached) < mike-sync (bot-owned) < bravo-check (grant-attached).
	specs := []struct {
		name     string
		botOwned bool
	}{
		{"zulu-triage", true},
		{"alpha-audit", false},
		{"mike-sync", true},
		{"bravo-check", false},
	}

	wantIDs := make([]string, 0, len(specs))
	for _, sp := range specs {
		body := map[string]any{
			"source":   "authored",
			"skill_md": skillMDWithName(sp.name),
		}
		if sp.botOwned {
			body["bot_id"] = acmeAtlasBotID
		}
		rec := env.do(http.MethodPost, "/api/v1/skills", ownerTok, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("create %s: %d %s", sp.name, rec.Code, rec.Body.String())
		}
		id := *decodeBody[gen.Skill](t, rec).Id
		if !sp.botOwned {
			att := env.do(http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/skills/"+id, ownerTok, nil)
			if att.Code != http.StatusOK {
				t.Fatalf("attach %s: %d %s", sp.name, att.Code, att.Body.String())
			}
		}
		wantIDs = append(wantIDs, id)
	}

	for _, pageSize := range []int{1, 2} {
		var gotIDs []string
		seen := make(map[string]bool)
		cursor := ""
		for page := 0; page < 10; page++ {
			target := fmt.Sprintf("/api/v1/skills?bot_id=%s&limit=%d", acmeAtlasBotID, pageSize)
			if cursor != "" {
				target += "&cursor=" + url.QueryEscape(cursor)
			}
			rec := env.do(http.MethodGet, target, ownerTok, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("limit=%d page=%d status=%d body=%s", pageSize, page, rec.Code, rec.Body.String())
			}
			resp := decodeBody[struct {
				Items      []gen.Skill `json:"items"`
				NextCursor *string     `json:"next_cursor"`
			}](t, rec)
			for _, item := range resp.Items {
				id := *item.Id
				if seen[id] {
					t.Fatalf("limit=%d duplicate skill id %s returned across cursor pages", pageSize, id)
				}
				seen[id] = true
				gotIDs = append(gotIDs, id)
			}
			if resp.NextCursor == nil || *resp.NextCursor == "" {
				break
			}
			cursor = *resp.NextCursor
		}
		if len(gotIDs) != len(wantIDs) {
			t.Fatalf("limit=%d paged %d skills (%v), want %d (%v)", pageSize, len(gotIDs), gotIDs, len(wantIDs), wantIDs)
		}
		for i := 1; i < len(gotIDs); i++ {
			if !(gotIDs[i-1] < gotIDs[i]) {
				t.Fatalf("limit=%d results not in ascending ID order: %v", pageSize, gotIDs)
			}
		}
		for _, wantID := range wantIDs {
			if !seen[wantID] {
				t.Fatalf("limit=%d skipped skill %s (got %v)", pageSize, wantID, gotIDs)
			}
		}
	}
}

// TestAC1_ConcurrentBundleUpdatesNeverLoseWrites verifies that omitting
// base_revision on PutSkillFile, DeleteSkillFile, metadata-only PutSkill, and
// bot-side file appliers never silently clobbers concurrent bundle edits.
func TestAC1_ConcurrentBundleUpdatesNeverLoseWrites(t *testing.T) {
	env := setupTestEnv(t, false)
	ownerTok := env.token("owner@acme.test", "acme")
	memberTok := env.token("member@acme.test", "acme")

	// Seed a skill with an initial reference file.
	rec := env.do(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"bot_id":   acmeAtlasBotID,
		"source":   "authored",
		"skill_md": sampleSkillMD,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create skill: %d %s", rec.Code, rec.Body.String())
	}
	skillID := *decodeBody[gen.Skill](t, rec).Id

	// 1. Repeated concurrent PutSkillFile pairs omitting base_revision must
	// never lose a write: whenever both succeed (200), both files must exist in
	// the latest revision; otherwise the losing concurrent write gets 409 Conflict
	// while the winning file remains intact.
	var sawConflict int
	for round := 0; round < 10; round++ {
		pathA := fmt.Sprintf("references/a-%02d.md", round)
		pathB := fmt.Sprintf("references/b-%02d.md", round)

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		var codeA, codeB int
		go func() {
			defer wg.Done()
			<-start
			r := env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", ownerTok, map[string]any{
				"path": pathA, "content": fmt.Sprintf("content A %d\n", round),
			})
			codeA = r.Code
		}()
		go func() {
			defer wg.Done()
			<-start
			r := env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", memberTok, map[string]any{
				"path": pathB, "content": fmt.Sprintf("content B %d\n", round),
			})
			codeB = r.Code
		}()
		close(start)
		wg.Wait()

		if codeA != http.StatusOK && codeA != http.StatusConflict {
			t.Fatalf("round %d: pathA unexpected status %d", round, codeA)
		}
		if codeB != http.StatusOK && codeB != http.StatusConflict {
			t.Fatalf("round %d: pathB unexpected status %d", round, codeB)
		}
		if codeA != http.StatusOK && codeB != http.StatusOK {
			t.Fatalf("round %d: neither concurrent write succeeded (codeA=%d, codeB=%d)", round, codeA, codeB)
		}
		if codeA == http.StatusConflict || codeB == http.StatusConflict {
			sawConflict++
		}

		// List files at latest revision and verify EVERY 200-returning write survived!
		listRec := env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/files?limit=100", ownerTok, nil)
		if listRec.Code != http.StatusOK {
			t.Fatalf("round %d: list files = %d %s", round, listRec.Code, listRec.Body.String())
		}
		filesResp := decodeBody[struct {
			Items []gen.SkillFile `json:"items"`
		}](t, listRec)
		present := make(map[string]bool, len(filesResp.Items))
		for _, f := range filesResp.Items {
			present[*f.Path] = true
		}
		if codeA == http.StatusOK && !present[pathA] {
			t.Fatalf("round %d: LOST WRITE! %s returned 200 but vanished after concurrent update (codeB=%d, files=%v)", round, pathA, codeB, present)
		}
		if codeB == http.StatusOK && !present[pathB] {
			t.Fatalf("round %d: LOST WRITE! %s returned 200 but vanished after concurrent update (codeA=%d, files=%v)", round, pathB, codeA, present)
		}
	}
	_ = sawConflict

	// 2. Concurrent metadata-only PutSkill (omitting base_revision) vs PutSkillFile
	// must NEVER lose the file write.
	for round := 0; round < 6; round++ {
		pathM := fmt.Sprintf("references/meta-race-%02d.md", round)
		enabledVal := round%2 == 0
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		var codeFile, codeMeta int
		go func() {
			defer wg.Done()
			<-start
			r := env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", ownerTok, map[string]any{
				"path": pathM, "content": "must not be clobbered\n",
			})
			codeFile = r.Code
		}()
		go func() {
			defer wg.Done()
			<-start
			r := env.do(http.MethodPut, "/api/v1/skills/"+skillID, memberTok, map[string]any{
				"enabled": enabledVal,
			})
			codeMeta = r.Code
		}()
		close(start)
		wg.Wait()

		if codeFile != http.StatusOK && codeFile != http.StatusConflict {
			t.Fatalf("meta-race %d: file put status=%d", round, codeFile)
		}
		if codeMeta != http.StatusOK && codeMeta != http.StatusConflict {
			t.Fatalf("meta-race %d: metadata put status=%d", round, codeMeta)
		}
		if codeFile == http.StatusOK {
			getRec := env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/files/content?path="+url.QueryEscape(pathM), ownerTok, nil)
			if getRec.Code != http.StatusOK {
				t.Fatalf("meta-race %d: LOST WRITE! %s returned 200 then metadata-only PutSkill (%d) erased it (GET=%d)", round, pathM, codeMeta, getRec.Code)
			}
		}
	}

	// 2b. Concurrent DeleteSkillFile (omitting base_revision) vs PutSkillFile
	// must NEVER lose a newly added file.
	for round := 0; round < 6; round++ {
		delTarget := fmt.Sprintf("references/del-seed-%02d.md", round)
		addTarget := fmt.Sprintf("references/del-race-add-%02d.md", round)
		seedRec := env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", ownerTok, map[string]any{
			"path": delTarget, "content": "seed to delete\n",
		})
		if seedRec.Code != http.StatusOK {
			t.Fatalf("del-race %d: seed %s = %d", round, delTarget, seedRec.Code)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		var codeDel, codeAdd int
		go func() {
			defer wg.Done()
			<-start
			r := env.do(http.MethodDelete, "/api/v1/skills/"+skillID+"/files/content?path="+url.QueryEscape(delTarget), ownerTok, nil)
			codeDel = r.Code
		}()
		go func() {
			defer wg.Done()
			<-start
			r := env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", memberTok, map[string]any{
				"path": addTarget, "content": "concurrently added\n",
			})
			codeAdd = r.Code
		}()
		close(start)
		wg.Wait()

		if codeDel != http.StatusOK && codeDel != http.StatusConflict {
			t.Fatalf("del-race %d: delete status=%d", round, codeDel)
		}
		if codeAdd != http.StatusOK && codeAdd != http.StatusConflict {
			t.Fatalf("del-race %d: add status=%d", round, codeAdd)
		}
		if codeAdd == http.StatusOK {
			getRec := env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/files/content?path="+url.QueryEscape(addTarget), ownerTok, nil)
			if getRec.Code != http.StatusOK {
				t.Fatalf("del-race %d: LOST WRITE! %s returned 200 then DeleteSkillFile (%d) erased it (GET=%d)", round, addTarget, codeDel, getRec.Code)
			}
		}
	}

	// 3. Concurrent bot-side file appliers retry CAS cleanly so BOTH commands succeed
	// and BOTH files exist in the final bundle without losing writes.
	appliers := fakes.NewMemoryAppliers()
	if err := skillsapi.RegisterAppliers(appliers, env.handler); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}
	ctx := ports.WithAccount(context.Background(), acmeAccountID)
	payload1, _ := json.Marshal(skillsapi.FilePutCommandPayload{
		SkillID:    skillID,
		Path:       "references/cmd-race-1.md",
		ContentB64: base64.StdEncoding.EncodeToString([]byte("cmd 1\n")),
		Author:     acmeOwnerID,
	})
	payload2, _ := json.Marshal(skillsapi.FilePutCommandPayload{
		SkillID:    skillID,
		Path:       "references/cmd-race-2.md",
		ContentB64: base64.StdEncoding.EncodeToString([]byte("cmd 2\n")),
		Author:     acmeOwnerID,
	})

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	var res1, res2 ports.CommandResult
	var err1, err2 error
	go func() {
		defer wg.Done()
		<-start
		res1, err1 = appliers.Apply(ctx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 101, AccountID: acmeAccountID,
			Type: skillsapi.CmdSkillFilePut, Payload: payload1,
		})
	}()
	go func() {
		defer wg.Done()
		<-start
		res2, err2 = appliers.Apply(ctx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 102, AccountID: acmeAccountID,
			Type: skillsapi.CmdSkillFilePut, Payload: payload2,
		})
	}()
	close(start)
	wg.Wait()

	if err1 != nil || res1.Rejected {
		t.Fatalf("concurrent applier 1 failed: res=%+v err=%v", res1, err1)
	}
	if err2 != nil || res2.Rejected {
		t.Fatalf("concurrent applier 2 failed: res=%+v err=%v", res2, err2)
	}
	for _, p := range []string{"references/cmd-race-1.md", "references/cmd-race-2.md"} {
		getRec := env.do(http.MethodGet, "/api/v1/skills/"+skillID+"/files/content?path="+url.QueryEscape(p), ownerTok, nil)
		if getRec.Code != http.StatusOK {
			t.Fatalf("concurrent applier lost file %s: status=%d body=%s", p, getRec.Code, getRec.Body.String())
		}
	}
}

// TestAC7_WireCloudDefaultSQLDeviceResolver verifies that WireCloud wires a
// default tenant-scoped SQL DeviceResolver resolving botID -> bots.computer_id
// -> computers.device_id -> active devices, falling back to active bot_leases,
// fanning out account-scoped commands across active account devices, and NEVER
// passing synthetic "account:..." or raw botID strings to Commands.Enqueue.
func TestAC7_WireCloudDefaultSQLDeviceResolver(t *testing.T) {
	env := setupTestEnv(t, false)
	ctx := context.Background()
	now := env.clock.Now().UTC()

	const (
		acmeDev1      = "01J0000000000000000000D0V1"
		acmeDev2      = "01J0000000000000000000D0V2"
		acmeDevRev    = "01J0000000000000000000D0VR"
		globexDev1    = "01J0000000000000000000D0VG"
		acmeComp1     = "01J0000000000000000000C0P1"
		acmeBotNoComp = "01J0000000000000000000B0T3"
		acmeBotLeased = "01J0000000000000000000B0T4"
	)

	// Seed real devices, computers, bot links, and bot_leases in core.DB().
	db := env.core.DB()
	revokedAt := now.Add(-time.Hour)
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{acmeDev1, acmeAccountID, "acme-box-1", "companion", []byte("pk1"), now, nil, now},
		},
		{
			`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{acmeDev2, acmeAccountID, "acme-host-2", "host", []byte("pk2"), now.Add(-time.Minute), nil, now},
		},
		{
			`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{acmeDevRev, acmeAccountID, "acme-revoked", "host", []byte("pk3"), now, &revokedAt, now},
		},
		{
			`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{globexDev1, globexAccountID, "globex-box-1", "companion", []byte("pkg"), now, nil, now},
		},
		{
			`INSERT INTO computers (id, account_id, name, provider, size, state, role, always_on, device_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{acmeComp1, acmeAccountID, "atlas-comp", "docker", "small", "running", "primary", true, acmeDev1, now},
		},
		{
			`UPDATE bots SET computer_id = ? WHERE id = ? AND account_id = ?`,
			[]any{acmeComp1, acmeAtlasBotID, acmeAccountID},
		},
	} {
		if err := db.Exec(stmt.sql, stmt.args...).Error; err != nil {
			t.Fatalf("seed SQL (%s): %v", stmt.sql, err)
		}
	}

	// Seed a bot without a computer and a bot backed by an active writer lease.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	for _, b := range []bots.Bot{
		{
			ID: acmeBotNoComp, AccountID: acmeAccountID, Name: "Unassigned Bot",
			Instructions: "No computer.", Models: bots.JSON(`{}`),
			Placement: "local", ApprovalMode: "supervised", MemoryOn: true, Version: 1, CreatedAt: now,
		},
		{
			ID: acmeBotLeased, AccountID: acmeAccountID, Name: "Leased Bot",
			Instructions: "Active lease.", Models: bots.JSON(`{}`),
			Placement: "local", ApprovalMode: "supervised", MemoryOn: true, Version: 1, CreatedAt: now,
		},
	} {
		if err := env.botsStore.Bots().Put(acmeCtx, b); err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}
	if err := db.Exec(`
		CREATE TABLE IF NOT EXISTS bot_leases (
			bot_id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			device_id TEXT NOT NULL,
			fence INTEGER NOT NULL,
			expires_at DATETIME NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create bot_leases table: %v", err)
	}
	if err := db.Exec(
		`INSERT INTO bot_leases (bot_id, account_id, device_id, fence, expires_at) VALUES (?, ?, ?, ?, ?)`,
		acmeBotLeased, acmeAccountID, acmeDev2, int64(1), now.Add(time.Hour),
	).Error; err != nil {
		t.Fatalf("seed bot_lease: %v", err)
	}

	wireCommands := fakes.NewMemoryCommands(env.clock)
	wireForwarder := &fakeForwarder{}

	cloudApp, err := app.New(ctx, app.Config{
		Role: app.RoleAPI,
		Env:  "ci",
	},
		app.WithSecrets(fakes.NewMemorySecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKey,
		})),
		app.WithClock(env.clock),
		app.WithRegistrations(
			func(a *app.App) {
				a.Commands = wireCommands
				a.Forwarder = wireForwarder
				a.Repos.Register("core.store", env.core)
				a.Repos.Register("skills", env.mcpStore.Skills())
				a.Repos.Register("skill_revisions", env.mcpStore.SkillRevisions())
				a.Repos.Register(capabilities.RepoNameSkillFiles, env.capStore.SkillFiles())
				a.Repos.Register(capabilities.RepoNameSkillScriptApprovals, env.capStore.SkillScriptApprovals())
			},
			enforcer.WireApp,
			skillsapi.WireCloud,
		),
	)
	if err != nil {
		t.Fatalf("app.New with WireCloud: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	doApp := func(method, target, tok string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, target, rdr)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, req)
		return rec
	}

	ownerTok := env.token("owner@acme.test", "acme")

	// 1. Bot-scoped skill for Atlas resolves bots.computer_id -> computers.device_id -> acmeDev1
	// for BOTH sync command queueing and live testSkill forwarding!
	createRec := doApp(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"bot_id":   acmeAtlasBotID,
		"source":   "authored",
		"skill_md": sampleSkillMD,
	})
	if createRec.Code != http.StatusOK {
		t.Fatalf("create Atlas skill = %d, want 200; body=%s", createRec.Code, createRec.Body.String())
	}
	atlasSkillID := *decodeBody[gen.Skill](t, createRec).Id

	if got := wireCommands.List(acmeAccountID, acmeDev1); len(got) != 1 || got[0].Type != skillsapi.CmdSkillCreate {
		t.Fatalf("expected 1 skill.create on %s, got %+v", acmeDev1, got)
	}
	if bogus := wireCommands.List(acmeAccountID, acmeAtlasBotID); len(bogus) != 0 {
		t.Fatalf("MUST NOT enqueue using raw botID as deviceID: %+v", bogus)
	}

	liveRec := doApp(http.MethodPost, "/api/v1/skills/"+atlasSkillID+"/test", ownerTok, map[string]any{
		"mode": "live",
	})
	if liveRec.Code != http.StatusOK {
		t.Fatalf("live testSkill via WireCloud SQL DeviceResolver = %d, want 200; body=%s", liveRec.Code, liveRec.Body.String())
	}
	if wireForwarder.calls != 1 || wireForwarder.lastDev != acmeDev1 {
		t.Fatalf("forwarder got calls=%d dev=%q, want 1 %s", wireForwarder.calls, wireForwarder.lastDev, acmeDev1)
	}

	// 2. Cross-tenant explicit device_id is refused (503 bot_offline), never forwarded to Globex.
	crossDevRec := doApp(http.MethodPost, "/api/v1/skills/"+atlasSkillID+"/test", ownerTok, map[string]any{
		"mode":      "live",
		"device_id": globexDev1,
	})
	if crossDevRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("cross-tenant explicit device_id status = %d, want 503; body=%s", crossDevRec.Code, crossDevRec.Body.String())
	}
	if wireForwarder.calls != 1 {
		t.Fatalf("cross-tenant explicit device_id MUST NOT forward: calls=%d", wireForwarder.calls)
	}

	// 3. Bot backed by active bot_leases resolves leased device acmeDev2.
	leasedRec := doApp(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"bot_id":   acmeBotLeased,
		"source":   "authored",
		"skill_md": sampleSkillMD,
	})
	if leasedRec.Code != http.StatusOK {
		t.Fatalf("create leased-bot skill = %d, want 200; body=%s", leasedRec.Code, leasedRec.Body.String())
	}
	if got := wireCommands.List(acmeAccountID, acmeDev2); len(got) != 1 || got[0].Type != skillsapi.CmdSkillCreate {
		t.Fatalf("expected 1 skill.create on leased device %s, got %+v", acmeDev2, got)
	}

	// 4. Bot with NO computer and NO active lease enqueues ZERO commands (never raw botID)
	// and returns 503 bot_offline on live testSkill.
	unassignedRec := doApp(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"bot_id":   acmeBotNoComp,
		"source":   "authored",
		"skill_md": sampleSkillMD,
	})
	if unassignedRec.Code != http.StatusOK {
		t.Fatalf("create unassigned-bot skill = %d, want 200; body=%s", unassignedRec.Code, unassignedRec.Body.String())
	}
	unassignedSkillID := *decodeBody[gen.Skill](t, unassignedRec).Id
	if bogus := wireCommands.List(acmeAccountID, acmeBotNoComp); len(bogus) != 0 {
		t.Fatalf("unassigned bot MUST NOT enqueue using raw botID: %+v", bogus)
	}
	offlineRec := doApp(http.MethodPost, "/api/v1/skills/"+unassignedSkillID+"/test", ownerTok, map[string]any{
		"mode": "live",
	})
	if offlineRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unassigned bot live testSkill = %d, want 503; body=%s", offlineRec.Code, offlineRec.Body.String())
	}

	// 5. Account-scoped skill fans out to ALL active non-revoked Acme devices
	// (acmeDev1 + acmeDev2), skips revoked acmeDevRev and cross-tenant globexDev1,
	// and NEVER enqueues to synthetic "account:...".
	acctSkillRec := doApp(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"source":   "authored",
		"skill_md": sampleSkillMD,
	})
	if acctSkillRec.Code != http.StatusOK {
		t.Fatalf("create account-scoped skill = %d, want 200; body=%s", acctSkillRec.Code, acctSkillRec.Body.String())
	}
	if got := wireCommands.List(acmeAccountID, acmeDev1); len(got) != 2 {
		t.Fatalf("expected 2 commands on %s (bot + account skill), got %d", acmeDev1, len(got))
	}
	if got := wireCommands.List(acmeAccountID, acmeDev2); len(got) != 2 {
		t.Fatalf("expected 2 commands on %s (leased bot + account skill), got %d", acmeDev2, len(got))
	}
	if rev := wireCommands.List(acmeAccountID, acmeDevRev); len(rev) != 0 {
		t.Fatalf("MUST NOT enqueue to revoked device %s: %+v", acmeDevRev, rev)
	}
	if synth := wireCommands.List(acmeAccountID, "account:"+acmeAccountID); len(synth) != 0 {
		t.Fatalf("MUST NOT enqueue to synthetic account:<id> device: %+v", synth)
	}
	if glob := wireCommands.List(globexAccountID, globexDev1); len(glob) != 0 {
		t.Fatalf("MUST NOT enqueue across tenants to %s: %+v", globexDev1, glob)
	}
}

type sqlTraceRecorder struct {
	mu      sync.Mutex
	queries []string
}

func (r *sqlTraceRecorder) LogMode(logger.LogLevel) logger.Interface { return r }
func (r *sqlTraceRecorder) Info(context.Context, string, ...any)     {}
func (r *sqlTraceRecorder) Warn(context.Context, string, ...any)     {}
func (r *sqlTraceRecorder) Error(context.Context, string, ...any)    {}
func (r *sqlTraceRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	r.mu.Lock()
	r.queries = append(r.queries, sql)
	r.mu.Unlock()
}

func TestAC7_SQLDeviceResolverNullLastSeenAtSortsLast(t *testing.T) {
	ctx := context.Background()
	env := setupTestEnv(t, false)
	now := env.clock.Now()

	const (
		devNull   = "01J000000000000000000000AA" // lexicographically smallest ID, never seen (NULL last_seen_at)
		devOlder  = "01J000000000000000000000MM"
		devNewest = "01J000000000000000000000ZZ" // lexicographically largest ID, most recently seen
	)

	db := env.core.DB()
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{devNull, acmeAccountID, "never-seen-box", "companion", []byte("pk-null"), nil, nil, now},
		},
		{
			`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{devOlder, acmeAccountID, "older-seen-box", "companion", []byte("pk-older"), now.Add(-10 * time.Minute), nil, now},
		},
		{
			`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{devNewest, acmeAccountID, "newest-seen-box", "companion", []byte("pk-newest"), now.Add(-1 * time.Minute), nil, now},
		},
	} {
		if err := db.Exec(stmt.sql, stmt.args...).Error; err != nil {
			t.Fatalf("seed SQL (%s): %v", stmt.sql, err)
		}
	}

	recorder := &sqlTraceRecorder{}
	tracedDB := db.Session(&gorm.Session{Logger: recorder})
	resolver := skillsapi.NewSQLDeviceResolver(tracedDB, env.clock)

	gotOne, err := resolver.ResolveDeviceID(ctx, acmeAccountID, "")
	if err != nil {
		t.Fatalf("ResolveDeviceID: %v", err)
	}
	if gotOne != devNewest {
		t.Fatalf("ResolveDeviceID = %q, want most recently seen %q (must never prefer NULL last_seen_at %q)", gotOne, devNewest, devNull)
	}

	multi, ok := resolver.(skillsapi.MultiDeviceResolver)
	if !ok {
		t.Fatalf("NewSQLDeviceResolver must implement MultiDeviceResolver")
	}
	gotAll, err := multi.ResolveDeviceIDs(ctx, acmeAccountID, "")
	if err != nil {
		t.Fatalf("ResolveDeviceIDs: %v", err)
	}
	wantAll := []string{devNewest, devOlder, devNull}
	if len(gotAll) != len(wantAll) {
		t.Fatalf("ResolveDeviceIDs = %v, want %v", gotAll, wantAll)
	}
	for i := range wantAll {
		if gotAll[i] != wantAll[i] {
			t.Fatalf("ResolveDeviceIDs[%d] = %q, want %q (full=%v)", i, gotAll[i], wantAll[i], gotAll)
		}
	}

	// Verify both queries emit the portable NULLS-LAST ORDER BY clause so PostgreSQL
	// (which defaults to NULLS FIRST for DESC) sorts non-null devices ahead of NULLs.
	const wantOrder = "CASE WHEN last_seen_at IS NULL THEN 1 ELSE 0 END ASC, last_seen_at DESC, id ASC"
	matched := 0
	for _, q := range recorder.queries {
		if strings.Contains(q, "FROM devices") && strings.Contains(q, wantOrder) {
			matched++
		}
	}
	if matched < 2 {
		t.Fatalf("expected both ResolveDeviceID and ResolveDeviceIDs queries to contain %q, matched=%d queries=%v", wantOrder, matched, recorder.queries)
	}
}

func TestAC5_SkillsPlanApproveSkillScriptDigestMatchesSeedCase(t *testing.T) {
	env := setupTestEnv(t, false)
	ownerTok := env.token("owner@acme.test", "acme")
	adminTok := env.token("admin@acme.test", "acme")
	memberTok := env.token("member@acme.test", "acme")
	globexTok := env.token("owner@globex.test", "globex")

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tests", "plan", "cases", "api", "skills.yaml"))
	if err != nil {
		t.Fatalf("read tests/plan/cases/api/skills.yaml: %v", err)
	}
	var plan struct {
		Cases []struct {
			ID          string         `yaml:"id"`
			OperationID string         `yaml:"operationId"`
			Allow       []string       `yaml:"allow"`
			Body        map[string]any `yaml:"body"`
		} `yaml:"cases"`
	}
	if err := yaml.Unmarshal(raw, &plan); err != nil {
		t.Fatalf("parse tests/plan/cases/api/skills.yaml: %v", err)
	}

	var seedBody, approveBody map[string]any
	seedIdx, approveIdx := -1, -1
	for i, c := range plan.Cases {
		if c.ID == "skills-seed-script-summarize" {
			seedBody = c.Body
			seedIdx = i
		}
		if c.OperationID == "approveSkillScript" && len(c.Allow) > 0 {
			approveBody = c.Body
			approveIdx = i
		}
	}
	if seedIdx < 0 || approveIdx < 0 || seedIdx >= approveIdx {
		t.Fatalf("expected skills-seed-script-summarize (idx=%d) immediately before approveSkillScript allow matrix (idx=%d)", seedIdx, approveIdx)
	}

	rec := env.do(http.MethodPost, "/api/v1/skills", ownerTok, map[string]any{
		"bot_id":   acmeAtlasBotID,
		"source":   "authored",
		"skill_md": sampleSkillMD,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("createSkill = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	skillID := *decodeBody[gen.Skill](t, rec).Id

	rec = env.do(http.MethodPut, "/api/v1/skills/"+skillID+"/files/content", ownerTok, seedBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("skills-seed-script-summarize PUT = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	for name, tok := range map[string]string{"owner": ownerTok, "admin": adminTok} {
		rec = env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", tok, approveBody)
		if rec.Code != http.StatusOK {
			t.Fatalf("approveSkillScript allow:%s = %d, want 200; body=%s", name, rec.Code, rec.Body.String())
		}
		env.validateOpenAPIResponse(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", rec)
	}
	if rec := env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", memberTok, approveBody); rec.Code != http.StatusForbidden {
		t.Fatalf("approveSkillScript deny:member = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/skills/"+skillID+"/scripts/approvals", globexTok, approveBody); rec.Code != http.StatusNotFound {
		t.Fatalf("approveSkillScript cross-tenant = %d, want 404", rec.Code)
	}
}
