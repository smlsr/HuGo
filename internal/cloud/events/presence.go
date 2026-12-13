// Package events implements the cloud-side WebSocket event stream handler
// (`openEventStream`, GET /api/v1/events) with cursor replay from
// `device_events`, per-subscription Casbin authorization, slow-consumer
// eviction with resumable cursors, and live `bot.presence` / `computer.state`
// fan-out (ticket API-EVENTS).
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// TopicBotPresence is the canonical ports.Bus topic for bot.presence events.
	TopicBotPresence = string(gen.EventTypeBotPresence)

	// TopicComputerState is the canonical ports.Bus topic for computer.state events.
	TopicComputerState = string(gen.EventTypeComputerState)

	// RepoNamePresence is the app.App.Repos registration key for PresenceHub.
	RepoNamePresence = "events.presence"
)

// BotPresenceSnapshot holds the latest normalized bot.presence event observed
// for a single bot within an account.
type BotPresenceSnapshot struct {
	AccountID string
	BotID     string
	DeviceID  string
	Online    bool
	State     string
	At        time.Time
	Envelope  gen.EventEnvelope
}

// ComputerStateSnapshot holds the latest normalized computer.state event
// observed for a companion computer within an account.
type ComputerStateSnapshot struct {
	AccountID     string
	ComputerID    string
	DeviceID      string
	State         string
	PreviousState string
	Provider      string
	Reason        string
	At            time.Time
	Envelope      gen.EventEnvelope
}

// PresenceDelivery represents one validated, tenant-scoped presence or
// companion-computer lifecycle event ready for WebSocket fan-out.
type PresenceDelivery struct {
	Topic      string
	AccountID  string
	BotID      string
	ComputerID string
	Envelope   gen.EventEnvelope
	RawJSON    []byte
}

// PresenceListener receives tenant-scoped presence and computer-state updates.
// Implementations MUST NOT block the caller.
type PresenceListener func(PresenceDelivery)

// PresenceConfig configures a PresenceHub instance.
type PresenceConfig struct {
	Bus       ports.Bus
	BusLookup func() ports.Bus
	Clock     ports.Clock
	Logger    *slog.Logger
}

type accountEntityKey struct {
	accountID string
	entityID  string
}

type presenceSubEntry struct {
	id       uint64
	listener PresenceListener
}

// PresenceHub fans out live `bot.presence` and `computer.state` events from
// ports.Bus to tenant-scoped subscribers while maintaining latest snapshots
// per account. Bus subscriptions are reference-counted so idle hubs keep zero
// background goroutines running.
type PresenceHub struct {
	bus       ports.Bus
	busLookup func() ports.Bus
	clock     ports.Clock
	logger    *slog.Logger

	mu             sync.RWMutex
	closed         bool
	nextID         atomic.Uint64
	listeners      map[string]map[uint64]PresenceListener
	totalListeners int

	botSnapshots      map[accountEntityKey]BotPresenceSnapshot
	computerSnapshots map[accountEntityKey]ComputerStateSnapshot

	busMu       sync.Mutex
	busAttached ports.Bus
	busCancel   context.CancelFunc
	busSubs     []ports.Subscription
	busWG       sync.WaitGroup
}

// NewPresenceHub constructs a PresenceHub for bot.presence and computer.state
// fan-out.
func NewPresenceHub(cfg PresenceConfig) *PresenceHub {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &PresenceHub{
		bus:               cfg.Bus,
		busLookup:         cfg.BusLookup,
		clock:             clk,
		logger:            logger,
		listeners:         make(map[string]map[uint64]PresenceListener),
		botSnapshots:      make(map[accountEntityKey]BotPresenceSnapshot),
		computerSnapshots: make(map[accountEntityKey]ComputerStateSnapshot),
	}
}

func (p *PresenceHub) resolveBus() ports.Bus {
	if p == nil {
		return nil
	}
	if p.bus != nil {
		return p.bus
	}
	if p.busLookup != nil {
		return p.busLookup()
	}
	return nil
}

// SubscribeAccount registers listener to receive live `bot.presence` and
// `computer.state` deliveries strictly belonging to accountID. Bus
// subscriptions on `bot.presence` and `computer.state` are acquired
// synchronously on the first active listener and released when the final
// listener unsubscribes.
func (p *PresenceHub) SubscribeAccount(accountID string, listener PresenceListener) (func(), error) {
	if p == nil {
		return func() {}, nil
	}
	acct := strings.TrimSpace(accountID)
	if acct == "" || listener == nil {
		return nil, fmt.Errorf("%w: account_id and listener are required", ports.ErrInvalidInput)
	}

	id := p.nextID.Add(1)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.New("events/presence: hub is closed")
	}
	if p.listeners[acct] == nil {
		p.listeners[acct] = make(map[uint64]PresenceListener)
	}
	p.listeners[acct][id] = listener
	p.totalListeners++
	p.mu.Unlock()

	if err := p.ensureBusSubscribed(); err != nil {
		p.removeListener(acct, id)
		return nil, err
	}

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			p.removeListener(acct, id)
		})
	}
	return cancel, nil
}

func (p *PresenceHub) removeListener(acct string, id uint64) {
	p.mu.Lock()
	if acctMap, ok := p.listeners[acct]; ok {
		if _, exists := acctMap[id]; exists {
			delete(acctMap, id)
			p.totalListeners--
		}
		if len(acctMap) == 0 {
			delete(p.listeners, acct)
		}
	}
	empty := p.totalListeners == 0
	p.mu.Unlock()

	if empty {
		p.stopBusSubscriptions()
	}
}

func (p *PresenceHub) ensureBusSubscribed() error {
	bus := p.resolveBus()
	if bus == nil {
		return nil
	}

	p.busMu.Lock()
	defer p.busMu.Unlock()

	p.mu.RLock()
	closed := p.closed
	active := p.totalListeners > 0
	p.mu.RUnlock()
	if closed || !active {
		return nil
	}
	if p.busAttached == bus && len(p.busSubs) > 0 {
		return nil
	}
	p.stopBusLocked()

	runCtx, cancel := context.WithCancel(context.Background())
	topics := []string{TopicBotPresence, TopicComputerState}
	subs := make([]ports.Subscription, 0, len(topics))
	for _, topic := range topics {
		sub, err := bus.Subscribe(runCtx, topic)
		if err != nil {
			cancel()
			for _, prev := range subs {
				_ = prev.Unsubscribe()
			}
			return fmt.Errorf("events/presence: subscribe %s: %w", topic, err)
		}
		subs = append(subs, sub)
	}

	p.busAttached = bus
	p.busCancel = cancel
	p.busSubs = subs
	for i, topic := range topics {
		sub := subs[i]
		p.busWG.Add(1)
		go func(t string, s ports.Subscription) {
			defer p.busWG.Done()
			p.readBusTopic(runCtx, t, s)
		}(topic, sub)
	}
	return nil
}

func (p *PresenceHub) readBusTopic(ctx context.Context, topic string, sub ports.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-sub.Messages():
			if !ok {
				return
			}
			p.dispatchPayload(topic, msg.Payload)
		}
	}
}

func (p *PresenceHub) stopBusSubscriptions() {
	p.busMu.Lock()
	defer p.busMu.Unlock()

	p.mu.RLock()
	stillActive := !p.closed && p.totalListeners > 0
	p.mu.RUnlock()
	if stillActive {
		return
	}
	p.stopBusLocked()
}

func (p *PresenceHub) stopBusLocked() {
	cancel := p.busCancel
	subs := p.busSubs
	p.busCancel = nil
	p.busSubs = nil
	p.busAttached = nil

	if cancel != nil {
		cancel()
	}
	for _, sub := range subs {
		_ = sub.Unsubscribe()
	}
	p.busWG.Wait()
}

// Close shuts down active bus subscriptions and clears listeners. Safe to call
// multiple times.
func (p *PresenceHub) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.listeners = make(map[string]map[uint64]PresenceListener)
	p.totalListeners = 0
	p.mu.Unlock()

	p.busMu.Lock()
	p.stopBusLocked()
	p.busMu.Unlock()
	return nil
}

// PublishBotPresence encodes and publishes a canonical `bot.presence` event
// envelope onto ports.Bus (or dispatches directly to local listeners when no
// bus is attached).
func (p *PresenceHub) PublishBotPresence(
	ctx context.Context,
	accountID string,
	botID string,
	deviceID string,
	online bool,
	state string,
) (gen.EventEnvelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct := strings.TrimSpace(accountID)
	bot := strings.TrimSpace(botID)
	dev := strings.TrimSpace(deviceID)
	if acct == "" || bot == "" {
		return gen.EventEnvelope{}, fmt.Errorf("%w: account_id and bot_id are required", ports.ErrInvalidInput)
	}
	st := strings.TrimSpace(state)
	if st == "" {
		if online {
			st = "online"
		} else {
			st = "offline"
		}
	}

	now := p.clock.Now().UTC().Truncate(time.Microsecond)
	env := gen.EventEnvelope{
		Type:      TopicBotPresence,
		AccountID: acct,
		DeviceID:  dev,
		BotID:     bot,
		Seq:       0,
		Fence:     0,
		At:        now,
	}
	evt := gen.BotPresenceEvent{
		BotID:    bot,
		Online:   online,
		DeviceID: dev,
		State:    st,
	}
	payload, err := gen.EncodeEventEnvelope(env, evt)
	if err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("events/presence: encode bot.presence: %w", err)
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return gen.EventEnvelope{}, err
	}

	p.recordBotSnapshot(acct, bot, evt, env)

	if bus := p.resolveBus(); bus != nil {
		if err := bus.Publish(ctx, TopicBotPresence, payload); err != nil {
			return gen.EventEnvelope{}, fmt.Errorf("events/presence: publish bot.presence: %w", err)
		}
		return env, nil
	}

	p.dispatchPayload(TopicBotPresence, payload)
	return env, nil
}

// PublishComputerState encodes and publishes a canonical `computer.state` event
// envelope onto ports.Bus (or dispatches directly to local listeners when no
// bus is attached).
func (p *PresenceHub) PublishComputerState(
	ctx context.Context,
	accountID string,
	computerID string,
	deviceID string,
	state string,
	previousState string,
	provider string,
	reason string,
) (gen.EventEnvelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	acct := strings.TrimSpace(accountID)
	comp := strings.TrimSpace(computerID)
	dev := strings.TrimSpace(deviceID)
	st := strings.TrimSpace(state)
	if acct == "" || comp == "" || st == "" {
		return gen.EventEnvelope{}, fmt.Errorf("%w: account_id, computer_id, and state are required", ports.ErrInvalidInput)
	}
	if dev == "" {
		dev = comp
	}

	now := p.clock.Now().UTC().Truncate(time.Microsecond)
	env := gen.EventEnvelope{
		Type:      TopicComputerState,
		AccountID: acct,
		DeviceID:  dev,
		Seq:       0,
		Fence:     0,
		At:        now,
	}
	evt := gen.ComputerStateEvent{
		ComputerID:    comp,
		State:         st,
		PreviousState: strings.TrimSpace(previousState),
		Provider:      strings.TrimSpace(provider),
		Reason:        strings.TrimSpace(reason),
	}
	payload, err := gen.EncodeEventEnvelope(env, evt)
	if err != nil {
		return gen.EventEnvelope{}, fmt.Errorf("events/presence: encode computer.state: %w", err)
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return gen.EventEnvelope{}, err
	}

	p.recordComputerSnapshot(acct, comp, evt, env)

	if bus := p.resolveBus(); bus != nil {
		if err := bus.Publish(ctx, TopicComputerState, payload); err != nil {
			return gen.EventEnvelope{}, fmt.Errorf("events/presence: publish computer.state: %w", err)
		}
		return env, nil
	}

	p.dispatchPayload(TopicComputerState, payload)
	return env, nil
}

// BotPresenceSnapshot returns the latest recorded presence snapshot for
// (accountID, botID).
func (p *PresenceHub) BotPresenceSnapshot(accountID, botID string) (BotPresenceSnapshot, bool) {
	if p == nil {
		return BotPresenceSnapshot{}, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	snap, ok := p.botSnapshots[accountEntityKey{
		accountID: strings.TrimSpace(accountID),
		entityID:  strings.TrimSpace(botID),
	}]
	return snap, ok
}

// ComputerStateSnapshot returns the latest recorded state snapshot for
// (accountID, computerID).
func (p *PresenceHub) ComputerStateSnapshot(accountID, computerID string) (ComputerStateSnapshot, bool) {
	if p == nil {
		return ComputerStateSnapshot{}, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	snap, ok := p.computerSnapshots[accountEntityKey{
		accountID: strings.TrimSpace(accountID),
		entityID:  strings.TrimSpace(computerID),
	}]
	return snap, ok
}

func (p *PresenceHub) recordBotSnapshot(acct, botID string, ev gen.BotPresenceEvent, env gen.EventEnvelope) {
	if acct == "" || botID == "" {
		return
	}
	p.mu.Lock()
	p.botSnapshots[accountEntityKey{accountID: acct, entityID: botID}] = BotPresenceSnapshot{
		AccountID: acct,
		BotID:     botID,
		DeviceID:  env.DeviceID,
		Online:    ev.Online,
		State:     ev.State,
		At:        env.At,
		Envelope:  env,
	}
	p.mu.Unlock()
}

func (p *PresenceHub) recordComputerSnapshot(acct, computerID string, ev gen.ComputerStateEvent, env gen.EventEnvelope) {
	if acct == "" || computerID == "" {
		return
	}
	p.mu.Lock()
	p.computerSnapshots[accountEntityKey{accountID: acct, entityID: computerID}] = ComputerStateSnapshot{
		AccountID:     acct,
		ComputerID:    computerID,
		DeviceID:      env.DeviceID,
		State:         ev.State,
		PreviousState: ev.PreviousState,
		Provider:      ev.Provider,
		Reason:        ev.Reason,
		At:            env.At,
		Envelope:      env,
	}
	p.mu.Unlock()
}

func (p *PresenceHub) dispatchPayload(topic string, payload []byte) {
	delivery, botEv, compEv, ok := decodePresenceDelivery(topic, payload, p.clock.Now().UTC())
	if !ok {
		if p.logger != nil {
			p.logger.LogAttrs(context.Background(), slog.LevelWarn, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "presence_dropped_invalid"),
			)
		}
		return
	}

	if botEv != nil && delivery.BotID != "" {
		p.recordBotSnapshot(delivery.AccountID, delivery.BotID, *botEv, delivery.Envelope)
	}
	if compEv != nil && delivery.ComputerID != "" {
		p.recordComputerSnapshot(delivery.AccountID, delivery.ComputerID, *compEv, delivery.Envelope)
	}

	p.mu.RLock()
	if p.closed {
		p.mu.RUnlock()
		return
	}
	acctListeners := p.listeners[delivery.AccountID]
	if len(acctListeners) == 0 {
		p.mu.RUnlock()
		return
	}
	targets := make([]PresenceListener, 0, len(acctListeners))
	for _, fn := range acctListeners {
		targets = append(targets, fn)
	}
	p.mu.RUnlock()

	for _, fn := range targets {
		fn(delivery)
	}
}

func decodePresenceDelivery(
	topic string,
	payload []byte,
	fallbackAt time.Time,
) (PresenceDelivery, *gen.BotPresenceEvent, *gen.ComputerStateEvent, bool) {
	if len(payload) == 0 {
		return PresenceDelivery{}, nil, nil, false
	}
	env, decoded, err := gen.DecodeEventEnvelope(payload)
	if err != nil {
		return PresenceDelivery{}, nil, nil, false
	}

	// Fail closed: never fan out an event missing its owning account_id.
	env.AccountID = strings.TrimSpace(env.AccountID)
	if env.AccountID == "" {
		return PresenceDelivery{}, nil, nil, false
	}
	env.Type = strings.TrimSpace(env.Type)
	env.DeviceID = strings.TrimSpace(env.DeviceID)
	env.BotID = strings.TrimSpace(env.BotID)
	env.ConversationID = strings.TrimSpace(env.ConversationID)
	env.RunID = strings.TrimSpace(env.RunID)
	if env.At.IsZero() {
		env.At = fallbackAt.UTC().Truncate(time.Microsecond)
	} else {
		env.At = env.At.UTC()
	}

	delivery := PresenceDelivery{
		Topic:     topic,
		AccountID: env.AccountID,
		BotID:     env.BotID,
	}

	var (
		botEv  *gen.BotPresenceEvent
		compEv *gen.ComputerStateEvent
	)
	switch ev := decoded.(type) {
	case *gen.BotPresenceEvent:
		if ev == nil {
			return PresenceDelivery{}, nil, nil, false
		}
		ev.BotID = strings.TrimSpace(ev.BotID)
		ev.DeviceID = strings.TrimSpace(ev.DeviceID)
		if env.BotID == "" {
			env.BotID = ev.BotID
		}
		if env.DeviceID == "" {
			env.DeviceID = ev.DeviceID
		}
		delivery.BotID = env.BotID
		botEv = ev
	case *gen.ComputerStateEvent:
		if ev == nil {
			return PresenceDelivery{}, nil, nil, false
		}
		ev.ComputerID = strings.TrimSpace(ev.ComputerID)
		delivery.ComputerID = ev.ComputerID
		compEv = ev
	default:
		return PresenceDelivery{}, nil, nil, false
	}

	normalized, err := json.Marshal(env)
	if err != nil {
		return PresenceDelivery{}, nil, nil, false
	}
	delivery.Envelope = env
	delivery.RawJSON = normalized
	return delivery, botEv, compEv, true
}
