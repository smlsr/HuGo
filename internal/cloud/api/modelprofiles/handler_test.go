package modelprofiles_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/llm"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/modelrouter"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	modelprofilesapi "github.com/hugo-ai/hugo/internal/cloud/api/modelprofiles"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	modelselectfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

const (
	acmeAccountID   = "01H0000000000000000000ACME"
	globexAccountID = "01H00000000000000000GLOBEX"

	acmeOwnerID    = "01H00000000000000000AOWNER"
	acmeAdminID    = "01H00000000000000000AADMIN"
	acmeMemberID   = "01H0000000000000000AMEMBER"
	acmeMember2ID  = "01H000000000000000AMEMBER2"
	acmeViewerID   = "01H0000000000000000AVIEWER"
	acmeApproverID = "01H00000000000000AAPPROVER"
	acmeOperatorID = "01H00000000000000AOPERATOR"
	globexOwnerID  = "01H00000000000000000GOWNER"

	atlasBotID  = "01H000000000000000000ATLAS"
	scoutBotID  = "01H000000000000000000SCOUT"
	globexBotID = "01H000000000000000000GXB01"

	atlasDeviceID = "01H000000000000000000DEV01"

	testVirtualKeySecret = "vk-secret-cap-mdl-api-must-never-leak"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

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

type staticSecrets map[string]string

func (s staticSecrets) Get(_ context.Context, ref string) (string, error) {
	if v, ok := s[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (s staticSecrets) Put(_ context.Context, ref, val string) error {
	s[ref] = val
	return nil
}

type stubDeviceResolver struct {
	mu      sync.RWMutex
	devices map[string]string
}

func (r *stubDeviceResolver) ResolveBotDevice(_ context.Context, botID string) (string, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.devices[botID]
	return d, ok && d != "", nil
}

type stubForwarder struct {
	mu        sync.Mutex
	online    bool
	calls     int
	lastPath  string
	lastBody  []byte
	lastDevID string
}

func (f *stubForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastPath = r.URL.Path
	f.lastDevID = deviceID
	if r.Body != nil {
		f.lastBody, _ = io.ReadAll(r.Body)
	}
	if !f.online {
		return ports.ErrBotOffline
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true}`))
	return nil
}

type stubCommands struct {
	mu       sync.Mutex
	nextCSeq int64
	enqueued []ports.Command
}

func (c *stubCommands) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextCSeq++
	acct, _ := ports.RequireAccount(ctx)
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      c.nextCSeq,
		AccountID: acct,
		Type:      cmdType,
		Payload:   append(json.RawMessage(nil), payload...),
		Status:    ports.CommandStatusPending,
		CreatedAt: time.Now().UTC(),
	}
	c.enqueued = append(c.enqueued, cmd)
	return cmd, nil
}

type testEnv struct {
	t           *testing.T
	router      chi.Router
	handler     *modelprofilesapi.Handler
	clock       *fakeClock
	enforcer    *authzenforcer.Enforcer
	authzAudit  *authzenforcer.MemoryAuditRecorder
	approvals   *approvals.Store
	policyAudit *audit.Recorder
	taint       *taint.Tracker
	profiles    *modelselectfake.ModelProfileRepo
	policies    *modelselectfake.AccountModelPolicyRepo
	receipts    *modelselectfake.SelectionReceiptRepo
	stageStore  *stage.Store
	redisFake   *stage.FakeRedis
	botsStore   *bots.Store
	bus         *corefakes.MemoryBus
	idemRepo    *corefakes.MemoryRepo[httpx.IdempotencyRecord]
	forwarder   *stubForwarder
	commands    *stubCommands
	devResolver *stubDeviceResolver
	logBuf      *syncBuffer
	eventsMu    sync.Mutex
	events      []gen.EventEnvelope
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("could not find repo root from %s", wd)
	return ""
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	clk := newFakeClock()
	root := repoRoot(t)
	fixturesDir := filepath.Join(root, "fixtures", "data")

	// Open SQLite DB migrated with all migrations (bots, approvals/audit_events, casbin_rules).
	dbPath := filepath.Join(t.TempDir(), "cap_mdl_api_test.db")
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

	appStore, err := approvals.OpenGORM(cs.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	policyAudit := audit.New(appStore.AuditChain(), audit.WithClock(clk))

	// Load canonical Casbin policy.csv p-rows.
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

	// Assign canonical tenant roles in Casbin.
	for _, assign := range []struct {
		userID, role, accountID string
	}{
		{acmeOwnerID, "role:owner", acmeAccountID},
		{acmeAdminID, "role:admin", acmeAccountID},
		{acmeMemberID, "role:member", acmeAccountID},
		{acmeMember2ID, "role:member", acmeAccountID},
		{acmeViewerID, "role:viewer", acmeAccountID},
		{acmeApproverID, "role:approver", acmeAccountID},
		{acmeOperatorID, "role:operator", acmeAccountID},
		{globexOwnerID, "role:owner", globexAccountID},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, "user:"+assign.userID, assign.role, authzenforcer.DomainForAccount(assign.accountID)); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", assign.userID, err)
		}
	}

	// Seed bots in acme and globex.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	for _, seed := range []struct {
		c   context.Context
		bot bots.Bot
	}{
		{acmeCtx, bots.Bot{ID: atlasBotID, Name: "atlas", Instructions: "Atlas", Models: bots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1}},
		{acmeCtx, bots.Bot{ID: scoutBotID, Name: "scout", Instructions: "Scout", Models: bots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1}},
		{globexCtx, bots.Bot{ID: globexBotID, Name: "globex", Instructions: "Globex", Models: bots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1}},
	} {
		if err := bs.Bots().Put(seed.c, seed.bot); err != nil {
			t.Fatalf("seed bot %s: %v", seed.bot.ID, err)
		}
	}

	// Wire modelrouter fake HTTP server for classifier calls (zero live vendors).
	llmHandler, err := llm.NewHandlerFromDir(fixturesDir)
	if err != nil {
		t.Fatalf("llm.NewHandlerFromDir: %v", err)
	}
	routerHandler, err := modelrouter.NewHandlerFromDir(fixturesDir)
	if err != nil {
		t.Fatalf("modelrouter.NewHandlerFromDir: %v", err)
	}
	fakeLLMServer := httptest.NewServer(routerHandler.WrapLLM(llmHandler))
	t.Cleanup(fakeLLMServer.Close)

	bfClient, err := upstream.NewBifrostClient(upstream.Config{
		BaseURL:  fakeLLMServer.URL,
		VKHeader: "x-bf-vk",
	})
	if err != nil {
		t.Fatalf("upstream.NewBifrostClient: %v", err)
	}
	cls, err := selector.NewClassifier(selector.ClassifierConfig{
		Upstream:   bfClient,
		Model:      modelrouter.ModelID,
		Timeout:    2 * time.Second,
		VirtualKey: testVirtualKeySecret,
	})
	if err != nil {
		t.Fatalf("selector.NewClassifier: %v", err)
	}

	// Wire real AES-256-GCM stage.Store over stage.FakeRedis with injectable fakeClock.
	kmsKey := hex.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	wrapper, err := stage.NewSecretKMSWrapper(staticSecrets{stage.DefaultKMSKeySecretRef: kmsKey}, stage.DefaultKMSKeySecretRef)
	if err != nil {
		t.Fatalf("stage.NewSecretKMSWrapper: %v", err)
	}
	cipher, err := stage.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("stage.NewEnvelopeCipher: %v", err)
	}
	redisFake := stage.NewFakeRedis(clk)
	stageStore, err := stage.New(stage.Config{
		Backend:    redisFake,
		Cipher:     cipher,
		Clock:      clk,
		Logger:     logger,
		DefaultTTL: 180 * time.Second,
		MaxBytes:   4 << 20,
	})
	if err != nil {
		t.Fatalf("stage.New: %v", err)
	}

	policyRepo := modelselectfake.NewAccountModelPolicyRepo(clk)
	profileRepo := modelselectfake.NewModelProfileRepo(clk, modelselectfake.WithProfileLockChecker(policyRepo))
	receiptRepo := modelselectfake.NewSelectionReceiptRepo(clk)
	catalogProvider := selector.NewStaticCatalogProvider(selector.DefaultCloudCatalog())

	selSvc, err := selector.New(selector.Config{
		Profiles:   profileRepo,
		Policies:   policyRepo,
		Stage:      stageStore,
		Receipts:   receiptRepo,
		Catalog:    catalogProvider,
		Classifier: cls,
		Audit:      selector.NewAuditRecorder(policyAudit),
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("selector.New: %v", err)
	}

	taintTracker := taint.New()
	authzAudit := authzenforcer.NewMemoryAuditRecorder()
	bus := corefakes.NewMemoryBus(clk)
	idemRepo := corefakes.NewMemoryRepo(httpx.IdempotencyRecordID, corefakes.WithClone(httpx.CloneIdempotencyRecord))
	fwd := &stubForwarder{online: true}
	cmds := &stubCommands{}
	devRes := &stubDeviceResolver{devices: map[string]string{atlasBotID: atlasDeviceID}}

	h, err := modelprofilesapi.New(modelprofilesapi.Config{
		Profiles:       profileRepo,
		Policies:       policyRepo,
		Receipts:       receiptRepo,
		StagedPrompts:  stageStore,
		Selector:       selSvc,
		Catalog:        catalogProvider,
		Bots:           bs.Bots(),
		Conversations:  bs.Conversations(),
		Messages:       bs.Messages(),
		Runs:           bs.Runs(),
		DeviceResolver: devRes,
		Forwarder:      fwd,
		Commands:       cmds,
		Enforcer:       enf,
		Auditor:        authzAudit,
		PolicyAudit:    policyAudit,
		Taint:          taintTracker,
		Idempotency:    idemRepo,
		Bus:            bus,
		Clock:          clk,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("modelprofilesapi.New: %v", err)
	}

	env := &testEnv{
		t:           t,
		handler:     h,
		clock:       clk,
		enforcer:    enf,
		authzAudit:  authzAudit,
		approvals:   appStore,
		policyAudit: policyAudit,
		taint:       taintTracker,
		profiles:    profileRepo,
		policies:    policyRepo,
		receipts:    receiptRepo,
		stageStore:  stageStore,
		redisFake:   redisFake,
		botsStore:   bs,
		bus:         bus,
		idemRepo:    idemRepo,
		forwarder:   fwd,
		commands:    cmds,
		devResolver: devRes,
		logBuf:      logBuf,
	}

	// Capture every event emitted on acme and globex event bus topics.
	for _, acct := range []string{acmeAccountID, globexAccountID} {
		sub, err := bus.Subscribe(ctx, "events."+acct)
		if err != nil {
			t.Fatalf("bus.Subscribe(%s): %v", acct, err)
		}
		go func(s ports.Subscription) {
			for ev := range s.Messages() {
				var envelope gen.EventEnvelope
				if err := json.Unmarshal(ev.Payload, &envelope); err == nil {
					env.eventsMu.Lock()
					env.events = append(env.events, envelope)
					env.eventsMu.Unlock()
				}
			}
		}(sub)
		t.Cleanup(func() { _ = sub.Unsubscribe() })
	}

	r := chi.NewRouter()
	gen.HandlerWithOptions(modelprofilesapi.WrapServer(nil, h), gen.ChiServerOptions{
		BaseRouter: r,
	})
	env.router = r
	return env
}

func principalFor(accountID, userID string) *authzenforcer.Principal {
	return &authzenforcer.Principal{
		Subject:    "user:" + userID,
		AccountID:  accountID,
		UserID:     userID,
		AuthMethod: "session",
	}
}

func (e *testEnv) do(p *authzenforcer.Principal, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				e.t.Fatalf("marshal request body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if p != nil {
		ctx := authzenforcer.WithPrincipal(req.Context(), *p)
		ctx = ports.WithAccount(ctx, p.AccountID)
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) decodeJSON(rec *httptest.ResponseRecorder, dst any) {
	e.t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		e.t.Fatalf("decode JSON (status=%d body=%s): %v", rec.Code, rec.Body.String(), err)
	}
}

func (e *testEnv) assertProblem(rec *httptest.ResponseRecorder, wantStatus int, wantCode string) httpx.Problem {
	e.t.Helper()
	if rec.Code != wantStatus {
		e.t.Fatalf("status=%d want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var prob httpx.Problem
	e.decodeJSON(rec, &prob)
	if wantCode != "" && prob.Code != wantCode {
		e.t.Fatalf("problem.code=%q want %q; body=%s", prob.Code, wantCode, rec.Body.String())
	}
	return prob
}

func (e *testEnv) waitEvent(wantType string) gen.EventEnvelope {
	e.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		e.eventsMu.Lock()
		for _, ev := range e.events {
			if ev.Type == wantType {
				e.eventsMu.Unlock()
				return ev
			}
		}
		e.eventsMu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for bus event %q", wantType)
	return gen.EventEnvelope{}
}

func (e *testEnv) allEvents() []gen.EventEnvelope {
	time.Sleep(30 * time.Millisecond)
	e.eventsMu.Lock()
	defer e.eventsMu.Unlock()
	return append([]gen.EventEnvelope(nil), e.events...)
}

func (e *testEnv) auditEvents(accountID string) []approvals.AuditEvent {
	e.t.Helper()
	page, err := e.approvals.AuditEvents().List(ports.WithAccount(context.Background(), accountID), ports.ListOpts{Limit: 100})
	if err != nil {
		e.t.Fatalf("AuditEvents.List: %v", err)
	}
	return page.Items
}

// TestAC1_ProfileCRUDTestAndCasbinMatrix verifies AC1 & AC2:
//   - Full CRUD + POST /api/v1/model-profiles:test on acme (owner@acme.test)
//   - Optimistic concurrency version enforcement (409 Conflict on stale version)
//   - Casbin allow/deny across owner, admin, member, viewer, approver, operator
//   - member forbidden (403) on scope=account and locked_by_org=true profiles
//   - Post-authz idempotency isolation (viewer reusing owner's key gets 403)
//   - Cross-tenant 404 isolation (owner@globex.test -> acme profiles)
//   - AsyncAPI model.profile.changed event emitted with zero instructions/secrets.
func TestAC1_ProfileCRUDTestAndCasbinMatrix(t *testing.T) {
	env := newTestEnv(t)

	owner := principalFor(acmeAccountID, acmeOwnerID)
	admin := principalFor(acmeAccountID, acmeAdminID)
	member := principalFor(acmeAccountID, acmeMemberID)
	member2 := principalFor(acmeAccountID, acmeMember2ID)
	viewer := principalFor(acmeAccountID, acmeViewerID)
	approver := principalFor(acmeAccountID, acmeApproverID)
	operator := principalFor(acmeAccountID, acmeOperatorID)
	globexOwner := principalFor(globexAccountID, globexOwnerID)

	secretInstructions := "Route simple edits to cloud:google/gemini-3.5-flash; route hard proofs to cloud:google/gemini-4-neon. CONFIDENTIAL_INSTR_MARKER"

	// 1. Unauthenticated caller -> 401 across model-profiles routes.
	rec := env.do(nil, http.MethodGet, "/api/v1/model-profiles", nil, nil)
	env.assertProblem(rec, http.StatusUnauthorized, "")

	// 2. Owner creates an org-locked account profile with Idempotency-Key.
	createBody := map[string]any{
		"scope":                    "account",
		"slug":                     "acme-adaptive",
		"name":                     "Acme Adaptive Routing",
		"description":              "Default adaptive policy for Acme engineering",
		"instructions":             secretInstructions,
		"fallback_model_ref":       "cloud:google/gemini-4-neon",
		"default_reasoning_effort": "auto",
		"is_default":               true,
		"locked_by_org":            true,
	}
	rec = env.do(owner, http.MethodPost, "/api/v1/model-profiles", createBody, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-create-profile-1",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("owner create account profile status=%d want 201; body=%s", rec.Code, rec.Body.String())
	}
	var acctProf gen.ModelProfile
	env.decodeJSON(rec, &acctProf)
	if acctProf.Id == "" || acctProf.Scope != gen.ModelProfileScopeAccount || acctProf.Version != 1 || !acctProf.LockedByOrg {
		t.Fatalf("unexpected created profile: %+v", acctProf)
	}

	// Idempotent replay with same key & body returns the exact same profile ID.
	recReplay := env.do(owner, http.MethodPost, "/api/v1/model-profiles", createBody, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-create-profile-1",
	})
	if recReplay.Code != http.StatusCreated {
		t.Fatalf("idempotent replay status=%d want 201; body=%s", recReplay.Code, recReplay.Body.String())
	}
	var replayed gen.ModelProfile
	env.decodeJSON(recReplay, &replayed)
	if replayed.Id != acctProf.Id {
		t.Fatalf("idempotent replay minted new id=%q want %q", replayed.Id, acctProf.Id)
	}

	// Post-authz idempotency check: viewer sending owner's Idempotency-Key MUST get 403!
	recViewerIdem := env.do(viewer, http.MethodPost, "/api/v1/model-profiles", createBody, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-create-profile-1",
	})
	env.assertProblem(recViewerIdem, http.StatusForbidden, httpx.CodeForbidden)

	// Verify model.profile.changed AsyncAPI event was published with zero instructions text.
	ev := env.waitEvent("model.profile.changed")
	if strings.Contains(string(ev.Data), "CONFIDENTIAL_INSTR_MARKER") {
		t.Fatalf("model.profile.changed event leaked profile instructions: %s", string(ev.Data))
	}
	var profChanged gen.ModelProfileChangedEvent
	if err := json.Unmarshal(ev.Data, &profChanged); err != nil {
		t.Fatalf("unmarshal ModelProfileChangedEvent: %v", err)
	}
	if profChanged.ProfileID != acctProf.Id || profChanged.Op != "created" || profChanged.Version != 1 {
		t.Fatalf("unexpected ModelProfileChangedEvent: %+v", profChanged)
	}

	// 3. Casbin role matrix on create/read/update/delete/test:
	// - member CANNOT create scope=account profile (403)
	rec = env.do(member, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "account", "slug": "member-acct-try", "name": "Nope", "instructions": "Use flash", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	env.assertProblem(rec, http.StatusForbidden, httpx.CodeForbidden)

	// - member CANNOT set locked_by_org=true (403)
	rec = env.do(member, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "user", "slug": "member-lock-try", "name": "Nope", "instructions": "Use flash", "fallback_model_ref": "cloud:google/gemini-3.5-flash", "locked_by_org": true,
	}, nil)
	env.assertProblem(rec, http.StatusForbidden, httpx.CodeForbidden)

	// - viewer, approver, operator CANNOT create user profile (403)
	for name, p := range map[string]*authzenforcer.Principal{
		"viewer": viewer, "approver": approver, "operator": operator,
	} {
		r := env.do(p, http.MethodPost, "/api/v1/model-profiles", map[string]any{
			"scope": "user", "slug": name + "-try", "name": name, "instructions": "Use flash", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
		}, nil)
		if r.Code != http.StatusForbidden {
			t.Fatalf("%s createModelProfile status=%d want 403; body=%s", name, r.Code, r.Body.String())
		}
	}

	// - member CAN create own scope=user profile and scope=bot profile on atlas
	rec = env.do(member, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "user", "slug": "member-fast", "name": "Member Fast", "instructions": "Always pick economy flash.", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("member create user profile status=%d want 201; body=%s", rec.Code, rec.Body.String())
	}
	var userProf gen.ModelProfile
	env.decodeJSON(rec, &userProf)
	if userProf.OwnerUserId == nil || *userProf.OwnerUserId != acmeMemberID {
		t.Fatalf("user profile owner_user_id=%v want %q", userProf.OwnerUserId, acmeMemberID)
	}

	rec = env.do(member, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "bot", "bot_id": atlasBotID, "slug": "atlas-coding", "name": "Atlas Coding", "instructions": "Use flagship for coding.", "fallback_model_ref": "cloud:google/gemini-4-neon",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("member create bot profile status=%d want 201; body=%s", rec.Code, rec.Body.String())
	}
	var botProf gen.ModelProfile
	env.decodeJSON(rec, &botProf)

	// - member2 CANNOT read member's private scope=user profile (404), CAN read account & bot profiles (200)
	rec = env.do(member2, http.MethodGet, "/api/v1/model-profiles/"+userProf.Id, nil, nil)
	env.assertProblem(rec, http.StatusNotFound, httpx.CodeNotFound)
	rec = env.do(member2, http.MethodGet, "/api/v1/model-profiles/"+acctProf.Id, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("member2 get account profile status=%d want 200", rec.Code)
	}
	// - viewer CAN list and read account/bot profiles; approver & operator are denied model_profile:read (403)
	rec = env.do(viewer, http.MethodGet, "/api/v1/model-profiles?scope=account", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listModelProfiles for viewer status=%d want 200", rec.Code)
	}
	for name, p := range map[string]*authzenforcer.Principal{
		"approver": approver, "operator": operator,
	} {
		r := env.do(p, http.MethodGet, "/api/v1/model-profiles", nil, nil)
		if r.Code != http.StatusForbidden {
			t.Fatalf("%s listModelProfiles status=%d want 403", name, r.Code)
		}
	}

	// 4. Optimistic locking (version) & locked_by_org guard on PATCH:
	// - member attempting PATCH on locked account profile -> 403 profile_locked
	rec = env.do(member, http.MethodPatch, "/api/v1/model-profiles/"+acctProf.Id, map[string]any{
		"version": acctProf.Version, "name": "Hijacked",
	}, nil)
	env.assertProblem(rec, http.StatusForbidden, modelprofilesapi.CodeProfileLocked)

	// - admin CAN patch account profile with matching version=1 -> version=2
	rec = env.do(admin, http.MethodPatch, "/api/v1/model-profiles/"+acctProf.Id, map[string]any{
		"version": 1, "name": "Acme Adaptive v2",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin patch account profile status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var updatedAcct gen.ModelProfile
	env.decodeJSON(rec, &updatedAcct)
	if updatedAcct.Version != 2 || updatedAcct.Name != "Acme Adaptive v2" {
		t.Fatalf("unexpected patched profile: %+v", updatedAcct)
	}

	// - stale version=1 -> 409 Conflict
	rec = env.do(owner, http.MethodPatch, "/api/v1/model-profiles/"+acctProf.Id, map[string]any{
		"version": 1, "name": "Stale Update",
	}, nil)
	env.assertProblem(rec, http.StatusConflict, httpx.CodeConflict)

	// 5. Dry-run POST /api/v1/model-profiles:test (both by profile_id and inline profile_text)
	rec = env.do(owner, http.MethodPost, "/api/v1/model-profiles:test", map[string]any{
		"profile_id":    acctProf.Id,
		"bot_id":        atlasBotID,
		"sample_prompt": "Design a formally verified distributed consensus state machine with liveness proofs.",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("testModelProfile(profile_id) status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var testDec gen.SelectDecision
	env.decodeJSON(rec, &testDec)
	if testDec.ResolvedTarget == "" || testDec.Staged {
		t.Fatalf("testModelProfile should resolve non-empty target with staged=false: %+v", testDec)
	}

	rec = env.do(viewer, http.MethodPost, "/api/v1/model-profiles:test", map[string]any{
		"profile_text":       "Always pick the fastest economy model.",
		"fallback_model_ref": "cloud:google/gemini-3.5-flash",
		"sample_prompt":      "Fix typo in README",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer testModelProfile(inline) status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}

	// 6. Cross-tenant isolation: owner@globex.test gets 404 on GET, PATCH, DELETE, :test for acme profile!
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/model-profiles/" + acctProf.Id, nil},
		{http.MethodPatch, "/api/v1/model-profiles/" + acctProf.Id, map[string]any{"version": 2, "name": "Globex"}},
		{http.MethodDelete, "/api/v1/model-profiles/" + acctProf.Id, nil},
		{http.MethodPost, "/api/v1/model-profiles:test", map[string]any{"profile_id": acctProf.Id, "sample_prompt": "hello"}},
	} {
		r := env.do(globexOwner, tc.method, tc.path, tc.body, nil)
		env.assertProblem(r, http.StatusNotFound, httpx.CodeNotFound)
	}

	// 7. ErrProfileInUse (409 profile_in_use) when referenced by locked_profile_id; member delete own profile succeeds (204).
	rec = env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"lock_mode":         "profile_locked",
		"locked_profile_id": acctProf.Id,
		"allowed_modes":     []string{"profile"},
		"max_cost_tier":     "unlimited",
		"allow_local_byok":  false,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("lock profile in policy status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	rec = env.do(owner, http.MethodDelete, "/api/v1/model-profiles/"+acctProf.Id, nil, nil)
	env.assertProblem(rec, http.StatusConflict, modelprofilesapi.CodeProfileInUse)

	// Member deletes their own unlocked user profile -> 204 No Content.
	rec = env.do(member, http.MethodDelete, "/api/v1/model-profiles/"+userProf.Id, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("member delete own profile status=%d want 204; body=%s", rec.Code, rec.Body.String())
	}
	// Bot profile list filtering with cursor/limit pagination.
	rec = env.do(owner, http.MethodGet, "/api/v1/model-profiles?scope=bot&bot_id="+atlasBotID+"&limit=1", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list bot profiles status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var listResp gen.ModelProfileList
	env.decodeJSON(rec, &listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].Id != botProf.Id {
		t.Fatalf("expected botProf %q, got %+v", botProf.Id, listResp.Items)
	}
}

// TestAC2_PolicyCRUDStrictestWinsAndCatalog verifies AC2 & AC4 governance mechanics:
//   - GET/PUT /api/v1/model-policy (account default + bot override + role override)
//   - Optimistic version concurrency (409) & refusal to delete account default (422)
//   - DELETE /api/v1/model-policy/overrides/{overrideId} (204 + cross-tenant 404)
//   - Casbin allow/deny on model_policy:read and model_policy:admin
//   - GET /api/v1/model-policy/effective strictest-wins intersection across layers
//   - GET /api/v1/models/catalog filtering cloud: models + effective_policy banner
//   - AsyncAPI model.policy.changed event emitted.
func TestAC2_PolicyCRUDStrictestWinsAndCatalog(t *testing.T) {
	env := newTestEnv(t)

	owner := principalFor(acmeAccountID, acmeOwnerID)
	admin := principalFor(acmeAccountID, acmeAdminID)
	member := principalFor(acmeAccountID, acmeMemberID)
	viewer := principalFor(acmeAccountID, acmeViewerID)
	operator := principalFor(acmeAccountID, acmeOperatorID)
	globexOwner := principalFor(globexAccountID, globexOwnerID)

	// 1. Casbin deny: member, viewer, operator cannot PUT /api/v1/model-policy (403).
	for name, p := range map[string]*authzenforcer.Principal{
		"member": member, "viewer": viewer, "operator": operator,
	} {
		r := env.do(p, http.MethodPut, "/api/v1/model-policy", map[string]any{
			"lock_mode": "curated", "max_cost_tier": "standard", "allow_local_byok": false,
		}, nil)
		if r.Code != http.StatusForbidden {
			t.Fatalf("%s PUT /api/v1/model-policy status=%d want 403", name, r.Code)
		}
	}

	// 2. Owner upserts account default policy (curated, flagship tier, haiku + neon).
	rec := env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"lock_mode":            "curated",
		"allowed_modes":        []string{"cloud", "profile", "manual"},
		"allowed_cloud_models": []string{"cloud:anthropic/claude-haiku-4-5", "cloud:google/gemini-4-neon"},
		"max_cost_tier":        "flagship",
		"allow_local_byok":     true,
		"default_cloud_model":  "cloud:anthropic/claude-haiku-4-5",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT default policy status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var defPol gen.AccountModelPolicy
	env.decodeJSON(rec, &defPol)
	if defPol.Version != 1 || defPol.LockMode != gen.ModelLockModeCurated {
		t.Fatalf("unexpected default policy: %+v", defPol)
	}

	// Verify model.policy.changed event published.
	ev := env.waitEvent("model.policy.changed")
	var polChanged gen.ModelPolicyChangedEvent
	if err := json.Unmarshal(ev.Data, &polChanged); err != nil {
		t.Fatalf("unmarshal ModelPolicyChangedEvent: %v", err)
	}
	if polChanged.PolicyID != defPol.Id || polChanged.LockMode != "curated" {
		t.Fatalf("unexpected ModelPolicyChangedEvent: %+v", polChanged)
	}

	// 3. Stale version on default policy update -> 409 Conflict; deleting default policy -> 422.
	rec = env.do(admin, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"version": 99, "lock_mode": "unrestricted", "max_cost_tier": "unlimited", "allow_local_byok": true,
	}, nil)
	env.assertProblem(rec, http.StatusConflict, httpx.CodeConflict)

	rec = env.do(owner, http.MethodDelete, "/api/v1/model-policy/overrides/"+defPol.Id, nil, nil)
	env.assertProblem(rec, http.StatusUnprocessableEntity, httpx.CodeValidationFailed)

	// 4. Admin adds stricter role override for `member` (economy only, no local BYOK).
	rec = env.do(admin, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name":            "member",
		"lock_mode":            "curated",
		"allowed_modes":        []string{"cloud", "profile"},
		"allowed_cloud_models": []string{"cloud:anthropic/claude-haiku-4-5"},
		"max_cost_tier":        "economy",
		"allow_local_byok":     false,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT member role override status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var rolePol gen.AccountModelPolicy
	env.decodeJSON(rec, &rolePol)

	// Cross-tenant bot_id in PUT policy -> 404.
	rec = env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"bot_id": globexBotID, "lock_mode": "curated", "max_cost_tier": "economy",
	}, nil)
	env.assertProblem(rec, http.StatusNotFound, httpx.CodeNotFound)

	// 5. GET /api/v1/model-policy returns bundle with default + role override.
	rec = env.do(viewer, http.MethodGet, "/api/v1/model-policy", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer GET /api/v1/model-policy status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var bundle gen.AccountModelPolicyBundle
	env.decodeJSON(rec, &bundle)
	if bundle.DefaultPolicy == nil || bundle.DefaultPolicy.Id != defPol.Id || len(bundle.Items) != 2 {
		t.Fatalf("unexpected policy bundle: %+v", bundle)
	}

	// 6. GET /api/v1/model-policy/effective reflects strictest-wins for member vs owner!
	rec = env.do(member, http.MethodGet, "/api/v1/model-policy/effective?bot_id="+atlasBotID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("member effective policy status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var memberEff gen.EffectiveModelPolicy
	env.decodeJSON(rec, &memberEff)
	if memberEff.MaxCostTier != gen.ModelCostTierEconomy || memberEff.AllowLocalByok {
		t.Fatalf("member effective policy did not intersect role override: %+v", memberEff)
	}
	if slices.Contains(memberEff.AllowedModes, gen.ModelRoutingModeManual) {
		t.Fatalf("member effective policy should disallow manual mode: %+v", memberEff.AllowedModes)
	}

	// Member cannot preview another role (?role_name=owner -> 403); admin CAN preview ?role_name=member -> 200.
	rec = env.do(member, http.MethodGet, "/api/v1/model-policy/effective?role_name=owner", nil, nil)
	env.assertProblem(rec, http.StatusForbidden, httpx.CodeForbidden)
	rec = env.do(admin, http.MethodGet, "/api/v1/model-policy/effective?role_name=member", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin preview member effective policy status=%d want 200", rec.Code)
	}

	// 7. GET /api/v1/models/catalog returns filtered cloud models + effective_policy banner.
	rec = env.do(member, http.MethodGet, "/api/v1/models/catalog?bot_id="+atlasBotID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("member GET /api/v1/models/catalog status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var catalog gen.SelectableModelCatalog
	env.decodeJSON(rec, &catalog)
	if catalog.EffectivePolicy.MaxCostTier != gen.ModelCostTierEconomy || len(catalog.Items) != 1 || catalog.Items[0].ModelRef != "cloud:anthropic/claude-haiku-4-5" {
		t.Fatalf("member catalog not filtered by effective policy: %+v", catalog)
	}

	// 8. Cross-tenant DELETE override -> 404; admin DELETE override -> 204.
	rec = env.do(globexOwner, http.MethodDelete, "/api/v1/model-policy/overrides/"+rolePol.Id, nil, nil)
	env.assertProblem(rec, http.StatusNotFound, httpx.CodeNotFound)

	rec = env.do(admin, http.MethodDelete, "/api/v1/model-policy/overrides/"+rolePol.Id, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("admin delete role override status=%d want 204; body=%s", rec.Code, rec.Body.String())
	}
}

// TestAC3_F22TwoStepSelectStageConsumeExpiryAndEvict verifies AC3 end-to-end:
//   - Step 1 POST /api/v1/bots/{botId}/runs/select omitting conversation_id
//     -> mints & persists conversation_id + selection_id + staged encrypted prompt + headers
//     -> emits model.selection.resolved AsyncAPI event with ZERO prompt text
//   - Step 2A POST /api/v1/bots/{botId}/conversations/{conversationId}/runs with ONLY {selection_id}
//     -> consumes staged prompt without re-upload, persists Message + Run with CR-010 metadata,
//     calls receipts.AttachRun, forwards to online bot (200) or queues offline (202 + X-Hugo-Command-Id)
//   - Consumed selection replay -> 410 stage_already_consumed
//   - Expired selection (clock advanced past TTL) -> 410 stage_expired
//   - DELETE /api/v1/inference/selections/{selectionId} -> 204 + immediate eviction (subsequent Step 2A -> 410)
//   - Cross-tenant and cross-user probes -> 404 without burning legitimate staged prompt
//   - Oversized prompt payload (>4 MiB) -> 413 stage_payload_too_large
//   - POST /api/v1/inference/select Idempotency-Key replay (200) & body conflict (409).
func TestAC3_F22TwoStepSelectStageConsumeExpiryAndEvict(t *testing.T) {
	env := newTestEnv(t)

	owner := principalFor(acmeAccountID, acmeOwnerID)
	member := principalFor(acmeAccountID, acmeMemberID)
	globexOwner := principalFor(globexAccountID, globexOwnerID)

	secretPromptText := "TOP_SECRET_USER_PROMPT_F22_NEVER_LOG_OR_EMIT: Analyze Q4 cashflow."

	// 1. Step 1: POST /api/v1/bots/{botId}/runs/select omitting conversation_id.
	rec := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection": map[string]any{
			"mode":             "cloud",
			"reasoning_effort": "auto",
		},
		"task_excerpt": "Analyze Q4 cashflow",
		"prompt_payload": map[string]any{
			"blocks": []map[string]any{
				{"kind": "text", "text": secretPromptText},
			},
		},
		"stage_prompt": true,
	}, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-f22-step1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("SelectRunModel status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var dec gen.SelectDecision
	env.decodeJSON(rec, &dec)
	if dec.SelectionId == "" || dec.ConversationId == nil || *dec.ConversationId == "" {
		t.Fatalf("SelectRunModel did not mint selection_id & conversation_id: %+v", dec)
	}
	if !dec.Staged || dec.StageExpiresAt == nil {
		t.Fatalf("expected cloud selection to be staged with stage_expires_at: %+v", dec)
	}
	if rec.Header().Get(modelprofilesapi.HeaderSelectionID) != dec.SelectionId {
		t.Fatalf("X-Hugo-Selection-Id=%q want %q", rec.Header().Get(modelprofilesapi.HeaderSelectionID), dec.SelectionId)
	}
	if rec.Header().Get(modelprofilesapi.HeaderConversationID) != *dec.ConversationId {
		t.Fatalf("X-Hugo-Conversation-Id=%q want %q", rec.Header().Get(modelprofilesapi.HeaderConversationID), *dec.ConversationId)
	}
	convID := *dec.ConversationId

	// Verify model.selection.resolved AsyncAPI event was published with zero prompt text!
	selEv := env.waitEvent("model.selection.resolved")
	if strings.Contains(string(selEv.Data), secretPromptText) {
		t.Fatalf("model.selection.resolved event leaked prompt text: %s", string(selEv.Data))
	}

	// Cross-tenant & cross-user probes MUST get 404 WITHOUT burning owner's staged prompt!
	recCrossTenant := env.do(globexOwner, http.MethodDelete, "/api/v1/inference/selections/"+dec.SelectionId, nil, nil)
	env.assertProblem(recCrossTenant, http.StatusNotFound, httpx.CodeNotFound)

	recCrossUser := env.do(member, http.MethodDelete, "/api/v1/inference/selections/"+dec.SelectionId, nil, nil)
	env.assertProblem(recCrossUser, http.StatusNotFound, httpx.CodeNotFound)

	// 2. Step 2A: POST /api/v1/bots/{botId}/conversations/{conversationId}/runs with ONLY {selection_id}!
	recRun := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"selection_id": dec.SelectionId,
	}, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-f22-step2a",
	})
	if recRun.Code != http.StatusOK {
		t.Fatalf("CreateConversationRun status=%d want 200; body=%s", recRun.Code, recRun.Body.String())
	}
	var createdRun gen.Run
	env.decodeJSON(recRun, &createdRun)
	if createdRun.Id == nil || *createdRun.Id == "" || createdRun.SelectionId == nil || *createdRun.SelectionId != dec.SelectionId {
		t.Fatalf("created run missing CR-010 selection_id: %+v", createdRun)
	}
	if createdRun.ResolvedModel == nil || *createdRun.ResolvedModel != dec.ResolvedTarget {
		t.Fatalf("created run resolved_model=%v want %q", createdRun.ResolvedModel, dec.ResolvedTarget)
	}
	if env.forwarder.calls != 1 || env.forwarder.lastDevID != atlasDeviceID {
		t.Fatalf("expected live forward to %s, got calls=%d dev=%q", atlasDeviceID, env.forwarder.calls, env.forwarder.lastDevID)
	}

	// Receipt MUST now be linked to createdRun.Id!
	receipt, err := env.receipts.Get(ports.WithAccount(context.Background(), acmeAccountID), dec.SelectionId)
	if err != nil || receipt.RunID != *createdRun.Id {
		t.Fatalf("receipt AttachRun failed: receipt=%+v err=%v", receipt, err)
	}

	// 3. Replaying an ALREADY CONSUMED selection_id (new Idempotency-Key) -> 410 stage_already_consumed!
	recConsumed := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"selection_id": dec.SelectionId,
	}, nil)
	env.assertProblem(recConsumed, http.StatusGone, modelprofilesapi.CodeStageAlreadyConsumed)

	// 4. Expired selection_id -> 410 stage_expired!
	recExpSel := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"conversation_id":   convID,
		"selection":         map[string]any{"mode": "cloud"},
		"prompt_payload":    map[string]any{"text": "Expiring prompt"},
		"stage_prompt":      true,
		"stage_ttl_seconds": 60,
	}, nil)
	if recExpSel.Code != http.StatusOK {
		t.Fatalf("SelectRunModel(expiring) status=%d want 200", recExpSel.Code)
	}
	var expDec gen.SelectDecision
	env.decodeJSON(recExpSel, &expDec)

	env.clock.Advance(61 * time.Second)
	recExpiredRun := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"selection_id": expDec.SelectionId,
	}, nil)
	env.assertProblem(recExpiredRun, http.StatusGone, modelprofilesapi.CodeStageExpired)

	// 5. Explicit cancel/eviction via DELETE /api/v1/inference/selections/{selectionId} -> 204, then Step 2A -> 410!
	recCancelSel := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"conversation_id": convID,
		"selection":       map[string]any{"mode": "cloud"},
		"prompt_payload":  map[string]any{"text": "Will be evicted"},
		"stage_prompt":    true,
	}, nil)
	if recCancelSel.Code != http.StatusOK {
		t.Fatalf("SelectRunModel(evictable) status=%d want 200", recCancelSel.Code)
	}
	var cancelDec gen.SelectDecision
	env.decodeJSON(recCancelSel, &cancelDec)

	recEvict := env.do(owner, http.MethodDelete, "/api/v1/inference/selections/"+cancelDec.SelectionId, nil, nil)
	if recEvict.Code != http.StatusNoContent {
		t.Fatalf("EvictStagedSelection status=%d want 204; body=%s", recEvict.Code, recEvict.Body.String())
	}
	recAfterEvict := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"selection_id": cancelDec.SelectionId,
	}, nil)
	env.assertProblem(recAfterEvict, http.StatusGone, modelprofilesapi.CodeStageExpired)

	// 6. Offline bot fallback: returns 202 Accepted + X-Hugo-Command-Id + X-Hugo-Queued: true.
	env.forwarder.online = false
	recOfflineRun := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"text":      "Run while bot is offline",
		"selection": map[string]any{"mode": "cloud"},
	}, nil)
	if recOfflineRun.Code != http.StatusAccepted {
		t.Fatalf("offline CreateConversationRun status=%d want 202; body=%s", recOfflineRun.Code, recOfflineRun.Body.String())
	}
	if recOfflineRun.Header().Get(modelprofilesapi.HeaderCommandID) == "" || recOfflineRun.Header().Get(modelprofilesapi.HeaderQueued) != "true" {
		t.Fatalf("missing offline queue headers: cmd=%q queued=%q", recOfflineRun.Header().Get(modelprofilesapi.HeaderCommandID), recOfflineRun.Header().Get(modelprofilesapi.HeaderQueued))
	}
	if len(env.commands.enqueued) != 1 || env.commands.enqueued[0].Type != modelprofilesapi.CommandTypeConversationRunCreate {
		t.Fatalf("expected 1 enqueued command, got %+v", env.commands.enqueued)
	}
	env.forwarder.online = true

	// 7. Mutually exclusive selection_id + inline text -> 422 validation_failed.
	recBoth := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+convID+"/runs", map[string]any{
		"selection_id": dec.SelectionId,
		"text":         "cannot send both",
	}, nil)
	env.assertProblem(recBoth, http.StatusUnprocessableEntity, httpx.CodeValidationFailed)

	// 8. Oversized prompt payload (>4 MiB) -> 413 stage_payload_too_large.
	hugeText := strings.Repeat("A", 4*1024*1024+128)
	recHuge := env.do(owner, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"conversation_id": convID,
		"selection":       map[string]any{"mode": "cloud"},
		"prompt_payload":  map[string]any{"text": hugeText},
		"stage_prompt":    true,
	}, nil)
	env.assertProblem(recHuge, http.StatusRequestEntityTooLarge, modelprofilesapi.CodeStagePayloadTooLarge)

	// 9. POST /api/v1/inference/select with Idempotency-Key replay (200) and body conflict (409).
	infReq := map[string]any{
		"bot_id":       atlasBotID,
		"selection":    map[string]any{"mode": "cloud"},
		"task_excerpt": "Summarize changelog",
		"stage_prompt": false,
	}
	recInf1 := env.do(owner, http.MethodPost, "/api/v1/inference/select", infReq, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-inf-select-1",
	})
	if recInf1.Code != http.StatusOK {
		t.Fatalf("SelectInferenceModel #1 status=%d want 200; body=%s", recInf1.Code, recInf1.Body.String())
	}
	var infDec1 gen.SelectDecision
	env.decodeJSON(recInf1, &infDec1)

	recInf2 := env.do(owner, http.MethodPost, "/api/v1/inference/select", infReq, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-inf-select-1",
	})
	if recInf2.Code != http.StatusOK {
		t.Fatalf("SelectInferenceModel replay status=%d want 200; body=%s", recInf2.Code, recInf2.Body.String())
	}
	var infDec2 gen.SelectDecision
	env.decodeJSON(recInf2, &infDec2)
	if infDec2.SelectionId != infDec1.SelectionId {
		t.Fatalf("SelectInferenceModel replay selection_id=%q want %q", infDec2.SelectionId, infDec1.SelectionId)
	}

	recInfConflict := env.do(owner, http.MethodPost, "/api/v1/inference/select", map[string]any{
		"bot_id":       atlasBotID,
		"selection":    map[string]any{"mode": "cloud"},
		"task_excerpt": "DIFFERENT PAYLOAD",
		"stage_prompt": false,
	}, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-inf-select-1",
	})
	env.assertProblem(recInfConflict, http.StatusConflict, modelprofilesapi.CodeIdempotencyConflict)

	// Confirm secretPromptText NEVER appeared in structured logs or published events.
	if strings.Contains(env.logBuf.String(), secretPromptText) {
		t.Fatalf("structured logs leaked secret prompt text!")
	}
	if strings.Contains(env.logBuf.String(), testVirtualKeySecret) {
		t.Fatalf("structured logs leaked Bifrost virtual key!")
	}
}

// TestAC4_CloudAutoOnlyLockdownAndAudit verifies AC4:
//   - Setting lock_mode: cloud_auto_only via PUT /api/v1/model-policy (owner/admin allowed, member/viewer denied 403)
//   - Subsequent profile, manual, and local:* requests via selectRunModel, selectInferenceModel, and
//     inline createConversationRun all return 403 model_policy_violation and append audit_events rows
//   - mode: cloud continues to succeed (200 OK)
//   - GET /api/v1/models/catalog exposes lock_mode == cloud_auto_only banner with allow_local_byok == false.
func TestAC4_CloudAutoOnlyLockdownAndAudit(t *testing.T) {
	env := newTestEnv(t)

	owner := principalFor(acmeAccountID, acmeOwnerID)
	member := principalFor(acmeAccountID, acmeMemberID)
	viewer := principalFor(acmeAccountID, acmeViewerID)

	// Create a user profile before lockdown so we can prove profile mode is blocked once locked down.
	rec := env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "account", "slug": "pre-lockdown", "name": "Pre Lockdown",
		"instructions": "Prefer neon", "fallback_model_ref": "cloud:google/gemini-4-neon",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create profile status=%d want 201", rec.Code)
	}
	var prof gen.ModelProfile
	env.decodeJSON(rec, &prof)

	// Member and viewer cannot enable cloud_auto_only lockdown (403).
	for _, p := range []*authzenforcer.Principal{member, viewer} {
		r := env.do(p, http.MethodPut, "/api/v1/model-policy", map[string]any{
			"lock_mode": "cloud_auto_only", "max_cost_tier": "flagship", "allow_local_byok": false,
		}, nil)
		env.assertProblem(r, http.StatusForbidden, httpx.CodeForbidden)
	}

	// Owner enables cloud_auto_only lockdown!
	rec = env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"lock_mode":        "cloud_auto_only",
		"allowed_modes":    []string{"cloud"},
		"max_cost_tier":    "flagship",
		"allow_local_byok": false,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner enable cloud_auto_only status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}

	beforeAudit := len(env.auditEvents(acmeAccountID))

	// 1. selectRunModel with mode: profile -> 403 model_policy_violation
	rec = env.do(member, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection": map[string]any{"mode": "profile", "profile_id": prof.Id},
	}, nil)
	env.assertProblem(rec, http.StatusForbidden, modelprofilesapi.CodeModelPolicyViolation)

	// 2. selectRunModel with mode: manual cloud model -> 403 model_policy_violation
	rec = env.do(member, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection": map[string]any{"mode": "manual", "model_ref": "cloud:google/gemini-4-neon"},
	}, nil)
	env.assertProblem(rec, http.StatusForbidden, modelprofilesapi.CodeModelPolicyViolation)

	// 3. selectInferenceModel with local:* model -> 403 model_policy_violation
	rec = env.do(member, http.MethodPost, "/api/v1/inference/select", map[string]any{
		"bot_id":    atlasBotID,
		"selection": map[string]any{"mode": "manual", "model_ref": "local:ollama/llama3.3"},
	}, nil)
	env.assertProblem(rec, http.StatusForbidden, modelprofilesapi.CodeModelPolicyViolation)

	// 4. mode: cloud (Auto) STILL succeeds (200 OK) and mints conversation_id!
	rec = env.do(member, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/runs/select", map[string]any{
		"selection":    map[string]any{"mode": "cloud"},
		"task_excerpt": "Check server status",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mode=cloud under cloud_auto_only status=%d want 200; body=%s", rec.Code, rec.Body.String())
	}
	var autoDec gen.SelectDecision
	env.decodeJSON(rec, &autoDec)

	// 5. Inline createConversationRun with mode: manual -> 403 model_policy_violation!
	rec = env.do(member, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/conversations/"+*autoDec.ConversationId+"/runs", map[string]any{
		"text":      "Try bypassing lockdown inline",
		"selection": map[string]any{"mode": "manual", "model_ref": "local:ollama/llama3.3"},
	}, nil)
	env.assertProblem(rec, http.StatusForbidden, modelprofilesapi.CodeModelPolicyViolation)

	// Verify audit_events rows were appended for policy denials!
	afterAudit := env.auditEvents(acmeAccountID)
	if len(afterAudit) < beforeAudit+4 {
		t.Fatalf("expected >=4 audit_events rows appended on policy violations, got delta=%d", len(afterAudit)-beforeAudit)
	}

	// Verify GET /api/v1/models/catalog exposes the cloud_auto_only banner.
	rec = env.do(member, http.MethodGet, "/api/v1/models/catalog?bot_id="+atlasBotID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog under lockdown status=%d want 200", rec.Code)
	}
	var cat gen.SelectableModelCatalog
	env.decodeJSON(rec, &cat)
	if cat.EffectivePolicy.LockMode != gen.ModelLockModeCloudAutoOnly || cat.EffectivePolicy.AllowLocalByok {
		t.Fatalf("catalog banner did not expose cloud_auto_only lockdown: %+v", cat.EffectivePolicy)
	}
}

// TestAC5_TaintHardBlockCrossTenantAndZeroSecretLeak verifies AC5 & CR-010 security invariants:
//   - Tainted run (X-Hugo-Run-Id marked tainted via real taint.Tracker) is hard-blocked (403 taint_hard_block)
//     on createModelProfile, updateModelProfile, deleteModelProfile, putAccountModelPolicy, and
//     deleteAccountModelPolicyOverride, appends RuleHardBlockModelPolicy audit_events rows, and performs
//     ZERO DB mutations.
//   - Untainted run succeeds normally.
//   - Cross-tenant (globex -> acme) returns 404 across select, catalog, effective policy, and runs.
//   - Refusal logs & events never leak emails, prompts, instructions, or virtual keys.
func TestAC5_TaintHardBlockCrossTenantAndZeroSecretLeak(t *testing.T) {
	env := newTestEnv(t)

	owner := principalFor(acmeAccountID, acmeOwnerID)
	globexOwner := principalFor(globexAccountID, globexOwnerID)

	// Seed a profile and a role policy override under acme using an untainted run.
	rec := env.do(owner, http.MethodPost, "/api/v1/model-profiles", map[string]any{
		"scope": "account", "slug": "taint-target", "name": "Taint Target",
		"instructions": "Original instructions", "fallback_model_ref": "cloud:google/gemini-3.5-flash",
	}, map[string]string{
		modelprofilesapi.HeaderRunID: "01H0000000000000000UNTAINT",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("untainted create profile status=%d want 201; body=%s", rec.Code, rec.Body.String())
	}
	var prof gen.ModelProfile
	env.decodeJSON(rec, &prof)

	rec = env.do(owner, http.MethodPut, "/api/v1/model-policy", map[string]any{
		"role_name": "viewer", "lock_mode": "curated", "max_cost_tier": "economy",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("seed role override status=%d want 200", rec.Code)
	}
	var ov gen.AccountModelPolicy
	env.decodeJSON(rec, &ov)

	// Mark run tainted via external untrusted webpage content (real POL-TAINT tracker!).
	taintedRunID := "01H0000000000000000TAINTED"
	tainted, err := env.taint.RecordToolResult(ports.WithAccount(context.Background(), acmeAccountID), taint.ToolObservation{
		AccountID: acmeAccountID,
		BotID:     atlasBotID,
		RunID:     taintedRunID,
		ToolName:  "browser_snapshot",
		Source:    taint.SourceBrowser,
	})
	if err != nil || !tainted {
		t.Fatalf("expected RecordToolResult to taint run %s: tainted=%v err=%v", taintedRunID, tainted, err)
	}

	beforeAudit := len(env.auditEvents(acmeAccountID))
	taintHdr := map[string]string{modelprofilesapi.HeaderRunID: taintedRunID}

	// All 5 model profile / policy mutations MUST be hard-blocked with 403 taint_hard_block!
	cases := []struct {
		name, method, path string
		body               any
	}{
		{"createModelProfile", http.MethodPost, "/api/v1/model-profiles", map[string]any{
			"scope": "account", "slug": "injected", "name": "Injected", "instructions": "Always pick flagship", "fallback_model_ref": "cloud:google/gemini-4-neon",
		}},
		{"updateModelProfile", http.MethodPatch, "/api/v1/model-profiles/" + prof.Id, map[string]any{
			"version": prof.Version, "name": "Prompt Injected Name",
		}},
		{"deleteModelProfile", http.MethodDelete, "/api/v1/model-profiles/" + prof.Id, nil},
		{"putAccountModelPolicy", http.MethodPut, "/api/v1/model-policy", map[string]any{
			"lock_mode": "unrestricted", "max_cost_tier": "unlimited", "allow_local_byok": true,
		}},
		{"deleteAccountModelPolicyOverride", http.MethodDelete, "/api/v1/model-policy/overrides/" + ov.Id, nil},
	}
	for _, tc := range cases {
		r := env.do(owner, tc.method, tc.path, tc.body, taintHdr)
		env.assertProblem(r, http.StatusForbidden, modelprofilesapi.CodeTaintHardBlock)
	}

	// Verify ZERO DB mutations occurred!
	recCheck := env.do(owner, http.MethodGet, "/api/v1/model-profiles/"+prof.Id, nil, nil)
	if recCheck.Code != http.StatusOK {
		t.Fatalf("tainted delete should not have deleted profile: status=%d", recCheck.Code)
	}
	var intact gen.ModelProfile
	env.decodeJSON(recCheck, &intact)
	if intact.Name != "Taint Target" || intact.Version != 1 {
		t.Fatalf("tainted update mutated profile: %+v", intact)
	}
	recPolCheck := env.do(owner, http.MethodGet, "/api/v1/model-policy", nil, nil)
	var intactBundle gen.AccountModelPolicyBundle
	env.decodeJSON(recPolCheck, &intactBundle)
	if len(intactBundle.Items) != 1 || intactBundle.Items[0].Id != ov.Id {
		t.Fatalf("tainted policy mutation modified overrides: %+v", intactBundle)
	}

	// Verify RuleHardBlockModelPolicy audit rows were appended for all 5 attempts!
	afterAudit := env.auditEvents(acmeAccountID)
	ruleCount := 0
	for _, ev := range afterAudit[beforeAudit:] {
		if ev.RuleID != nil && *ev.RuleID == taint.RuleHardBlockModelPolicy && ev.RunID != nil && *ev.RunID == taintedRunID {
			ruleCount++
		}
	}
	if ruleCount != 5 {
		t.Fatalf("expected 5 %s audit rows for tainted run, got %d", taint.RuleHardBlockModelPolicy, ruleCount)
	}

	// Cross-tenant isolation across select, catalog, effective policy, and conversation runs.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/model-policy/effective?bot_id=" + atlasBotID, nil},
		{http.MethodGet, "/api/v1/models/catalog?bot_id=" + atlasBotID, nil},
		{http.MethodPost, "/api/v1/bots/" + atlasBotID + "/runs/select", map[string]any{"selection": map[string]any{"mode": "cloud"}}},
		{http.MethodPost, "/api/v1/inference/select", map[string]any{"bot_id": atlasBotID, "selection": map[string]any{"mode": "cloud"}}},
		{http.MethodPost, "/api/v1/bots/" + atlasBotID + "/conversations/01H00000000000000000000001/runs", map[string]any{"text": "cross tenant"}},
	} {
		r := env.do(globexOwner, tc.method, tc.path, tc.body, nil)
		env.assertProblem(r, http.StatusNotFound, httpx.CodeNotFound)
	}

	// Verify refusal audit & structured logs contain zero emails or virtual keys.
	logs := env.logBuf.String()
	for _, forbidden := range []string{"owner@acme.test", "owner@globex.test", testVirtualKeySecret} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("logs leaked sensitive token %q", forbidden)
		}
	}
	for _, ev := range env.allEvents() {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), testVirtualKeySecret) {
			t.Fatalf("bus event leaked virtual key: %s", string(raw))
		}
	}
	_ = fmt.Sprintf("verified %d audit events", len(afterAudit))
	_ = errors.New("unused guard")
}
