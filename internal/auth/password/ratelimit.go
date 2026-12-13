package password

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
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

	if b, exists := l.buckets[key]; exists && now.Before(b.resetAt) {
		if b.count >= l.limit {
			return false, 0
		}
		b.count++
		l.buckets[key] = b
		return true, l.limit - b.count
	}

	if len(l.buckets) >= l.maxBuckets {
		l.evictForInsertLocked(now)
	}

	b := rateBucket{
		count:   1,
		resetAt: now.Add(l.window),
	}
	l.buckets[key] = b
	return true, l.limit - 1
}

// evictForInsertLocked reclaims capacity without ever evicting an actively
// locked-out bucket before expired or unblocked idle buckets.
func (l *RateLimiter) evictForInsertLocked(now time.Time) {
	for k, b := range l.buckets {
		if !now.Before(b.resetAt) {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) < l.maxBuckets {
		return
	}

	// Evict lowest-count / earliest-expiring unblocked buckets first so a flood of
	// fresh probe keys cannot evict an actively locked-out bucket.
	target := l.maxBuckets - 1
	if half := l.maxBuckets / 2; half < target {
		target = half
	}
	for len(l.buckets) > target {
		var (
			victimKey    string
			victimBucket rateBucket
			found        bool
		)
		for k, b := range l.buckets {
			if b.count >= l.limit {
				continue
			}
			if !found || b.count < victimBucket.count || (b.count == victimBucket.count && b.resetAt.Before(victimBucket.resetAt)) {
				victimKey = k
				victimBucket = b
				found = true
			}
		}
		if !found {
			break
		}
		delete(l.buckets, victimKey)
	}
	if len(l.buckets) < l.maxBuckets {
		return
	}

	// Every remaining bucket is actively locked out; evict only the single bucket
	// closest to expiry so map size stays bounded by maxBuckets.
	var (
		victimKey    string
		victimBucket rateBucket
		found        bool
	)
	for k, b := range l.buckets {
		if !found || b.resetAt.Before(victimBucket.resetAt) {
			victimKey = k
			victimBucket = b
			found = true
		}
	}
	if found {
		delete(l.buckets, victimKey)
	}
}

func hashRateKey(namespace, raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	sum := sha256.Sum256([]byte(namespace + "\x00" + norm))
	return hex.EncodeToString(sum[:16])
}

// extractClientIP resolves the client IP for rate limiting. Forwarded headers
// (`X-Forwarded-For`, `X-Real-IP`) are honored ONLY when the immediate peer
// `r.RemoteAddr` is a trusted proxy (loopback or RFC1918/RFC4193 private IP).
// From `X-Forwarded-For`, it picks the rightmost non-loopback/non-private hop
// (falling back to the rightmost valid hop) so an attacker cannot spoof the
// leftmost entry to evade IP rate limiting.
func extractClientIP(r *http.Request) string {
	if r == nil {
		return "unknown"
	}

	peerRaw := parseRemoteHost(r.RemoteAddr)
	peerAddr, peerValid := parseIPAddr(peerRaw)

	if peerValid && isTrustedProxyIP(peerAddr) {
		if xffValues := r.Header.Values("X-Forwarded-For"); len(xffValues) > 0 {
			var hops []netip.Addr
			for _, hdr := range xffValues {
				for _, part := range strings.Split(hdr, ",") {
					if addr, ok := parseIPAddr(part); ok {
						hops = append(hops, addr)
					}
				}
			}
			if len(hops) > 0 {
				for i := len(hops) - 1; i >= 0; i-- {
					if !isTrustedProxyIP(hops[i]) {
						return hops[i].String()
					}
				}
				return hops[len(hops)-1].String()
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if addr, ok := parseIPAddr(xri); ok {
				return addr.String()
			}
		}
	}

	if peerValid {
		return peerAddr.String()
	}
	if peerRaw != "" {
		return peerRaw
	}
	return "unknown"
}

func parseRemoteHost(remoteAddr string) string {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil && strings.TrimSpace(host) != "" {
		return strings.TrimSpace(host)
	}
	return strings.Trim(trimmed, "[]")
}

func parseIPAddr(raw string) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil && strings.TrimSpace(host) != "" {
		trimmed = strings.TrimSpace(host)
	}
	trimmed = strings.Trim(trimmed, "[]")
	if idx := strings.IndexByte(trimmed, '%'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func isTrustedProxyIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate()
}
