package proxy

import (
	"math"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultAccountRateRequests = 120
	defaultKeyRateRequests     = 60
	defaultRateWindow          = time.Minute
	defaultMaxBuckets          = 16_384
)

// LimitsConfig configures independent per-account and per-API-key token-bucket
// rate limiters for /api/v1/inference/* endpoints.
type LimitsConfig struct {
	// AccountRequests is the sustained number of requests allowed per account
	// within AccountWindow (default 120/min).
	AccountRequests int
	AccountWindow   time.Duration
	AccountBurst    int

	// KeyRequests is the sustained number of requests allowed per API key
	// within KeyWindow (default 60/min).
	KeyRequests int
	KeyWindow   time.Duration
	KeyBurst    int

	// MaxBuckets caps tracked in-memory bucket keys before evicting stale entries.
	MaxBuckets int

	// Clock overrides wall time for deterministic tests.
	Clock ports.Clock
}

// LimitResult summarizes one rate-limit admission check.
type LimitResult struct {
	Allowed    bool
	Remaining  int
	RetryAfter time.Duration
	Scope      string // "account" or "api_key" when denied
}

type bucketConfig struct {
	ratePerSec float64
	burst      float64
	window     time.Duration
}

type tokenBucket struct {
	tokens   float64
	lastTime time.Time
}

// Limiter enforces per-account and per-API-key token-bucket limits atomically
// so a rejected key cannot drain its parent account's token bucket.
type Limiter struct {
	acctCfg    bucketConfig
	keyCfg     bucketConfig
	maxBuckets int
	clock      ports.Clock

	mu          sync.Mutex
	acctBuckets map[string]*tokenBucket
	keyBuckets  map[string]*tokenBucket
}

// NewLimiter constructs a Limiter from cfg with safe production defaults.
func NewLimiter(cfg LimitsConfig) *Limiter {
	acctReqs := cfg.AccountRequests
	if acctReqs <= 0 {
		acctReqs = defaultAccountRateRequests
	}
	acctWin := cfg.AccountWindow
	if acctWin <= 0 {
		acctWin = defaultRateWindow
	}
	acctBurst := cfg.AccountBurst
	if acctBurst <= 0 {
		acctBurst = acctReqs
	}

	keyReqs := cfg.KeyRequests
	if keyReqs <= 0 {
		keyReqs = defaultKeyRateRequests
	}
	keyWin := cfg.KeyWindow
	if keyWin <= 0 {
		keyWin = defaultRateWindow
	}
	keyBurst := cfg.KeyBurst
	if keyBurst <= 0 {
		keyBurst = keyReqs
	}

	maxBuckets := cfg.MaxBuckets
	if maxBuckets <= 0 {
		maxBuckets = defaultMaxBuckets
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	return &Limiter{
		acctCfg: bucketConfig{
			ratePerSec: float64(acctReqs) / acctWin.Seconds(),
			burst:      float64(acctBurst),
			window:     acctWin,
		},
		keyCfg: bucketConfig{
			ratePerSec: float64(keyReqs) / keyWin.Seconds(),
			burst:      float64(keyBurst),
			window:     keyWin,
		},
		maxBuckets:  maxBuckets,
		clock:       clk,
		acctBuckets: make(map[string]*tokenBucket),
		keyBuckets:  make(map[string]*tokenBucket),
	}
}

// Allow checks both the per-account bucket and (when keyID is non-empty) the
// per-key bucket. Tokens are deducted only when BOTH buckets permit the call.
func (l *Limiter) Allow(accountID, keyID string) LimitResult {
	if l == nil {
		return LimitResult{Allowed: true, Remaining: defaultKeyRateRequests}
	}
	acct := strings.TrimSpace(accountID)
	key := strings.TrimSpace(keyID)
	now := l.clock.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	var acctBucket *tokenBucket
	if acct != "" {
		acctBucket = l.getOrCreateLocked(l.acctBuckets, acct, l.acctCfg, now)
		refillBucket(acctBucket, l.acctCfg, now)
	}

	var keyBucket *tokenBucket
	if key != "" {
		keyBucket = l.getOrCreateLocked(l.keyBuckets, key, l.keyCfg, now)
		refillBucket(keyBucket, l.keyCfg, now)
	}

	// Check per-key limit first so an abusive API key does not starve sibling keys.
	if keyBucket != nil && keyBucket.tokens < 1.0 {
		return LimitResult{
			Allowed:    false,
			Remaining:  0,
			RetryAfter: computeRetryAfter(keyBucket.tokens, l.keyCfg.ratePerSec),
			Scope:      "api_key",
		}
	}
	if acctBucket != nil && acctBucket.tokens < 1.0 {
		return LimitResult{
			Allowed:    false,
			Remaining:  0,
			RetryAfter: computeRetryAfter(acctBucket.tokens, l.acctCfg.ratePerSec),
			Scope:      "account",
		}
	}

	remaining := math.MaxInt
	if acctBucket != nil {
		acctBucket.tokens -= 1.0
		r := int(math.Floor(acctBucket.tokens))
		if r < 0 {
			r = 0
		}
		if r < remaining {
			remaining = r
		}
	}
	if keyBucket != nil {
		keyBucket.tokens -= 1.0
		r := int(math.Floor(keyBucket.tokens))
		if r < 0 {
			r = 0
		}
		if r < remaining {
			remaining = r
		}
	}
	if remaining == math.MaxInt {
		remaining = 0
	}

	return LimitResult{
		Allowed:   true,
		Remaining: remaining,
	}
}

func (l *Limiter) getOrCreateLocked(m map[string]*tokenBucket, id string, cfg bucketConfig, now time.Time) *tokenBucket {
	if b, ok := m[id]; ok {
		return b
	}
	if len(m) >= l.maxBuckets {
		evictStaleBucketsLocked(m, cfg.window*2, now)
	}
	b := &tokenBucket{
		tokens:   cfg.burst,
		lastTime: now,
	}
	m[id] = b
	return b
}

func refillBucket(b *tokenBucket, cfg bucketConfig, now time.Time) {
	if now.After(b.lastTime) {
		elapsed := now.Sub(b.lastTime).Seconds()
		b.tokens += elapsed * cfg.ratePerSec
		if b.tokens > cfg.burst {
			b.tokens = cfg.burst
		}
		b.lastTime = now
	}
}

func computeRetryAfter(tokens, ratePerSec float64) time.Duration {
	if ratePerSec <= 0 {
		return time.Second
	}
	deficit := 1.0 - tokens
	if deficit <= 0 {
		return time.Second
	}
	secs := math.Ceil(deficit / ratePerSec)
	if secs < 1 {
		secs = 1
	}
	return time.Duration(secs) * time.Second
}

func evictStaleBucketsLocked(m map[string]*tokenBucket, maxAge time.Duration, now time.Time) {
	if maxAge <= 0 {
		maxAge = 2 * time.Minute
	}
	for k, b := range m {
		if now.Sub(b.lastTime) >= maxAge {
			delete(m, k)
		}
	}
	// If still at capacity, remove an arbitrary oldest entry.
	if len(m) == 0 {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	for k, b := range m {
		if oldestKey == "" || b.lastTime.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.lastTime
		}
	}
	if oldestKey != "" {
		delete(m, oldestKey)
	}
}
