package addresses_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/addressing"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/api/addresses"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J0000000000000000000GLOB"
	botAtlas   = "01J0SEED0000000000000B0T01"
	botScout   = "01J0SEED0000000000000B0T02"
	botNova    = "01J0SEED0000000000000B0T11"
	userOwner  = "01J00000000000000000ACME01"
	userMember = "01J00000000000000000ACME03"
	convAtlas  = "01J0SEED000000000000C0NV01"
	runAtlas1  = "01J0SEED000000000000RVN001"
)

type roleAuthz struct {
	allow map[string]bool
}

func (r roleAuthz) Enforce(_ context.Context, sub, _, obj, act string) (bool, error) {
	return r.allow[sub+"|"+obj+":"+act], nil
}

func newTestRouter(t *testing.T, authz addresses.Authorizer) (chi.Router, *corestore.Store) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "addr-http.db")

	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		_ = botMig.Close()
		t.Fatalf("bot Up: %v", err)
	}
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	db := cs.DB()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme Robotics', 'acme', 'pro', 'org', ?)`, acctAcme, now)
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Globex', 'globex', 'free', 'personal', ?)`, acctGlobex, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Acme Owner', 'sso', 'active', ?)`, userOwner, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'member@acme.test', 'Acme Member', 'sso', 'active', ?)`, userMember, now)
	exec(`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J0MEM0000000000000000001', ?, ?, ?)`, acctAcme, userOwner, now)
	exec(`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J0MEM0000000000000000002', ?, ?, ?)`, acctAcme, userMember, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, peer_card, peer_inbound_mode)
	      VALUES (?, ?, 'atlas', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'atlas', 'Primary ops bot', 'approve_requests')`, botAtlas, acctAcme, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, peer_card, peer_inbound_mode)
	      VALUES (?, ?, 'scout', 'research', '{}', 'local', 'ask', 1, 1, ?, 'scout', 'Research specialist', 'allow_all')`, botScout, acctAcme, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, peer_card, peer_inbound_mode)
	      VALUES (?, ?, 'nova', 'globex', '{}', 'local', 'ask', 1, 1, ?, 'nova', 'Globex helper', 'approve_requests')`, botNova, acctGlobex, now)
	exec(`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at) VALUES (?, ?, ?, 'direct', 'Weekly Report', ?)`, convAtlas, acctAcme, botAtlas, now)
	exec(`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at) VALUES (?, ?, ?, ?, 'user', 'running', 1, ?)`, runAtlas1, acctAcme, botAtlas, convAtlas, now)

	st, err := addrstore.New(db, addrstore.DialectSQLite)
	if err != nil {
		t.Fatalf("addrstore.New: %v", err)
	}
	svc, err := addressing.New(st, nil)
	if err != nil {
		t.Fatalf("addressing.New: %v", err)
	}
	h, err := addresses.New(addresses.Config{Service: svc, Enforcer: authz})
	if err != nil {
		t.Fatalf("addresses.New: %v", err)
	}
	r := chi.NewRouter()
	gen.HandlerFromMux(addresses.WrapServer(gen.Unimplemented{}, h), r)
	return r, cs
}

func doReq(r http.Handler, method, target, accountID, userID string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	ctx := ports.WithAccount(req.Context(), accountID)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{Subject: "user:" + userID, UserID: userID, AccountID: accountID})
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestAC1_AC2_AC3_AC4_AddressesHTTPMatrix(t *testing.T) {
	ownerSub := "user:" + userOwner
	memberSub := "user:" + userMember
	authz := roleAuthz{allow: map[string]bool{
		ownerSub + "|bot:read":   true,
		ownerSub + "|bot:write":  true,
		ownerSub + "|bot:admin":  true,
		ownerSub + "|run:read":   true,
		ownerSub + "|run:write":  true,
		memberSub + "|bot:read":  true,
		memberSub + "|bot:write": true,
		memberSub + "|run:read":  true,
		memberSub + "|run:write": true,
		// member deliberately lacks bot:admin for AC4.
	}}

	r, _ := newTestRouter(t, authz)

	// AC1: Name run and resolve @atlas/weekly-report via HTTP.
	rec := doReq(r, http.MethodPut, "/api/v1/runs/"+runAtlas1+"/task-name", acctAcme, userOwner, map[string]any{
		"task_name": "Weekly Report",
		"task_slug": "weekly-report",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("setRunTaskName status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	rec = doReq(r, http.MethodGet, "/api/v1/addresses/resolve?address=%40atlas%2Fweekly-report", acctAcme, userOwner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolveAddress status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var resolved gen.AddressResolution
	if err := json.Unmarshal(rec.Body.Bytes(), &resolved); err != nil {
		t.Fatalf("decode AddressResolution: %v", err)
	}
	if resolved.BotId != botAtlas || resolved.LatestRunId == nil || *resolved.LatestRunId != runAtlas1 {
		t.Fatalf("unexpected resolved payload: %+v", resolved)
	}

	// AC2: Duplicate handle in same account -> 409 handle_taken.
	rec = doReq(r, http.MethodPut, "/api/v1/bots/"+botScout+"/identity", acctAcme, userOwner, map[string]any{
		"handle":    "atlas",
		"peer_card": "dup",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate handle status = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}

	// AC3: Cross-account address without shared public community board -> 404.
	rec = doReq(r, http.MethodGet, "/api/v1/addresses/resolve?address=%40globex%3Anova", acctAcme, userOwner, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-account resolve status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}

	// AC4: Member without bot:admin calling setBotOwner -> 403.
	rec = doReq(r, http.MethodPut, "/api/v1/bots/"+botAtlas+"/owner", acctAcme, userMember, map[string]any{
		"owner_user_id": userMember,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member setBotOwner status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	// Owner with bot:admin succeeds.
	rec = doReq(r, http.MethodPut, "/api/v1/bots/"+botAtlas+"/owner", acctAcme, userOwner, map[string]any{
		"owner_user_id": userOwner,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner setBotOwner status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// List tasks & directory.
	rec = doReq(r, http.MethodGet, "/api/v1/bots/"+botAtlas+"/tasks", acctAcme, userOwner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listBotTasks status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	rec = doReq(r, http.MethodGet, "/api/v1/addresses?q=atlas", acctAcme, userOwner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listAddressDirectory status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
}
