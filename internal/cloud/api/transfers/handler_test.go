// Ticket: CAP-TASK-TRANSFER-ATTACH-02
package transfers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	transfersapi "github.com/hugo-ai/hugo/internal/cloud/api/transfers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	xferstore "github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/internal/transfer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J0000000000000000000GLOB"
	botAtlas   = "01J0SEED0000000000000B0T01"
	convAcme1  = "01J0SEED000000000000C0NV01"
	convAcme2  = "01J0SEED000000000000C0NV02"
	runAcme1   = "01J0SEED000000000000RVN001"
	runAcme2   = "01J0SEED000000000000RVN002"
	devHost    = "01J0SEED000000000000DEV001"
	devComp    = "01J0SEED000000000000DEV002"
)

type stubClock struct{ now time.Time }

func (c *stubClock) Now() time.Time                         { return c.now }
func (c *stubClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type stubLiveness struct {
	mu     sync.Mutex
	online map[string]bool
}

func (l *stubLiveness) IsDeviceOnline(_ context.Context, d xferstore.DeviceInfo) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.online[d.ID]
}

type stubRefusalAuditor struct {
	mu     sync.Mutex
	events []enforcer.RefusalAuditEvent
}

func (a *stubRefusalAuditor) RecordAuthzRefusal(_ context.Context, ev enforcer.RefusalAuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, ev)
	return nil
}

func doReq(t *testing.T, mux http.Handler, method, target string, body any, principal *enforcer.Principal, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if principal != nil {
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), *principal))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestAC1_AC2_AC3_AC4_TransfersHTTPAll5OpsAuthzCrossTenantOfflineAndCancel(t *testing.T) {
	ctx := context.Background()
	clk := &stubClock{now: time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)}
	dbPath := filepath.Join(t.TempDir(), "xfer_api.sqlite")
	mr, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := mr.Up(ctx); err != nil {
		_ = mr.Close()
		t.Fatalf("migrate Up: %v", err)
	}
	_ = mr.Close()

	coreStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreStore.Close() })
	if err := coreStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := coreStore.DB().DB()
	if err != nil {
		t.Fatalf("sqlDB: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}

	now := clk.Now().UTC()
	for _, a := range []corestore.Account{
		{ID: acctAcme, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: acctGlobex, Name: "Globex", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := coreStore.Accounts().Put(ctx, a); err != nil {
			t.Fatalf("seed account: %v", err)
		}
	}
	if _, err := authzload.NewLoader(coreStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault policy: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{DB: coreStore.DB(), Clock: clk})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, g := range [][3]string{
		{enforcer.SubjectForUser("owner_acme"), "role:owner", enforcer.DomainForAccount(acctAcme)},
		{enforcer.SubjectForUser("viewer_acme"), "role:viewer", enforcer.DomainForAccount(acctAcme)},
		{enforcer.SubjectForUser("owner_globex"), "role:owner", enforcer.DomainForAccount(acctGlobex)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy: %v", err)
		}
	}

	st, err := xferstore.New(coreStore.DB(), clk)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if err := st.EnsureSQLiteSchema(ctx); err != nil {
		t.Fatalf("EnsureSQLiteSchema: %v", err)
	}

	for _, q := range []string{
		`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES ('` + botAtlas + `', '` + acctAcme + `', 'atlas', 'be helpful', '{}', 'local', 'ask', 1, 1, '2026-12-12T10:00:00Z')`,
		`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at)
		 VALUES ('` + convAcme1 + `', '` + acctAcme + `', '` + botAtlas + `', 'direct', 'Task 1', '2026-12-12T10:00:00Z')`,
		`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at)
		 VALUES ('` + convAcme2 + `', '` + acctAcme + `', '` + botAtlas + `', 'direct', 'Task 2', '2026-12-12T10:01:00Z')`,
		`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
		 VALUES ('` + runAcme1 + `', '` + acctAcme + `', '` + botAtlas + `', '` + convAcme1 + `', 'user', 'waiting_user', 41, '2026-12-12T13:00:00Z')`,
		`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
		 VALUES ('` + runAcme2 + `', '` + acctAcme + `', '` + botAtlas + `', '` + convAcme2 + `', 'user', 'running', 41, '2026-12-12T13:05:00Z')`,
		`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at)
		 VALUES ('` + devHost + `', '` + acctAcme + `', 'acme-host-01', 'desktop', X'01020304', '2026-12-12T13:59:30Z', NULL, '2026-01-01T00:00:00Z')`,
		`INSERT INTO devices (id, account_id, name, kind, public_key, last_seen_at, revoked_at, created_at)
		 VALUES ('` + devComp + `', '` + acctAcme + `', 'acme-companion-01', 'companion', X'05060708', '2026-12-12T13:59:45Z', NULL, '2026-01-01T00:05:00Z')`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatalf("seed sql %s: %v", q, err)
		}
	}

	liveness := &stubLiveness{online: map[string]bool{devHost: true, devComp: true}}
	auditor := &stubRefusalAuditor{}
	svc, err := transfer.NewService(transfer.Config{
		Store:    st,
		Blobs:    fakes.NewMemoryBlobs(clk),
		Bus:      fakes.NewMemoryBus(clk),
		Liveness: liveness,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	h, err := transfersapi.NewHandler(transfersapi.Config{
		Service:  svc,
		Enforcer: enf,
		Auditor:  auditor,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	mux := chi.NewRouter()
	gen.HandlerFromMux(transfersapi.WrapServer(gen.Unimplemented{}, h), mux)

	owner := &enforcer.Principal{Subject: enforcer.SubjectForUser("owner_acme"), AccountID: acctAcme}
	viewer := &enforcer.Principal{Subject: enforcer.SubjectForUser("viewer_acme"), AccountID: acctAcme}
	globex := &enforcer.Principal{Subject: enforcer.SubjectForUser("owner_globex"), AccountID: acctGlobex}

	// 1. Unauthenticated -> 401.
	if rec := doReq(t, mux, http.MethodGet, "/api/v1/runs/"+runAcme1+"/transfers", nil, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET = %d, want 401", rec.Code)
	}

	// 2. Viewer without run:transfer -> 403 + refusal audit recorded.
	rec := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "checkpoint",
	}, viewer, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer POST transfer = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if len(auditor.events) != 1 || auditor.events[0].Act != "transfer" {
		t.Errorf("refusal auditor events = %+v, want 1 run:transfer refusal", auditor.events)
	}

	// 3. Invalid mode -> 422 with pointer /mode.
	rec = doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "bogus",
	}, owner, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad mode = %d, want 422: %s", rec.Code, rec.Body.String())
	}
	var prob gen.Problem
	_ = json.Unmarshal(rec.Body.Bytes(), &prob)
	if prob.Pointer == nil || *prob.Pointer != "/mode" {
		t.Errorf("problem pointer = %v, want /mode", prob.Pointer)
	}

	// 4. AC3: Offline target -> 409 target_device_offline.
	liveness.online[devComp] = false
	rec = doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "checkpoint",
	}, owner, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "target_device_offline") {
		t.Fatalf("offline target = %d %s, want 409 target_device_offline", rec.Code, rec.Body.String())
	}
	liveness.online[devComp] = true

	// 5. AC1: Create transfer (202) with Idempotency-Key + exact replay returns same ID,
	//    different payload with same key returns 409 (#7), different principal executes independently.
	rec = doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "checkpoint",
		"reason":           "Closing laptop",
	}, owner, map[string]string{"Idempotency-Key": "xfer-idem-1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST createRunTransfer = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var tx1 gen.RunTransfer
	if err := json.Unmarshal(rec.Body.Bytes(), &tx1); err != nil {
		t.Fatalf("decode tx1: %v", err)
	}
	if tx1.Status != gen.RunTransferStatusRequested {
		t.Fatalf("tx1.Status = %q, want requested", tx1.Status)
	}
	recReplay := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "checkpoint",
		"reason":           "Closing laptop",
	}, owner, map[string]string{"Idempotency-Key": "xfer-idem-1"})
	if recReplay.Code != http.StatusAccepted {
		t.Fatalf("idempotent replay status = %d, want 202: %s", recReplay.Code, recReplay.Body.String())
	}
	var txReplay gen.RunTransfer
	_ = json.Unmarshal(recReplay.Body.Bytes(), &txReplay)
	if txReplay.Id != tx1.Id {
		t.Errorf("idempotent replay id = %q, want %q", txReplay.Id, tx1.Id)
	}
	recConflict := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "live",
		"reason":           "Different body",
	}, owner, map[string]string{"Idempotency-Key": "xfer-idem-1"})
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("same Idempotency-Key with different body = %d, want 409: %s", recConflict.Code, recConflict.Body.String())
	}
	// Different principal with same Idempotency-Key does NOT replay owner's 202 (viewer gets 403).
	recOtherPrincipal := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "checkpoint",
		"reason":           "Closing laptop",
	}, viewer, map[string]string{"Idempotency-Key": "xfer-idem-1"})
	if recOtherPrincipal.Code != http.StatusForbidden {
		t.Fatalf("different principal with owner's Idempotency-Key = %d, want 403: %s", recOtherPrincipal.Code, recOtherPrincipal.Body.String())
	}

	// 6. Second concurrent transfer on same run -> 409 transfer_in_flight.
	rec = doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "checkpoint",
	}, owner, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second in-flight = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	// 7. GetRunTransfer & ListRunTransfers (viewer allowed, Globex -> 404).
	if rec := doReq(t, mux, http.MethodGet, "/api/v1/transfers/"+tx1.Id, nil, viewer, nil); rec.Code != http.StatusOK {
		t.Fatalf("viewer GET transfer = %d, want 200", rec.Code)
	}
	if rec := doReq(t, mux, http.MethodGet, "/api/v1/transfers/"+tx1.Id, nil, globex, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("globex GET transfer = %d, want 404", rec.Code)
	}
	if rec := doReq(t, mux, http.MethodGet, "/api/v1/runs/"+runAcme1+"/transfers", nil, globex, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("globex LIST run transfers = %d, want 404", rec.Code)
	}
	rec = doReq(t, mux, http.MethodGet, "/api/v1/runs/"+runAcme1+"/transfers", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer LIST run transfers = %d, want 200", rec.Code)
	}
	var rawList map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &rawList)
	if _, hasNext := rawList["next_cursor"]; hasNext {
		t.Fatalf("final page MUST omit next_cursor, got %v", rawList["next_cursor"])
	}
	var list gen.RunTransferList
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Items) != 1 || list.Items[0].Id != tx1.Id || list.NextCursor != nil {
		t.Fatalf("list items = %+v, next=%v, want [%s] nil", list.Items, list.NextCursor, tx1.Id)
	}

	// 7b. Principal with empty AccountID (tenant from ports.WithAccount) uses acct:<id> domain (#8).
	reqDomainFallback := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runAcme1+"/transfers", nil)
	ctxDomain := enforcer.WithPrincipal(reqDomainFallback.Context(), enforcer.Principal{Subject: enforcer.SubjectForUser("viewer_acme")})
	ctxDomain = ports.WithAccount(ctxDomain, acctAcme)
	recDomain := httptest.NewRecorder()
	mux.ServeHTTP(recDomain, reqDomainFallback.WithContext(ctxDomain))
	if recDomain.Code != http.StatusOK {
		t.Fatalf("domain fallback GET transfers = %d, want 200: %s", recDomain.Code, recDomain.Body.String())
	}

	// 8. AC4: CancelRunTransfer before grant -> 200 cancelled; cancelling again -> 409.
	if rec := doReq(t, mux, http.MethodPost, "/api/v1/transfers/"+tx1.Id+"/cancel", nil, globex, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("globex cancel = %d, want 404", rec.Code)
	}
	rec = doReq(t, mux, http.MethodPost, "/api/v1/transfers/"+tx1.Id+"/cancel", nil, owner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner cancel = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var cancelled gen.RunTransfer
	_ = json.Unmarshal(rec.Body.Bytes(), &cancelled)
	if cancelled.Status != gen.RunTransferStatusCancelled {
		t.Fatalf("cancelled.Status = %q, want cancelled", cancelled.Status)
	}
	if rec := doReq(t, mux, http.MethodPost, "/api/v1/transfers/"+tx1.Id+"/cancel", nil, owner, nil); rec.Code != http.StatusConflict {
		t.Fatalf("re-cancel = %d, want 409", rec.Code)
	}

	// 9. TransferBotTasks batch moves all active runs of atlas -> 202 with 2 items.
	if rec := doReq(t, mux, http.MethodPost, "/api/v1/bots/"+botAtlas+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "live",
		"pin_placement":    true,
	}, globex, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("globex transferBotTasks = %d, want 404", rec.Code)
	}
	rec = doReq(t, mux, http.MethodPost, "/api/v1/bots/"+botAtlas+"/transfers", map[string]any{
		"target_placement": "companion",
		"mode":             "live",
		"pin_placement":    true,
	}, owner, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("owner transferBotTasks = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var batch gen.RunTransferBatch
	_ = json.Unmarshal(rec.Body.Bytes(), &batch)
	if batch.BatchId == "" || len(batch.Items) != 2 {
		t.Fatalf("batch = %+v, want batch_id and 2 items", batch)
	}

	// 10. Authz runs strictly BEFORE idempotency:
	//   - 403 refusal is NEVER cached and writes refusal audit on every attempt;
	//   - granting role lets the same Idempotency-Key succeed;
	//   - revoking role returns 403 instead of replaying cached 202;
	//   - space-containing Idempotency-Key (0x20) returns 400 Bad Request.
	beforeAudits := len(auditor.events)
	xferBody := map[string]any{
		"target_placement": "companion",
		"mode":             "checkpoint",
	}
	rDeny1 := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", xferBody, viewer, map[string]string{
		"Idempotency-Key": "xfer-authz-idem-1",
	})
	if rDeny1.Code != http.StatusForbidden {
		t.Fatalf("viewer transfer attempt 1 = %d, want 403: %s", rDeny1.Code, rDeny1.Body.String())
	}
	rDeny2 := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", xferBody, viewer, map[string]string{
		"Idempotency-Key": "xfer-authz-idem-1",
	})
	if rDeny2.Code != http.StatusForbidden {
		t.Fatalf("viewer transfer attempt 2 = %d, want 403: %s", rDeny2.Code, rDeny2.Body.String())
	}
	if len(auditor.events) != beforeAudits+2 {
		t.Fatalf("refusal audit delta = %d, want 2 (403 must not be cached)", len(auditor.events)-beforeAudits)
	}

	dom := enforcer.DomainForAccount(acctAcme)
	if _, err := enf.AddGroupingPolicy(ctx, viewer.Subject, "role:owner", dom); err != nil {
		t.Fatalf("grant owner role to viewer: %v", err)
	}
	// Reset in-flight/parked state on runAcme1? batch created active rows — cancel the active transfer on runAcme1 first.
	for _, it := range batch.Items {
		if it.RunId == runAcme1 && it.Status == gen.RunTransferStatusRequested {
			_ = doReq(t, mux, http.MethodPost, "/api/v1/transfers/"+it.Id+"/cancel", nil, owner, nil)
		}
	}
	rAllow := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", xferBody, viewer, map[string]string{
		"Idempotency-Key": "xfer-authz-idem-1",
	})
	if rAllow.Code != http.StatusAccepted {
		t.Fatalf("viewer after grant retry = %d, want 202: %s", rAllow.Code, rAllow.Body.String())
	}

	if _, err := enf.RemoveGroupingPolicy(ctx, viewer.Subject, "role:owner", dom); err != nil {
		t.Fatalf("revoke owner role from viewer: %v", err)
	}
	rRevoked := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", xferBody, viewer, map[string]string{
		"Idempotency-Key": "xfer-authz-idem-1",
	})
	if rRevoked.Code != http.StatusForbidden {
		t.Fatalf("viewer after revoke retry = %d, want 403 (must not replay cached 202): %s", rRevoked.Code, rRevoked.Body.String())
	}
	if len(auditor.events) != beforeAudits+3 {
		t.Fatalf("refusal audit after revoke = %d, want +3", len(auditor.events)-beforeAudits)
	}

	// Space-containing Idempotency-Key (0x20) with authenticated principal -> 400 Bad Request.
	rSpace := doReq(t, mux, http.MethodPost, "/api/v1/runs/"+runAcme1+"/transfers", xferBody, owner, map[string]string{
		"Idempotency-Key": "bad key with space",
	})
	if rSpace.Code != http.StatusBadRequest {
		t.Fatalf("space Idempotency-Key = %d, want 400: %s", rSpace.Code, rSpace.Body.String())
	}
}

func TestWireHugodAuthErrorsAndPrincipalPropagation(t *testing.T) {
	ctx := context.Background()
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars: []func(*botapp.App) error{
			localapi.Wire,
			transfersapi.WireHugod,
		},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(ctx) })

	// 1. Unauthenticated tunnel request -> 401 with WWW-Authenticate (NEVER 500) (#5).
	reqUnauth := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/transfers/01J0SEED0000000000000TX01", nil)
	reqUnauth = reqUnauth.WithContext(botapp.WithTransport(reqUnauth.Context(), botapp.TransportTunnel))
	recUnauth := httptest.NewRecorder()
	a.Router().ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth tunnel GET transfer = %d, want 401; body=%s", recUnauth.Code, recUnauth.Body.String())
	}
	if recUnauth.Header().Get("WWW-Authenticate") == "" {
		t.Errorf("401 missing WWW-Authenticate header")
	}

	// 2. Tunnel caller with only run:read denied on POST transfer -> 403 (NEVER 500) (#5).
	reqForbid := httptest.NewRequest(http.MethodPost, "http://hugod.local/api/v1/runs/"+runAcme1+"/transfers", bytes.NewBufferString(`{"target_placement":"companion","mode":"checkpoint"}`))
	reqForbid = reqForbid.WithContext(botapp.WithTransport(reqForbid.Context(), botapp.TransportTunnel))
	reqForbid.Header.Set("Content-Type", "application/json")
	reqForbid.Header.Set(localapi.HeaderActor, "user:viewer_1")
	reqForbid.Header.Set(localapi.HeaderAccount, acctAcme)
	reqForbid.Header.Set(localapi.HeaderScopes, "run:read")
	recForbid := httptest.NewRecorder()
	a.Router().ServeHTTP(recForbid, reqForbid)
	if recForbid.Code != http.StatusForbidden {
		t.Fatalf("forbidden tunnel POST transfer = %d, want 403; body=%s", recForbid.Code, recForbid.Body.String())
	}
}
