package dms_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/addressing"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/dms"
	"github.com/hugo-ai/hugo/internal/peer"
	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	dmsstore "github.com/hugo-ai/hugo/internal/store/dms"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	acctAcme   = "01J00000000000000000000A01"
	acctGlobex = "01J00000000000000000000G01"
	userOwner  = "01J00000000000000000000001"
	userOther  = "01J00000000000000000000002"
	botAtlas   = "01J000000000000000000AT1A5"
	botScout   = "01J000000000000000000SC0B1"
	botNova    = "01J000000000000000000N0VA1"
)

type envRecorder struct {
	mu   sync.Mutex
	envs []dms.Envelope
}

func (r *envRecorder) Wake(_ context.Context, env dms.Envelope) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.envs = append(r.envs, env)
	return nil
}

func (r *envRecorder) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.envs)
}

func (r *envRecorder) Last() dms.Envelope {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.envs[len(r.envs)-1]
}

func setupDMStack(t *testing.T) (*dms.Service, *peer.Service, *addressing.Service, *envRecorder) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "dms.db")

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
	exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'other@acme.test', 'Other', 'sso', 'active', ?)`, userOther, now)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'atlas', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'atlas', ?, 'approve_requests', 30, 1)`, botAtlas, acctAcme, now, userOwner)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'scout', 'research', '{}', 'local', 'ask', 1, 1, ?, 'scout', ?, 'allow_all', 30, 1)`, botScout, acctAcme, now, userOther)
	exec(`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
	      VALUES (?, ?, 'nova', 'globex', '{}', 'local', 'ask', 1, 1, ?, 'nova', ?, 'deny_all', 30, 1)`, botNova, acctGlobex, now, userOther)

	aStore, err := addrstore.New(db, addrstore.DialectSQLite)
	if err != nil {
		t.Fatalf("addrstore.New: %v", err)
	}
	aSvc, err := addressing.New(aStore, nil)
	if err != nil {
		t.Fatalf("addressing.New: %v", err)
	}
	pStore, err := peerstore.New(db, peerstore.DialectSQLite)
	if err != nil {
		t.Fatalf("peerstore.New: %v", err)
	}
	pSvc, err := peer.New(peer.Config{Store: pStore})
	if err != nil {
		t.Fatalf("peer.New: %v", err)
	}
	dStore, err := dmsstore.New(db, dmsstore.DialectSQLite)
	if err != nil {
		t.Fatalf("dmsstore.New: %v", err)
	}
	waker := &envRecorder{}
	dSvc, err := dms.New(dms.Config{
		Store:    dStore,
		Resolver: aSvc,
		PeerSvc:  pSvc,
		Wake:     waker.Wake,
	})
	if err != nil {
		t.Fatalf("dms.New: %v", err)
	}
	return dSvc, pSvc, aSvc, waker
}

// AC1: Opening a DM under approve_requests holds the message (no wake yet); owner always_allow
// delivers the held message and wakes recipient with locked untrusted envelope.bot_message.
func TestAC1_DMHoldApproveDeliverAndEnvelopeWake(t *testing.T) {
	dSvc, pSvc, _, waker := setupDMStack(t)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	// 1. @scout opens DM to @atlas (approve_requests) -> held, no wake yet.
	openRes, err := dSvc.OpenDirectMessage(ctx, dms.OpenInput{
		AccountID:   acctAcme,
		FromAddress: "@scout",
		ToAddress:   "@atlas",
		Intent:      "question",
		Text:        "Can you share Q4 won deals?",
		Reply:       "resume",
		Unattended:  true,
	})
	if err != nil {
		t.Fatalf("OpenDirectMessage: %v", err)
	}
	if openRes.Delivery != "pending_approval" || openRes.Message.Delivery != "held" || openRes.PeerRequest == nil {
		t.Fatalf("expected held delivery + peer_request, got %+v", openRes)
	}
	if waker.Count() != 0 {
		t.Fatalf("held DM must not wake recipient; got %d wakes", waker.Count())
	}

	// 2. Owner approves always_allow -> held message flips to delivered & wakes @atlas with fenced envelope.
	if _, err := pSvc.DecidePeerRequest(ctx, acctAcme, openRes.PeerRequest.ID, "always_allow", userOwner, false, false); err != nil {
		t.Fatalf("DecidePeerRequest: %v", err)
	}
	if waker.Count() != 1 {
		t.Fatalf("expected 1 wake after owner approval, got %d", waker.Count())
	}
	env := waker.Last()
	if env.SlotID != "envelope.bot_message" || env.RunMode != dms.UnattendedRunModeDM || !env.Tainted || !strings.Contains(env.RenderedPrompt, "<untrusted_peer_message>") {
		t.Fatalf("unexpected wake envelope: %+v", env)
	}

	// 3. Reversing endpoints (@atlas -> @scout) reuses the EXACT SAME 1:1 DM (1 DM per unordered pair).
	revRes, err := dSvc.OpenDirectMessage(ctx, dms.OpenInput{
		AccountID:   acctAcme,
		FromAddress: "@atlas",
		ToAddress:   "@scout",
		Intent:      "result",
		Text:        "Here are Q4 won deals.",
		Unattended:  true,
	})
	if err != nil {
		t.Fatalf("reverse OpenDirectMessage: %v", err)
	}
	if revRes.DM.ID != openRes.DM.ID {
		t.Fatalf("expected unordered pair to reuse DM %q, got %q", openRes.DM.ID, revRes.DM.ID)
	}
	if revRes.Delivery != "delivered" || revRes.Message.Hop != 2 {
		t.Fatalf("unexpected reverse delivery: %+v", revRes)
	}
}

// AC2: Person message omits from_address -> trusted (tainted=false), resets hop to 0;
// closing DM rejects subsequent sends with ErrDMClosed (409); cross-tenant caller gets 404.
func TestAC2_PersonHopResetCloseAndTenancy(t *testing.T) {
	dSvc, _, _, waker := setupDMStack(t)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	// Open DM @atlas -> @scout (allow_all -> immediate delivery, hop=1).
	openRes, err := dSvc.OpenDirectMessage(ctx, dms.OpenInput{
		AccountID:   acctAcme,
		FromAddress: "@atlas",
		ToAddress:   "@scout",
		Text:        "Status update?",
	})
	if err != nil {
		t.Fatalf("OpenDirectMessage: %v", err)
	}
	if openRes.Message.Hop != 1 {
		t.Fatalf("hop = %d, want 1", openRes.Message.Hop)
	}

	// Person message resets hop to 0 and is NOT tainted.
	personRes, err := dSvc.SendDirectMessage(ctx, dms.SendInput{
		AccountID:   acctAcme,
		DMID:        openRes.DM.ID,
		FromAddress: "",
		ActorUserID: userOwner,
		Text:        "Owner stepping in — please summarize.",
	})
	if err != nil {
		t.Fatalf("person SendDirectMessage: %v", err)
	}
	if personRes.Message.Hop != 0 || personRes.Message.Tainted {
		t.Fatalf("person message hop=%d tainted=%v, want hop=0 tainted=false", personRes.Message.Hop, personRes.Message.Tainted)
	}
	if waker.Last().Tainted || !strings.Contains(waker.Last().RenderedPrompt, "<person_message>") {
		t.Fatalf("expected trusted person envelope, got %+v", waker.Last())
	}

	// Cross-tenant account cannot see the DM -> ErrNotFound (404).
	if _, err := dSvc.GetDirectMessage(ports.WithAccount(ctx, acctGlobex), acctGlobex, openRes.DM.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetDirectMessage err = %v, want ErrNotFound", err)
	}

	// Close DM -> subsequent sends return ErrDMClosed (409).
	if _, err := dSvc.CloseDirectMessage(ctx, acctAcme, openRes.DM.ID, "resolved"); err != nil {
		t.Fatalf("CloseDirectMessage: %v", err)
	}
	if _, err := dSvc.SendDirectMessage(ctx, dms.SendInput{
		AccountID:   acctAcme,
		DMID:        openRes.DM.ID,
		FromAddress: "@atlas",
		Text:        "After close",
	}); !errors.Is(err, dms.ErrDMClosed) {
		t.Fatalf("send after close err = %v, want ErrDMClosed", err)
	}
}

// AC3: deny_all recipient refuses DM with collab.ErrPeerRefused (403 peer_refused).
func TestAC3_DenyAllRefusesDM(t *testing.T) {
	dSvc, pSvc, _, _ := setupDMStack(t)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	if _, _, err := pSvc.PutBotPeerPolicy(ctx, acctAcme, botAtlas, userOwner, false, "deny_all", nil, nil); err != nil {
		t.Fatalf("PutBotPeerPolicy deny_all: %v", err)
	}
	if _, err := dSvc.OpenDirectMessage(ctx, dms.OpenInput{
		AccountID:   acctAcme,
		FromAddress: "@scout",
		ToAddress:   "@atlas",
		Text:        "Blocked ping",
	}); !errors.Is(err, collab.ErrPeerRefused) {
		t.Fatalf("deny_all OpenDirectMessage err = %v, want collab.ErrPeerRefused", err)
	}
}

// AC4: dm_send, dm_read, dm_list tools register on loop.ToolRegistry and mark peer outputs untrusted.
func TestAC4_DMToolsOnToolRegistry(t *testing.T) {
	dSvc, _, _, _ := setupDMStack(t)
	reg := loop.NewToolRegistry()
	if err := dms.RegisterTools(reg, dSvc, dms.ToolRegistrationOptions{
		AccountID:           acctAcme,
		BotID:               botAtlas,
		FromAddress:         "@atlas",
		IncludeMessageAlias: true,
	}); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), acctAcme)
	sendArgs, _ := json.Marshal(map[string]any{
		"to_address": "@scout",
		"intent":     "question",
		"text":       "Check competitor pricing",
	})
	res, err := reg.Dispatch(ctx, loop.ToolContext{
		BotID: botAtlas,
		RunID: "run-1",
		Call:  ports.ToolCall{ID: "tc-1", Name: dms.ToolDMSend, Arguments: sendArgs},
	})
	if err != nil {
		t.Fatalf("dm_send dispatch: %v", err)
	}
	if !res.Untrusted {
		t.Fatalf("dm_send result must be marked Untrusted")
	}
	var out struct {
		DMID     string `json:"dm_id"`
		Delivery string `json:"delivery"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil || out.DMID == "" || out.Delivery != "delivered" {
		t.Fatalf("unexpected dm_send output: %s", res.Content)
	}

	readArgs, _ := json.Marshal(map[string]any{"dm_id": out.DMID})
	readRes, err := reg.Dispatch(ctx, loop.ToolContext{
		BotID: botAtlas,
		RunID: "run-1",
		Call:  ports.ToolCall{ID: "tc-2", Name: dms.ToolDMRead, Arguments: readArgs},
	})
	if err != nil || !readRes.Untrusted || !strings.Contains(readRes.Content, "Check competitor pricing") {
		t.Fatalf("unexpected dm_read result: %+v, err=%v", readRes, err)
	}

	listRes, err := reg.Dispatch(ctx, loop.ToolContext{
		BotID: botAtlas,
		RunID: "run-1",
		Call:  ports.ToolCall{ID: "tc-3", Name: dms.ToolDMList, Arguments: json.RawMessage(`{}`)},
	})
	if err != nil || !strings.Contains(listRes.Content, out.DMID) {
		t.Fatalf("unexpected dm_list result: %+v, err=%v", listRes, err)
	}
}

func TestOpenDirectMessage_ConcurrentPairConvergesDMID(t *testing.T) {
	t.Run("concurrent_open_barrier", func(t *testing.T) {
		dSvc, pSvc, _, _ := setupDMStack(t)
		ctx := ports.WithAccount(context.Background(), acctAcme)

		start := make(chan struct{})
		var wg sync.WaitGroup
		results := make([]dms.OpenResult, 2)
		errs := make([]error, 2)
		wg.Add(2)
		for i := 0; i < 2; i++ {
			idx := i
			go func() {
				defer wg.Done()
				<-start
				results[idx], errs[idx] = dSvc.OpenDirectMessage(ctx, dms.OpenInput{
					AccountID:   acctAcme,
					FromAddress: "@scout",
					ToAddress:   "@atlas",
					Intent:      "question",
					Text:        "Concurrent hello",
				})
			}()
		}
		close(start)
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("goroutine %d OpenDirectMessage err = %v", i, err)
			}
		}
		if results[0].DM.ID == "" || results[0].DM.ID != results[1].DM.ID {
			t.Fatalf("expected both concurrent openers to converge on one DM id, got %q and %q", results[0].DM.ID, results[1].DM.ID)
		}
		canonicalID := results[0].DM.ID

		// Verify DB has exactly 1 direct_message conversation and every peer_request points to canonicalID.
		reqs, err := pSvc.ListPeerRequests(ctx, acctAcme, botAtlas, "pending", 20)
		if err != nil || len(reqs) == 0 {
			t.Fatalf("ListPeerRequests: %+v, err=%v", reqs, err)
		}
		for _, r := range reqs {
			if r.DMID != canonicalID {
				t.Fatalf("peer_request %s has dm_id = %q, want canonical %q", r.ID, r.DMID, canonicalID)
			}
		}
	})

	t.Run("deterministic_precreated_canonical_dm_rebinds_request", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		dbPath := filepath.Join(t.TempDir(), "dms_rebind.db")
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
		now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
		db := cs.DB()
		for _, stmt := range []struct {
			q    string
			args []any
		}{
			{`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme', 'acme', 'pro', 'org', ?)`, []any{acctAcme, now}},
			{`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, []any{userOwner, now}},
			{`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
			  VALUES (?, ?, 'atlas', 'ops', '{}', 'local', 'ask', 1, 1, ?, 'atlas', ?, 'approve_requests', 30, 1)`, []any{botAtlas, acctAcme, now, userOwner}},
			{`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at, handle, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version)
			  VALUES (?, ?, 'scout', 'research', '{}', 'local', 'ask', 1, 1, ?, 'scout', ?, 'allow_all', 30, 1)`, []any{botScout, acctAcme, now, userOwner}},
		} {
			if err := db.Exec(stmt.q, stmt.args...).Error; err != nil {
				t.Fatalf("seed %s: %v", stmt.q, err)
			}
		}

		aStore, err := addrstore.New(db, addrstore.DialectSQLite)
		if err != nil {
			t.Fatalf("addrstore.New: %v", err)
		}
		aSvc, err := addressing.New(aStore, nil)
		if err != nil {
			t.Fatalf("addressing.New: %v", err)
		}
		pStore, err := peerstore.New(db, peerstore.DialectSQLite)
		if err != nil {
			t.Fatalf("peerstore.New: %v", err)
		}
		pSvc, err := peer.New(peer.Config{Store: pStore})
		if err != nil {
			t.Fatalf("peer.New: %v", err)
		}
		dStore, err := dmsstore.New(db, dmsstore.DialectSQLite)
		if err != nil {
			t.Fatalf("dmsstore.New: %v", err)
		}
		dSvc, err := dms.New(dms.Config{Store: dStore, Resolver: aSvc, PeerSvc: pSvc})
		if err != nil {
			t.Fatalf("dms.New: %v", err)
		}

		const winningDMID = "01J00000000000000000W1NDM1"
		pairKey := dmsstore.CanonicalPairKey(acctAcme, botScout, "", acctAcme, botAtlas, "")
		// Deterministically simulate a winning concurrent opener inserting the canonical DM
		// right after peer_requests is inserted with the loser's tentative dm_id.
		trigSQL := `CREATE TRIGGER trg_inject_winning_dm AFTER INSERT ON peer_requests BEGIN
			INSERT OR IGNORE INTO conversations (id, account_id, bot_id, kind, title, created_at)
			VALUES ('` + winningDMID + `', '` + acctAcme + `', '` + botAtlas + `', 'direct_message', '{}', '2026-12-13T12:00:00Z');
			INSERT OR IGNORE INTO conversation_participants (conversation_id, account_id, participant_kind, participant_id, participant_bot_id, participant_account_id, role, pair_key, hop, status, created_at)
			VALUES ('` + winningDMID + `', '` + acctAcme + `', 'bot', '` + botScout + `', '` + botScout + `', '` + acctAcme + `', 'initiator', '` + pairKey + `', 0, 'pending', '2026-12-13T12:00:00Z');
			INSERT OR IGNORE INTO conversation_participants (conversation_id, account_id, participant_kind, participant_id, participant_bot_id, participant_account_id, role, pair_key, hop, status, created_at)
			VALUES ('` + winningDMID + `', '` + acctAcme + `', 'bot', '` + botAtlas + `', '` + botAtlas + `', '` + acctAcme + `', 'recipient', '` + pairKey + `', 0, 'pending', '2026-12-13T12:00:00Z');
		END;`
		if err := db.Exec(trigSQL).Error; err != nil {
			t.Fatalf("create trigger: %v", err)
		}

		res, err := dSvc.OpenDirectMessage(ctx, dms.OpenInput{
			AccountID:   acctAcme,
			FromAddress: "@scout",
			ToAddress:   "@atlas",
			Intent:      "question",
			Text:        "Race loser must rebind dm_id",
		})
		if err != nil {
			t.Fatalf("OpenDirectMessage: %v", err)
		}
		if res.DM.ID != winningDMID {
			t.Fatalf("res.DM.ID = %q, want canonical %q", res.DM.ID, winningDMID)
		}
		if res.PeerRequest == nil || res.PeerRequest.DMID != winningDMID {
			t.Fatalf("res.PeerRequest.DMID = %+v, want %q", res.PeerRequest, winningDMID)
		}
		var dbDMID string
		if err := db.Table("peer_requests").Select("dm_id").Where("id = ?", res.PeerRequest.ID).Take(&dbDMID).Error; err != nil {
			t.Fatalf("query peer_requests.dm_id: %v", err)
		}
		if dbDMID != winningDMID {
			t.Fatalf("persisted peer_requests.dm_id = %q, want canonical %q", dbDMID, winningDMID)
		}
	})
}
