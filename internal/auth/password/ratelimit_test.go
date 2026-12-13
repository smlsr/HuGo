package password

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type stubClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stubClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stubClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

func (c *stubClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestExtractClientIP_TrustedProxyAndSpoofProtection(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        []string
		xRealIP    string
		want       string
	}{
		{
			name:       "public_peer_ignores_spoofed_xff_and_x_real_ip",
			remoteAddr: "203.0.113.5:54321",
			xff:        []string{"1.1.1.1, 8.8.8.8"},
			xRealIP:    "9.9.9.9",
			want:       "203.0.113.5",
		},
		{
			name:       "trusted_rfc1918_proxy_uses_rightmost_non_private_xff_hop",
			remoteAddr: "10.12.0.4:443",
			xff:        []string{"1.1.1.1, 198.51.100.77, 10.2.3.4"},
			want:       "198.51.100.77",
		},
		{
			name:       "trusted_loopback_proxy_multiple_xff_headers_rightmost_public",
			remoteAddr: "127.0.0.1:8080",
			xff:        []string{"1.1.1.1", "198.51.100.88, 172.16.0.9"},
			want:       "198.51.100.88",
		},
		{
			name:       "trusted_rfc4193_ipv6_proxy_rightmost_public",
			remoteAddr: "[fd00::10]:8443",
			xff:        []string{"2001:db8::1, 198.51.100.91, fd00::20"},
			want:       "198.51.100.91",
		},
		{
			name:       "trusted_proxy_all_private_xff_falls_back_to_rightmost_hop",
			remoteAddr: "192.168.1.2:443",
			xff:        []string{"10.0.0.5, 192.168.1.9"},
			want:       "192.168.1.9",
		},
		{
			name:       "trusted_proxy_without_xff_uses_x_real_ip",
			remoteAddr: "10.0.0.1:8080",
			xRealIP:    "198.51.100.99",
			want:       "198.51.100.99",
		},
		{
			name:       "trusted_proxy_with_invalid_xff_falls_back_to_peer",
			remoteAddr: "127.0.0.1:8080",
			xff:        []string{"not-an-ip"},
			want:       "127.0.0.1",
		},
		{
			name:       "ipv4_mapped_ipv6_private_proxy_honors_xff",
			remoteAddr: "[::ffff:10.0.0.7]:443",
			xff:        []string{"1.2.3.4, 198.51.100.55"},
			want:       "198.51.100.55",
		},
		{
			name:       "nil_request_returns_unknown",
			remoteAddr: "",
			want:       "unknown",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "nil_request_returns_unknown" {
				if got := extractClientIP(nil); got != tc.want {
					t.Fatalf("extractClientIP(nil) = %q, want %q", got, tc.want)
				}
				return
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if tc.xRealIP != "" {
				req.Header.Set("X-Real-IP", tc.xRealIP)
			}
			if got := extractClientIP(req); got != tc.want {
				t.Fatalf("extractClientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRateLimiter_EvictsExpiredAndIdleBeforeLockedOut(t *testing.T) {
	clk := &stubClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	lim := NewRateLimiter(2, 5*time.Minute, clk)
	lim.maxBuckets = 4

	// Insert a bucket that will expire before the others.
	if ok, _ := lim.Allow("soon-expired"); !ok {
		t.Fatal("expected soon-expired first attempt allowed")
	}
	clk.Advance(4 * time.Minute)

	// Lock out "attacker" (2 hits reaches limit=2; 3rd hit must fail).
	if ok, _ := lim.Allow("attacker"); !ok {
		t.Fatal("expected attacker attempt 1 allowed")
	}
	if ok, _ := lim.Allow("attacker"); !ok {
		t.Fatal("expected attacker attempt 2 allowed")
	}
	if ok, _ := lim.Allow("attacker"); ok {
		t.Fatal("expected attacker attempt 3 blocked")
	}

	// Fill remaining slots with idle unblocked buckets.
	if ok, _ := lim.Allow("idle-1"); !ok {
		t.Fatal("expected idle-1 allowed")
	}
	if ok, _ := lim.Allow("idle-2"); !ok {
		t.Fatal("expected idle-2 allowed")
	}

	// Advance 2m so "soon-expired" is now expired while "attacker" (t+4m+5m = t+9m) is still locked out.
	clk.Advance(2 * time.Minute)

	// Inserting "new-1" must evict the expired bucket first, leaving "idle-1", "idle-2", and "attacker" intact.
	if ok, _ := lim.Allow("new-1"); !ok {
		t.Fatal("expected new-1 allowed")
	}
	if _, exists := lim.buckets["soon-expired"]; exists {
		t.Fatal("expected expired bucket to be evicted first")
	}
	if ok, _ := lim.Allow("attacker"); ok {
		t.Fatal("expected locked-out attacker bucket to stay blocked after expired eviction")
	}

	// Flood many fresh keys past maxBuckets: unblocked idle buckets must be evicted,
	// NEVER the actively locked-out "attacker" bucket.
	for i := 0; i < 25; i++ {
		if ok, _ := lim.Allow(fmt.Sprintf("flood-%d", i)); !ok {
			t.Fatalf("expected flood-%d allowed", i)
		}
		if len(lim.buckets) > lim.maxBuckets {
			t.Fatalf("bucket map grew past maxBuckets: got %d > %d", len(lim.buckets), lim.maxBuckets)
		}
		if ok, _ := lim.Allow("attacker"); ok {
			t.Fatalf("flood-%d evicted locked-out attacker bucket!", i)
		}
	}
}
