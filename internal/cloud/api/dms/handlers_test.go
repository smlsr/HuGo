package dms_test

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
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	dmsapi "github.com/hugo-ai/hugo/internal/cloud/api/dms"
	peerapi "github.com/hugo-ai/hugo/internal/cloud/api/peer"
	"github.com/hugo-ai/hugo/internal/dms"
	"github.com/hugo-ai/hugo/internal/peer"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	dmsstore "github.com/hugo-ai/hugo/internal/store/dms"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	acctAcme   = "01J00000000000000000000A01"
	acctGlobex = "01J00000000000000000000G01"
	userOwner  = "01J00000000000000000000001"
	userNoDel  = "01J00000000000000000000002"
	botAtlas   = "01J000000000000000000AT1A5"
	botScout   = "01J000000000000000000SC0B1"
)

type roleAuthz struct {
	allow map[string]bool
}

func (a roleAuthz) Enforce(_ context.Context, sub, _, obj, act string) (bool, error) {
	return a.allow[sub+"|"+obj+":"+act], nil
}

func newDMTestRouter(t *testing.T, authz roleAuthz) http.Handler {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "dms_http.db")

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
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Globex', 'globex', 'free', 'personal', ?)`, acctGlobex, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, userOwner, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'nodel@acme.test', 'NoDel', 'sso', 'active', ?)`, userNoDel, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'atlas', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'atlas', ?, 'approve_requests', 30, 1)`, botAtlas, acctAcme, now, userOwner)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'scout', 'research', '{}', 'local', 'ask', 1, 1, ?, 'scout', ?, 'allow_all', 30, 1)`, botScout, acctAcme, now, userOwner)

	aStore, _ := addrstore.New(db, addrstore.DialectSQLite)
	aSvc, _ := addressing.New(aStore, nil)
	pStore, _ := peerstore.New(db, peerstore.DialectSQLite)
	pSvc, _ := peer.New(peer.Config{Store: pStore})
	dStore, _ := dmsstore.New(db, dmsstore.DialectSQLite)
	dSvc, _ := dms.New(dms.Config{Store: dStore, Resolver: aSvc, PeerSvc: pSvc})

	pH, _ := peerapi.New(peerapi.Config{Service: pSvc, Enforcer: authz})
	dH, _ := dmsapi.New(dmsapi.Config{Service: dSvc, Enforcer: authz})

	srv := peerapi.WrapServer(gen.Unimplemented{}, pH)
	srv = dmsapi.WrapServer(srv, dH)
	r := chi.NewRouter()
	gen.HandlerFromMux(srv, r)
	return r
}

func doReq(r http.Handler, method, target, accountID, userID string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	ctx := ports.WithAccount(req.Context(), accountID)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
		Subject:   "user:" + userID,
		UserID:    userID,
		AccountID: accountID,
	})
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestAC1_AC2_AC3_AC4_DirectMessagesHTTPMatrix(t *testing.T) {
	ownerSub := "user:" + userOwner
	noDelSub := "user:" + userNoDel
	authz := roleAuthz{allow: map[string]bool{
		ownerSub + "|dm:read":         true,
		ownerSub + "|dm:write":        true,
		ownerSub + "|bot:delegate":    true,
		ownerSub + "|bot:write":       true,
		ownerSub + "|bot:admin":       true,
		ownerSub + "|approval:answer": true,
		noDelSub + "|dm:write":        true,
		// noDelSub deliberately lacks bot:delegate.
	}}

	r := newDMTestRouter(t, authz)

	// Missing bot:delegate when from_address is a bot -> 403.
	rec := doReq(r, http.MethodPost, "/api/v1/dms", acctAcme, userNoDel, map[string]any{
		"from_address": "@scout",
		"to_address":   "@atlas",
		"text":         "Need report",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing bot:delegate status = %d, want 403", rec.Code)
	}

	// AC1: Open DM @scout -> @atlas (approve_requests) -> 202 Accepted with peer_request.
	rec = doReq(r, http.MethodPost, "/api/v1/dms", acctAcme, userOwner, map[string]any{
		"from_address": "@scout",
		"to_address":   "@atlas",
		"intent":       "question",
		"text":         "Share Q4 won deals?",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("openDirectMessage held status = %d, want 202 (%s)", rec.Code, rec.Body.String())
	}
	var openResp gen.DirectMessageOpenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &openResp); err != nil {
		t.Fatalf("decode openResp: %v", err)
	}
	if openResp.Delivery != gen.PeerDeliveryPendingApproval || openResp.PeerRequest == nil {
		t.Fatalf("unexpected openResp: %+v", openResp)
	}
	dmID := openResp.Dm.Id

	// Approve peer request -> 200.
	rec = doReq(r, http.MethodPost, "/api/v1/peer-requests/"+openResp.PeerRequest.Id+"/decision", acctAcme, userOwner, map[string]any{
		"decision": "always_allow",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("approve peer request = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// GET /api/v1/dms/{dmId} and /messages.
	rec = doReq(r, http.MethodGet, "/api/v1/dms/"+dmID, acctAcme, userOwner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getDirectMessage = %d, want 200", rec.Code)
	}
	rec = doReq(r, http.MethodGet, "/api/v1/dms/"+dmID+"/messages", acctAcme, userOwner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listDirectMessageMessages = %d, want 200", rec.Code)
	}
	var msgList gen.DirectMessageEntryList
	if err := json.Unmarshal(rec.Body.Bytes(), &msgList); err != nil || len(msgList.Items) != 1 || msgList.Items[0].Delivery != gen.PeerDeliveryDelivered {
		t.Fatalf("expected delivered message after approval, got %+v", msgList)
	}

	// Cross-tenant GET -> 404.
	rec = doReq(r, http.MethodGet, "/api/v1/dms/"+dmID, acctGlobex, userOwner, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant getDirectMessage = %d, want 404", rec.Code)
	}

	// Send follow-up as person (omits from_address) -> 201 Created, hop resets to 0.
	rec = doReq(r, http.MethodPost, "/api/v1/dms/"+dmID+"/messages", acctAcme, userOwner, map[string]any{
		"text": "Owner checking in",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("person sendDirectMessage = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var sendResp gen.DirectMessageSendResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sendResp); err != nil || sendResp.Message.Hop == nil || *sendResp.Message.Hop != 0 {
		t.Fatalf("expected person hop=0, got %+v", sendResp)
	}

	// List bot DMs -> includes dmID.
	rec = doReq(r, http.MethodGet, "/api/v1/bots/"+botAtlas+"/dms", acctAcme, userOwner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listBotDirectMessages = %d, want 200", rec.Code)
	}

	// Close DM -> 200; subsequent send -> 409 Conflict.
	rec = doReq(r, http.MethodPost, "/api/v1/dms/"+dmID+"/close", acctAcme, userOwner, map[string]any{
		"reason": "completed",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("closeDirectMessage = %d, want 200", rec.Code)
	}
	rec = doReq(r, http.MethodPost, "/api/v1/dms/"+dmID+"/messages", acctAcme, userOwner, map[string]any{
		"text": "Too late",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("send on closed DM = %d, want 409", rec.Code)
	}
}

func TestAC5_HugodDelegateFailClosedAndKeysetPagination(t *testing.T) {
	// 1. Hugod: caller with dm:write but WITHOUT bot:delegate sending from_address -> 403!
	ctx := context.Background()
	bApp, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{localapi.Wire, dmsapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = bApp.Close(context.Background()) })
	var body bytes.Buffer
	_ = json.NewEncoder(&body).Encode(map[string]any{
		"from_address": "@scout",
		"to_address":   "@atlas",
		"text":         "Delegated send without bot:delegate",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/dms", &body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(localapi.HeaderActor, userNoDel)
	req.Header.Set(localapi.HeaderAccount, localapi.DefaultAccountID)
	req.Header.Set(localapi.HeaderScopes, "dm:write")
	req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
	rec := httptest.NewRecorder()
	bApp.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("hugod dm:write without bot:delegate sending from_address = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}

	// 2. Empty principal.UserID with no from_address -> 403 (no "user:owner" fallback).
	ownerSub := "user:" + userOwner
	r := newDMTestRouter(t, roleAuthz{allow: map[string]bool{
		ownerSub + "|dm:read":      true,
		ownerSub + "|dm:write":     true,
		ownerSub + "|bot:delegate": true,
		"user:|dm:write":           true,
	}})
	openRec := doReq(r, http.MethodPost, "/api/v1/dms", acctAcme, userOwner, map[string]any{
		"from_address": "@atlas",
		"to_address":   "@scout",
		"text":         "Message 1",
	})
	if openRec.Code != http.StatusCreated {
		t.Fatalf("open DM @atlas->@scout = %d, want 201 (%s)", openRec.Code, openRec.Body.String())
	}
	var openResp gen.DirectMessageOpenResponse
	_ = json.Unmarshal(openRec.Body.Bytes(), &openResp)
	dmID := openResp.Dm.Id

	emptyUserRec := doReq(r, http.MethodPost, "/api/v1/dms/"+dmID+"/messages", acctAcme, "", map[string]any{
		"text": "Missing user identity",
	})
	if emptyUserRec.Code != http.StatusForbidden {
		t.Fatalf("send with empty principal.UserID = %d, want 403 (%s)", emptyUserRec.Code, emptyUserRec.Body.String())
	}

	// 3. Keyset pagination on messages returns real next_cursor and non-overlapping pages.
	for _, txt := range []string{"Message 2", "Message 3"} {
		sr := doReq(r, http.MethodPost, "/api/v1/dms/"+dmID+"/messages", acctAcme, userOwner, map[string]any{
			"text": txt,
		})
		if sr.Code != http.StatusCreated {
			t.Fatalf("send %q = %d, want 201", txt, sr.Code)
		}
	}
	p1 := doReq(r, http.MethodGet, "/api/v1/dms/"+dmID+"/messages?limit=2", acctAcme, userOwner, nil)
	if p1.Code != http.StatusOK {
		t.Fatalf("page 1 = %d", p1.Code)
	}
	var list1 gen.DirectMessageEntryList
	_ = json.Unmarshal(p1.Body.Bytes(), &list1)
	if len(list1.Items) != 2 || list1.NextCursor == nil || *list1.NextCursor == "" {
		t.Fatalf("expected 2 items + non-empty next_cursor on page 1, got %+v", list1)
	}
	p2 := doReq(r, http.MethodGet, "/api/v1/dms/"+dmID+"/messages?limit=2&cursor="+*list1.NextCursor, acctAcme, userOwner, nil)
	if p2.Code != http.StatusOK {
		t.Fatalf("page 2 = %d", p2.Code)
	}
	var list2 gen.DirectMessageEntryList
	_ = json.Unmarshal(p2.Body.Bytes(), &list2)
	if len(list2.Items) != 1 || list2.Items[0].Text == nil || *list2.Items[0].Text != "Message 1" {
		t.Fatalf("expected oldest item 'Message 1' on page 2, got %+v", list2)
	}
}
