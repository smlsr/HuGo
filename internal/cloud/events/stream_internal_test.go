package events

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	gen "github.com/hugo-ai/hugo/api/gen"
)

// TestBugbotR4_1_DeliverLiveOverflowStillAppliesCursorAttachesForLaterLiveSubs
// verifies Bugbot Round 4 finding 1: when a replaying streamSub hits
// liveBuffer saturation during deliverLive, deliverLive finishes scanning the
// remaining subscriptions in c.subs (whose map iteration order is randomized)
// and applies noteDevice + attachDurableUpdate for every live streamSub before
// calling triggerSlowConsumer so snapshotResumeCursor never drops durable
// cursor updates regardless of map order.
func TestBugbotR4_1_DeliverLiveOverflowStillAppliesCursorAttachesForLaterLiveSubs(t *testing.T) {
	const (
		accountID  = "01J00000000000000000000010"
		botAtlasID = "01J000000000000000000ATLAS"
		devAID     = "01J0000000000000000000DEV1"
		devBID     = "01J0000000000000000000DEV2"
		iterations = 50
		replaySubs = 8
	)

	presData, err := json.Marshal(gen.BotPresenceEvent{
		BotID:    botAtlasID,
		DeviceID: devBID,
		Online:   true,
		State:    "online",
	})
	if err != nil {
		t.Fatalf("marshal presence payload: %v", err)
	}
	env := gen.EventEnvelope{
		Type:      TopicBotPresence,
		AccountID: accountID,
		DeviceID:  devBID,
		BotID:     botAtlasID,
		Seq:       5,
		Fence:     1,
		At:        time.Date(2026, 12, 12, 21, 0, 0, 0, time.UTC),
		Data:      presData,
	}
	rawEnv, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	durableEv := liveEvent{
		envelope:  env,
		rawJSON:   rawEnv,
		ephemeral: false,
	}

	h := &Handler{sendQueueSize: 4}
	maxBuf := max(h.sendQueueSize*4, 1024)

	t.Run("already_flushed_presence_sub_advances_cursor_on_overflow", func(t *testing.T) {
		for iter := 0; iter < iterations; iter++ {
			ctx, cancel := context.WithCancel(context.Background())
			conn := &clientConn{
				h:         h,
				accountID: accountID,
				ctx:       ctx,
				cancel:    cancel,
				sendCh:    make(chan outboundFrame, h.sendQueueSize),
				evictCh:   make(chan struct{}),
				subs:      make(map[string]*streamSub, replaySubs+1),
			}

			// Live subscription already advanced devA=50 and already flushed
			// the PresenceHub copy of devB:5.
			subLive := newStreamSub("bot:"+botAtlasID, botAtlasID, "", "", SinceCursor{Seq: 0})
			subLive.replaying = false
			subLive.advanceWritten(devAID, 50)
			flushedEph := &ephemeralWriteState{}
			flushedEph.markFlushed()
			subLive.recordEphemeralLocked(eventSignature(env), flushedEph)
			conn.subs[subLive.streamKey] = subLive

			// Register multiple saturated replaying subscriptions that also
			// match env (account-wide with since=50) so randomized map order
			// hits saturated replaying subs before subLive on the vast majority
			// of iterations.
			for j := 0; j < replaySubs; j++ {
				key := fmt.Sprintf("acct:%s:replay-%d", accountID, j)
				subReplay := newStreamSub(key, "", "", "", SinceCursor{Seq: 50})
				subReplay.replaying = true
				subReplay.liveBuffer = make([]liveEvent, maxBuf)
				conn.subs[key] = subReplay
			}

			conn.deliverLive(durableEv)

			if !conn.evicted.Load() {
				cancel()
				t.Fatalf("iter %d: expected slow_consumer eviction on saturated liveBuffer", iter)
			}
			if got := subLive.snapshotCursor().perDevice[devBID]; got != 5 {
				cancel()
				t.Fatalf("iter %d: subLive writtenPerDevice[%s] = %d, want 5", iter, devBID, got)
			}

			cursor := conn.snapshotResumeCursor()
			if cursor.Composite == "" {
				cancel()
				t.Fatalf("iter %d: expected composite resume cursor including devB:5, got scalar %d", iter, cursor.Scalar)
			}
			parsed, perr := ParseSinceString(cursor.Composite)
			if perr != nil {
				cancel()
				t.Fatalf("iter %d: ParseSinceString(%q): %v", iter, cursor.Composite, perr)
			}
			if parsed.PerDevice[devAID] != 50 || parsed.PerDevice[devBID] != 5 {
				cancel()
				t.Fatalf("iter %d: resume cursor %q = %+v, want devA=50 and devB=5", iter, cursor.Composite, parsed)
			}
			cancel()
		}
	})

	t.Run("unseen_durable_event_notes_device_on_overflow_without_enqueuing", func(t *testing.T) {
		for iter := 0; iter < iterations; iter++ {
			ctx, cancel := context.WithCancel(context.Background())
			conn := &clientConn{
				h:         h,
				accountID: accountID,
				ctx:       ctx,
				cancel:    cancel,
				sendCh:    make(chan outboundFrame, h.sendQueueSize),
				evictCh:   make(chan struct{}),
				subs:      make(map[string]*streamSub, replaySubs+1),
			}

			// Live subscription already advanced devA=50 and has NOT seen
			// devB:5 via PresenceHub yet.
			subLive := newStreamSub("bot:"+botAtlasID, botAtlasID, "", "", SinceCursor{Seq: 0})
			subLive.replaying = false
			subLive.advanceWritten(devAID, 50)
			conn.subs[subLive.streamKey] = subLive

			for j := 0; j < replaySubs; j++ {
				key := fmt.Sprintf("acct:%s:replay-%d", accountID, j)
				subReplay := newStreamSub(key, "", "", "", SinceCursor{Seq: 50})
				subReplay.replaying = true
				subReplay.liveBuffer = make([]liveEvent, maxBuf)
				conn.subs[key] = subReplay
			}

			conn.deliverLive(durableEv)

			if !conn.evicted.Load() {
				cancel()
				t.Fatalf("iter %d: expected slow_consumer eviction on saturated liveBuffer", iter)
			}
			if len(conn.sendCh) != 0 {
				cancel()
				t.Fatalf("iter %d: expected zero enqueued frames on liveBuffer overflow, got %d", iter, len(conn.sendCh))
			}

			cursor := conn.snapshotResumeCursor()
			if cursor.Composite == "" {
				cancel()
				t.Fatalf("iter %d: expected composite resume cursor noting devB:0, got scalar %d", iter, cursor.Scalar)
			}
			parsed, perr := ParseSinceString(cursor.Composite)
			if perr != nil {
				cancel()
				t.Fatalf("iter %d: ParseSinceString(%q): %v", iter, cursor.Composite, perr)
			}
			if parsed.PerDevice[devAID] != 50 || parsed.PerDevice[devBID] != 0 {
				cancel()
				t.Fatalf("iter %d: resume cursor %q = %+v, want devA=50 and devB=0", iter, cursor.Composite, parsed)
			}
			cancel()
		}
	})
}
