package password

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultIPRateLimit         = 20
	defaultIdentifierRateLimit = 10
	defaultRateWindow          = 5 * time.Minute
	maxRateBuckets             = 10_000
)

type rateBucket struct {
	count   int
	resetAt time.Time
}

// RateLimiter enforces fixed-window request ceilings per key with bounded memory
// so unauthenticated password login endpoints resist credential stuffing without
// storing raw identifiers or risking unbounded map growth.
type RateLimiter struct {
	limit      int
	window     time.Duration
	maxBuckets int
	clock      ports.Clock

	mu      sync.Mutex
	buckets map[string]rateBucket
}

// NewRateLimiter constructs a RateLimiter allowing up to limit hits per window.
func NewRateLimiter(limit int, window time.Duration, clk ports.Clock) *RateLimiter {
	if limit <= 0 {
		limit = defaultIPRateLimit
	}
	if window <= 0 {
		window = defaultRateWindow
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &RateLimiter{
		limit:      limit,
		window:     window,
		maxBuckets: maxRateBuckets,
		clock:      clk,
		buckets:    make(map[string]rateBucket),
	}
}

// Allow records one attempt for key and reports whether the request is within
// the configured quota along with the remaining allowance.
func (l *RateLimiter) Allow(key string) (allowed bool, remaining int) {
	if l == nil || key == "" {
		return true, 0
	}
	now := l.clock.Now().UTC()

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.buckets) >= l.maxBuckets {
		for k, b := range l.buckets {
			if !now.Before(b.resetAt) {
				delete(l.buckets, k)
			}
		}
		// If still full under extreme churn, evict arbitrarily so memory stays strictly bounded.
		if len(l.buckets) >= l.maxBuckets {
			for k := range l.buckets {
				delete(l.buckets, k)
				if len(l.buckets) < l.maxBuckets/2 {
					break
				}
			}
		}
	}

	b, exists := l.buckets[key]
	if !exists || !now.Before(b.resetAt) {
		b = rateBucket{
			count:   1,
			resetAt: now.Add(l.window),
		}
		l.buckets[key] = b
		return true, l.limit - 1
	}

	if b.count >= l.limit {
		return false, 0
	}
	b.count++
	l.buckets[key] = b
	return true, l.limit - b.count
}

func hashRateKey(namespace, raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	sum := sha256.Sum256([]byte(namespace + "\x00" + norm))
	return hex.EncodeToString(sum[:16])
}

func extractClientIP(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := strings.TrimSpace(first); ip != "" {
			return ip
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if trimmed := strings.TrimSpace(r.RemoteAddr); trimmed != "" {
		return trimmed
	}
	return "unknown"
}
