package guards_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/peer/guards"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type fakeBus struct {
	mu     sync.Mutex
	events []ports.BusMessage
}

func (b *fakeBus) Publish(_ context.Context, topic string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, ports.BusMessage{Topic: topic, Payload: append([]byte(nil), payload...)})
	return nil
}

func (b *fakeBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) { return nil, nil }

// AC4: D-090 hop ceiling, ping-pong breaker, rate limit, text limit, and budgets trip
// deterministically and emit peer.guard.tripped.
func TestAC4_D090LoopAndVolumeGuards(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	bus := &fakeBus{}

	g := guards.New(guards.Config{
		Clock: clk,
		Bus:   bus,
	})

	// 1. Hop ceiling: 20 allowed, 21 trips hop_limit; person resets hop to 0.
	if err := g.CheckDelivery(ctx, guards.CheckInput{
		AccountID: "acct-1", ToBotID: "bot-a", ScopeKind: "dm", ScopeID: "dm-1", Hop: 20, TextLen: 20,
	}); err != nil {
		t.Fatalf("hop 20 should pass: %v", err)
	}
	err := g.CheckDelivery(ctx, guards.CheckInput{
		AccountID: "acct-1", ToBotID: "bot-a", ScopeKind: "dm", ScopeID: "dm-1", Hop: 21, TextLen: 20,
	})
	var trip *guards.TripError
	if !errors.As(err, &trip) || trip.Guard != guards.GuardHopLimit {
		t.Fatalf("hop 21 err = %v, want TripError(hop_limit)", err)
	}
	if next := guards.EffectiveHop(20, true); next != 0 {
		t.Fatalf("person hop reset = %d, want 0", next)
	}

	// 2. Text max 8000 chars.
	err = g.CheckDelivery(ctx, guards.CheckInput{
		AccountID: "acct-1", ToBotID: "bot-b", TextLen: 8001,
	})
	if !errors.As(err, &trip) || trip.Guard != guards.GuardMaxTextChars {
		t.Fatalf("8001 chars err = %v, want TripError(max_text_chars)", err)
	}

	// 3. Ping-pong breaker: >6 DMs between a pair within 10m without tool success trips.
	for i := 1; i <= 6; i++ {
		if err := g.CheckDelivery(ctx, guards.CheckInput{
			AccountID: "acct-1", ToBotID: "bot-c", Channel: "direct_message",
			ScopeKind: "dm", ScopeID: "dm-pp", PairKey: "bot-a|bot-c", Hop: i, TextLen: 10,
		}); err != nil {
			t.Fatalf("ping-pong DM #%d should pass: %v", i, err)
		}
		clk.Advance(time.Minute)
	}
	err = g.CheckDelivery(ctx, guards.CheckInput{
		AccountID: "acct-1", ToBotID: "bot-c", Channel: "direct_message",
		ScopeKind: "dm", ScopeID: "dm-pp", PairKey: "bot-a|bot-c", Hop: 7, TextLen: 10,
	})
	if !errors.As(err, &trip) || trip.Guard != guards.GuardPingPong {
		t.Fatalf("7th DM within 10m err = %v, want TripError(ping_pong)", err)
	}
	// Tool success resets ping-pong breaker.
	g.RecordToolSuccess("bot-a|bot-c", "")
	if err := g.CheckDelivery(ctx, guards.CheckInput{
		AccountID: "acct-1", ToBotID: "bot-c", Channel: "direct_message",
		ScopeKind: "dm", ScopeID: "dm-pp", PairKey: "bot-a|bot-c", Hop: 1, TextLen: 10,
	}); err != nil {
		t.Fatalf("DM after tool success should pass: %v", err)
	}

	// 4. Consecutive bot posts >10 trips; delegation depth >3 trips.
	err = g.CheckDelivery(ctx, guards.CheckInput{
		AccountID: "acct-1", ToBotID: "bot-d", ConsecutiveBotPost: 11, ScopeKind: "topic", ScopeID: "topic-1",
	})
	if !errors.As(err, &trip) || trip.Guard != guards.GuardConsecutiveBotPosts {
		t.Fatalf("11 consecutive posts err = %v, want TripError(consecutive_bot_posts)", err)
	}
	err = g.CheckDelivery(ctx, guards.CheckInput{
		AccountID: "acct-1", ToBotID: "bot-d", DelegationDepth: 4, ScopeKind: "root", ScopeID: "root-1",
	})
	if !errors.As(err, &trip) || trip.Guard != guards.GuardDelegationDepth {
		t.Fatalf("depth 4 err = %v, want TripError(delegation_depth)", err)
	}

	// 5. Hourly inbound rate limit (custom limit 3).
	for i := 0; i < 3; i++ {
		if err := g.CheckDelivery(ctx, guards.CheckInput{
			AccountID: "acct-1", ToBotID: "bot-rate", MaxInboundPerHour: 3, TextLen: 5,
		}); err != nil {
			t.Fatalf("inbound #%d err = %v", i+1, err)
		}
	}
	err = g.CheckDelivery(ctx, guards.CheckInput{
		AccountID: "acct-1", ToBotID: "bot-rate", MaxInboundPerHour: 3, TextLen: 5,
	})
	if !errors.As(err, &trip) || trip.Guard != guards.GuardInboundRateLimit {
		t.Fatalf("4th inbound err = %v, want TripError(inbound_rate_limit)", err)
	}

	// 6. Repeated error (3x) and no-progress continuations (2x).
	_ = g.RecordError(ctx, "acct-1", "root-err", "bot-d", "E_TIMEOUT")
	_ = g.RecordError(ctx, "acct-1", "root-err", "bot-d", "E_TIMEOUT")
	err = g.RecordError(ctx, "acct-1", "root-err", "bot-d", "E_TIMEOUT")
	if !errors.As(err, &trip) || trip.Guard != guards.GuardRepeatedError {
		t.Fatalf("3rd repeated error err = %v, want TripError(repeated_error)", err)
	}
	_ = g.RecordContinuationNoProgress(ctx, "acct-1", "root-np", "bot-d")
	err = g.RecordContinuationNoProgress(ctx, "acct-1", "root-np", "bot-d")
	if !errors.As(err, &trip) || trip.Guard != guards.GuardNoProgressContinuations {
		t.Fatalf("2nd no-progress continuation err = %v, want TripError(no_progress_continuations)", err)
	}

	// Verify peer.guard.tripped events were emitted on the bus.
	if len(bus.events) == 0 {
		t.Fatalf("expected peer.guard.tripped bus events")
	}
	var decoded gen.PeerGuardTrippedEvent
	if err := json.Unmarshal(bus.events[0].Payload, &decoded); err != nil {
		t.Fatalf("unmarshal PeerGuardTrippedEvent: %v", err)
	}
	if bus.events[0].Topic != "peer.guard.tripped" || decoded.Guard != guards.GuardHopLimit {
		t.Fatalf("unexpected first guard event: topic=%q decoded=%+v", bus.events[0].Topic, decoded)
	}
}

func TestGuarder_ConcurrentEvaluateNeverExceedsInboundLimit(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	g := guards.New(guards.Config{Clock: clk})

	const (
		limit      = 3
		goroutines = 50
	)
	start := make(chan struct{})
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
	)
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			<-start
			res, err := g.Evaluate(ctx, guards.CheckInput{
				AccountID:         "acct-1",
				ToBotID:           "bot-conc",
				Channel:           "direct_message",
				MaxInboundPerHour: limit,
				TextLen:           8,
			})
			if err == nil {
				res.Commit()
				mu.Lock()
				succeeded++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	if succeeded != limit {
		t.Fatalf("concurrent Evaluate succeeded = %d, want exactly %d", succeeded, limit)
	}
	// A follow-up Evaluate must trip inbound_rate_limit immediately.
	var trip *guards.TripError
	if _, err := g.Evaluate(ctx, guards.CheckInput{
		AccountID:         "acct-1",
		ToBotID:           "bot-conc",
		Channel:           "direct_message",
		MaxInboundPerHour: limit,
		TextLen:           8,
	}); !errors.As(err, &trip) || trip.Guard != guards.GuardInboundRateLimit {
		t.Fatalf("post-burst Evaluate err = %v, want TripError(inbound_rate_limit)", err)
	}
}

func TestGuarder_ReleaseReturnsQuota(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	g := guards.New(guards.Config{
		Clock:           clk,
		MaxRootRequests: 2,
		PingPongMaxDMs:  2,
	})

	in := guards.CheckInput{
		AccountID:         "acct-1",
		ToBotID:           "bot-rel",
		Channel:           "direct_message",
		PairKey:           "bot-a|bot-rel",
		RootID:            "root-rel",
		MaxInboundPerHour: 2,
		TextLen:           5,
	}
	r1, err := g.Evaluate(ctx, in)
	if err != nil {
		t.Fatalf("Evaluate #1: %v", err)
	}
	r1.Commit()
	r1.Release() // must be a no-op after Commit

	r2, err := g.Evaluate(ctx, in)
	if err != nil {
		t.Fatalf("Evaluate #2: %v", err)
	}
	// At limit 2 while r2 is reserved, a 3rd Evaluate must trip.
	var trip *guards.TripError
	if _, err := g.Evaluate(ctx, in); !errors.As(err, &trip) || trip.Guard != guards.GuardInboundRateLimit {
		t.Fatalf("Evaluate #3 while r2 reserved err = %v, want TripError(inbound_rate_limit)", err)
	}

	// Releasing r2 returns inbound, ping-pong, and root_requests slots.
	r2.Release()
	r2.Release() // idempotent
	r3, err := g.Evaluate(ctx, in)
	if err != nil {
		t.Fatalf("Evaluate after Release failed: %v", err)
	}
	r3.Commit()

	// Both slots are now committed (r1 + r3), so next call must trip.
	if _, err := g.Evaluate(ctx, in); !errors.As(err, &trip) || trip.Guard != guards.GuardInboundRateLimit {
		t.Fatalf("Evaluate after 2 committed slots err = %v, want TripError(inbound_rate_limit)", err)
	}
}
