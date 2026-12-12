package hub

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

func newLifecycleTestSession(id, accountID, deviceID, botID string) *Session {
	return newSession(sessionParams{
		id:           id,
		deviceID:     deviceID,
		accountID:    accountID,
		deviceName:   "test-device",
		deviceKind:   "desktop",
		version:      "0.2.0.0.dev",
		platform:     prodcap.PlatformHugod,
		botIDs:       []string{botID},
		replica:      "hub-test",
		connectedAt:  time.Now().UTC(),
		maxStreams:   DefaultMaxStreams,
		maxBodyBytes: DefaultMaxBodyBytes,
		keepAlive:    DefaultKeepAliveInterval,
		closeGrace:   50 * time.Millisecond,
	})
}

func drainPresenceEvents(t *testing.T, ch <-chan ports.BusMessage) []gen.BotPresenceEvent {
	t.Helper()
	var out []gen.BotPresenceEvent
	for {
		select {
		case msg := <-ch:
			_, ev, err := gen.DecodeEventEnvelope(msg.Payload)
			if err != nil {
				t.Fatalf("decode presence: %v", err)
			}
			if bp, ok := ev.(*gen.BotPresenceEvent); ok && bp != nil {
				out = append(out, *bp)
			}
		default:
			return out
		}
	}
}

func TestAC4_AtomicPredecessorHandoffMidReplacementEviction(t *testing.T) {
	ctx := context.Background()
	bus := fakes.NewMemoryBus(ports.RealClock{})
	sub, err := bus.Subscribe(ctx, string(gen.EventTypeBotPresence))
	if err != nil {
		t.Fatalf("subscribe bot.presence: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	var (
		mu         sync.Mutex
		registered []string
		removed    []string
	)
	h := New(Config{
		Bus: bus,
		OnSessionRegistered: func(_ context.Context, info SessionInfo) {
			mu.Lock()
			registered = append(registered, info.ID)
			mu.Unlock()
		},
		OnSessionRemoved: func(_ context.Context, info SessionInfo) {
			mu.Lock()
			removed = append(removed, info.ID)
			mu.Unlock()
		},
	})
	defer func() { _ = h.Close() }()

	const (
		accountID = "01J0000000000000000000000A"
		deviceID  = "01J00000000000000000000051"
		botID     = "01J000000000000000000000B1"
	)

	// 1. Register and announce sess1 online.
	s1 := newLifecycleTestSession("ts_1", accountID, deviceID, botID)
	if replaced, ok := h.registerSession(s1); !ok || replaced != nil {
		t.Fatalf("register s1: replaced=%v ok=%v", replaced, ok)
	}
	if !h.announceOnline(ctx, s1) {
		t.Fatalf("announceOnline(s1) = false, want true")
	}

	// 2. Register replacement s2 — Registry.Register MUST atomically mark s1
	// superseded and link s1 onto s2.predecessor under Registry.mu BEFORE any
	// post-register line in ServeHTTP executes.
	s2 := newLifecycleTestSession("ts_2", accountID, deviceID, botID)
	replaced, ok := h.registerSession(s2)
	if !ok || replaced != s1 {
		t.Fatalf("register s2: replaced=%v ok=%v, want s1", replaced, ok)
	}
	if !s1.isSuperseded() {
		t.Fatalf("expected s1 to be marked superseded atomically inside registerSession")
	}

	// 3. Evict device in the exact window right after registerSession(s2),
	// before ServeHTTP closes s1, writes ReadyFrame, or calls announceOnline(s2).
	if !h.EvictDevice(ctx, deviceID, CloseCodeUnauthorized, authdevices.CodeDeviceRevoked) {
		t.Fatalf("EvictDevice returned false, want true")
	}

	// 4. Simulate ServeHTTP resuming on s2 (failed ReadyFrame / announceOnline /
	// cleanup) — must emit ZERO duplicate offline or inverted online events.
	if h.announceOnline(ctx, s2) {
		t.Fatalf("announceOnline(s2) after eviction = true, want false")
	}
	h.releasePredecessorChainOffline(ctx, s2, "disconnected", "ready_write_failed")

	events := drainPresenceEvents(t, sub.Messages())
	if len(events) != 2 || !events[0].Online || events[1].Online {
		t.Fatalf("presence events = %+v, want exactly [online, offline]", events)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(registered) != 1 || registered[0] != "ts_1" {
		t.Fatalf("registered hooks = %v, want [ts_1]", registered)
	}
	if len(removed) != 1 || removed[0] != "ts_1" {
		t.Fatalf("removed hooks = %v, want [ts_1]", removed)
	}
}

func TestAC4_AtomicPredecessorChainTripleReconnectEviction(t *testing.T) {
	ctx := context.Background()
	bus := fakes.NewMemoryBus(ports.RealClock{})
	sub, err := bus.Subscribe(ctx, string(gen.EventTypeBotPresence))
	if err != nil {
		t.Fatalf("subscribe bot.presence: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	var (
		mu      sync.Mutex
		removed []string
	)
	h := New(Config{
		Bus: bus,
		OnSessionRemoved: func(_ context.Context, info SessionInfo) {
			mu.Lock()
			removed = append(removed, info.ID)
			mu.Unlock()
		},
	})
	defer func() { _ = h.Close() }()

	const (
		accountID = "01J0000000000000000000000A"
		deviceID  = "01J00000000000000000000052"
		botID     = "01J000000000000000000000B2"
	)

	s1 := newLifecycleTestSession("ts_chain_1", accountID, deviceID, botID)
	s2 := newLifecycleTestSession("ts_chain_2", accountID, deviceID, botID)
	s3 := newLifecycleTestSession("ts_chain_3", accountID, deviceID, botID)

	if _, ok := h.registerSession(s1); !ok || !h.announceOnline(ctx, s1) {
		t.Fatalf("setup s1 online failed")
	}
	// s2 supersedes s1, then s3 supersedes s2 before s2 goes online.
	if rep, ok := h.registerSession(s2); !ok || rep != s1 {
		t.Fatalf("register s2 failed")
	}
	if rep, ok := h.registerSession(s3); !ok || rep != s2 {
		t.Fatalf("register s3 failed")
	}

	// s2's failing ServeHTTP sees s2.isSuperseded() == true so it must NOT
	// release s1; s3 owns the chain until s3 either goes online or is evicted.
	if !s2.isSuperseded() {
		t.Fatalf("expected s2 superseded")
	}
	if h.announceOnline(ctx, s2) {
		t.Fatalf("announceOnline(s2) after supersession = true, want false")
	}
	if preEvict := drainPresenceEvents(t, sub.Messages()); len(preEvict) != 1 || !preEvict[0].Online {
		t.Fatalf("unexpected events before s3 eviction: %+v", preEvict)
	}

	// Evict s3 via Hub.Close before s3 goes online: s1 must receive offline ONCE.
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	postClose := drainPresenceEvents(t, sub.Messages())
	if len(postClose) != 1 || postClose[0].Online {
		t.Fatalf("post-close presence events = %+v, want exactly [offline]", postClose)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(removed) != 1 || removed[0] != "ts_chain_1" {
		t.Fatalf("removed hooks = %v, want [ts_chain_1]", removed)
	}
}
