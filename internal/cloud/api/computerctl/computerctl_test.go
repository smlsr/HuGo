// Tests for API-COMPUTER-CTRL (Computer control API: screen, terminal, files, processes).
package computerctl_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/api/computerctl"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000009"

	acmeHostCompID = "01J00000000000000000000101"
	acmeCompCompID = "01J00000000000000000000102"
	acmeHostDevID  = "01J00000000000000000000201"
	acmeCompDevID  = "01J00000000000000000000202"
	acmeBotAtlasID = "01J00000000000000000000301"
	globexBotID    = "01J00000000000000000000399"
	secretCompName = "acme-secret-companion-name"
	testSigningKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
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

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, key string) (string, error) {
	if v, ok := m[key]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (m mapSecrets) Put(_ context.Context, key, value string) error {
	m[key] = value
	return nil
}

func (m mapSecrets) Delete(_ context.Context, key string) error {
	delete(m, key)
	return nil
}

type staticBoxResolver struct {
	mu    sync.RWMutex
	boxes map[string]ports.Box
}

func newStaticBoxResolver() *staticBoxResolver {
	return &staticBoxResolver{boxes: make(map[string]ports.Box)}
}

func (r *staticBoxResolver) Set(computerID string, box ports.Box) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.boxes[computerID] = box
}

func (r *staticBoxResolver) ResolveBox(_ context.Context, comp computers.Computer) (ports.Box, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	b, ok := r.boxes[comp.ID]
	if !ok || b == nil {
		return nil, computerctl.ErrCompanionOffline
	}
	return b, nil
}

type testEnv struct {
	store          *corestore.Store
	compStore      *computers.Store
	botStore       *bots.Store
	approvalsStore *approvals.Store
	auditChain     *approvals.AuditChain
	enforcer       *enforcer.Enforcer
	authenticator  *enforcer.JWTAuthenticator
	auditor        *enforcer.MemoryAuditRecorder
	clock          *corefakes.FakeClock
	bus            *corefakes.MemoryBus
	idemRepo       *corefakes.MemoryRepo[httpx.IdempotencyRecord]
	leases         *lifecycle.LeaseManager
	box            *computerfake.Box
	boxes          *staticBoxResolver
	handler        *computerctl.Handler
	server         *httptest.Server
	logBuf         *syncBuffer
	logger         *slog.Logger
	killedPIDs     *sync.Map
}

func setupTestEnv(t *testing.T, customAudit computerctl.AuditWriter) *testEnv {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "computerctl_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	compStore, err := computers.NewStore(store.DB(), computers.DialectSQLite)
	if err != nil {
		t.Fatalf("computers.NewStore: %v", err)
	}

	botStore, err := bots.New(store.DB(), bots.DialectSQLite)
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	appStore, err := approvals.OpenGORM(store.DB())
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	clk := corefakes.NewFakeClock(time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC))
	now := clk.Now()

	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeViewerID, Email: "viewer@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeApproverID, Email: "approver@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := store.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	auditor := enforcer.NewMemoryAuditRecorder()

	enf, err := enforcer.New(enforcer.Config{
		DB:     store.DB(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, grant := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", grant, err)
		}
	}

	// Seed a stopped local host computer AND a running companion computer in acme.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	hostDev := acmeHostDevID
	compDev := acmeCompDevID
	for _, c := range []computers.Computer{
		{
			ID:        acmeHostCompID,
			AccountID: acmeAccountID,
			Name:      "acme-host-stopped",
			Provider:  "docker",
			Size:      "standard",
			State:     "stopped",
			Role:      "host",
			DeviceID:  &hostDev,
			CreatedAt: now,
		},
		{
			ID:        acmeCompCompID,
			AccountID: acmeAccountID,
			Name:      secretCompName,
			Provider:  "fly",
			Size:      "standard",
			State:     "running",
			Role:      "companion",
			DeviceID:  &compDev,
			CreatedAt: now,
		},
	} {
		if err := compStore.Computers().Put(acmeCtx, c); err != nil {
			t.Fatalf("seed computer %s: %v", c.Name, err)
		}
	}

	// Seed bots in acme and globex for bot_id ownership validation.
	compRef := acmeCompCompID
	if err := botStore.Bots().Put(acmeCtx, bots.Bot{
		ID:           acmeBotAtlasID,
		AccountID:    acmeAccountID,
		Name:         "atlas",
		Instructions: "atlas test bot",
		Models:       bots.JSON(`{}`),
		ComputerID:   &compRef,
		Placement:    "cloud",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed acme bot: %v", err)
	}
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if err := botStore.Bots().Put(globexCtx, bots.Bot{
		ID:           globexBotID,
		AccountID:    globexAccountID,
		Name:         "globex-bot",
		Instructions: "globex test bot",
		Models:       bots.JSON(`{}`),
		Placement:    "cloud",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	box := newConfiguredFakeBox(t, clk)
	killedPIDs := &sync.Map{}
	scriptBoxCommands(box, killedPIDs)

	boxes := newStaticBoxResolver()
	boxes.Set(acmeCompCompID, box)

	bus := corefakes.NewMemoryBus(clk)
	idemRepo := corefakes.NewMemoryRepo[httpx.IdempotencyRecord](func(r httpx.IdempotencyRecord) string { return r.Key })
	leases := lifecycle.NewLeaseManager(lifecycle.LeaseConfig{
		Clock:  clk,
		Logger: logger,
	})

	auditWriter := customAudit
	if auditWriter == nil {
		auditWriter = computerctl.NewAuditChainWriter(appStore.AuditChain())
	}

	handler := computerctl.NewHandler(computerctl.Config{
		Computers:       compStore.Computers(),
		Bots:            botStore.Bots(),
		Boxes:           boxes,
		Leases:          leases,
		Enforcer:        enf,
		RefusalEnforcer: enf,
		AuthzAuditor:    auditor,
		Audit:           auditWriter,
		Idempotency:     idemRepo,
		Bus:             bus,
		Clock:           clk,
		Logger:          logger,
	})

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKey,
		Env:        "local",
		Store:      store,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Authenticator: authn,
		Enforcer:      enf,
		Auditor:       auditor,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(mw.Handler)
	gen.HandlerFromMux(computerctl.WrapServer(nil, handler), r)

	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	return &testEnv{
		store:          store,
		compStore:      compStore,
		botStore:       botStore,
		approvalsStore: appStore,
		auditChain:     appStore.AuditChain(),
		enforcer:       enf,
		authenticator:  authn,
		auditor:        auditor,
		clock:          clk,
		bus:            bus,
		idemRepo:       idemRepo,
		leases:         leases,
		box:            box,
		boxes:          boxes,
		handler:        handler,
		server:         srv,
		logBuf:         logBuf,
		logger:         logger,
		killedPIDs:     killedPIDs,
	}
}

func newConfiguredFakeBox(t *testing.T, clk ports.Clock) *computerfake.Box {
	t.Helper()
	box := computerfake.NewBox(computerfake.WithBoxClock(computerfake.NewClock(clk.Now())))
	// Seed initial files inside /home/hugo.
	ctx := context.Background()
	for _, f := range []struct {
		path string
		body string
	}{
		{"/home/hugo/README.txt", "hello from companion\n"},
		{"/home/hugo/notes/todo.txt", "item 1\nitem 2\n"},
		{"/home/hugo/alpha.txt", "alpha"},
		{"/home/hugo/beta.txt", "beta"},
		{"/home/hugo/gamma.txt", "gamma"},
	} {
		if _, err := box.Files().Write(ctx, ports.FileWriteRequest{
			Path:          f.path,
			Data:          []byte(f.body),
			CreateParents: true,
			Mode:          0o644,
		}); err != nil {
			t.Fatalf("seed fake box file %s: %v", f.path, err)
		}
	}
	return box
}

func scriptBoxCommands(box *computerfake.Box, _ *sync.Map) {
	// Script /bin/sh -c whoami for interactive terminal AC-1.
	box.ScriptExec(
		func(req ports.ExecRequest) bool {
			return len(req.Argv) >= 3 && req.Argv[0] == "/bin/sh" && req.Argv[1] == "-c" && strings.TrimSpace(req.Argv[2]) == "whoami"
		},
		computerfake.ScriptedExec{
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("hugo\n")}},
			ExitCode: 0,
		},
	)

	// Script /bin/sh -c "echo SUPER_SECRET..." to verify zero terminal I/O logging.
	box.ScriptExec(
		func(req ports.ExecRequest) bool {
			return len(req.Argv) >= 3 && req.Argv[0] == "/bin/sh" && req.Argv[1] == "-c" && strings.HasPrefix(strings.TrimSpace(req.Argv[2]), "echo ")
		},
		computerfake.ScriptedExec{
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStdout, Data: []byte("SUPER_SECRET_TERMINAL_INPUT_DO_NOT_LOG_987654\n")}},
			ExitCode: 0,
		},
	)

	// Script ps output including a process with embedded secret credentials so scrubbing is verified.
	box.ScriptExec(
		func(req ports.ExecRequest) bool {
			return len(req.Argv) > 0 && req.Argv[0] == "ps"
		},
		computerfake.ScriptedExec{
			Chunks: []ports.ExecChunk{{
				Stream: ports.ExecStreamStdout,
				Data: []byte(strings.Join([]string{
					"  101     1 hugo     S     0.5  12040 /usr/local/bin/hugo-boxd --port 7718",
					"  202   101 hugo     S     2.1  84200 /usr/bin/chrome --profile=/home/hugo/.chrome",
					"  303   101 hugo     R     1.0   9400 curl -H Authorization: Bearer sk-live-supersecret1234567890 --api_key=ghp_1234567890abcdef1234567890abcdef https://example.com",
					"  404   101 hugo     S     0.1   4096 sleep 600",
				}, "\n") + "\n"),
			}},
			ExitCode: 0,
		},
	)

	// Script kill -s <SIG> 999999 (missing PID).
	box.ScriptExec(
		func(req ports.ExecRequest) bool {
			return len(req.Argv) == 4 && req.Argv[0] == "kill" && req.Argv[1] == "-s" && req.Argv[3] == "999999"
		},
		computerfake.ScriptedExec{
			Chunks:   []ports.ExecChunk{{Stream: ports.ExecStreamStderr, Data: []byte("kill: (999999) - No such process\n")}},
			ExitCode: 1,
		},
	)

	// Script kill -s <SIG> <PID> (existing PID).
	box.ScriptExec(
		func(req ports.ExecRequest) bool {
			return len(req.Argv) == 4 && req.Argv[0] == "kill" && req.Argv[1] == "-s"
		},
		computerfake.ScriptedExec{
			ExitCode: 0,
		},
	)
}

func mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := dev.RunToken(context.Background(),
		[]string{"--user", email, "--account", accountSlug, "--ttl", "5m"},
		&out,
		&errBuf,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testSigningKey,
		},
	)
	if code != 0 {
		t.Fatalf("dev.RunToken(%s) exit=%d stderr=%s", email, code, errBuf.String())
	}
	return strings.TrimSpace(out.String())
}

func wsURL(httpBase, pathWithQuery string) string {
	return "ws" + strings.TrimPrefix(httpBase, "http") + pathWithQuery
}

func dialWS(t *testing.T, ctx context.Context, url, token string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	hdr := make(http.Header)
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	return websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: hdr})
}

func doJSON(t *testing.T, client *http.Client, method, url, token string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp, raw
}

func listAuditEventsForAccount(t *testing.T, store *corestore.Store, accountID string) []approvals.AuditEvent {
	t.Helper()
	var items []approvals.AuditEvent
	if err := store.DB().Where("account_id = ?", accountID).Order("id ASC").Find(&items).Error; err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	return items
}

func hasKilledPID(box *computerfake.Box, pid, sig string) bool {
	for _, req := range box.ExecHistory() {
		if len(req.Argv) == 4 && req.Argv[0] == "kill" && req.Argv[1] == "-s" && req.Argv[2] == sig && req.Argv[3] == pid {
			return true
		}
	}
	return false
}

// TestAC1_CompanionTerminalWorksWhenHostOffline covers AC-1:
// Given the host is stopped and a companion is running, when owner@acme.test
// opens the terminal through the cloud, then `whoami` returns `hugo`.
func TestAC1_CompanionTerminalWorksWhenHostOffline(t *testing.T) {
	env := setupTestEnv(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// 1. Stopped host returns 503 computer_not_running before WS upgrade.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, hostResp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeHostCompID+"/terminal"), ownerTok)
	if err == nil {
		t.Fatalf("expected stopped host terminal dial to fail, got nil error")
	}
	if hostResp == nil || hostResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("stopped host terminal status = %v, want 503", hostResp)
	}

	// 2. Running companion works over its own tunnel while host is stopped.
	conn, resp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal?cols=100&rows=30"), ownerTok)
	if err != nil {
		t.Fatalf("dial companion terminal failed: %v (resp=%v)", err, resp)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("terminal upgrade status = %d, want 101", resp.StatusCode)
	}

	var started computerctl.TerminalWSMessage
	if err := wsjson.Read(ctx, conn, &started); err != nil {
		t.Fatalf("read started message: %v", err)
	}
	if started.Type != "started" || started.ComputerID != acmeCompCompID || started.Cols != 100 || started.Rows != 30 {
		t.Fatalf("unexpected started message: %+v", started)
	}

	// Verify resize and ping/pong protocol frames.
	if err := wsjson.Write(ctx, conn, computerctl.TerminalWSMessage{Type: "resize", Cols: 120, Rows: 40}); err != nil {
		t.Fatalf("write resize: %v", err)
	}
	var resized computerctl.TerminalWSMessage
	if err := wsjson.Read(ctx, conn, &resized); err != nil {
		t.Fatalf("read resized: %v", err)
	}
	if resized.Type != "resized" || resized.Cols != 120 || resized.Rows != 40 {
		t.Fatalf("unexpected resized message: %+v", resized)
	}
	if err := wsjson.Write(ctx, conn, computerctl.TerminalWSMessage{Type: "ping"}); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	var pong computerctl.TerminalWSMessage
	if err := wsjson.Read(ctx, conn, &pong); err != nil {
		t.Fatalf("read pong: %v", err)
	}
	if pong.Type != "pong" {
		t.Fatalf("expected pong message, got %+v", pong)
	}

	// Send `whoami\n` and assert output is `hugo`.
	secretEchoToken := "SUPER_SECRET_TERMINAL_INPUT_DO_NOT_LOG_987654"
	if err := wsjson.Write(ctx, conn, computerctl.TerminalWSMessage{Type: "input", Data: "whoami\n"}); err != nil {
		t.Fatalf("write whoami: %v", err)
	}
	var out computerctl.TerminalWSMessage
	if err := wsjson.Read(ctx, conn, &out); err != nil {
		t.Fatalf("read whoami output: %v", err)
	}
	if out.Type != "output" || strings.TrimSpace(out.Data) != "hugo" {
		t.Fatalf("whoami output = %+v, want type=output data='hugo'", out)
	}

	// Also exercise a command containing sensitive data to verify zero I/O logging.
	if err := wsjson.Write(ctx, conn, computerctl.TerminalWSMessage{Type: "input", Data: "echo " + secretEchoToken + "\n"}); err != nil {
		t.Fatalf("write echo: %v", err)
	}
	var echoOut computerctl.TerminalWSMessage
	if err := wsjson.Read(ctx, conn, &echoOut); err != nil {
		t.Fatalf("read echo output: %v", err)
	}
	if !strings.Contains(echoOut.Data, secretEchoToken) {
		t.Fatalf("echo output = %q, expected %q", echoOut.Data, secretEchoToken)
	}

	// Clean close triggers pty.session.end audit row.
	if err := wsjson.Write(ctx, conn, computerctl.TerminalWSMessage{Type: "close"}); err != nil {
		t.Fatalf("write close: %v", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")

	// Wait briefly for server handler goroutine to flush pty.session.end.
	deadline := time.Now().Add(3 * time.Second)
	var hasStart, hasEnd bool
	for time.Now().Before(deadline) {
		events := listAuditEventsForAccount(t, env.store, acmeAccountID)
		hasStart, hasEnd = false, false
		for _, ev := range events {
			if ev.Action == "pty.session.start" && ev.Actor == enforcer.SubjectForUser(acmeOwnerID) && ev.Outcome == "allow" {
				hasStart = true
			}
			if ev.Action == "pty.session.end" && ev.Actor == enforcer.SubjectForUser(acmeOwnerID) {
				hasEnd = true
			}
		}
		if hasStart && hasEnd {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !hasStart || !hasEnd {
		t.Fatalf("expected both pty.session.start (%v) and pty.session.end (%v) audit rows", hasStart, hasEnd)
	}

	// Verify hash-chain integrity across audit events.
	if err := env.auditChain.Verify(ports.WithAccount(context.Background(), acmeAccountID), acmeAccountID); err != nil {
		t.Fatalf("auditChain.Verify failed: %v", err)
	}

	// Verify terminal I/O was never written to structured logs.
	if strings.Contains(env.logBuf.String(), secretEchoToken) {
		t.Fatalf("structured logs leaked terminal I/O secret!")
	}
}

// TestAC2_ViewerScreenIsViewOnlyAndDropsInput covers AC-2:
// Given viewer@acme.test opens the screen, when it sends input, then the socket
// answers `forbidden` and the input is dropped.
func TestAC2_ViewerScreenIsViewOnlyAndDropsInput(t *testing.T) {
	env := setupTestEnv(t, nil)
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	approverTok := mintToken(t, "approver@acme.test", "acme")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Approver does NOT have computer:read -> 403 at handshake before upgrade.
	_, appResp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen"), approverTok)
	if err == nil {
		t.Fatalf("expected approver screen dial to fail with 403")
	}
	if appResp == nil || appResp.StatusCode != http.StatusForbidden {
		t.Fatalf("approver screen status = %v, want 403", appResp)
	}

	// Viewer opens the screen (even requesting capability=control -> downgraded to view).
	conn, resp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control&mode=desktop&fps=5"), viewerTok)
	if err != nil {
		t.Fatalf("viewer dial screen failed: %v (resp=%v)", err, resp)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	var ready computerctl.ScreenWSMessage
	if err := wsjson.Read(ctx, conn, &ready); err != nil {
		t.Fatalf("read viewer ready: %v", err)
	}
	if ready.Type != "ready" || ready.Capability != "view" || ready.Fence != 0 || ready.Holder != "" {
		t.Fatalf("viewer ready = %+v, want type=ready capability=view fence=0 holder=''", ready)
	}

	// Companion emits a screen frame -> viewer receives it.
	if err := env.box.EmitFrame(ports.ScreenFrame{
		SessionID: ready.SessionID,
		Seq:       1,
		Format:    "jpeg",
		Width:     1280,
		Height:    800,
		Data:      []byte("fake-jpeg-frame-bytes"),
		At:        env.clock.Now(),
	}); err != nil {
		t.Fatalf("EmitFrame: %v", err)
	}
	var frameMsg computerctl.ScreenWSMessage
	if err := wsjson.Read(ctx, conn, &frameMsg); err != nil {
		t.Fatalf("read viewer frame: %v", err)
	}
	if frameMsg.Type != "frame" || frameMsg.Frame == nil || frameMsg.Frame.Seq != 1 || string(frameMsg.Frame.Data) != "fake-jpeg-frame-bytes" {
		t.Fatalf("unexpected frame message: %+v", frameMsg)
	}

	// Viewer sends keyboard input -> socket answers `forbidden`, input dropped.
	if err := wsjson.Write(ctx, conn, map[string]any{
		"type": "input",
		"kind": "key",
		"key":  "a",
	}); err != nil {
		t.Fatalf("write viewer input: %v", err)
	}
	var errMsg computerctl.ScreenWSMessage
	if err := wsjson.Read(ctx, conn, &errMsg); err != nil {
		t.Fatalf("read forbidden error: %v", err)
	}
	if errMsg.Type != "error" || errMsg.Code != httpx.CodeForbidden {
		t.Fatalf("viewer input reply = %+v, want type=error code=forbidden", errMsg)
	}

	// Viewer attempts takeover -> socket answers `forbidden`, no lease acquired.
	if err := wsjson.Write(ctx, conn, map[string]any{
		"type":   "takeover",
		"holder": enforcer.SubjectForUser(acmeOwnerID), // spoof attempt
	}); err != nil {
		t.Fatalf("write viewer takeover: %v", err)
	}
	var takeoverErr computerctl.ScreenWSMessage
	if err := wsjson.Read(ctx, conn, &takeoverErr); err != nil {
		t.Fatalf("read viewer takeover error: %v", err)
	}
	if takeoverErr.Type != "error" || takeoverErr.Code != httpx.CodeForbidden {
		t.Fatalf("viewer takeover reply = %+v, want type=error code=forbidden", takeoverErr)
	}

	// Assert zero inputs reached the companion box.
	if got := len(env.box.InputHistory()); got != 0 {
		t.Fatalf("viewer input reached companion box: count=%d, want 0", got)
	}

	// Assert refusal audit events were recorded.
	refusals := env.auditor.Events()
	var sawInputRefusal, sawTakeoverRefusal bool
	for _, ev := range refusals {
		if ev.Operation == "openComputerScreen.input" && ev.Status == http.StatusForbidden {
			sawInputRefusal = true
		}
		if ev.Operation == "openComputerScreen.takeover" && ev.Status == http.StatusForbidden {
			sawTakeoverRefusal = true
		}
	}
	if !sawInputRefusal || !sawTakeoverRefusal {
		t.Fatalf("expected input (%v) and takeover (%v) refusal audit events; got %+v", sawInputRefusal, sawTakeoverRefusal, refusals)
	}
}

func loadOpenAPIDoc(t *testing.T) (*openapi3.T, routers.Router) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	specPath := filepath.Join(root, "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}
	return doc, newSpecChiRouter(doc)
}

type specRouteEntry struct {
	pathItem  *openapi3.PathItem
	operation *openapi3.Operation
}

type specChiRouter struct {
	doc       *openapi3.T
	mux       *chi.Mux
	byPattern map[string]specRouteEntry
}

func newSpecChiRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]specRouteEntry)
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for p, pi := range doc.Paths.Map() {
		for m, op := range pi.Operations() {
			method := strings.ToUpper(m)
			mux.Method(method, p, noop)
			byPattern[method+" "+p] = specRouteEntry{pathItem: pi, operation: op}
		}
	}
	return &specChiRouter{doc: doc, mux: mux, byPattern: byPattern}
}

func (r *specChiRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	rctx := chi.NewRouteContext()
	method := strings.ToUpper(req.Method)
	if !r.mux.Match(rctx, method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	pattern := rctx.RoutePattern()
	entry, ok := r.byPattern[method+" "+pattern]
	if !ok {
		return nil, nil, routers.ErrPathNotFound
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		params[k] = rctx.URLParams.Values[i]
	}
	return &routers.Route{
		Spec:      r.doc,
		Path:      pattern,
		PathItem:  entry.pathItem,
		Method:    method,
		Operation: entry.operation,
	}, params, nil
}

func validateAgainstOpenAPI(t *testing.T, router routers.Router, method, rawURL string, reqBody []byte, resp *http.Response, respBody []byte) {
	t.Helper()
	req, err := http.NewRequest(method, rawURL, bytes.NewReader(reqBody))
	if err != nil {
		t.Fatalf("NewRequest for validation: %v", err)
	}
	if len(reqBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	route, pathParams, err := router.FindRoute(req)
	if err != nil {
		t.Fatalf("OpenAPI FindRoute(%s %s): %v", method, rawURL, err)
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}
	if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
		t.Fatalf("OpenAPI ValidateRequest(%s %s): %v", method, rawURL, err)
	}
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 resp.StatusCode,
		Header:                 resp.Header,
		Body:                   io.NopCloser(bytes.NewReader(respBody)),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		t.Fatalf("OpenAPI ValidateResponse(%s %s -> %d): %v\nbody=%s", method, rawURL, resp.StatusCode, err, string(respBody))
	}
}

// TestAC3_OpenAPISyncAndContractResponses covers AC-3:
// Verifies all 8 computerctl operations are `x-status: implemented` in
// api/openapi/hugo.v1.yaml and validates real responses (200, 403, 404, 101)
// against the OpenAPI schema with kin-openapi.
func TestAC3_OpenAPISyncAndContractResponses(t *testing.T) {
	doc, router := loadOpenAPIDoc(t)

	expectedOps := map[string]bool{
		"restartComputerBrowser": false,
		"openComputerScreen":     false,
		"openComputerTerminal":   false,
		"listComputerFiles":      false,
		"readComputerFile":       false,
		"writeComputerFile":      false,
		"listComputerProcesses":  false,
		"killComputerProcess":    false,
	}
	for _, pi := range doc.Paths.Map() {
		for _, op := range pi.Operations() {
			if _, ok := expectedOps[op.OperationID]; ok {
				status, _ := op.Extensions["x-status"].(string)
				if status != "implemented" {
					t.Errorf("operation %s x-status = %q, want implemented", op.OperationID, status)
				}
				expectedOps[op.OperationID] = true
			}
		}
	}
	for opID, found := range expectedOps {
		if !found {
			t.Errorf("operation %s missing from OpenAPI spec", opID)
		}
	}

	env := setupTestEnv(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")

	httpChecks := []struct {
		name     string
		method   string
		path     string
		token    string
		body     any
		wantCode int
	}{
		{
			name:     "restartComputerBrowser_200",
			method:   http.MethodPost,
			path:     "/api/v1/computers/" + acmeCompCompID + "/restart-browser",
			token:    ownerTok,
			body:     map[string]any{"reason": "contract-test"},
			wantCode: http.StatusOK,
		},
		{
			name:     "writeComputerFile_200",
			method:   http.MethodPut,
			path:     "/api/v1/computers/" + acmeCompCompID + "/files/content",
			token:    ownerTok,
			body:     map[string]any{"path": "contract.txt", "content": "ok", "encoding": "utf8"},
			wantCode: http.StatusOK,
		},
		{
			name:     "listComputerFiles_200",
			method:   http.MethodGet,
			path:     "/api/v1/computers/" + acmeCompCompID + "/files?limit=2",
			token:    ownerTok,
			wantCode: http.StatusOK,
		},
		{
			name:     "readComputerFile_200",
			method:   http.MethodGet,
			path:     "/api/v1/computers/" + acmeCompCompID + "/files/content?path=contract.txt",
			token:    ownerTok,
			wantCode: http.StatusOK,
		},
		{
			name:     "listComputerProcesses_200",
			method:   http.MethodGet,
			path:     "/api/v1/computers/" + acmeCompCompID + "/processes?limit=2",
			token:    ownerTok,
			wantCode: http.StatusOK,
		},
		{
			name:     "killComputerProcess_200",
			method:   http.MethodPost,
			path:     "/api/v1/computers/" + acmeCompCompID + "/processes/404/kill",
			token:    ownerTok,
			body:     map[string]any{"signal": "TERM"},
			wantCode: http.StatusOK,
		},
		{
			name:     "viewer_403_problem",
			method:   http.MethodPost,
			path:     "/api/v1/computers/" + acmeCompCompID + "/restart-browser",
			token:    viewerTok,
			body:     map[string]any{"reason": "denied"},
			wantCode: http.StatusForbidden,
		},
		{
			name:     "cross_tenant_404_problem",
			method:   http.MethodGet,
			path:     "/api/v1/computers/" + acmeCompCompID + "/files",
			token:    globexTok,
			wantCode: http.StatusNotFound,
		},
	}

	for _, tc := range httpChecks {
		t.Run(tc.name, func(t *testing.T) {
			var rawReq []byte
			if tc.body != nil {
				rawReq, _ = json.Marshal(tc.body)
			}
			resp, rawResp := doJSON(t, env.server.Client(), tc.method, env.server.URL+tc.path, tc.token, nil, tc.body)
			if resp.StatusCode != tc.wantCode {
				t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, tc.wantCode, string(rawResp))
			}
			validateAgainstOpenAPI(t, router, tc.method, env.server.URL+tc.path, rawReq, resp, rawResp)
		})
	}
}

// TestAC4_OwnerCasbinControlAllowed covers AC-4:
// Given seeded owner@acme.test, when it performs control on computer in org acme,
// then the Casbin enforcer allows it and every response is 2xx (or 101 for WS).
func TestAC4_OwnerCasbinControlAllowed(t *testing.T) {
	env := setupTestEnv(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	base := env.server.URL + "/api/v1/computers/" + acmeCompCompID

	// 1. Restart browser + verify computer.browser_restarted bus event.
	busSub, err := env.bus.Subscribe(context.Background(), string(gen.EventTypeComputerBrowserRestarted))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = busSub.Unsubscribe() }()

	resp, raw := doJSON(t, env.server.Client(), http.MethodPost, base+"/restart-browser", ownerTok, nil, map[string]any{
		"bot_id": acmeBotAtlasID,
		"reason": "owner-restart",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restart-browser status=%d body=%s", resp.StatusCode, string(raw))
	}
	var restartBody gen.ComputerBrowserRestartResponse
	if err := json.Unmarshal(raw, &restartBody); err != nil {
		t.Fatalf("decode restart response: %v", err)
	}
	if !restartBody.Restarted || restartBody.Throttled || restartBody.ComputerId != acmeCompCompID {
		t.Fatalf("unexpected restart body: %+v", restartBody)
	}
	select {
	case msg := <-busSub.Messages():
		var evEnv gen.EventEnvelope
		if err := json.Unmarshal(msg.Payload, &evEnv); err != nil {
			t.Fatalf("decode bus envelope: %v", err)
		}
		if evEnv.Type != string(gen.EventTypeComputerBrowserRestarted) || evEnv.AccountID != acmeAccountID {
			t.Fatalf("unexpected bus envelope: %+v", evEnv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for computer.browser_restarted bus event")
	}

	// 2. Write file (base64 & utf8), read file, list files with cursor pagination + Link header.
	secretFileBody := "TOP_SECRET_FILE_CONTENT_DO_NOT_LOG_12345"
	resp, raw = doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, nil, map[string]any{
		"path":           "subdir/secret.txt",
		"content":        base64.StdEncoding.EncodeToString([]byte(secretFileBody)),
		"encoding":       "base64",
		"create_parents": true,
		"mode":           "0600",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("write file status=%d body=%s", resp.StatusCode, string(raw))
	}
	var writeBody gen.ComputerFileWriteResponse
	if err := json.Unmarshal(raw, &writeBody); err != nil {
		t.Fatalf("decode write response: %v", err)
	}
	if writeBody.BytesWritten != int64(len(secretFileBody)) || writeBody.Path != "subdir/secret.txt" {
		t.Fatalf("unexpected write body: %+v", writeBody)
	}

	// Read back UTF-8 and Base64.
	resp, raw = doJSON(t, env.server.Client(), http.MethodGet, base+"/files/content?path=subdir/secret.txt&encoding=utf8", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read file status=%d body=%s", resp.StatusCode, string(raw))
	}
	var readBody gen.ComputerFileContent
	if err := json.Unmarshal(raw, &readBody); err != nil {
		t.Fatalf("decode read response: %v", err)
	}
	if readBody.Content != secretFileBody || readBody.Encoding != gen.ComputerFileContentEncodingUtf8 {
		t.Fatalf("unexpected read body: %+v", readBody)
	}
	if strings.Contains(env.logBuf.String(), secretFileBody) {
		t.Fatal("structured logs leaked file content!")
	}

	// Paginated file list (limit=2) -> Link header + next_cursor fetches next page.
	resp, raw = doJSON(t, env.server.Client(), http.MethodGet, base+"/files?limit=2", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list files page1 status=%d body=%s", resp.StatusCode, string(raw))
	}
	if !strings.Contains(resp.Header.Get("Link"), `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link rel=next header, got %q", resp.Header.Get("Link"))
	}
	var page1 struct {
		Items      []gen.ComputerFileEntry `json:"items"`
		NextCursor *string                 `json:"next_cursor"`
	}
	if err := json.Unmarshal(raw, &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("unexpected page1: %+v", page1)
	}
	resp2, raw2 := doJSON(t, env.server.Client(), http.MethodGet, base+"/files?limit=2&cursor="+*page1.NextCursor, ownerTok, nil, nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("list files page2 status=%d body=%s", resp2.StatusCode, string(raw2))
	}
	var page2 struct {
		Items []gen.ComputerFileEntry `json:"items"`
	}
	_ = json.Unmarshal(raw2, &page2)
	if len(page2.Items) == 0 || page2.Items[0].Path == page1.Items[0].Path {
		t.Fatalf("page2 did not advance cursor: page1=%+v page2=%+v", page1.Items, page2.Items)
	}

	// 3. List processes + kill process.
	resp, raw = doJSON(t, env.server.Client(), http.MethodGet, base+"/processes", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list processes status=%d body=%s", resp.StatusCode, string(raw))
	}
	var procs struct {
		Items []gen.ComputerProcess `json:"items"`
	}
	if err := json.Unmarshal(raw, &procs); err != nil {
		t.Fatalf("decode processes: %v", err)
	}
	if len(procs.Items) != 4 {
		t.Fatalf("process count = %d, want 4", len(procs.Items))
	}

	resp, raw = doJSON(t, env.server.Client(), http.MethodPost, base+"/processes/404/kill", ownerTok, nil, map[string]any{
		"signal": "KILL",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kill process status=%d body=%s", resp.StatusCode, string(raw))
	}
	var killBody gen.ComputerProcessKillResponse
	_ = json.Unmarshal(raw, &killBody)
	if !killBody.Killed || killBody.Pid != 404 || killBody.Signal != "KILL" {
		t.Fatalf("unexpected kill body: %+v", killBody)
	}
	if !hasKilledPID(env.box, "404", "KILL") {
		t.Fatalf("expected fake box kill 404 KILL in exec history: %+v", env.box.ExecHistory())
	}

	// 4. Owner screen WebSocket in control mode -> input accepted + handback + audit rows.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, wsResp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control"), ownerTok)
	if err != nil {
		t.Fatalf("owner dial screen: %v (resp=%v)", err, wsResp)
	}
	var ready computerctl.ScreenWSMessage
	if err := wsjson.Read(ctx, conn, &ready); err != nil {
		t.Fatalf("read owner ready: %v", err)
	}
	if ready.Type != "ready" || ready.Capability != "control" || ready.Holder != enforcer.SubjectForUser(acmeOwnerID) || ready.Fence == 0 {
		t.Fatalf("unexpected owner screen ready: %+v", ready)
	}
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "input", "kind": "mouse_click", "x": 100, "y": 200}); err != nil {
		t.Fatalf("write owner input: %v", err)
	}
	var ack computerctl.ScreenWSMessage
	if err := wsjson.Read(ctx, conn, &ack); err != nil {
		t.Fatalf("read owner input ack: %v", err)
	}
	if ack.Type != "input_ack" || !ack.Accepted {
		t.Fatalf("unexpected input_ack: %+v", ack)
	}
	if got := len(env.box.InputHistory()); got != 1 {
		t.Fatalf("box.InputHistory len = %d, want 1", got)
	}
	if err := wsjson.Write(ctx, conn, computerctl.ScreenWSMessage{Type: "handback"}); err != nil {
		t.Fatalf("write handback: %v", err)
	}
	var hb computerctl.ScreenWSMessage
	if err := wsjson.Read(ctx, conn, &hb); err != nil {
		t.Fatalf("read handback_ack: %v", err)
	}
	if hb.Type != "handback_ack" || hb.Capability != "view" {
		t.Fatalf("unexpected handback_ack: %+v", hb)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")
}

// TestAC5_Viewer403AndCrossTenantGlobex404 covers AC-5:
// Given seeded viewer@acme.test without `control` on `computer`, all control
// calls return 403 problem+json `forbidden`; and given owner@globex.test
// addressing an acme computer, every endpoint returns 404 problem+json `not_found`
// with no existence leak (omitting target name and caller email from refusal logs/audit).
func TestAC5_Viewer403AndCrossTenantGlobex404(t *testing.T) {
	env := setupTestEnv(t, nil)
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")
	base := env.server.URL + "/api/v1/computers/" + acmeCompCompID

	controlEndpoints := []struct {
		name   string
		method string
		suffix string
		body   any
	}{
		{"restartComputerBrowser", http.MethodPost, "/restart-browser", map[string]any{"reason": "nope"}},
		{"listComputerFiles", http.MethodGet, "/files", nil},
		{"readComputerFile", http.MethodGet, "/files/content?path=README.txt", nil},
		{"writeComputerFile", http.MethodPut, "/files/content", map[string]any{"path": "x.txt", "content": "x"}},
		{"listComputerProcesses", http.MethodGet, "/processes", nil},
		{"killComputerProcess", http.MethodPost, "/processes/404/kill", map[string]any{"signal": "TERM"}},
	}

	// 1. viewer@acme.test receives 403 problem+json `forbidden` on all control endpoints.
	for _, ep := range controlEndpoints {
		t.Run("viewer_403_"+ep.name, func(t *testing.T) {
			resp, raw := doJSON(t, env.server.Client(), ep.method, base+ep.suffix, viewerTok, nil, ep.body)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", resp.StatusCode, string(raw))
			}
			if !strings.HasPrefix(resp.Header.Get("Content-Type"), httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type = %q, want %s", resp.Header.Get("Content-Type"), httpx.ContentTypeProblemJSON)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(raw, &prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if prob.Code != httpx.CodeForbidden {
				t.Fatalf("problem.Code = %q, want %q", prob.Code, httpx.CodeForbidden)
			}
		})
	}

	// Viewer terminal WS -> 403 problem+json `forbidden`.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, termResp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal"), viewerTok)
	if err == nil || termResp == nil || termResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer terminal WS expected 403, got resp=%v err=%v", termResp, err)
	}

	// 2. owner@globex.test addressing acme's computer receives 404 problem+json `not_found` across ALL 8 endpoints.
	for _, ep := range controlEndpoints {
		t.Run("globex_404_"+ep.name, func(t *testing.T) {
			resp, raw := doJSON(t, env.server.Client(), ep.method, base+ep.suffix, globexTok, nil, ep.body)
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want 404; body=%s", resp.StatusCode, string(raw))
			}
			if !strings.HasPrefix(resp.Header.Get("Content-Type"), httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type = %q, want %s", resp.Header.Get("Content-Type"), httpx.ContentTypeProblemJSON)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(raw, &prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if prob.Code != httpx.CodeNotFound {
				t.Fatalf("problem.Code = %q, want %q", prob.Code, httpx.CodeNotFound)
			}
			if strings.Contains(string(raw), secretCompName) || strings.Contains(string(raw), "owner@globex.test") {
				t.Fatalf("404 body leaked target name or email: %s", string(raw))
			}
		})
	}

	for _, wsPath := range []string{"/screen", "/terminal"} {
		_, wsResp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+wsPath), globexTok)
		if err == nil || wsResp == nil || wsResp.StatusCode != http.StatusNotFound {
			t.Fatalf("globex %s expected 404, got resp=%v err=%v", wsPath, wsResp, err)
		}
	}

	// Verify refusal logs and audit events never leak target computer name or caller email.
	logs := env.logBuf.String()
	if strings.Contains(logs, secretCompName) {
		t.Fatalf("refusal logs leaked cross-tenant target computer name")
	}
	if strings.Contains(logs, "owner@globex.test") || strings.Contains(logs, "viewer@acme.test") {
		t.Fatalf("refusal logs leaked caller email")
	}
}

// TestAC6_VerifyRestartBrowserThroughWiredCloudApp covers AC-6:
// Mints a token with `hugo dev token --user owner@acme.test` and calls
// `POST /api/v1/computers/{computerId}/restart-browser` against a fully wired
// hugo-cloud API App (`fleet.WireApp` + `authzload.WireApp` + `enforcer.WireApp`
// + `computerctl.WireApp`); expects the documented 2xx body (OpenAPI-validated)
// and confirms the persisted hash-chained audit row, published bus event, and
// Idempotency-Key deduplication.
func TestAC6_VerifyRestartBrowserThroughWiredCloudApp(t *testing.T) {
	ctx := context.Background()
	_, router := loadOpenAPIDoc(t)

	// Setup real SQLite DB migrated with full schema + seeded accounts/users/policy/computer.
	env := setupTestEnv(t, nil)
	token := mintToken(t, "owner@acme.test", "acme")

	bus := corefakes.NewMemoryBus(env.clock)
	busSub, err := bus.Subscribe(ctx, string(gen.EventTypeComputerBrowserRestarted))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = busSub.Unsubscribe() }()

	var restartCalls atomic.Int32
	box := newConfiguredFakeBox(t, env.clock)
	wrappedBox := &countingRestartBox{Box: box, restarts: &restartCalls}
	boxes := newStaticBoxResolver()
	boxes.Set(acmeCompCompID, wrappedBox)

	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(mapSecrets{"env:SESSION_SIGNING_KEY": testSigningKey}),
		app.WithClock(env.clock),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Bus = bus
				a.Repos.Register("core.store", env.store)
				a.Repos.Register("computers.store", env.compStore)
				a.Repos.Register("bots.store", env.botStore)
				a.Repos.Register("computerctl.boxes", boxes)
				a.Repos.Idempotency = corefakes.NewMemoryRepo[httpx.IdempotencyRecord](func(r httpx.IdempotencyRecord) string { return r.Key })
			},
			authzload.WireApp,
			enforcer.WireApp,
			computerctl.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	// Verify prior authzenforcer /api/v1/me handler is preserved alongside computerctl.WireApp.
	meResp, meRaw := doJSON(t, srv.Client(), http.MethodGet, srv.URL+"/api/v1/me", token, nil, nil)
	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/me status=%d body=%s", meResp.StatusCode, string(meRaw))
	}

	// Call POST /api/v1/computers/{computerId}/restart-browser with Idempotency-Key.
	reqPath := "/api/v1/computers/" + acmeCompCompID + "/restart-browser"
	reqPayload := map[string]any{"bot_id": acmeBotAtlasID, "reason": "ac6-verify"}
	reqBytes, _ := json.Marshal(reqPayload)
	headers := map[string]string{"Idempotency-Key": "verify-restart-browser-001"}

	resp, raw := doJSON(t, srv.Client(), http.MethodPost, srv.URL+reqPath, token, headers, reqPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST restart-browser status=%d body=%s", resp.StatusCode, string(raw))
	}
	validateAgainstOpenAPI(t, router, http.MethodPost, srv.URL+reqPath, reqBytes, resp, raw)

	var body gen.ComputerBrowserRestartResponse
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode restart-browser response: %v", err)
	}
	if !body.Restarted || body.Throttled || body.ComputerId != acmeCompCompID {
		t.Fatalf("unexpected restart-browser body: %+v", body)
	}
	if restartCalls.Load() != 1 {
		t.Fatalf("restart calls = %d, want 1", restartCalls.Load())
	}

	// Confirm side effect 1: persisted hash-chained audit row in audit_events.
	events := listAuditEventsForAccount(t, env.store, acmeAccountID)
	var foundAudit bool
	for _, ev := range events {
		if ev.Action == "computer.browser.restart" && ev.Actor == enforcer.SubjectForUser(acmeOwnerID) && ev.Outcome == "allow" {
			foundAudit = true
			break
		}
	}
	if !foundAudit {
		t.Fatalf("expected computer.browser.restart audit row in audit_events; got %+v", events)
	}
	if err := env.auditChain.Verify(ports.WithAccount(ctx, acmeAccountID), acmeAccountID); err != nil {
		t.Fatalf("auditChain.Verify failed: %v", err)
	}

	// Confirm side effect 2: computer.browser_restarted event published on ports.Bus.
	select {
	case msg := <-busSub.Messages():
		var evEnv gen.EventEnvelope
		if err := json.Unmarshal(msg.Payload, &evEnv); err != nil {
			t.Fatalf("decode bus event: %v", err)
		}
		if evEnv.Type != string(gen.EventTypeComputerBrowserRestarted) || evEnv.DeviceID != acmeCompDevID {
			t.Fatalf("unexpected bus event: %+v", evEnv)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected computer.browser_restarted event on bus")
	}

	// Confirm Idempotency-Key replay returns identical response without restarting browser a second time.
	resp2, raw2 := doJSON(t, srv.Client(), http.MethodPost, srv.URL+reqPath, token, headers, reqPayload)
	if resp2.StatusCode != http.StatusOK || string(raw2) != string(raw) {
		t.Fatalf("idempotency replay mismatch: status=%d body=%s want=%s", resp2.StatusCode, string(raw2), string(raw))
	}
	if restartCalls.Load() != 1 {
		t.Fatalf("idempotency replay re-executed restart: calls=%d, want 1", restartCalls.Load())
	}
}

type countingRestartBox struct {
	ports.Box
	restarts *atomic.Int32
}

func (b *countingRestartBox) Browser() ports.BoxBrowser {
	return &countingRestartBrowser{BoxBrowser: b.Box.Browser(), restarts: b.restarts}
}

type countingRestartBrowser struct {
	ports.BoxBrowser
	restarts *atomic.Int32
}

func (b *countingRestartBrowser) Restart(ctx context.Context, req ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	b.restarts.Add(1)
	return b.BoxBrowser.Restart(ctx, req)
}

type staticAuthenticator struct {
	principal enforcer.Principal
}

func (a staticAuthenticator) Authenticate(_ context.Context, _ *http.Request) (enforcer.Principal, error) {
	return a.principal, nil
}

type failingAuditWriter struct{}

func (failingAuditWriter) AppendAudit(_ context.Context, _ computerctl.AuditEvent) (string, error) {
	return "", errors.New("simulated audit chain outage")
}

// TestAC7_SecurityHumanOnlyTakeoverFilesProcessesAudit covers AC-7 and core
// security invariants: human-only takeover/control enforcement (rejecting bots,
// API keys, devices, services, untrusted callers, and ignoring spoofed holder/actor),
// path escape confinement, PID 1 protection, process command secret scrubbing,
// fail-closed audit writes, idempotency conflict (409), and ForwarderBoxResolver
// routing directly to companion DeviceID when the host is offline.
func TestAC7_SecurityHumanOnlyTakeoverFilesProcessesAudit(t *testing.T) {
	t.Run("non_human_principals_rejected_from_screen_control_and_takeover", func(t *testing.T) {
		env := setupTestEnv(t, nil)

		cases := []struct {
			name      string
			principal enforcer.Principal
		}{
			{
				name: "bot_subject",
				principal: enforcer.Principal{
					Subject:    "bot:" + acmeBotAtlasID,
					AccountID:  acmeAccountID,
					AuthMethod: "session",
				},
			},
			{
				name: "api_key_auth_method",
				principal: enforcer.Principal{
					Subject:    enforcer.SubjectForUser(acmeOwnerID),
					UserID:     acmeOwnerID,
					AccountID:  acmeAccountID,
					AuthMethod: "api_key",
				},
			},
			{
				name: "device_token_auth_method",
				principal: enforcer.Principal{
					Subject:    "device:" + acmeCompDevID,
					AccountID:  acmeAccountID,
					AuthMethod: "device_token",
				},
			},
			{
				name: "service_principal",
				principal: enforcer.Principal{
					Subject:    "service:scheduler",
					AccountID:  acmeAccountID,
					AuthMethod: "service",
				},
			},
			{
				name: "untrusted_auth_method",
				principal: enforcer.Principal{
					Subject:    enforcer.SubjectForUser(acmeOwnerID),
					UserID:     acmeOwnerID,
					AccountID:  acmeAccountID,
					AuthMethod: "untrusted_webhook",
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				// Grant the principal role:owner in Casbin to prove human-session
				// validation still blocks non-human/API-key takeover even when Casbin allows!
				if tc.principal.Subject != enforcer.SubjectForUser(acmeOwnerID) {
					_, _ = env.enforcer.AddGroupingPolicy(context.Background(), tc.principal.Subject, "role:owner", tc.principal.Domain())
				}

				mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
					Authenticator: staticAuthenticator{principal: tc.principal},
					Enforcer:      env.enforcer,
					Auditor:       env.auditor,
					Logger:        env.logger,
				})
				if err != nil {
					t.Fatalf("enforcer.NewMiddleware: %v", err)
				}
				r := chi.NewRouter()
				r.Use(mw.Handler)
				gen.HandlerFromMux(computerctl.WrapServer(nil, env.handler), r)
				srv := httptest.NewServer(r)
				defer srv.Close()

				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()

				conn, _, err := dialWS(t, ctx, wsURL(srv.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=control"), "")
				if err != nil {
					t.Fatalf("dial screen: %v", err)
				}
				defer conn.Close(websocket.StatusNormalClosure, "done")

				var ready computerctl.ScreenWSMessage
				if err := wsjson.Read(ctx, conn, &ready); err != nil {
					t.Fatalf("read ready: %v", err)
				}
				if ready.Type != "ready" || ready.Capability != "view" || ready.Fence != 0 || ready.Holder != "" {
					t.Fatalf("%s unexpectedly got control capability: %+v", tc.name, ready)
				}

				// Both input and takeover must be answered `forbidden` and dropped.
				_ = wsjson.Write(ctx, conn, map[string]any{"type": "input", "kind": "key", "key": "Enter"})
				var inErr computerctl.ScreenWSMessage
				if err := wsjson.Read(ctx, conn, &inErr); err != nil {
					t.Fatalf("read input error: %v", err)
				}
				if inErr.Type != "error" || inErr.Code != httpx.CodeForbidden {
					t.Fatalf("%s input reply = %+v, want error/forbidden", tc.name, inErr)
				}

				_ = wsjson.Write(ctx, conn, map[string]any{
					"type":   "takeover",
					"holder": enforcer.SubjectForUser(acmeOwnerID),
				})
				var tkErr computerctl.ScreenWSMessage
				if err := wsjson.Read(ctx, conn, &tkErr); err != nil {
					t.Fatalf("read takeover error: %v", err)
				}
				if tkErr.Type != "error" || tkErr.Code != httpx.CodeForbidden {
					t.Fatalf("%s takeover reply = %+v, want error/forbidden", tc.name, tkErr)
				}
				if got := len(env.box.InputHistory()); got != 0 {
					t.Fatalf("%s caused %d box inputs, want 0", tc.name, got)
				}
			})
		}
	})

	t.Run("human_takeover_ignores_client_spoofed_holder", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Start in view mode, then escalate via takeover passing a spoofed holder.
		conn, _, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/screen?capability=view"), ownerTok)
		if err != nil {
			t.Fatalf("dial screen: %v", err)
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")

		var ready computerctl.ScreenWSMessage
		if err := wsjson.Read(ctx, conn, &ready); err != nil {
			t.Fatalf("read ready: %v", err)
		}
		if ready.Type != "ready" || ready.Capability != "view" {
			t.Fatalf("unexpected initial view ready: %+v", ready)
		}

		if err := wsjson.Write(ctx, conn, map[string]any{
			"type":   "takeover",
			"holder": "user:spoofed-impersonator",
		}); err != nil {
			t.Fatalf("write takeover: %v", err)
		}
		var ack computerctl.ScreenWSMessage
		if err := wsjson.Read(ctx, conn, &ack); err != nil {
			t.Fatalf("read takeover_ack: %v", err)
		}
		if ack.Type != "takeover_ack" || ack.Holder != enforcer.SubjectForUser(acmeOwnerID) {
			t.Fatalf("takeover holder = %q, want strictly authenticated %q", ack.Holder, enforcer.SubjectForUser(acmeOwnerID))
		}
	})

	t.Run("path_escape_pid1_signal_scrubbing_and_idempotency_conflict", func(t *testing.T) {
		env := setupTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		base := env.server.URL + "/api/v1/computers/" + acmeCompCompID

		// Path traversal attempts -> 400 path_escape.
		for _, badPath := range []string{"../etc/passwd", "/etc/passwd", "notes/../../etc/shadow"} {
			resp, raw := doJSON(t, env.server.Client(), http.MethodGet, base+"/files/content?path="+badPath, ownerTok, nil, nil)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("path %q read status=%d want 400; body=%s", badPath, resp.StatusCode, string(raw))
			}
			var prob httpx.Problem
			_ = json.Unmarshal(raw, &prob)
			if prob.Code != httpx.CodePathEscape {
				t.Fatalf("path %q problem.Code = %q, want %q", badPath, prob.Code, httpx.CodePathEscape)
			}

			respW, rawW := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, nil, map[string]any{
				"path":    badPath,
				"content": "pwn",
			})
			if respW.StatusCode != http.StatusBadRequest {
				t.Fatalf("path %q write status=%d want 400; body=%s", badPath, respW.StatusCode, string(rawW))
			}
		}

		// PID 1 and invalid signal -> 422 validation_failed; non-positive PID -> 400 invalid_request.
		for _, tc := range []struct {
			pid        string
			signal     string
			wantStatus int
		}{
			{"1", "KILL", http.StatusUnprocessableEntity},
			{"0", "TERM", http.StatusBadRequest},
			{"-5", "TERM", http.StatusBadRequest},
			{"404", "USR1", http.StatusUnprocessableEntity},
		} {
			resp, raw := doJSON(t, env.server.Client(), http.MethodPost, base+"/processes/"+tc.pid+"/kill", ownerTok, nil, map[string]any{
				"signal": tc.signal,
			})
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("kill pid=%s sig=%s status=%d want %d; body=%s", tc.pid, tc.signal, resp.StatusCode, tc.wantStatus, string(raw))
			}
		}

		// Process list scrubs embedded secrets from command lines.
		resp, raw := doJSON(t, env.server.Client(), http.MethodGet, base+"/processes", ownerTok, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list processes status=%d", resp.StatusCode)
		}
		if strings.Contains(string(raw), "sk-live-supersecret") || strings.Contains(string(raw), "ghp_1234567890") {
			t.Fatalf("process list leaked secret credentials in command line: %s", string(raw))
		}
		if !strings.Contains(string(raw), "[REDACTED]") {
			t.Fatalf("expected scrubbed [REDACTED] token in process list: %s", string(raw))
		}

		// Idempotency-Key reused with different payload -> 409 idempotency_key_reuse.
		hdr := map[string]string{"Idempotency-Key": "idem-conflict-key"}
		resp1, _ := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, hdr, map[string]any{
			"path": "idem.txt", "content": "first",
		})
		if resp1.StatusCode != http.StatusOK {
			t.Fatalf("first idem write status=%d", resp1.StatusCode)
		}
		resp2, raw2 := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, hdr, map[string]any{
			"path": "idem.txt", "content": "different-body",
		})
		if resp2.StatusCode != http.StatusConflict {
			t.Fatalf("conflicting idem write status=%d want 409; body=%s", resp2.StatusCode, string(raw2))
		}
		var prob httpx.Problem
		_ = json.Unmarshal(raw2, &prob)
		if prob.Code != httpx.CodeIdempotencyKeyReuse {
			t.Fatalf("conflict code = %q, want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
		}
	})

	t.Run("fail_closed_audit_blocks_side_effects", func(t *testing.T) {
		env := setupTestEnv(t, failingAuditWriter{})
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		base := env.server.URL + "/api/v1/computers/" + acmeCompCompID

		// Write file fails closed with 503 and does NOT write to the box.
		resp, _ := doJSON(t, env.server.Client(), http.MethodPut, base+"/files/content", ownerTok, nil, map[string]any{
			"path": "should-not-exist.txt", "content": "blocked",
		})
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("fail-closed write status = %d, want 503", resp.StatusCode)
		}
		if _, err := env.box.Files().Read(context.Background(), ports.FileReadRequest{Path: "/home/hugo/should-not-exist.txt"}); err == nil {
			t.Fatal("fail-closed write unexpectedly wrote file to companion box")
		}

		// Kill process fails closed with 503 and does NOT signal the process.
		resp, _ = doJSON(t, env.server.Client(), http.MethodPost, base+"/processes/404/kill", ownerTok, nil, map[string]any{
			"signal": "TERM",
		})
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("fail-closed kill status = %d, want 503", resp.StatusCode)
		}
		if hasKilledPID(env.box, "404", "TERM") {
			t.Fatal("fail-closed kill unexpectedly signaled process")
		}

		// Restart browser fails closed with 503.
		resp, _ = doJSON(t, env.server.Client(), http.MethodPost, base+"/restart-browser", ownerTok, nil, map[string]any{"reason": "fail-closed"})
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("fail-closed restart status = %d, want 503", resp.StatusCode)
		}

		// Terminal fails closed before upgrade with 503.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, tResp, err := dialWS(t, ctx, wsURL(env.server.URL, "/api/v1/computers/"+acmeCompCompID+"/terminal"), ownerTok)
		if err == nil || tResp == nil || tResp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("fail-closed terminal expected 503, got resp=%v err=%v", tResp, err)
		}
	})

	t.Run("forwarder_box_resolver_reaches_companion_device_when_host_offline", func(t *testing.T) {
		fwd := corefakes.NewFakeForwarder()
		// Host device is NOT registered (offline); ONLY companion device is registered.
		fwd.RegisterDevice(acmeCompDevID, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/box/browser/restart":
				_, _ = w.Write([]byte(`{"ok":true}`))
			case "/box/files/list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"entries": []map[string]any{{"path": "/home/hugo/hello.txt", "name": "hello.txt", "size": 5}},
				})
			case "/box/exec":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"result": map[string]any{"exit_code": 0},
					"chunks": []map[string]any{{
						"stream": "stdout",
						"data":   base64.StdEncoding.EncodeToString([]byte("hugo\n")),
					}},
				})
			default:
				http.NotFound(w, r)
			}
		}))

		resolver := computerctl.NewForwarderBoxResolver(fwd)
		compDev := acmeCompDevID
		hostDev := acmeHostDevID

		compBox, err := resolver.ResolveBox(context.Background(), computers.Computer{
			ID: acmeCompCompID, State: "running", DeviceID: &compDev,
		})
		if err != nil {
			t.Fatalf("Resolve companion: %v", err)
		}
		if _, err := compBox.Browser().Restart(context.Background(), ports.BrowserRestartRequest{}); err != nil {
			t.Fatalf("tunnelBox Browser.Restart: %v", err)
		}
		listRes, err := compBox.Files().List(context.Background(), ports.FileListRequest{Path: "/home/hugo"})
		if err != nil || listRes == nil || len(listRes.Entries) != 1 || listRes.Entries[0].Name != "hello.txt" {
			t.Fatalf("tunnelBox Files.List: res=%+v err=%v", listRes, err)
		}
		outCh := make(chan ports.ExecChunk, 4)
		res, err := compBox.Exec(context.Background(), ports.ExecRequest{Argv: []string{"whoami"}}, outCh)
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("tunnelBox Exec: res=%+v err=%v", res, err)
		}
		var stdout bytes.Buffer
		for ch := range outCh {
			stdout.Write(ch.Data)
		}
		if strings.TrimSpace(stdout.String()) != "hugo" {
			t.Fatalf("tunnelBox whoami = %q, want hugo", stdout.String())
		}

		// Verify offline host device fails cleanly with ports.ErrBotOffline.
		hostBox, err := resolver.ResolveBox(context.Background(), computers.Computer{
			ID: acmeHostCompID, State: "running", DeviceID: &hostDev,
		})
		if err != nil {
			t.Fatalf("Resolve host tunnel box: %v", err)
		}
		if _, err := hostBox.Browser().Restart(context.Background(), ports.BrowserRestartRequest{}); !errors.Is(err, ports.ErrBotOffline) {
			t.Fatalf("offline host restart err = %v, want ports.ErrBotOffline", err)
		}

		// Verify all successful forwarded calls targeted ONLY acmeCompDevID.
		recorded := fwd.Recorded()
		if len(recorded) != 3 {
			t.Fatalf("recorded forwarded calls = %d, want 3", len(recorded))
		}
		for _, call := range recorded {
			if call.DeviceID != acmeCompDevID {
				t.Fatalf("forwarded call hit wrong device %q, want %q", call.DeviceID, acmeCompDevID)
			}
		}
	})
}
