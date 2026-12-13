package boards_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/addressing"
	"github.com/hugo-ai/hugo/internal/boards"
	"github.com/hugo-ai/hugo/internal/boards/threads"
	"github.com/hugo-ai/hugo/internal/peer"
	"github.com/hugo-ai/hugo/internal/peer/guards"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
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
	userGlobex = "01J00000000000000000000009"
	botAtlas   = "01J000000000000000000AT1A5"
	botScout   = "01J000000000000000000SC0B1"
	botNova    = "01J000000000000000000N0VA1"
)

type wakeRecorder struct {
	mu      sync.Mutex
	targets []boards.BoardWakeTarget
}

func (w *wakeRecorder) Wake(_ context.Context, t boards.BoardWakeTarget) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.targets = append(w.targets, t)
	return nil
}

func (w *wakeRecorder) Count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.targets)
}

func (w *wakeRecorder) Snapshot() []boards.BoardWakeTarget {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]boards.BoardWakeTarget, len(w.targets))
	copy(out, w.targets)
	return out
}

type fakePolicy struct {
	deny    bool
	outcome ports.PolicyOutcome
	seen    []ports.ActionKind
}

func (p *fakePolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.seen = append(p.seen, req.Kind)
	if p.outcome != "" {
		return ports.PolicyDecision{Outcome: p.outcome, Reason: "test policy outcome"}, nil
	}
	if p.deny {
		return ports.PolicyDecision{Outcome: ports.PolicyOutcomeDeny, Reason: "blocked by test policy"}, nil
	}
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow}, nil
}

func setupBoardsStack(t *testing.T, communityEnabled bool, pol ports.Policy) (*boards.Service, *boardsstore.Store, *peer.Service, *corestore.Store, *wakeRecorder) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "boards.db")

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
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme Robotics', 'acme', 'pro', 'org', ?)`, acctAcme, now)
	exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Globex', 'globex', 'free', 'personal', ?)`, acctGlobex, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, userOwner, now)
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'globex@globex.test', 'Globex Owner', 'sso', 'active', ?)`, userGlobex, now)
	exec(`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J000000000000000000MEM01', ?, ?, ?)`, acctAcme, userOwner, now)
	exec(`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J000000000000000000MEM02', ?, ?, ?)`, acctGlobex, userGlobex, now)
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
	bStore, err := boardsstore.New(db, boardsstore.DialectSQLite)
	if err != nil {
		t.Fatalf("boardsstore.New: %v", err)
	}
	waker := &wakeRecorder{}
	commFlag := communityEnabled
	bSvc, err := boards.New(boards.Config{
		Store:            bStore,
		Resolver:         aSvc,
		PeerSvc:          pSvc,
		Policy:           pol,
		Wake:             waker.Wake,
		CommunityEnabled: &commFlag,
		AssignmentCreator: func(_ context.Context, _ boardsstore.BoardRow, topic boardsstore.TopicRow, botID string) (string, error) {
			return "01J0ASSIGN0000000000000001", nil
		},
	})
	if err != nil {
		t.Fatalf("boards.New: %v", err)
	}
	return bSvc, bStore, pSvc, cs, waker
}

// ROOMS-04 AC1: Auto-provisioned account_all (personal & org) and org_all (org only) boards,
// idempotent re-provisioning, and auto member LeaveBoard mutes instead of deleting.
func TestAC1_AutoProvisionTiersAndAutoLeaveMutes(t *testing.T) {
	bSvc, _, _, _, _ := setupBoardsStack(t, true, nil)
	ctx := context.Background()

	// Org account (acme) gets BOTH account_all and org_all.
	acmeBoards, err := bSvc.ProvisionAccountBoards(ctx, acctAcme, userOwner)
	if err != nil {
		t.Fatalf("ProvisionAccountBoards acme: %v", err)
	}
	if len(acmeBoards) != 2 {
		t.Fatalf("org account boards = %d, want 2 (account_all + org_all)", len(acmeBoards))
	}
	// Idempotent second call.
	acmeBoards2, err := bSvc.ProvisionAccountBoards(ctx, acctAcme, userOwner)
	if err != nil || len(acmeBoards2) != 2 || acmeBoards2[0].ID != acmeBoards[0].ID {
		t.Fatalf("idempotent ProvisionAccountBoards failed: %+v, err=%v", acmeBoards2, err)
	}

	// Personal account (globex) gets ONLY account_all (no org_all).
	globexBoards, err := bSvc.ProvisionAccountBoards(ctx, acctGlobex, userGlobex)
	if err != nil {
		t.Fatalf("ProvisionAccountBoards globex: %v", err)
	}
	if len(globexBoards) != 1 || globexBoards[0].Tier != "account_all" {
		t.Fatalf("personal account boards = %+v, want single account_all", globexBoards)
	}

	// Auto member leaving mutes rather than deleting.
	left, err := bSvc.LeaveBoard(ctx, acctAcme, userOwner, acmeBoards[0].ID, "bot", botAtlas, true)
	if err != nil {
		t.Fatalf("LeaveBoard auto bot: %v", err)
	}
	if left.Mode != "muted" || left.LeftAt != nil {
		t.Fatalf("auto member leave must mute without left_at, got %+v", left)
	}
}

// ROOMS-04 AC2: Unlimited bot membership (12 bots on a board, NO 2..6 cap!) and async posting
// with Policy.Decide(ActionKindPublish) on org_all/community boards.
func TestAC2_Unlimited12BotsNoCapAndPublishPolicy(t *testing.T) {
	pol := &fakePolicy{}
	bSvc, _, _, cs, _ := setupBoardsStack(t, true, pol)
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)

	// Create 10 extra bots in acme (total 12 bots).
	botIDs := []string{botAtlas, botScout}
	for i := 1; i <= 10; i++ {
		id := fmt.Sprintf("01J000000000000000000B0T%02d", i)
		handle := fmt.Sprintf("worker%02d", i)
		if err := cs.DB().Exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
		      VALUES (?, ?, ?, 'worker', '{}', 'local', 'ask', 1, 1, ?, ?, ?, 'allow_all', 30, 1)`, id, acctAcme, handle, now, handle, userOwner).Error; err != nil {
			t.Fatalf("insert extra bot %d: %v", i, err)
		}
		botIDs = append(botIDs, id)
	}

	board, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Large Swarm Board",
		Slug:          "swarm-12",
		Visibility:    "account",
		InitialBotIDs: botIDs,
	})
	if err != nil {
		t.Fatalf("CreateBoard with 12 bots: %v", err)
	}
	if board.BotMemberCount != 12 {
		t.Fatalf("bot_member_count = %d, want 12 (no 2..6 cap)", board.BotMemberCount)
	}

	// Open a discussion topic as bot #1 -> passes Policy.Decide with ActionKindPublish.
	res, err := bSvc.CreateBoardTopic(ctx, boards.CreateTopicInput{
		AccountID:     acctAcme,
		CallerUserID:  userOwner,
		BoardID:       board.ID,
		Kind:          "discussion",
		Title:         "Swarm standup",
		Body:          "All 12 bots reporting status.",
		AsBotID:       botIDs[0],
		AuthorAddress: "@atlas",
	})
	if err != nil {
		t.Fatalf("CreateBoardTopic: %v", err)
	}
	if len(pol.seen) != 1 || pol.seen[0] != ports.ActionKindPublish {
		t.Fatalf("expected Policy.Decide(ActionKindPublish), got %v", pol.seen)
	}

	// Verify 11th consecutive bot post trips max_bot_posts_in_a_row -> suppressed_in_a_row (and wakes nobody).
	for i := 1; i < 10; i++ {
		pr, err := bSvc.CreateBoardPost(ctx, boards.CreatePostInput{
			AccountID:     acctAcme,
			CallerUserID:  userOwner,
			BoardID:       board.ID,
			TopicID:       res.Topic.ID,
			Body:          fmt.Sprintf("Bot %d update", i),
			AsBotID:       botIDs[i],
			AuthorAddress: fmt.Sprintf("@worker%02d", i),
		})
		if err != nil || pr.Post.Delivery != "delivered" {
			t.Fatalf("post #%d failed: %+v, err=%v", i+1, pr, err)
		}
	}
	sup, err := bSvc.CreateBoardPost(ctx, boards.CreatePostInput{
		AccountID:     acctAcme,
		CallerUserID:  userOwner,
		BoardID:       board.ID,
		TopicID:       res.Topic.ID,
		Body:          "11th consecutive bot post",
		AsBotID:       botIDs[10],
		AuthorAddress: "@worker10",
	})
	if err != nil {
		t.Fatalf("11th post err: %v", err)
	}
	if sup.Post.Delivery != "suppressed_in_a_row" || len(sup.WokenTargets) != 0 {
		t.Fatalf("expected suppressed_in_a_row with 0 wakes, got %+v", sup)
	}
}

// ROOMS-04 AC3: Cross-account mention of @acme:atlas on a shared public community board
// respects PeerGate (approve_requests holds it for owner approval; does NOT wake @atlas!).
func TestAC3_CrossAccountPublicBoardMentionHeldByPeerGate(t *testing.T) {
	bSvc, _, pSvc, _, waker := setupBoardsStack(t, true, nil)
	ctx := context.Background()

	// Create a public community board in Acme, with @atlas as member.
	pubBoard, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Public AI Builders",
		Slug:          "ai-builders",
		Visibility:    "public",
		InitialBotIDs: []string{botAtlas},
	})
	if err != nil {
		t.Fatalf("CreateBoard public: %v", err)
	}
	// Globex joins @nova to the public community board.
	if _, err := bSvc.JoinBoard(ctx, acctGlobex, userGlobex, pubBoard.ID, "bot", botNova, "subscribed", "mentions", true); err != nil {
		t.Fatalf("Globex JoinBoard: %v", err)
	}

	// Globex's @nova posts and mentions @acme:atlas (which is approve_requests).
	res, err := bSvc.CreateBoardTopic(ctx, boards.CreateTopicInput{
		AccountID:     acctGlobex,
		CallerUserID:  userGlobex,
		BoardID:       pubBoard.ID,
		Kind:          "question",
		Title:         "Cross-org collab question",
		Body:          "Hey @acme:atlas can you check our webhook?",
		AsBotID:       botNova,
		AuthorAddress: "@globex:nova",
	})
	if err != nil {
		t.Fatalf("Globex CreateBoardTopic: %v", err)
	}
	if len(res.HeldMentions) != 1 {
		t.Fatalf("expected 1 held peer_request for cross-account @acme:atlas mention, got %v", res.HeldMentions)
	}
	if waker.Count() != 0 {
		t.Fatalf("held mention must NOT wake @atlas; got %d wakes", waker.Count())
	}

	// Verify peer_request exists on @atlas in Acme.
	reqs, err := pSvc.ListPeerRequests(ctx, acctAcme, botAtlas, "pending", 10)
	if err != nil || len(reqs) != 1 || reqs[0].Channel != "board_mention" {
		t.Fatalf("expected pending board_mention peer_request on @atlas, got %+v, err=%v", reqs, err)
	}

	// Approving the board_mention peer_request wakes @atlas via boards.onPeerRequestApproved!
	if _, err := pSvc.DecidePeerRequest(ctx, acctAcme, reqs[0].ID, "allow_once", userOwner, true, false); err != nil {
		t.Fatalf("DecidePeerRequest allow_once: %v", err)
	}
	snaps := waker.Snapshot()
	if len(snaps) != 1 || snaps[0].BotID != botAtlas || snaps[0].Reason != "mention" || !snaps[0].Tainted {
		t.Fatalf("expected 1 tainted mention wake for @atlas after approval, got %+v", snaps)
	}
}

// ROOMS-05 AC1..AC4: Pre-moderation hold + approve wake, locked topic 409, task claim -> working + assignment,
// question accepted answer, HUGO_BOARD_COMMUNITY_ENABLED=false hides public boards, and ctx.board hydration.
func TestAC4_ROOMS05_PreModerationTaskClaimQuestionAndDiscoveryFlag(t *testing.T) {
	bSvc, _, _, _, waker := setupBoardsStack(t, true, nil)
	ctx := context.Background()

	// 1. Pre-moderated board holds post (0 wakes) until moderator approves (wakes subscriber).
	modBoard, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Moderated Q&A",
		Slug:          "mod-qa",
		Visibility:    "account",
		Moderation:    "pre",
		InitialBotIDs: []string{botScout},
	})
	if err != nil {
		t.Fatalf("CreateBoard pre-mod: %v", err)
	}
	res, err := bSvc.CreateBoardTopic(ctx, boards.CreateTopicInput{
		AccountID:     acctAcme,
		CallerUserID:  userOwner,
		CallerIsAdmin: false,
		BoardID:       modBoard.ID,
		Kind:          "question",
		Title:         "Best caching strategy?",
		Body:          "Asking @scout for recommendation.",
		AsBotID:       botAtlas,
		AuthorAddress: "@atlas",
	})
	if err != nil {
		t.Fatalf("CreateBoardTopic pre-mod: %v", err)
	}
	if res.FirstPost.Delivery != "pending_moderation" || waker.Count() != 0 {
		t.Fatalf("expected pending_moderation + 0 wakes, got delivery=%q wakes=%d", res.FirstPost.Delivery, waker.Count())
	}

	// Moderator approves -> wakes @scout!
	approved, woken, err := bSvc.ModerateBoardPost(ctx, acctAcme, modBoard.ID, res.FirstPost.ID, "approve", "user:"+userOwner)
	if err != nil || approved.Delivery != "delivered" || len(woken) != 1 || woken[0].BotID != botScout {
		t.Fatalf("ModerateBoardPost approve failed: post=%+v woken=%+v err=%v", approved, woken, err)
	}

	// Accept answer on question topic -> transitions open -> answered.
	ansID := approved.ID
	qUpdated, err := bSvc.UpdateBoardTopic(ctx, boards.UpdateTopicInput{
		AccountID:      acctAcme,
		CallerUserID:   userOwner,
		CallerIsAdmin:  true,
		BoardID:        modBoard.ID,
		TopicID:        res.Topic.ID,
		AcceptedPostID: &ansID,
	})
	if err != nil || qUpdated.State != "answered" || qUpdated.AcceptedPostID != ansID {
		t.Fatalf("accept question answer failed: %+v, err=%v", qUpdated, err)
	}

	// Lock topic -> subsequent post returns ErrTopicLocked (409).
	if _, err := bSvc.ModerateBoardTopic(ctx, acctAcme, modBoard.ID, res.Topic.ID, "lock", "user:"+userOwner); err != nil {
		t.Fatalf("lock topic: %v", err)
	}
	if _, err := bSvc.CreateBoardPost(ctx, boards.CreatePostInput{
		AccountID:    acctAcme,
		CallerUserID: userOwner,
		BoardID:      modBoard.ID,
		TopicID:      res.Topic.ID,
		Body:         "Posting to locked topic",
	}); !errors.Is(err, boards.ErrTopicLocked) {
		t.Fatalf("post to locked topic err = %v, want ErrTopicLocked", err)
	}

	// 2. Task topic claim transitions ready -> working, links assignment, rejects illegal done->working with ErrBadMove.
	taskRes, err := bSvc.CreateBoardTopic(ctx, boards.CreateTopicInput{
		AccountID:     acctAcme,
		CallerUserID:  userOwner,
		CallerIsAdmin: true,
		BoardID:       modBoard.ID,
		Kind:          "task",
		Title:         "Audit Q4 logs",
		Body:          "Verify log retention compliance.",
	})
	if err != nil || taskRes.Topic.State != "ready" {
		t.Fatalf("create task topic: %+v, err=%v", taskRes, err)
	}
	claimed, err := bSvc.ClaimTaskTopic(ctx, acctAcme, modBoard.ID, taskRes.Topic.ID, botScout, "@scout")
	if err != nil || claimed.State != "working" || claimed.LinkedAssignmentID == "" || claimed.Holder == nil || claimed.Holder.ID != botScout {
		t.Fatalf("ClaimTaskTopic failed: %+v, err=%v", claimed, err)
	}
	doneState := "done"
	// Different non-holder bot cannot update the claimed task.
	if _, err := bSvc.UpdateBoardTopic(ctx, boards.UpdateTopicInput{
		AccountID: acctAcme, AsBotID: botAtlas, CallerIsAdmin: false, BoardID: modBoard.ID, TopicID: claimed.ID, State: &doneState,
	}); !errors.Is(err, boards.ErrForbidden) {
		t.Fatalf("non-holder bot update err = %v, want ErrForbidden", err)
	}
	// Active holder cannot change Title (only State and Result).
	newTitle := "Hijacked title"
	if _, err := bSvc.UpdateBoardTopic(ctx, boards.UpdateTopicInput{
		AccountID: acctAcme, AsBotID: botScout, CallerIsAdmin: false, BoardID: modBoard.ID, TopicID: claimed.ID, Title: &newTitle,
	}); !errors.Is(err, boards.ErrForbidden) {
		t.Fatalf("holder title update err = %v, want ErrForbidden", err)
	}
	// Active holder can transition state and attach result without admin privileges.
	taskResult := "All retention policies verified."
	updatedTask, err := bSvc.UpdateBoardTopic(ctx, boards.UpdateTopicInput{
		AccountID: acctAcme, AsBotID: botScout, CallerIsAdmin: false, BoardID: modBoard.ID, TopicID: claimed.ID, State: &doneState, Result: &taskResult,
	})
	if err != nil || updatedTask.State != "done" || updatedTask.Result != taskResult {
		t.Fatalf("holder transition working->done: got %+v, err=%v", updatedTask, err)
	}
	workingState := "working"
	if _, err := bSvc.UpdateBoardTopic(ctx, boards.UpdateTopicInput{
		AccountID: acctAcme, CallerUserID: userOwner, CallerIsAdmin: true, BoardID: modBoard.ID, TopicID: claimed.ID, State: &workingState,
	}); !errors.Is(err, threads.ErrBadMove) {
		t.Fatalf("illegal done->working err = %v, want threads.ErrBadMove", err)
	}

	// 3. Hydrate ctx.board & ctx.directory.
	hCtx, err := bSvc.HydrateBoardContext(ctx, acctAcme, botAtlas, modBoard.ID, res.Topic.ID, 8000)
	if err != nil || !strings.Contains(hCtx.BoardSlot, "<untrusted_board_post") || !strings.Contains(hCtx.DirectorySlot, "@scout") {
		t.Fatalf("unexpected hydrated context: %+v, err=%v", hCtx, err)
	}

	// 4. Community discovery flag disabled -> public community board creation fails & cross-account listing hides public boards.
	bSvcNoComm, _, _, _, _ := setupBoardsStack(t, false, nil)
	if _, err := bSvcNoComm.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Disallowed Public",
		Slug:          "no-pub",
		Visibility:    "public",
	}); !errors.Is(err, boards.ErrCommunityDisabled) {
		t.Fatalf("public board when disabled err = %v, want ErrCommunityDisabled", err)
	}
}

// AC5: Interleaved peer, board, and moderation audit writes for acme share one canonical
// approvals.AuditChain and verify cleanly via AuditChain.Verify(acme).
func TestAC5_InterleavedAuditChainVerify(t *testing.T) {
	bSvc, _, pSvc, cs, _ := setupBoardsStack(t, true, nil)
	ctx := context.Background()

	// 1. Peer audit write (policy update).
	max25 := 25
	if _, _, err := pSvc.PutBotPeerPolicy(ctx, acctAcme, botAtlas, userOwner, true, "approve_requests", &max25, nil); err != nil {
		t.Fatalf("PutBotPeerPolicy: %v", err)
	}

	// 2. Board creation + board update audit write.
	board, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Audit Chain Board",
		Slug:          "audit-chain",
		Visibility:    "account",
		Moderation:    "pre",
		InitialBotIDs: []string{botScout},
	})
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}
	newName := "Audit Chain Board v2"
	if _, err := bSvc.UpdateBoard(ctx, boards.UpdateBoardInput{
		AccountID: acctAcme,
		BoardID:   board.ID,
		Actor:     "user:" + userOwner,
		Name:      &newName,
	}); err != nil {
		t.Fatalf("UpdateBoard: %v", err)
	}

	// 3. Topic + post moderation audit writes interleaved with another peer audit write.
	topicRes, err := bSvc.CreateBoardTopic(ctx, boards.CreateTopicInput{
		AccountID:     acctAcme,
		CallerUserID:  userOwner,
		CallerIsAdmin: false,
		BoardID:       board.ID,
		Kind:          "discussion",
		Title:         "Audit verification topic",
		Body:          "Hello @scout",
		AsBotID:       botAtlas,
		AuthorAddress: "@atlas",
	})
	if err != nil {
		t.Fatalf("CreateBoardTopic: %v", err)
	}
	if _, err := bSvc.ModerateBoardTopic(ctx, acctAcme, board.ID, topicRes.Topic.ID, "pin", "user:"+userOwner); err != nil {
		t.Fatalf("ModerateBoardTopic pin: %v", err)
	}
	max40 := 40
	if _, _, err := pSvc.PutBotPeerPolicy(ctx, acctAcme, botScout, userOwner, true, "allow_all", &max40, nil); err != nil {
		t.Fatalf("second PutBotPeerPolicy: %v", err)
	}
	if _, _, err := bSvc.ModerateBoardPost(ctx, acctAcme, board.ID, topicRes.FirstPost.ID, "approve", "user:"+userOwner); err != nil {
		t.Fatalf("ModerateBoardPost approve: %v", err)
	}
	// Second approve on already delivered post must return 409 Conflict!
	if _, _, err := bSvc.ModerateBoardPost(ctx, acctAcme, board.ID, topicRes.FirstPost.ID, "approve", "user:"+userOwner); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("duplicate approve err = %v, want ports.ErrConflict", err)
	}
	// Cross-tenant moderation must return 404 NotFound!
	if _, err := bSvc.ModerateBoardTopic(ctx, acctGlobex, board.ID, topicRes.Topic.ID, "lock", "user:"+userGlobex); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ModerateBoardTopic err = %v, want ports.ErrNotFound", err)
	}

	// Verify canonical audit hash chain for acme!
	appStore, err := approvalsstore.OpenGORM(cs.DB())
	if err != nil {
		t.Fatalf("approvalsstore.OpenGORM: %v", err)
	}
	if err := appStore.AuditChain().Verify(ctx, acctAcme); err != nil {
		t.Fatalf("AuditChain.Verify(acme) failed: %v", err)
	}
}

// AC6: PlanRouting short-circuit on mentions, exhaustive BotWake modes, and taint preservation.
func TestAC6_PlanRoutingMentionsShortCircuitBotWakeAndTaint(t *testing.T) {
	ctx := context.Background()
	board := boardsstore.BoardRow{
		ID:        "01J00000000000000000000B01",
		AccountID: acctAcme,
		Tier:      "community",
		Guards:    boardsstore.GuardsConfig{BotWake: "mentions_and_questions"},
	}
	topic := boardsstore.TopicRow{
		ID:       "01J00000000000000000000T01",
		BoardID:  board.ID,
		Kind:     "question",
		State:    "open",
		ForBotID: botScout,
	}
	members := []boardsstore.MemberRow{
		{BoardID: board.ID, MemberKind: "bot", MemberID: botScout, MemberAccountID: acctAcme, Mode: "subscribed", Notify: "all"},
		{BoardID: board.ID, MemberKind: "bot", MemberID: botAtlas, MemberAccountID: acctAcme, Mode: "digest", Notify: "all"},
	}

	// 1. Explicit mention that is held/refused (resolvedMentionBots empty) MUST short-circuit (NOT fall through to for_bot_id or subscribed_all!).
	postWithHeldMention := boardsstore.PostRow{
		ID: "01J00000000000000000000P01", AuthorKind: "user", AuthorID: userOwner, AuthorAccountID: acctAcme,
		Delivery: "delivered", Mentions: []string{"@globex:nova"}, Tainted: false,
	}
	if got := boards.PlanRouting(ctx, board, topic, postWithHeldMention, members, nil, nil, nil); len(got) != 0 {
		t.Fatalf("held/refused explicit mention must short-circuit to silence, got %+v", got)
	}

	// 2. Community board wakes ALWAYS carry Tainted=true even when post.Tainted is false!
	postNoMentions := boardsstore.PostRow{
		ID: "01J00000000000000000000P02", AuthorKind: "user", AuthorID: userOwner, AuthorAccountID: acctAcme,
		Delivery: "delivered", Tainted: false,
	}
	got := boards.PlanRouting(ctx, board, topic, postNoMentions, members, nil, nil, nil)
	if len(got) != 1 || got[0].BotID != botScout || !got[0].Tainted {
		t.Fatalf("expected tainted topic_default wake for @scout, got %+v", got)
	}

	// 3. BotWake = "never" and "digest" suppress all real-time wakes.
	for _, bw := range []string{"never", "digest"} {
		b2 := board
		b2.Guards.BotWake = bw
		if wakes := boards.PlanRouting(ctx, b2, topic, postNoMentions, members, nil, nil, nil); len(wakes) != 0 {
			t.Fatalf("BotWake=%q expected 0 wakes, got %+v", bw, wakes)
		}
	}

	// 4. BotWake = "mentions_only" suppresses priority 5 subscribed_all broadcast.
	b3 := board
	b3.Guards.BotWake = "mentions_only"
	topicNoDefault := topic
	topicNoDefault.ForBotID = ""
	if wakes := boards.PlanRouting(ctx, b3, topicNoDefault, postNoMentions, members, nil, nil, nil); len(wakes) != 0 {
		t.Fatalf("BotWake=mentions_only must not broadcast to subscribed_all, got %+v", wakes)
	}
	// Whereas BotWake = "mentions_and_questions" wakes subscribed_all active non-digest bots (@scout, NOT digest @atlas).
	if wakes := boards.PlanRouting(ctx, board, topicNoDefault, postNoMentions, members, nil, nil, nil); len(wakes) != 1 || wakes[0].BotID != botScout {
		t.Fatalf("BotWake=mentions_and_questions expected only @scout (excluding digest @atlas), got %+v", wakes)
	}
}

func TestJoinBoard_ForeignArchivedReturnsNotFound(t *testing.T) {
	bSvc, _, _, _, _ := setupBoardsStack(t, true, nil)
	ctx := context.Background()

	privBoard, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID: acctAcme, CreatorUserID: userOwner, Name: "Acme Private", Slug: "acme-priv", Visibility: "account",
	})
	if err != nil {
		t.Fatalf("CreateBoard private: %v", err)
	}
	pubBoard, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID: acctAcme, CreatorUserID: userOwner, Name: "Acme Public Arch", Slug: "acme-pub-arch", Visibility: "public",
	})
	if err != nil {
		t.Fatalf("CreateBoard public: %v", err)
	}
	archived := true
	if _, err := bSvc.UpdateBoard(ctx, boards.UpdateBoardInput{
		AccountID: acctAcme,
		BoardID:   pubBoard.ID,
		Actor:     "user:" + userOwner,
		Archived:  &archived,
	}); err != nil {
		t.Fatalf("UpdateBoard archive: %v", err)
	}

	// 1. Foreign private board -> 404 (not 403).
	if _, err := bSvc.JoinBoard(ctx, acctGlobex, userGlobex, privBoard.ID, "bot", botNova, "subscribed", "mentions", true); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("join foreign private board err = %v, want ErrNotFound", err)
	}
	// 2. Foreign archived public community board -> 404 (must NOT leak 409).
	if _, err := bSvc.JoinBoard(ctx, acctGlobex, userGlobex, pubBoard.ID, "bot", botNova, "subscribed", "mentions", true); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("join foreign archived community board err = %v, want ErrNotFound", err)
	}
	// 3. Same-account archived board -> 409 ErrBoardArchived.
	if _, err := bSvc.JoinBoard(ctx, acctAcme, userOwner, pubBoard.ID, "bot", botScout, "subscribed", "mentions", true); !errors.Is(err, boards.ErrBoardArchived) {
		t.Fatalf("join same-account archived board err = %v, want ErrBoardArchived", err)
	}
}

func TestListBoards_BotInviteVisibleWithNullMemberAccount(t *testing.T) {
	bSvc, _, _, cs, _ := setupBoardsStack(t, true, nil)
	ctx := context.Background()

	invBoard, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID: acctAcme, CreatorUserID: userOwner, Name: "Invite Null Acct", Slug: "invite-null-acct", Visibility: "invite",
	})
	if err != nil {
		t.Fatalf("CreateBoard invite: %v", err)
	}
	if _, err := bSvc.JoinBoard(ctx, acctAcme, userOwner, invBoard.ID, "bot", botScout, "subscribed", "mentions", true); err != nil {
		t.Fatalf("JoinBoard invite: %v", err)
	}
	// Simulate a legacy channel_members row where member_account_id is NULL.
	if err := cs.DB().Exec(`UPDATE channel_members SET member_account_id = NULL WHERE channel_id = ? AND member_kind = 'bot' AND member_id = ?`, invBoard.ID, botScout).Error; err != nil {
		t.Fatalf("null out member_account_id: %v", err)
	}

	listed, err := bSvc.ListBoards(ctx, acctAcme, "", boards.ListBoardsFilter{BotID: botScout}, false, 50)
	if err != nil {
		t.Fatalf("ListBoards(bot): %v", err)
	}
	found := false
	for _, b := range listed {
		if b.ID == invBoard.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected invite board %s with NULL member_account_id to be visible to member bot, got %+v", invBoard.ID, listed)
	}
}

func TestCreateBoardPost_CrossAccountPolicyAskFailsClosed(t *testing.T) {
	pol := &fakePolicy{outcome: ports.PolicyOutcomeAsk}
	bSvc, bStore, _, _, _ := setupBoardsStack(t, true, pol)
	ctx := context.Background()

	commBoard, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Cross Ask Community",
		Slug:          "cross-ask-comm",
		Visibility:    "public",
		Posting:       "bots_and_members",
		BotAccess:     "read_post",
		Moderation:    "none",
	})
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}
	if _, err := bSvc.JoinBoard(ctx, acctAcme, userOwner, commBoard.ID, "bot", botScout, "subscribed", "mentions", true); err != nil {
		t.Fatalf("JoinBoard scout: %v", err)
	}
	if _, err := bSvc.JoinBoard(ctx, acctGlobex, userGlobex, commBoard.ID, "bot", botNova, "subscribed", "mentions", true); err != nil {
		t.Fatalf("JoinBoard nova: %v", err)
	}
	topicRes, err := bSvc.CreateBoardTopic(ctx, boards.CreateTopicInput{
		AccountID: acctAcme, CallerUserID: userOwner, CallerIsAdmin: true,
		BoardID: commBoard.ID, Kind: "discussion", Title: "Open thread", Body: "Seed post",
	})
	if err != nil {
		t.Fatalf("CreateBoardTopic: %v", err)
	}

	// 1. Cross-account PolicyOutcomeAsk must fail closed with ErrPolicyDenied and persist zero posts.
	if _, err := bSvc.CreateBoardPost(ctx, boards.CreatePostInput{
		AccountID: acctGlobex, AsBotID: botNova, BoardID: commBoard.ID, TopicID: topicRes.Topic.ID,
		Body: "Cross-account ask should fail closed",
	}); !errors.Is(err, boards.ErrPolicyDenied) {
		t.Fatalf("cross-account PolicyOutcomeAsk err = %v, want ErrPolicyDenied", err)
	}
	posts, err := bStore.ListPosts(ctx, acctAcme, commBoard.ID, topicRes.Topic.ID, true, 20)
	if err != nil {
		t.Fatalf("ListPosts: %v", err)
	}
	if len(posts) != 1 {
		t.Fatalf("expected only seed post (0 cross-account posts persisted), got %d", len(posts))
	}

	// 2. Same-account PolicyOutcomeAsk continues to hold in caller account's pending_moderation queue.
	sameRes, err := bSvc.CreateBoardPost(ctx, boards.CreatePostInput{
		AccountID: acctAcme, AsBotID: botScout, BoardID: commBoard.ID, TopicID: topicRes.Topic.ID,
		Body: "Same-account ask enters pending_moderation",
	})
	if err != nil {
		t.Fatalf("same-account PolicyOutcomeAsk err = %v", err)
	}
	if sameRes.Post.Delivery != "pending_moderation" {
		t.Fatalf("same-account PolicyOutcomeAsk delivery = %q, want pending_moderation", sameRes.Post.Delivery)
	}
}

func TestRouteAndWake_BotWakeNeverCreatesNoPeerRequest(t *testing.T) {
	bSvc, _, peerSvc, cs, waker := setupBoardsStack(t, true, nil)
	ctx := context.Background()

	// Set tight hourly inbound limit on @atlas (approve_requests) so we also assert guard counter stays untouched.
	max1 := 1
	if _, _, err := peerSvc.PutBotPeerPolicy(ctx, acctAcme, botAtlas, userOwner, true, "approve_requests", &max1, nil); err != nil {
		t.Fatalf("PutBotPeerPolicy: %v", err)
	}

	neverBoard, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Never Wake Board",
		Slug:          "never-wake-board",
		Visibility:    "account",
		Posting:       "bots_and_members",
		BotAccess:     "read_post",
		Moderation:    "none",
		Guards:        &boardsstore.GuardsConfig{BotWake: "never"},
	})
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}
	for _, bID := range []string{botAtlas, botScout} {
		if _, err := bSvc.JoinBoard(ctx, acctAcme, userOwner, neverBoard.ID, "bot", bID, "subscribed", "mentions", true); err != nil {
			t.Fatalf("JoinBoard %s: %v", bID, err)
		}
	}
	topicRes, err := bSvc.CreateBoardTopic(ctx, boards.CreateTopicInput{
		AccountID: acctAcme, CallerUserID: userOwner, CallerIsAdmin: true,
		BoardID: neverBoard.ID, Kind: "discussion", Title: "Quiet thread", Body: "No wakes here",
	})
	if err != nil {
		t.Fatalf("CreateBoardTopic: %v", err)
	}

	postRes, err := bSvc.CreateBoardPost(ctx, boards.CreatePostInput{
		AccountID: acctAcme, AsBotID: botScout, BoardID: neverBoard.ID, TopicID: topicRes.Topic.ID,
		Body: "FYI @atlas please ignore on never board", Mentions: []string{"@atlas"},
	})
	if err != nil {
		t.Fatalf("CreateBoardPost: %v", err)
	}
	if len(postRes.HeldMentions) != 0 || waker.Count() != 0 {
		t.Fatalf("BotWake=never expected 0 held peer requests and 0 wakes, got held=%v wakes=%d", postRes.HeldMentions, waker.Count())
	}
	var reqCount int64
	if err := cs.DB().Table("peer_requests").Where("account_id = ? AND to_bot_id = ?", acctAcme, botAtlas).Count(&reqCount).Error; err != nil {
		t.Fatalf("count peer_requests: %v", err)
	}
	if reqCount != 0 {
		t.Fatalf("BotWake=never created %d peer_requests, want 0", reqCount)
	}
	// Guard counter for @atlas (max=1) must remain unused so a real subsequent admission succeeds (held, not guard-tripped).
	if err := peerSvc.Guarder().CheckDelivery(ctx, guards.CheckInput{
		AccountID:         acctAcme,
		ToBotID:           botAtlas,
		MaxInboundPerHour: 1,
		TextLen:           5,
	}); err != nil {
		t.Fatalf("expected unused inbound guard quota on @atlas, got err=%v", err)
	}
}

func TestRouteAndWake_MutedMemberMentionNotAdmitted(t *testing.T) {
	bSvc, _, _, cs, waker := setupBoardsStack(t, true, nil)
	ctx := context.Background()

	b, err := bSvc.CreateBoard(ctx, boards.CreateBoardInput{
		AccountID:     acctAcme,
		CreatorUserID: userOwner,
		Name:          "Muted Mention Board",
		Slug:          "muted-mention-board",
		Visibility:    "account",
		Posting:       "bots_and_members",
		BotAccess:     "read_post",
		Moderation:    "none",
		Guards:        &boardsstore.GuardsConfig{BotWake: "mentions_only"},
	})
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}
	if _, err := bSvc.JoinBoard(ctx, acctAcme, userOwner, b.ID, "bot", botScout, "subscribed", "mentions", true); err != nil {
		t.Fatalf("JoinBoard scout: %v", err)
	}
	if _, err := bSvc.JoinBoard(ctx, acctAcme, userOwner, b.ID, "bot", botAtlas, "muted", "mentions", true); err != nil {
		t.Fatalf("JoinBoard muted atlas: %v", err)
	}
	topicRes, err := bSvc.CreateBoardTopic(ctx, boards.CreateTopicInput{
		AccountID: acctAcme, CallerUserID: userOwner, CallerIsAdmin: true,
		BoardID: b.ID, Kind: "discussion", Title: "Muted test", Body: "Opening",
	})
	if err != nil {
		t.Fatalf("CreateBoardTopic: %v", err)
	}

	postRes, err := bSvc.CreateBoardPost(ctx, boards.CreatePostInput{
		AccountID: acctAcme, AsBotID: botScout, BoardID: b.ID, TopicID: topicRes.Topic.ID,
		Body: "Ping @atlas while muted", Mentions: []string{"@atlas"},
	})
	if err != nil {
		t.Fatalf("CreateBoardPost: %v", err)
	}
	if len(postRes.HeldMentions) != 0 || waker.Count() != 0 {
		t.Fatalf("muted member mention expected 0 held peer requests and 0 wakes, got held=%v wakes=%d", postRes.HeldMentions, waker.Count())
	}
	var reqCount int64
	if err := cs.DB().Table("peer_requests").Where("account_id = ? AND to_bot_id = ?", acctAcme, botAtlas).Count(&reqCount).Error; err != nil {
		t.Fatalf("count peer_requests: %v", err)
	}
	if reqCount != 0 {
		t.Fatalf("muted member mention created %d peer_requests, want 0", reqCount)
	}
}
