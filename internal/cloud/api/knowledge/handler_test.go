package knowledge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	legacyrouter "github.com/getkin/kin-openapi/routers/legacy"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	cloudknowledge "github.com/hugo-ai/hugo/internal/cloud/api/knowledge"
	cloudmemory "github.com/hugo-ai/hugo/internal/cloud/api/memory"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	policyaudit "github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J000000000000000000ACME1"
	globexAccountID = "01J000000000000000000G1BX1"

	acmeOwnerID    = "01J0000000000000000000WN01"
	acmeAdminID    = "01J000000000000000000ADM01"
	acmeMemberID   = "01J000000000000000000MEM01"
	acmeViewerID   = "01J000000000000000000VWR01"
	acmeApproverID = "01J000000000000000000APR01"
	globexOwnerID  = "01J000000000000000000G0W01"
	operatorUserID = "01J0000000000000000000PR01"

	atlasBotID = "01J000000000000000000B0T01"
	runID1     = "01J000000000000000000RN001"

	seededGlobalEntryID   = "01J000000000000000000KN001"
	seededAgentEntryID    = "01J000000000000000000KN002"
	seededTaskEntryID     = "01J000000000000000000KN003"
	seededProposalEntryID = "01J000000000000000000KN004"
	seededGlobexEntryID   = "01J000000000000000000KN005"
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

type capturedBusEvent struct {
	Topic    string
	Raw      []byte
	Envelope gen.EventEnvelope
	Event    gen.HugoEvent
}

type fakeBus struct {
	mu     sync.Mutex
	events []capturedBusEvent
}

func (b *fakeBus) Publish(_ context.Context, topic string, payload []byte) error {
	env, ev, err := gen.DecodeEventEnvelope(payload)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, capturedBusEvent{
		Topic:    topic,
		Raw:      append([]byte(nil), payload...),
		Envelope: env,
		Event:    ev,
	})
	return nil
}

func (b *fakeBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return nil, nil
}

func (b *fakeBus) Events() []capturedBusEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]capturedBusEvent, len(b.events))
	copy(out, b.events)
	return out
}

func (b *fakeBus) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = nil
}

type failingAuditSink struct {
	err error
}

func (f failingAuditSink) Record(_ context.Context, _ policyaudit.Entry) (approvals.AuditEvent, error) {
	return approvals.AuditEvent{}, f.err
}

type testFixture struct {
	t          *testing.T
	coreStore  *corestore.Store
	capStore   *capabilities.Store
	appStore   *approvals.Store
	auditChain *approvals.AuditChain
	enforcer   *authzenforcer.Enforcer
	bus        *fakeBus
	logBuf     *syncBuffer
	handler    *cloudknowledge.Handler
	router     http.Handler
	oapiRouter routers.Router
	clock      *fakes.FakeClock
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func loadOpenAPIRouter(t *testing.T) routers.Router {
	t.Helper()
	specPath := filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}
	r, err := legacyrouter.NewRouter(doc)
	if err != nil {
		t.Fatalf("build kin-openapi router: %v", err)
	}
	return r
}

func newTestFixture(t *testing.T, extraSecrets ...contextasm.NamedSecret) *testFixture {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	dbPath := filepath.Join(t.TempDir(), "cap_knowledge_api_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })
	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	sqlDB, err := cStore.DB().DB()
	if err != nil {
		t.Fatalf("cStore.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	if err := capabilities.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("capabilities.MigrateSQLite: %v", err)
	}

	appStore, err := approvals.OpenGORM(cStore.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	capStore, err := capabilities.NewFromGORM(cStore.DB(), capabilities.DialectSQLite, capabilities.WithClock(clk), capabilities.WithLogger(logger))
	if err != nil {
		t.Fatalf("capabilities.NewFromGORM: %v", err)
	}

	// Seed accounts and personas.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}
	for _, u := range []struct{ id, email, name string }{
		{acmeOwnerID, "owner@acme.test", "Owner Acme"},
		{acmeAdminID, "admin@acme.test", "Admin Acme"},
		{acmeMemberID, "member@acme.test", "Member Acme"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme"},
		{acmeApproverID, "approver@acme.test", "Approver Acme"},
		{globexOwnerID, "owner@globex.test", "Owner Globex"},
		{operatorUserID, "operator@hugo.test", "Platform Operator"},
	} {
		n := u.name
		if err := cStore.Users().Put(ctx, corestore.User{
			ID: u.id, Email: u.email, DisplayName: &n, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load config/casbin/policy.csv: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: cStore.DB(), Logger: logger})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, g := range [][3]string{
		{authzenforcer.SubjectForUser(acmeOwnerID), "role:owner", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(acmeAdminID), "role:admin", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(acmeMemberID), "role:member", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(acmeViewerID), "role:viewer", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(acmeApproverID), "role:approver", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(globexOwnerID), "role:owner", authzenforcer.DomainForAccount(globexAccountID)},
		{authzenforcer.SubjectForUser(operatorUserID), "role:operator", authzenforcer.PlatformDomain},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy %v: %v", g, err)
		}
	}

	seedKnowledgeManifest(t, cStore)

	bus := &fakeBus{}
	auditRec := policyaudit.New(appStore.AuditChain(), policyaudit.WithClock(clk), policyaudit.WithLogger(logger))
	refusalRec := authzenforcer.NewAuditChainAdapter(appStore.AuditChain())

	handler, err := cloudknowledge.NewHandler(cloudknowledge.Config{
		Repo:           capStore.Knowledge(),
		Tx:             capStore,
		Bus:            bus,
		Audit:          auditRec,
		Enforcer:       enf,
		RefusalAuditor: refusalRec,
		Secrets:        extraSecrets,
		Clock:          clk,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerFromMuxWithBaseURL(cloudknowledge.WrapServer(nil, handler), r, "")

	return &testFixture{
		t:          t,
		coreStore:  cStore,
		capStore:   capStore,
		appStore:   appStore,
		auditChain: appStore.AuditChain(),
		enforcer:   enf,
		bus:        bus,
		logBuf:     logBuf,
		handler:    handler,
		router:     r,
		oapiRouter: loadOpenAPIRouter(t),
		clock:      clk,
	}
}

func seedKnowledgeManifest(t *testing.T, cStore *corestore.Store) {
	t.Helper()
	manifestDir := filepath.Join(repoRoot(t), "seed", "manifests")
	fsys := os.DirFS(manifestDir)
	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("seed.ValidateDir(%s): %v", manifestDir, err)
	}
	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("seed.LoadManifests(%s): %v", manifestDir, err)
	}

	var foundKnowledge bool
	for _, m := range manifests {
		if m.File != "165-knowledge.yaml" {
			continue
		}
		foundKnowledge = true
		for _, sec := range m.Sections {
			for _, rec := range sec.Records {
				switch sec.Entity {
				case "knowledge_entries":
					row := capabilities.KnowledgeEntry{
						ID:          rec["id"].(string),
						AccountID:   rec["account_id"].(string),
						Layer:       rec["layer"].(string),
						ScopeID:     rec["scope_id"].(string),
						Key:         rec["key"].(string),
						Title:       rec["title"].(string),
						Content:     rec["content"].(string),
						Status:      rec["status"].(string),
						Rev:         toInt64(t, rec["rev"]),
						SourceRunID: optStringPtr(rec["source_run_id"]),
						SourceBotID: optStringPtr(rec["source_bot_id"]),
						UpdatedBy:   rec["updated_by"].(string),
						ApprovedBy:  optStringPtr(rec["approved_by"]),
						CreatedAt:   mustParseTime(t, rec["created_at"].(string)),
						UpdatedAt:   mustParseTime(t, rec["updated_at"].(string)),
					}
					if err := cStore.DB().Create(&row).Error; err != nil {
						t.Fatalf("seed knowledge_entries %s: %v", row.ID, err)
					}
				case "knowledge_revisions":
					row := capabilities.KnowledgeRevision{
						ID:        rec["id"].(string),
						AccountID: rec["account_id"].(string),
						EntryID:   rec["entry_id"].(string),
						Layer:     rec["layer"].(string),
						ScopeID:   rec["scope_id"].(string),
						Key:       rec["key"].(string),
						Rev:       toInt64(t, rec["rev"]),
						Before:    optStringPtr(rec["before"]),
						After:     rec["after"].(string),
						Summary:   rec["summary"].(string),
						RunID:     optStringPtr(rec["run_id"]),
						Actor:     rec["actor"].(string),
						CreatedAt: mustParseTime(t, rec["created_at"].(string)),
					}
					if err := cStore.DB().Create(&row).Error; err != nil {
						t.Fatalf("seed knowledge_revisions %s: %v", row.ID, err)
					}
				}
			}
		}
	}
	if !foundKnowledge {
		t.Fatal("165-knowledge.yaml missing from seed/manifests/000-index.yaml")
	}
}

func toInt64(t *testing.T, v any) int64 {
	t.Helper()
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case uint64:
		return int64(n)
	default:
		t.Fatalf("unexpected integer type %T (%v)", v, v)
		return 0
	}
}

func optStringPtr(v any) *string {
	if v == nil {
		return nil
	}
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

func mustParseTime(t *testing.T, raw string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.Fatalf("parse timestamp %q: %v", raw, err)
	}
	return ts.UTC()
}

func principalFor(userID, accountID, slug string) authzenforcer.Principal {
	return authzenforcer.Principal{
		Subject:     authzenforcer.SubjectForUser(userID),
		UserID:      userID,
		AccountID:   accountID,
		AccountSlug: slug,
	}
}

func (f *testFixture) doValidated(
	method, rawPath string,
	principal *authzenforcer.Principal,
	body any,
	headers map[string]string,
	validateContract bool,
) *httptest.ResponseRecorder {
	f.t.Helper()
	var reqBodyBytes []byte
	if body != nil {
		switch b := body.(type) {
		case string:
			reqBodyBytes = []byte(b)
		default:
			var err error
			reqBodyBytes, err = json.Marshal(body)
			if err != nil {
				f.t.Fatalf("marshal request body: %v", err)
			}
		}
	}

	req := httptest.NewRequest(method, "https://hugo.localtest.me"+rawPath, bytes.NewReader(reqBodyBytes))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer test-token")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if principal != nil {
		ctx := authzenforcer.WithPrincipal(req.Context(), *principal)
		req = req.WithContext(ctx)
	}

	var reqInput *openapi3filter.RequestValidationInput
	if validateContract {
		oapiReq := req.Clone(context.Background())
		oapiReq.Body = io.NopCloser(bytes.NewReader(reqBodyBytes))
		route, pathParams, err := f.oapiRouter.FindRoute(oapiReq)
		if err != nil {
			f.t.Fatalf("kin-openapi FindRoute(%s %s): %v", method, rawPath, err)
		}
		reqInput = &openapi3filter.RequestValidationInput{
			Request:    oapiReq,
			PathParams: pathParams,
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
			f.t.Fatalf("kin-openapi ValidateRequest(%s %s): %v", method, rawPath, err)
		}
	}

	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)

	if validateContract && reqInput != nil {
		respBytes := rec.Body.Bytes()
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 rec.Code,
			Header:                 rec.Header().Clone(),
			Body:                   io.NopCloser(bytes.NewReader(respBytes)),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
			f.t.Fatalf("kin-openapi ValidateResponse(%s %s -> %d): %v\nbody: %s", method, rawPath, rec.Code, err, string(respBytes))
		}
	}
	return rec
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode JSON (%d): %v\nbody: %s", rec.Code, err, rec.Body.String())
	}
	return out
}

// TestAC1_ListGetAndRevisionsPassKinOpenAPIContract verifies AC-1:
// Given seeded agent_knowledge, task_knowledge, and global_knowledge entries,
// when queried with ?layer= and ?scope_id=, then matching entries and revision
// histories return and pass kin-openapi contract validation.
func TestAC1_ListGetAndRevisionsPassKinOpenAPIContract(t *testing.T) {
	f := newTestFixture(t)
	owner := principalFor(acmeOwnerID, acmeAccountID, "acme")

	cases := []struct {
		name      string
		query     url.Values
		wantCount int
		wantIDs   []string
	}{
		{
			name:      "global_knowledge_layer",
			query:     url.Values{"layer": {"global_knowledge"}, "scope_id": {acmeAccountID}},
			wantCount: 2,
			wantIDs:   []string{seededGlobalEntryID, seededProposalEntryID},
		},
		{
			name:      "agent_knowledge_layer_and_scope",
			query:     url.Values{"layer": {"agent_knowledge"}, "scope_id": {atlasBotID}},
			wantCount: 1,
			wantIDs:   []string{seededAgentEntryID},
		},
		{
			name:      "task_knowledge_layer_and_scope",
			query:     url.Values{"layer": {"task_knowledge"}, "scope_id": {"routine:morning-brief"}},
			wantCount: 1,
			wantIDs:   []string{seededTaskEntryID},
		},
		{
			name:      "proposed_status_filter",
			query:     url.Values{"layer": {"global_knowledge"}, "status": {"proposed"}},
			wantCount: 1,
			wantIDs:   []string{seededProposalEntryID},
		},
		{
			name:      "search_query_filter",
			query:     url.Values{"q": {"paginate"}},
			wantCount: 1,
			wantIDs:   []string{seededTaskEntryID},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.doValidated(http.MethodGet, "/api/v1/knowledge?"+tc.query.Encode(), &owner, nil, nil, true)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			got := decodeJSON[gen.KnowledgeEntryList](t, rec)
			if len(got.Items) != tc.wantCount {
				t.Fatalf("items = %d, want %d (%+v)", len(got.Items), tc.wantCount, got.Items)
			}
			gotIDs := make(map[string]bool, len(got.Items))
			for _, item := range got.Items {
				gotIDs[item.Id] = true
			}
			for _, id := range tc.wantIDs {
				if !gotIDs[id] {
					t.Errorf("expected seeded entry %s in response, got %v", id, gotIDs)
				}
			}
			// Never leak globex entries into acme responses.
			if gotIDs[seededGlobexEntryID] {
				t.Fatalf("cross-tenant entry %s leaked into acme list", seededGlobexEntryID)
			}
		})
	}

	// Verify GET /api/v1/knowledge/{entryId} and GET /api/v1/knowledge/{entryId}/revisions.
	getRec := f.doValidated(http.MethodGet, "/api/v1/knowledge/"+seededGlobalEntryID, &owner, nil, nil, true)
	if getRec.Code != http.StatusOK {
		t.Fatalf("getKnowledgeEntry status = %d, want 200; body=%s", getRec.Code, getRec.Body.String())
	}
	entry := decodeJSON[gen.KnowledgeEntry](t, getRec)
	if entry.Id != seededGlobalEntryID || entry.Layer != gen.GlobalKnowledge || entry.Rev != 2 {
		t.Fatalf("unexpected entry: %+v", entry)
	}

	revRec := f.doValidated(http.MethodGet, "/api/v1/knowledge/"+seededGlobalEntryID+"/revisions", &owner, nil, nil, true)
	if revRec.Code != http.StatusOK {
		t.Fatalf("listKnowledgeRevisions status = %d, want 200; body=%s", revRec.Code, revRec.Body.String())
	}
	revs := decodeJSON[gen.KnowledgeRevisionList](t, revRec)
	if len(revs.Items) != 2 {
		t.Fatalf("revisions = %d, want 2", len(revs.Items))
	}
	if revs.Items[0].Rev != 2 || revs.Items[1].Rev != 1 {
		t.Fatalf("expected revisions sorted descending [2, 1], got [%d, %d]", revs.Items[0].Rev, revs.Items[1].Rev)
	}
	if revs.Items[0].Before == nil || revs.Items[1].Before != nil {
		t.Fatalf("unexpected before pointers on revisions: rev2=%v rev1=%v", revs.Items[0].Before, revs.Items[1].Before)
	}
}

// TestAC2_ApproveRejectPromoteUndoAuditAndEvents verifies AC-2 plus full
// optimistic concurrency (409), Idempotency-Key replay, secret scrubbing,
// rejection, promotion, undo, deletion, and fail-closed audit recording.
func TestAC2_ApproveRejectPromoteUndoAuditAndEvents(t *testing.T) {
	secretVal := "sk-live-super-secret-knowledge-9876543210"
	f := newTestFixture(t, contextasm.NamedSecret{Name: "crm_api_key", Value: secretVal})
	admin := principalFor(acmeAdminID, acmeAccountID, "acme")
	member := principalFor(acmeMemberID, acmeAccountID, "acme")

	// 1. AC-2 core: admin@acme.test approves seeded proposed global_knowledge entry.
	f.bus.Reset()
	approveRec := f.doValidated(
		http.MethodPost,
		"/api/v1/knowledge/"+seededProposalEntryID+"/approve",
		&admin,
		map[string]any{"expected_rev": 1},
		map[string]string{httpx.HeaderIdempotencyKey: "approve-kn004-1"},
		true,
	)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("approveKnowledgeProposal status = %d, want 200; body=%s", approveRec.Code, approveRec.Body.String())
	}
	approved := decodeJSON[gen.KnowledgeEntry](t, approveRec)
	if approved.Status != gen.KnowledgeStatusActive {
		t.Fatalf("approved.Status = %q, want active", approved.Status)
	}
	if approved.Rev != 2 {
		t.Fatalf("approved.Rev = %d, want 2", approved.Rev)
	}
	if approved.ApprovedBy == nil || *approved.ApprovedBy != acmeAdminID {
		t.Fatalf("approved.ApprovedBy = %v, want %s", approved.ApprovedBy, acmeAdminID)
	}

	// Verify knowledge.approved event emitted on Bus with typed envelope.
	events := f.bus.Events()
	if len(events) != 1 {
		t.Fatalf("bus events = %d, want 1", len(events))
	}
	if events[0].Topic != "knowledge.approved."+acmeAccountID || events[0].Envelope.Type != "knowledge.approved" {
		t.Fatalf("unexpected event topic=%q type=%q", events[0].Topic, events[0].Envelope.Type)
	}
	approvedEv, ok := events[0].Event.(*gen.KnowledgeApprovedEvent)
	if !ok {
		t.Fatalf("event type = %T, want *gen.KnowledgeApprovedEvent", events[0].Event)
	}
	if approvedEv.EntryID != seededProposalEntryID || approvedEv.Status != "active" || approvedEv.ApprovedBy != acmeAdminID {
		t.Fatalf("unexpected KnowledgeApprovedEvent: %+v", approvedEv)
	}

	// Verify hash-chained audit row written and chain verifies cleanly.
	ctx := ports.WithAccount(context.Background(), acmeAccountID)
	if err := f.auditChain.Verify(ctx, acmeAccountID); err != nil {
		t.Fatalf("auditChain.Verify failed: %v", err)
	}
	auditPage, err := f.appStore.AuditEvents().List(ctx, ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("appStore.AuditEvents().List: %v", err)
	}
	foundApproveAudit := false
	for _, row := range auditPage.Items {
		if row.Action == "knowledge.approve" && row.Target != nil && strings.Contains(*row.Target, seededProposalEntryID) {
			foundApproveAudit = true
			break
		}
	}
	if !foundApproveAudit {
		t.Fatalf("expected knowledge.approve audit row for %s; got %+v", seededProposalEntryID, auditPage.Items)
	}

	// Idempotency-Key replay returns exact cached response without re-running or conflicting.
	replayRec := f.doValidated(
		http.MethodPost,
		"/api/v1/knowledge/"+seededProposalEntryID+"/approve",
		&admin,
		map[string]any{"expected_rev": 1},
		map[string]string{httpx.HeaderIdempotencyKey: "approve-kn004-1"},
		true,
	)
	if replayRec.Code != http.StatusOK {
		t.Fatalf("idempotent replay status = %d, want 200; body=%s", replayRec.Code, replayRec.Body.String())
	}
	if len(f.bus.Events()) != 1 {
		t.Fatalf("idempotent replay emitted extra events: %d", len(f.bus.Events()))
	}

	// Re-approving an already active entry (without replay key) returns 409 conflict.
	staleApproveRec := f.doValidated(
		http.MethodPost,
		"/api/v1/knowledge/"+seededProposalEntryID+"/approve",
		&admin,
		map[string]any{"expected_rev": 2},
		nil,
		true,
	)
	if staleApproveRec.Code != http.StatusConflict {
		t.Fatalf("re-approve active entry status = %d, want 409; body=%s", staleApproveRec.Code, staleApproveRec.Body.String())
	}

	// 2. PutKnowledgeEntry with secret scrubbing + optimistic base_rev 409 conflict.
	f.bus.Reset()
	putRec := f.doValidated(
		http.MethodPut,
		"/api/v1/knowledge",
		&member,
		map[string]any{
			"layer":    "agent_knowledge",
			"scope_id": atlasBotID,
			"key":      "preferences/crm-notes",
			"title":    "CRM Export Notes",
			"content":  "Use token " + secretVal + " only via vault; never inline.",
			"summary":  "initial note with " + secretVal,
			"base_rev": 0,
			"run_id":   runID1,
		},
		nil,
		true,
	)
	if putRec.Code != http.StatusOK {
		t.Fatalf("putKnowledgeEntry create status = %d, want 200; body=%s", putRec.Code, putRec.Body.String())
	}
	created := decodeJSON[gen.KnowledgeEntry](t, putRec)
	if created.Rev != 1 || created.Status != gen.KnowledgeStatusActive {
		t.Fatalf("unexpected created entry: %+v", created)
	}
	if strings.Contains(created.Content, secretVal) {
		t.Fatalf("secret leaked in KnowledgeEntry.Content: %q", created.Content)
	}

	// Update rev 1 -> rev 2.
	updRec := f.doValidated(
		http.MethodPut,
		"/api/v1/knowledge",
		&member,
		map[string]any{
			"entry_id": created.Id,
			"layer":    "agent_knowledge",
			"scope_id": atlasBotID,
			"key":      "preferences/crm-notes",
			"content":  "Updated CRM export checklist v2.",
			"summary":  "v2 checklist",
			"base_rev": 1,
		},
		nil,
		true,
	)
	if updRec.Code != http.StatusOK {
		t.Fatalf("putKnowledgeEntry update status = %d, want 200; body=%s", updRec.Code, updRec.Body.String())
	}
	updated := decodeJSON[gen.KnowledgeEntry](t, updRec)
	if updated.Rev != 2 {
		t.Fatalf("updated.Rev = %d, want 2", updated.Rev)
	}

	// Stale base_rev=1 now yields 409 Conflict.
	conflictRec := f.doValidated(
		http.MethodPut,
		"/api/v1/knowledge",
		&member,
		map[string]any{
			"entry_id": created.Id,
			"layer":    "agent_knowledge",
			"scope_id": atlasBotID,
			"key":      "preferences/crm-notes",
			"content":  "Stale overwrite attempt",
			"base_rev": 1,
		},
		nil,
		true,
	)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("stale putKnowledgeEntry status = %d, want 409; body=%s", conflictRec.Code, conflictRec.Body.String())
	}

	// 3. UndoKnowledgeEntry restores rev 1 content as rev 3 (preserving revision history).
	undoRec := f.doValidated(
		http.MethodPost,
		"/api/v1/knowledge/"+created.Id+"/undo",
		&member,
		map[string]any{"target_rev": 1, "expected_rev": 2},
		nil,
		true,
	)
	if undoRec.Code != http.StatusOK {
		t.Fatalf("undoKnowledgeEntry status = %d, want 200; body=%s", undoRec.Code, undoRec.Body.String())
	}
	undone := decodeJSON[gen.KnowledgeEntry](t, undoRec)
	if undone.Rev != 3 || undone.Content != created.Content {
		t.Fatalf("unexpected undone entry: rev=%d content=%q want=%q", undone.Rev, undone.Content, created.Content)
	}

	// 4. PromoteKnowledgeEntry copies agent_knowledge -> global_knowledge (proposed) + audit row + knowledge.proposed event.
	f.bus.Reset()
	promRec := f.doValidated(
		http.MethodPost,
		"/api/v1/knowledge/"+created.Id+"/promote",
		&admin,
		map[string]any{"target_layer": "global_knowledge"},
		nil,
		true,
	)
	if promRec.Code != http.StatusOK {
		t.Fatalf("promoteKnowledgeEntry status = %d, want 200; body=%s", promRec.Code, promRec.Body.String())
	}
	promoted := decodeJSON[gen.KnowledgeEntry](t, promRec)
	if promoted.Layer != gen.GlobalKnowledge || promoted.Status != gen.KnowledgeStatusProposed {
		t.Fatalf("unexpected promoted entry: %+v", promoted)
	}
	if len(f.bus.Events()) != 1 || f.bus.Events()[0].Envelope.Type != "knowledge.proposed" {
		t.Fatalf("expected knowledge.proposed event on promote, got %+v", f.bus.Events())
	}

	// 5. RejectKnowledgeProposal transitions promoted proposal to rejected + scrubs reason + audit row + knowledge.updated event.
	f.bus.Reset()
	rejRec := f.doValidated(
		http.MethodPost,
		"/api/v1/knowledge/"+promoted.Id+"/reject",
		&admin,
		map[string]any{"expected_rev": promoted.Rev, "reason": "Duplicate of brand rule; drop " + secretVal},
		nil,
		true,
	)
	if rejRec.Code != http.StatusOK {
		t.Fatalf("rejectKnowledgeProposal status = %d, want 200; body=%s", rejRec.Code, rejRec.Body.String())
	}
	rejected := decodeJSON[gen.KnowledgeEntry](t, rejRec)
	if rejected.Status != gen.KnowledgeStatusRejected {
		t.Fatalf("rejected.Status = %q, want rejected", rejected.Status)
	}
	if len(f.bus.Events()) != 1 || f.bus.Events()[0].Envelope.Type != "knowledge.updated" {
		t.Fatalf("expected knowledge.updated event on reject, got %+v", f.bus.Events())
	}
	if strings.Contains(string(f.bus.Events()[0].Raw), secretVal) {
		t.Fatalf("secret leaked in knowledge.updated reject event payload")
	}

	// 6. DeleteKnowledgeEntry returns 204 + audit row + subsequent GET returns 404.
	delRec := f.doValidated(
		http.MethodDelete,
		"/api/v1/knowledge/"+promoted.Id,
		&admin,
		nil,
		nil,
		true,
	)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("deleteKnowledgeEntry status = %d, want 204; body=%s", delRec.Code, delRec.Body.String())
	}
	afterDelRec := f.doValidated(http.MethodGet, "/api/v1/knowledge/"+promoted.Id, &admin, nil, nil, true)
	if afterDelRec.Code != http.StatusNotFound {
		t.Fatalf("GET after delete status = %d, want 404", afterDelRec.Code)
	}

	// 7. Fail-closed audit unavailable returns 503 and prevents mutation.
	failHandler, err := cloudknowledge.NewHandler(cloudknowledge.Config{
		Repo:     f.capStore.Knowledge(),
		Tx:       f.capStore,
		Audit:    failingAuditSink{err: errors.New("audit db offline")},
		Enforcer: f.enforcer,
		Clock:    f.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler with failing audit: %v", err)
	}
	failRouter := chi.NewRouter()
	gen.HandlerFromMuxWithBaseURL(cloudknowledge.WrapServer(nil, failHandler), failRouter, "")
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/knowledge/"+created.Id, nil)
	req = req.WithContext(authzenforcer.WithPrincipal(req.Context(), admin))
	rec := httptest.NewRecorder()
	failRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("fail-closed audit status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	// Entry must still exist because audit failed before dispatch.
	stillThere := f.doValidated(http.MethodGet, "/api/v1/knowledge/"+created.Id, &admin, nil, nil, true)
	if stillThere.Code != http.StatusOK {
		t.Fatalf("entry should survive failed audit, got status %d", stillThere.Code)
	}
}

// TestAC3_CasbinRoleMatrixAndCrossTenantIsolation verifies AC-3:
// member@acme.test blocked (403) on approveKnowledgeProposal, rejectKnowledgeProposal,
// promoteKnowledgeEntry, deleteKnowledgeEntry, and putKnowledgeEntry/undoKnowledgeEntry
// on global_knowledge; viewer/approver/operator Casbin denials; owner@globex.test
// requesting an acme entry returns 404.
func TestAC3_CasbinRoleMatrixAndCrossTenantIsolation(t *testing.T) {
	f := newTestFixture(t)

	ownerAcme := principalFor(acmeOwnerID, acmeAccountID, "acme")
	adminAcme := principalFor(acmeAdminID, acmeAccountID, "acme")
	memberAcme := principalFor(acmeMemberID, acmeAccountID, "acme")
	viewerAcme := principalFor(acmeViewerID, acmeAccountID, "acme")
	approverAcme := principalFor(acmeApproverID, acmeAccountID, "acme")
	operator := principalFor(operatorUserID, acmeAccountID, "acme")
	ownerGlobex := principalFor(globexOwnerID, globexAccountID, "globex")

	// Member 403 checks (AC-3 explicit requirements).
	memberForbidden := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{
			name:   "member_approve_proposal",
			method: http.MethodPost,
			path:   "/api/v1/knowledge/" + seededProposalEntryID + "/approve",
			body:   map[string]any{"expected_rev": 1},
		},
		{
			name:   "member_reject_proposal",
			method: http.MethodPost,
			path:   "/api/v1/knowledge/" + seededProposalEntryID + "/reject",
			body:   map[string]any{"expected_rev": 1, "reason": "nope"},
		},
		{
			name:   "member_promote_entry",
			method: http.MethodPost,
			path:   "/api/v1/knowledge/" + seededAgentEntryID + "/promote",
			body:   map[string]any{"target_layer": "global_knowledge"},
		},
		{
			name:   "member_delete_entry",
			method: http.MethodDelete,
			path:   "/api/v1/knowledge/" + seededAgentEntryID,
		},
		{
			name:   "member_put_global_knowledge",
			method: http.MethodPut,
			path:   "/api/v1/knowledge",
			body: map[string]any{
				"layer":    "global_knowledge",
				"key":      "brand/member-attempt",
				"content":  "Members cannot write global_knowledge directly",
				"base_rev": 0,
			},
		},
		{
			name:   "member_undo_global_knowledge",
			method: http.MethodPost,
			path:   "/api/v1/knowledge/" + seededGlobalEntryID + "/undo",
			body:   map[string]any{"target_rev": 1},
		},
	}
	for _, tc := range memberForbidden {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.doValidated(tc.method, tc.path, &memberAcme, tc.body, nil, true)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
			}
		})
	}

	// Viewer: reads allowed (200), writes denied (403).
	t.Run("viewer_read_allowed_write_denied", func(t *testing.T) {
		if rec := f.doValidated(http.MethodGet, "/api/v1/knowledge", &viewerAcme, nil, nil, true); rec.Code != http.StatusOK {
			t.Fatalf("viewer list status = %d, want 200", rec.Code)
		}
		if rec := f.doValidated(http.MethodGet, "/api/v1/knowledge/"+seededGlobalEntryID, &viewerAcme, nil, nil, true); rec.Code != http.StatusOK {
			t.Fatalf("viewer get status = %d, want 200", rec.Code)
		}
		if rec := f.doValidated(http.MethodPut, "/api/v1/knowledge", &viewerAcme, map[string]any{
			"layer": "agent_knowledge", "scope_id": atlasBotID, "key": "k", "content": "c", "base_rev": 0,
		}, nil, true); rec.Code != http.StatusForbidden {
			t.Fatalf("viewer put status = %d, want 403", rec.Code)
		}
	})

	// Approver and Operator: denied (403) on knowledge operations.
	for name, p := range map[string]authzenforcer.Principal{
		"approver": approverAcme,
		"operator": operator,
	} {
		t.Run(name+"_denied", func(t *testing.T) {
			if rec := f.doValidated(http.MethodGet, "/api/v1/knowledge", &p, nil, nil, true); rec.Code != http.StatusForbidden {
				t.Fatalf("%s list status = %d, want 403", name, rec.Code)
			}
		})
	}

	// Owner and Admin allowed on direct global_knowledge writes.
	for name, p := range map[string]authzenforcer.Principal{
		"owner": ownerAcme,
		"admin": adminAcme,
	} {
		t.Run(name+"_direct_global_write_allowed", func(t *testing.T) {
			rec := f.doValidated(http.MethodPut, "/api/v1/knowledge", &p, map[string]any{
				"layer":    "global_knowledge",
				"key":      "policy/allowed-" + name,
				"content":  "Authorized direct global write by " + name,
				"base_rev": 0,
			}, nil, true)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s direct global write status = %d, want 200; body=%s", name, rec.Code, rec.Body.String())
			}
		})
	}

	// Cross-tenant isolation: owner@globex.test requesting acme entries ALWAYS returns 404.
	crossTenantCases := []struct {
		name    string
		method  string
		path    string
		body    any
		headers map[string]string
	}{
		{"globex_get_acme_entry", http.MethodGet, "/api/v1/knowledge/" + seededGlobalEntryID, nil, nil},
		{"globex_revisions_acme_entry", http.MethodGet, "/api/v1/knowledge/" + seededGlobalEntryID + "/revisions", nil, nil},
		{"globex_delete_acme_entry", http.MethodDelete, "/api/v1/knowledge/" + seededGlobalEntryID, nil, nil},
		{"globex_approve_acme_proposal", http.MethodPost, "/api/v1/knowledge/" + seededProposalEntryID + "/approve", map[string]any{"expected_rev": 1}, nil},
		{"globex_reject_acme_proposal", http.MethodPost, "/api/v1/knowledge/" + seededProposalEntryID + "/reject", map[string]any{"expected_rev": 1}, nil},
		{"globex_promote_acme_entry", http.MethodPost, "/api/v1/knowledge/" + seededAgentEntryID + "/promote", map[string]any{"target_layer": "global_knowledge"}, nil},
		{"globex_undo_acme_entry", http.MethodPost, "/api/v1/knowledge/" + seededGlobalEntryID + "/undo", map[string]any{"target_rev": 1}, nil},
		{"globex_put_acme_entry_by_id", http.MethodPut, "/api/v1/knowledge", map[string]any{
			"entry_id": seededAgentEntryID,
			"layer":    "agent_knowledge",
			"scope_id": atlasBotID,
			"key":      "preferences/summary-style",
			"content":  "cross tenant tamper",
			"base_rev": 1,
		}, nil},
		{"globex_explicit_header_target_acme", http.MethodGet, "/api/v1/knowledge", nil, map[string]string{
			authzenforcer.HeaderTargetAccount: acmeAccountID,
		}},
	}
	for _, tc := range crossTenantCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.doValidated(tc.method, tc.path, &ownerGlobex, tc.body, tc.headers, true)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("cross-tenant %s status = %d, want 404; body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Unauthenticated request returns 401.
	t.Run("unauthenticated_401", func(t *testing.T) {
		rec := f.doValidated(http.MethodGet, "/api/v1/knowledge", nil, nil, nil, false)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
		}
	})

	// Missing enforcer fails closed with 503.
	t.Run("missing_enforcer_503", func(t *testing.T) {
		noEnfHandler, err := cloudknowledge.NewHandler(cloudknowledge.Config{
			Repo:  f.capStore.Knowledge(),
			Clock: f.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler without enforcer: %v", err)
		}
		r := chi.NewRouter()
		gen.HandlerFromMuxWithBaseURL(cloudknowledge.WrapServer(nil, noEnfHandler), r, "")
		req := httptest.NewRequest(http.MethodGet, "/api/v1/knowledge", nil)
		req = req.WithContext(authzenforcer.WithPrincipal(req.Context(), ownerAcme))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("missing enforcer status = %d, want 503", rec.Code)
		}
	})
}

// TestAC4_WireAppComposesOnCloudAppAndStructuredLogsOmitSecrets verifies AC-4:
// WireApp composes cleanly onto cloudapp.App alongside cloudmemory.WireApp,
// and structured cap.cap_knowledge_api logs emit required fields while never
// leaking secrets, entry content, or caller email on auth refusal.
func TestAC4_WireAppComposesOnCloudAppAndStructuredLogsOmitSecrets(t *testing.T) {
	f := newTestFixture(t)
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	a := &cloudapp.App{
		Config:   cloudapp.Config{Role: cloudapp.RoleAPI, MaxBodyBytes: httpx.DefaultMaxBodyBytes},
		Logger:   logger,
		Clock:    f.clock,
		Repos:    cloudapp.NewRepos(),
		Bus:      f.bus,
		Enforcer: f.enforcer,
	}
	a.Repos.Register("core.store", f.coreStore)
	a.Repos.Register(capabilities.RepoNameKnowledgeEntries, f.capStore.Knowledge())

	cloudmemory.WireApp(a)
	cloudknowledge.WireApp(a)

	if a.Server == nil {
		t.Fatal("expected WireApp to install a.Server")
	}
	if _, ok := a.Repos.Lookup("api.knowledge"); !ok {
		t.Fatal("expected WireApp to register api.knowledge")
	}

	router := chi.NewRouter()
	gen.HandlerFromMuxWithBaseURL(a.Server, router, "")

	owner := principalFor(acmeOwnerID, acmeAccountID, "acme")
	secretSnippet := "SECRET-BODY-TOKEN-NEVER-LOG-778899"

	// Put an entry through the wired cloud server.
	putBody, _ := json.Marshal(map[string]any{
		"layer":    "agent_knowledge",
		"scope_id": atlasBotID,
		"key":      "wire/check",
		"content":  "Sensitive body " + secretSnippet,
		"base_rev": 0,
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/knowledge", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq = putReq.WithContext(authzenforcer.WithPrincipal(putReq.Context(), owner))
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("wired putKnowledgeEntry status = %d, want 200; body=%s", putRec.Code, putRec.Body.String())
	}

	// Trigger a refusal log as member@acme.test and verify no email or content leaks.
	member := principalFor(acmeMemberID, acmeAccountID, "acme")
	denyReq := httptest.NewRequest(http.MethodDelete, "/api/v1/knowledge/"+seededGlobalEntryID, nil)
	denyReq = denyReq.WithContext(authzenforcer.WithPrincipal(denyReq.Context(), member))
	denyRec := httptest.NewRecorder()
	router.ServeHTTP(denyRec, denyReq)
	if denyRec.Code != http.StatusForbidden {
		t.Fatalf("wired member delete status = %d, want 403", denyRec.Code)
	}

	// Also verify delegated cloudmemory route still works when composed under knowledgeServer!
	memReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	memReq = memReq.WithContext(authzenforcer.WithPrincipal(memReq.Context(), owner))
	memRec := httptest.NewRecorder()
	router.ServeHTTP(memRec, memReq)
	if memRec.Code != http.StatusOK {
		t.Fatalf("composed getSharedMemory status = %d, want 200; body=%s", memRec.Code, memRec.Body.String())
	}

	logs := logBuf.String()
	if !strings.Contains(logs, fmt.Sprintf(`"msg":"%s"`, cloudknowledge.EventCapKnowledgeAPI)) {
		t.Fatalf("expected structured %s log lines, got:\n%s", cloudknowledge.EventCapKnowledgeAPI, logs)
	}
	for _, forbidden := range []string{secretSnippet, "member@acme.test", "owner@acme.test", "Sensitive body"} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("structured logs leaked forbidden string %q:\n%s", forbidden, logs)
		}
	}
}

type countingUnrelatedTx struct {
	inner ports.Tx
	calls atomic.Int64
}

func (c *countingUnrelatedTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	c.calls.Add(1)
	if c.inner != nil {
		return c.inner.InTx(ctx, fn)
	}
	return fn(ctx)
}

// TestRegression_WireAppBindsMatchingCapabilitiesTx verifies Round 1 Bugbot #1:
// WireApp must bind the matching *capabilities.Store transaction runner instead
// of an unrelated store's a.Tx (e.g. corestore / mcpskills), avoiding SQLite
// single-connection deadlocks and cross-connection non-atomic writes.
func TestRegression_WireAppBindsMatchingCapabilitiesTx(t *testing.T) {
	runWiredMutations := func(t *testing.T, router http.Handler, owner authzenforcer.Principal, keyPrefix string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		putRaw, _ := json.Marshal(map[string]any{
			"layer":    "global_knowledge",
			"key":      keyPrefix + "/proposal",
			"content":  "v1 proposed content",
			"status":   "proposed",
			"base_rev": 0,
		})
		putReq := httptest.NewRequestWithContext(ctx, http.MethodPut, "/api/v1/knowledge", bytes.NewReader(putRaw))
		putReq.Header.Set("Content-Type", "application/json")
		putReq = putReq.WithContext(authzenforcer.WithPrincipal(putReq.Context(), owner))
		putRec := httptest.NewRecorder()
		router.ServeHTTP(putRec, putReq)
		if putRec.Code != http.StatusOK {
			t.Fatalf("wired put status = %d, want 200; body=%s", putRec.Code, putRec.Body.String())
		}
		var created gen.KnowledgeEntry
		if err := json.Unmarshal(putRec.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal put: %v", err)
		}

		appRaw, _ := json.Marshal(map[string]any{"expected_rev": created.Rev})
		appReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/knowledge/"+created.Id+"/approve", bytes.NewReader(appRaw))
		appReq.Header.Set("Content-Type", "application/json")
		appReq = appReq.WithContext(authzenforcer.WithPrincipal(appReq.Context(), owner))
		appRec := httptest.NewRecorder()
		router.ServeHTTP(appRec, appReq)
		if appRec.Code != http.StatusOK {
			t.Fatalf("wired approve status = %d, want 200; body=%s", appRec.Code, appRec.Body.String())
		}
		var approved gen.KnowledgeEntry
		if err := json.Unmarshal(appRec.Body.Bytes(), &approved); err != nil {
			t.Fatalf("unmarshal approve: %v", err)
		}

		undoRaw, _ := json.Marshal(map[string]any{"target_rev": 1, "expected_rev": approved.Rev})
		undoReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/knowledge/"+created.Id+"/undo", bytes.NewReader(undoRaw))
		undoReq.Header.Set("Content-Type", "application/json")
		undoReq = undoReq.WithContext(authzenforcer.WithPrincipal(undoReq.Context(), owner))
		undoRec := httptest.NewRecorder()
		router.ServeHTTP(undoRec, undoReq)
		if undoRec.Code != http.StatusOK {
			t.Fatalf("wired undo status = %d, want 200; body=%s", undoRec.Code, undoRec.Body.String())
		}
	}

	t.Run("unrelated_tx_with_registered_cap_repo", func(t *testing.T) {
		f := newTestFixture(t)
		unrelatedTx := &countingUnrelatedTx{inner: f.coreStore}
		a := &cloudapp.App{
			Config:   cloudapp.Config{Role: cloudapp.RoleAPI, MaxBodyBytes: httpx.DefaultMaxBodyBytes},
			Logger:   slog.New(slog.DiscardHandler),
			Clock:    f.clock,
			Repos:    cloudapp.NewRepos(),
			Tx:       unrelatedTx,
			Bus:      f.bus,
			Enforcer: f.enforcer,
		}
		a.Repos.Register("core.store", f.coreStore)
		a.Repos.Register(capabilities.RepoNameKnowledgeEntries, f.capStore.Knowledge())
		cloudknowledge.WireApp(a)

		r := chi.NewRouter()
		gen.HandlerFromMuxWithBaseURL(a.Server, r, "")
		runWiredMutations(t, r, principalFor(acmeOwnerID, acmeAccountID, "acme"), "tx/reg")

		if got := unrelatedTx.calls.Load(); got != 0 {
			t.Fatalf("unrelated a.Tx was invoked %d times, want 0", got)
		}
	})

	t.Run("unrelated_tx_without_registered_cap_repo", func(t *testing.T) {
		f := newTestFixture(t)
		unrelatedTx := &countingUnrelatedTx{inner: f.coreStore}
		a := &cloudapp.App{
			Config:   cloudapp.Config{Role: cloudapp.RoleAPI, MaxBodyBytes: httpx.DefaultMaxBodyBytes},
			Logger:   slog.New(slog.DiscardHandler),
			Clock:    f.clock,
			Repos:    cloudapp.NewRepos(),
			Tx:       unrelatedTx,
			Bus:      f.bus,
			Enforcer: f.enforcer,
		}
		a.Repos.Register("core.store", f.coreStore)
		cloudknowledge.WireApp(a)

		r := chi.NewRouter()
		gen.HandlerFromMuxWithBaseURL(a.Server, r, "")
		runWiredMutations(t, r, principalFor(acmeOwnerID, acmeAccountID, "acme"), "tx/unreg")

		if got := unrelatedTx.calls.Load(); got != 0 {
			t.Fatalf("unrelated a.Tx was invoked %d times, want 0", got)
		}
	})

	t.Run("registered_cap_repo_without_core_store_ignores_unrelated_tx", func(t *testing.T) {
		f := newTestFixture(t)
		unrelatedTx := &countingUnrelatedTx{inner: f.coreStore}
		a := &cloudapp.App{
			Config:   cloudapp.Config{Role: cloudapp.RoleAPI, MaxBodyBytes: httpx.DefaultMaxBodyBytes},
			Logger:   slog.New(slog.DiscardHandler),
			Clock:    f.clock,
			Repos:    cloudapp.NewRepos(),
			Tx:       unrelatedTx,
			Bus:      f.bus,
			Enforcer: f.enforcer,
		}
		a.Repos.Register(capabilities.RepoNameKnowledgeEntries, f.capStore.Knowledge())
		cloudknowledge.WireApp(a)

		r := chi.NewRouter()
		gen.HandlerFromMuxWithBaseURL(a.Server, r, "")
		runWiredMutations(t, r, principalFor(acmeOwnerID, acmeAccountID, "acme"), "tx/nocore")

		if got := unrelatedTx.calls.Load(); got != 0 {
			t.Fatalf("unrelated a.Tx was invoked %d times, want 0", got)
		}
	})

	t.Run("matching_cap_store_tx_reused", func(t *testing.T) {
		f := newTestFixture(t)
		a := &cloudapp.App{
			Config:   cloudapp.Config{Role: cloudapp.RoleAPI, MaxBodyBytes: httpx.DefaultMaxBodyBytes},
			Logger:   slog.New(slog.DiscardHandler),
			Clock:    f.clock,
			Repos:    cloudapp.NewRepos(),
			Tx:       f.capStore,
			Bus:      f.bus,
			Enforcer: f.enforcer,
		}
		a.Repos.Register(capabilities.RepoNameKnowledgeEntries, f.capStore.Knowledge())
		cloudknowledge.WireApp(a)

		r := chi.NewRouter()
		gen.HandlerFromMuxWithBaseURL(a.Server, r, "")
		runWiredMutations(t, r, principalFor(acmeOwnerID, acmeAccountID, "acme"), "tx/match")
	})
}

// TestRegression_NonULIDPrincipalOmitsInvalidApprovedBy verifies Round 1 Bugbot #2:
// API key (`key:...`) and other non-ULID principals without a user ULID must
// never persist truncated or `"unknown"` strings into `knowledge_entries.approved_by`;
// valid user ULIDs are resolved and persisted, otherwise `approved_by` stays nil/omitted
// so responses always satisfy the OpenAPI ULID schema.
func TestRegression_NonULIDPrincipalOmitsInvalidApprovedBy(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acmeAccountID)

	apiKeyOnly := authzenforcer.Principal{
		Subject:     "key:01J000000000000000000KEY01",
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	apiKeyWithUser := authzenforcer.Principal{
		Subject:     "key:01J000000000000000000KEY02",
		UserID:      acmeAdminID,
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	servicePrincipal := authzenforcer.Principal{
		Subject:     "service:ci-automation",
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}

	for _, sub := range []string{apiKeyOnly.Subject, apiKeyWithUser.Subject, servicePrincipal.Subject} {
		if _, err := f.enforcer.AddGroupingPolicy(ctx, sub, "role:admin", authzenforcer.DomainForAccount(acmeAccountID)); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", sub, err)
		}
	}

	// 1. API key without UserID writes active global_knowledge entry -> approved_by omitted and NULL in DB.
	putRec := f.doValidated(http.MethodPut, "/api/v1/knowledge", &apiKeyOnly, map[string]any{
		"layer":    "global_knowledge",
		"key":      "apikey/global-rule",
		"content":  "API key authored rule",
		"base_rev": 0,
	}, nil, true)
	if putRec.Code != http.StatusOK {
		t.Fatalf("apiKeyOnly put status = %d, want 200; body=%s", putRec.Code, putRec.Body.String())
	}
	putEntry := decodeJSON[gen.KnowledgeEntry](t, putRec)
	if putEntry.ApprovedBy != nil {
		t.Fatalf("expected nil approved_by for apiKeyOnly PUT, got %q", *putEntry.ApprovedBy)
	}
	if putEntry.UpdatedBy != "system:"+apiKeyOnly.Subject {
		t.Fatalf("updated_by = %q, want %q", putEntry.UpdatedBy, "system:"+apiKeyOnly.Subject)
	}
	dbPut, err := f.capStore.Knowledge().Get(acctCtx, putEntry.Id)
	if err != nil {
		t.Fatalf("DB Get putEntry: %v", err)
	}
	if dbPut.ApprovedBy != nil {
		t.Fatalf("persisted DB approved_by = %q, want nil", *dbPut.ApprovedBy)
	}

	// 2. API key without UserID approves seeded proposal -> status active, approved_by nil/omitted, event emitted.
	f.bus.Reset()
	appRec := f.doValidated(http.MethodPost, "/api/v1/knowledge/"+seededProposalEntryID+"/approve", &apiKeyOnly, map[string]any{
		"expected_rev": 1,
	}, nil, true)
	if appRec.Code != http.StatusOK {
		t.Fatalf("apiKeyOnly approve status = %d, want 200; body=%s", appRec.Code, appRec.Body.String())
	}
	approved := decodeJSON[gen.KnowledgeEntry](t, appRec)
	if approved.Status != gen.KnowledgeStatusActive || approved.ApprovedBy != nil {
		t.Fatalf("unexpected approved entry: status=%s approved_by=%v", approved.Status, approved.ApprovedBy)
	}
	dbApproved, err := f.capStore.Knowledge().Get(acctCtx, seededProposalEntryID)
	if err != nil {
		t.Fatalf("DB Get approved: %v", err)
	}
	if dbApproved.ApprovedBy != nil {
		t.Fatalf("persisted DB approved_by after API-key approve = %q, want nil", *dbApproved.ApprovedBy)
	}
	evs := f.bus.Events()
	if len(evs) != 1 {
		t.Fatalf("expected 1 approved event, got %d", len(evs))
	}
	appEv, ok := evs[0].Event.(*gen.KnowledgeApprovedEvent)
	if !ok {
		t.Fatalf("event type = %T, want *gen.KnowledgeApprovedEvent", evs[0].Event)
	}
	if appEv.ApprovedBy != "" {
		t.Fatalf("expected empty approved_by in KnowledgeApprovedEvent for non-ULID key, got %q", appEv.ApprovedBy)
	}
	if appEv.Actor != "system:"+apiKeyOnly.Subject {
		t.Fatalf("event actor = %q, want %q", appEv.Actor, "system:"+apiKeyOnly.Subject)
	}

	// 3. API key without UserID rejects a proposal -> succeeds without char(26) truncation failure.
	propRec := f.doValidated(http.MethodPut, "/api/v1/knowledge", &apiKeyOnly, map[string]any{
		"layer":    "global_knowledge",
		"key":      "apikey/reject-me",
		"content":  "Pending proposal",
		"status":   "proposed",
		"base_rev": 0,
	}, nil, true)
	if propRec.Code != http.StatusOK {
		t.Fatalf("create proposal status = %d, want 200; body=%s", propRec.Code, propRec.Body.String())
	}
	propEntry := decodeJSON[gen.KnowledgeEntry](t, propRec)
	rejRec := f.doValidated(http.MethodPost, "/api/v1/knowledge/"+propEntry.Id+"/reject", &apiKeyOnly, map[string]any{
		"expected_rev": propEntry.Rev,
		"reason":       "Outdated policy",
	}, nil, true)
	if rejRec.Code != http.StatusOK {
		t.Fatalf("apiKeyOnly reject status = %d, want 200; body=%s", rejRec.Code, rejRec.Body.String())
	}
	rejected := decodeJSON[gen.KnowledgeEntry](t, rejRec)
	if rejected.Status != gen.KnowledgeStatusRejected || rejected.ApprovedBy != nil {
		t.Fatalf("unexpected rejected entry: status=%s approved_by=%v", rejected.Status, rejected.ApprovedBy)
	}

	// 4. Non-ULID service principal leaves approved_by nil (never writes "unknown").
	svcRec := f.doValidated(http.MethodPut, "/api/v1/knowledge", &servicePrincipal, map[string]any{
		"layer":    "task_knowledge",
		"scope_id": "routine/ci-sync",
		"key":      "service/note",
		"content":  "Service authored note",
		"base_rev": 0,
	}, nil, true)
	if svcRec.Code != http.StatusOK {
		t.Fatalf("servicePrincipal put status = %d, want 200; body=%s", svcRec.Code, svcRec.Body.String())
	}
	svcEntry := decodeJSON[gen.KnowledgeEntry](t, svcRec)
	if svcEntry.ApprovedBy != nil {
		t.Fatalf("expected nil approved_by for non-ULID service principal, got %q", *svcEntry.ApprovedBy)
	}

	// 5. API key WITH valid UserID ULID persists that valid ULID into approved_by on PUT and approve.
	prop2Rec := f.doValidated(http.MethodPut, "/api/v1/knowledge", &apiKeyOnly, map[string]any{
		"layer":    "global_knowledge",
		"key":      "apikey/approve-with-user",
		"content":  "Proposal to approve by user-backed key",
		"status":   "proposed",
		"base_rev": 0,
	}, nil, true)
	if prop2Rec.Code != http.StatusOK {
		t.Fatalf("create prop2 status = %d, want 200; body=%s", prop2Rec.Code, prop2Rec.Body.String())
	}
	prop2 := decodeJSON[gen.KnowledgeEntry](t, prop2Rec)
	app2Rec := f.doValidated(http.MethodPost, "/api/v1/knowledge/"+prop2.Id+"/approve", &apiKeyWithUser, map[string]any{
		"expected_rev": prop2.Rev,
	}, nil, true)
	if app2Rec.Code != http.StatusOK {
		t.Fatalf("apiKeyWithUser approve status = %d, want 200; body=%s", app2Rec.Code, app2Rec.Body.String())
	}
	approved2 := decodeJSON[gen.KnowledgeEntry](t, app2Rec)
	if approved2.ApprovedBy == nil || *approved2.ApprovedBy != acmeAdminID {
		t.Fatalf("expected approved_by=%q for user-backed key, got %v", acmeAdminID, approved2.ApprovedBy)
	}
}

// TestRegression_PutKnowledgeEntryForwardsBotIDOnNonAgentLayers verifies Round 1 Bugbot #3:
// PutKnowledgeEntry forwards body.BotId as SourceBotID on task_knowledge and
// global_knowledge so source_bot_id is persisted, returned in HTTP responses,
// emitted in AsyncAPI events, and logged.
func TestRegression_PutKnowledgeEntryForwardsBotIDOnNonAgentLayers(t *testing.T) {
	f := newTestFixture(t)
	owner := principalFor(acmeOwnerID, acmeAccountID, "acme")

	cases := []struct {
		name      string
		body      map[string]any
		wantEvent string
	}{
		{
			name: "task_knowledge_active",
			body: map[string]any{
				"layer":    "task_knowledge",
				"scope_id": "routine/nightly-sync",
				"key":      "bot-origin/task-tip",
				"content":  "Batch webhook retries by 50.",
				"bot_id":   atlasBotID,
				"run_id":   runID1,
				"base_rev": 0,
			},
			wantEvent: "knowledge.updated",
		},
		{
			name: "global_knowledge_active",
			body: map[string]any{
				"layer":    "global_knowledge",
				"key":      "bot-origin/global-active",
				"content":  "Escalate P1 within 15 minutes.",
				"bot_id":   atlasBotID,
				"run_id":   runID1,
				"base_rev": 0,
			},
			wantEvent: "knowledge.updated",
		},
		{
			name: "global_knowledge_proposed",
			body: map[string]any{
				"layer":    "global_knowledge",
				"key":      "bot-origin/global-proposed",
				"content":  "Prefer RFC 9457 problem payloads.",
				"status":   "proposed",
				"bot_id":   atlasBotID,
				"run_id":   runID1,
				"base_rev": 0,
			},
			wantEvent: "knowledge.proposed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f.bus.Reset()
			beforeLogs := f.logBuf.String()

			rec := f.doValidated(http.MethodPut, "/api/v1/knowledge", &owner, tc.body, nil, true)
			if rec.Code != http.StatusOK {
				t.Fatalf("PUT status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			putEntry := decodeJSON[gen.KnowledgeEntry](t, rec)
			if putEntry.SourceBotId == nil || *putEntry.SourceBotId != atlasBotID {
				t.Fatalf("PUT response source_bot_id = %v, want %q", putEntry.SourceBotId, atlasBotID)
			}
			if putEntry.SourceRunId == nil || *putEntry.SourceRunId != runID1 {
				t.Fatalf("PUT response source_run_id = %v, want %q", putEntry.SourceRunId, runID1)
			}

			// Verify persisted row via GET.
			getRec := f.doValidated(http.MethodGet, "/api/v1/knowledge/"+putEntry.Id, &owner, nil, nil, true)
			if getRec.Code != http.StatusOK {
				t.Fatalf("GET status = %d, want 200; body=%s", getRec.Code, getRec.Body.String())
			}
			gotEntry := decodeJSON[gen.KnowledgeEntry](t, getRec)
			if gotEntry.SourceBotId == nil || *gotEntry.SourceBotId != atlasBotID {
				t.Fatalf("GET persisted source_bot_id = %v, want %q", gotEntry.SourceBotId, atlasBotID)
			}

			// Verify emitted AsyncAPI event carries bot_id in envelope and payload.
			evs := f.bus.Events()
			if len(evs) != 1 {
				t.Fatalf("expected 1 event, got %d", len(evs))
			}
			if evs[0].Envelope.Type != tc.wantEvent {
				t.Fatalf("event type = %q, want %q", evs[0].Envelope.Type, tc.wantEvent)
			}
			if evs[0].Envelope.BotID != atlasBotID {
				t.Fatalf("envelope bot_id = %q, want %q", evs[0].Envelope.BotID, atlasBotID)
			}
			switch payload := evs[0].Event.(type) {
			case *gen.KnowledgeUpdatedEvent:
				if payload.BotID != atlasBotID {
					t.Fatalf("KnowledgeUpdatedEvent.BotID = %q, want %q", payload.BotID, atlasBotID)
				}
			case *gen.KnowledgeProposedEvent:
				if payload.BotID != atlasBotID {
					t.Fatalf("KnowledgeProposedEvent.BotID = %q, want %q", payload.BotID, atlasBotID)
				}
			default:
				t.Fatalf("unexpected event payload type %T", evs[0].Event)
			}

			// Verify structured log line includes bot_id.
			newLogs := strings.TrimPrefix(f.logBuf.String(), beforeLogs)
			wantLogFragment := fmt.Sprintf(`"bot_id":"%s"`, atlasBotID)
			if !strings.Contains(newLogs, wantLogFragment) {
				t.Fatalf("expected structured log to contain %s, got:\n%s", wantLogFragment, newLogs)
			}
		})
	}
}

// TestRegression_ConflictResponsesReportAccuratePointerAndStatusDetail verifies
// Round 1 Bugbot #4: conflict responses emit `/expected_rev` on approve/reject/undo,
// `/base_rev` on put, and `/status` with accurate status detail when approving or
// rejecting a non-proposed entry (even when expected_rev == current rev).
func TestRegression_ConflictResponsesReportAccuratePointerAndStatusDetail(t *testing.T) {
	f := newTestFixture(t)
	owner := principalFor(acmeOwnerID, acmeAccountID, "acme")

	assertProblem := func(t *testing.T, rec *httptest.ResponseRecorder, wantPointer, wantDetailSubstr string) {
		t.Helper()
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("unmarshal problem: %v; body=%s", err, rec.Body.String())
		}
		if prob.Pointer != wantPointer {
			t.Fatalf("problem.pointer = %q, want %q; detail=%q", prob.Pointer, wantPointer, prob.Detail)
		}
		if !strings.Contains(prob.Detail, wantDetailSubstr) {
			t.Fatalf("problem.detail = %q, want substring %q", prob.Detail, wantDetailSubstr)
		}
	}

	// 1. putKnowledgeEntry stale base_rev -> /base_rev (seededGlobalEntryID is at rev 2).
	putConflict := f.doValidated(http.MethodPut, "/api/v1/knowledge", &owner, map[string]any{
		"entry_id": seededGlobalEntryID,
		"layer":    "global_knowledge",
		"key":      "brand/reporting-rules",
		"content":  "Stale overwrite",
		"base_rev": 1,
	}, nil, true)
	assertProblem(t, putConflict, "/base_rev", "expected rev 1, current rev is 2")

	// 2. undoKnowledgeEntry stale expected_rev -> /expected_rev (seededGlobalEntryID is at rev 2).
	undoConflict := f.doValidated(http.MethodPost, "/api/v1/knowledge/"+seededGlobalEntryID+"/undo", &owner, map[string]any{
		"target_rev":   1,
		"expected_rev": 1,
	}, nil, true)
	assertProblem(t, undoConflict, "/expected_rev", "expected rev 1, current rev is 2")

	// 3. approveKnowledgeProposal on proposed entry with stale expected_rev -> /expected_rev.
	appRevConflict := f.doValidated(http.MethodPost, "/api/v1/knowledge/"+seededProposalEntryID+"/approve", &owner, map[string]any{
		"expected_rev": 99,
	}, nil, true)
	assertProblem(t, appRevConflict, "/expected_rev", "expected rev 99, current rev is 1")

	// 4. rejectKnowledgeProposal on proposed entry with stale expected_rev -> /expected_rev.
	rejRevConflict := f.doValidated(http.MethodPost, "/api/v1/knowledge/"+seededProposalEntryID+"/reject", &owner, map[string]any{
		"expected_rev": 99,
		"reason":       "wrong rev",
	}, nil, true)
	assertProblem(t, rejRevConflict, "/expected_rev", "expected rev 99, current rev is 1")

	// 5. approveKnowledgeProposal on active entry with MATCHING expected_rev == cur.Rev (2) -> /status.
	appStatusConflict := f.doValidated(http.MethodPost, "/api/v1/knowledge/"+seededGlobalEntryID+"/approve", &owner, map[string]any{
		"expected_rev": 2,
	}, nil, true)
	assertProblem(t, appStatusConflict, "/status", `entry status is "active", expected "proposed"`)

	// 6. rejectKnowledgeProposal on active entry with MATCHING expected_rev == cur.Rev (2) -> /status.
	rejStatusConflict := f.doValidated(http.MethodPost, "/api/v1/knowledge/"+seededGlobalEntryID+"/reject", &owner, map[string]any{
		"expected_rev": 2,
		"reason":       "already active",
	}, nil, true)
	assertProblem(t, rejStatusConflict, "/status", `entry status is "active", expected "proposed"`)
}
