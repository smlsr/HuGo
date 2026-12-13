package password

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultIPRateLimit         = 20
	defaultIdentifierRateLimit = 10
	defaultRateWindow          = 5 * time.Minute
	maxRateBuckets             = 10_000

	// EnvTrustedProxyCIDRs configures explicit comma-separated proxy CIDRs/IPs
	// from which forwarded client IP headers may be trusted for rate limiting.
	EnvTrustedProxyCIDRs = "HUGO_TRUSTED_PROXY_CIDRS"
)

var (
	// Google Front End (GFE) external HTTP(S) / GKE Gateway proxy ranges.
	// GKE External Application Load Balancer (`gke-l7-global-external-managed`)
	// connects from these ranges and appends `<client_ip>, <global_lb_vip>` to
	// `X-Forwarded-For`.
	gfeProxyPrefixes = []netip.Prefix{
		netip.MustParsePrefix("35.191.0.0/16"),
		netip.MustParsePrefix("130.211.0.0/22"),
	}
)

type rateBucket struct {
	count   int
	resetAt time.Time
}

// RateLimiter enforces fixed-window request ceilings per key with bounded memory
// so unauthenticated password login endpoints resist credential stuffing without
// storing raw identifiers or risking unbounded map growth.
type RateLimiter struct {
	limit             int
	window            time.Duration
	maxBuckets        int
	clock             ports.Clock
	TrustedProxyCIDRs []*net.IPNet

	mu      sync.Mutex
	buckets map[string]rateBucket
}

// NewRateLimiter constructs a RateLimiter allowing up to limit hits per window.
// By default TrustedProxyCIDRs is empty so forwarded headers are never trusted
// unless explicitly configured.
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

// ExtractClientIP resolves the caller IP using this limiter's explicit
// TrustedProxyCIDRs configuration.
func (l *RateLimiter) ExtractClientIP(r *http.Request) string {
	var trusted []*net.IPNet
	if l != nil {
		trusted = l.TrustedProxyCIDRs
	}
	return extractClientIP(r, trusted)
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
// locked-out bucket before expired or unblocked idle buckets, avoiding any
// quadratic map scans under l.mu:
//   - Pass 1 (O(N)): sweep expired entries.
//   - Pass 2 (O(N) + O(U log U)): collect unblocked candidates in one pass,
//     sort by (count, resetAt), and delete oldest/lowest-count down to maxBuckets/2.
//   - Pass 3 (O(N)): if every remaining bucket is locked out, evict only the
//     single earliest-expiring entry.
func (l *RateLimiter) evictForInsertLocked(now time.Time) {
	for k, b := range l.buckets {
		if !now.Before(b.resetAt) {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) < l.maxBuckets {
		return
	}

	target := l.maxBuckets / 2
	if target < 1 {
		target = l.maxBuckets - 1
	}

	type candidate struct {
		key     string
		count   int
		resetAt time.Time
	}
	unblocked := make([]candidate, 0, len(l.buckets))
	for k, b := range l.buckets {
		if b.count < l.limit {
			unblocked = append(unblocked, candidate{
				key:     k,
				count:   b.count,
				resetAt: b.resetAt,
			})
		}
	}
	if len(unblocked) > 0 {
		slices.SortFunc(unblocked, func(a, b candidate) int {
			if a.count != b.count {
				return cmp.Compare(a.count, b.count)
			}
			return a.resetAt.Compare(b.resetAt)
		})
		toDelete := len(l.buckets) - target
		if toDelete > len(unblocked) {
			toDelete = len(unblocked)
		}
		for i := 0; i < toDelete; i++ {
			delete(l.buckets, unblocked[i].key)
		}
	}
	if len(l.buckets) < l.maxBuckets {
		return
	}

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

// ParseTrustedProxyCIDRs parses a comma-separated list of IP addresses or CIDR
// blocks into []*net.IPNet. Invalid entries are ignored safely.
func ParseTrustedProxyCIDRs(raw string) []*net.IPNet {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]*net.IPNet, 0, len(parts))
	for _, p := range parts {
		token := strings.TrimSpace(p)
		if token == "" {
			continue
		}
		if strings.Contains(token, "/") {
			if _, ipNet, err := net.ParseCIDR(token); err == nil && ipNet != nil {
				out = append(out, ipNet)
			}
			continue
		}
		if ip := net.ParseIP(token); ip != nil {
			if ip4 := ip.To4(); ip4 != nil {
				out = append(out, &net.IPNet{IP: ip4, Mask: net.CIDRMask(32, 32)})
			} else {
				out = append(out, &net.IPNet{IP: ip, Mask: net.CIDRMask(128, 128)})
			}
		}
	}
	return out
}

// ResolveTrustedProxyCIDRs resolves explicit trusted proxy CIDRs for rate
// limiting from `HUGO_TRUSTED_PROXY_CIDRS` (falling back to `HUGO_TRUSTED_PROXIES`
// / `TRUSTED_PROXIES`). When none are set in local/test environments, it returns
// nil so forwarded headers are never trusted by default. Outside local/test when
// GKE Gateway / edge static IP is active (`HUGO_EDGE_STATIC_IP`), it defaults to
// the GFE proxy ranges plus `HUGO_EDGE_STATIC_IP` and loopback.
func ResolveTrustedProxyCIDRs(env string, lookupEnv func(string) (string, bool)) []*net.IPNet {
	if lookupEnv == nil {
		return nil
	}
	var raw string
	for _, key := range []string{EnvTrustedProxyCIDRs, "HUGO_TRUSTED_PROXIES", "TRUSTED_PROXIES"} {
		if v, ok := lookupEnv(key); ok && strings.TrimSpace(v) != "" {
			raw = strings.TrimSpace(v)
			break
		}
	}
	edgeIP := ""
	if v, ok := lookupEnv("HUGO_EDGE_STATIC_IP"); ok {
		edgeIP = strings.TrimSpace(v)
	}
	if raw == "" && !googlejitstore.IsLocalOrTestEnv(env) && edgeIP != "" {
		raw = "35.191.0.0/16,130.211.0.0/22,127.0.0.1/32,::1/128"
	}
	if raw == "" {
		return nil
	}
	if edgeIP != "" {
		raw = raw + "," + edgeIP
	}
	return ParseTrustedProxyCIDRs(raw)
}

// extractClientIP resolves the client IP for rate limiting.
//   - When trusted is empty, `X-Forwarded-For` and `X-Real-IP` are NEVER
//     trusted; the immediate `r.RemoteAddr` IP is always returned.
//   - When `r.RemoteAddr` matches trusted, all `X-Forwarded-For` lines are
//     parsed in order and walked right-to-left past trusted proxy CIDRs.
//   - When the immediate peer is a Google Front End proxy (`35.191.0.0/16` or
//     `130.211.0.0/22`), GKE External Application Load Balancer appends
//     `<client_ip>, <global_lb_vip>` to `X-Forwarded-For`; if the rightmost hop
//     is not already in trusted and at least two hops exist, one trailing LB
//     VIP hop is stripped before selecting the rightmost untrusted client IP.
func extractClientIP(r *http.Request, trusted []*net.IPNet) string {
	if r == nil {
		return "unknown"
	}

	peerRaw := parseRemoteHost(r.RemoteAddr)
	peerAddr, peerValid := parseIPAddr(peerRaw)

	if peerValid && len(trusted) > 0 && matchesAnyCIDR(peerAddr, trusted) {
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
				idx := len(hops) - 1
				// GFE External Application LB appends `<client_ip>, <lb_vip>`.
				// Strip the trailing LB VIP hop once when it isn't already listed in trusted.
				if isGFEProxyIP(peerAddr) && idx >= 1 && !matchesAnyCIDR(hops[idx], trusted) {
					idx--
				}
				for i := idx; i >= 0; i-- {
					if !matchesAnyCIDR(hops[i], trusted) {
						return hops[i].String()
					}
				}
				return hops[idx].String()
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

func matchesAnyCIDR(addr netip.Addr, nets []*net.IPNet) bool {
	if !addr.IsValid() || len(nets) == 0 {
		return false
	}
	ip := net.IP(addr.Unmap().AsSlice())
	for _, n := range nets {
		if n != nil && n.Contains(ip) {
			return true
		}
	}
	return false
}

func isGFEProxyIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, pfx := range gfeProxyPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}
