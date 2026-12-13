package peer_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/peer"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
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

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type memBus struct {
	mu     sync.Mutex
	topics []string
}

func (b *memBus) Publish(_ context.Context, topic string, _ []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.topics = append(b.topics, topic)
	return nil
}

func (b *memBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) { return nil, nil }

func setupPeerService(t *testing.T) (*peer.Service, *corestore.Store, *testClock, *memBus) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "peer.db")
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
	      VALUES (?, ?, 'nova', 'globex', '{}', 'local', 'ask', 1, 1, ?, 'nova', ?, 'approve_requests', 30, 1)`, botNova, acctGlobex, now, userOther)

	st, err := peerstore.New(db, peerstore.DialectSQLite)
	if err != nil {
		t.Fatalf("peerstore.New: %v", err)
	}
	clk := &testClock{now: now}
	bus := &memBus{}
	svc, err := peer.New(peer.Config{
		Store: st,
		Clock: clk,
		Bus:   bus,
	})
	if err != nil {
		t.Fatalf("peer.New: %v", err)
	}
	return svc, cs, clk, bus
}

// AC1: New bot defaults to approve_requests; first peer message is held with approval card;
// owner always_allow delivers and creates a standing grant so next message delivers immediately.
func TestAC1_ApproveRequestsHoldThenAlwaysAllow(t *testing.T) {
	svc, cs, _, _ := setupPeerService(t)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	var approved []string
	svc.OnApproved(func(_ context.Context, req peerstore.PeerRequestRow) error {
		approved = append(approved, req.ID)
		return nil
	})

	from := collab.Endpoint{Address: "@scout", AccountID: acctAcme, BotID: botScout}
	to := collab.Endpoint{Address: "@atlas", AccountID: acctAcme, BotID: botAtlas}

	// 1. First contact held under approve_requests.
	res, err := svc.AdmitDetailed(ctx, peer.AdmitInput{
		From: from, To: to, Channel: "direct_message", Intent: "question", Preview: "Share Q4 pipeline?", Hop: 1, TextLen: 18, Unattended: true,
	})
	if err != nil {
		t.Fatalf("AdmitDetailed #1: %v", err)
	}
	if res.Decision.Outcome != collab.GateHeld || res.Request == nil {
		t.Fatalf("expected GateHeld with request, got %+v", res)
	}
	if res.Request.ApprovalID == "" {
		t.Fatalf("expected linked owner approval card")
	}

	// Verify 1 pending request deduplication on repeated send.
	resDup, err := svc.AdmitDetailed(ctx, peer.AdmitInput{
		From: from, To: to, Channel: "direct_message", Intent: "question", Preview: "Ping again", Hop: 1, TextLen: 10, Unattended: true,
	})
	if err != nil {
		t.Fatalf("AdmitDetailed duplicate: %v", err)
	}
	if resDup.Decision.RequestID != res.Decision.RequestID {
		t.Fatalf("expected single pending request per pair: got %q vs %q", resDup.Decision.RequestID, res.Decision.RequestID)
	}

	// 2. Non-owner without bot:admin cannot decide.
	if _, err := svc.DecidePeerRequest(ctx, acctAcme, res.Decision.RequestID, "always_allow", userOther, false, false); !errors.Is(err, peer.ErrNotOwnerOrAdmin) {
		t.Fatalf("non-owner decide err = %v, want ErrNotOwnerOrAdmin", err)
	}

	// 3. Untrusted / bot caller cannot decide (403 + audit row).
	if _, err := svc.DecidePeerRequest(ctx, acctAcme, res.Decision.RequestID, "always_allow", userOwner, false, true); !errors.Is(err, peer.ErrUntrustedActor) {
		t.Fatalf("untrusted decide err = %v, want ErrUntrustedActor", err)
	}

	// 4. Owner decides always_allow -> delivers held message & creates standing grant.
	decided, err := svc.DecidePeerRequest(ctx, acctAcme, res.Decision.RequestID, "always_allow", userOwner, false, false)
	if err != nil {
		t.Fatalf("owner DecidePeerRequest: %v", err)
	}
	if decided.Status != "approved" || decided.Decision != "always_allow" {
		t.Fatalf("unexpected decided row: %+v", decided)
	}
	if len(approved) != 1 || approved[0] != res.Decision.RequestID {
		t.Fatalf("expected approval callback invoked, got %v", approved)
	}

	// 5. Next message from @scout delivers immediately (and remains tainted).
	res2, err := svc.AdmitDetailed(ctx, peer.AdmitInput{
		From: from, To: to, Channel: "direct_message", Intent: "question", Preview: "Follow-up", Hop: 1, TextLen: 9,
	})
	if err != nil {
		t.Fatalf("AdmitDetailed #2: %v", err)
	}
	if res2.Decision.Outcome != collab.GateDelivered || !res2.Tainted {
		t.Fatalf("expected immediate tainted delivery after always_allow, got %+v", res2)
	}

	// Verify audit rows were written.
	var auditCount int64
	if err := cs.DB().Table("audit_events").Where("account_id = ?", acctAcme).Count(&auditCount).Error; err != nil {
		t.Fatalf("count audit_events: %v", err)
	}
	if auditCount < 2 {
		t.Fatalf("expected audit rows >= 2, got %d", auditCount)
	}
}

// AC2: deny_all refuses with ErrPeerRefused and writes refusal audit row;
// cross-account first contact under allow_all still holds for owner approval.
func TestAC2_DenyAllRefusesAndCrossAccountHolds(t *testing.T) {
	svc, cs, _, _ := setupPeerService(t)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	// Switch @atlas to deny_all.
	if _, _, err := svc.PutBotPeerPolicy(ctx, acctAcme, botAtlas, userOwner, false, "deny_all", nil, nil); err != nil {
		t.Fatalf("PutBotPeerPolicy deny_all: %v", err)
	}
	from := collab.Endpoint{Address: "@scout", AccountID: acctAcme, BotID: botScout}
	to := collab.Endpoint{Address: "@atlas", AccountID: acctAcme, BotID: botAtlas}
	if _, err := svc.Admit(ctx, collab.PeerDelivery{From: from, To: to, Channel: "direct_message", Preview: "hi", Hop: 1}); !errors.Is(err, collab.ErrPeerRefused) {
		t.Fatalf("deny_all err = %v, want collab.ErrPeerRefused", err)
	}

	var refusalAudit int64
	_ = cs.DB().Table("audit_events").Where("account_id = ? AND outcome = 'refused_deny_all'", acctAcme).Count(&refusalAudit)
	if refusalAudit != 1 {
		t.Fatalf("refusal audit count = %d, want 1", refusalAudit)
	}

	// Cross-account first contact against @scout (which is allow_all) still holds!
	fromGlobex := collab.Endpoint{Address: "@globex:nova", AccountID: acctGlobex, BotID: botNova}
	toScout := collab.Endpoint{Address: "@scout", AccountID: acctAcme, BotID: botScout}
	dec, err := svc.Admit(ctx, collab.PeerDelivery{From: fromGlobex, To: toScout, Channel: "direct_message", Preview: "hello cross-org", Hop: 1})
	if err != nil {
		t.Fatalf("cross-account admit err = %v", err)
	}
	if dec.Outcome != collab.GateHeld {
		t.Fatalf("cross-account under allow_all outcome = %q, want GateHeld", dec.Outcome)
	}
}

// AC3: Expiry counts as deny, and denied pair cannot reopen within 24h cooldown (and increments request_version after 24h).
func TestAC3_ExpiryCountsAsDenyAndReopenCooldown(t *testing.T) {
	svc, _, clk, _ := setupPeerService(t)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	from := collab.Endpoint{Address: "@scout", AccountID: acctAcme, BotID: botScout}
	to := collab.Endpoint{Address: "@atlas", AccountID: acctAcme, BotID: botAtlas}

	res1, err := svc.AdmitDetailed(ctx, peer.AdmitInput{
		From: from, To: to, Channel: "direct_message", Preview: "first ask", Hop: 1, TextLen: 9, Unattended: true,
	})
	if err != nil || res1.Decision.Outcome != collab.GateHeld {
		t.Fatalf("initial hold failed: %+v, %v", res1, err)
	}

	// Advance past 30m unattended TTL -> sweep expires it as deny.
	clk.Advance(31 * time.Minute)
	expired, err := svc.SweepExpired(ctx, acctAcme)
	if err != nil || len(expired) != 1 || expired[0].Status != "expired" || expired[0].Decision != "deny" {
		t.Fatalf("expected 1 expired/deny request, got %+v, err=%v", expired, err)
	}

	// Re-sending within 24h is refused (cooldown).
	if _, err := svc.AdmitDetailed(ctx, peer.AdmitInput{
		From: from, To: to, Channel: "direct_message", Preview: "retry too soon", Hop: 1, TextLen: 14, Unattended: true,
	}); !errors.Is(err, collab.ErrPeerRefused) {
		t.Fatalf("reopen within 24h err = %v, want collab.ErrPeerRefused", err)
	}

	// Advance past 24h -> reopens with request_version = 2.
	clk.Advance(24*time.Hour + time.Minute)
	res2, err := svc.AdmitDetailed(ctx, peer.AdmitInput{
		From: from, To: to, Channel: "direct_message", Preview: "retry after 24h", Hop: 1, TextLen: 15, Unattended: true,
	})
	if err != nil || res2.Request == nil || res2.Request.RequestVersion != 2 {
		t.Fatalf("expected reopen with request_version=2, got %+v, err=%v", res2, err)
	}
}
