// Package audit_test verifies API-AUDIT acceptance criteria (AC-1..AC-7).
// Ticket: API-AUDIT
package audit_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudaudit "github.com/hugo-ai/hugo/internal/cloud/api/audit"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiharness "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	testSigningKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000006"

	acmeBotAtlasID   = "01J00000000000000000000100"
	acmeBotHelperID  = "01J00000000000000000000101"
	globexBotID      = "01J00000000000000000000200"
	acmeRunOneID     = "01J00000000000000000000300"
	acmeRunTwoID     = "01J00000000000000000000301"
	globexRunOneID   = "01J00000000000000000000400"
	acmeAuditEvent01 = "01J00000000000000000001001"
	acmeAuditEvent02 = "01J00000000000000000001002"
	acmeAuditEvent03 = "01J00000000000000000001003"
	globexAuditEvt01 = "01J00000000000000000002001"
)

type testStack struct {
	store     *corestore.Store
	appStore  *approvals.Store
	enf       *enforcer.Enforcer
	router    chi.Router
	clock     *fakes.FakeClock
	logBuf    *bytes.Buffer
	tokenFor  func(t *testing.T, email, acctSlug string) string
	closeFunc func()
}

func sp(s string) *string { return &s }

func newTestStack(t *testing.T) *testStack {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dbPath := filepath.Join(t.TempDir(), "audit_test.db")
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
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	// Seed bots rows for cross-tenant bot_id lookup checks.
	if err := store.DB().Exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, '', '{}', 'local', 'normal', 0, 1, ?), (?, ?, ?, '', '{}', 'local', 'normal', 0, 1, ?), (?, ?, ?, '', '{}', 'local', 'normal', 0, 1, ?)`,
		acmeBotAtlasID, acmeAccountID, "Atlas", clk.Now(),
		acmeBotHelperID, acmeAccountID, "Helper", clk.Now(),
		globexBotID, globexAccountID, "GlobexBot", clk.Now(),
	).Error; err != nil {
		t.Fatalf("seed bots: %v", err)
	}

	// Seed accounts, users, memberships, and Casbin policies.
	now := clk.Now().UTC().Truncate(time.Microsecond)
	if err := store.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Slug: "acme", Name: "Acme Robotics", PlanID: "pro", CreatedAt: now}); err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	if err := store.Accounts().Put(ctx, corestore.Account{ID: globexAccountID, Slug: "globex", Name: "Globex Corp", PlanID: "pro", CreatedAt: now}); err != nil {
		t.Fatalf("seed globex account: %v", err)
	}

	users := []struct {
		id, email, name, acctID, role string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme", acmeAccountID, "owner"},
		{acmeAdminID, "admin@acme.test", "Admin Acme", acmeAccountID, "admin"},
		{acmeMemberID, "member@acme.test", "Member Acme", acmeAccountID, "member"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme", acmeAccountID, "viewer"},
		{acmeApproverID, "approver@acme.test", "Approver Acme", acmeAccountID, "approver"},
		{globexOwnerID, "owner@globex.test", "Owner Globex", globexAccountID, "owner"},
	}

	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault policy.csv: %v", err)
	}
	for _, u := range users {
		displayName := u.name
		if err := store.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: &displayName,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
		if err := store.DB().Exec(
			`INSERT INTO casbin_rule (ptype, v0, v1, v2) VALUES ('g', ?, ?, ?)`,
			"user:"+u.id, "role:"+u.role, "acct:"+u.acctID,
		).Error; err != nil {
			t.Fatalf("seed casbin grouping %s: %v", u.email, err)
		}
	}

	// Seed hash-chained audit events in acme (3 rows) and globex (1 row).
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	acmeSeed := []approvals.AuditEvent{
		{
			ID:      acmeAuditEvent01,
			At:      time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
			Actor:   "user:" + acmeOwnerID,
			BotID:   sp(acmeBotAtlasID),
			RunID:   sp(acmeRunOneID),
			Action:  "tool.exec",
			Kind:    sp("shell"),
			Target:  sp("/workspace/report.txt"),
			RuleID:  sp("pol-allow-workspace"),
			Outcome: "allow",
		},
		{
			ID:      acmeAuditEvent02,
			At:      time.Date(2026, 12, 12, 10, 5, 0, 0, time.UTC),
			Actor:   "bot:" + acmeBotAtlasID,
			BotID:   sp(acmeBotAtlasID),
			RunID:   sp(acmeRunOneID),
			Action:  "http.fetch",
			Kind:    sp("network"),
			Target:  sp("https://docs.acme.test/spec"),
			RuleID:  sp("pol-deny-egress"),
			Outcome: "deny",
		},
		{
			ID:      acmeAuditEvent03,
			At:      time.Date(2026, 12, 12, 10, 10, 0, 0, time.UTC),
			Actor:   "user:" + acmeAdminID,
			BotID:   sp(acmeBotHelperID),
			RunID:   sp(acmeRunTwoID),
			Action:  "approval.resolve",
			Kind:    sp("approval"),
			Target:  sp("appr-01"),
			RuleID:  sp("pol-approval-default"),
			Outcome: "allow",
		},
	}
	for _, ev := range acmeSeed {
		if _, err := appStore.AuditChain().Append(acmeCtx, ev); err != nil {
			t.Fatalf("append acme audit %s: %v", ev.ID, err)
		}
	}

	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if _, err := appStore.AuditChain().Append(globexCtx, approvals.AuditEvent{
		ID:      globexAuditEvt01,
		At:      time.Date(2026, 12, 12, 10, 15, 0, 0, time.UTC),
		Actor:   "user:" + globexOwnerID,
		BotID:   sp(globexBotID),
		RunID:   sp(globexRunOneID),
		Action:  "tool.exec",
		Kind:    sp("shell"),
		Target:  sp("/globex/secret-plan.txt"),
		RuleID:  sp("pol-globex"),
		Outcome: "allow",
	}); err != nil {
		t.Fatalf("append globex audit: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:     store.DB(),
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKey,
		Env:        "local",
		Store:      store,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	auditor := enforcer.NewAuditChainAdapter(appStore.AuditChain())
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		AccountLookup: accountLookupAdapter{accounts: store.Accounts()},
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	botLookup := func(ctx context.Context, botID string) (string, bool, error) {
		var row struct {
			AccountID string `gorm:"column:account_id"`
		}
		tx := store.DB().WithContext(ctx).Table("bots").Select("account_id").Where("id = ?", botID).Limit(1).Scan(&row)
		if tx.Error != nil {
			return "", false, tx.Error
		}
		if tx.RowsAffected == 0 {
			return "", false, nil
		}
		return row.AccountID, true, nil
	}

	h, err := cloudaudit.NewHandler(cloudaudit.Config{
		Repo:               appStore.AuditEvents(),
		Chain:              appStore.AuditChain(),
		Enforcer:           enf,
		SkipHandlerEnforce: true,
		Auditor:            auditor,
		BotTenantLookup:    botLookup,
		Clock:              clk,
		Logger:             logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(mw.Handler)
	gen.MountPlanned(r, cloudaudit.WrapServer(gen.Unimplemented{}, h))

	tokenFor := func(t *testing.T, email, acctSlug string) string {
		t.Helper()
		tok, err := dev.MintToken(dev.MintOptions{
			User:       email,
			Account:    acctSlug,
			SigningKey: testSigningKey,
			Env:        "local",
			Now:        clk.Now,
		})
		if err != nil {
			t.Fatalf("MintToken(%s, %s): %v", email, acctSlug, err)
		}
		return tok
	}

	return &testStack{
		store:    store,
		appStore: appStore,
		enf:      enf,
		router:   r,
		clock:    clk,
		logBuf:   &logBuf,
		tokenFor: tokenFor,
		closeFunc: func() {
			_ = enf.Close(context.Background())
			_ = store.Close()
		},
	}
}

type accountLookupAdapter struct {
	accounts *corestore.AccountRepo
}

func (a accountLookupAdapter) ResolveAccountID(ctx context.Context, idOrSlug string) (string, string, bool) {
	if acct, err := a.accounts.Get(ctx, idOrSlug); err == nil {
		return acct.ID, acct.Slug, true
	}
	if acct, err := a.accounts.GetBySlug(ctx, strings.ToLower(idOrSlug)); err == nil {
		return acct.ID, acct.Slug, true
	}
	return "", "", false
}

// TestAC1_ListAndExportMatchOpenAPI verifies AC-1:
// Given seeded org acme, when each of the 2 operations is called as an allowed
// persona, then the status and body match the OpenAPI document (including
// filtering, cursor pagination, CSV/JSON/NDJSON exports, and secret-free projection).
func TestAC1_ListAndExportMatchOpenAPI(t *testing.T) {
	st := newTestStack(t)
	defer st.closeFunc()

	token := st.tokenFor(t, "owner@acme.test", "acme")

	// 1. Paginated listAuditEvents (limit=2) -> first 2 items + next_cursor + Link header.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/audit/events?limit=2", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	st.router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/audit/events?limit=2 status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	if rec.Header().Get("X-Hugo-Version") == "" || rec.Header().Get("X-Hugo-Commit") == "" {
		t.Errorf("missing version headers: version=%q commit=%q", rec.Header().Get("X-Hugo-Version"), rec.Header().Get("X-Hugo-Commit"))
	}
	if link := rec.Header().Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Errorf("expected RFC 8288 Link rel=next header, got %q", link)
	}
	// Verify account_id is never projected into AuditEvent JSON.
	if strings.Contains(rec.Body.String(), `"account_id"`) {
		t.Errorf("AuditEvent response leaked account_id: %s", rec.Body.String())
	}

	var page1 struct {
		Items      []gen.AuditEvent `json:"items"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == "" {
		t.Fatalf("page1 len=%d next_cursor=%q, want len=2 and non-empty cursor", len(page1.Items), page1.NextCursor)
	}
	if *page1.Items[0].Id != acmeAuditEvent01 || *page1.Items[1].Id != acmeAuditEvent02 {
		t.Fatalf("page1 IDs = [%s, %s], want [%s, %s]", *page1.Items[0].Id, *page1.Items[1].Id, acmeAuditEvent01, acmeAuditEvent02)
	}

	// Follow next_cursor -> 3rd item and empty next_cursor.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/audit/events?limit=2&cursor="+page1.NextCursor, nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	st.router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("page2 status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
	var page2 struct {
		Items      []gen.AuditEvent `json:"items"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page2: %v", err)
	}
	if len(page2.Items) != 1 || *page2.Items[0].Id != acmeAuditEvent03 || page2.NextCursor != "" {
		t.Fatalf("page2 = %+v, want 1 item (%s) and empty next_cursor", page2, acmeAuditEvent03)
	}

	// Filtered list by outcome=deny & bot_id & time range.
	reqFilter := httptest.NewRequest(http.MethodGet,
		"/api/v1/audit/events?outcome=deny&bot_id="+acmeBotAtlasID+"&since=2026-12-12T10:01:00Z&until=2026-12-12T10:09:00Z", nil)
	reqFilter.Header.Set("Authorization", "Bearer "+token)
	recFilter := httptest.NewRecorder()
	st.router.ServeHTTP(recFilter, reqFilter)
	if recFilter.Code != http.StatusOK {
		t.Fatalf("filtered list status = %d, want 200; body=%s", recFilter.Code, recFilter.Body.String())
	}
	var filtered struct {
		Items []gen.AuditEvent `json:"items"`
	}
	if err := json.Unmarshal(recFilter.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("unmarshal filtered: %v", err)
	}
	if len(filtered.Items) != 1 || *filtered.Items[0].Id != acmeAuditEvent02 {
		t.Fatalf("filtered items = %+v, want [%s]", filtered.Items, acmeAuditEvent02)
	}

	// 2a. exportAuditEvents default CSV (RFC 4180).
	expCSVReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit/export", nil)
	expCSVReq.Header.Set("Authorization", "Bearer "+token)
	expCSVRec := httptest.NewRecorder()
	st.router.ServeHTTP(expCSVRec, expCSVReq)
	if expCSVRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/audit/export (csv) status = %d, want 200; body=%s", expCSVRec.Code, expCSVRec.Body.String())
	}
	if ct := expCSVRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("CSV Content-Type = %q, want text/csv", ct)
	}
	if cd := expCSVRec.Header().Get("Content-Disposition"); !strings.Contains(cd, "audit-events.csv") {
		t.Errorf("CSV Content-Disposition = %q, want audit-events.csv", cd)
	}
	rows, err := csv.NewReader(bytes.NewReader(expCSVRec.Body.Bytes())).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV export: %v", err)
	}
	if len(rows) != 4 { // 1 header + 3 acme rows
		t.Fatalf("CSV row count = %d, want 4", len(rows))
	}
	if rows[0][0] != "id" || rows[0][11] != "hash" {
		t.Errorf("CSV header = %v, want id..hash", rows[0])
	}
	if rows[1][0] != acmeAuditEvent01 || rows[3][0] != acmeAuditEvent03 {
		t.Errorf("CSV row IDs = [%s, %s, %s], want acme events", rows[1][0], rows[2][0], rows[3][0])
	}

	// 2b. exportAuditEvents structured JSON via Accept: application/json.
	expJSONReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit/export", nil)
	expJSONReq.Header.Set("Authorization", "Bearer "+token)
	expJSONReq.Header.Set("Accept", "application/json")
	expJSONRec := httptest.NewRecorder()
	st.router.ServeHTTP(expJSONRec, expJSONReq)
	if expJSONRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/audit/export (json) status = %d, want 200; body=%s", expJSONRec.Code, expJSONRec.Body.String())
	}
	if ct := expJSONRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("JSON export Content-Type = %q, want application/json", ct)
	}
	var expPayload gen.AuditEventExport
	if err := json.Unmarshal(expJSONRec.Body.Bytes(), &expPayload); err != nil {
		t.Fatalf("unmarshal AuditEventExport: %v", err)
	}
	if expPayload.Count != 3 || len(expPayload.Items) != 3 || !expPayload.ChainValid {
		t.Fatalf("AuditEventExport = %+v, want count=3 chain_valid=true", expPayload)
	}

	// 2c. exportAuditEvents NDJSON via ?format=ndjson.
	expNDReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit/export?format=ndjson&outcome=allow", nil)
	expNDReq.Header.Set("Authorization", "Bearer "+token)
	expNDRec := httptest.NewRecorder()
	st.router.ServeHTTP(expNDRec, expNDReq)
	if expNDRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/audit/export?format=ndjson status = %d, want 200; body=%s", expNDRec.Code, expNDRec.Body.String())
	}
	if ct := expNDRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/x-ndjson") {
		t.Errorf("NDJSON Content-Type = %q, want application/x-ndjson", ct)
	}
	lines := strings.Split(strings.TrimSpace(expNDRec.Body.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("NDJSON lines = %d, want 2; body=%s", len(lines), expNDRec.Body.String())
	}
	var evLine gen.AuditEvent
	if err := json.Unmarshal([]byte(lines[0]), &evLine); err != nil {
		t.Fatalf("unmarshal NDJSON line 0: %v", err)
	}
	if evLine.Id == nil || *evLine.Id != acmeAuditEvent01 {
		t.Errorf("NDJSON line 0 id = %v, want %s", evLine.Id, acmeAuditEvent01)
	}
}

// TestAC2_ValidationErrorsReturn422WithJSONPointer verifies AC-2:
// Given invalid input parameters, both operations return 422 problem+json with
// code="validation_failed" and an RFC 9457 JSON pointer to the offending field.
func TestAC2_ValidationErrorsReturn422WithJSONPointer(t *testing.T) {
	st := newTestStack(t)
	defer st.closeFunc()

	token := st.tokenFor(t, "owner@acme.test", "acme")

	cases := []struct {
		name        string
		target      string
		wantPointer string
	}{
		{"list_limit_zero", "/api/v1/audit/events?limit=0", "/query/limit"},
		{"list_limit_over_max", "/api/v1/audit/events?limit=201", "/query/limit"},
		{"list_invalid_cursor", "/api/v1/audit/events?cursor=not=valid=base64!", "/query/cursor"},
		{"list_invalid_bot_id", "/api/v1/audit/events?bot_id=bad-ulid", "/query/bot_id"},
		{"list_invalid_run_id", "/api/v1/audit/events?run_id=bad-ulid", "/query/run_id"},
		{"list_invalid_since", "/api/v1/audit/events?since=not-a-timestamp", "/query/since"},
		{"list_invalid_until", "/api/v1/audit/events?until=not-a-timestamp", "/query/until"},
		{"list_since_after_until", "/api/v1/audit/events?since=2026-12-12T12:00:00Z&until=2026-12-12T11:00:00Z", "/query/until"},
		{"export_invalid_format", "/api/v1/audit/export?format=xml", "/query/format"},
		{"export_invalid_since", "/api/v1/audit/export?since=yesterday", "/query/since"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			st.router.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("GET %s status = %d, want 422; body=%s", tc.target, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Errorf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
			}
			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 422 problem: %v (body=%s)", err, rec.Body.String())
			}
			if prob.Status != http.StatusUnprocessableEntity || prob.Code != httpx.CodeValidationFailed {
				t.Errorf("problem status=%d code=%q, want 422 %q", prob.Status, prob.Code, httpx.CodeValidationFailed)
			}
			if prob.Pointer == nil || *prob.Pointer != tc.wantPointer {
				t.Errorf("problem pointer = %v, want %q", prob.Pointer, tc.wantPointer)
			}
		})
	}
}

// TestAC3_OpenAPISpecImplementedAndAuthzMetadata verifies AC-3:
// listAuditEvents and exportAuditEvents are marked x-status: implemented in the
// embedded OpenAPI spec, declare x-authz {obj: audit, act: read} in
// api/gen/authz.gen.go, and are NOT served as 501 planned stubs.
func TestAC3_OpenAPISpecImplementedAndAuthzMetadata(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	ops := gen.OperationsFromSpec(spec)
	planned := gen.PlannedOperationsFromSpec(spec)

	for _, key := range []gen.OperationKey{
		{Method: http.MethodGet, Path: "/api/v1/audit/events"},
		{Method: http.MethodGet, Path: "/api/v1/audit/export"},
	} {
		op, ok := ops[key]
		if !ok {
			t.Fatalf("operation %s %s missing from embedded OpenAPI spec", key.Method, key.Path)
		}
		if op.Status != "implemented" {
			t.Errorf("%s %s x-status = %q, want implemented", key.Method, key.Path, op.Status)
		}
		if _, isPlanned := planned[key]; isPlanned {
			t.Errorf("%s %s should not be in PlannedOperationsFromSpec", key.Method, key.Path)
		}
		authz, ok := gen.LookupRouteAuthz(key.Method, key.Path)
		if !ok {
			t.Fatalf("LookupRouteAuthz(%s, %s) missing", key.Method, key.Path)
		}
		if authz.Obj != "audit" || authz.Act != "read" || gen.IsPublicRoute(key.Method, key.Path) {
			t.Errorf("LookupRouteAuthz(%s, %s) = %+v, want {Obj:audit, Act:read, Public:false}", key.Method, key.Path, authz)
		}
	}

	// Execute all YAML contract cases in tests/plan/cases/api/audit.yaml against
	// the live router with OpenAPI response schema validation enabled.
	st := newTestStack(t)
	defer st.closeFunc()
	srv := httptest.NewServer(st.router)
	defer srv.Close()

	srcCases, err := apiharness.LoadCasesFile(filepath.Join("..", "..", "..", "..", "tests", "plan", "cases", "api", "audit.yaml"))
	if err != nil {
		t.Fatalf("LoadCasesFile(tests/plan/cases/api/audit.yaml): %v", err)
	}
	if len(srcCases) == 0 {
		t.Fatalf("expected non-empty audit.yaml contract cases")
	}

	res, err := apiharness.Run(context.Background(), apiharness.RunnerOptions{
		BaseURL:     srv.URL,
		CasesDir:    filepath.Join("..", "..", "..", "..", "tests", "plan", "cases", "api"),
		Area:        "audit",
		HTTPClient:  srv.Client(),
		OpenAPISpec: spec,
		TokenMintFunc: func(email, account string) (string, error) {
			return dev.MintToken(dev.MintOptions{
				User:       email,
				Account:    account,
				SigningKey: testSigningKey,
				Env:        "local",
				Now:        st.clock.Now,
			})
		},
	})
	if err != nil {
		t.Fatalf("apiharness.Run(audit): %v", err)
	}
	if !res.Passed || res.Total < len(srcCases) || res.FailCnt != 0 {
		for _, c := range res.Cases {
			if c.Status != "pass" {
				t.Errorf("case %s (%s %s) failed: status=%d err=%s schema_errs=%v", c.ID, c.Method, c.URL, c.ActualStatus, c.Error, c.SchemaErrors)
			}
		}
		t.Fatalf("apiharness.Run(audit): passed=%v total=%d pass=%d fail=%d want >= %d all passing",
			res.Passed, res.Total, res.PassCnt, res.FailCnt, len(srcCases))
	}
}

// TestAC4_CasbinAllowOwnerAndAdminAcme verifies AC-4:
// Given seeded owner@acme.test (and admin@acme.test), when they perform read on
// audit in org acme, the Casbin enforcer allows it and both endpoints return 200.
func TestAC4_CasbinAllowOwnerAndAdminAcme(t *testing.T) {
	st := newTestStack(t)
	defer st.closeFunc()

	for _, email := range []string{"owner@acme.test", "admin@acme.test"} {
		token := st.tokenFor(t, email, "acme")
		for _, path := range []string{"/api/v1/audit/events", "/api/v1/audit/export?format=json"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			st.router.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("%s GET %s status = %d, want 200; body=%s", email, path, rec.Code, rec.Body.String())
			}
		}
	}
}

// TestAC5_CasbinDenyMember403AndCrossTenantGlobex404 verifies AC-5:
//   - member@acme.test (plus viewer/approver) receives 403 problem+json forbidden.
//   - owner@globex.test addressing acme via X-Hugo-Account, query account_id, or
//     cross-tenant bot_id receives 404 problem+json not_found (no existence leak).
//   - owner@globex.test querying its own tenant sees ONLY globex audit events.
//   - Unauthenticated callers receive 401 invalid_credentials.
func TestAC5_CasbinDenyMember403AndCrossTenantGlobex404(t *testing.T) {
	st := newTestStack(t)
	defer st.closeFunc()

	// 1. Unauthenticated -> 401.
	for _, path := range []string{"/api/v1/audit/events", "/api/v1/audit/export"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		st.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s status = %d, want 401; body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// 2. Denied roles in acme (member, viewer, approver) -> 403 forbidden.
	for _, email := range []string{"member@acme.test", "viewer@acme.test", "approver@acme.test"} {
		token := st.tokenFor(t, email, "acme")
		for _, path := range []string{"/api/v1/audit/events", "/api/v1/audit/export"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			st.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s GET %s status = %d, want 403; body=%s", email, path, rec.Code, rec.Body.String())
			}
			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 403 problem: %v", err)
			}
			if prob.Code != httpx.CodeForbidden {
				t.Errorf("%s GET %s problem code = %q, want %q", email, path, prob.Code, httpx.CodeForbidden)
			}
		}
	}

	// 3. Cross-tenant: owner@globex.test addressing acme -> 404 not_found.
	globexToken := st.tokenFor(t, "owner@globex.test", "globex")

	crossCases := []struct {
		name   string
		target string
		header map[string]string
	}{
		{"events_header_acme", "/api/v1/audit/events", map[string]string{enforcer.HeaderTargetAccount: "acme"}},
		{"export_header_acme", "/api/v1/audit/export", map[string]string{enforcer.HeaderTargetAccount: "acme"}},
		{"events_query_account_id", "/api/v1/audit/events?account_id=" + acmeAccountID, nil},
		{"events_cross_tenant_bot_id", "/api/v1/audit/events?bot_id=" + acmeBotAtlasID, nil},
		{"export_cross_tenant_bot_id", "/api/v1/audit/export?bot_id=" + acmeBotAtlasID, nil},
	}
	for _, tc := range crossCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			req.Header.Set("Authorization", "Bearer "+globexToken)
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			st.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 404 problem: %v", err)
			}
			if prob.Code != httpx.CodeNotFound {
				t.Errorf("%s problem code = %q, want %q", tc.name, prob.Code, httpx.CodeNotFound)
			}
		})
	}

	// 4. Direct strict-handler Casbin enforcement (without HTTP middleware).
	directHandler, err := cloudaudit.NewHandler(cloudaudit.Config{
		Repo:     st.appStore.AuditEvents(),
		Chain:    st.appStore.AuditChain(),
		Enforcer: st.enf,
		Clock:    st.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler direct: %v", err)
	}
	memberCtx := enforcer.WithPrincipal(context.Background(), enforcer.Principal{
		Subject:   "user:" + acmeMemberID,
		UserID:    acmeMemberID,
		AccountID: acmeAccountID,
	})
	respObj, err := directHandler.ListAuditEvents(memberCtx, gen.ListAuditEventsRequestObject{})
	if err != nil {
		t.Fatalf("direct ListAuditEvents: %v", err)
	}
	recDirect := httptest.NewRecorder()
	if err := respObj.VisitListAuditEventsResponse(recDirect); err != nil {
		t.Fatalf("visit direct response: %v", err)
	}
	if recDirect.Code != http.StatusForbidden {
		t.Fatalf("direct member status = %d, want 403; body=%s", recDirect.Code, recDirect.Body.String())
	}

	// 5. owner@globex.test querying own tenant gets ONLY globex events, never acme.
	ownReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit/events", nil)
	ownReq.Header.Set("Authorization", "Bearer "+globexToken)
	ownRec := httptest.NewRecorder()
	st.router.ServeHTTP(ownRec, ownReq)
	if ownRec.Code != http.StatusOK {
		t.Fatalf("globex own events status = %d, want 200; body=%s", ownRec.Code, ownRec.Body.String())
	}
	if strings.Contains(ownRec.Body.String(), acmeAuditEvent01) || strings.Contains(ownRec.Body.String(), "/workspace/report.txt") {
		t.Fatalf("globex response leaked acme audit data: %s", ownRec.Body.String())
	}
	if !strings.Contains(ownRec.Body.String(), globexAuditEvt01) {
		t.Fatalf("globex response missing own audit event %s: %s", globexAuditEvt01, ownRec.Body.String())
	}
}

// TestAC6_VerifyEndToEndWireAppAndHugodAppliers verifies AC-6:
//   - Full hugo-cloud App composition with WireApp (corestore + authzload + authzenforcer + cloudaudit).
//   - Full hugod local App composition with WireHugod serving GET /api/v1/audit/{events,export}
//     over SQLite (socket owner allow, tunnel audit:read allow, tunnel missing scope 403).
//   - Bot-side CommandAppliers (audit.list, audit.export, audit.verify) over ports.Appliers.
func TestAC6_VerifyEndToEndWireAppAndHugodAppliers(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

	// Part A: Full hugo-cloud App wiring via WireApp (verifying composition with authzenforcer.WireApp).
	t.Run("CloudWireApp", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "cloud_wire.db")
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
		defer func() { _ = store.Close() }()
		if err := store.Migrate(ctx); err != nil {
			t.Fatalf("store.Migrate: %v", err)
		}

		now := clk.Now().UTC().Truncate(time.Microsecond)
		if err := store.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Slug: "acme", Name: "Acme", PlanID: "pro", CreatedAt: now}); err != nil {
			t.Fatalf("seed acme: %v", err)
		}
		ownerName := "Owner"
		if err := store.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: now}); err != nil {
			t.Fatalf("seed owner: %v", err)
		}
		if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
			t.Fatalf("LoadDefault policy: %v", err)
		}
		if err := store.DB().Exec(
			`INSERT INTO casbin_rule (ptype, v0, v1, v2) VALUES ('g', ?, ?, ?)`,
			"user:"+acmeOwnerID, "role:owner", "acct:"+acmeAccountID,
		).Error; err != nil {
			t.Fatalf("seed casbin g: %v", err)
		}

		secretsFake := fakes.NewMemorySecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKey,
		})

		a, err := cloudapp.New(ctx, cloudapp.Config{
			Role:       cloudapp.RoleAPI,
			Env:        "local",
			ListenAddr: "127.0.0.1:0",
		},
			cloudapp.WithSecrets(secretsFake),
			cloudapp.WithClock(clk),
			cloudapp.WithRegistrations(
				func(a *cloudapp.App) {
					a.Repos.Register("core.store", store)
				},
				authzload.WireApp,
				enforcer.WireApp,
				cloudaudit.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("cloudapp.New: %v", err)
		}
		defer func() { _ = a.Close(ctx) }()

		rawChain, ok := a.Repos.Lookup("audit.chain")
		if !ok {
			t.Fatalf("audit.chain not registered by cloudaudit.WireApp")
		}
		chain := rawChain.(*approvals.AuditChain)
		if _, err := chain.Append(ports.WithAccount(ctx, acmeAccountID), approvals.AuditEvent{
			ID:      acmeAuditEvent01,
			At:      clk.Now(),
			Actor:   "user:" + acmeOwnerID,
			Action:  "policy.check",
			Outcome: "allow",
		}); err != nil {
			t.Fatalf("append audit event: %v", err)
		}

		tok, err := dev.MintToken(dev.MintOptions{
			User:       "owner@acme.test",
			Account:    "acme",
			SigningKey: testSigningKey,
			Env:        "local",
			Now:        clk.Now,
		})
		if err != nil {
			t.Fatalf("MintToken: %v", err)
		}

		// Verify GET /api/v1/audit/events works through full hugo-cloud App.
		req := httptest.NewRequest(http.MethodGet, "/api/v1/audit/events", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		a.Router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("wired cloud GET /api/v1/audit/events status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), acmeAuditEvent01) {
			t.Fatalf("wired cloud response missing %s: %s", acmeAuditEvent01, rec.Body.String())
		}

		// Verify GET /api/v1/me from authzenforcer.WireApp is preserved alongside auditServer.
		meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		meReq.Header.Set("Authorization", "Bearer "+tok)
		meRec := httptest.NewRecorder()
		a.Router.ServeHTTP(meRec, meReq)
		if meRec.Code != http.StatusOK {
			t.Fatalf("wired cloud GET /api/v1/me status = %d, want 200; body=%s", meRec.Code, meRec.Body.String())
		}
	})

	// Part B: Full hugod local App wiring via WireHugod + bot-side command appliers.
	t.Run("HugodWireAndAppliers", func(t *testing.T) {
		dataDir := t.TempDir()
		a, err := botapp.New(ctx, botapp.Config{
			DataDir:    dataDir,
			SocketPath: filepath.Join(dataDir, "hugod.sock"),
			ListenAddr: "127.0.0.1:0",
			Clock:      clk,
			Registrars: []func(*botapp.App) error{
				localapi.Wire,
				cloudaudit.WireHugod,
			},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		defer func() { _ = a.Close(ctx) }()

		// Seed a hash-chained audit event into hugod's local SQLite store.
		localEv := approvals.AuditEvent{
			ID:        acmeAuditEvent01,
			AccountID: localapi.DefaultAccountID,
			At:        clk.Now().UTC(),
			Actor:     "local-owner",
			BotID:     sp(acmeBotAtlasID),
			RunID:     sp(acmeRunOneID),
			Action:    "fs.read",
			Kind:      sp("filesystem"),
			Target:    sp("/workspace/README.md"),
			RuleID:    sp("local-allow"),
			Outcome:   "allow",
			HashPrev:  approvals.GenesisHash,
		}
		localEv.Hash = approvals.ComputeAuditHash(approvals.GenesisHash, localEv)

		adapter := cloudaudit.NewSQLiteRepoAdapter(a.Repos.AuditEvents)
		localCtx := ports.WithAccount(ctx, localapi.DefaultAccountID)
		if err := adapter.Put(localCtx, localEv); err != nil {
			t.Fatalf("seed hugod sqlite audit: %v", err)
		}

		// Local socket caller (install owner) -> 200 on list and export.
		reqList := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/audit/events", nil)
		reqList = reqList.WithContext(botapp.WithTransport(reqList.Context(), botapp.TransportSocket))
		reqList.Header.Set("Authorization", "Bearer "+a.InstallToken())
		recList := httptest.NewRecorder()
		a.Router().ServeHTTP(recList, reqList)
		if recList.Code != http.StatusOK {
			t.Fatalf("hugod socket GET /api/v1/audit/events status = %d, want 200; body=%s", recList.Code, recList.Body.String())
		}
		if !strings.Contains(recList.Body.String(), acmeAuditEvent01) {
			t.Fatalf("hugod list missing %s: %s", acmeAuditEvent01, recList.Body.String())
		}

		reqExp := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/audit/export?format=json", nil)
		reqExp = reqExp.WithContext(botapp.WithTransport(reqExp.Context(), botapp.TransportSocket))
		reqExp.Header.Set("Authorization", "Bearer "+a.InstallToken())
		recExp := httptest.NewRecorder()
		a.Router().ServeHTTP(recExp, reqExp)
		if recExp.Code != http.StatusOK {
			t.Fatalf("hugod socket GET /api/v1/audit/export status = %d, want 200; body=%s", recExp.Code, recExp.Body.String())
		}
		var localExport gen.AuditEventExport
		if err := json.Unmarshal(recExp.Body.Bytes(), &localExport); err != nil {
			t.Fatalf("unmarshal hugod export: %v", err)
		}
		if localExport.Count != 1 || !localExport.ChainValid {
			t.Fatalf("hugod export = %+v, want count=1 chain_valid=true", localExport)
		}

		// Tunnel caller without audit:read scope -> 403 forbidden.
		reqTunnelDeny := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/audit/events", nil)
		reqTunnelDeny = reqTunnelDeny.WithContext(botapp.WithTransport(reqTunnelDeny.Context(), botapp.TransportTunnel))
		reqTunnelDeny.Header.Set("Authorization", "Bearer "+a.InstallToken())
		reqTunnelDeny.Header.Set(localapi.HeaderActor, "user:"+acmeMemberID)
		reqTunnelDeny.Header.Set(localapi.HeaderScopes, "bot:read")
		recTunnelDeny := httptest.NewRecorder()
		a.Router().ServeHTTP(recTunnelDeny, reqTunnelDeny)
		if recTunnelDeny.Code != http.StatusForbidden {
			t.Fatalf("hugod tunnel without audit:read status = %d, want 403; body=%s", recTunnelDeny.Code, recTunnelDeny.Body.String())
		}

		// Tunnel caller WITH audit:read scope -> 200 OK.
		reqTunnelAllow := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/audit/events", nil)
		reqTunnelAllow = reqTunnelAllow.WithContext(botapp.WithTransport(reqTunnelAllow.Context(), botapp.TransportTunnel))
		reqTunnelAllow.Header.Set("Authorization", "Bearer "+a.InstallToken())
		reqTunnelAllow.Header.Set(localapi.HeaderActor, "user:"+acmeOwnerID)
		reqTunnelAllow.Header.Set(localapi.HeaderScopes, "audit:read")
		recTunnelAllow := httptest.NewRecorder()
		a.Router().ServeHTTP(recTunnelAllow, reqTunnelAllow)
		if recTunnelAllow.Code != http.StatusOK {
			t.Fatalf("hugod tunnel with audit:read status = %d, want 200; body=%s", recTunnelAllow.Code, recTunnelAllow.Body.String())
		}

		// Bot-side CommandAppliers (audit.list, audit.export, audit.verify, invalid reject).
		appliers := fakes.NewMemoryAppliers()
		if err := cloudaudit.RegisterAppliers(appliers, adapter, adapter, clk, nil); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		cmds := fakes.NewMemoryCommands(clk)
		if _, err := cmds.Enqueue(localCtx, "dev-1", cloudaudit.CommandListAuditEvents, json.RawMessage(`{"limit":10}`)); err != nil {
			t.Fatalf("enqueue audit.list: %v", err)
		}
		if _, err := cmds.Enqueue(localCtx, "dev-1", cloudaudit.CommandExportAuditEvents, json.RawMessage(`{"format":"csv"}`)); err != nil {
			t.Fatalf("enqueue audit.export: %v", err)
		}
		if _, err := cmds.Enqueue(localCtx, "dev-1", cloudaudit.CommandVerifyAuditChain, nil); err != nil {
			t.Fatalf("enqueue audit.verify: %v", err)
		}
		if _, err := cmds.Enqueue(localCtx, "dev-1", cloudaudit.CommandExportAuditEvents, json.RawMessage(`{"format":"bogus"}`)); err != nil {
			t.Fatalf("enqueue invalid audit.export: %v", err)
		}

		processed, err := appliers.Drain(localCtx, cmds, "dev-1")
		if err != nil {
			t.Fatalf("appliers.Drain: %v", err)
		}
		if len(processed) != 4 {
			t.Fatalf("processed commands = %d, want 4", len(processed))
		}
		if processed[0].Status != ports.CommandStatusApplied ||
			processed[1].Status != ports.CommandStatusApplied ||
			processed[2].Status != ports.CommandStatusApplied ||
			processed[3].Status != ports.CommandStatusRejected {
			t.Fatalf("command statuses = [%s, %s, %s, %s], want [applied, applied, applied, rejected]",
				processed[0].Status, processed[1].Status, processed[2].Status, processed[3].Status)
		}
		var verifyRes cloudaudit.VerifyCommandResult
		if err := json.Unmarshal(processed[2].Result, &verifyRes); err != nil {
			t.Fatalf("unmarshal audit.verify result: %v", err)
		}
		if !verifyRes.Valid || verifyRes.Checked != 1 {
			t.Fatalf("verifyRes = %+v, want valid=true checked=1", verifyRes)
		}
	})
}

// TestAC7_NFRLogHygieneAndTamperedChainDetection verifies AC-7 / NFR-1:
// - Structured logs use event `api.api_audit` with account_id, bot_id, run_id, outcome.
// - Logs NEVER contain bearer tokens, secrets, passwords, or caller emails on auth refusal.
// - Tampered audit hash chains are detected (`chain_valid: false`) on JSON export.
func TestAC7_NFRLogHygieneAndTamperedChainDetection(t *testing.T) {
	st := newTestStack(t)
	defer st.closeFunc()

	ownerToken := st.tokenFor(t, "owner@acme.test", "acme")
	memberToken := st.tokenFor(t, "member@acme.test", "acme")

	// Trigger allowed list, denied member 403, and cross-tenant 404.
	reqAllow := httptest.NewRequest(http.MethodGet, "/api/v1/audit/events?bot_id="+acmeBotAtlasID+"&run_id="+acmeRunOneID, nil)
	reqAllow.Header.Set("Authorization", "Bearer "+ownerToken)
	st.router.ServeHTTP(httptest.NewRecorder(), reqAllow)

	reqDeny := httptest.NewRequest(http.MethodGet, "/api/v1/audit/events", nil)
	reqDeny.Header.Set("Authorization", "Bearer "+memberToken)
	st.router.ServeHTTP(httptest.NewRecorder(), reqDeny)

	rawLogs := st.logBuf.String()
	if !strings.Contains(rawLogs, `"msg":"api.api_audit"`) {
		t.Fatalf("expected structured log event api.api_audit in logs: %s", rawLogs)
	}
	for _, wantField := range []string{`"account_id"`, `"bot_id"`, `"run_id"`, `"outcome"`} {
		if !strings.Contains(rawLogs, wantField) {
			t.Errorf("logs missing required structured field %s", wantField)
		}
	}
	for _, forbidden := range []string{ownerToken, memberToken, "member@acme.test", testSigningKey} {
		if strings.Contains(rawLogs, forbidden) {
			t.Errorf("logs leaked sensitive value %q", forbidden)
		}
	}

	// Tamper with an audit row directly in DB and verify chain_valid flips to false.
	if err := st.store.DB().Exec(`UPDATE audit_events SET outcome = 'tampered' WHERE id = ?`, acmeAuditEvent02).Error; err != nil {
		t.Fatalf("tamper audit_events: %v", err)
	}
	expReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit/export?format=json", nil)
	expReq.Header.Set("Authorization", "Bearer "+ownerToken)
	expRec := httptest.NewRecorder()
	st.router.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("export after tamper status = %d, want 200; body=%s", expRec.Code, expRec.Body.String())
	}
	var exported gen.AuditEventExport
	if err := json.Unmarshal(expRec.Body.Bytes(), &exported); err != nil {
		t.Fatalf("unmarshal tampered export: %v", err)
	}
	if exported.ChainValid {
		t.Fatalf("expected chain_valid=false after row tampering, got true")
	}
}
