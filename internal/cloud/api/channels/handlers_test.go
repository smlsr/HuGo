// Acceptance and contract tests for API-CHANNELS.
package channels_test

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
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"

	apigen "github.com/hugo-ai/hugo/api/gen"
	hugodev "github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/api/channels"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiHarness "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	acmeAccountID   = "01J00000000000000000000001"
	globexAccountID = "01J00000000000000000000002"

	acmeOwnerID    = "01J00000000000000000000101"
	acmeAdminID    = "01J00000000000000000000102"
	acmeMemberID   = "01J00000000000000000000103"
	acmeViewerID   = "01J00000000000000000000104"
	acmeApproverID = "01J00000000000000000000105"
	globexOwnerID  = "01J00000000000000000000201"

	acmeAtlasBotID  = "01J00000000000000000000011"
	acmeScoutBotID  = "01J00000000000000000000012"
	acmeLedgerBotID = "01J00000000000000000000013"
	globexBotID     = "01J00000000000000000000021"

	acmeOpsChannelID = "01J00000000000000000000051"
	acmeOpsConvID    = "01J00000000000000000000061"
	acmeHostDeviceID = "01J00000000000000000000071"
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

type fakeCommands struct {
	mu       sync.Mutex
	seq      int64
	enqueued []ports.Command
	err      error
}

func (f *fakeCommands) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return ports.Command{}, f.err
	}
	acct, _ := ports.AccountFromContext(ctx)
	f.seq++
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      f.seq,
		AccountID: acct,
		Type:      cmdType,
		Payload:   append(json.RawMessage(nil), payload...),
		Status:    ports.CommandStatusPending,
		CreatedAt: time.Now().UTC(),
	}
	f.enqueued = append(f.enqueued, cmd)
	return cmd, nil
}

func (f *fakeCommands) items() []ports.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ports.Command, len(f.enqueued))
	copy(out, f.enqueued)
	return out
}

type fakeForwarder struct {
	mu          sync.Mutex
	err         error
	handler     http.Handler
	callCount   int
	lastBot     string
	lastPath    string
	lastHeaders http.Header
	lastBody    []byte
}

func (f *fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	var bodyCopy []byte
	if r.Body != nil {
		bodyCopy, _ = io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(bodyCopy))
	}

	f.mu.Lock()
	f.callCount++
	f.lastBot = deviceID
	f.lastPath = r.URL.Path
	f.lastHeaders = r.Header.Clone()
	f.lastBody = append([]byte(nil), bodyCopy...)
	err := f.err
	h := f.handler
	f.mu.Unlock()

	if err != nil {
		return err
	}
	if h != nil {
		tunnelReq := r.WithContext(botapp.WithTransport(r.Context(), botapp.TransportTunnel))
		h.ServeHTTP(w, tunnelReq)
		return nil
	}
	return ports.ErrBotOffline
}

type fakeAppliersRegistry struct {
	mu       sync.Mutex
	handlers map[string]ports.CommandApplier
}

func newFakeAppliersRegistry() *fakeAppliersRegistry {
	return &fakeAppliersRegistry{handlers: make(map[string]ports.CommandApplier)}
}

func (r *fakeAppliersRegistry) Register(cmdType string, fn ports.CommandApplier) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.handlers[cmdType]; exists {
		return ports.ErrConflict
	}
	r.handlers[cmdType] = fn
	return nil
}

func (r *fakeAppliersRegistry) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	r.mu.Lock()
	fn, ok := r.handlers[cmd.Type]
	r.mu.Unlock()
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "unknown_command"}, nil
	}
	return fn(ctx, cmd)
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(time.Millisecond)
	return c.now
}

func (c *testClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

type channelTestEnv struct {
	t           *testing.T
	coreStore   *corestore.Store
	botsStore   *bots.Store
	deviceStore *devices.Store
	enforcer    *enforcer.Enforcer
	auditor     *enforcer.MemoryAuditRecorder
	commands    *fakeCommands
	forwarder   *fakeForwarder
	handler     *channels.Handler
	router      chi.Router
	server      *httptest.Server
	logBuf      *syncBuffer
	spec        *openapi3.T
	clock       *testClock
	localStore  *bots.Store
	localRouter chi.Router
}

func setupChannelTestEnv(t *testing.T, withOnlineDevice bool) *channelTestEnv {
	t.Helper()
	ctx := context.Background()
	clk := newTestClock()

	dbPath := filepath.Join(t.TempDir(), "cloud_channels_test.db")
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
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("cs.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	bs, err := bots.New(cs.DB(), bots.DialectSQLite, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	ds, err := devices.NewStore(cs.DB(), devices.DialectSQLite, devices.WithClock(clk))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	// Seed separate bot-side SQLite DB for LocalHandler / appliers.
	localDBPath := filepath.Join(t.TempDir(), "bot_local_channels_test.db")
	localRunner, err := migrate.OpenBot(ctx, localDBPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot local: %v", err)
	}
	if _, err := localRunner.Up(ctx); err != nil {
		_ = localRunner.Close()
		t.Fatalf("migrate.OpenBot local Up: %v", err)
	}
	_ = localRunner.Close()
	localBotsStore, err := bots.Open(ctx, bots.DialectSQLite, localDBPath, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.Open local: %v", err)
	}
	t.Cleanup(func() { _ = localBotsStore.Close() })

	now := clk.Now()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cs.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeAdminID, Email: "admin@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeMemberID, Email: "member@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeViewerID, Email: "viewer@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeApproverID, Email: "approver@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := cs.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default casbin policy.csv: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	enf, err := enforcer.New(enforcer.Config{
		DB:     cs.DB(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, grant := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeAdminID), "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("AddGroupingPolicy %v: %v", grant, err)
		}
	}

	// Seed bots and ops channel in BOTH cloud and local bot stores.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	for _, targetStore := range []*bots.Store{bs, localBotsStore} {
		for _, b := range []bots.Bot{
			{ID: acmeAtlasBotID, AccountID: acmeAccountID, Name: "atlas", Models: bots.JSON(`{"main":"hugo/smart"}`), CreatedAt: now},
			{ID: acmeScoutBotID, AccountID: acmeAccountID, Name: "scout", Models: bots.JSON(`{"main":"hugo/fast"}`), CreatedAt: now},
			{ID: acmeLedgerBotID, AccountID: acmeAccountID, Name: "ledger", Models: bots.JSON(`{"main":"hugo/smart"}`), CreatedAt: now},
		} {
			if err := targetStore.Bots().Put(acmeCtx, b); err != nil {
				t.Fatalf("seed acme bot %s: %v", b.Name, err)
			}
		}
		if err := targetStore.Bots().Put(globexCtx, bots.Bot{
			ID: globexBotID, AccountID: globexAccountID, Name: "globex-bot", Models: bots.JSON(`{"main":"hugo/fast"}`), CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed globex bot: %v", err)
		}

		lead := acmeAtlasBotID
		if err := targetStore.Channels().Put(acmeCtx, bots.Channel{
			ID:        acmeOpsChannelID,
			AccountID: acmeAccountID,
			Name:      "ops",
			Routing:   "lead",
			LeadBotID: &lead,
			Version:   1,
		}); err != nil {
			t.Fatalf("seed acme ops channel: %v", err)
		}
		if err := targetStore.ChannelMembers().ReplaceForChannel(acmeCtx, acmeOpsChannelID, []bots.ChannelMember{
			{ChannelID: acmeOpsChannelID, MemberKind: "bot", MemberID: acmeAtlasBotID, AccountID: acmeAccountID},
			{ChannelID: acmeOpsChannelID, MemberKind: "bot", MemberID: acmeScoutBotID, AccountID: acmeAccountID},
		}); err != nil {
			t.Fatalf("seed acme ops members: %v", err)
		}
		cid := acmeOpsChannelID
		title := "ops"
		if err := targetStore.Conversations().Put(acmeCtx, bots.Conversation{
			ID:        acmeOpsConvID,
			AccountID: acmeAccountID,
			ChannelID: &cid,
			Kind:      "channel",
			Title:     &title,
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed acme ops conversation: %v", err)
		}
	}

	if withOnlineDevice {
		if err := ds.Devices.Put(acmeCtx, devices.Device{
			ID:         acmeHostDeviceID,
			AccountID:  acmeAccountID,
			Name:       "acme-host",
			Kind:       devices.DeviceKindServer,
			PublicKey:  []byte("test-ed25519-public-key-bytes-32"),
			LastSeenAt: &now,
			CreatedAt:  now,
		}); err != nil {
			t.Fatalf("seed acme device: %v", err)
		}
	}

	localHandler, err := channels.NewLocalHandler(channels.ApplierConfig{
		Store:          localBotsStore,
		DefaultAccount: acmeAccountID,
		Clock:          clk,
		Logger:         logger,
		Runner: channels.MessageRunnerFunc(func(_ context.Context, in channels.MessageRunInput) (string, error) {
			return bots.NewULID(clk), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	localRouter := chi.NewRouter()
	channels.RegisterLocalRoutes(localRouter, localHandler)

	cmds := &fakeCommands{}
	fwd := &fakeForwarder{handler: localRouter}

	devResolver := channels.NewDeviceStoreResolver(ds, clk)
	if !withOnlineDevice {
		// Still resolve device ID so offline queue tests can enqueue commands to the bot device.
		devResolver = channels.DeviceResolverFunc(func(_ context.Context, accountID, _ string) (string, error) {
			if accountID == acmeAccountID {
				return acmeHostDeviceID, nil
			}
			return "", nil
		})
	}

	h, err := channels.NewHandler(channels.Config{
		Store:          bs,
		Commands:       cmds,
		Forwarder:      fwd,
		DeviceResolver: devResolver,
		Idempotency:    fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord)),
		Clock:          clk,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      cs,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	auditor := enforcer.NewMemoryAuditRecorder()
	authzMW, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Auditor:       auditor,
		AccountLookup: enforcer.NewCoreAccountLookup(cs.Accounts()),
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(authzMW.Handler)
	srv := channels.WrapServer(apigen.Unimplemented{}, h)
	apigen.HandlerFromMux(srv, r)

	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	spec, err := apigen.GetSpec()
	if err != nil {
		t.Fatalf("apigen.GetSpec: %v", err)
	}

	return &channelTestEnv{
		t:           t,
		coreStore:   cs,
		botsStore:   bs,
		deviceStore: ds,
		enforcer:    enf,
		auditor:     auditor,
		commands:    cmds,
		forwarder:   fwd,
		handler:     h,
		router:      r,
		server:      ts,
		logBuf:      logBuf,
		spec:        spec,
		clock:       clk,
		localStore:  localBotsStore,
		localRouter: localRouter,
	}
}

func (e *channelTestEnv) mintToken(email, account string) string {
	e.t.Helper()
	tok, err := hugodev.MintToken(hugodev.MintOptions{
		User:       email,
		Account:    account,
		TTL:        time.Hour,
		Env:        "local",
		Issuer:     "https://hugo.localtest.me",
		SigningKey: testSigningKeyHex,
	})
	if err != nil {
		e.t.Fatalf("MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

func (e *channelTestEnv) doJSON(method, path, token string, body any, headers map[string]string) (*http.Response, []byte) {
	e.t.Helper()
	var bodyReader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			bodyReader = strings.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				e.t.Fatalf("marshal body: %v", err)
			}
			bodyReader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, e.server.URL+path, bodyReader)
	if err != nil {
		e.t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("HTTP %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read response: %v", err)
	}
	return resp, data
}

func (e *channelTestEnv) assertOpenAPIResponse(t *testing.T, opID, method, pathTemplate string, resp *http.Response, body []byte) {
	t.Helper()
	pathItem := e.spec.Paths.Find(pathTemplate)
	if pathItem == nil {
		t.Fatalf("OpenAPI path %q not found", pathTemplate)
	}
	op := pathItem.GetOperation(method)
	if op == nil {
		t.Fatalf("OpenAPI operation %s %s not found", method, pathTemplate)
	}
	if !strings.EqualFold(op.OperationID, opID) {
		t.Fatalf("OpenAPI operationId = %q, want %q", op.OperationID, opID)
	}
	codeKey := strings.TrimSpace(string(rune('0'+resp.StatusCode/100)) + string(rune('0'+(resp.StatusCode/10)%10)) + string(rune('0'+resp.StatusCode%10)))
	respRef := op.Responses.Value(codeKey)
	if respRef == nil || respRef.Value == nil {
		t.Fatalf("HTTP %d not documented for %s", resp.StatusCode, opID)
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	mt := respRef.Value.Content.Get(ct)
	if mt == nil {
		t.Fatalf("Content-Type %q not documented for %s status %d", ct, opID, resp.StatusCode)
	}
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode JSON for %s: %v (body=%s)", opID, err, string(body))
	}
	if mt.Schema != nil && mt.Schema.Value != nil {
		if err := mt.Schema.Value.VisitJSON(decoded, openapi3.EnableJSONSchema2020()); err != nil {
			t.Fatalf("OpenAPI schema mismatch for %s (%d): %v\nbody=%s", opID, resp.StatusCode, err, string(body))
		}
	}
	if gotVer := resp.Header.Get("X-Hugo-Version"); gotVer != buildinfo.Version {
		t.Fatalf("X-Hugo-Version = %q, want %q", gotVer, buildinfo.Version)
	}
}

type channelPageResp struct {
	Items      []apigen.Channel `json:"items"`
	NextCursor *string          `json:"next_cursor"`
}

func derefS(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefI(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// TestAC1_AllSixOperationsAllowedPersonasMatchOpenAPI covers AC-1:
// Given seeded org acme, when each of the 6 operations is called as an allowed
// persona, then the status and body match the OpenAPI document.
func TestAC1_AllSixOperationsAllowedPersonasMatchOpenAPI(t *testing.T) {
	env := setupChannelTestEnv(t, true)
	ownerTok := env.mintToken("owner@acme.test", "acme")
	memberTok := env.mintToken("member@acme.test", "acme")
	viewerTok := env.mintToken("viewer@acme.test", "acme")

	// 1. listChannels (viewer allowed for reads)
	resp, body := env.doJSON(http.MethodGet, "/api/v1/channels?limit=1", viewerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listChannels status = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "listChannels", http.MethodGet, "/api/v1/channels", resp, body)
	var listPage channelPageResp
	if err := json.Unmarshal(body, &listPage); err != nil {
		t.Fatalf("decode ChannelPage: %v", err)
	}
	if len(listPage.Items) != 1 || derefS(listPage.Items[0].Id) != acmeOpsChannelID {
		t.Fatalf("listChannels items = %+v, want seeded ops channel", listPage.Items)
	}

	// 2. createChannel (owner allowed, Idempotency-Key replay + conflict)
	idemKey := "create-channel-ac1-key-1"
	createReq := map[string]any{
		"name":        "eng-triage",
		"routing":     "lead",
		"lead_bot_id": acmeAtlasBotID,
		"members": []map[string]any{
			{"member_kind": "bot", "member_id": acmeAtlasBotID},
			{"member_kind": "bot", "member_id": acmeScoutBotID},
		},
	}
	resp, body = env.doJSON(http.MethodPost, "/api/v1/channels", ownerTok, createReq, map[string]string{
		"Idempotency-Key": idemKey,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("createChannel status = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "createChannel", http.MethodPost, "/api/v1/channels", resp, body)
	var created apigen.Channel
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode created channel: %v", err)
	}
	if derefS(created.Name) != "eng-triage" || derefS(created.Routing) != "lead" || derefI(created.Version) != 1 {
		t.Fatalf("unexpected created channel: %+v", created)
	}
	if created.Members == nil || len(*created.Members) != 2 {
		t.Fatalf("expected 2 members on created channel, got %+v", created.Members)
	}

	// Replay same Idempotency-Key with same body -> identical channel ID.
	replayResp, replayBody := env.doJSON(http.MethodPost, "/api/v1/channels", ownerTok, createReq, map[string]string{
		"Idempotency-Key": idemKey,
	})
	if replayResp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent replay status = %d, want 200", replayResp.StatusCode)
	}
	var replayed apigen.Channel
	_ = json.Unmarshal(replayBody, &replayed)
	if derefS(replayed.Id) != derefS(created.Id) {
		t.Fatalf("idempotent replay returned new ID %q != %q", derefS(replayed.Id), derefS(created.Id))
	}

	// Same Idempotency-Key with different payload -> 409 conflict.
	conflictResp, _ := env.doJSON(http.MethodPost, "/api/v1/channels", ownerTok, map[string]any{
		"name":    "different-name",
		"routing": "auto",
	}, map[string]string{"Idempotency-Key": idemKey})
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("idempotency mismatch status = %d, want 409", conflictResp.StatusCode)
	}

	// Verify pagination & RFC 8288 Link header now that 2 channels exist.
	page1Resp, page1Body := env.doJSON(http.MethodGet, "/api/v1/channels?limit=1", ownerTok, nil, nil)
	if page1Resp.StatusCode != http.StatusOK {
		t.Fatalf("page1 status = %d", page1Resp.StatusCode)
	}
	env.assertOpenAPIResponse(t, "listChannels", http.MethodGet, "/api/v1/channels", page1Resp, page1Body)
	if link := page1Resp.Header.Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link rel=next header, got %q", link)
	}
	var page1 channelPageResp
	_ = json.Unmarshal(page1Body, &page1)
	if page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("expected next_cursor on page 1")
	}
	page2Resp, page2Body := env.doJSON(http.MethodGet, "/api/v1/channels?limit=1&cursor="+*page1.NextCursor, ownerTok, nil, nil)
	if page2Resp.StatusCode != http.StatusOK {
		t.Fatalf("page2 status = %d", page2Resp.StatusCode)
	}
	var page2 channelPageResp
	_ = json.Unmarshal(page2Body, &page2)
	if len(page2.Items) != 1 || derefS(page2.Items[0].Id) == derefS(page1.Items[0].Id) {
		t.Fatalf("page2 did not advance cleanly: p1=%+v p2=%+v", page1.Items, page2.Items)
	}

	// 3. getChannel
	resp, body = env.doJSON(http.MethodGet, "/api/v1/channels/"+derefS(created.Id), viewerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("getChannel status = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "getChannel", http.MethodGet, "/api/v1/channels/{channelId}", resp, body)

	// 4. updateChannel (optimistic concurrency: valid version bumps to 2, stale version returns 409)
	resp, body = env.doJSON(http.MethodPatch, "/api/v1/channels/"+derefS(created.Id), memberTok, map[string]any{
		"name":    "eng-triage-v2",
		"routing": "auto",
		"version": 1,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("updateChannel status = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "updateChannel", http.MethodPatch, "/api/v1/channels/{channelId}", resp, body)
	var updated apigen.Channel
	_ = json.Unmarshal(body, &updated)
	if derefI(updated.Version) != 2 || derefS(updated.Name) != "eng-triage-v2" || derefS(updated.Routing) != "auto" {
		t.Fatalf("unexpected updated channel: %+v", updated)
	}

	staleResp, staleBody := env.doJSON(http.MethodPatch, "/api/v1/channels/"+derefS(created.Id), memberTok, map[string]any{
		"name":    "stale-write",
		"version": 1,
	}, nil)
	if staleResp.StatusCode != http.StatusConflict {
		t.Fatalf("stale updateChannel status = %d, want 409 (body=%s)", staleResp.StatusCode, staleBody)
	}
	env.assertOpenAPIResponse(t, "updateChannel", http.MethodPatch, "/api/v1/channels/{channelId}", staleResp, staleBody)

	// 5. putChannelMembers (2..6 bots validated against tenant's bots repo)
	resp, body = env.doJSON(http.MethodPut, "/api/v1/channels/"+derefS(created.Id)+"/members", ownerTok, map[string]any{
		"members": []map[string]any{
			{"member_kind": "bot", "member_id": acmeAtlasBotID},
			{"member_kind": "bot", "member_id": acmeScoutBotID},
			{"member_kind": "bot", "member_id": acmeLedgerBotID},
		},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("putChannelMembers status = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "putChannelMembers", http.MethodPut, "/api/v1/channels/{channelId}/members", resp, body)
	var withMembers apigen.Channel
	_ = json.Unmarshal(body, &withMembers)
	if withMembers.Members == nil || len(*withMembers.Members) != 3 {
		t.Fatalf("expected 3 members after putChannelMembers, got %+v", withMembers.Members)
	}

	// 6. sendChannelMessage (live forward to hugod LocalHandler -> 200 with message_id & run_id)
	resp, body = env.doJSON(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", memberTok, map[string]any{
		"text": "@atlas give me the morning summary",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sendChannelMessage status = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "sendChannelMessage", http.MethodPost, "/api/v1/channels/{channelId}/messages", resp, body)
	var sent apigen.Channel
	_ = json.Unmarshal(body, &sent)
	if sent.MessageId == nil || *sent.MessageId == "" {
		t.Fatalf("expected message_id on live sendChannelMessage response: %+v", sent)
	}
	if sent.RunId == nil || *sent.RunId == "" {
		t.Fatalf("expected run_id on live sendChannelMessage response: %+v", sent)
	}
	if sent.Queued == nil || *sent.Queued {
		t.Fatalf("expected queued=false on live forwarded message, got %+v", sent.Queued)
	}
}

// TestAC2_InvalidBodyReturns422ProblemJSONWithJSONPointer covers AC-2:
// Given an invalid body, when a write is called, then the response is 422
// problem+json with a JSON pointer to the field (including plaintext secret rejection).
func TestAC2_InvalidBodyReturns422ProblemJSONWithJSONPointer(t *testing.T) {
	env := setupChannelTestEnv(t, true)
	ownerTok := env.mintToken("owner@acme.test", "acme")

	cases := []struct {
		name        string
		opID        string
		method      string
		path        string
		pathTmpl    string
		body        any
		wantPointer string
	}{
		{
			name:        "createChannel empty name",
			opID:        "createChannel",
			method:      http.MethodPost,
			path:        "/api/v1/channels",
			pathTmpl:    "/api/v1/channels",
			body:        map[string]any{"name": "   ", "routing": "auto"},
			wantPointer: "/name",
		},
		{
			name:        "createChannel invalid routing",
			opID:        "createChannel",
			method:      http.MethodPost,
			path:        "/api/v1/channels",
			pathTmpl:    "/api/v1/channels",
			body:        map[string]any{"name": "bad-route", "routing": "broadcast"},
			wantPointer: "/routing",
		},
		{
			name:        "createChannel lead mode without lead_bot_id",
			opID:        "createChannel",
			method:      http.MethodPost,
			path:        "/api/v1/channels",
			pathTmpl:    "/api/v1/channels",
			body:        map[string]any{"name": "missing-lead", "routing": "lead"},
			wantPointer: "/lead_bot_id",
		},
		{
			name:        "createChannel rejects plaintext webhook_secret",
			opID:        "createChannel",
			method:      http.MethodPost,
			path:        "/api/v1/channels",
			pathTmpl:    "/api/v1/channels",
			body:        map[string]any{"name": "secret-leak", "routing": "auto", "webhook_secret": "whsec_TOP_SECRET_12345"},
			wantPointer: "/webhook_secret",
		},
		{
			name:        "updateChannel empty patch object",
			opID:        "updateChannel",
			method:      http.MethodPatch,
			path:        "/api/v1/channels/" + acmeOpsChannelID,
			pathTmpl:    "/api/v1/channels/{channelId}",
			body:        map[string]any{},
			wantPointer: "/",
		},
		{
			name:        "updateChannel invalid routing",
			opID:        "updateChannel",
			method:      http.MethodPatch,
			path:        "/api/v1/channels/" + acmeOpsChannelID,
			pathTmpl:    "/api/v1/channels/{channelId}",
			body:        map[string]any{"routing": "invalid"},
			wantPointer: "/routing",
		},
		{
			name:        "updateChannel rejects plaintext signing_secret",
			opID:        "updateChannel",
			method:      http.MethodPatch,
			path:        "/api/v1/channels/" + acmeOpsChannelID,
			pathTmpl:    "/api/v1/channels/{channelId}",
			body:        map[string]any{"name": "ops", "signing_secret": "sign_TOP_SECRET_999"},
			wantPointer: "/signing_secret",
		},
		{
			name:        "putChannelMembers fewer than 2 bots",
			opID:        "putChannelMembers",
			method:      http.MethodPut,
			path:        "/api/v1/channels/" + acmeOpsChannelID + "/members",
			pathTmpl:    "/api/v1/channels/{channelId}/members",
			body:        map[string]any{"members": []map[string]any{{"member_kind": "bot", "member_id": acmeAtlasBotID}}},
			wantPointer: "/members",
		},
		{
			name:     "putChannelMembers more than 6 bots",
			opID:     "putChannelMembers",
			method:   http.MethodPut,
			path:     "/api/v1/channels/" + acmeOpsChannelID + "/members",
			pathTmpl: "/api/v1/channels/{channelId}/members",
			body: map[string]any{"members": []map[string]any{
				{"member_kind": "bot", "member_id": "01J00000000000000000000011"},
				{"member_kind": "bot", "member_id": "01J00000000000000000000012"},
				{"member_kind": "bot", "member_id": "01J00000000000000000000013"},
				{"member_kind": "bot", "member_id": "01J00000000000000000000014"},
				{"member_kind": "bot", "member_id": "01J00000000000000000000015"},
				{"member_kind": "bot", "member_id": "01J00000000000000000000016"},
				{"member_kind": "bot", "member_id": "01J00000000000000000000017"},
			}},
			wantPointer: "/members",
		},
		{
			name:        "putChannelMembers invalid member_kind",
			opID:        "putChannelMembers",
			method:      http.MethodPut,
			path:        "/api/v1/channels/" + acmeOpsChannelID + "/members",
			pathTmpl:    "/api/v1/channels/{channelId}/members",
			body:        map[string]any{"members": []map[string]any{{"member_kind": "webhook", "member_id": acmeAtlasBotID}}},
			wantPointer: "/members/0/member_kind",
		},
		{
			name:        "sendChannelMessage empty text and blocks",
			opID:        "sendChannelMessage",
			method:      http.MethodPost,
			path:        "/api/v1/channels/" + acmeOpsChannelID + "/messages",
			pathTmpl:    "/api/v1/channels/{channelId}/messages",
			body:        map[string]any{"text": "   "},
			wantPointer: "/text",
		},
		{
			name:        "sendChannelMessage rejects nested channel_secret",
			opID:        "sendChannelMessage",
			method:      http.MethodPost,
			path:        "/api/v1/channels/" + acmeOpsChannelID + "/messages",
			pathTmpl:    "/api/v1/channels/{channelId}/messages",
			body:        map[string]any{"text": "hi", "blocks": []any{map[string]any{"type": "text", "channel_secret": "chsec_TOP_SECRET_777"}}},
			wantPointer: "/blocks/0/channel_secret",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := env.doJSON(tc.method, tc.path, ownerTok, tc.body, nil)
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (body=%s)", resp.StatusCode, body)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
				t.Fatalf("Content-Type = %q, want application/problem+json", ct)
			}
			env.assertOpenAPIResponse(t, tc.opID, tc.method, tc.pathTmpl, resp, body)
			var prob apigen.Problem
			if err := json.Unmarshal(body, &prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if prob.Code != "validation_failed" {
				t.Fatalf("problem.code = %q, want validation_failed", prob.Code)
			}
			if prob.Pointer == nil || *prob.Pointer != tc.wantPointer {
				t.Fatalf("problem.pointer = %v, want %q", prob.Pointer, tc.wantPointer)
			}
			// Never echo plaintext secrets in responses or logs.
			for _, secretVal := range []string{"whsec_TOP_SECRET_12345", "sign_TOP_SECRET_999", "chsec_TOP_SECRET_777"} {
				if strings.Contains(string(body), secretVal) {
					t.Fatalf("response body leaked plaintext secret %q", secretVal)
				}
				if strings.Contains(env.logBuf.String(), secretVal) {
					t.Fatalf("structured logs leaked plaintext secret %q", secretVal)
				}
			}
		})
	}
}

// TestAC3_OpenAPISyncImplementedStatusAndContractCases covers AC-3:
// All 6 channel operations are x-status: implemented in api/openapi/, have
// x-authz declarations, and every contract case in tests/plan/cases/api/channels.yaml
// passes against real responses with OpenAPI schema validation.
func TestAC3_OpenAPISyncImplementedStatusAndContractCases(t *testing.T) {
	env := setupChannelTestEnv(t, true)

	expectedOps := map[string]struct {
		method string
		path   string
		act    string
	}{
		"listChannels":       {http.MethodGet, "/api/v1/channels", "read"},
		"createChannel":      {http.MethodPost, "/api/v1/channels", "write"},
		"getChannel":         {http.MethodGet, "/api/v1/channels/{channelId}", "read"},
		"updateChannel":      {http.MethodPatch, "/api/v1/channels/{channelId}", "write"},
		"putChannelMembers":  {http.MethodPut, "/api/v1/channels/{channelId}/members", "write"},
		"sendChannelMessage": {http.MethodPost, "/api/v1/channels/{channelId}/messages", "write"},
	}

	for opID, want := range expectedOps {
		pi := env.spec.Paths.Find(want.path)
		if pi == nil {
			t.Fatalf("OpenAPI missing path %s", want.path)
		}
		op := pi.GetOperation(want.method)
		if op == nil {
			t.Fatalf("OpenAPI missing operation %s %s", want.method, want.path)
		}
		if !strings.EqualFold(op.OperationID, opID) {
			t.Fatalf("operationId = %q, want %q", op.OperationID, opID)
		}
		if st, _ := op.Extensions["x-status"].(string); st != "implemented" {
			t.Fatalf("operation %s x-status = %q, want implemented", opID, st)
		}
		authzExt, ok := op.Extensions["x-authz"].(map[string]any)
		if !ok || authzExt["obj"] != "channel" || authzExt["act"] != want.act {
			t.Fatalf("operation %s x-authz = %#v, want {obj: channel, act: %s}", opID, op.Extensions["x-authz"], want.act)
		}
	}

	// Execute tests/plan/cases/api/channels.yaml via the real API contract runner.
	repoRoot := findRepoRoot(t)
	caseFile := filepath.Join(repoRoot, "tests", "plan", "cases", "api", "channels.yaml")
	specs, err := apiHarness.LoadCasesFile(caseFile)
	if err != nil {
		t.Fatalf("LoadCasesFile(%s): %v", caseFile, err)
	}
	if len(specs) == 0 {
		t.Fatalf("expected contract cases in %s", caseFile)
	}

	expanded, _, err := apiHarness.ExpandCasesWithSpec(specs, env.spec, "", "channels", "")
	if err != nil {
		t.Fatalf("ExpandCasesWithSpec: %v", err)
	}

	runRes, err := apiHarness.RunExpanded(context.Background(), expanded, apiHarness.RunnerOptions{
		BaseURL:     env.server.URL,
		Env:         "local",
		OpenAPISpec: env.spec,
		HTTPClient:  env.server.Client(),
		DefaultPathParams: map[string]string{
			"channelId": acmeOpsChannelID,
		},
		TokenMintFunc: func(email, account string) (string, error) {
			return hugodev.MintToken(hugodev.MintOptions{
				User:       email,
				Account:    account,
				TTL:        time.Hour,
				Env:        "local",
				Issuer:     "https://hugo.localtest.me",
				SigningKey: testSigningKeyHex,
			})
		},
	})
	if err != nil {
		t.Fatalf("apiHarness.RunExpanded: %v", err)
	}
	if !runRes.Passed || runRes.FailCnt > 0 {
		for _, c := range runRes.Cases {
			if c.Status != "pass" {
				t.Errorf("contract case FAILED: %s (%s %s, persona=%s): actual=%d expected=%v err=%s schema=%v",
					c.ID, c.Method, c.URL, c.Persona, c.ActualStatus, c.ExpectedStatuses, c.Error, c.SchemaErrors)
			}
		}
		t.Fatalf("API contract suite failed: %d/%d passed", runRes.PassCnt, runRes.Total)
	}
}

// TestAC4_OwnerAcmeChannelReadAllowed2xx covers AC-4:
// Given seeded owner@acme.test, when it performs read on channel in org acme,
// then the Casbin enforcer allows it and the response is 2xx.
func TestAC4_OwnerAcmeChannelReadAllowed2xx(t *testing.T) {
	env := setupChannelTestEnv(t, true)
	ownerTok := env.mintToken("owner@acme.test", "acme")

	resp, body := env.doJSON(http.MethodGet, "/api/v1/channels", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner listChannels status = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "listChannels", http.MethodGet, "/api/v1/channels", resp, body)

	resp, body = env.doJSON(http.MethodGet, "/api/v1/channels/"+acmeOpsChannelID, ownerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner getChannel status = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "getChannel", http.MethodGet, "/api/v1/channels/{channelId}", resp, body)

	if refusals := env.auditor.Events(); len(refusals) != 0 {
		t.Fatalf("expected 0 authz refusal audit events for allowed owner reads, got %d", len(refusals))
	}
}

// TestAC5_ApproverDenied403AndCrossTenantGlobexReturns404 covers AC-5:
// Given seeded approver@acme.test without read on channel, response is 403 problem+json
// forbidden; viewer cannot write (403); and owner@globex.test addressing an acme
// channel receives 404 with no existence leak.
func TestAC5_ApproverDenied403AndCrossTenantGlobexReturns404(t *testing.T) {
	env := setupChannelTestEnv(t, true)
	approverTok := env.mintToken("approver@acme.test", "acme")
	viewerTok := env.mintToken("viewer@acme.test", "acme")
	globexTok := env.mintToken("owner@globex.test", "globex")
	acmeOwnerTok := env.mintToken("owner@acme.test", "acme")

	// approver@acme.test denied on all 6 operations with 403 forbidden.
	approverCalls := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/channels", nil},
		{http.MethodGet, "/api/v1/channels/" + acmeOpsChannelID, nil},
		{http.MethodPost, "/api/v1/channels", map[string]any{"name": "nope", "routing": "auto"}},
		{http.MethodPatch, "/api/v1/channels/" + acmeOpsChannelID, map[string]any{"name": "nope"}},
		{http.MethodPut, "/api/v1/channels/" + acmeOpsChannelID + "/members", map[string]any{"bot_ids": []string{acmeAtlasBotID, acmeScoutBotID}}},
		{http.MethodPost, "/api/v1/channels/" + acmeOpsChannelID + "/messages", map[string]any{"text": "nope"}},
	}
	for _, call := range approverCalls {
		resp, body := env.doJSON(call.method, call.path, approverTok, call.body, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("approver %s %s status = %d, want 403 (body=%s)", call.method, call.path, resp.StatusCode, body)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Fatalf("approver 403 Content-Type = %q, want application/problem+json", ct)
		}
		var prob apigen.Problem
		_ = json.Unmarshal(body, &prob)
		if prob.Code != "forbidden" {
			t.Fatalf("approver 403 code = %q, want forbidden", prob.Code)
		}
	}

	// viewer@acme.test denied on all 4 write operations with 403 forbidden.
	for _, call := range approverCalls[2:] {
		resp, _ := env.doJSON(call.method, call.path, viewerTok, call.body, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("viewer %s %s status = %d, want 403", call.method, call.path, resp.StatusCode)
		}
	}

	// owner@globex.test addressing acme's channel receives 404 (no existence leak).
	crossCalls := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/channels/" + acmeOpsChannelID, nil},
		{http.MethodPatch, "/api/v1/channels/" + acmeOpsChannelID, map[string]any{"name": "pwned"}},
		{http.MethodPut, "/api/v1/channels/" + acmeOpsChannelID + "/members", map[string]any{"bot_ids": []string{globexBotID, acmeAtlasBotID}}},
		{http.MethodPost, "/api/v1/channels/" + acmeOpsChannelID + "/messages", map[string]any{"text": "cross-tenant"}},
	}
	for _, call := range crossCalls {
		resp, body := env.doJSON(call.method, call.path, globexTok, call.body, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("globex %s %s status = %d, want 404 (body=%s)", call.method, call.path, resp.StatusCode, body)
		}
		if strings.Contains(string(body), "ops") || strings.Contains(string(body), acmeAccountID) {
			t.Fatalf("cross-tenant 404 leaked acme tenant details: %s", string(body))
		}
	}

	// owner@globex.test listChannels sees 0 acme channels.
	resp, body := env.doJSON(http.MethodGet, "/api/v1/channels", globexTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("globex listChannels status = %d, want 200", resp.StatusCode)
	}
	var globexPage channelPageResp
	_ = json.Unmarshal(body, &globexPage)
	if len(globexPage.Items) != 0 {
		t.Fatalf("globex listChannels leaked acme channels: %+v", globexPage.Items)
	}

	// owner@acme.test cannot attach a globex bot to an acme channel -> 404.
	resp, _ = env.doJSON(http.MethodPut, "/api/v1/channels/"+acmeOpsChannelID+"/members", acmeOwnerTok, map[string]any{
		"members": []map[string]any{
			{"member_kind": "bot", "member_id": acmeAtlasBotID},
			{"member_kind": "bot", "member_id": globexBotID},
		},
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("attaching cross-tenant bot status = %d, want 404", resp.StatusCode)
	}
}

// TestAC6_VerifySeededStackFlowOfflineQueueAndBotAppliers covers AC-6:
// WireApp integration with hugo dev token, offline queuing (202) and 503 bot_offline,
// plus bot-side command appliers (RegisterAppliers) and local hugod handlers.
func TestAC6_VerifySeededStackFlowOfflineQueueAndBotAppliers(t *testing.T) {
	// Part 1: Offline behavior (bot offline -> reads 200, config writes persist + enqueue,
	// sendChannelMessage -> 202 queued with command_cseq).
	env := setupChannelTestEnv(t, false)
	env.forwarder.err = ports.ErrBotOffline
	ownerTok := env.mintToken("owner@acme.test", "acme")

	// Read works offline.
	resp, body := env.doJSON(http.MethodGet, "/api/v1/channels", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("offline listChannels = %d, want 200", resp.StatusCode)
	}

	// Create channel while offline persists + enqueues channel.create command.
	resp, body = env.doJSON(http.MethodPost, "/api/v1/channels", ownerTok, map[string]any{
		"name":        "offline-ops",
		"routing":     "lead",
		"lead_bot_id": acmeAtlasBotID,
		"members": []map[string]any{
			{"member_kind": "bot", "member_id": acmeAtlasBotID},
			{"member_kind": "bot", "member_id": acmeScoutBotID},
		},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("offline createChannel = %d, want 200 (body=%s)", resp.StatusCode, body)
	}
	var offlineCh apigen.Channel
	_ = json.Unmarshal(body, &offlineCh)
	if offlineCh.Queued == nil || !*offlineCh.Queued || offlineCh.CommandCseq == nil || *offlineCh.CommandCseq <= 0 {
		t.Fatalf("expected queued=true and command_cseq>0 on offline create, got %+v", offlineCh)
	}

	// Update channel while offline persists + enqueues channel.update.
	resp, body = env.doJSON(http.MethodPatch, "/api/v1/channels/"+derefS(offlineCh.Id), ownerTok, map[string]any{
		"name":    "offline-ops-renamed",
		"version": 1,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("offline updateChannel = %d, want 200 (body=%s)", resp.StatusCode, body)
	}

	// Put members while offline persists + enqueues channel.members.put.
	resp, body = env.doJSON(http.MethodPut, "/api/v1/channels/"+derefS(offlineCh.Id)+"/members", ownerTok, map[string]any{
		"members": []map[string]any{
			{"member_kind": "bot", "member_id": acmeAtlasBotID},
			{"member_kind": "bot", "member_id": acmeScoutBotID},
			{"member_kind": "bot", "member_id": acmeLedgerBotID},
		},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("offline putChannelMembers = %d, want 200 (body=%s)", resp.StatusCode, body)
	}

	// Send message while offline -> 202 Accepted queued with command_cseq.
	resp, body = env.doJSON(http.MethodPost, "/api/v1/channels/"+derefS(offlineCh.Id)+"/messages", ownerTok, map[string]any{
		"text": "@atlas queued while offline",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("offline sendChannelMessage = %d, want 202 (body=%s)", resp.StatusCode, body)
	}
	env.assertOpenAPIResponse(t, "sendChannelMessage", http.MethodPost, "/api/v1/channels/{channelId}/messages", resp, body)
	var queuedMsg apigen.Channel
	_ = json.Unmarshal(body, &queuedMsg)
	if queuedMsg.Queued == nil || !*queuedMsg.Queued || queuedMsg.CommandCseq == nil || *queuedMsg.CommandCseq <= 0 {
		t.Fatalf("expected queued=true and command_cseq>0 on 202 sendChannelMessage, got %+v", queuedMsg)
	}

	// Apply all 4 queued commands on the bot-side SQLite DB via RegisterAppliers!
	reg := newFakeAppliersRegistry()
	var ranMsgs []channels.MessageRunInput
	if _, err := channels.RegisterAppliers(reg, channels.ApplierConfig{
		Store: env.localStore,
		Clock: env.clock,
		Runner: channels.MessageRunnerFunc(func(_ context.Context, in channels.MessageRunInput) (string, error) {
			ranMsgs = append(ranMsgs, in)
			return bots.NewULID(env.clock), nil
		}),
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	enqueued := env.commands.items()
	if len(enqueued) != 4 {
		t.Fatalf("expected 4 enqueued commands (create, update, members, message), got %d", len(enqueued))
	}
	for _, cmd := range enqueued {
		res, err := reg.Apply(context.Background(), cmd)
		if err != nil {
			t.Fatalf("Apply(%s): %v", cmd.Type, err)
		}
		if res.Rejected {
			t.Fatalf("Apply(%s) unexpectedly rejected: %s", cmd.Type, res.Reason)
		}
		// Replay same command -> idempotent!
		replayRes, err := reg.Apply(context.Background(), cmd)
		if err != nil || replayRes.Rejected {
			t.Fatalf("idempotent replay Apply(%s) failed: err=%v res=%+v", cmd.Type, err, replayRes)
		}
	}
	if len(ranMsgs) != 1 || ranMsgs[0].Text != "@atlas queued while offline" {
		t.Fatalf("expected bot applier MessageRunner to run queued message exactly once (idempotent replay), got %d runs: %+v", len(ranMsgs), ranMsgs)
	}
	if ranMsgs[0].SenderID != acmeOwnerID {
		t.Fatalf("expected queued message SenderID = bare ULID %q, got %q", acmeOwnerID, ranMsgs[0].SenderID)
	}

	// Verify bot-side local store now has the applied channel with updated name & 3 members.
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	localCh, err := env.localStore.Channels().Get(acmeCtx, derefS(offlineCh.Id))
	if err != nil {
		t.Fatalf("localStore.Channels().Get: %v", err)
	}
	if localCh.Name != "offline-ops-renamed" {
		t.Fatalf("localCh.Name = %q, want offline-ops-renamed", localCh.Name)
	}
	localMembers, err := env.localStore.ChannelMembers().ListByChannel(acmeCtx, derefS(offlineCh.Id))
	if err != nil || len(localMembers) != 3 {
		t.Fatalf("localMembers = %d (err=%v), want 3", len(localMembers), err)
	}

	// Verify applier rejects secret-bearing or conflicting payloads permanently.
	badRes, err := reg.Apply(context.Background(), ports.Command{
		AccountID: acmeAccountID,
		Type:      channels.CommandTypeCreateChannel,
		Payload:   json.RawMessage(`{"channel":{"id":"01J00000000000000000000999","name":"x","routing":"auto","webhook_secret":"leaked"}}`),
	})
	if err != nil || !badRes.Rejected {
		t.Fatalf("expected permanent rejection for secret payload, got err=%v res=%+v", err, badRes)
	}

	// Part 2: When offline and no command queue exists, sendChannelMessage returns 503 bot_offline.
	noQueueH, err := channels.NewHandler(channels.Config{
		Store: env.botsStore,
		Clock: env.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler(noQueue): %v", err)
	}
	authedAcmeCtx := enforcer.WithPrincipal(acmeCtx, enforcer.Principal{
		UserID:    acmeOwnerID,
		AccountID: acmeAccountID,
		Subject:   enforcer.SubjectForUser(acmeOwnerID),
	})
	msgReqBody := apigen.SendChannelMessageJSONRequestBody{"text": "anyone home?"}
	noQueueResp, err := noQueueH.SendChannelMessage(authedAcmeCtx, apigen.SendChannelMessageRequestObject{
		ChannelId: acmeOpsChannelID,
		Body:      &msgReqBody,
	})
	if err != nil {
		t.Fatalf("SendChannelMessage(noQueue): %v", err)
	}
	resp503, ok := noQueueResp.(apigen.SendChannelMessage503ApplicationProblemPlusJSONResponse)
	if !ok || resp503.UnavailableApplicationProblemPlusJSONResponse.Code != "bot_offline" {
		t.Fatalf("expected 503 bot_offline without queue/device, got %T (%+v)", noQueueResp, noQueueResp)
	}

	// Part 3: Full cloud/app.App WireApp boot + hugo dev token GET /api/v1/channels.
	appDBPath := filepath.Join(t.TempDir(), "wire_app_channels.db")
	rUp, err := migrate.OpenBot(context.Background(), appDBPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot appDB: %v", err)
	}
	if _, err := rUp.Up(context.Background()); err != nil {
		_ = rUp.Close()
		t.Fatalf("migrate.OpenBot appDB Up: %v", err)
	}
	_ = rUp.Close()

	var appLogs bytes.Buffer
	tel, err := telemetry.Setup(
		context.Background(),
		"hugo-cloud-api",
		telemetry.WithEnvironment("local"),
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(&appLogs),
		telemetry.WithWarningWriter(&bytes.Buffer{}),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() {
		sctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = tel.Shutdown(sctx)
	})

	wireCS, err := corestore.Open(context.Background(), corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     appDBPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open wire: %v", err)
	}
	t.Cleanup(func() { _ = wireCS.Close() })
	if err := wireCS.Migrate(context.Background()); err != nil {
		t.Fatalf("wireCS.Migrate: %v", err)
	}
	if wireSQLDB, err := wireCS.DB().DB(); err == nil {
		if err := devices.MigrateSQLiteCloudTables(context.Background(), wireSQLDB); err != nil {
			t.Fatalf("wireCS MigrateSQLiteCloudTables: %v", err)
		}
	}
	if _, err := authzload.NewLoader(wireCS, nil).LoadDefault(context.Background()); err != nil {
		t.Fatalf("authzload LoadDefault wire: %v", err)
	}

	cfg := app.Config{
		Env:         "local",
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		ListenAddr:  "127.0.0.1:0",
	}
	cloudApp, err := app.New(context.Background(), cfg,
		app.WithTelemetry(tel),
		app.WithSecrets(testMapSecrets{"env:SESSION_SIGNING_KEY": testSigningKeyHex}),
		app.WithRegistrations(
			func(a *app.App) {
				a.Tx = wireCS
				a.Repos.Register("core.store", wireCS)
			},
			authzload.WireApp,
			enforcer.WireApp,
			channels.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New with WireApp: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	wireBS, err := bots.New(wireCS.DB(), bots.DialectSQLite)
	if err != nil {
		t.Fatalf("bots.New wire: %v", err)
	}
	now := time.Now().UTC()
	_ = wireCS.Accounts().Put(context.Background(), corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now})
	_ = wireCS.Users().Put(context.Background(), corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now})
	rawEnf, ok := cloudApp.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("authz.enforcer not registered on cloudApp.Repos")
	}
	_, _ = rawEnf.(*enforcer.Enforcer).AddGroupingPolicy(context.Background(), enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID))
	_ = wireBS.Channels().Put(ports.WithAccount(context.Background(), acmeAccountID), bots.Channel{
		ID: acmeOpsChannelID, AccountID: acmeAccountID, Name: "ops", Routing: "auto", Version: 1,
	})

	wireServer := httptest.NewServer(cloudApp.Router)
	t.Cleanup(wireServer.Close)

	req, _ := http.NewRequest(http.MethodGet, wireServer.URL+"/api/v1/channels", nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	wireResp, err := wireServer.Client().Do(req)
	if err != nil {
		t.Fatalf("wired GET /api/v1/channels: %v", err)
	}
	defer wireResp.Body.Close()
	wireBody, _ := io.ReadAll(wireResp.Body)
	if wireResp.StatusCode != http.StatusOK {
		t.Fatalf("wired GET /api/v1/channels status = %d, want 200 (body=%s)", wireResp.StatusCode, wireBody)
	}
	var wirePage channelPageResp
	if err := json.Unmarshal(wireBody, &wirePage); err != nil || len(wirePage.Items) != 1 || derefS(wirePage.Items[0].Name) != "ops" {
		t.Fatalf("unexpected wired response: %s", wireBody)
	}
}

// TestAC7_CleanCheckoutSelfCheckAndStructuredLogs covers AC-7:
// Structured api.api_channels logs carry account_id/bot_id/run_id/outcome without
// secrets or message bodies, local WrapLocalServer works cleanly, and constructor
// validation guards fail closed.
func TestAC7_CleanCheckoutSelfCheckAndStructuredLogs(t *testing.T) {
	env := setupChannelTestEnv(t, true)
	ownerTok := env.mintToken("owner@acme.test", "acme")

	secretText := "top-secret-message-body-never-logged-8821"
	resp, _ := env.doJSON(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", ownerTok, map[string]any{
		"text": secretText,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sendChannelMessage status = %d, want 200", resp.StatusCode)
	}

	logs := env.logBuf.String()
	if !strings.Contains(logs, `"msg":"api.api_channels"`) {
		t.Fatalf("expected structured log event api.api_channels, got:\n%s", logs)
	}
	for _, requiredField := range []string{`"account_id"`, `"bot_id"`, `"run_id"`, `"outcome"`} {
		if !strings.Contains(logs, requiredField) {
			t.Fatalf("structured log missing required field %s:\n%s", requiredField, logs)
		}
	}
	if strings.Contains(logs, secretText) {
		t.Fatalf("structured logs leaked message body text!")
	}

	// Constructor fail-closed guards.
	if _, err := channels.NewHandler(channels.Config{}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("NewHandler(empty) err = %v, want ErrInvalidInput", err)
	}
	if _, err := channels.NewApplierSet(channels.ApplierConfig{}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("NewApplierSet(empty) err = %v, want ErrInvalidInput", err)
	}
	if _, err := channels.RegisterAppliers(nil, channels.ApplierConfig{Store: env.localStore}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("RegisterAppliers(nil) err = %v, want ErrInvalidInput", err)
	}

	// WrapLocalServer fails closed without local caller authentication, and serves
	// all 6 operations when authenticated via InstallTokenMiddleware on loopback.
	localH, err := channels.NewLocalHandler(channels.ApplierConfig{
		Store:          env.localStore,
		DefaultAccount: acmeAccountID,
		Clock:          env.clock,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	localMux := chi.NewRouter()
	apigen.HandlerFromMux(channels.WrapLocalServer(nil, localH), localMux)

	// Unauthenticated loopback request must fail closed with 401.
	recUnauth := httptest.NewRecorder()
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/v1/channels", nil)
	unauthReq.Header.Set("X-Hugo-Account", acmeAccountID)
	unauthReq.Header.Set("X-Hugo-Actor", acmeOwnerID)
	localMux.ServeHTTP(recUnauth, unauthReq)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated WrapLocalServer GET /api/v1/channels = %d, want 401 (body=%s)", recUnauth.Code, recUnauth.Body.String())
	}

	// Authenticated loopback request succeeds and ignores spoofed X-Hugo-Account/X-Hugo-Actor.
	authedMux := chi.NewRouter()
	authedMux.Use(botapp.InstallTokenMiddleware("test-local-install-token", nil))
	apigen.HandlerFromMux(channels.WrapLocalServer(nil, localH), authedMux)
	rec := httptest.NewRecorder()
	localReq := httptest.NewRequest(http.MethodGet, "/api/v1/channels", nil)
	localReq.Header.Set("Authorization", "Bearer test-local-install-token")
	localReq.Header.Set("X-Hugo-Account", globexAccountID)
	localReq.Header.Set("X-Hugo-Actor", "spoofed-actor")
	authedMux.ServeHTTP(rec, localReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated WrapLocalServer GET /api/v1/channels = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var localPage channelPageResp
	if err := json.Unmarshal(rec.Body.Bytes(), &localPage); err != nil || len(localPage.Items) != 1 || derefS(localPage.Items[0].Id) != acmeOpsChannelID {
		t.Fatalf("authenticated loopback request did not stay pinned to defaultAccount acme: %s", rec.Body.String())
	}
}

// TestBugbotRound1Regressions verifies all 7 Round-1 Bugbot fixes end-to-end:
//  1. Client sender_id spoofing & privileged block keys stripped; text + blocks preserved.
//  2. LocalHandler trusts X-Hugo-Account/X-Hugo-Actor ONLY on TransportTunnel and fails closed otherwise.
//  3. Tunnel forward strips Authorization/Cookie/client X-Hugo-* headers, requires principal, and sends bare ULID X-Hugo-Actor.
//  4. ApplySendChannelMessage does not re-run MessageRunner on command replay.
//  5. NewDeviceStoreResolver skips expired leases and revoked devices, paging past 25 rows.
//  6. Concurrent channel mutations keep (version, cseq) monotonic and ApplyPutChannelMembers refuses stale overwrites.
//  7. Non-member lead_bot_id is rejected with 422 even when routing is auto, and cleared on auto member removal.
func TestBugbotRound1Regressions(t *testing.T) {
	t.Run("1_and_3_SenderSpoofBlockSanitizationAndTunnelHeaderStripping", func(t *testing.T) {
		env := setupChannelTestEnv(t, true)
		var capturedRuns []channels.MessageRunInput
		localH, err := channels.NewLocalHandler(channels.ApplierConfig{
			Store:          env.localStore,
			DefaultAccount: acmeAccountID,
			Clock:          env.clock,
			Runner: channels.MessageRunnerFunc(func(_ context.Context, in channels.MessageRunInput) (string, error) {
				capturedRuns = append(capturedRuns, in)
				return bots.NewULID(env.clock), nil
			}),
		})
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}
		localMux := chi.NewRouter()
		channels.RegisterLocalRoutes(localMux, localH)
		env.forwarder.handler = localMux

		memberTok := env.mintToken("member@acme.test", "acme")
		spoofPayload := map[string]any{
			"sender_id": acmeOwnerID, // attempt to impersonate owner
			"text":      "primary text line",
			"blocks": []any{
				map[string]any{
					"kind":        "text",
					"text":        "secondary block line",
					"sender_kind": "bot",
					"sender_id":   acmeOwnerID,
					"sender_name": "Fake Owner",
					"notice":      true,
					"role":        "system",
				},
			},
		}
		resp, body := env.doJSON(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", memberTok, spoofPayload, map[string]string{
			"Cookie":         "hugo_session=super-secret-cookie",
			"X-Hugo-Actor":   acmeOwnerID,
			"X-Hugo-Account": acmeAccountID,
			"X-Hugo-Token":   "leaked-local-token",
			"X-Hugo-Custom":  "spoofed",
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("live sendChannelMessage status = %d, want 200 (body=%s)", resp.StatusCode, body)
		}
		var sent apigen.Channel
		if err := json.Unmarshal(body, &sent); err != nil {
			t.Fatalf("unmarshal live response: %v", err)
		}

		// Verify Defect 3: tunnel forward stripped Authorization, Cookie, client X-Hugo-*
		// and sent canonical bare user ULID in X-Hugo-Actor.
		env.forwarder.mu.Lock()
		fwdHdrs := env.forwarder.lastHeaders.Clone()
		fwdBody := append([]byte(nil), env.forwarder.lastBody...)
		env.forwarder.mu.Unlock()

		if got := fwdHdrs.Get("Authorization"); got != "" {
			t.Fatalf("tunnel forward leaked Authorization header: %q", got)
		}
		if got := fwdHdrs.Get("Cookie"); got != "" {
			t.Fatalf("tunnel forward leaked Cookie header: %q", got)
		}
		if got := fwdHdrs.Get("X-Hugo-Token"); got != "" {
			t.Fatalf("tunnel forward leaked X-Hugo-Token header: %q", got)
		}
		if got := fwdHdrs.Get("X-Hugo-Custom"); got != "" {
			t.Fatalf("tunnel forward leaked client X-Hugo-Custom header: %q", got)
		}
		if got := fwdHdrs.Get("X-Hugo-Account"); got != acmeAccountID {
			t.Fatalf("tunnel X-Hugo-Account = %q, want %q", got, acmeAccountID)
		}
		if got := fwdHdrs.Get("X-Hugo-Actor"); got != acmeMemberID {
			t.Fatalf("tunnel X-Hugo-Actor = %q, want bare ULID %q", got, acmeMemberID)
		}
		if strings.Contains(string(fwdBody), acmeOwnerID) || strings.Contains(string(fwdBody), "sender_kind") || strings.Contains(string(fwdBody), "notice") {
			t.Fatalf("tunnel forwarded unsanitized body: %s", string(fwdBody))
		}

		// Verify Defect 1 on live runner & persisted local message:
		if len(capturedRuns) != 1 {
			t.Fatalf("expected 1 local MessageRunner call, got %d", len(capturedRuns))
		}
		if capturedRuns[0].SenderID != acmeMemberID {
			t.Fatalf("runner SenderID = %q, want authenticated bare ULID %q", capturedRuns[0].SenderID, acmeMemberID)
		}
		if capturedRuns[0].Text != "primary text line" {
			t.Fatalf("runner Text = %q, want %q", capturedRuns[0].Text, "primary text line")
		}
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		storedMsg, err := env.localStore.Messages().Get(acmeCtx, derefS(sent.MessageId))
		if err != nil {
			t.Fatalf("localStore.Messages().Get: %v", err)
		}
		var storedBlocks []map[string]any
		if err := json.Unmarshal(storedMsg.Blocks, &storedBlocks); err != nil {
			t.Fatalf("unmarshal stored blocks: %v", err)
		}
		if len(storedBlocks) != 2 {
			t.Fatalf("expected 2 stored blocks (primary text + sanitized block), got %d: %s", len(storedBlocks), string(storedMsg.Blocks))
		}
		if storedBlocks[0]["text"] != "primary text line" || storedBlocks[1]["text"] != "secondary block line" {
			t.Fatalf("expected both text and blocks preserved, got %s", string(storedMsg.Blocks))
		}
		for i, blk := range storedBlocks {
			if blk["sender_kind"] != "user" || blk["sender_id"] != acmeMemberID {
				t.Fatalf("block %d identity = (%v, %v), want (user, %s)", i, blk["sender_kind"], blk["sender_id"], acmeMemberID)
			}
			for _, forbidden := range []string{"sender_name", "notice", "role"} {
				if _, exists := blk[forbidden]; exists {
					t.Fatalf("block %d retained privileged key %q: %s", i, forbidden, string(storedMsg.Blocks))
				}
			}
		}

		// Also verify offline queued path binds strictly to authenticated bare ULID and sanitizes blocks + preserves text.
		env.forwarder.err = ports.ErrBotOffline
		respOff, bodyOff := env.doJSON(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", memberTok, spoofPayload, nil)
		if respOff.StatusCode != http.StatusAccepted {
			t.Fatalf("offline sendChannelMessage status = %d, want 202 (body=%s)", respOff.StatusCode, bodyOff)
		}
		var queued apigen.Channel
		_ = json.Unmarshal(bodyOff, &queued)
		cloudMsg, err := env.botsStore.Messages().Get(acmeCtx, derefS(queued.MessageId))
		if err != nil {
			t.Fatalf("cloud botsStore.Messages().Get: %v", err)
		}
		if strings.Contains(string(cloudMsg.Blocks), acmeOwnerID) || strings.Contains(string(cloudMsg.Blocks), "Fake Owner") || strings.Contains(string(cloudMsg.Blocks), `"notice"`) {
			t.Fatalf("offline stored blocks leaked spoofed metadata: %s", string(cloudMsg.Blocks))
		}
		if !strings.Contains(string(cloudMsg.Blocks), "primary text line") || !strings.Contains(string(cloudMsg.Blocks), "secondary block line") {
			t.Fatalf("offline stored blocks dropped text or block content: %s", string(cloudMsg.Blocks))
		}

		// Missing principal on SendChannelMessage must fail closed with 401 and never forward.
		callsBefore := env.forwarder.callCount
		srv := channels.WrapServer(apigen.Unimplemented{}, env.handler)
		unauthRec := httptest.NewRecorder()
		unauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", strings.NewReader(`{"text":"no principal"}`))
		unauthReq = unauthReq.WithContext(ports.WithAccount(unauthReq.Context(), acmeAccountID))
		srv.SendChannelMessage(unauthRec, unauthReq, acmeOpsChannelID, apigen.SendChannelMessageParams{})
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("SendChannelMessage without principal status = %d, want 401 (body=%s)", unauthRec.Code, unauthRec.Body.String())
		}
		if env.forwarder.callCount != callsBefore {
			t.Fatalf("SendChannelMessage without principal must not invoke tunnel forwarder")
		}
	})

	t.Run("2_LocalHandlerTransportTrustAndFailClosed", func(t *testing.T) {
		env := setupChannelTestEnv(t, true)
		var capturedSender string
		localH, err := channels.NewLocalHandler(channels.ApplierConfig{
			Store:          env.localStore,
			DefaultAccount: acmeAccountID,
			Clock:          env.clock,
			Runner: channels.MessageRunnerFunc(func(_ context.Context, in channels.MessageRunInput) (string, error) {
				capturedSender = in.SenderID
				return bots.NewULID(env.clock), nil
			}),
		})
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}
		localMux := chi.NewRouter()
		channels.RegisterLocalRoutes(localMux, localH)

		// Loopback without caller fails closed with 401 even when X-Hugo-Account & X-Hugo-Actor are spoofed.
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", strings.NewReader(`{"text":"spoof"}`))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		req.Header.Set("X-Hugo-Actor", acmeOwnerID)
		localMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated loopback POST status = %d, want 401", rec.Code)
		}

		// Loopback with authenticated local caller ignores spoofed X-Hugo-Account & X-Hugo-Actor.
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", strings.NewReader(`{"text":"local ok","sender_id":"`+acmeOwnerID+`"}`))
		req.Header.Set("X-Hugo-Account", globexAccountID)
		req.Header.Set("X-Hugo-Actor", acmeOwnerID)
		req = req.WithContext(botapp.WithCaller(req.Context(), botapp.CallerIdentity{
			Transport: botapp.TransportLoopback,
			IsOwner:   true,
			Actor:     "local-owner",
		}))
		localMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("authenticated loopback POST status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if capturedSender != "local-owner" {
			t.Fatalf("authenticated loopback sender = %q, want local-owner", capturedSender)
		}

		// TransportTunnel without X-Hugo-Actor fails closed with 401.
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", strings.NewReader(`{"text":"missing actor"}`))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		localMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("tunnel POST without X-Hugo-Actor status = %d, want 401", rec.Code)
		}

		// TransportTunnel with X-Hugo-Account + X-Hugo-Actor honors them.
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/channels/"+acmeOpsChannelID+"/messages", strings.NewReader(`{"text":"tunnel ok"}`))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		req.Header.Set("X-Hugo-Actor", acmeMemberID)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		localMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("tunnel POST with X-Hugo-Actor status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if capturedSender != acmeMemberID {
			t.Fatalf("tunnel sender = %q, want %q", capturedSender, acmeMemberID)
		}
	})

	t.Run("4_ApplySendChannelMessageReplayIsIdempotentWithoutRerun", func(t *testing.T) {
		env := setupChannelTestEnv(t, false)
		runCount := 0
		reg := newFakeAppliersRegistry()
		if _, err := channels.RegisterAppliers(reg, channels.ApplierConfig{
			Store: env.localStore,
			Clock: env.clock,
			Runner: channels.MessageRunnerFunc(func(_ context.Context, in channels.MessageRunInput) (string, error) {
				runCount++
				return bots.NewULID(env.clock), nil
			}),
		}); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		msgID := bots.NewULID(env.clock)
		payload, _ := json.Marshal(map[string]any{
			"channel_id":      acmeOpsChannelID,
			"conversation_id": acmeOpsConvID,
			"message_id":      msgID,
			"sender_id":       acmeMemberID,
			"text":            "deliver once",
		})
		cmd := ports.Command{
			DeviceID:  acmeHostDeviceID,
			CSeq:      1,
			AccountID: acmeAccountID,
			Type:      channels.CommandTypeSendChannelMessage,
			Payload:   payload,
		}
		for attempt := 1; attempt <= 3; attempt++ {
			res, err := reg.Apply(context.Background(), cmd)
			if err != nil || res.Rejected {
				t.Fatalf("attempt %d ApplySendChannelMessage failed: err=%v res=%+v", attempt, err, res)
			}
		}
		if runCount != 1 {
			t.Fatalf("MessageRunner invoked %d times across 3 deliveries of same message_id, want 1", runCount)
		}

		// Round 2 regression: transient RunChannelMessage failure on call 1 MUST still
		// execute RunChannelMessage on retry call 2, persist run_id onto bots.Message,
		// and return that persisted run_id without re-running on replay call 3.
		retryMsgID := bots.NewULID(env.clock)
		wantRunID := bots.NewULID(env.clock)
		retryCalls := 0
		retryReg := newFakeAppliersRegistry()
		if _, err := channels.RegisterAppliers(retryReg, channels.ApplierConfig{
			Store: env.localStore,
			Clock: env.clock,
			Runner: channels.MessageRunnerFunc(func(_ context.Context, in channels.MessageRunInput) (string, error) {
				retryCalls++
				if retryCalls == 1 {
					return "", errors.New("transient runner error")
				}
				return wantRunID, nil
			}),
		}); err != nil {
			t.Fatalf("RegisterAppliers(retry): %v", err)
		}
		retryPayload, _ := json.Marshal(map[string]any{
			"channel_id":      acmeOpsChannelID,
			"conversation_id": acmeOpsConvID,
			"message_id":      retryMsgID,
			"sender_id":       acmeMemberID,
			"text":            "retry after transient error",
		})
		retryCmd := ports.Command{
			DeviceID:  acmeHostDeviceID,
			CSeq:      2,
			AccountID: acmeAccountID,
			Type:      channels.CommandTypeSendChannelMessage,
			Payload:   retryPayload,
		}

		// Attempt 1: transient failure -> returns error; message row exists with RunID == nil.
		if _, err := retryReg.Apply(context.Background(), retryCmd); err == nil {
			t.Fatalf("attempt 1 unexpectedly succeeded; want transient error")
		}
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		afterErrMsg, err := env.localStore.Messages().Get(acmeCtx, retryMsgID)
		if err != nil {
			t.Fatalf("Messages().Get after transient error: %v", err)
		}
		if afterErrMsg.RunID != nil {
			t.Fatalf("expected RunID == nil after failed attempt 1, got %q", *afterErrMsg.RunID)
		}

		// Attempt 2: retry executes RunChannelMessage, succeeds, persists run_id, returns run_id in ack.
		res2, err := retryReg.Apply(context.Background(), retryCmd)
		if err != nil || res2.Rejected {
			t.Fatalf("attempt 2 retry failed: err=%v res=%+v", err, res2)
		}
		var ack2 apigen.Channel
		if err := json.Unmarshal(res2.Data, &ack2); err != nil {
			t.Fatalf("unmarshal attempt 2 ack: %v", err)
		}
		if derefS(ack2.RunId) != wantRunID {
			t.Fatalf("attempt 2 ack run_id = %q, want %q", derefS(ack2.RunId), wantRunID)
		}
		persistedMsg, err := env.localStore.Messages().Get(acmeCtx, retryMsgID)
		if err != nil {
			t.Fatalf("Messages().Get after retry success: %v", err)
		}
		if persistedMsg.RunID == nil || *persistedMsg.RunID != wantRunID {
			t.Fatalf("persisted message RunID = %v, want %q", persistedMsg.RunID, wantRunID)
		}

		// Attempt 3: replay skips RunChannelMessage and still returns persisted run_id in ack.
		res3, err := retryReg.Apply(context.Background(), retryCmd)
		if err != nil || res3.Rejected {
			t.Fatalf("attempt 3 replay failed: err=%v res=%+v", err, res3)
		}
		var ack3 apigen.Channel
		if err := json.Unmarshal(res3.Data, &ack3); err != nil {
			t.Fatalf("unmarshal attempt 3 ack: %v", err)
		}
		if derefS(ack3.RunId) != wantRunID {
			t.Fatalf("attempt 3 replay ack run_id = %q, want %q", derefS(ack3.RunId), wantRunID)
		}
		if retryCalls != 2 {
			t.Fatalf("retryCalls = %d across (fail, succeed, replay), want 2", retryCalls)
		}
	})

	t.Run("5_DeviceStoreResolverSkipsExpiredLeaseAndRevokedDevicesAndPages", func(t *testing.T) {
		env := setupChannelTestEnv(t, false)
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		resolver := channels.NewDeviceStoreResolver(env.deviceStore, env.clock)

		now := env.clock.Now().UTC()
		revokedAt := now.Add(-time.Minute)

		// Seed 26 revoked devices (more than page size 25) and attach an active lease
		// to one revoked device + an expired lease to a separate bot.
		revokedLeaseDevID := bots.NewULID(env.clock)
		for i := 0; i < 26; i++ {
			devID := bots.NewULID(env.clock)
			if i == 0 {
				revokedLeaseDevID = devID
			}
			if err := env.deviceStore.Devices.Put(acmeCtx, devices.Device{
				ID:        devID,
				AccountID: acmeAccountID,
				Name:      "revoked-dev",
				Kind:      devices.DeviceKindServer,
				PublicKey: []byte("test-ed25519-public-key-bytes-32"),
				RevokedAt: &revokedAt,
				CreatedAt: now,
			}); err != nil {
				t.Fatalf("seed revoked device %d: %v", i, err)
			}
		}
		// Active lease pointing to a revoked device must be skipped.
		if err := env.deviceStore.BotLeases.Put(acmeCtx, devices.BotLease{
			BotID:     acmeAtlasBotID,
			AccountID: acmeAccountID,
			DeviceID:  revokedLeaseDevID,
			Fence:     1,
			ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatalf("seed revoked-device lease: %v", err)
		}

		// With ONLY revoked devices present, resolver must return "" (causing 503 bot_offline).
		gotDev, err := resolver.ResolveDevice(context.Background(), acmeAccountID, acmeAtlasBotID)
		if err != nil {
			t.Fatalf("ResolveDevice(all revoked): %v", err)
		}
		if gotDev != "" {
			t.Fatalf("ResolveDevice(all revoked) = %q, want empty", gotDev)
		}

		// Now add an active 27th device (after 26 revoked ones) and an expired lease on scout.
		activeDevID := bots.NewULID(env.clock)
		if err := env.deviceStore.Devices.Put(acmeCtx, devices.Device{
			ID:        activeDevID,
			AccountID: acmeAccountID,
			Name:      "active-dev-27",
			Kind:      devices.DeviceKindServer,
			PublicKey: []byte("test-ed25519-public-key-bytes-32"),
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed active device: %v", err)
		}
		if err := env.deviceStore.BotLeases.Put(acmeCtx, devices.BotLease{
			BotID:     acmeScoutBotID,
			AccountID: acmeAccountID,
			DeviceID:  revokedLeaseDevID,
			Fence:     1,
			ExpiresAt: now.Add(-time.Minute), // expired!
		}); err != nil {
			t.Fatalf("seed expired lease: %v", err)
		}

		// Both atlas (revoked leased device) and scout (expired lease) must resolve to activeDevID.
		for _, botID := range []string{acmeAtlasBotID, acmeScoutBotID} {
			gotDev, err = resolver.ResolveDevice(context.Background(), acmeAccountID, botID)
			if err != nil {
				t.Fatalf("ResolveDevice(%s): %v", botID, err)
			}
			if gotDev != activeDevID {
				t.Fatalf("ResolveDevice(%s) = %q, want active device %q", botID, gotDev, activeDevID)
			}
		}

		// When a second active device holds a non-expired lease for ledger, it is preferred.
		leasedActiveDevID := bots.NewULID(env.clock)
		if err := env.deviceStore.Devices.Put(acmeCtx, devices.Device{
			ID:        leasedActiveDevID,
			AccountID: acmeAccountID,
			Name:      "leased-active",
			Kind:      devices.DeviceKindServer,
			PublicKey: []byte("test-ed25519-public-key-bytes-32"),
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed leased active device: %v", err)
		}
		if err := env.deviceStore.BotLeases.Put(acmeCtx, devices.BotLease{
			BotID:     acmeLedgerBotID,
			AccountID: acmeAccountID,
			DeviceID:  leasedActiveDevID,
			Fence:     1,
			ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatalf("seed valid lease: %v", err)
		}
		gotDev, err = resolver.ResolveDevice(context.Background(), acmeAccountID, acmeLedgerBotID)
		if err != nil || gotDev != leasedActiveDevID {
			t.Fatalf("ResolveDevice(ledger valid lease) = (%q, %v), want %q", gotDev, err, leasedActiveDevID)
		}
	})

	t.Run("6_ConcurrentMutationsMonotonicCSeqAndStaleMembersRejected", func(t *testing.T) {
		env := setupChannelTestEnv(t, false)
		ownerTok := env.mintToken("owner@acme.test", "acme")

		// Create a channel to mutate concurrently.
		resp, body := env.doJSON(http.MethodPost, "/api/v1/channels", ownerTok, map[string]any{
			"name":    "race-chan",
			"routing": "auto",
			"members": []map[string]any{
				{"member_kind": "bot", "member_id": acmeAtlasBotID},
				{"member_kind": "bot", "member_id": acmeScoutBotID},
			},
		}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("create race-chan status = %d", resp.StatusCode)
		}
		var ch apigen.Channel
		_ = json.Unmarshal(body, &ch)
		chID := derefS(ch.Id)

		const workers = 6
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			idx := i
			go func() {
				defer wg.Done()
				if idx%2 == 0 {
					r, _ := env.doJSON(http.MethodPatch, "/api/v1/channels/"+chID, ownerTok, map[string]any{
						"name": "race-chan-v",
					}, nil)
					if r.StatusCode != http.StatusOK {
						t.Errorf("concurrent update status = %d", r.StatusCode)
					}
				} else {
					r, _ := env.doJSON(http.MethodPut, "/api/v1/channels/"+chID+"/members", ownerTok, map[string]any{
						"members": []map[string]any{
							{"member_kind": "bot", "member_id": acmeAtlasBotID},
							{"member_kind": "bot", "member_id": acmeScoutBotID},
							{"member_kind": "bot", "member_id": acmeLedgerBotID},
						},
					}, nil)
					if r.StatusCode != http.StatusOK {
						t.Errorf("concurrent putMembers status = %d", r.StatusCode)
					}
				}
			}()
		}
		wg.Wait()

		// Every enqueued command for chID must have strictly increasing version with increasing cseq.
		cmds := env.commands.items()
		var lastVersion int64
		var lastCSeq int64
		for _, cmd := range cmds {
			var payload struct {
				Channel bots.Channel `json:"channel"`
			}
			_ = json.Unmarshal(cmd.Payload, &payload)
			if payload.Channel.ID != chID {
				continue
			}
			if cmd.CSeq <= lastCSeq || payload.Channel.Version <= lastVersion {
				t.Fatalf("cseq/version divergence: prev=(cseq=%d,v=%d) cur=(cseq=%d,v=%d)", lastCSeq, lastVersion, cmd.CSeq, payload.Channel.Version)
			}
			lastCSeq = cmd.CSeq
			lastVersion = payload.Channel.Version
		}
		if lastVersion != 1+workers {
			t.Fatalf("final version = %d, want %d", lastVersion, 1+workers)
		}

		// ApplyPutChannelMembers on bot must NOT overwrite newer members when a stale version arrives.
		reg := newFakeAppliersRegistry()
		if _, err := channels.RegisterAppliers(reg, channels.ApplierConfig{
			Store: env.localStore,
			Clock: env.clock,
		}); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		// Bump local ops channel to version 3 with 3 members.
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		v3Payload, _ := json.Marshal(map[string]any{
			"channel": bots.Channel{ID: acmeOpsChannelID, AccountID: acmeAccountID, Name: "ops", Routing: "lead", LeadBotID: ptrStr(acmeAtlasBotID), Version: 3},
			"members": []bots.ChannelMember{
				{ChannelID: acmeOpsChannelID, MemberKind: "bot", MemberID: acmeAtlasBotID, AccountID: acmeAccountID},
				{ChannelID: acmeOpsChannelID, MemberKind: "bot", MemberID: acmeScoutBotID, AccountID: acmeAccountID},
				{ChannelID: acmeOpsChannelID, MemberKind: "bot", MemberID: acmeLedgerBotID, AccountID: acmeAccountID},
			},
			"base_version": 1,
		})
		resV3, err := reg.Apply(context.Background(), ports.Command{AccountID: acmeAccountID, Type: channels.CommandTypePutChannelMembers, Payload: v3Payload})
		if err != nil || resV3.Rejected {
			t.Fatalf("apply v3 members failed: err=%v res=%+v", err, resV3)
		}

		// Now deliver a stale v2 PutChannelMembers with only 2 members -> must be rejected and NOT overwrite v3 members!
		staleV2Payload, _ := json.Marshal(map[string]any{
			"channel": bots.Channel{ID: acmeOpsChannelID, AccountID: acmeAccountID, Name: "ops", Routing: "lead", LeadBotID: ptrStr(acmeAtlasBotID), Version: 2},
			"members": []bots.ChannelMember{
				{ChannelID: acmeOpsChannelID, MemberKind: "bot", MemberID: acmeAtlasBotID, AccountID: acmeAccountID},
				{ChannelID: acmeOpsChannelID, MemberKind: "bot", MemberID: acmeScoutBotID, AccountID: acmeAccountID},
			},
			"base_version": 1,
		})
		resStale, err := reg.Apply(context.Background(), ports.Command{AccountID: acmeAccountID, Type: channels.CommandTypePutChannelMembers, Payload: staleV2Payload})
		if err != nil || !resStale.Rejected {
			t.Fatalf("expected stale v2 PutChannelMembers to be rejected, got err=%v res=%+v", err, resStale)
		}
		gotMembers, err := env.localStore.ChannelMembers().ListByChannel(acmeCtx, acmeOpsChannelID)
		if err != nil || len(gotMembers) != 3 {
			t.Fatalf("stale v2 overwrote v3 members! got %d members (err=%v), want 3", len(gotMembers), err)
		}
	})

	t.Run("7_LeadBotMustBeMemberEvenWhenRoutingIsAuto", func(t *testing.T) {
		env := setupChannelTestEnv(t, true)
		ownerTok := env.mintToken("owner@acme.test", "acme")

		// CreateChannel with routing=auto and non-member lead_bot_id -> 422 /lead_bot_id.
		resp, body := env.doJSON(http.MethodPost, "/api/v1/channels", ownerTok, map[string]any{
			"name":        "auto-bad-lead",
			"routing":     "auto",
			"lead_bot_id": acmeLedgerBotID,
			"members": []map[string]any{
				{"member_kind": "bot", "member_id": acmeAtlasBotID},
				{"member_kind": "bot", "member_id": acmeScoutBotID},
			},
		}, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("CreateChannel(auto, non-member lead) status = %d, want 422 (body=%s)", resp.StatusCode, body)
		}
		var prob apigen.Problem
		_ = json.Unmarshal(body, &prob)
		if derefS(prob.Pointer) != "/lead_bot_id" {
			t.Fatalf("CreateChannel(auto, non-member lead) pointer = %q, want /lead_bot_id", derefS(prob.Pointer))
		}

		// Create valid auto channel with atlas as lead_bot_id.
		resp, body = env.doJSON(http.MethodPost, "/api/v1/channels", ownerTok, map[string]any{
			"name":        "auto-valid-lead",
			"routing":     "auto",
			"lead_bot_id": acmeAtlasBotID,
			"members": []map[string]any{
				{"member_kind": "bot", "member_id": acmeAtlasBotID},
				{"member_kind": "bot", "member_id": acmeScoutBotID},
			},
		}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("CreateChannel(auto, valid lead) status = %d, want 200 (body=%s)", resp.StatusCode, body)
		}
		var ch apigen.Channel
		_ = json.Unmarshal(body, &ch)
		chID := derefS(ch.Id)

		// UpdateChannel setting lead_bot_id to non-member ledger while routing=auto -> 422 /lead_bot_id.
		resp, body = env.doJSON(http.MethodPatch, "/api/v1/channels/"+chID, ownerTok, map[string]any{
			"lead_bot_id": acmeLedgerBotID,
		}, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("UpdateChannel(auto, non-member lead) status = %d, want 422 (body=%s)", resp.StatusCode, body)
		}

		// PutChannelMembers explicitly passing non-member lead_bot_id while routing=auto -> 422 /lead_bot_id.
		resp, body = env.doJSON(http.MethodPut, "/api/v1/channels/"+chID+"/members", ownerTok, map[string]any{
			"lead_bot_id": acmeAtlasBotID,
			"members": []map[string]any{
				{"member_kind": "bot", "member_id": acmeScoutBotID},
				{"member_kind": "bot", "member_id": acmeLedgerBotID},
			},
		}, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("PutChannelMembers(auto, explicit non-member lead) status = %d, want 422 (body=%s)", resp.StatusCode, body)
		}

		// PutChannelMembers omitting lead_bot_id while removing atlas from an auto channel clears lead_bot_id cleanly.
		resp, body = env.doJSON(http.MethodPut, "/api/v1/channels/"+chID+"/members", ownerTok, map[string]any{
			"members": []map[string]any{
				{"member_kind": "bot", "member_id": acmeScoutBotID},
				{"member_kind": "bot", "member_id": acmeLedgerBotID},
			},
		}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PutChannelMembers(auto, remove old lead) status = %d, want 200 (body=%s)", resp.StatusCode, body)
		}
		var cleared apigen.Channel
		_ = json.Unmarshal(body, &cleared)
		if cleared.LeadBotId != nil && *cleared.LeadBotId != "" {
			t.Fatalf("expected dangling lead_bot_id to be cleared on auto channel, got %q", *cleared.LeadBotId)
		}
	})
}

func ptrStr(s string) *string { return &s }

type testMapSecrets map[string]string

func (m testMapSecrets) Get(_ context.Context, ref string) (string, error) {
	if v, ok := m[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (m testMapSecrets) Put(_ context.Context, ref, val string) error {
	m[ref] = val
	return nil
}

func findRepoRoot(t testing.TB) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	for {
		if _, err := filepath.Glob(filepath.Join(dir, "go.mod")); err == nil {
			if st, statErr := filepath.Abs(filepath.Join(dir, "go.mod")); statErr == nil {
				if f, openErr := http.Dir(dir).Open("go.mod"); openErr == nil {
					_ = f.Close()
					_ = st
					return dir
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root go.mod")
		}
		dir = parent
	}
}
