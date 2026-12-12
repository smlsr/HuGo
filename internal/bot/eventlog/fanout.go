package eventlog

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultSubBufferSize = 64
	defaultSubMaxQueue   = 16384
	replayPageSize       = 500
)

// Filter selects which events an in-process Subscription receives and where
// cursor replay begins. Account scoping is always enforced from ctx.
type Filter struct {
	// BotID restricts delivery to events with matching envelope BotID when non-empty.
	BotID string

	// ConversationID restricts delivery to events with matching envelope
	// ConversationID when non-empty.
	ConversationID string

	// SinceSeq replays committed events strictly after this sequence number
	// (seq > SinceSeq). Zero replays from seq 1; negative values are rejected.
	SinceSeq int64

	// BufferSize configures the buffered Events() channel capacity (default 64).
	BufferSize int

	// MaxQueueSize bounds the per-subscriber pending live buffer before the
	// subscriber is terminated with ErrSlowConsumer (default 16384).
	MaxQueueSize int
}

// ReplayFunc reads a page of persisted events strictly after afterSeq.
type ReplayFunc func(ctx context.Context, afterSeq int64, limit int) ([]gen.EventEnvelope, error)

// Subscription represents an active in-process event stream subscription with
// exact-once cursor replay followed by live delivery.
type Subscription struct {
	id             uint64
	hub            *Hub
	accountID      string
	botID          string
	conversationID string
	maxQueue       int

	out    chan gen.EventEnvelope
	notify chan struct{}
	stopCh chan struct{}
	doneCh chan struct{}

	mu         sync.Mutex
	replaying  bool
	liveBuf    []gen.EventEnvelope
	overflowed bool
	closed     bool
	err        error

	stopOnce sync.Once
}

// Events returns the receive-only channel of matching EventEnvelopes in strict
// ascending seq order. It is closed when the subscription ends.
func (s *Subscription) Events() <-chan gen.EventEnvelope {
	return s.out
}

// Err returns the terminal error that ended the subscription, or nil on clean
// Close. Callers should inspect Err after Events() closes.
func (s *Subscription) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close unsubscribes and waits for the subscription pump to exit and close
// Events(). Close is idempotent.
func (s *Subscription) Close() error {
	if s == nil {
		return nil
	}
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		close(s.stopCh)
	})
	<-s.doneCh
	return nil
}

func (s *Subscription) matches(env gen.EventEnvelope) bool {
	if env.AccountID != s.accountID {
		return false
	}
	if s.botID != "" && env.BotID != s.botID {
		return false
	}
	if s.conversationID != "" && env.ConversationID != s.conversationID {
		return false
	}
	return true
}

func (s *Subscription) enqueue(env gen.EventEnvelope) {
	s.mu.Lock()
	if s.closed || s.overflowed {
		s.mu.Unlock()
		return
	}
	if len(s.liveBuf) >= s.maxQueue {
		s.overflowed = true
		s.mu.Unlock()
		s.signal()
		return
	}
	s.liveBuf = append(s.liveBuf, env)
	s.mu.Unlock()
	s.signal()
}

func (s *Subscription) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *Subscription) setErr(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *Subscription) run(ctx context.Context, sinceSeq int64, replay ReplayFunc) {
	defer func() {
		s.hub.remove(s.id)
		s.mu.Lock()
		s.closed = true
		s.liveBuf = nil
		s.mu.Unlock()
		close(s.out)
		close(s.doneCh)
	}()

	lastSeq := sinceSeq

	deliver := func(env gen.EventEnvelope) bool {
		if env.Seq <= lastSeq {
			return true
		}
		select {
		case s.out <- env:
			lastSeq = env.Seq
			return true
		case <-s.stopCh:
			return false
		case <-ctx.Done():
			s.setErr(ctx.Err())
			return false
		}
	}

	// Phase 1: Replay persisted events strictly after sinceSeq.
	// Because s was registered in hub.subs BEFORE replay starts, any live event
	// committed concurrently with replay is captured in s.liveBuf.
	if replay != nil {
		cursor := sinceSeq
		for {
			if ctx.Err() != nil {
				s.setErr(ctx.Err())
				return
			}
			select {
			case <-s.stopCh:
				return
			default:
			}

			page, err := replay(ctx, cursor, replayPageSize)
			if err != nil {
				if ctx.Err() != nil {
					s.setErr(ctx.Err())
				} else {
					s.setErr(err)
				}
				return
			}
			prevCursor := cursor
			for _, env := range page {
				if !deliver(env) {
					return
				}
				if env.Seq > cursor {
					cursor = env.Seq
				}
			}
			if len(page) < replayPageSize || cursor == prevCursor {
				break
			}
		}
	}

	// Phase 2: Drain any overlapping live events captured during replay,
	// deduplicating by seq <= lastSeq, then flip atomically into live mode.
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		if s.overflowed {
			s.mu.Unlock()
			s.setErr(ErrSlowConsumer)
			return
		}
		if len(s.liveBuf) == 0 {
			s.replaying = false
			s.mu.Unlock()
			break
		}
		batch := s.liveBuf
		s.liveBuf = nil
		s.mu.Unlock()

		sort.SliceStable(batch, func(i, j int) bool {
			return batch[i].Seq < batch[j].Seq
		})
		for _, env := range batch {
			if !deliver(env) {
				return
			}
		}
	}

	// Phase 3: Live streaming delivery.
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		if s.overflowed {
			s.mu.Unlock()
			s.setErr(ErrSlowConsumer)
			return
		}
		if len(s.liveBuf) > 0 {
			batch := s.liveBuf
			s.liveBuf = nil
			s.mu.Unlock()

			sort.SliceStable(batch, func(i, j int) bool {
				return batch[i].Seq < batch[j].Seq
			})
			for _, env := range batch {
				if !deliver(env) {
					return
				}
			}
			continue
		}
		s.mu.Unlock()

		select {
		case <-s.notify:
		case <-s.stopCh:
			return
		case <-ctx.Done():
			s.setErr(ctx.Err())
			return
		}
	}
}

// Hub manages in-process event subscriptions by account, bot, and conversation
// with gapless cursor-replay handoff and non-blocking Publish.
type Hub struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]*Subscription
	closed bool
}

// NewHub creates an empty in-process fan-out Hub.
func NewHub() *Hub {
	return &Hub{
		subs: make(map[uint64]*Subscription),
	}
}

// Subscribe registers a new subscriber before launching replay so no live event
// committed during replay can be missed or duplicated.
func (h *Hub) Subscribe(ctx context.Context, accountID string, f Filter, replay ReplayFunc) (*Subscription, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil, ports.ErrMissingAccount
	}
	if f.SinceSeq < 0 {
		return nil, fmt.Errorf("%w: since_seq must be non-negative", ports.ErrInvalidInput)
	}
	bufSize := f.BufferSize
	if bufSize <= 0 {
		bufSize = defaultSubBufferSize
	}
	maxQueue := f.MaxQueueSize
	if maxQueue <= 0 {
		maxQueue = defaultSubMaxQueue
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, ErrClosed
	}
	h.nextID++
	id := h.nextID
	sub := &Subscription{
		id:             id,
		hub:            h,
		accountID:      accountID,
		botID:          strings.TrimSpace(f.BotID),
		conversationID: strings.TrimSpace(f.ConversationID),
		maxQueue:       maxQueue,
		out:            make(chan gen.EventEnvelope, bufSize),
		notify:         make(chan struct{}, 1),
		stopCh:         make(chan struct{}),
		doneCh:         make(chan struct{}),
		replaying:      true,
	}
	h.subs[id] = sub
	h.mu.Unlock()

	go sub.run(ctx, f.SinceSeq, replay)
	return sub, nil
}

// Publish fans env out to every matching active subscriber without blocking.
func (h *Hub) Publish(env gen.EventEnvelope) {
	h.mu.RLock()
	if h.closed || len(h.subs) == 0 {
		h.mu.RUnlock()
		return
	}
	targets := make([]*Subscription, 0, len(h.subs))
	for _, sub := range h.subs {
		if sub.matches(env) {
			targets = append(targets, sub)
		}
	}
	h.mu.RUnlock()

	for _, sub := range targets {
		sub.enqueue(env)
	}
}

// Close terminates all active subscriptions and prevents new subscriptions.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	subs := make([]*Subscription, 0, len(h.subs))
	for _, sub := range h.subs {
		subs = append(subs, sub)
	}
	h.mu.Unlock()

	for _, sub := range subs {
		_ = sub.Close()
	}
}

func (h *Hub) remove(id uint64) {
	h.mu.Lock()
	delete(h.subs, id)
	h.mu.Unlock()
}
