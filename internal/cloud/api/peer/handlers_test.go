package peer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	peerapi "github.com/hugo-ai/hugo/internal/cloud/api/peer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/peer"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	acctAcme   = "01J00000000000000000000A01"
	userOwner  = "01J00000000000000000000001"
	userMember = "01J00000000000000000000002"
	botAtlas   = "01J000000000000000000AT1A5"
	botScout   = "01J000000000000000000SC0B1"
)

type roleAuthz struct {
	allow map[string]bool
}

func (a roleAuthz) Enforce(_ context.Context, sub, _, obj, act string) (bool, error) {
	return a.allow[sub+"|"+obj+":"+act], nil
}

func newPeerTestRouter(t *testing.T, authz peerapi.Authorizer) (http.Handler, *peer.Service) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "peer_http.db")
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

	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	db := cs.DB()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme', 'acme', 'pro', 'org', ?)`, acctAcme, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, userOwner, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'member@acme.test', 'Member', 'sso', 'active', ?)`, userMember, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'atlas', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'atlas', ?, 'approve_requests', 30, 1)`, botAtlas, acctAcme, now, userOwner)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'scout', 'research', '{}', 'local', 'ask', 1, 1, ?, 'scout', ?, 'allow_all', 30, 1)`, botScout, acctAcme, now, userMember)

	st, err := peerstore.New(db, peerstore.DialectSQLite)
	if err != nil {
		t.Fatalf("peerstore.New: %v", err)
	}
	svc, err := peer.New(peer.Config{Store: st})
	if err != nil {
		t.Fatalf("peer.New: %v", err)
	}
	h, err := peerapi.New(peerapi.Config{Service: svc, Enforcer: authz})
	if err != nil {
		t.Fatalf("peerapi.New: %v", err)
	}
	r := chi.NewRouter()
	gen.HandlerFromMux(peerapi.WrapServer(gen.Unimplemented{}, h), r)
	return r, svc
}

func doReq(r http.Handler, method, target, accountID, subject, userID, authMethod string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	ctx := ports.WithAccount(req.Context(), accountID)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
		Subject:    subject,
		UserID:     userID,
		AccountID:  accountID,
		AuthMethod: authMethod,
	})
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestAC1_AC2_AC3_AC4_PeerGovernanceHTTPMatrix(t *testing.T) {
	ownerSub := "user:" + userOwner
	memberSub := "user:" + userMember
	botSub := "bot:" + botScout
	authz := roleAuthz{allow: map[string]bool{
		ownerSub + "|bot:read":         true,
		ownerSub + "|bot:write":        true,
		ownerSub + "|bot:admin":        true,
		ownerSub + "|dm:read":          true,
		ownerSub + "|dm:write":         true,
		ownerSub + "|approval:answer":  true,
		memberSub + "|bot:read":        true,
		memberSub + "|bot:write":       true,
		memberSub + "|dm:read":         true,
		memberSub + "|dm:write":        true,
		memberSub + "|approval:answer": true,
		botSub + "|dm:write":           true,
		botSub + "|bot:write":          true,
		botSub + "|approval:answer":    true,
	}}

	r, svc := newPeerTestRouter(t, authz)

	// AC1: GET peer-policy returns approve_requests by default.
	rec := doReq(r, http.MethodGet, "/api/v1/bots/"+botAtlas+"/peer-policy", acctAcme, ownerSub, userOwner, "session", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getBotPeerPolicy = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var pol gen.BotPeerPolicy
	if err := json.Unmarshal(rec.Body.Bytes(), &pol); err != nil {
		t.Fatalf("decode policy: %v", err)
	}
	if pol.InboundMode != gen.ApproveRequests {
		t.Fatalf("default mode = %q, want approve_requests", pol.InboundMode)
	}

	// Non-owner member without bot:admin gets 403 on putBotPeerPolicy.
	rec = doReq(r, http.MethodPut, "/api/v1/bots/"+botAtlas+"/peer-policy", acctAcme, memberSub, userMember, "session", map[string]any{
		"inbound_mode": "allow_all",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-owner putBotPeerPolicy = %d, want 403", rec.Code)
	}

	// Hold a peer request from @scout -> @atlas.
	ctx := ports.WithAccount(context.Background(), acctAcme)
	admit, err := svc.AdmitDetailed(ctx, peer.AdmitInput{
		From:    collab.Endpoint{Address: "@scout", AccountID: acctAcme, BotID: botScout},
		To:      collab.Endpoint{Address: "@atlas", AccountID: acctAcme, BotID: botAtlas},
		Channel: "direct_message",
		Intent:  "question",
		Preview: "Need Q4 won deals",
		Hop:     1,
		TextLen: 17,
	})
	if err != nil || admit.Request == nil {
		t.Fatalf("AdmitDetailed: %+v, %v", admit, err)
	}
	reqID := admit.Request.ID

	// GET peer-requests lists the pending request.
	rec = doReq(r, http.MethodGet, "/api/v1/bots/"+botAtlas+"/peer-requests?status=pending", acctAcme, ownerSub, userOwner, "session", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listPeerRequests = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var list gen.PeerRequestList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Items) != 1 {
		t.Fatalf("unexpected listPeerRequests: %+v, err=%v", list, err)
	}

	// AC3: Untrusted/bot caller trying to decide peer request gets 403.
	rec = doReq(r, http.MethodPost, "/api/v1/peer-requests/"+reqID+"/decision", acctAcme, botSub, userOwner, "bot", map[string]any{
		"decision": "always_allow",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bot decidePeerRequest = %d, want 403", rec.Code)
	}

	// Non-owner human without bot:admin gets 403.
	rec = doReq(r, http.MethodPost, "/api/v1/peer-requests/"+reqID+"/decision", acctAcme, memberSub, userMember, "session", map[string]any{
		"decision": "always_allow",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-owner decidePeerRequest = %d, want 403", rec.Code)
	}

	// Owner approves always_allow -> 200 + standing grant appears on GET peer-policy.
	rec = doReq(r, http.MethodPost, "/api/v1/peer-requests/"+reqID+"/decision", acctAcme, ownerSub, userOwner, "session", map[string]any{
		"decision": "always_allow",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner decidePeerRequest = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	rec = doReq(r, http.MethodGet, "/api/v1/bots/"+botAtlas+"/peer-policy", acctAcme, ownerSub, userOwner, "session", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &pol); err != nil || pol.Grants == nil || len(*pol.Grants) != 1 {
		t.Fatalf("expected 1 standing grant after always_allow, got %+v", pol.Grants)
	}
	grantID := (*pol.Grants)[0].Id

	// DELETE peer-grants/{grantId} revokes the grant -> 204.
	rec = doReq(r, http.MethodDelete, "/api/v1/bots/"+botAtlas+"/peer-grants/"+grantID, acctAcme, ownerSub, userOwner, "session", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revokePeerGrant = %d, want 204 (%s)", rec.Code, rec.Body.String())
	}

	// PUT peer-policy deny_all -> 200.
	rec = doReq(r, http.MethodPut, "/api/v1/bots/"+botAtlas+"/peer-policy", acctAcme, ownerSub, userOwner, "session", map[string]any{
		"inbound_mode":         "deny_all",
		"max_inbound_per_hour": 15,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner putBotPeerPolicy = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
}

func TestAC5_DecideRequiresApprovalAnswerAndNilEnforcerFailClosed(t *testing.T) {
	// Caller with dm:write ONLY (missing approval:answer) must get 403 on decidePeerRequest.
	ownerSub := "user:" + userOwner
	r, svc := newPeerTestRouter(t, roleAuthz{allow: map[string]bool{
		ownerSub + "|dm:write": true,
	}})
	ctx := ports.WithAccount(context.Background(), acctAcme)
	admit, err := svc.AdmitDetailed(ctx, peer.AdmitInput{
		From:    collab.Endpoint{Address: "@scout", AccountID: acctAcme, BotID: botScout},
		To:      collab.Endpoint{Address: "@atlas", AccountID: acctAcme, BotID: botAtlas},
		Channel: "direct_message",
		Intent:  "question",
		Preview: "Ping",
		Hop:     1,
		TextLen: 4,
	})
	if err != nil || admit.Request == nil {
		t.Fatalf("AdmitDetailed: %+v, %v", admit, err)
	}
	rec := doReq(r, http.MethodPost, "/api/v1/peer-requests/"+admit.Request.ID+"/decision", acctAcme, ownerSub, userOwner, "session", map[string]any{
		"decision": "allow_once",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("decidePeerRequest without approval:answer = %d, want 403", rec.Code)
	}

	// Nil Enforcer fails closed on isBotAdmin: non-owner member must still receive 403.
	rNil, _ := newPeerTestRouter(t, nil)
	recNil := doReq(rNil, http.MethodPut, "/api/v1/bots/"+botAtlas+"/peer-policy", acctAcme, "user:"+userMember, userMember, "session", map[string]any{
		"inbound_mode": "allow_all",
	})
	if recNil.Code != http.StatusForbidden {
		t.Fatalf("non-owner putBotPeerPolicy with nil enforcer = %d, want 403 (fail closed)", recNil.Code)
	}
}

func TestSharedService_ConcurrentCallersSeeFullyWiredService(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "peer_singleton_conc.db")
	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}

	a := &app.App{
		Config: app.Config{Role: app.RoleAPI},
		Repos:  app.NewRepos(),
		Clock:  ports.RealClock{},
	}
	a.Repos.Register("core.store", cs)

	const goroutines = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	svcs := make([]*peer.Service, goroutines)
	errs := make([]error, goroutines)
	gateOK := make([]bool, goroutines)
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-start
			svc, err := peerapi.SharedService(a)
			svcs[idx] = svc
			errs[idx] = err
			if err == nil {
				rawGate, ok := a.Repos.Lookup(peerapi.RepoKeyPeerGate)
				_, isGate := rawGate.(collab.PeerGate)
				gateOK[idx] = ok && isGate
			}
		}()
	}
	close(start)
	wg.Wait()

	var first *peer.Service
	for i := 0; i < goroutines; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d SharedService err = %v", i, errs[i])
		}
		if svcs[i] == nil {
			t.Fatalf("goroutine %d got nil *peer.Service", i)
		}
		if first == nil {
			first = svcs[i]
		} else if svcs[i] != first {
			t.Fatalf("goroutine %d saw distinct *peer.Service pointer %p != %p", i, svcs[i], first)
		}
		if !gateOK[i] {
			t.Fatalf("goroutine %d observed RepoKeyService before RepoKeyPeerGate was registered", i)
		}
	}
}
