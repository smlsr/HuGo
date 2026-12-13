package hub

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/api/gen"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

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

// TestAC4_EvictionOwnsPredecessorDuringCloseGrace deterministically reproduces
// ServeHTTP unblocking during finalizeEviction's closeGrace window while a
// predecessor chain is attached to the evicted session. Both EvictDevice and
// Hub.Close must retain exclusive ownership of the predecessor chain, complete
// offline bot.presence publication + OnSessionRemoved BEFORE returning, and log
// outcome="evicted" (never outcome="disconnected").
func TestAC4_EvictionOwnsPredecessorDuringCloseGrace(t *testing.T) {
	for _, tc := range []struct {
		name       string
		evict      func(ctx context.Context, h *Hub, deviceID string)
		wantReason string
	}{
		{
			name: "EvictDevice",
			evict: func(ctx context.Context, h *Hub, deviceID string) {
				if !h.EvictDevice(ctx, deviceID, CloseCodeUnauthorized, authdevices.CodeDeviceRevoked) {
					t.Errorf("EvictDevice returned false, want true")
				}
			},
			wantReason: authdevices.CodeDeviceRevoked,
		},
		{
			name: "HubClose",
			evict: func(_ context.Context, h *Hub, _ string) {
				if err := h.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			},
			wantReason: "hub_shutdown",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			bus := fakes.NewMemoryBus(ports.RealClock{})
			sub, err := bus.Subscribe(ctx, string(gen.EventTypeBotPresence))
			if err != nil {
				t.Fatalf("subscribe bot.presence: %v", err)
			}
			defer func() { _ = sub.Unsubscribe() }()

			logBuf := &syncLogBuffer{}
			logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

			var (
				removedCount atomic.Int32
				removedMu    sync.Mutex
				removedIDs   []string
			)
			h := New(Config{
				Bus:        bus,
				Logger:     logger,
				CloseGrace: 120 * time.Millisecond,
				OnSessionRemoved: func(_ context.Context, info SessionInfo) {
					// Add brief work inside hook to ensure Evict/Close waits for
					// full callback completion before returning.
					time.Sleep(15 * time.Millisecond)
					removedMu.Lock()
					removedIDs = append(removedIDs, info.ID)
					removedMu.Unlock()
					removedCount.Add(1)
				},
			})
			defer func() { _ = h.Close() }()

			// Establish a real WebSocket whose client intentionally does NOT
			// read close frames so s2.CloseWithCode blocks for closeGrace while
			// marking s2.closed = true immediately.
			serverWSCh := make(chan *websocket.Conn, 1)
			wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
				if err != nil {
					return
				}
				serverWSCh <- ws
				<-r.Context().Done()
			}))
			defer wsSrv.Close()

			dialCtx, dialCancel := context.WithTimeout(ctx, 3*time.Second)
			defer dialCancel()
			clientWS, _, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(wsSrv.URL, "http"), nil)
			if err != nil {
				t.Fatalf("dial wsSrv: %v", err)
			}
			defer func() { _ = clientWS.CloseNow() }()
			serverWS := <-serverWSCh

			const (
				accountID = "01J0000000000000000000000A"
				deviceID  = "01J00000000000000000000053"
				botID     = "01J000000000000000000000B3"
			)

			// 1. Register s1 and announce online.
			s1 := newLifecycleTestSession("ts_grace_1", accountID, deviceID, botID)
			if _, ok := h.registerSession(s1); !ok || !h.announceOnline(ctx, s1) {
				t.Fatalf("setup s1 online failed")
			}

			// 2. Register replacement s2 holding serverWS (with 120ms closeGrace).
			s2 := newSession(sessionParams{
				id:           "ts_grace_2",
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
				closeGrace:   120 * time.Millisecond,
				ws:           serverWS,
			})
			if rep, ok := h.registerSession(s2); !ok || rep != s1 {
				t.Fatalf("register s2 failed: rep=%v ok=%v", rep, ok)
			}

			// 3. Launch eviction (EvictDevice or Hub.Close) concurrently; wait
			// until s2.IsClosed() becomes true during CloseWithCode's closeGrace,
			// then execute ServeHTTP's unblocked cleanup path while eviction is
			// still in closeGrace.
			evictDone := make(chan struct{})
			go func() {
				defer close(evictDone)
				tc.evict(ctx, h, deviceID)
			}()

			deadline := time.Now().Add(2 * time.Second)
			for !s2.IsClosed() {
				if time.Now().After(deadline) {
					t.Fatalf("timed out waiting for s2.IsClosed() during eviction")
				}
				time.Sleep(time.Millisecond)
			}

			// ServeHTTP unblocks here during closeGrace: announceOnline must
			// return false without detaching s1, and RemoveIfMatch must return
			// false so ServeHTTP leaves predecessor ownership to finalizeEviction.
			if h.announceOnline(ctx, s2) {
				t.Fatalf("announceOnline(s2) during eviction closeGrace = true, want false")
			}
			if removed := h.sessions.RemoveIfMatch(s2.DeviceID(), s2.ID()); removed {
				t.Fatalf("RemoveIfMatch(s2) during eviction closeGrace = true, want false")
			}

			// Wait for EvictDevice / Hub.Close to return; BOTH OnSessionRemoved
			// AND offline presence MUST already be complete at the instant it
			// returns (zero polling).
			<-evictDone

			if got := removedCount.Load(); got != 1 {
				t.Fatalf("OnSessionRemoved count immediately after %s return = %d, want 1", tc.name, got)
			}
			removedMu.Lock()
			if len(removedIDs) != 1 || removedIDs[0] != "ts_grace_1" {
				removedMu.Unlock()
				t.Fatalf("removedIDs = %v, want [ts_grace_1]", removedIDs)
			}
			removedMu.Unlock()

			events := drainPresenceEvents(t, sub.Messages())
			if len(events) != 2 || !events[0].Online || events[1].Online {
				t.Fatalf("presence events immediately after %s return = %+v, want [online, offline]", tc.name, events)
			}

			logs := logBuf.String()
			if !strings.Contains(logs, `"outcome":"evicted"`) || !strings.Contains(logs, `"reason":"`+tc.wantReason+`"`) {
				t.Fatalf("expected evicted log with reason=%s, got:\n%s", tc.wantReason, logs)
			}
			if strings.Contains(logs, `"outcome":"disconnected"`) {
				t.Fatalf("unexpected disconnected log emitted on eviction:\n%s", logs)
			}
		})
	}
}

// TestAC4_EvictionWaitsForInFlightAnnounceOnline verifies that when EvictDevice
// begins while announceOnline holds sess.eventMu, EvictDevice blocks until
// announceOnline finishes and then emits offline + OnSessionRemoved in strict
// order before returning.
func TestAC4_EvictionWaitsForInFlightAnnounceOnline(t *testing.T) {
	ctx := context.Background()
	bus := fakes.NewMemoryBus(ports.RealClock{})
	sub, err := bus.Subscribe(ctx, string(gen.EventTypeBotPresence))
	if err != nil {
		t.Fatalf("subscribe bot.presence: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	inHook := make(chan struct{})
	releaseHook := make(chan struct{})
	var (
		mu         sync.Mutex
		hookOrder  []string
		s2Announce bool
	)

	h := New(Config{
		Bus: bus,
		OnSessionRegistered: func(_ context.Context, info SessionInfo) {
			mu.Lock()
			hookOrder = append(hookOrder, "registered:"+info.ID)
			isS2 := info.ID == "ts_inflight_2"
			mu.Unlock()
			if isS2 {
				close(inHook)
				<-releaseHook
			}
		},
		OnSessionRemoved: func(_ context.Context, info SessionInfo) {
			mu.Lock()
			hookOrder = append(hookOrder, "removed:"+info.ID)
			mu.Unlock()
		},
	})
	defer func() { _ = h.Close() }()

	const (
		accountID = "01J0000000000000000000000A"
		deviceID  = "01J00000000000000000000054"
		botID     = "01J000000000000000000000B4"
	)

	s1 := newLifecycleTestSession("ts_inflight_1", accountID, deviceID, botID)
	if _, ok := h.registerSession(s1); !ok || !h.announceOnline(ctx, s1) {
		t.Fatalf("setup s1 online failed")
	}

	s2 := newLifecycleTestSession("ts_inflight_2", accountID, deviceID, botID)
	if rep, ok := h.registerSession(s2); !ok || rep != s1 {
		t.Fatalf("register s2 failed")
	}

	announceDone := make(chan struct{})
	go func() {
		defer close(announceDone)
		ok := h.announceOnline(ctx, s2)
		mu.Lock()
		s2Announce = ok
		mu.Unlock()
	}()

	<-inHook

	evictDone := make(chan bool, 1)
	go func() {
		evictDone <- h.EvictDevice(ctx, deviceID, CloseCodeUnauthorized, authdevices.CodeDeviceRevoked)
	}()

	// EvictDevice MUST wait on s2.eventMu while announceOnline is in-flight.
	select {
	case <-evictDone:
		t.Fatalf("EvictDevice returned while announceOnline was still in-flight")
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseHook)
	if evicted := <-evictDone; !evicted {
		t.Fatalf("EvictDevice returned false, want true")
	}
	<-announceDone

	mu.Lock()
	defer mu.Unlock()
	if !s2Announce {
		t.Fatalf("announceOnline(s2) = false, want true")
	}
	wantHooks := []string{"registered:ts_inflight_1", "registered:ts_inflight_2", "removed:ts_inflight_2"}
	if len(hookOrder) != len(wantHooks) {
		t.Fatalf("hookOrder = %v, want %v", hookOrder, wantHooks)
	}
	for i := range wantHooks {
		if hookOrder[i] != wantHooks[i] {
			t.Fatalf("hookOrder[%d] = %q, want %q (all=%v)", i, hookOrder[i], wantHooks[i], hookOrder)
		}
	}
	events := drainPresenceEvents(t, sub.Messages())
	if len(events) != 3 || !events[0].Online || !events[1].Online || events[2].Online {
		t.Fatalf("presence events = %+v, want [online, online, offline]", events)
	}
}
