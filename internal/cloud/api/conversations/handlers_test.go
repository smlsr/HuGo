package conversations_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/api/conversations"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	msfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000009"

	atlasBotID      = "01J00000000000000000000101"
	globexBotID     = "01J00000000000000000000102"
	seededAcmeConv  = "01J00000000000000000000401"
	seededAcmeTitle = "Acme Secret Launch Plan"
	seededAcmeMsg   = "01J00000000000000000000501"
	atlasDeviceID   = "01J00000000000000000000201"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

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

type fakeForwarder struct {
	fn func(w http.ResponseWriter, r *http.Request, deviceID string) error
}

func (f fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	return f.fn(w, r, deviceID)
}

type testEnv struct {
	clock      *fakes.FakeClock
	coreStore  *corestore.Store
	botsStore  *bots.Store
	enforcer   *authzenforcer.Enforcer
	auditor    *authzenforcer.MemoryAuditRecorder
	commands   *fakes.MemoryCommands
	bus        *fakes.MemoryBus
	staged     *msfake.StagedPromptStore
	receipts   *msfake.SelectionReceiptRepo
	policies   *msfake.AccountModelPolicyRepo
	profiles   *msfake.ModelProfileRepo
	selector   *msfake.ModelSelector
	handler    *conversations.Handler
	router     chi.Router
	server     *httptest.Server
	logBuf     *syncBuffer
	specDoc    *openapi3.T
	specRouter routers.Router
	idempRepo  *fakes.MemoryRepo[httpx.IdempotencyRecord]
}

type chiOpenAPIRouter struct {
	doc   *openapi3.T
	mux   *chi.Mux
	byKey map[string]struct {
		path string
		item *openapi3.PathItem
		op   *openapi3.Operation
	}
}

func newOpenAPIValidator(t *testing.T) (*openapi3.T, routers.Router) {
	t.Helper()
	specPath := filepath.Join("..", "..", "..", "..", "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}
	mux := chi.NewRouter()
	byKey := make(map[string]struct {
		path string
		item *openapi3.PathItem
		op   *openapi3.Operation
	})
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for pathTemplate, pi := range doc.Paths.Map() {
		if pi == nil {
			continue
		}
		for method, op := range pi.Operations() {
			if op == nil {
				continue
			}
			m := strings.ToUpper(method)
			mux.Method(m, pathTemplate, noop)
			byKey[m+" "+pathTemplate] = struct {
				path string
				item *openapi3.PathItem
				op   *openapi3.Operation
			}{path: pathTemplate, item: pi, op: op}
		}
	}
	return doc, &chiOpenAPIRouter{doc: doc, mux: mux, byKey: byKey}
}

func (c *chiOpenAPIRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	rctx := chi.NewRouteContext()
	m := strings.ToUpper(req.Method)
	if !c.mux.Match(rctx, m, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	entry, ok := c.byKey[m+" "+rctx.RoutePattern()]
	if !ok {
		return nil, nil, routers.ErrPathNotFound
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		params[k] = rctx.URLParams.Values[i]
	}
	return &routers.Route{
		Spec:      c.doc,
		Path:      entry.path,
		PathItem:  entry.item,
		Method:    m,
		Operation: entry.op,
	}, params, nil
}

type envOptions struct {
	forwarder      ports.Forwarder
	commands       ports.Commands
	deviceResolver conversations.DeviceResolver
}

func setupTestEnv(t *testing.T, opts envOptions) *testEnv {
	t.Helper()
	ctx := context.Background()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "conversations_api_test.db")

	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	bs, err := bots.New(cs.DB(), bots.DialectSQLite, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	// Seed accounts, users, and grants for acme and globex.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "team"},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "team"},
	} {
		if err := cs.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}
	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: strPtr("Acme Owner"), AuthType: "sso", Status: "active", CreatedAt: clk.Now().UTC()},
		{ID: acmeMemberID, Email: "member@acme.test", DisplayName: strPtr("Acme Member"), AuthType: "sso", Status: "active", CreatedAt: clk.Now().UTC()},
		{ID: acmeViewerID, Email: "viewer@acme.test", DisplayName: strPtr("Acme Viewer"), AuthType: "sso", Status: "active", CreatedAt: clk.Now().UTC()},
		{ID: acmeApproverID, Email: "approver@acme.test", DisplayName: strPtr("Acme Approver"), AuthType: "sso", Status: "active", CreatedAt: clk.Now().UTC()},
		{ID: globexOwnerID, Email: "owner@globex.test", DisplayName: strPtr("Globex Owner"), AuthType: "sso", Status: "active", CreatedAt: clk.Now().UTC()},
	} {
		if err := cs.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	// Load Casbin policy p-rows from config/casbin/policy.csv.
	if _, err := authzload.LoadDefaultGORM(ctx, cs.DB()); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:     cs.DB(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}

	// Grant canonical roles via Casbin g-rows (matching AUTH-TENANCY §5).
	for _, assign := range []struct {
		userID, role, accountID string
	}{
		{acmeOwnerID, "role:owner", acmeAccountID},
		{acmeMemberID, "role:member", acmeAccountID},
		{acmeViewerID, "role:viewer", acmeAccountID},
		{acmeApproverID, "role:approver", acmeAccountID},
		{globexOwnerID, "role:owner", globexAccountID},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, "user:"+assign.userID, assign.role, authzenforcer.DomainForAccount(assign.accountID)); err != nil {
			t.Fatalf("assign role %s/%s: %v", assign.userID, assign.role, err)
		}
	}

	// Seed bots, conversation, and message under acme and globex.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	if err := bs.Bots().Put(acmeCtx, bots.Bot{
		ID:           atlasBotID,
		Name:         "atlas",
		Instructions: "You are Atlas.",
		Models:       bots.JSON(`{"main":"cloud:google/gemini-4-neon"}`),
		Placement:    "host",
		ApprovalMode: "auto",
		MemoryOn:     true,
		Version:      1,
	}); err != nil {
		t.Fatalf("seed atlas bot: %v", err)
	}
	if err := bs.Bots().Put(globexCtx, bots.Bot{
		ID:           globexBotID,
		Name:         "globex-bot",
		Instructions: "Globex bot.",
		Models:       bots.JSON(`{}`),
		Placement:    "host",
		ApprovalMode: "auto",
		MemoryOn:     true,
		Version:      1,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	atlasRef := atlasBotID
	titleRef := seededAcmeTitle
	if err := bs.Conversations().Put(acmeCtx, bots.Conversation{
		ID:        seededAcmeConv,
		BotID:     &atlasRef,
		Kind:      "direct",
		Title:     &titleRef,
		CreatedAt: clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed acme conversation: %v", err)
	}
	if err := bs.Messages().Put(acmeCtx, bots.Message{
		ID:             seededAcmeMsg,
		ConversationID: seededAcmeConv,
		Role:           "user",
		Blocks:         bots.JSON(`[{"kind":"text","text":"Hello Atlas"}]`),
		CreatedAt:      clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed acme message: %v", err)
	}

	auditor := authzenforcer.NewMemoryAuditRecorder()
	cmds := fakes.NewMemoryCommands(clk)
	if opts.commands != nil {
		if mc, ok := opts.commands.(*fakes.MemoryCommands); ok {
			cmds = mc
		}
	}
	bus := fakes.NewMemoryBus(clk)

	staged := msfake.NewStagedPromptStore(clk)
	receipts := msfake.NewSelectionReceiptRepo(clk)
	policies := msfake.NewAccountModelPolicyRepo(clk)
	profiles := msfake.NewModelProfileRepo(clk)
	selector := msfake.NewModelSelector(profiles, policies, staged, receipts, clk)

	hCfg := conversations.Config{
		Bots:           bs.Bots(),
		Conversations:  bs.Conversations(),
		Messages:       bs.Messages(),
		Runs:           bs.Runs(),
		Tx:             bs,
		Clock:          clk,
		Logger:         logger,
		Enforcer:       enf,
		Auditor:        auditor,
		Forwarder:      opts.forwarder,
		Commands:       opts.commands,
		DeviceResolver: opts.deviceResolver,
		Bus:            bus,
		Selector:       selector,
		StagedPrompts:  staged,
		Receipts:       receipts,
	}
	if hCfg.Commands == nil && opts.forwarder != nil {
		// Preserve nil when testing explicit 503 bot_offline without queue.
	}

	h, err := conversations.NewHandler(hCfg)
	if err != nil {
		t.Fatalf("conversations.NewHandler: %v", err)
	}

	authn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "ci",
		Store:      cs,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	mw, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("authzenforcer.NewMiddleware: %v", err)
	}

	idempRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	idempMW := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  idempRepo,
		Clock: clk,
	})

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.Recover)
	r.Use(mw.Handler)
	r.Use(idempMW)
	gen.HandlerFromMux(conversations.WrapServer(nil, h), r)

	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	specDoc, specRouter := newOpenAPIValidator(t)
	return &testEnv{
		clock:      clk,
		coreStore:  cs,
		botsStore:  bs,
		enforcer:   enf,
		auditor:    auditor,
		commands:   cmds,
		bus:        bus,
		staged:     staged,
		receipts:   receipts,
		policies:   policies,
		profiles:   profiles,
		selector:   selector,
		handler:    h,
		router:     r,
		server:     srv,
		logBuf:     logBuf,
		specDoc:    specDoc,
		specRouter: specRouter,
		idempRepo:  idempRepo,
	}
}

func strPtr(s string) *string { return &s }

func (e *testEnv) mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		TTL:        time.Hour,
		Env:        "ci",
		SigningKey: testSigningKeyHex,
		Now:        e.clock.Now,
	})
	if err != nil {
		t.Fatalf("MintToken(%s): %v", email, err)
	}
	return tok
}

func (e *testEnv) doJSON(t *testing.T, method, path, token string, body any, extraHeaders map[string]string) (*http.Response, []byte) {
	t.Helper()
	var reqBody io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reqBody = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.server.URL+path, reqBody)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, path, err)
	}
	rawResp, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, rawResp
}

// TestAC1_AllFiveOperationsMatchOpenAPI covers API-CONVERSATIONS AC-1:
// Given seeded org acme, when each of the 5 operations is called as an allowed
// persona, then the status and body match the OpenAPI document.
func TestAC1_AllFiveOperationsMatchOpenAPI(t *testing.T) {
	env := setupTestEnv(t, envOptions{})
	ownerTok := env.mintToken(t, "owner@acme.test", "acme")
	memberTok := env.mintToken(t, "member@acme.test", "acme")
	viewerTok := env.mintToken(t, "viewer@acme.test", "acme")

	// 1. listConversations
	resp, raw := env.doJSON(t, http.MethodGet, "/api/v1/bots/"+atlasBotID+"/conversations", viewerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listConversations status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	var listResp struct {
		Items []gen.Conversation `json:"items"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatalf("decode listConversations: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Id == nil || *listResp.Items[0].Id != seededAcmeConv {
		t.Fatalf("listConversations items = %+v, want seeded %s", listResp.Items, seededAcmeConv)
	}

	// 2. createConversation (with Idempotency-Key replay check)
	createBody := map[string]any{
		"kind":  "direct",
		"title": "Sprint Review",
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, createBody, map[string]string{
		"Idempotency-Key": "create-conv-ac1-001",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("createConversation status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	var created gen.Conversation
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode createConversation: %v", err)
	}
	if created.Id == nil || *created.Id == "" || created.Title == nil || *created.Title != "Sprint Review" {
		t.Fatalf("unexpected created conversation: %+v", created)
	}
	newConvID := *created.Id

	// Replay with same Idempotency-Key returns identical conversation ID.
	respReplay, rawReplay := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, createBody, map[string]string{
		"Idempotency-Key": "create-conv-ac1-001",
	})
	if respReplay.StatusCode != http.StatusOK {
		t.Fatalf("idempotent replay status=%d want 200 body=%s", respReplay.StatusCode, rawReplay)
	}
	var replayed gen.Conversation
	if err := json.Unmarshal(rawReplay, &replayed); err != nil {
		t.Fatalf("decode replay: %v", err)
	}
	if replayed.Id == nil || *replayed.Id != newConvID {
		t.Fatalf("replay returned id=%v want %s", replayed.Id, newConvID)
	}

	// 3. getConversation
	resp, raw = env.doJSON(t, http.MethodGet, "/api/v1/conversations/"+newConvID, viewerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("getConversation status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	var got gen.Conversation
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode getConversation: %v", err)
	}
	if got.Id == nil || *got.Id != newConvID || got.BotId == nil || *got.BotId != atlasBotID {
		t.Fatalf("unexpected getConversation body: %+v", got)
	}

	// 4. sendMessage (member allowed)
	msgBody := map[string]any{
		"blocks": []map[string]any{
			{"kind": "text", "text": "Summarize Q4 metrics"},
		},
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+newConvID+"/messages", memberTok, msgBody, map[string]string{
		"Idempotency-Key": "send-msg-ac1-001",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sendMessage status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	if resp.Header.Get(conversations.HeaderRunID) == "" || resp.Header.Get(conversations.HeaderMessageID) == "" {
		t.Fatalf("missing X-Hugo-Run-Id / X-Hugo-Message-Id headers: %+v", resp.Header)
	}

	// 5. listMessages
	resp, raw = env.doJSON(t, http.MethodGet, "/api/v1/conversations/"+newConvID+"/messages", viewerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listMessages status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	var msgList struct {
		Items []gen.Conversation `json:"items"`
	}
	if err := json.Unmarshal(raw, &msgList); err != nil {
		t.Fatalf("decode listMessages: %v", err)
	}
	if len(msgList.Items) != 1 || msgList.Items[0].Title == nil || *msgList.Items[0].Title != "Summarize Q4 metrics" {
		t.Fatalf("unexpected listMessages items: %+v", msgList.Items)
	}

	// Log hygiene: message text must never appear in structured logs.
	if strings.Contains(env.logBuf.String(), "Summarize Q4 metrics") {
		t.Fatalf("message content leaked into logs: %s", env.logBuf.String())
	}
}

// TestAC2_ValidationErrorsReturn422WithJSONPointer covers API-CONVERSATIONS AC-2:
// Given an invalid body, when a write is called, then the response is 422
// problem+json with a JSON pointer to the field.
func TestAC2_ValidationErrorsReturn422WithJSONPointer(t *testing.T) {
	env := setupTestEnv(t, envOptions{})
	ownerTok := env.mintToken(t, "owner@acme.test", "acme")

	cases := []struct {
		name        string
		path        string
		body        map[string]any
		wantPointer string
	}{
		{
			name:        "createConversation invalid kind",
			path:        "/api/v1/bots/" + atlasBotID + "/conversations",
			body:        map[string]any{"kind": "telepathy"},
			wantPointer: "/kind",
		},
		{
			name:        "createConversation title too long",
			path:        "/api/v1/bots/" + atlasBotID + "/conversations",
			body:        map[string]any{"title": strings.Repeat("a", 300)},
			wantPointer: "/title",
		},
		{
			name:        "createConversation invalid selection mode",
			path:        "/api/v1/bots/" + atlasBotID + "/conversations",
			body:        map[string]any{"selection": map[string]any{"mode": "telekinesis"}},
			wantPointer: "/selection/mode",
		},
		{
			name:        "sendMessage empty blocks",
			path:        "/api/v1/conversations/" + seededAcmeConv + "/messages",
			body:        map[string]any{"blocks": []any{}},
			wantPointer: "/blocks",
		},
		{
			name:        "sendMessage block missing kind",
			path:        "/api/v1/conversations/" + seededAcmeConv + "/messages",
			body:        map[string]any{"blocks": []any{map[string]any{"text": "hi"}}},
			wantPointer: "/blocks/0/kind",
		},
		{
			name:        "sendMessage un-namespaced manual model_ref",
			path:        "/api/v1/conversations/" + seededAcmeConv + "/messages",
			body:        map[string]any{"text": "hi", "selection": map[string]any{"mode": "manual", "model_ref": "gemini-4-neon"}},
			wantPointer: "/selection/model_ref",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, raw := env.doJSON(t, http.MethodPost, tc.path, ownerTok, tc.body, nil)
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d want 422 body=%s", resp.StatusCode, raw)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type=%q want %s", ct, httpx.ContentTypeProblemJSON)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(raw, &prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if prob.Status != http.StatusUnprocessableEntity || prob.Code != httpx.CodeValidationFailed {
				t.Fatalf("unexpected problem: %+v", prob)
			}
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("problem.pointer=%q want %q (detail=%q)", prob.Pointer, tc.wantPointer, prob.Detail)
			}
		})
	}
}

// TestAC3_OpenAPIContractValidationAgainstRealResponses covers API-CONVERSATIONS AC-3:
// Validates all 5 implemented operations against api/openapi/hugo.v1.yaml using
// the kin-openapi contract harness (200, 202, 403, 404, 410, 422).
func TestAC3_OpenAPIContractValidationAgainstRealResponses(t *testing.T) {
	env := setupTestEnv(t, envOptions{})
	ownerTok := env.mintToken(t, "owner@acme.test", "acme")
	viewerTok := env.mintToken(t, "viewer@acme.test", "acme")
	globexTok := env.mintToken(t, "owner@globex.test", "globex")

	// Assert all 5 operations in the spec have x-status: implemented and x-ticket: API-CONVERSATIONS.
	expectedOps := map[string]bool{
		"listConversations":  false,
		"createConversation": false,
		"getConversation":    false,
		"listMessages":       false,
		"sendMessage":        false,
	}
	for _, pi := range env.specDoc.Paths.Map() {
		for _, op := range pi.Operations() {
			if _, ok := expectedOps[op.OperationID]; ok {
				expectedOps[op.OperationID] = true
				if op.Extensions["x-status"] != "implemented" {
					t.Errorf("%s x-status=%v want implemented", op.OperationID, op.Extensions["x-status"])
				}
				if op.Extensions["x-ticket"] != "API-CONVERSATIONS" {
					t.Errorf("%s x-ticket=%v want API-CONVERSATIONS", op.OperationID, op.Extensions["x-ticket"])
				}
			}
		}
	}
	for opID, seen := range expectedOps {
		if !seen {
			t.Fatalf("operation %s missing from OpenAPI spec", opID)
		}
	}

	validate := func(name, method, path, tok string, body any, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var rawReq []byte
		if body != nil {
			rawReq, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(rawReq))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("%s status=%d want %d body=%s", name, rec.Code, wantStatus, rec.Body.String())
		}

		// Validate request & real HTTP response strictly against api/openapi/hugo.v1.yaml.
		valReq := httptest.NewRequest(method, path, bytes.NewReader(rawReq))
		if body != nil {
			valReq.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			valReq.Header.Set("Authorization", "Bearer "+tok)
		}
		route, pathParams, err := env.specRouter.FindRoute(valReq)
		if err != nil {
			t.Fatalf("%s FindRoute: %v", name, err)
		}
		reqInput := &openapi3filter.RequestValidationInput{
			Request:    valReq,
			PathParams: pathParams,
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
			t.Fatalf("%s ValidateRequest: %v", name, err)
		}
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 rec.Code,
			Header:                 rec.Header(),
			Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
			t.Fatalf("%s ValidateResponse (status=%d body=%s): %v", name, rec.Code, rec.Body.String(), err)
		}
		return rec
	}

	validate("listConversations 200", http.MethodGet, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, nil, http.StatusOK)
	validate("createConversation 200", http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{"kind": "direct", "title": "Contract Test"}, http.StatusOK)
	validate("createConversation 403 viewer", http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", viewerTok, map[string]any{"kind": "direct"}, http.StatusForbidden)
	validate("createConversation 422", http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{"kind": "bogus"}, http.StatusUnprocessableEntity)
	validate("getConversation 200", http.MethodGet, "/api/v1/conversations/"+seededAcmeConv, ownerTok, nil, http.StatusOK)
	validate("getConversation 404 cross-tenant", http.MethodGet, "/api/v1/conversations/"+seededAcmeConv, globexTok, nil, http.StatusNotFound)
	validate("listMessages 200", http.MethodGet, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, nil, http.StatusOK)
	validate("sendMessage 200", http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, map[string]any{"text": "contract check"}, http.StatusOK)
	validate("sendMessage 403 viewer", http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", viewerTok, map[string]any{"text": "denied"}, http.StatusForbidden)
}

// TestAC4_CasbinAllowsAcmeOwnerReadAndDeniesViewerWrite covers API-CONVERSATIONS AC-4:
// Given seeded owner@acme.test, when it performs read on conversation in org
// acme, then the Casbin enforcer allows it and the response is 2xx; viewer and
// approver are denied 403 on conversation:write.
func TestAC4_CasbinAllowsAcmeOwnerReadAndDeniesViewerWrite(t *testing.T) {
	env := setupTestEnv(t, envOptions{})
	ownerTok := env.mintToken(t, "owner@acme.test", "acme")
	viewerTok := env.mintToken(t, "viewer@acme.test", "acme")
	approverTok := env.mintToken(t, "approver@acme.test", "acme")

	// owner@acme.test read -> 200
	for _, path := range []string{
		"/api/v1/bots/" + atlasBotID + "/conversations",
		"/api/v1/conversations/" + seededAcmeConv,
		"/api/v1/conversations/" + seededAcmeConv + "/messages",
	} {
		resp, raw := env.doJSON(t, http.MethodGet, path, ownerTok, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("owner GET %s status=%d want 200 body=%s", path, resp.StatusCode, raw)
		}
	}

	// viewer & approver allowed on read, denied 403 on write.
	for _, tc := range []struct {
		name string
		tok  string
	}{
		{"viewer", viewerTok},
		{"approver", approverTok},
	} {
		resp, raw := env.doJSON(t, http.MethodGet, "/api/v1/conversations/"+seededAcmeConv, tc.tok, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s GET conversation status=%d want 200 body=%s", tc.name, resp.StatusCode, raw)
		}
		resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", tc.tok, map[string]any{"text": "nope"}, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s POST messages status=%d want 403 body=%s", tc.name, resp.StatusCode, raw)
		}
		resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", tc.tok, map[string]any{"kind": "direct"}, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s POST conversations status=%d want 403 body=%s", tc.name, resp.StatusCode, raw)
		}
	}
}

// TestAC5_CrossTenantReturns404AndAuditsWithoutTargetName covers API-CONVERSATIONS AC-5:
// Given owner@globex.test addressing an acme conversation, when it makes the
// same call, then the response is 404 and an audit row records the refusal
// without the target name.
func TestAC5_CrossTenantReturns404AndAuditsWithoutTargetName(t *testing.T) {
	env := setupTestEnv(t, envOptions{})
	globexTok := env.mintToken(t, "owner@globex.test", "globex")

	checks := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/bots/" + atlasBotID + "/conversations", nil},
		{http.MethodPost, "/api/v1/bots/" + atlasBotID + "/conversations", map[string]any{"kind": "direct"}},
		{http.MethodGet, "/api/v1/conversations/" + seededAcmeConv, nil},
		{http.MethodGet, "/api/v1/conversations/" + seededAcmeConv + "/messages", nil},
		{http.MethodPost, "/api/v1/conversations/" + seededAcmeConv + "/messages", map[string]any{"text": "cross tenant"}},
	}

	for _, c := range checks {
		before := len(env.auditor.Events())
		resp, raw := env.doJSON(t, c.method, c.path, globexTok, c.body, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s status=%d want 404 body=%s", c.method, c.path, resp.StatusCode, raw)
		}
		if strings.Contains(string(raw), seededAcmeTitle) || strings.Contains(string(raw), "atlas") {
			t.Fatalf("404 body leaked target name: %s", raw)
		}
		events := env.auditor.Events()
		if len(events) <= before {
			t.Fatalf("%s %s did not record refusal audit row", c.method, c.path)
		}
		last := events[len(events)-1]
		if last.Outcome != "deny" || last.Status != http.StatusNotFound || last.AccountID != globexAccountID {
			t.Fatalf("unexpected audit refusal event: %+v", last)
		}
		if strings.Contains(last.Target, seededAcmeTitle) || strings.Contains(last.Target, seededAcmeConv) || strings.Contains(last.Target, "atlas") {
			t.Fatalf("audit row leaked target name/id: %+v", last)
		}
		if strings.Contains(last.Actor, "owner@globex.test") {
			t.Fatalf("audit row leaked caller email: %+v", last)
		}
	}

	// Structured logs must also omit caller email and target title.
	logs := env.logBuf.String()
	if strings.Contains(logs, "owner@globex.test") || strings.Contains(logs, seededAcmeTitle) {
		t.Fatalf("logs leaked caller email or target title: %s", logs)
	}
}

// TestAC6_VerifySeededTokenAndPersistence covers API-CONVERSATIONS AC-6:
// Mints a token matching `hugo dev token --user owner@acme.test`, calls
// GET /api/v1/bots/{botId}/conversations, creates a conversation and sends a
// message, and confirms persisted DB rows and events.
func TestAC6_VerifySeededTokenAndPersistence(t *testing.T) {
	env := setupTestEnv(t, envOptions{})
	token := env.mintToken(t, "owner@acme.test", "acme")

	resp, raw := env.doJSON(t, http.MethodGet, "/api/v1/bots/"+atlasBotID+"/conversations", token, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET conversations status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	if resp.Header.Get("X-Hugo-Version") == "" {
		t.Fatalf("missing X-Hugo-Version header")
	}

	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", token, map[string]any{
		"text": "Verify persistence end to end",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST message status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	runID := resp.Header.Get(conversations.HeaderRunID)
	msgID := resp.Header.Get(conversations.HeaderMessageID)

	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	gotMsg, err := env.botsStore.Messages().Get(acmeCtx, msgID)
	if err != nil {
		t.Fatalf("persisted message missing: %v", err)
	}
	if gotMsg.ConversationID != seededAcmeConv || gotMsg.Role != "user" {
		t.Fatalf("unexpected persisted message: %+v", gotMsg)
	}
	gotRun, err := env.botsStore.Runs().Get(acmeCtx, runID)
	if err != nil {
		t.Fatalf("persisted run missing: %v", err)
	}
	if gotRun.ConversationID != seededAcmeConv || gotRun.Status != "queued" {
		t.Fatalf("unexpected persisted run: %+v", gotRun)
	}
}

// TestAC7_CR010StagedSelectionConsumeReplayAndInlineSelection covers
// API-CONVERSATIONS AC-7 + CR-010 overlay:
//   - Valid staged selection_id from StagedPromptStore fake: sendMessage with
//     {selection_id} and no message body consumes the staged payload atomically
//     once, pins (resolved_model, reasoning_effort, selection_id) on runs, and
//     a second call with the same selection_id returns 410 stage_already_consumed.
//   - Expired staged selection_id returns 410 stage_expired.
//   - Inline {selection} persists conversations.active_selection and enforces
//     account_model_policies (403 model_policy_violation under cloud_auto_only).
func TestAC7_CR010StagedSelectionConsumeReplayAndInlineSelection(t *testing.T) {
	env := setupTestEnv(t, envOptions{})
	ownerTok := env.mintToken(t, "owner@acme.test", "acme")
	globexTok := env.mintToken(t, "owner@globex.test", "globex")
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	// 1. Stage a prompt payload in StagedPromptStore fake (zero re-upload path).
	selectionID := "01J00000000000000000009001"
	stagedPayload, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{
			{"kind": "text", "text": "Zero re-upload prompt from stage"},
		},
	})
	if _, err := env.staged.Put(acmeCtx, modelselect.StagedPrompt{
		SelectionID:     selectionID,
		AccountID:       acmeAccountID,
		BotID:           atlasBotID,
		ConversationID:  seededAcmeConv,
		ActorUserID:     acmeOwnerID,
		ModeRequested:   modelselect.SelectionModeProfile,
		ProfileID:       "01J00000000000000000008001",
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortHigh,
		PromptPayload:   stagedPayload,
		ContentType:     "application/json",
		CreatedAt:       env.clock.Now().UTC(),
	}, 120*time.Second); err != nil {
		t.Fatalf("staged.Put: %v", err)
	}
	if err := env.receipts.Put(acmeCtx, modelselect.SelectionReceipt{
		SelectionID:     selectionID,
		AccountID:       acmeAccountID,
		BotID:           atlasBotID,
		ConversationID:  seededAcmeConv,
		ActorUserID:     acmeOwnerID,
		ModeRequested:   modelselect.SelectionModeProfile,
		ProfileID:       "01J00000000000000000008001",
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ProviderScope:   modelselect.ProviderScopeCloud,
		ReasoningEffort: modelselect.ReasoningEffortHigh,
		Complexity:      modelselect.ComplexityLarge,
		DecisionSource:  modelselect.DecisionSourceRouterFast,
		CreatedAt:       env.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("receipts.Put: %v", err)
	}

	// Cross-tenant attempt with acme's selection_id returns 404 without burning stage.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", globexTok, map[string]any{
		"selection_id": selectionID,
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant staged send status=%d want 404 body=%s", resp.StatusCode, raw)
	}

	// First legitimate call with ONLY {selection_id} (no message body) succeeds!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, map[string]any{
		"selection_id": selectionID,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("staged sendMessage status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	runID := resp.Header.Get(conversations.HeaderRunID)
	if resp.Header.Get(conversations.HeaderSelectionID) != selectionID {
		t.Fatalf("X-Hugo-Selection-Id=%q want %q", resp.Header.Get(conversations.HeaderSelectionID), selectionID)
	}

	// Verify run pins (resolved_model, reasoning_effort, selection_id) in both DB and pin store.
	persistedRun, err := env.botsStore.Runs().Get(acmeCtx, runID)
	if err != nil {
		t.Fatalf("get persisted run: %v", err)
	}
	pin, ok := conversations.ParseRunSelectionPin(persistedRun)
	if !ok {
		t.Fatalf("run.Usage missing pinned selection: %+v", persistedRun)
	}
	if pin.SelectionID != selectionID || pin.ResolvedModel != "cloud:google/gemini-4-neon" || pin.ReasoningEffort != modelselect.ReasoningEffortHigh {
		t.Fatalf("unexpected run pin: %+v", pin)
	}
	recAfter, err := env.receipts.Get(acmeCtx, selectionID)
	if err != nil || recAfter.RunID != runID {
		t.Fatalf("receipt not linked to runID=%s: rec=%+v err=%v", runID, recAfter, err)
	}

	// Second call with the same selection_id returns 410 stage_already_consumed!
	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, map[string]any{
		"selection_id": selectionID,
	}, nil)
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("replay status=%d want 410 body=%s", resp.StatusCode, raw)
	}
	var replayProb httpx.Problem
	if err := json.Unmarshal(raw, &replayProb); err != nil {
		t.Fatalf("decode 410 problem: %v", err)
	}
	if replayProb.Code != conversations.CodeStageAlreadyConsumed {
		t.Fatalf("replay problem.code=%q want %q", replayProb.Code, conversations.CodeStageAlreadyConsumed)
	}

	// 2. Expired stage entry returns 410 stage_expired.
	expiredID := "01J00000000000000000009002"
	if _, err := env.staged.Put(acmeCtx, modelselect.StagedPrompt{
		SelectionID:     expiredID,
		AccountID:       acmeAccountID,
		BotID:           atlasBotID,
		ConversationID:  seededAcmeConv,
		ActorUserID:     acmeOwnerID,
		ModeRequested:   modelselect.SelectionModeCloud,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortLow,
		PromptPayload:   stagedPayload,
		CreatedAt:       env.clock.Now().UTC(),
	}, 30*time.Second); err != nil {
		t.Fatalf("staged.Put expired: %v", err)
	}
	env.clock.Advance(45 * time.Second)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, map[string]any{
		"selection_id": expiredID,
	}, nil)
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("expired status=%d want 410 body=%s", resp.StatusCode, raw)
	}
	var expProb httpx.Problem
	_ = json.Unmarshal(raw, &expProb)
	if expProb.Code != conversations.CodeStageExpired {
		t.Fatalf("expired problem.code=%q want %q", expProb.Code, conversations.CodeStageExpired)
	}

	// 3. Inline {selection} on createConversation & sendMessage persists active_selection and pins run.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
		"kind":  "direct",
		"title": "Inline Model Override",
		"selection": map[string]any{
			"mode":             "manual",
			"model_ref":        "cloud:anthropic/claude-opus-4-6",
			"reasoning_effort": "medium",
		},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("createConversation with inline selection status=%d body=%s", resp.StatusCode, raw)
	}
	var convWithSel gen.Conversation
	if err := json.Unmarshal(raw, &convWithSel); err != nil {
		t.Fatalf("decode convWithSel: %v", err)
	}
	if convWithSel.ActiveSelection == nil || (*convWithSel.ActiveSelection)["model_ref"] != "cloud:anthropic/claude-opus-4-6" {
		t.Fatalf("active_selection not returned on conversation: %+v", convWithSel.ActiveSelection)
	}

	// Send message inheriting conversation active_selection -> pins resolved model on run.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+*convWithSel.Id+"/messages", ownerTok, map[string]any{
		"text": "Use conversation override",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sendMessage inheriting active_selection status=%d body=%s", resp.StatusCode, raw)
	}
	inheritedRun, err := env.botsStore.Runs().Get(acmeCtx, resp.Header.Get(conversations.HeaderRunID))
	if err != nil {
		t.Fatalf("get inherited run: %v", err)
	}
	inheritedPin, ok := conversations.ParseRunSelectionPin(inheritedRun)
	if !ok || inheritedPin.ResolvedModel != "cloud:anthropic/claude-opus-4-6" || inheritedPin.ReasoningEffort != modelselect.ReasoningEffortMedium {
		t.Fatalf("unexpected inherited pin: ok=%v pin=%+v", ok, inheritedPin)
	}

	// 4. Enforce cloud_auto_only policy -> 403 model_policy_violation + audit refusal.
	if err := env.policies.PutIfVersion(acmeCtx, modelselect.AccountModelPolicy{
		ID:                     "01J00000000000000000007001",
		AccountID:              acmeAccountID,
		LockMode:               modelselect.LockModeCloudAutoOnly,
		DefaultCloudModel:      "cloud:google/gemini-4-neon",
		AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud},
		AllowCustomProfileText: false,
		AllowLocalBYOK:         false,
		MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
		MaxCostTier:            modelselect.CostTierFlagship,
		Version:                1,
		UpdatedAt:              env.clock.Now().UTC(),
	}, 0); err != nil {
		t.Fatalf("seed cloud_auto_only policy: %v", err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, map[string]any{
		"text": "Blocked manual override",
		"selection": map[string]any{
			"mode":      "manual",
			"model_ref": "cloud:anthropic/claude-opus-4-6",
		},
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cloud_auto_only manual override status=%d want 403 body=%s", resp.StatusCode, raw)
	}
	var polProb httpx.Problem
	_ = json.Unmarshal(raw, &polProb)
	if polProb.Code != conversations.CodeModelPolicyViolation {
		t.Fatalf("policy problem.code=%q want %q", polProb.Code, conversations.CodeModelPolicyViolation)
	}
}

// TestOfflineQueue202AndBotOffline503 verifies F4 Sync behavior when forwarding
// to an offline bot with and without a command queue, plus bot-side Applier
// replay and LocalHandler parity.
func TestOfflineQueue202AndBotOffline503(t *testing.T) {
	offlineFwd := fakeForwarder{
		fn: func(http.ResponseWriter, *http.Request, string) error {
			return ports.ErrBotOffline
		},
	}
	devRes := conversations.DeviceResolverFunc(func(_ context.Context, botID string) (string, bool, error) {
		if botID == atlasBotID {
			return atlasDeviceID, true, nil
		}
		return "", false, nil
	})

	// Case A: Offline bot with Commands port -> 202 Accepted + queued command + bot Applier applies idempotently.
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	cmds := fakes.NewMemoryCommands(clk)
	env := setupTestEnv(t, envOptions{
		forwarder:      offlineFwd,
		commands:       cmds,
		deviceResolver: devRes,
	})
	ownerTok := env.mintToken(t, "owner@acme.test", "acme")

	resp, raw := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
		"kind":  "direct",
		"title": "Queued Offline Conv",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("offline createConversation status=%d want 202 body=%s", resp.StatusCode, raw)
	}
	if resp.Header.Get(conversations.HeaderCommandID) == "" {
		t.Fatalf("expected X-Hugo-Command-Id header on 202")
	}
	var queuedConv gen.Conversation
	_ = json.Unmarshal(raw, &queuedConv)

	resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+*queuedConv.Id+"/messages", ownerTok, map[string]any{
		"text": "Deliver when back online",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("offline sendMessage status=%d want 202 body=%s", resp.StatusCode, raw)
	}
	if resp.Header.Get(conversations.HeaderCommandID) == "" {
		t.Fatalf("expected X-Hugo-Command-Id header on 202 sendMessage")
	}

	// Drain queued commands into a separate bot-side SQLite store via Applier (ports.Appliers).
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	pending := cmds.List(acmeAccountID, atlasDeviceID)
	if len(pending) != 2 {
		t.Fatalf("pending commands=%d want 2", len(pending))
	}

	botEnv := setupTestEnv(t, envOptions{})
	var queuedRuns []string
	applier, err := conversations.NewApplier(conversations.ApplierConfig{
		Bots:          botEnv.botsStore.Bots(),
		Conversations: botEnv.botsStore.Conversations(),
		Messages:      botEnv.botsStore.Messages(),
		Runs:          botEnv.botsStore.Runs(),
		Tx:            botEnv.botsStore,
		Clock:         botEnv.clock,
		Bus:           botEnv.bus,
		OnRunQueued: func(_ context.Context, run bots.Run, _ conversations.RunSelectionPin) error {
			queuedRuns = append(queuedRuns, run.ID)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewApplier: %v", err)
	}
	reg := fakes.NewMemoryAppliers()
	if err := applier.Register(reg); err != nil {
		t.Fatalf("Register appliers: %v", err)
	}

	// Apply twice to verify idempotency.
	for pass := 0; pass < 2; pass++ {
		for _, cmd := range pending {
			res, err := reg.Apply(acmeCtx, cmd)
			if err != nil {
				t.Fatalf("pass %d apply %s: %v", pass, cmd.Type, err)
			}
			if res.Rejected {
				t.Fatalf("pass %d apply %s rejected reason=%s", pass, cmd.Type, res.Reason)
			}
		}
	}
	if _, err := botEnv.botsStore.Conversations().Get(acmeCtx, *queuedConv.Id); err != nil {
		t.Fatalf("bot store missing applied conversation: %v", err)
	}
	if len(queuedRuns) != 2 {
		t.Fatalf("OnRunQueued called %d times across 2 passes, want 2", len(queuedRuns))
	}

	// Cross-tenant command is rejected cleanly.
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	badRes, err := reg.Apply(globexCtx, pending[0])
	if err != nil || !badRes.Rejected {
		t.Fatalf("cross-tenant apply want rejected, got res=%+v err=%v", badRes, err)
	}

	// Verify LocalHandler serves all 5 operations directly for hugod.
	localH, err := conversations.NewLocalHandler(conversations.ApplierConfig{
		Bots:          botEnv.botsStore.Bots(),
		Conversations: botEnv.botsStore.Conversations(),
		Messages:      botEnv.botsStore.Messages(),
		Runs:          botEnv.botsStore.Runs(),
		Tx:            botEnv.botsStore,
		Clock:         botEnv.clock,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	localMux := chi.NewRouter()
	localMux.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(ports.WithAccount(r.Context(), acmeAccountID)))
		})
	})
	gen.HandlerFromMux(conversations.WrapServer(nil, localH), localMux)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/conversations/"+*queuedConv.Id, nil)
	localMux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("LocalHandler getConversation status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}

	// Case B: Offline bot WITHOUT Commands port -> 503 bot_offline.
	// Must NOT persist conversation/message/run rows and MUST NOT burn staged selection_id.
	var botOnline atomic.Bool
	botOnline.Store(false)
	toggleFwd := fakeForwarder{
		fn: func(w http.ResponseWriter, r *http.Request, deviceID string) error {
			if !botOnline.Load() {
				return ports.ErrBotOffline
			}
			w.WriteHeader(http.StatusOK)
			return nil
		},
	}
	envNoQueue := setupTestEnv(t, envOptions{
		forwarder:      toggleFwd,
		commands:       nil,
		deviceResolver: devRes,
	})
	ownerTokNoQueue := envNoQueue.mintToken(t, "owner@acme.test", "acme")
	acmeNoQueueCtx := ports.WithAccount(context.Background(), acmeAccountID)

	// Stage a prompt for sendMessage AND one for createConversation.
	const offlineSendSelID = "01J00000000000000000009901"
	const offlineCreateSelID = "01J00000000000000000009902"
	const offlineConvID = "01J00000000000000000009903"
	if _, err := envNoQueue.staged.Put(acmeNoQueueCtx, modelselect.StagedPrompt{
		SelectionID:     offlineSendSelID,
		AccountID:       acmeAccountID,
		BotID:           atlasBotID,
		ConversationID:  seededAcmeConv,
		ActorUserID:     acmeOwnerID,
		ModeRequested:   modelselect.SelectionModeCloud,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortMedium,
		PromptPayload:   []byte(`{"blocks":[{"kind":"text","text":"Retry after offline 503"}]}`),
	}, 2*time.Minute); err != nil {
		t.Fatalf("stage offline send prompt: %v", err)
	}
	if _, err := envNoQueue.staged.Put(acmeNoQueueCtx, modelselect.StagedPrompt{
		SelectionID:     offlineCreateSelID,
		AccountID:       acmeAccountID,
		BotID:           atlasBotID,
		ConversationID:  offlineConvID,
		ActorUserID:     acmeOwnerID,
		ModeRequested:   modelselect.SelectionModeCloud,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortLow,
		PromptPayload:   []byte(`{"blocks":[{"kind":"text","text":"Create retry after 503"}]}`),
	}, 2*time.Minute); err != nil {
		t.Fatalf("stage offline create prompt: %v", err)
	}

	convsBefore, err := envNoQueue.botsStore.Conversations().List(acmeNoQueueCtx, ports.ListOpts{
		Filter: map[string]string{"bot_id": atlasBotID},
		Limit:  50,
	})
	if err != nil {
		t.Fatalf("list convs before 503: %v", err)
	}
	msgsBefore, err := envNoQueue.botsStore.Messages().List(acmeNoQueueCtx, ports.ListOpts{
		Filter: map[string]string{"conversation_id": seededAcmeConv},
		Limit:  50,
	})
	if err != nil {
		t.Fatalf("list msgs before 503: %v", err)
	}
	runsBefore, err := envNoQueue.botsStore.Runs().List(acmeNoQueueCtx, ports.ListOpts{
		Filter: map[string]string{"conversation_id": seededAcmeConv},
		Limit:  50,
	})
	if err != nil {
		t.Fatalf("list runs before 503: %v", err)
	}

	// Offline createConversation -> 503 bot_offline, zero conversations persisted, selection_id unconsumed.
	resp, raw = envNoQueue.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTokNoQueue, map[string]any{
		"id":           offlineConvID,
		"kind":         "direct",
		"title":        "Should not persist on 503",
		"selection_id": offlineCreateSelID,
	}, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("offline createConversation without queue status=%d want 503 body=%s", resp.StatusCode, raw)
	}
	var unavailCreateProb httpx.Problem
	_ = json.Unmarshal(raw, &unavailCreateProb)
	if unavailCreateProb.Code != httpx.CodeBotOffline {
		t.Fatalf("createConversation 503 problem.code=%q want %q", unavailCreateProb.Code, httpx.CodeBotOffline)
	}
	convsAfter, _ := envNoQueue.botsStore.Conversations().List(acmeNoQueueCtx, ports.ListOpts{
		Filter: map[string]string{"bot_id": atlasBotID},
		Limit:  50,
	})
	if len(convsAfter.Items) != len(convsBefore.Items) {
		t.Fatalf("503 createConversation persisted row: before=%d after=%d", len(convsBefore.Items), len(convsAfter.Items))
	}

	// Offline sendMessage with selection_id -> 503 bot_offline, zero messages/runs persisted, selection_id unconsumed.
	resp, raw = envNoQueue.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTokNoQueue, map[string]any{
		"selection_id": offlineSendSelID,
	}, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("offline sendMessage without queue status=%d want 503 body=%s", resp.StatusCode, raw)
	}
	var unavailProb httpx.Problem
	_ = json.Unmarshal(raw, &unavailProb)
	if unavailProb.Code != httpx.CodeBotOffline {
		t.Fatalf("503 problem.code=%q want %q", unavailProb.Code, httpx.CodeBotOffline)
	}
	msgsAfter, _ := envNoQueue.botsStore.Messages().List(acmeNoQueueCtx, ports.ListOpts{
		Filter: map[string]string{"conversation_id": seededAcmeConv},
		Limit:  50,
	})
	runsAfter, _ := envNoQueue.botsStore.Runs().List(acmeNoQueueCtx, ports.ListOpts{
		Filter: map[string]string{"conversation_id": seededAcmeConv},
		Limit:  50,
	})
	if len(msgsAfter.Items) != len(msgsBefore.Items) {
		t.Fatalf("503 sendMessage persisted message row: before=%d after=%d", len(msgsBefore.Items), len(msgsAfter.Items))
	}
	if len(runsAfter.Items) != len(runsBefore.Items) {
		t.Fatalf("503 sendMessage persisted run row: before=%d after=%d", len(runsBefore.Items), len(runsAfter.Items))
	}
	if active := envNoQueue.staged.ActiveCount(acmeAccountID); active != 2 {
		t.Fatalf("staged ActiveCount after 503s=%d want 2 (neither selection_id should be burned)", active)
	}

	// Bring bot back online: retrying BOTH selection_ids succeeds with 200 OK (not 410 stage_already_consumed).
	botOnline.Store(true)
	resp, raw = envNoQueue.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTokNoQueue, map[string]any{
		"id":           offlineConvID,
		"kind":         "direct",
		"title":        "Retry Succeeded",
		"selection_id": offlineCreateSelID,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry createConversation after online status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	resp, raw = envNoQueue.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTokNoQueue, map[string]any{
		"selection_id": offlineSendSelID,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry sendMessage after online status=%d want 200 body=%s", resp.StatusCode, raw)
	}
}

// TestCloudModeFailClosedWithoutEnforcer verifies NewHandler and WireApp both
// fail closed when LocalMode is false and no Casbin enforcer is supplied.
func TestCloudModeFailClosedWithoutEnforcer(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "failclosed.db")
	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	_ = cs.Migrate(ctx)

	bs, err := bots.New(cs.DB(), bots.DialectSQLite)
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	if _, err := conversations.NewHandler(conversations.Config{
		Bots:          bs.Bots(),
		Conversations: bs.Conversations(),
		Messages:      bs.Messages(),
		Runs:          bs.Runs(),
		LocalMode:     false,
		Enforcer:      nil,
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("NewHandler(cloud mode, nil enforcer) err=%v want ports.ErrInvalidInput", err)
	}

	apiApp := &app.App{
		Config: app.Config{Role: app.RoleAPI},
		Repos:  app.NewRepos(),
		Clock:  ports.RealClock{},
	}
	apiApp.Repos.Register("core.store", cs)
	conversations.WireApp(apiApp)
	if _, ok := apiApp.Repos.Lookup("api.conversations"); ok {
		t.Fatalf("expected WireApp to fail closed when authz.enforcer is missing")
	}
	if apiApp.Server != nil {
		t.Fatalf("expected WireApp not to wrap Server when authz.enforcer is missing")
	}
}

// TestOnlineForwardPreservesCloudAssignedIDs verifies live cloud->hugod
// forwarding preserves the exact cloud-assigned conversation_id, message_id,
// run_id, and CR-010 selection pin on both sides (zero mismatched ULIDs).
func TestOnlineForwardPreservesCloudAssignedIDs(t *testing.T) {
	botEnv := setupTestEnv(t, envOptions{})
	var botQueuedRun bots.Run
	var botQueuedPin conversations.RunSelectionPin
	localH, err := conversations.NewLocalHandler(conversations.ApplierConfig{
		Bots:          botEnv.botsStore.Bots(),
		Conversations: botEnv.botsStore.Conversations(),
		Messages:      botEnv.botsStore.Messages(),
		Runs:          botEnv.botsStore.Runs(),
		Tx:            botEnv.botsStore,
		Clock:         botEnv.clock,
		Bus:           botEnv.bus,
		OnRunQueued: func(_ context.Context, run bots.Run, pin conversations.RunSelectionPin) error {
			botQueuedRun = run
			botQueuedPin = pin
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	localMux := chi.NewRouter()
	localMux.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(ports.WithAccount(r.Context(), acmeAccountID)))
		})
	})
	gen.HandlerFromMux(conversations.WrapServer(nil, localH), localMux)

	fwd := fakes.NewFakeForwarder()
	fwd.RegisterDevice(atlasDeviceID, localMux)
	devRes := conversations.DeviceResolverFunc(func(_ context.Context, botID string) (string, bool, error) {
		if botID == atlasBotID {
			return atlasDeviceID, true, nil
		}
		return "", false, nil
	})

	cloudEnv := setupTestEnv(t, envOptions{
		forwarder:      fwd,
		commands:       nil,
		deviceResolver: devRes,
	})
	ownerTok := cloudEnv.mintToken(t, "owner@acme.test", "acme")
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	// 1. CreateConversation online forward: cloud and bot must persist the EXACT same conversation_id.
	resp, raw := cloudEnv.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
		"kind":  "direct",
		"title": "Online Forwarded Conv",
		"selection": map[string]any{
			"mode":             "manual",
			"model_ref":        "cloud:google/gemini-4-neon",
			"reasoning_effort": "high",
		},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("online createConversation status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	var createdConv gen.Conversation
	if err := json.Unmarshal(raw, &createdConv); err != nil || createdConv.Id == nil || *createdConv.Id == "" {
		t.Fatalf("unmarshal createdConv: %v body=%s", err, raw)
	}
	cloudConvID := *createdConv.Id

	botConv, err := botEnv.botsStore.Conversations().Get(acmeCtx, cloudConvID)
	if err != nil {
		t.Fatalf("bot store missing cloud-assigned conversation_id %s: %v", cloudConvID, err)
	}
	if botConv.ID != cloudConvID || botConv.Title == nil || *botConv.Title != "Online Forwarded Conv" {
		t.Fatalf("bot conversation mismatch: got %+v want id=%s", botConv, cloudConvID)
	}
	// Ensure bot did NOT mint an extra mismatched conversation.
	botConvs, err := botEnv.botsStore.Conversations().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"bot_id": atlasBotID},
		Limit:  50,
	})
	if err != nil {
		t.Fatalf("list bot convs: %v", err)
	}
	if len(botConvs.Items) != 2 { // 1 seeded + 1 forwarded
		t.Fatalf("bot conversation count=%d want 2 (no duplicate ULIDs)", len(botConvs.Items))
	}

	// 2. SendMessage online forward (via staged selection_id): cloud and bot must persist EXACT same message_id, run_id, and selection pin.
	const stagedSelID = "01J00000000000000000008801"
	if _, err := cloudEnv.staged.Put(acmeCtx, modelselect.StagedPrompt{
		SelectionID:     stagedSelID,
		AccountID:       acmeAccountID,
		BotID:           atlasBotID,
		ConversationID:  cloudConvID,
		ActorUserID:     acmeOwnerID,
		ModeRequested:   modelselect.SelectionModeManual,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortHigh,
		PromptPayload:   []byte(`{"blocks":[{"kind":"text","text":"Forwarded message payload"}]}`),
	}, 2*time.Minute); err != nil {
		t.Fatalf("stage online forward prompt: %v", err)
	}

	resp, raw = cloudEnv.doJSON(t, http.MethodPost, "/api/v1/conversations/"+cloudConvID+"/messages", ownerTok, map[string]any{
		"selection_id": stagedSelID,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("online sendMessage status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	cloudMsgID := resp.Header.Get(conversations.HeaderMessageID)
	cloudRunID := resp.Header.Get(conversations.HeaderRunID)
	if cloudMsgID == "" || cloudRunID == "" {
		t.Fatalf("missing cloud message_id=%q or run_id=%q", cloudMsgID, cloudRunID)
	}

	botMsg, err := botEnv.botsStore.Messages().Get(acmeCtx, cloudMsgID)
	if err != nil {
		t.Fatalf("bot store missing cloud-assigned message_id %s: %v", cloudMsgID, err)
	}
	if botMsg.ID != cloudMsgID || botMsg.RunID == nil || *botMsg.RunID != cloudRunID {
		t.Fatalf("bot message mismatch: got %+v want msg=%s run=%s", botMsg, cloudMsgID, cloudRunID)
	}
	botRun, err := botEnv.botsStore.Runs().Get(acmeCtx, cloudRunID)
	if err != nil {
		t.Fatalf("bot store missing cloud-assigned run_id %s: %v", cloudRunID, err)
	}
	if botRun.ID != cloudRunID || botQueuedRun.ID != cloudRunID {
		t.Fatalf("bot run mismatch: store=%s callback=%s want=%s", botRun.ID, botQueuedRun.ID, cloudRunID)
	}
	if botQueuedPin.SelectionID != stagedSelID || botQueuedPin.ResolvedModel != "cloud:google/gemini-4-neon" || botQueuedPin.ReasoningEffort != modelselect.ReasoningEffortHigh {
		t.Fatalf("bot selection pin mismatch: got %+v", botQueuedPin)
	}
	// Ensure bot did NOT mint any duplicate message/run rows.
	botMsgs, _ := botEnv.botsStore.Messages().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"conversation_id": cloudConvID},
		Limit:  50,
	})
	botRuns, _ := botEnv.botsStore.Runs().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"conversation_id": cloudConvID},
		Limit:  50,
	})
	if len(botMsgs.Items) != 1 || len(botRuns.Items) != 1 {
		t.Fatalf("expected exactly 1 message and 1 run on bot side, got msgs=%d runs=%d", len(botMsgs.Items), len(botRuns.Items))
	}
}

// TestCreateConversationValidatesBeforeForwardOrQueue verifies repository
// validation (ChannelID ownership, cross-tenant ID collisions) completes and
// commits before any live tunnel POST or offline command enqueue happens.
func TestCreateConversationValidatesBeforeForwardOrQueue(t *testing.T) {
	devRes := conversations.DeviceResolverFunc(func(_ context.Context, botID string) (string, bool, error) {
		if botID == atlasBotID {
			return atlasDeviceID, true, nil
		}
		return "", false, nil
	})

	// Seed a Globex conversation ID we can attempt to collide with from Acme.
	const globexConvID = "01J00000000000000000007701"
	const missingChannelID = "01J00000000000000000007702"

	// Subtest A: Online forwarder must receive ZERO live POST requests when
	// ChannelID is unowned/missing or conversation ID collides cross-tenant.
	t.Run("online_rejects_before_forward", func(t *testing.T) {
		var postForwards atomic.Int32
		onlineFwd := fakeForwarder{
			fn: func(w http.ResponseWriter, r *http.Request, _ string) error {
				if r.Method == http.MethodPost {
					postForwards.Add(1)
				}
				w.WriteHeader(http.StatusOK)
				return nil
			},
		}
		env := setupTestEnv(t, envOptions{
			forwarder:      onlineFwd,
			deviceResolver: devRes,
		})
		globexCtx := ports.WithAccount(context.Background(), globexAccountID)
		gb := globexBotID
		if err := env.botsStore.Conversations().Put(globexCtx, bots.Conversation{
			ID:        globexConvID,
			AccountID: globexAccountID,
			BotID:     &gb,
			Kind:      "direct",
			CreatedAt: env.clock.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed globex conv: %v", err)
		}

		ownerTok := env.mintToken(t, "owner@acme.test", "acme")
		resp, raw := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
			"kind":       "channel",
			"channel_id": missingChannelID,
		}, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("invalid channel_id status=%d want 404 body=%s", resp.StatusCode, raw)
		}
		if got := postForwards.Load(); got != 0 {
			t.Fatalf("expected 0 live POST forwards on invalid channel_id, got %d", got)
		}

		resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
			"id":   globexConvID,
			"kind": "direct",
		}, nil)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("cross-tenant ID collision status=%d want 409 body=%s", resp.StatusCode, raw)
		}
		if got := postForwards.Load(); got != 0 {
			t.Fatalf("expected 0 live POST forwards on cross-tenant ID collision, got %d", got)
		}
	})

	// Subtest B: Offline queue must enqueue ZERO commands when repository
	// validation fails inside inTx.
	t.Run("offline_rejects_before_enqueue", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		cmds := fakes.NewMemoryCommands(clk)
		offlineFwd := fakeForwarder{
			fn: func(http.ResponseWriter, *http.Request, string) error {
				return ports.ErrBotOffline
			},
		}
		env := setupTestEnv(t, envOptions{
			forwarder:      offlineFwd,
			commands:       cmds,
			deviceResolver: devRes,
		})
		globexCtx := ports.WithAccount(context.Background(), globexAccountID)
		gb := globexBotID
		if err := env.botsStore.Conversations().Put(globexCtx, bots.Conversation{
			ID:        globexConvID,
			AccountID: globexAccountID,
			BotID:     &gb,
			Kind:      "direct",
			CreatedAt: env.clock.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed globex conv: %v", err)
		}

		ownerTok := env.mintToken(t, "owner@acme.test", "acme")
		resp, raw := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
			"kind":       "channel",
			"channel_id": missingChannelID,
		}, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("offline invalid channel_id status=%d want 404 body=%s", resp.StatusCode, raw)
		}
		if pending := cmds.List(acmeAccountID, atlasDeviceID); len(pending) != 0 {
			t.Fatalf("expected 0 queued commands on invalid channel_id, got %d", len(pending))
		}

		resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
			"id":   globexConvID,
			"kind": "direct",
		}, nil)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("offline cross-tenant ID collision status=%d want 409 body=%s", resp.StatusCode, raw)
		}
		if pending := cmds.List(acmeAccountID, atlasDeviceID); len(pending) != 0 {
			t.Fatalf("expected 0 queued commands on cross-tenant ID collision, got %d", len(pending))
		}
	})
}

// TestSendMessageCommitsBeforeLiveForwardAndFallsBackOnTOCTOU verifies:
//   - Cloud Postgres commits msgRec + runRec BEFORE forwarder.Forward fires,
//     so hugod sees committed parent rows and run status/fence transitions
//     synced back during forward are NEVER clobbered back to queued/fence=0.
//   - If the bot disconnects between pre-flight probe and post-commit Forward
//     (TOCTOU ErrBotOffline), SendMessage falls back to Commands.Enqueue (202)
//     so the committed message and run still deliver on reconnect.
func TestSendMessageCommitsBeforeLiveForwardAndFallsBackOnTOCTOU(t *testing.T) {
	devRes := conversations.DeviceResolverFunc(func(_ context.Context, botID string) (string, bool, error) {
		if botID == atlasBotID {
			return atlasDeviceID, true, nil
		}
		return "", false, nil
	})

	t.Run("commits_before_forward_no_fence_clobber", func(t *testing.T) {
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		var envRef *testEnv
		var sawCommittedMsg, sawCommittedRun bool
		var forwardedRunID string

		fwd := fakeForwarder{
			fn: func(w http.ResponseWriter, r *http.Request, _ string) error {
				if r.Method == http.MethodGet && r.Header.Get(conversations.HeaderForwardProbe) == "1" {
					w.WriteHeader(http.StatusOK)
					return nil
				}
				msgID := r.Header.Get(conversations.HeaderMessageID)
				runID := r.Header.Get(conversations.HeaderRunID)
				forwardedRunID = runID

				if _, err := envRef.botsStore.Messages().Get(acmeCtx, msgID); err == nil {
					sawCommittedMsg = true
				}
				runRow, err := envRef.botsStore.Runs().Get(acmeCtx, runID)
				if err == nil {
					sawCommittedRun = true
					// Simulate hugod immediately transitioning the run to running/fence=1
					// in Cloud Postgres while Forward is in flight.
					runRow.Status = "running"
					runRow.Fence = 1
					if putErr := envRef.botsStore.Runs().Put(acmeCtx, runRow); putErr != nil {
						t.Errorf("simulate hugod run transition: %v", putErr)
					}
				}
				w.WriteHeader(http.StatusOK)
				return nil
			},
		}

		env := setupTestEnv(t, envOptions{
			forwarder:      fwd,
			deviceResolver: devRes,
		})
		envRef = env
		ownerTok := env.mintToken(t, "owner@acme.test", "acme")

		resp, raw := env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, map[string]any{
			"text": "Commit before forward check",
		}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("sendMessage status=%d want 200 body=%s", resp.StatusCode, raw)
		}
		if !sawCommittedMsg || !sawCommittedRun {
			t.Fatalf("expected msg & run committed before Forward fired (msg=%v run=%v)", sawCommittedMsg, sawCommittedRun)
		}
		afterRun, err := env.botsStore.Runs().Get(acmeCtx, forwardedRunID)
		if err != nil {
			t.Fatalf("get run after sendMessage: %v", err)
		}
		if afterRun.Status != "running" || afterRun.Fence != 1 {
			t.Fatalf("run transition clobbered! got status=%q fence=%d want running/1", afterRun.Status, afterRun.Fence)
		}
	})

	t.Run("toctou_offline_after_commit_falls_back_to_commands_queue", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		cmds := fakes.NewMemoryCommands(clk)
		toctouFwd := fakeForwarder{
			fn: func(w http.ResponseWriter, r *http.Request, _ string) error {
				if r.Method == http.MethodGet && r.Header.Get(conversations.HeaderForwardProbe) == "1" {
					// Pre-flight sees bot online.
					w.WriteHeader(http.StatusOK)
					return nil
				}
				// Bot disconnects right before post-commit live POST.
				return ports.ErrBotOffline
			},
		}
		env := setupTestEnv(t, envOptions{
			forwarder:      toctouFwd,
			commands:       cmds,
			deviceResolver: devRes,
		})
		ownerTok := env.mintToken(t, "owner@acme.test", "acme")
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

		resp, raw := env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, map[string]any{
			"text": "TOCTOU disconnect fallback",
		}, nil)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("TOCTOU fallback status=%d want 202 body=%s", resp.StatusCode, raw)
		}
		if resp.Header.Get(conversations.HeaderCommandID) == "" {
			t.Fatalf("expected X-Hugo-Command-Id header on 202 TOCTOU fallback")
		}
		msgID := resp.Header.Get(conversations.HeaderMessageID)
		runID := resp.Header.Get(conversations.HeaderRunID)
		if _, err := env.botsStore.Messages().Get(acmeCtx, msgID); err != nil {
			t.Fatalf("expected persisted message %s on TOCTOU fallback: %v", msgID, err)
		}
		if _, err := env.botsStore.Runs().Get(acmeCtx, runID); err != nil {
			t.Fatalf("expected persisted run %s on TOCTOU fallback: %v", runID, err)
		}
		pending := cmds.List(acmeAccountID, atlasDeviceID)
		if len(pending) != 1 || pending[0].Type != conversations.CommandKindSendMessage {
			t.Fatalf("expected 1 queued send_message command on TOCTOU fallback, got %+v", pending)
		}
	})
}

type devicesCommandsAdapter struct {
	repo *devices.CommandRepo
}

func (a devicesCommandsAdapter) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	cmd, err := a.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return ports.Command{
		DeviceID:  cmd.DeviceID,
		CSeq:      cmd.CSeq,
		AccountID: cmd.AccountID,
		Type:      cmd.Type,
		Payload:   json.RawMessage(cmd.Payload),
		Status:    ports.CommandStatus(cmd.Status),
		CreatedAt: cmd.CreatedAt,
	}, nil
}

type failingCommandsPort struct {
	err error
	fn  func(ctx context.Context) error
}

func (f failingCommandsPort) Enqueue(ctx context.Context, _ string, _ string, _ json.RawMessage) (ports.Command, error) {
	if f.fn != nil {
		return ports.Command{}, f.fn(ctx)
	}
	return ports.Command{}, f.err
}

// TestOfflineQueueRealDevicesStoreSingleConnSQLiteAndCompensation exercises
// offline CreateConversation + SendMessage against a real *bots.Store and
// *devices.Store sharing a single-connection SQLite DB (SetMaxOpenConns(1)),
// proving zero nested-transaction deadlocks, and verifies compensating cleanup
// + staged selection_id restoration when Commands.Enqueue fails.
func TestOfflineQueueRealDevicesStoreSingleConnSQLiteAndCompensation(t *testing.T) {
	devRes := conversations.DeviceResolverFunc(func(_ context.Context, botID string) (string, bool, error) {
		if botID == atlasBotID {
			return atlasDeviceID, true, nil
		}
		return "", false, nil
	})
	offlineFwd := fakeForwarder{
		fn: func(http.ResponseWriter, *http.Request, string) error {
			return ports.ErrBotOffline
		},
	}

	t.Run("single_conn_sqlite_real_bots_and_devices_stores_no_deadlock", func(t *testing.T) {
		ctx := context.Background()
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		dbPath := filepath.Join(t.TempDir(), "single_conn_offline.db")

		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("migrate.OpenBot Up: %v", err)
		}
		_ = runner.Close()

		cs, err := corestore.Open(ctx, corestore.Config{
			Dialect: corestore.DialectSQLite,
			DSN:     dbPath,
			Clock:   clk,
		})
		if err != nil {
			t.Fatalf("corestore.Open: %v", err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		if err := cs.Migrate(ctx); err != nil {
			t.Fatalf("corestore.Migrate: %v", err)
		}

		// Explicitly enforce single-connection SQLite pool (SetMaxOpenConns(1)):
		// nesting devices.CommandRepo.Enqueue inside bots.Store.InTx would deadlock!
		sqlDB, err := cs.DB().DB()
		if err != nil {
			t.Fatalf("cs.DB().DB(): %v", err)
		}
		sqlDB.SetMaxOpenConns(1)

		bs, err := bots.New(cs.DB(), bots.DialectSQLite, bots.WithClock(clk))
		if err != nil {
			t.Fatalf("bots.New: %v", err)
		}
		ds, err := devices.NewStore(cs.DB(), devices.DialectSQLite, devices.WithClock(clk))
		if err != nil {
			t.Fatalf("devices.NewStore: %v", err)
		}

		// Seed account, user, Casbin role, bot, and real device row.
		if err := cs.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "team"}); err != nil {
			t.Fatalf("seed account: %v", err)
		}
		if err := cs.Users().Put(ctx, corestore.User{
			ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: strPtr("Acme Owner"), AuthType: "sso", Status: "active", CreatedAt: clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed user: %v", err)
		}
		if _, err := authzload.LoadDefaultGORM(ctx, cs.DB()); err != nil {
			t.Fatalf("LoadDefaultGORM: %v", err)
		}
		enf, err := authzenforcer.New(authzenforcer.Config{DB: cs.DB()})
		if err != nil {
			t.Fatalf("authzenforcer.New: %v", err)
		}
		if _, err := enf.AddGroupingPolicy(ctx, "user:"+acmeOwnerID, "role:owner", authzenforcer.DomainForAccount(acmeAccountID)); err != nil {
			t.Fatalf("AddGroupingPolicy: %v", err)
		}

		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		if err := bs.Bots().Put(acmeCtx, bots.Bot{
			ID: atlasBotID, Name: "atlas", Instructions: "Atlas", Models: bots.JSON(`{}`),
			Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1,
		}); err != nil {
			t.Fatalf("seed bot: %v", err)
		}
		if err := ds.Devices.Put(acmeCtx, devices.Device{
			ID:        atlasDeviceID,
			AccountID: acmeAccountID,
			Name:      "atlas-host",
			Kind:      devices.DeviceKindServer,
			PublicKey: make([]byte, 32),
			CreatedAt: clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed device: %v", err)
		}

		h, err := conversations.NewHandler(conversations.Config{
			Bots:           bs.Bots(),
			Conversations:  bs.Conversations(),
			Messages:       bs.Messages(),
			Runs:           bs.Runs(),
			Tx:             bs,
			Clock:          clk,
			Enforcer:       enf,
			Forwarder:      offlineFwd,
			Commands:       devicesCommandsAdapter{repo: ds.Commands},
			DeviceResolver: devRes,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		authn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
			SigningKey: testSigningKeyHex,
			Env:        "ci",
			Store:      cs,
			Clock:      clk,
		})
		if err != nil {
			t.Fatalf("NewJWTAuthenticator: %v", err)
		}
		mw, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
			Enforcer:      enf,
			Authenticator: authn,
			Clock:         clk,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(httpx.RequestID)
		r.Use(mw.Handler)
		gen.HandlerFromMux(conversations.WrapServer(nil, h), r)
		srv := httptest.NewServer(r)
		t.Cleanup(srv.Close)

		tok, err := dev.MintToken(dev.MintOptions{
			User: "owner@acme.test", Account: "acme", TTL: time.Hour, Env: "ci", SigningKey: testSigningKeyHex, Now: clk.Now,
		})
		if err != nil {
			t.Fatalf("MintToken: %v", err)
		}

		// Tight 5s timeout ensures any nested-tx deadlock immediately fails the test.
		client := &http.Client{Timeout: 5 * time.Second}
		doPost := func(path string, payload any) (*http.Response, []byte) {
			rawReq, _ := json.Marshal(payload)
			req, _ := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(rawReq))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("POST %s failed (possible deadlock): %v", path, err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			return resp, body
		}

		resp, raw := doPost("/api/v1/bots/"+atlasBotID+"/conversations", map[string]any{
			"kind":  "direct",
			"title": "Single Conn SQLite Offline",
		})
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("single-conn offline createConversation status=%d want 202 body=%s", resp.StatusCode, raw)
		}
		var conv gen.Conversation
		_ = json.Unmarshal(raw, &conv)
		if conv.Id == nil || *conv.Id == "" {
			t.Fatalf("missing conv id: %s", raw)
		}

		resp, raw = doPost("/api/v1/conversations/"+*conv.Id+"/messages", map[string]any{
			"text": "Offline message on single-conn SQLite",
		})
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("single-conn offline sendMessage status=%d want 202 body=%s", resp.StatusCode, raw)
		}

		pending, err := ds.Commands.ListPending(acmeCtx, atlasDeviceID, 10)
		if err != nil {
			t.Fatalf("ListPending: %v", err)
		}
		if len(pending) != 2 {
			t.Fatalf("pending commands in real devices.Store=%d want 2", len(pending))
		}
		if pending[0].Type != conversations.CommandKindCreateConversation || pending[1].Type != conversations.CommandKindSendMessage {
			t.Fatalf("unexpected command types: %q, %q", pending[0].Type, pending[1].Type)
		}
	})

	t.Run("enqueue_failure_compensates_db_and_restores_staged_selection", func(t *testing.T) {
		env := setupTestEnv(t, envOptions{
			forwarder:      offlineFwd,
			commands:       failingCommandsPort{err: errors.New("command queue unavailable")},
			deviceResolver: devRes,
		})
		ownerTok := env.mintToken(t, "owner@acme.test", "acme")
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

		const compCreateSelID = "01J00000000000000000006601"
		const compConvID = "01J00000000000000000006602"
		const compSendSelID = "01J00000000000000000006603"

		if _, err := env.staged.Put(acmeCtx, modelselect.StagedPrompt{
			SelectionID:     compCreateSelID,
			AccountID:       acmeAccountID,
			BotID:           atlasBotID,
			ConversationID:  compConvID,
			ActorUserID:     acmeOwnerID,
			ModeRequested:   modelselect.SelectionModeCloud,
			ResolvedTarget:  "cloud:google/gemini-4-neon",
			ReasoningEffort: modelselect.ReasoningEffortLow,
			PromptPayload:   []byte(`{"blocks":[{"kind":"text","text":"create comp"}]}`),
		}, 2*time.Minute); err != nil {
			t.Fatalf("stage create prompt: %v", err)
		}
		if _, err := env.staged.Put(acmeCtx, modelselect.StagedPrompt{
			SelectionID:     compSendSelID,
			AccountID:       acmeAccountID,
			BotID:           atlasBotID,
			ConversationID:  seededAcmeConv,
			ActorUserID:     acmeOwnerID,
			ModeRequested:   modelselect.SelectionModeCloud,
			ResolvedTarget:  "cloud:google/gemini-4-neon",
			ReasoningEffort: modelselect.ReasoningEffortMedium,
			PromptPayload:   []byte(`{"blocks":[{"kind":"text","text":"send comp"}]}`),
		}, 2*time.Minute); err != nil {
			t.Fatalf("stage send prompt: %v", err)
		}

		// Failing Enqueue on offline CreateConversation -> 500 + deleted conversation + restored staged selection.
		resp, raw := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
			"id":           compConvID,
			"kind":         "direct",
			"title":        "Should Compensate",
			"selection_id": compCreateSelID,
		}, nil)
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("failing enqueue createConversation status=%d want 500 body=%s", resp.StatusCode, raw)
		}
		if _, err := env.botsStore.Conversations().Get(acmeCtx, compConvID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected conversation %s to be compensated/deleted, got err=%v", compConvID, err)
		}
		if sel, found, err := env.handler.ActiveSelections().GetActiveSelection(acmeCtx, compConvID); err != nil || found {
			t.Fatalf("expected active_selection cleared for rolled-back new conversation %s, got found=%v sel=%+v err=%v", compConvID, found, sel, err)
		}

		// Failing Enqueue on existing conversation ID without prior active_selection restores priorConv and clears leaked active_selection.
		origConv, err := env.botsStore.Conversations().Get(acmeCtx, seededAcmeConv)
		if err != nil {
			t.Fatalf("get seededAcmeConv before failing upsert: %v", err)
		}
		origTitle := ""
		if origConv.Title != nil {
			origTitle = *origConv.Title
		}
		resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
			"id":    seededAcmeConv,
			"kind":  "direct",
			"title": "Mutated Title That Must Roll Back",
			"selection": map[string]any{
				"mode":             "manual",
				"model_ref":        "cloud:google/gemini-4-neon",
				"reasoning_effort": "low",
			},
		}, nil)
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("failing enqueue existing conv status=%d want 500 body=%s", resp.StatusCode, raw)
		}
		restoredConv, err := env.botsStore.Conversations().Get(acmeCtx, seededAcmeConv)
		if err != nil {
			t.Fatalf("existing conversation %s should still exist after rollback: %v", seededAcmeConv, err)
		}
		gotTitle := ""
		if restoredConv.Title != nil {
			gotTitle = *restoredConv.Title
		}
		if gotTitle != origTitle {
			t.Fatalf("existing conversation title not restored: got %q want %q", gotTitle, origTitle)
		}
		if sel, found, err := env.handler.ActiveSelections().GetActiveSelection(acmeCtx, seededAcmeConv); err != nil || found {
			t.Fatalf("expected active_selection cleared when prior selection was unset on %s, got found=%v sel=%+v err=%v", seededAcmeConv, found, sel, err)
		}

		// Failing Enqueue on offline SendMessage -> 500 + deleted message/run + cleared active_selection + restored staged selection.
		msgsBefore, _ := env.botsStore.Messages().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"conversation_id": seededAcmeConv}, Limit: 50})
		runsBefore, _ := env.botsStore.Runs().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"conversation_id": seededAcmeConv}, Limit: 50})

		resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", ownerTok, map[string]any{
			"selection_id": compSendSelID,
		}, nil)
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("failing enqueue sendMessage status=%d want 500 body=%s", resp.StatusCode, raw)
		}
		msgsAfter, _ := env.botsStore.Messages().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"conversation_id": seededAcmeConv}, Limit: 50})
		runsAfter, _ := env.botsStore.Runs().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"conversation_id": seededAcmeConv}, Limit: 50})
		if len(msgsAfter.Items) != len(msgsBefore.Items) || len(runsAfter.Items) != len(runsBefore.Items) {
			t.Fatalf("expected message & run rows compensated on enqueue failure: msgs %d->%d runs %d->%d",
				len(msgsBefore.Items), len(msgsAfter.Items), len(runsBefore.Items), len(runsAfter.Items))
		}
		if sel, found, err := env.handler.ActiveSelections().GetActiveSelection(acmeCtx, seededAcmeConv); err != nil || found {
			t.Fatalf("expected active_selection cleared after sendMessage rollback on %s, got found=%v sel=%+v err=%v", seededAcmeConv, found, sel, err)
		}
		if active := env.staged.ActiveCount(acmeAccountID); active != 2 {
			t.Fatalf("expected both staged prompts restored after enqueue failure, got ActiveCount=%d want 2", active)
		}

		// Failing Enqueue when prior active_selection existed restores the prior selection instead of deleting it.
		priorSel := modelselect.ModelSelection{
			Mode:            modelselect.SelectionModeManual,
			ModelRef:        "cloud:anthropic/claude-opus",
			ReasoningEffort: modelselect.ReasoningEffortHigh,
		}
		if err := env.handler.ActiveSelections().SetActiveSelection(acmeCtx, seededAcmeConv, priorSel); err != nil {
			t.Fatalf("seed prior active_selection: %v", err)
		}
		resp, raw = env.doJSON(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", ownerTok, map[string]any{
			"id":    seededAcmeConv,
			"kind":  "direct",
			"title": "Mutated Title With Prior Selection",
			"selection": map[string]any{
				"mode":             "manual",
				"model_ref":        "cloud:google/gemini-4-neon",
				"reasoning_effort": "low",
			},
		}, nil)
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("failing enqueue with prior selection status=%d want 500 body=%s", resp.StatusCode, raw)
		}
		restoredSel, found, err := env.handler.ActiveSelections().GetActiveSelection(acmeCtx, seededAcmeConv)
		if err != nil || !found || restoredSel != priorSel {
			t.Fatalf("expected prior active_selection restored, got found=%v sel=%+v want %+v err=%v", found, restoredSel, priorSel, err)
		}
	})

	t.Run("enqueue_canceled_ctx_still_compensates_via_without_cancel", func(t *testing.T) {
		var cancelReq context.CancelFunc
		env := setupTestEnv(t, envOptions{
			forwarder: offlineFwd,
			commands: failingCommandsPort{
				fn: func(ctx context.Context) error {
					if cancelReq != nil {
						cancelReq()
					}
					return context.Canceled
				},
			},
			deviceResolver: devRes,
		})
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		const canceledSelID = "01J00000000000000000006609"
		if _, err := env.staged.Put(acmeCtx, modelselect.StagedPrompt{
			SelectionID:     canceledSelID,
			AccountID:       acmeAccountID,
			BotID:           atlasBotID,
			ConversationID:  seededAcmeConv,
			ActorUserID:     acmeOwnerID,
			ModeRequested:   modelselect.SelectionModeCloud,
			ResolvedTarget:  "cloud:google/gemini-4-neon",
			ReasoningEffort: modelselect.ReasoningEffortLow,
			PromptPayload:   []byte(`{"blocks":[{"kind":"text","text":"canceled ctx"}]}`),
		}, 2*time.Minute); err != nil {
			t.Fatalf("stage canceled ctx prompt: %v", err)
		}

		msgsBefore, _ := env.botsStore.Messages().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"conversation_id": seededAcmeConv}, Limit: 50})
		runsBefore, _ := env.botsStore.Runs().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"conversation_id": seededAcmeConv}, Limit: 50})

		reqCtx, cancel := context.WithCancel(context.Background())
		cancelReq = cancel
		defer cancel()
		rawReq, _ := json.Marshal(map[string]any{"selection_id": canceledSelID})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+seededAcmeConv+"/messages", bytes.NewReader(rawReq)).WithContext(reqCtx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+env.mintToken(t, "owner@acme.test", "acme"))
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)

		msgsAfter, _ := env.botsStore.Messages().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"conversation_id": seededAcmeConv}, Limit: 50})
		runsAfter, _ := env.botsStore.Runs().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"conversation_id": seededAcmeConv}, Limit: 50})
		if len(msgsAfter.Items) != len(msgsBefore.Items) || len(runsAfter.Items) != len(runsBefore.Items) {
			t.Fatalf("canceled ctx leaked message/run rows: msgs %d->%d runs %d->%d",
				len(msgsBefore.Items), len(msgsAfter.Items), len(runsBefore.Items), len(runsAfter.Items))
		}
		if active := env.staged.ActiveCount(acmeAccountID); active != 1 {
			t.Fatalf("canceled ctx did not restore staged prompt: ActiveCount=%d want 1", active)
		}
	})
}

// TestWireAppRegistersHandlerOnCloudApp verifies WireApp cleanly wires
// conversations, default GORMDeviceResolver, and optional modelselect ports
// into hugo-cloud's App when authz.enforcer is active.
func TestWireAppRegistersHandlerOnCloudApp(t *testing.T) {
	// Non-Postgres role is a safe no-op.
	hubApp := &app.App{Config: app.Config{Role: app.RoleHub}, Repos: app.NewRepos()}
	conversations.WireApp(hubApp)
	if _, ok := hubApp.Repos.Lookup("api.conversations"); ok {
		t.Fatalf("expected WireApp to skip non-postgres hub role")
	}

	// Postgres role with core.store + authz.enforcer registers api.conversations,
	// default GORMDeviceResolver, and optional modelselect.* ports.
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wire_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("cs.Migrate: %v", err)
	}
	if _, err := authzload.LoadDefaultGORM(ctx, cs.DB()); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: cs.DB()})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	staged := msfake.NewStagedPromptStore(clk)
	receipts := msfake.NewSelectionReceiptRepo(clk)
	selector := msfake.NewModelSelector(nil, nil, staged, receipts, clk)

	apiApp := &app.App{
		Config: app.Config{Role: app.RoleAPI},
		Repos:  app.NewRepos(),
		Clock:  clk,
	}
	apiApp.Repos.Register("core.store", cs)
	apiApp.Repos.Register("authz.enforcer", enf)
	apiApp.Repos.Register("modelselect.selector", selector)
	apiApp.Repos.Register("modelselect.staged_prompts", staged)
	apiApp.Repos.Register("modelselect.receipts", receipts)

	if appStore, err := approvals.OpenGORM(cs.DB()); err == nil {
		_ = appStore
	}
	conversations.WireApp(apiApp)
	if _, ok := apiApp.Repos.Lookup("api.conversations"); !ok {
		t.Fatalf("expected WireApp to register api.conversations")
	}
	if apiApp.Server == nil {
		t.Fatalf("expected WireApp to wrap apiApp.Server")
	}

	// Verify default GORMDeviceResolver resolves bot.ComputerID -> computers.device_id
	// and enforces tenant isolation.
	rawDev, ok := apiApp.Repos.Lookup("conversations.device_resolver")
	if !ok {
		t.Fatalf("expected WireApp to register default conversations.device_resolver")
	}
	devResolver, ok := rawDev.(conversations.DeviceResolver)
	if !ok {
		t.Fatalf("conversations.device_resolver wrong type %T", rawDev)
	}

	rawBots, ok := apiApp.Repos.Lookup("bots.store")
	if !ok {
		t.Fatalf("expected WireApp to register bots.store")
	}
	bs := rawBots.(*bots.Store)

	const compID = "01J00000000000000000000501"
	const devID = "01J00000000000000000000601"
	if err := cs.DB().Exec(
		`INSERT INTO computers (id, account_id, name, provider, size, state, role, always_on, device_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		compID, acmeAccountID, "atlas-box", "fly", "small", "running", "bot", true, devID, clk.Now().UTC(),
	).Error; err != nil {
		t.Fatalf("insert computer row: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if err := cs.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "team"}); err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	if err := bs.Bots().Put(acmeCtx, bots.Bot{
		ID:           atlasBotID,
		Name:         "atlas",
		Instructions: "Atlas",
		Models:       bots.JSON(`{}`),
		ComputerID:   strPtr(compID),
		Placement:    "host",
		ApprovalMode: "auto",
		MemoryOn:     true,
		Version:      1,
	}); err != nil {
		t.Fatalf("seed bot with computer_id: %v", err)
	}

	gotDev, found, err := devResolver.ResolveBotDevice(acmeCtx, atlasBotID)
	if err != nil || !found || gotDev != devID {
		t.Fatalf("ResolveBotDevice(acme, atlas) = (%q, %v, %v), want (%q, true, nil)", gotDev, found, err, devID)
	}
	// Cross-tenant lookup must not resolve another tenant's device.
	if crossDev, crossFound, crossErr := devResolver.ResolveBotDevice(globexCtx, atlasBotID); crossErr != nil || crossFound || crossDev != "" {
		t.Fatalf("ResolveBotDevice(globex, atlas) = (%q, %v, %v), want (\"\", false, nil)", crossDev, crossFound, crossErr)
	}
}

// TestBugbotR1_CanceledLookupReturns408AndIsNotCachedByIdempotency verifies
// that a client-canceled lookup in handleLookupError writes HTTP 408
// (request_canceled) instead of returning implicitly as 200 OK, so
// httpx.IdempotencyMiddleware never caches an empty 200 OK response on retries
// carrying the same Idempotency-Key.
func TestBugbotR1_CanceledLookupReturns408AndIsNotCachedByIdempotency(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t, envOptions{})
	const idemKey = "idem-canceled-lookup-r1-001"
	body := []byte(`{"title":"Retry After Cancel"}`)

	idempRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	idempMW := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  idempRepo,
		Clock: env.clock,
	})

	principal := authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(acmeOwnerID),
		UserID:    acmeOwnerID,
		AccountID: acmeAccountID,
	}

	var cancelNext atomic.Bool
	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := authzenforcer.WithPrincipal(req.Context(), principal)
			ctx = ports.WithAccount(ctx, acmeAccountID)
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	r.Use(idempMW)
	// Simulate client disconnect occurring after Idempotency-Key lookup and authz
	// have started, right before CreateConversation runs its bot lookup (`h.bots.Get`).
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if cancelNext.Swap(false) {
				cctx, cancel := context.WithCancel(req.Context())
				cancel()
				req = req.WithContext(cctx)
			}
			next.ServeHTTP(w, req)
		})
	})
	gen.HandlerFromMux(conversations.WrapServer(nil, env.handler), r)

	// First request disconnects mid-lookup -> handleLookupError receives context.Canceled
	// and MUST write HTTP 408 (never implicit 200 OK).
	cancelNext.Store(true)
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", bytes.NewReader(body))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Idempotency-Key", idemKey)
	rec1 := httptest.NewRecorder()
	r.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusRequestTimeout {
		t.Fatalf("canceled request status = %d, want 408 (never implicit 200); body=%s", rec1.Code, rec1.Body.String())
	}
	var prob gen.Problem
	if err := json.Unmarshal(rec1.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 408 problem: %v (body=%s)", err, rec1.Body.String())
	}
	if prob.Code != httpx.CodeRequestCanceled {
		t.Fatalf("canceled problem code = %q, want %q", prob.Code, httpx.CodeRequestCanceled)
	}

	// Retry with the exact same Idempotency-Key and a live context must execute
	// normally and return 200 with a created conversation (not replay an empty 200).
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations", bytes.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Idempotency-Key", idemKey)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("retry after canceled lookup status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
	var created gen.Conversation
	if err := json.Unmarshal(rec2.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode retry conversation: %v (body=%s)", err, rec2.Body.String())
	}
	if created.Id == nil || *created.Id == "" {
		t.Fatalf("retry conversation missing id: %+v", created)
	}
}

// TestWireAppSkipsNonAPIRolesWithoutWarning verifies G-076: scheduler and
// worker roles (which use Postgres but do not mount authz.enforcer) skip
// conversations.WireApp cleanly without emitting an enforcer_missing warning.
func TestWireAppSkipsNonAPIRolesWithoutWarning(t *testing.T) {
	ctx := context.Background()
	for _, role := range []app.Role{app.RoleScheduler, app.RoleWorker, app.RoleHub} {
		t.Run(string(role), func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			a, err := app.New(ctx, app.Config{Role: role}, app.WithRegistrations(func(a *app.App) {
				a.Logger = logger
				conversations.WireApp(a)
			}))
			if err != nil {
				t.Fatalf("app.New(%s): %v", role, err)
			}
			t.Cleanup(func() { _ = a.Close(ctx) })

			if _, ok := a.Repos.Lookup("api.conversations"); ok {
				t.Fatalf("role %s: expected conversations.WireApp to skip non-API role", role)
			}
			if strings.Contains(buf.String(), "enforcer_missing") || strings.Contains(buf.String(), `"WARN"`) {
				t.Fatalf("role %s: unexpected warning from conversations.WireApp: %s", role, buf.String())
			}
		})
	}
}

func TestCR029_ListMessagesExtractsDMMessageBodyAndToolRefBlocks(t *testing.T) {
	env := setupTestEnv(t, envOptions{})
	ctx := ports.WithAccount(context.Background(), acmeAccountID)

	dmMsgID := "01J00000000000000000000591"
	toolRefMsgID := "01J00000000000000000000592"
	if err := env.botsStore.Messages().Put(ctx, bots.Message{
		ID:             dmMsgID,
		ConversationID: seededAcmeConv,
		Role:           "assistant",
		Blocks:         bots.JSON(`[{"kind":"dm_message","from_address":"@atlas/q3-report","to_address":"@scout/source-scan","body":"Please share Q3 ARR sources."}]`),
		CreatedAt:      env.clock.Now().UTC().Add(time.Minute),
	}); err != nil {
		t.Fatalf("put dm_message: %v", err)
	}
	if err := env.botsStore.Messages().Put(ctx, bots.Message{
		ID:             toolRefMsgID,
		ConversationID: seededAcmeConv,
		Role:           "tool",
		Blocks:         bots.JSON(`[{"kind":"tool_call","ref":"mcp.crm.export_leads"}]`),
		CreatedAt:      env.clock.Now().UTC().Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("put tool_call ref: %v", err)
	}
	imageAttMsgID := "01J00000000000000000000593"
	if err := env.botsStore.Messages().Put(ctx, bots.Message{
		ID:             imageAttMsgID,
		ConversationID: seededAcmeConv,
		Role:           "user",
		Blocks:         bots.JSON(`[{"kind":"text","text":"Screenshot attached"},{"kind":"image","ref":"sha256:deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567"}]`),
		CreatedAt:      env.clock.Now().UTC().Add(3 * time.Minute),
	}); err != nil {
		t.Fatalf("put image attachment message: %v", err)
	}
	imageOnlyMsgID := "01J00000000000000000000594"
	if err := env.botsStore.Messages().Put(ctx, bots.Message{
		ID:             imageOnlyMsgID,
		ConversationID: seededAcmeConv,
		Role:           "user",
		Blocks:         bots.JSON(`[{"kind":"image","ref":"sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"}]`),
		CreatedAt:      env.clock.Now().UTC().Add(4 * time.Minute),
	}); err != nil {
		t.Fatalf("put image-only message: %v", err)
	}
	runtimeDMEnvID := "01J00000000000000000000595"
	if err := env.botsStore.Messages().Put(ctx, bots.Message{
		ID:             runtimeDMEnvID,
		ConversationID: seededAcmeConv,
		Role:           "assistant",
		Blocks:         bots.JSON(`{"from_address":"@scout/source-scan","to_address":"@atlas/q3-report","intent":"result","text":"Runtime DM envelope delivered with 3 sources.","hop":1,"tainted":true,"delivery":"delivered"}`),
		CreatedAt:      env.clock.Now().UTC().Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("put runtime dmMessageEnvelope: %v", err)
	}

	tok := env.mintToken(t, "owner@acme.test", "acme")
	res, raw := env.doJSON(t, http.MethodGet, "/api/v1/conversations/"+seededAcmeConv+"/messages", tok, nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("ListMessages status=%d body=%s", res.StatusCode, string(raw))
	}
	var payload struct {
		Items []gen.Conversation `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	byID := make(map[string]string, len(payload.Items))
	for _, item := range payload.Items {
		if item.Id != nil && item.Title != nil {
			byID[*item.Id] = *item.Title
		}
	}
	wantDM := "[@atlas/q3-report -> @scout/source-scan] Please share Q3 ARR sources."
	if got := byID[dmMsgID]; got != wantDM {
		t.Errorf("dm_message extracted text = %q, want %q", got, wantDM)
	}
	if got := byID[toolRefMsgID]; got != "mcp.crm.export_leads" {
		t.Errorf("tool_call ref extracted text = %q, want %q", got, "mcp.crm.export_leads")
	}
	if got := byID[imageAttMsgID]; got != "Screenshot attached" {
		t.Errorf("image attachment message text = %q, want %q (must not leak image ref)", got, "Screenshot attached")
	}
	if got, hasTitle := byID[imageOnlyMsgID]; hasTitle {
		t.Errorf("image-only message unexpectedly extracted text %q (must not leak image ref)", got)
	}
	wantRuntimeDM := "[@scout/source-scan -> @atlas/q3-report] Runtime DM envelope delivered with 3 sources."
	if got := byID[runtimeDMEnvID]; got != wantRuntimeDM {
		t.Errorf("runtime dmMessageEnvelope extracted text = %q, want %q", got, wantRuntimeDM)
	}
}
