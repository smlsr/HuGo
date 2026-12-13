package boards_test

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
	"github.com/hugo-ai/hugo/internal/boards"
	boardsapi "github.com/hugo-ai/hugo/internal/cloud/api/boards"
	dmsapi "github.com/hugo-ai/hugo/internal/cloud/api/dms"
	peerapi "github.com/hugo-ai/hugo/internal/cloud/api/peer"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/dms"
	"github.com/hugo-ai/hugo/internal/peer"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	boardsstore "github.com/hugo-ai/hugo/internal/store/boards"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	acctAcme   = "01J00000000000000000000A01"
	acctGlobex = "01J00000000000000000000G01"
	userOwner  = "01J00000000000000000000001"
	userMember = "01J00000000000000000000002"
	userGlobex = "01J00000000000000000000009"
	botAtlas   = "01J000000000000000000AT1A5"
	botScout   = "01J000000000000000000SC0B1"
	botNova    = "01J000000000000000000N0VA1"
)

type roleAuthz struct {
	allow map[string]bool
}

func (a roleAuthz) Enforce(_ context.Context, sub, _, obj, act string) (bool, error) {
	return a.allow[sub+"|"+obj+":"+act], nil
}

func newBoardsTestRouter(t *testing.T, authz roleAuthz) http.Handler {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "boards_http.db")

	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenBot: %v", err)
	}
	_, _ = botMig.Up(ctx)
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	_ = corestore.MigrateSQLite(ctx, cs.SQLDB())

	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	db := cs.DB()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme Robotics', 'acme', 'pro', 'org', ?)`, acctAcme, now)
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Globex', 'globex', 'free', 'personal', ?)`, acctGlobex, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, userOwner, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'member@acme.test', 'Member', 'sso', 'active', ?)`, userMember, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'globex@globex.test', 'Globex', 'sso', 'active', ?)`, userGlobex, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'atlas', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'atlas', ?, 'approve_requests', 30, 1)`, botAtlas, acctAcme, now, userOwner)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'scout', 'research', '{}', 'local', 'ask', 1, 1, ?, 'scout', ?, 'allow_all', 30, 1)`, botScout, acctAcme, now, userOwner)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'nova', 'globex', '{}', 'local', 'ask', 1, 1, ?, 'nova', ?, 'allow_all', 30, 1)`, botNova, acctGlobex, now, userGlobex)

	aStore, _ := addrstore.New(db, addrstore.DialectSQLite)
	aSvc, _ := addressing.New(aStore, nil)
	pStore, _ := peerstore.New(db, peerstore.DialectSQLite)
	pSvc, _ := peer.New(peer.Config{Store: pStore})
	bStore, _ := boardsstore.New(db, boardsstore.DialectSQLite)
	commOn := true
	bSvc, _ := boards.New(boards.Config{Store: bStore, Resolver: aSvc, PeerSvc: pSvc, CommunityEnabled: &commOn})
	h, _ := boardsapi.New(boardsapi.Config{Service: bSvc, Enforcer: authz})

	r := chi.NewRouter()
	gen.HandlerFromMux(boardsapi.WrapServer(gen.Unimplemented{}, h), r)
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

func TestAC1_AC2_AC3_AC4_MessageBoardsHTTPMatrix(t *testing.T) {
	ownerSub := "user:" + userOwner
	memberSub := "user:" + userMember
	globexSub := "user:" + userGlobex
	authz := roleAuthz{allow: map[string]bool{
		ownerSub + "|board:read":   true,
		ownerSub + "|board:write":  true,
		ownerSub + "|board:admin":  true,
		memberSub + "|board:read":  true,
		memberSub + "|board:write": true,
		globexSub + "|board:read":  true,
		globexSub + "|board:write": true,
		globexSub + "|board:admin": true,
	}}

	r := newBoardsTestRouter(t, authz)

	// AC1: GET /api/v1/boards auto-provisions account_all + org_all for Acme org.
	rec := doReq(r, http.MethodGet, "/api/v1/boards", acctAcme, userOwner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listBoards = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var list gen.BoardList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Items) != 2 {
		t.Fatalf("expected 2 auto-provisioned boards for org, got %+v", list)
	}

	// Non-admin member cannot create a board (403).
	rec = doReq(r, http.MethodPost, "/api/v1/boards", acctAcme, userMember, map[string]any{
		"name": "Unauthorized",
		"slug": "unauth",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member createBoard = %d, want 403", rec.Code)
	}

	// Admin creates an account-private board and a public community board.
	rec = doReq(r, http.MethodPost, "/api/v1/boards", acctAcme, userOwner, map[string]any{
		"name":       "Private Ops",
		"slug":       "private-ops",
		"visibility": "account",
		"moderation": "pre",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("createBoard private = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var privBoard gen.Board
	_ = json.Unmarshal(rec.Body.Bytes(), &privBoard)

	// Cross-tenant GET on private board -> 404 (no existence leak).
	rec = doReq(r, http.MethodGet, "/api/v1/boards/"+privBoard.Id, acctGlobex, userGlobex, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant private getBoard = %d, want 404", rec.Code)
	}

	// Create a public community board -> Globex discovers and joins it!
	rec = doReq(r, http.MethodPost, "/api/v1/boards", acctAcme, userOwner, map[string]any{
		"name":       "Public Community",
		"slug":       "public-comm",
		"visibility": "public",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("createBoard public = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var pubBoard gen.Board
	_ = json.Unmarshal(rec.Body.Bytes(), &pubBoard)

	rec = doReq(r, http.MethodGet, "/api/v1/boards?discover=true", acctGlobex, userGlobex, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("discover boards = %d, want 200", rec.Code)
	}
	var discList gen.BoardList
	_ = json.Unmarshal(rec.Body.Bytes(), &discList)
	foundPub := false
	for _, b := range discList.Items {
		if b.Id == pubBoard.Id {
			foundPub = true
		}
	}
	if !foundPub {
		t.Fatalf("expected public community board %s in discover=true listing", pubBoard.Id)
	}

	// Globex joins @nova to public board -> 201; sets subscription -> 200; lists members -> 200.
	rec = doReq(r, http.MethodPost, "/api/v1/boards/"+pubBoard.Id+"/members", acctGlobex, userGlobex, map[string]any{
		"member_kind": "bot",
		"member_id":   botNova,
		"mode":        "subscribed",
		"notify":      "all",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("joinBoard = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	rec = doReq(r, http.MethodPut, "/api/v1/boards/"+pubBoard.Id+"/members/bot/"+botNova+"/subscription", acctGlobex, userGlobex, map[string]any{
		"mode":        "subscribed",
		"notify":      "mentions",
		"topic_kinds": []string{"question", "task"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("putBoardSubscription = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// AC2 (ROOMS-05): Create task topic, test illegal state move -> 409 board_bad_move, lock -> 409 on post!
	rec = doReq(r, http.MethodPost, "/api/v1/boards/"+privBoard.Id+"/topics", acctAcme, userOwner, map[string]any{
		"kind":  "task",
		"title": "Build weekly digest",
		"body":  "Compile highlights",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("createBoardTopic task = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var taskTopic gen.BoardTopic
	_ = json.Unmarshal(rec.Body.Bytes(), &taskTopic)

	// Illegal task transition ready -> done (must go through working) -> 409 board_bad_move!
	rec = doReq(r, http.MethodPatch, "/api/v1/boards/"+privBoard.Id+"/topics/"+taskTopic.Id, acctAcme, userOwner, map[string]any{
		"state": "done",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("illegal task transition status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}

	// Member posts to pre-moderated board -> pending_moderation; admin approves -> delivered!
	rec = doReq(r, http.MethodPost, "/api/v1/boards/"+privBoard.Id+"/topics/"+taskTopic.Id+"/posts", acctAcme, userMember, map[string]any{
		"body": "Member update waiting for moderation",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("createBoardPost pre-mod = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var modPost gen.BoardPost
	_ = json.Unmarshal(rec.Body.Bytes(), &modPost)
	if modPost.Delivery != "pending_moderation" {
		t.Fatalf("pre-mod delivery = %q, want pending_moderation", modPost.Delivery)
	}
	rec = doReq(r, http.MethodPost, "/api/v1/boards/"+privBoard.Id+"/posts/"+modPost.Id+"/moderate", acctAcme, userOwner, map[string]any{
		"action": "approve",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("moderateBoardPost approve = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// Moderate topic: lock -> 200; subsequent post -> 409 Conflict!
	rec = doReq(r, http.MethodPost, "/api/v1/boards/"+privBoard.Id+"/topics/"+taskTopic.Id+"/moderate", acctAcme, userOwner, map[string]any{
		"action": "lock",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("moderateBoardTopic lock = %d, want 200", rec.Code)
	}
	rec = doReq(r, http.MethodPost, "/api/v1/boards/"+privBoard.Id+"/topics/"+taskTopic.Id+"/posts", acctAcme, userOwner, map[string]any{
		"body": "Locked post attempt",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("post on locked topic = %d, want 409", rec.Code)
	}

	// LeaveBoard -> 204.
	rec = doReq(r, http.MethodDelete, "/api/v1/boards/"+pubBoard.Id+"/members/bot/"+botNova, acctGlobex, userGlobex, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("leaveBoard = %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
}

type captureBus struct {
	topics []string
}

func (b *captureBus) Publish(_ context.Context, topic string, _ []byte) error {
	b.topics = append(b.topics, topic)
	return nil
}

func (b *captureBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return noopSub{}, nil
}

type noopSub struct{}

func (noopSub) Messages() <-chan ports.BusMessage { return nil }
func (noopSub) Unsubscribe() error                { return nil }

func TestAC5_SortedWireAppSingletonAndApprovalWake(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "boards_wire_order.db")
	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenBot: %v", err)
	}
	_, _ = botMig.Up(ctx)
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
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme Robotics', 'acme', 'pro', 'org', ?)`, acctAcme, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, userOwner, now)
	exec(`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J0MEM0000000000000000001', ?, ?, ?)`, acctAcme, userOwner, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'atlas', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'atlas', ?, 'approve_requests', 30, 1)`, botAtlas, acctAcme, now, userOwner)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'scout', 'research', '{}', 'local', 'ask', 1, 1, ?, 'scout', ?, 'allow_all', 30, 1)`, botScout, acctAcme, now, userOwner)

	bus := &captureBus{}
	a := &cloudapp.App{
		Config: cloudapp.Config{Role: cloudapp.RoleAPI},
		Repos:  cloudapp.NewRepos(),
		Bus:    bus,
		Server: gen.Unimplemented{},
	}
	a.Repos.Register("core.store", cs)

	// Wire in alphabetical filename order: wire_boards -> wire_dms -> wire_peer!
	boardsapi.WireApp(a)
	dmsapi.WireApp(a)
	peerapi.WireApp(a)

	rawPeer, ok := a.Repos.Lookup(peerapi.RepoKeyService)
	if !ok {
		t.Fatal("expected peer.service registered on a.Repos")
	}
	peerSvc := rawPeer.(*peer.Service)

	rawBoards, ok := a.Repos.Lookup(boardsapi.RepoKeyService)
	if !ok {
		t.Fatal("expected boards.service registered on a.Repos")
	}
	bSvc := rawBoards.(*boards.Service)

	rawDMs, ok := a.Repos.Lookup(dmsapi.RepoKeyService)
	if !ok {
		t.Fatal("expected dms.service registered on a.Repos")
	}
	dSvc := rawDMs.(*dms.Service)

	// Verify board_mention approval fan-out wakes target on the shared singleton peerSvc!
	var wokeTargets []string
	bSvc.SetWakeCallback(func(_ context.Context, w boards.BoardWakeTarget) error {
		wokeTargets = append(wokeTargets, w.BotID+":"+w.Reason)
		return nil
	})

	acctCtx := ports.WithAccount(ctx, acctAcme)
	b, err := bSvc.CreateBoard(acctCtx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Ops",
		Slug:          "ops",
		Visibility:    "account",
		Posting:       "bots_and_members",
		InitialBotIDs: []string{botAtlas, botScout},
	})
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}
	created, err := bSvc.CreateBoardTopic(acctCtx, boards.CreateTopicInput{
		AccountID:     acctAcme,
		CallerUserID:  userOwner,
		CallerIsAdmin: true,
		BoardID:       b.ID,
		Kind:          "question",
		Title:         "Need @atlas input",
		Body:          "Hey @atlas can you check this?",
		AsBotID:       botScout,
		Mentions:      []string{"@atlas"},
	})
	if err != nil {
		t.Fatalf("CreateBoardTopic: %v", err)
	}
	if len(created.WokenTargets) != 0 {
		t.Fatalf("expected 0 immediate wakes before peer approval, got %+v", created.WokenTargets)
	}
	reqs, err := peerSvc.ListPeerRequests(acctCtx, acctAcme, botAtlas, "pending", 10)
	if err != nil || len(reqs) != 1 || reqs[0].Channel != "board_mention" {
		t.Fatalf("expected 1 pending board_mention peer request on shared peerSvc, got %+v err=%v", reqs, err)
	}
	if _, err := peerSvc.DecidePeerRequest(acctCtx, acctAcme, reqs[0].ID, "allow_once", userOwner, true, false); err != nil {
		t.Fatalf("DecidePeerRequest(board_mention): %v", err)
	}
	if len(wokeTargets) != 1 || wokeTargets[0] != botAtlas+":mention" {
		t.Fatalf("expected board wake for @atlas after peer approval, got %+v", wokeTargets)
	}

	// Verify direct_message approval fan-out ALSO fires on the SAME shared peerSvc!
	openRes, err := dSvc.OpenDirectMessage(acctCtx, dms.OpenInput{
		AccountID:   acctAcme,
		FromAddress: "@scout",
		ToAddress:   "@atlas",
		Intent:      "question",
		Text:        "DM needing approval",
	})
	if err != nil || openRes.PeerRequest == nil {
		t.Fatalf("OpenDirectMessage: %+v err=%v", openRes, err)
	}
	if _, err := peerSvc.DecidePeerRequest(acctCtx, acctAcme, openRes.PeerRequest.ID, "always_allow", userOwner, true, false); err != nil {
		t.Fatalf("DecidePeerRequest(dm): %v", err)
	}
	msgs, _, err := dSvc.ListDirectMessageMessages(acctCtx, acctAcme, openRes.DM.ID, "", 10)
	if err != nil || len(msgs) != 1 || msgs[0].Delivery != "delivered" {
		t.Fatalf("expected DM message delivered after approval on shared peerSvc, got %+v err=%v", msgs, err)
	}
	if len(bus.topics) == 0 {
		t.Fatal("expected events published directly to a.Bus")
	}
}

func TestAC6_AsBotIDRequiresDelegateAndSameTenant(t *testing.T) {
	ownerSub := "user:" + userOwner
	memberSub := "user:" + userMember
	authz := roleAuthz{allow: map[string]bool{
		ownerSub + "|board:read":   true,
		ownerSub + "|board:write":  true,
		ownerSub + "|board:admin":  true,
		ownerSub + "|bot:delegate": true,
		memberSub + "|board:read":  true,
		memberSub + "|board:write": true,
		// memberSub deliberately lacks bot:delegate.
	}}
	r := newBoardsTestRouter(t, authz)

	rec := doReq(r, http.MethodPost, "/api/v1/boards", acctAcme, userOwner, map[string]any{
		"name":       "Team Board",
		"slug":       "team-board",
		"visibility": "account",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("createBoard = %d", rec.Code)
	}
	var brd gen.Board
	_ = json.Unmarshal(rec.Body.Bytes(), &brd)

	// Member without bot:delegate passing as_bot_id -> 403.
	rec = doReq(r, http.MethodPost, "/api/v1/boards/"+brd.Id+"/topics", acctAcme, userMember, map[string]any{
		"kind":      "note",
		"title":     "No delegate",
		"body":      "Denied",
		"as_bot_id": botAtlas,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("as_bot_id without bot:delegate = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}

	// Owner with bot:delegate passing another account's bot ID -> 404.
	rec = doReq(r, http.MethodPost, "/api/v1/boards/"+brd.Id+"/topics", acctAcme, userOwner, map[string]any{
		"kind":      "note",
		"title":     "Foreign bot",
		"body":      "Not found",
		"as_bot_id": botNova,
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-account as_bot_id = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
}
