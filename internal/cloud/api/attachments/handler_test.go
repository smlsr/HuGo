package attachments_test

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
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	attpkg "github.com/hugo-ai/hugo/internal/attachments"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	attachmentsapi "github.com/hugo-ai/hugo/internal/cloud/api/attachments"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J0000000000000000000GLOB"
	userOwner  = "01J00000000000000000ACME01"
	userMember = "01J00000000000000000ACME03"
	userViewer = "01J00000000000000000ACME04"
	userGlobex = "01J00000000000000000GLOB01"
	botAtlas   = "01J0SEED0000000000000B0T01"
	convAcme   = "01J0SEED000000000000C0NV01"
	runAcme    = "01J0SEED000000000000RVN001"
	rtnBrief   = "01J0SEED000000000000RTN001"
	fireBrief  = "fire_brief_01"
)

type countingRefusalAuditor struct {
	inner  enforcer.AuditRecorder
	events []enforcer.RefusalAuditEvent
}

func (c *countingRefusalAuditor) RecordAuthzRefusal(ctx context.Context, ev enforcer.RefusalAuditEvent) error {
	c.events = append(c.events, ev)
	if c.inner != nil {
		return c.inner.RecordAuthzRefusal(ctx, ev)
	}
	return nil
}

type apiHarness struct {
	mux     http.Handler
	svc     *attpkg.Service
	blobs   *fakes.MemoryBlobs
	clk     *fakes.FakeClock
	enf     *enforcer.Enforcer
	auditor *countingRefusalAuditor
}

func newAPIHarness(t *testing.T, maxBytes int64) *apiHarness {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "cloud_attachments.sqlite")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))

	mr, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := mr.Up(ctx); err != nil {
		_ = mr.Close()
		t.Fatalf("migrate Up: %v", err)
	}
	_ = mr.Close()

	coreStore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreStore.Close() })
	if err := coreStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := coreStore.DB().DB()
	if err != nil {
		t.Fatalf("coreStore sqlDB: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}

	appStore, err := approvals.OpenGORM(coreStore.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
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
		{enforcer.SubjectForUser(userOwner), "role:owner", enforcer.DomainForAccount(acctAcme)},
		{enforcer.SubjectForUser(userMember), "role:member", enforcer.DomainForAccount(acctAcme)},
		{enforcer.SubjectForUser(userViewer), "role:viewer", enforcer.DomainForAccount(acctAcme)},
		{enforcer.SubjectForUser(userGlobex), "role:owner", enforcer.DomainForAccount(acctGlobex)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy: %v", err)
		}
	}

	// Seed Acme bot, conversation, run, routine, routine_run.
	for _, q := range []string{
		`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES ('` + botAtlas + `', '` + acctAcme + `', 'Atlas', 'be helpful', '{}', 'host', 'supervised', 1, 1, '2026-12-12T10:00:00Z')`,
		`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at)
		 VALUES ('` + convAcme + `', '` + acctAcme + `', '` + botAtlas + `', 'direct', 'Chat', '2026-12-12T10:00:00Z')`,
		`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
		 VALUES ('` + runAcme + `', '` + acctAcme + `', '` + botAtlas + `', '` + convAcme + `', 'chat', 'running', 1, '2026-12-12T10:00:00Z')`,
		`INSERT INTO routines (id, account_id, bot_id, name, instruction, enabled, remember_items, retry, version)
		 VALUES ('` + rtnBrief + `', '` + acctAcme + `', '` + botAtlas + `', 'morning-brief', 'compile brief', 1, 0, '{}', 1)`,
		`INSERT INTO routine_runs (fire_id, account_id, routine_id, trigger_id, scheduled_at, status, run_id, created_at)
		 VALUES ('` + fireBrief + `', '` + acctAcme + `', '` + rtnBrief + `', 'trg_1', '2026-12-12T14:00:00Z', 'done', '` + runAcme + `', '2026-12-12T14:00:00Z')`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatalf("seed sql %s: %v", q, err)
		}
	}

	st, err := attstore.New(coreStore.DB(), attstore.DialectSQLite, attstore.WithClock(clk))
	if err != nil {
		t.Fatalf("attstore.New: %v", err)
	}
	blobs := fakes.NewMemoryBlobs(clk)
	svc, err := attpkg.NewService(attpkg.Config{
		Store:              st,
		Blobs:              blobs,
		Clock:              clk,
		MaxAttachmentBytes: maxBytes,
	})
	if err != nil {
		t.Fatalf("attpkg.NewService: %v", err)
	}
	auditor := &countingRefusalAuditor{inner: enforcer.NewAuditChainAdapter(appStore.AuditChain())}
	h, err := attachmentsapi.NewHandler(attachmentsapi.Config{
		Service:  svc,
		Enforcer: enf,
		Auditor:  auditor,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerFromMux(attachmentsapi.WrapServer(gen.Unimplemented{}, h), r)
	return &apiHarness{mux: r, svc: svc, blobs: blobs, clk: clk, enf: enf, auditor: auditor}
}

func doReq(t *testing.T, mux http.Handler, method, target string, body any, principal *enforcer.Principal, extraHeaders map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	if principal != nil {
		ctx := enforcer.WithPrincipal(req.Context(), *principal)
		if principal.AccountID != "" {
			ctx = ports.WithAccount(ctx, principal.AccountID)
		}
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func principalOf(userID, acctID string) *enforcer.Principal {
	return &enforcer.Principal{
		Subject:   enforcer.SubjectForUser(userID),
		AccountID: acctID,
	}
}

func TestAC1_AC2_AC3_AC4_AttachmentsHTTPAll10OpsAuthzCrossTenantValidationAndSafeDownload(t *testing.T) {
	h := newAPIHarness(t, 2048) // 2 KiB cap
	owner := principalOf(userOwner, acctAcme)
	viewer := principalOf(userViewer, acctAcme)
	globex := principalOf(userGlobex, acctGlobex)

	acmeCtx := ports.WithAccount(context.Background(), acctAcme)
	htmlPayload := []byte("<html><script>alert('xss')</script></html>")
	htmlBlob, err := h.blobs.Put(acmeCtx, bytes.NewReader(htmlPayload), "text/html")
	if err != nil {
		t.Fatalf("blobs.Put html: %v", err)
	}
	reportPayload := []byte("# Brief\nAll green.\n")
	reportBlob, err := h.blobs.Put(acmeCtx, bytes.NewReader(reportPayload), "text/markdown")
	if err != nil {
		t.Fatalf("blobs.Put report: %v", err)
	}

	// Unauthenticated -> 401
	rec := doReq(t, h.mux, http.MethodGet, "/api/v1/attachments", nil, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /attachments = %d, want 401", rec.Code)
	}

	// Viewer cannot write -> 403 (Casbin deny + refusal audit)
	rec = doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", map[string]any{
		"sha256":     htmlBlob.SHA256,
		"filename":   "evil.html",
		"mime_type":  "text/html",
		"size_bytes": htmlBlob.Size,
		"role":       "input",
	}, viewer, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer POST run attachment = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// AC4: 0-byte and over-limit return 422 with pointer /size_bytes
	for _, sz := range []int64{0, 4096} {
		rec = doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", map[string]any{
			"sha256":     htmlBlob.SHA256,
			"filename":   "bad.bin",
			"mime_type":  "application/octet-stream",
			"size_bytes": sz,
		}, owner, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("size=%d POST run attachment = %d, want 422: %s", sz, rec.Code, rec.Body.String())
		}
		var prob gen.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &prob)
		if prob.Pointer == nil || *prob.Pointer != "/size_bytes" {
			t.Errorf("size=%d problem pointer = %v, want /size_bytes", sz, prob.Pointer)
		}
	}

	// AC1: Owner attaches file to run with Idempotency-Key -> 201, exact replay returns same ID,
	// different payload with same key returns 409 (B2), different principal executes independently.
	rec = doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", map[string]any{
		"sha256":     htmlBlob.SHA256,
		"filename":   "../../evil.html",
		"mime_type":  "text/html",
		"size_bytes": htmlBlob.Size,
		"role":       "input",
	}, owner, map[string]string{"Idempotency-Key": "idem-run-1"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("owner POST run attachment = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created gen.Attachment
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode attachment: %v", err)
	}
	if created.Filename != "evil.html" || created.Direction != gen.AttachmentDirectionInput {
		t.Errorf("unexpected created attachment: %+v", created)
	}
	recReplay := doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", map[string]any{
		"sha256":     htmlBlob.SHA256,
		"filename":   "../../evil.html",
		"mime_type":  "text/html",
		"size_bytes": htmlBlob.Size,
		"role":       "input",
	}, owner, map[string]string{"Idempotency-Key": "idem-run-1"})
	if recReplay.Code != http.StatusCreated {
		t.Fatalf("idempotency replay status = %d, want 201: %s", recReplay.Code, recReplay.Body.String())
	}
	var replayed gen.Attachment
	_ = json.Unmarshal(recReplay.Body.Bytes(), &replayed)
	if replayed.Id != created.Id {
		t.Errorf("idempotency replay returned %q, want %q", replayed.Id, created.Id)
	}
	recConflict := doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", map[string]any{
		"sha256":     htmlBlob.SHA256,
		"filename":   "different.html",
		"mime_type":  "text/html",
		"size_bytes": htmlBlob.Size,
		"role":       "input",
	}, owner, map[string]string{"Idempotency-Key": "idem-run-1"})
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("same Idempotency-Key with different body = %d, want 409: %s", recConflict.Code, recConflict.Body.String())
	}
	// Member using the exact same Idempotency-Key executes independently (creates a new attachment).
	member := principalOf(userMember, acctAcme)
	recMember := doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", map[string]any{
		"sha256":     htmlBlob.SHA256,
		"filename":   "../../evil.html",
		"mime_type":  "text/html",
		"size_bytes": htmlBlob.Size,
		"role":       "input",
	}, member, map[string]string{"Idempotency-Key": "idem-run-1"})
	if recMember.Code != http.StatusCreated {
		t.Fatalf("member POST with owner's Idempotency-Key = %d, want 201: %s", recMember.Code, recMember.Body.String())
	}
	var memberCreated gen.Attachment
	_ = json.Unmarshal(recMember.Body.Bytes(), &memberCreated)
	if memberCreated.Id == created.Id {
		t.Fatalf("member received owner's cached attachment ID %q; keys must be principal-bound", created.Id)
	}

	// AC3: Download untrusted HTML forces Content-Disposition: attachment + nosniff + octet-stream.
	rec = doReq(t, h.mux, http.MethodGet, "/api/v1/attachments/"+created.Id+"/content", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer download = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Errorf("Content-Disposition = %q, must be attachment", rec.Header().Get("Content-Disposition"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", rec.Header().Get("X-Content-Type-Options"))
	}
	if rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want application/octet-stream", rec.Header().Get("Content-Type"))
	}
	if !bytes.Equal(rec.Body.Bytes(), htmlPayload) {
		t.Errorf("downloaded bytes mismatch")
	}

	// Cross-tenant GET/Download/Delete/ListRun -> 404 (not 403!).
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/attachments/" + created.Id},
		{http.MethodGet, "/api/v1/attachments/" + created.Id + "/content"},
		{http.MethodDelete, "/api/v1/attachments/" + created.Id},
		{http.MethodGet, "/api/v1/runs/" + runAcme + "/attachments"},
		{http.MethodGet, "/api/v1/routines/" + rtnBrief + "/attachments"},
		{http.MethodGet, "/api/v1/routines/" + rtnBrief + "/runs/" + fireBrief + "/output"},
	} {
		rec = doReq(t, h.mux, tc.method, tc.path, nil, globex, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("cross-tenant %s %s = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}

	// Conversation attachment -> 201
	rec = doReq(t, h.mux, http.MethodPost, "/api/v1/conversations/"+convAcme+"/attachments", map[string]any{
		"sha256":     reportBlob.SHA256,
		"filename":   "brief-input.md",
		"mime_type":  "text/markdown",
		"size_bytes": reportBlob.Size,
		"role":       "input",
	}, owner, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST conversation attachment = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	// Routine standing attachments PUT & GET -> 200
	rec = doReq(t, h.mux, http.MethodPut, "/api/v1/routines/"+rtnBrief+"/attachments", map[string]any{
		"items": []map[string]any{
			{
				"sha256":     reportBlob.SHA256,
				"filename":   "standing.md",
				"mime_type":  "text/markdown",
				"size_bytes": reportBlob.Size,
				"role":       "input",
			},
		},
	}, owner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT routine attachments = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, h.mux, http.MethodGet, "/api/v1/routines/"+rtnBrief+"/attachments", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET routine attachments = %d, want 200", rec.Code)
	}

	// AC2: Routine run output record + GET /routines/{routineId}/runs/{fireId}/output
	_, err = h.svc.UploadAndAttach(acmeCtx, attpkg.UploadRequest{
		BotID:         botAtlas,
		RunID:         runAcme,
		RoutineID:     rtnBrief,
		RoutineFireID: fireBrief,
		Direction:     "output",
		Role:          "report",
		Source:        "routine_output",
		Filename:      "report.md",
		MimeType:      "text/markdown",
		Data:          reportPayload,
		Actor:         attpkg.Actor{Kind: "bot", ID: botAtlas},
	})
	if err != nil {
		t.Fatalf("UploadAndAttach routine output: %v", err)
	}
	summary := "Daily report ready."
	now := h.clk.Now().UTC()
	if err := h.svc.RecordRoutineRunOutput(acmeCtx, attstore.RoutineRunOutput{
		RoutineID:   rtnBrief,
		FireID:      fireBrief,
		Sentinel:    "none",
		Summary:     &summary,
		DeliveredTo: []attstore.DeliveryTarget{{Kind: "conversation", ID: convAcme}},
		CompletedAt: &now,
	}); err != nil {
		t.Fatalf("RecordRoutineRunOutput: %v", err)
	}

	rec = doReq(t, h.mux, http.MethodGet, "/api/v1/routines/"+rtnBrief+"/runs/"+fireBrief+"/output", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET routine run output = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var rtnOut gen.RoutineRunOutput
	if err := json.Unmarshal(rec.Body.Bytes(), &rtnOut); err != nil {
		t.Fatalf("decode routine run output: %v", err)
	}
	if rtnOut.Sentinel != gen.ReplySentinelNone || rtnOut.Attachments == nil || len(*rtnOut.Attachments) != 1 {
		t.Fatalf("unexpected routine output response: %+v", rtnOut)
	}

	// ListAttachments & ListRunAttachments & GetAttachment & DeleteAttachment
	rec = doReq(t, h.mux, http.MethodGet, "/api/v1/attachments?direction=output", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /attachments = %d, want 200", rec.Code)
	}
	var rawList map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &rawList)
	if _, hasNext := rawList["next_cursor"]; hasNext {
		t.Fatalf("final page MUST omit next_cursor, got %v (#15)", rawList["next_cursor"])
	}

	// Principal with empty AccountID (account from ports.WithAccount) uses acct:<id> domain (#14).
	reqDomain := httptest.NewRequest(http.MethodGet, "/api/v1/attachments?direction=output", nil)
	ctxDomain := enforcer.WithPrincipal(reqDomain.Context(), enforcer.Principal{Subject: enforcer.SubjectForUser(userViewer)})
	ctxDomain = ports.WithAccount(ctxDomain, acctAcme)
	recDomain := httptest.NewRecorder()
	h.mux.ServeHTTP(recDomain, reqDomain.WithContext(ctxDomain))
	if recDomain.Code != http.StatusOK {
		t.Fatalf("domain fallback GET /attachments = %d, want 200: %s", recDomain.Code, recDomain.Body.String())
	}
	rec = doReq(t, h.mux, http.MethodGet, "/api/v1/runs/"+runAcme+"/attachments", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /runs/{runId}/attachments = %d, want 200", rec.Code)
	}
	rec = doReq(t, h.mux, http.MethodGet, "/api/v1/attachments/"+created.Id, nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /attachments/{id} = %d, want 200", rec.Code)
	}
	rec = doReq(t, h.mux, http.MethodDelete, "/api/v1/attachments/"+created.Id, nil, owner, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /attachments/{id} = %d, want 204", rec.Code)
	}
	rec = doReq(t, h.mux, http.MethodGet, "/api/v1/attachments/"+created.Id, nil, owner, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET deleted attachment = %d, want 404", rec.Code)
	}
}

func TestWireHugodAuthErrorsBotTaintAndBusEvent(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	bus := fakes.NewMemoryBus(clk)
	blobs := fakes.NewMemoryBlobs(clk)

	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Bus:              bus,
		Blobs:            blobs,
		Clock:            clk,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars: []func(*botapp.App) error{
			localapi.Wire,
			attachmentsapi.WireHugod,
		},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(ctx) })

	// Seed a bot, conversation, and run inside hugod's SQLite DB.
	for _, q := range []string{
		`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES ('` + botAtlas + `', '` + acctAcme + `', 'Atlas', 'be helpful', '{}', 'host', 'supervised', 1, 1, '2026-12-12T10:00:00Z')`,
		`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at)
		 VALUES ('` + convAcme + `', '` + acctAcme + `', '` + botAtlas + `', 'direct', 'Chat', '2026-12-12T10:00:00Z')`,
		`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
		 VALUES ('` + runAcme + `', '` + acctAcme + `', '` + botAtlas + `', '` + convAcme + `', 'chat', 'running', 1, '2026-12-12T10:00:00Z')`,
	} {
		if _, err := a.Store.DB().Exec(q); err != nil {
			t.Fatalf("seed hugod sql: %v", err)
		}
	}

	// 1. Unauthenticated tunnel request -> 401 with WWW-Authenticate (#10).
	reqUnauth := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/attachments", nil)
	reqUnauth = reqUnauth.WithContext(botapp.WithTransport(reqUnauth.Context(), botapp.TransportTunnel))
	recUnauth := httptest.NewRecorder()
	a.Router().ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth tunnel GET /attachments = %d, want 401; body=%s", recUnauth.Code, recUnauth.Body.String())
	}
	if recUnauth.Header().Get("WWW-Authenticate") == "" {
		t.Errorf("401 missing WWW-Authenticate header")
	}

	// 2. Tunnel caller with only attachment:read denied on POST -> 403 (#10).
	reqForbid := httptest.NewRequest(http.MethodPost, "http://hugod.local/api/v1/runs/"+runAcme+"/attachments", bytes.NewBufferString(`{}`))
	reqForbid = reqForbid.WithContext(botapp.WithTransport(reqForbid.Context(), botapp.TransportTunnel))
	reqForbid.Header.Set("Content-Type", "application/json")
	reqForbid.Header.Set(localapi.HeaderActor, "user:viewer_1")
	reqForbid.Header.Set(localapi.HeaderAccount, acctAcme)
	reqForbid.Header.Set(localapi.HeaderScopes, "attachment:read")
	recForbid := httptest.NewRecorder()
	a.Router().ServeHTTP(recForbid, reqForbid)
	if recForbid.Code != http.StatusForbidden {
		t.Fatalf("forbidden tunnel POST attachment = %d, want 403; body=%s", recForbid.Code, recForbid.Body.String())
	}

	// 3. Tunnel bot: identity upload sets created_by_kind=bot, tainted=true (#11),
	//    and publishes attachment.added on a.Bus (L).
	acmeCtx := ports.WithAccount(ctx, acctAcme)
	blob, err := blobs.Put(acmeCtx, bytes.NewReader([]byte("bot-output")), "text/plain")
	if err != nil {
		t.Fatalf("blobs.Put: %v", err)
	}
	sub, err := bus.Subscribe(acmeCtx, attpkg.TopicAttachmentAdded)
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	body, _ := json.Marshal(map[string]any{
		"sha256":     blob.SHA256,
		"filename":   "bot-note.txt",
		"mime_type":  "text/plain",
		"size_bytes": blob.Size,
		"role":       "artifact",
	})
	reqBot := httptest.NewRequest(http.MethodPost, "http://hugod.local/api/v1/runs/"+runAcme+"/attachments", bytes.NewReader(body))
	reqBot = reqBot.WithContext(botapp.WithTransport(reqBot.Context(), botapp.TransportTunnel))
	reqBot.Header.Set("Content-Type", "application/json")
	reqBot.Header.Set(localapi.HeaderActor, "bot:"+botAtlas)
	reqBot.Header.Set(localapi.HeaderAccount, acctAcme)
	reqBot.Header.Set(localapi.HeaderScopes, "attachment:write")
	recBot := httptest.NewRecorder()
	a.Router().ServeHTTP(recBot, reqBot)
	if recBot.Code != http.StatusCreated {
		t.Fatalf("bot upload on hugod = %d, want 201; body=%s", recBot.Code, recBot.Body.String())
	}
	var att gen.Attachment
	if err := json.Unmarshal(recBot.Body.Bytes(), &att); err != nil {
		t.Fatalf("decode bot attachment: %v", err)
	}
	if att.CreatedByKind == nil || *att.CreatedByKind != gen.AttachmentCreatedByKindBot {
		t.Errorf("created_by_kind = %v, want bot (#11)", att.CreatedByKind)
	}
	if att.Tainted == nil || !*att.Tainted {
		t.Errorf("tainted = %v, want true for bot upload (#11)", att.Tainted)
	}
	select {
	case ev := <-sub.Messages():
		if !strings.Contains(string(ev.Payload), att.Id) {
			t.Errorf("bus event payload %s does not contain %s", string(ev.Payload), att.Id)
		}
	case <-time.After(time.Second):
		t.Errorf("expected %s event published on hugod a.Bus (L)", attpkg.TopicAttachmentAdded)
	}
}

func TestAuthzBeforeIdempotencySpaceKeyAndRevocation(t *testing.T) {
	h := newAPIHarness(t, 4096)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acctAcme)

	blob, err := h.blobs.Put(acmeCtx, bytes.NewReader([]byte("authz-idem-payload")), "text/plain")
	if err != nil {
		t.Fatalf("blobs.Put: %v", err)
	}
	payload := map[string]any{
		"sha256":     blob.SHA256,
		"filename":   "note.txt",
		"mime_type":  "text/plain",
		"size_bytes": blob.Size,
		"role":       "input",
	}

	viewer := principalOf(userViewer, acctAcme)
	owner := principalOf(userOwner, acctAcme)

	// 1. Denied 403 with Idempotency-Key MUST NOT be cached and MUST write refusal audit on every attempt.
	rec1 := doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", payload, viewer, map[string]string{
		"Idempotency-Key": "att-deny-key-1",
	})
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("viewer attempt 1 = %d, want 403: %s", rec1.Code, rec1.Body.String())
	}
	rec2 := doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", payload, viewer, map[string]string{
		"Idempotency-Key": "att-deny-key-1",
	})
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("viewer attempt 2 = %d, want 403: %s", rec2.Code, rec2.Body.String())
	}

	// Verify 2 distinct refusal audit rows were recorded (second 403 was not replayed from idempotency cache).
	refusalCount := 0
	for _, ev := range h.auditor.events {
		if ev.Outcome == "deny" && ev.Actor == viewer.Subject {
			refusalCount++
		}
	}
	if refusalCount != 2 {
		t.Fatalf("refusal audit count = %d, want 2 (403 must not be cached by idempotency)", refusalCount)
	}

	// 2. Grant viewer write role; retrying the SAME Idempotency-Key must now succeed with 201 (proving 403 was never cached).
	dom := enforcer.DomainForAccount(acctAcme)
	if _, err := h.enf.AddGroupingPolicy(ctx, viewer.Subject, "role:member", dom); err != nil {
		t.Fatalf("grant member role: %v", err)
	}
	rec3 := doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", payload, viewer, map[string]string{
		"Idempotency-Key": "att-deny-key-1",
	})
	if rec3.Code != http.StatusCreated {
		t.Fatalf("viewer after grant retry = %d, want 201: %s", rec3.Code, rec3.Body.String())
	}

	// 3. Revoke viewer's write role; retrying the SAME Idempotency-Key MUST return 403 (never replay cached 201).
	if _, err := h.enf.RemoveGroupingPolicy(ctx, viewer.Subject, "role:member", dom); err != nil {
		t.Fatalf("revoke member role: %v", err)
	}
	rec4 := doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", payload, viewer, map[string]string{
		"Idempotency-Key": "att-deny-key-1",
	})
	if rec4.Code != http.StatusForbidden {
		t.Fatalf("viewer after revoke retry = %d, want 403 (must not replay cached 201): %s", rec4.Code, rec4.Body.String())
	}

	// 4. Unauthenticated request with account in context and Idempotency-Key MUST return 401 and never cache.
	reqNoPrincipal := httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", bytes.NewBufferString(`{}`))
	reqNoPrincipal.Header.Set("Content-Type", "application/json")
	reqNoPrincipal.Header.Set("Idempotency-Key", "unauth-key-1")
	reqNoPrincipal = reqNoPrincipal.WithContext(ports.WithAccount(reqNoPrincipal.Context(), acctAcme))
	recUnauth := httptest.NewRecorder()
	h.mux.ServeHTTP(recUnauth, reqNoPrincipal)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated with account+idem = %d, want 401", recUnauth.Code)
	}

	// 5. Idempotency-Key containing ASCII space (0x20) with authenticated principal MUST return 400 Bad Request (#5).
	recSpace := doReq(t, h.mux, http.MethodPost, "/api/v1/runs/"+runAcme+"/attachments", payload, owner, map[string]string{
		"Idempotency-Key": "bad key with space",
	})
	if recSpace.Code != http.StatusBadRequest {
		t.Fatalf("space Idempotency-Key = %d, want 400: %s", recSpace.Code, recSpace.Body.String())
	}
}
