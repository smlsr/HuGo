// Package guards implements the D-090 anti-loop, volume, rate, and budget guards
// for CAP-BOT-ROOMS peer communication (DMs, board wakes, and delegation).
package guards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Guard name constants recorded in peer_guard_ledger, peer.guard.tripped events,
// and hugo.peer.guard.tripped metric attributes.
const (
	GuardHopLimit                  = "hop_limit"
	GuardDelegationDepth           = "delegation_depth"
	GuardConsecutiveBotPosts       = "consecutive_bot_posts"
	GuardRootRequests              = "root_requests"
	GuardRootExecutions            = "root_executions"
	GuardRootWakesNoProgress       = "root_wakes_no_progress"
	GuardRootUnattendedExecutions  = "root_unattended_executions"
	GuardConsecutiveFailedHandoffs = "consecutive_failed_handoffs"
	GuardNoProgressContinuations   = "no_progress_continuations"
	GuardRepeatedError             = "repeated_error"
	GuardPingPong                  = "ping_pong"
	GuardMaxTextChars              = "max_text_chars"
	GuardInboundRateLimit          = "inbound_rate_limit"
)

// Default D-090 ceilings.
const (
	DefaultMaxHop                    = 20
	DefaultMaxDelegationDepth        = 3
	DefaultMaxConsecutiveBotPosts    = 10
	DefaultMaxRootRequests           = 24
	DefaultMaxRootExecutions         = 48
	DefaultMaxRootWakesNoProgress    = 48
	DefaultMaxRootUnattendedExecs    = 300
	DefaultMaxConsecutiveFailedHO    = 5
	DefaultMaxNoProgressContinuation = 2
	DefaultMaxRepeatedError          = 3
	DefaultPingPongMaxDMs            = 6
	DefaultPingPongWindow            = 10 * time.Minute
	DefaultMaxTextChars              = 8000
	DefaultMaxInboundPerHour         = 30
)

// ErrGuardTripped indicates a D-090 anti-loop or volume guard stopped a peer delivery.
var ErrGuardTripped = errors.New("peer: loop or volume guard tripped")

// TripError carries structured metadata about which guard tripped.
type TripError struct {
	Guard     string
	ScopeKind string
	ScopeID   string
	BotID     string
	Detail    string
}

func (e *TripError) Error() string {
	return fmt.Sprintf("%v: %s (%s=%s): %s", ErrGuardTripped, e.Guard, e.ScopeKind, e.ScopeID, e.Detail)
}

func (e *TripError) Unwrap() error { return ErrGuardTripped }

// Config configures the D-090 guard ceilings and optional persistence/telemetry sinks.
type Config struct {
	MaxHop                    int
	MaxDelegationDepth        int
	MaxConsecutiveBotPosts    int
	MaxRootRequests           int
	MaxRootExecutions         int
	MaxRootWakesNoProgress    int
	MaxRootUnattendedExecs    int
	MaxConsecutiveFailedHO    int
	MaxNoProgressContinuation int
	MaxRepeatedError          int
	PingPongMaxDMs            int
	PingPongWindow            time.Duration
	MaxTextChars              int
	DefaultMaxInboundPerHour  int

	Clock ports.Clock
	Bus   ports.Bus
	DB    *gorm.DB
	Meter metric.Meter
}

// DefaultConfig returns a Config populated with D-090 defaults and HUGO_PEER_MAX_HOP env override.
func DefaultConfig() Config {
	maxHop := DefaultMaxHop
	if raw := strings.TrimSpace(os.Getenv("HUGO_PEER_MAX_HOP")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			maxHop = n
		}
	}
	return Config{
		MaxHop:                    maxHop,
		MaxDelegationDepth:        DefaultMaxDelegationDepth,
		MaxConsecutiveBotPosts:    DefaultMaxConsecutiveBotPosts,
		MaxRootRequests:           DefaultMaxRootRequests,
		MaxRootExecutions:         DefaultMaxRootExecutions,
		MaxRootWakesNoProgress:    DefaultMaxRootWakesNoProgress,
		MaxRootUnattendedExecs:    DefaultMaxRootUnattendedExecs,
		MaxConsecutiveFailedHO:    DefaultMaxConsecutiveFailedHO,
		MaxNoProgressContinuation: DefaultMaxNoProgressContinuation,
		MaxRepeatedError:          DefaultMaxRepeatedError,
		PingPongMaxDMs:            DefaultPingPongMaxDMs,
		PingPongWindow:            DefaultPingPongWindow,
		MaxTextChars:              DefaultMaxTextChars,
		DefaultMaxInboundPerHour:  DefaultMaxInboundPerHour,
		Clock:                     ports.RealClock{},
	}
}

// CheckInput describes one peer delivery or execution step to evaluate against D-090 guards.
type CheckInput struct {
	AccountID          string
	FromBotID          string
	ToBotID            string
	Channel            string // "direct_message", "board", "delegate", etc.
	ScopeKind          string // "dm", "topic", "root", "bot"
	ScopeID            string
	RootID             string
	PairKey            string
	FromPerson         bool
	Hop                int
	DelegationDepth    int
	ConsecutiveBotPost int
	TextLen            int
	MaxInboundPerHour  int // target bot's configured peer_max_inbound_per_hour; 0 uses default
	Unattended         bool
}

// LedgerEntry records one guard trip for auditing and diagnostics (mirrors 0027_message_boards.sql).
type LedgerEntry struct {
	ID        string    `gorm:"column:id;primaryKey"`
	AccountID string    `gorm:"column:account_id"`
	Guard     string    `gorm:"column:guard"`
	ScopeKind string    `gorm:"column:scope_kind"`
	ScopeID   string    `gorm:"column:scope_id"`
	BotID     string    `gorm:"column:bot_id"`
	Detail    string    `gorm:"column:detail"`
	TrippedAt time.Time `gorm:"column:tripped_at"`
}

func (LedgerEntry) TableName() string { return "peer_guard_ledger" }

type rootCounters struct {
	requests            int
	executions          int
	wakesNoProgress     int
	unattendedExecs     int
	failedHandoffs      int
	continuationsNoProg int
	lastError           string
	repeatedErrorCount  int
}

// Guarder enforces D-090 loop, volume, rate, and budget ceilings with thread-safe state.
type Guarder struct {
	cfg        Config
	clock      ports.Clock
	bus        ports.Bus
	db         *gorm.DB
	counter    telemetry.Int64Counter
	hasCounter bool

	mu             sync.Mutex
	inboundByBot   map[string][]time.Time
	pingPongByPair map[string][]time.Time
	roots          map[string]*rootCounters
	trips          []LedgerEntry
}

// New constructs a Guarder with defaults filled in and ensures peer_guard_ledger exists when DB is provided.
func New(cfg Config) *Guarder {
	def := DefaultConfig()
	if cfg.MaxHop <= 0 {
		cfg.MaxHop = def.MaxHop
	}
	if cfg.MaxDelegationDepth <= 0 {
		cfg.MaxDelegationDepth = def.MaxDelegationDepth
	}
	if cfg.MaxConsecutiveBotPosts <= 0 {
		cfg.MaxConsecutiveBotPosts = def.MaxConsecutiveBotPosts
	}
	if cfg.MaxRootRequests <= 0 {
		cfg.MaxRootRequests = def.MaxRootRequests
	}
	if cfg.MaxRootExecutions <= 0 {
		cfg.MaxRootExecutions = def.MaxRootExecutions
	}
	if cfg.MaxRootWakesNoProgress <= 0 {
		cfg.MaxRootWakesNoProgress = def.MaxRootWakesNoProgress
	}
	if cfg.MaxRootUnattendedExecs <= 0 {
		cfg.MaxRootUnattendedExecs = def.MaxRootUnattendedExecs
	}
	if cfg.MaxConsecutiveFailedHO <= 0 {
		cfg.MaxConsecutiveFailedHO = def.MaxConsecutiveFailedHO
	}
	if cfg.MaxNoProgressContinuation <= 0 {
		cfg.MaxNoProgressContinuation = def.MaxNoProgressContinuation
	}
	if cfg.MaxRepeatedError <= 0 {
		cfg.MaxRepeatedError = def.MaxRepeatedError
	}
	if cfg.PingPongMaxDMs <= 0 {
		cfg.PingPongMaxDMs = def.PingPongMaxDMs
	}
	if cfg.PingPongWindow <= 0 {
		cfg.PingPongWindow = def.PingPongWindow
	}
	if cfg.MaxTextChars <= 0 {
		cfg.MaxTextChars = def.MaxTextChars
	}
	if cfg.DefaultMaxInboundPerHour <= 0 {
		cfg.DefaultMaxInboundPerHour = def.DefaultMaxInboundPerHour
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	var ctr telemetry.Int64Counter
	var hasCtr bool
	if cfg.Meter != nil {
		if c, err := telemetry.NewPeerGuardTripped(cfg.Meter); err == nil {
			ctr = c
			hasCtr = true
		}
	}
	if cfg.DB != nil {
		_ = EnsureLedgerSchema(cfg.DB)
	}
	return &Guarder{
		cfg:            cfg,
		clock:          clk,
		bus:            cfg.Bus,
		db:             cfg.DB,
		counter:        ctr,
		hasCounter:     hasCtr,
		inboundByBot:   make(map[string][]time.Time),
		pingPongByPair: make(map[string][]time.Time),
		roots:          make(map[string]*rootCounters),
	}
}

// EnsureLedgerSchema creates the peer_guard_ledger table idempotently on SQLite/Postgres if absent.
func EnsureLedgerSchema(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	return db.Exec(`CREATE TABLE IF NOT EXISTS peer_guard_ledger (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  guard TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  bot_id TEXT,
  detail TEXT NOT NULL DEFAULT '{}',
  tripped_at DATETIME NOT NULL
);`).Error
}

// EffectiveHop computes the next hop counter (person resets to 0; bot increments by 1).
func EffectiveHop(currentHop int, fromPerson bool) int {
	if fromPerson {
		return 0
	}
	if currentHop < 0 {
		return 1
	}
	return currentHop + 1
}

// CheckDelivery evaluates all D-090 delivery guards (text size, hop, delegation depth,
// consecutive bot posts, hourly inbound rate, ping-pong breaker, and root request budget).
// When all checks pass, it records the delivery timestamp for rate and ping-pong tracking.
func (g *Guarder) CheckDelivery(ctx context.Context, in CheckInput) error {
	now := g.clock.Now().UTC()

	scopeKind := strings.TrimSpace(in.ScopeKind)
	if scopeKind == "" {
		scopeKind = "bot"
	}
	scopeID := strings.TrimSpace(in.ScopeID)
	if scopeID == "" {
		scopeID = strings.TrimSpace(in.ToBotID)
	}

	// 1. Max text size (8000 chars).
	if in.TextLen > g.cfg.MaxTextChars {
		return g.trip(ctx, in.AccountID, GuardMaxTextChars, scopeKind, scopeID, in.ToBotID,
			fmt.Sprintf("text length %d exceeds max %d characters", in.TextLen, g.cfg.MaxTextChars))
	}

	// Person messages reset hop and bypass bot-loop ceilings.
	if in.FromPerson {
		if in.PairKey != "" {
			g.RecordToolSuccess(in.PairKey, in.RootID)
		}
		return nil
	}

	// 2. Hop ceiling.
	if in.Hop > g.cfg.MaxHop {
		return g.trip(ctx, in.AccountID, GuardHopLimit, scopeKind, scopeID, in.ToBotID,
			fmt.Sprintf("hop %d exceeds HUGO_PEER_MAX_HOP (%d)", in.Hop, g.cfg.MaxHop))
	}

	// 3. Delegation depth ceiling.
	if in.DelegationDepth > g.cfg.MaxDelegationDepth {
		return g.trip(ctx, in.AccountID, GuardDelegationDepth, scopeKind, scopeID, in.ToBotID,
			fmt.Sprintf("delegation depth %d exceeds max %d", in.DelegationDepth, g.cfg.MaxDelegationDepth))
	}

	// 4. Consecutive bot posts in a topic.
	if in.ConsecutiveBotPost > g.cfg.MaxConsecutiveBotPosts {
		return g.trip(ctx, in.AccountID, GuardConsecutiveBotPosts, scopeKind, scopeID, in.ToBotID,
			fmt.Sprintf("consecutive bot posts %d exceeds max %d", in.ConsecutiveBotPost, g.cfg.MaxConsecutiveBotPosts))
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	// 5. Per-bot hourly inbound rate limit.
	if botID := strings.TrimSpace(in.ToBotID); botID != "" {
		limit := in.MaxInboundPerHour
		if limit <= 0 {
			limit = g.cfg.DefaultMaxInboundPerHour
		}
		cutoff := now.Add(-time.Hour)
		ts := pruneOlderThan(g.inboundByBot[botID], cutoff)
		if len(ts) >= limit {
			g.inboundByBot[botID] = ts
			return g.tripLocked(ctx, in.AccountID, GuardInboundRateLimit, "bot", botID, botID,
				fmt.Sprintf("inbound peer rate %d/hour reached limit %d", len(ts), limit))
		}
		g.inboundByBot[botID] = append(ts, now)
	}

	// 6. Ping-pong breaker (>6 DMs between a pair in 10m without tool success).
	if in.Channel == "direct_message" && strings.TrimSpace(in.PairKey) != "" {
		pair := strings.TrimSpace(in.PairKey)
		cutoff := now.Add(-g.cfg.PingPongWindow)
		ts := pruneOlderThan(g.pingPongByPair[pair], cutoff)
		if len(ts) >= g.cfg.PingPongMaxDMs {
			g.pingPongByPair[pair] = ts
			return g.tripLocked(ctx, in.AccountID, GuardPingPong, "dm", pair, in.ToBotID,
				fmt.Sprintf("pair exceeded %d DMs within %s without tool success", g.cfg.PingPongMaxDMs, g.cfg.PingPongWindow))
		}
		g.pingPongByPair[pair] = append(ts, now)
	}

	// 7. Per-root request budget.
	if rootID := strings.TrimSpace(in.RootID); rootID != "" {
		rc := g.rootLocked(rootID)
		if rc.requests >= g.cfg.MaxRootRequests {
			return g.tripLocked(ctx, in.AccountID, GuardRootRequests, "root", rootID, in.ToBotID,
				fmt.Sprintf("root requests reached budget %d", g.cfg.MaxRootRequests))
		}
		rc.requests++
	}

	return nil
}

// RecordExecution tracks per-root execution, unattended execution, and wake-without-progress budgets.
func (g *Guarder) RecordExecution(ctx context.Context, accountID, rootID, botID string, unattended, hadProgress bool) error {
	rootID = strings.TrimSpace(rootID)
	if rootID == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	rc := g.rootLocked(rootID)
	if rc.executions >= g.cfg.MaxRootExecutions {
		return g.tripLocked(ctx, accountID, GuardRootExecutions, "root", rootID, botID,
			fmt.Sprintf("root executions reached budget %d", g.cfg.MaxRootExecutions))
	}
	rc.executions++
	if unattended {
		if rc.unattendedExecs >= g.cfg.MaxRootUnattendedExecs {
			return g.tripLocked(ctx, accountID, GuardRootUnattendedExecutions, "root", rootID, botID,
				fmt.Sprintf("root unattended executions reached budget %d", g.cfg.MaxRootUnattendedExecs))
		}
		rc.unattendedExecs++
	}
	if !hadProgress {
		if rc.wakesNoProgress >= g.cfg.MaxRootWakesNoProgress {
			return g.tripLocked(ctx, accountID, GuardRootWakesNoProgress, "root", rootID, botID,
				fmt.Sprintf("root wakes without progress reached budget %d", g.cfg.MaxRootWakesNoProgress))
		}
		rc.wakesNoProgress++
	} else {
		rc.wakesNoProgress = 0
		rc.continuationsNoProg = 0
	}
	return nil
}

// RecordContinuationNoProgress enforces the 2-continuation no-progress stop.
func (g *Guarder) RecordContinuationNoProgress(ctx context.Context, accountID, rootID, botID string) error {
	rootID = strings.TrimSpace(rootID)
	if rootID == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	rc := g.rootLocked(rootID)
	rc.continuationsNoProg++
	if rc.continuationsNoProg >= g.cfg.MaxNoProgressContinuation {
		return g.tripLocked(ctx, accountID, GuardNoProgressContinuations, "root", rootID, botID,
			fmt.Sprintf("%d continuations without tool success", rc.continuationsNoProg))
	}
	return nil
}

// RecordFailedHandoff enforces the 5 consecutive failed hand-offs breaker.
func (g *Guarder) RecordFailedHandoff(ctx context.Context, accountID, rootID, botID string) error {
	rootID = strings.TrimSpace(rootID)
	if rootID == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	rc := g.rootLocked(rootID)
	rc.failedHandoffs++
	if rc.failedHandoffs >= g.cfg.MaxConsecutiveFailedHO {
		return g.tripLocked(ctx, accountID, GuardConsecutiveFailedHandoffs, "root", rootID, botID,
			fmt.Sprintf("%d consecutive failed hand-offs", rc.failedHandoffs))
	}
	return nil
}

// RecordError enforces the 3-times-same-error breaker.
func (g *Guarder) RecordError(ctx context.Context, accountID, rootID, botID, errSig string) error {
	rootID = strings.TrimSpace(rootID)
	errSig = strings.TrimSpace(errSig)
	if rootID == "" || errSig == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	rc := g.rootLocked(rootID)
	if rc.lastError == errSig {
		rc.repeatedErrorCount++
	} else {
		rc.lastError = errSig
		rc.repeatedErrorCount = 1
	}
	if rc.repeatedErrorCount >= g.cfg.MaxRepeatedError {
		return g.tripLocked(ctx, accountID, GuardRepeatedError, "root", rootID, botID,
			fmt.Sprintf("same error repeated %d times", rc.repeatedErrorCount))
	}
	return nil
}

// RecordToolSuccess resets ping-pong window for pairKey and no-progress/failed-handoff counters for rootID.
func (g *Guarder) RecordToolSuccess(pairKey, rootID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pair := strings.TrimSpace(pairKey); pair != "" {
		delete(g.pingPongByPair, pair)
	}
	if root := strings.TrimSpace(rootID); root != "" {
		if rc, ok := g.roots[root]; ok {
			rc.continuationsNoProg = 0
			rc.failedHandoffs = 0
			rc.wakesNoProgress = 0
			rc.lastError = ""
			rc.repeatedErrorCount = 0
		}
	}
}

// Trips returns a copy of recorded guard trips (primarily for testing and diagnostics).
func (g *Guarder) Trips() []LedgerEntry {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]LedgerEntry, len(g.trips))
	copy(out, g.trips)
	return out
}

func (g *Guarder) rootLocked(rootID string) *rootCounters {
	rc, ok := g.roots[rootID]
	if !ok {
		rc = &rootCounters{}
		g.roots[rootID] = rc
	}
	return rc
}

func (g *Guarder) trip(ctx context.Context, accountID, guard, scopeKind, scopeID, botID, detail string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tripLocked(ctx, accountID, guard, scopeKind, scopeID, botID, detail)
}

func (g *Guarder) tripLocked(ctx context.Context, accountID, guard, scopeKind, scopeID, botID, detail string) error {
	scopeKind = normalizeLedgerScope(scopeKind)
	detailJSON, _ := json.Marshal(map[string]string{"message": detail})
	entry := LedgerEntry{
		ID:        corestore.NewULID(),
		AccountID: strings.TrimSpace(accountID),
		Guard:     guard,
		ScopeKind: scopeKind,
		ScopeID:   scopeID,
		BotID:     strings.TrimSpace(botID),
		Detail:    string(detailJSON),
		TrippedAt: g.clock.Now().UTC(),
	}
	g.trips = append(g.trips, entry)

	if g.db != nil && entry.AccountID != "" {
		_ = g.db.WithContext(ctx).Table("peer_guard_ledger").Create(&entry).Error
	}
	if g.hasCounter {
		g.counter.Add(ctx, 1,
			attribute.String("guard", guard),
			attribute.String("scope", scopeKind),
		)
	}
	if g.bus != nil {
		evt := gen.PeerGuardTrippedEvent{
			Guard:     guard,
			ScopeKind: scopeKind,
			ScopeID:   scopeID,
			BotID:     strings.TrimSpace(botID),
		}
		if payload, err := json.Marshal(evt); err == nil {
			_ = g.bus.Publish(ctx, evt.Type(), payload)
		}
	}

	return &TripError{
		Guard:     guard,
		ScopeKind: scopeKind,
		ScopeID:   scopeID,
		BotID:     strings.TrimSpace(botID),
		Detail:    detail,
	}
}

func normalizeLedgerScope(s string) string {
	switch strings.TrimSpace(s) {
	case "board", "topic", "dm", "root_run", "bot":
		return strings.TrimSpace(s)
	case "root":
		return "root_run"
	default:
		return "bot"
	}
}

func pruneOlderThan(ts []time.Time, cutoff time.Time) []time.Time {
	if len(ts) == 0 {
		return nil
	}
	out := ts[:0]
	for _, t := range ts {
		if !t.Before(cutoff) {
			out = append(out, t)
		}
	}
	return out
}
