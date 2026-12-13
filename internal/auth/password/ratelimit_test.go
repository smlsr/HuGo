package password

import (
	"fmt"
	"net"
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

func TestExtractClientIP_TrustedProxyCIDRsAndGFESpoofProtection(t *testing.T) {
	gkeTrusted := ParseTrustedProxyCIDRs("35.191.0.0/16,130.211.0.0/22,127.0.0.1/32,::1/128")
	gkeTrustedWithVIP := ParseTrustedProxyCIDRs("35.191.0.0/16,130.211.0.0/22,34.160.60.200/32,127.0.0.1/32,::1/128")
	privateTrusted := ParseTrustedProxyCIDRs("10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fd00::/8,127.0.0.1/32")

	tests := []struct {
		name       string
		trusted    []*net.IPNet
		remoteAddr string
		xff        []string
		xRealIP    string
		want       string
	}{
		{
			name:       "default_empty_trusted_ignores_spoofed_xff_from_private_peer",
			trusted:    nil,
			remoteAddr: "10.12.0.4:443",
			xff:        []string{"1.1.1.1, 198.51.100.77"},
			xRealIP:    "9.9.9.9",
			want:       "10.12.0.4",
		},
		{
			name:       "default_empty_trusted_ignores_spoofed_xff_from_loopback_peer",
			trusted:    nil,
			remoteAddr: "127.0.0.1:8080",
			xff:        []string{"198.51.100.77"},
			want:       "127.0.0.1",
		},
		{
			name:       "public_peer_ignores_spoofed_xff_and_x_real_ip",
			trusted:    gkeTrusted,
			remoteAddr: "203.0.113.5:54321",
			xff:        []string{"1.1.1.1, 8.8.8.8"},
			xRealIP:    "9.9.9.9",
			want:       "203.0.113.5",
		},
		{
			name:       "untrusted_private_peer_spoofing_xff_under_gke_cidrs_uses_remote_addr",
			trusted:    gkeTrusted,
			remoteAddr: "10.12.0.4:443",
			xff:        []string{"198.51.100.42, 34.160.60.200"},
			want:       "10.12.0.4",
		},
		{
			name:       "gfe_peer_extracts_client_ip_before_global_lb_vip",
			trusted:    gkeTrusted,
			remoteAddr: "35.191.1.10:443",
			xff:        []string{"198.51.100.42, 34.160.60.200"},
			want:       "198.51.100.42",
		},
		{
			name:       "gfe_peer_ignores_attacker_prepended_xff_and_strips_lb_vip",
			trusted:    gkeTrusted,
			remoteAddr: "35.191.1.10:443",
			xff:        []string{"1.2.3.4, 198.51.100.42, 34.160.60.200"},
			want:       "198.51.100.42",
		},
		{
			name:       "gfe_secondary_range_130_211_ignores_attacker_prepended_xff",
			trusted:    gkeTrusted,
			remoteAddr: "130.211.1.5:443",
			xff:        []string{"1.2.3.4, 198.51.100.42, 34.160.60.200"},
			want:       "198.51.100.42",
		},
		{
			name:       "gfe_peer_with_lb_vip_in_trusted_cidrs_does_not_double_strip",
			trusted:    gkeTrustedWithVIP,
			remoteAddr: "35.191.1.10:443",
			xff:        []string{"1.2.3.4, 198.51.100.42, 34.160.60.200"},
			want:       "198.51.100.42",
		},
		{
			name:       "configured_rfc1918_proxy_uses_rightmost_untrusted_xff_hop",
			trusted:    privateTrusted,
			remoteAddr: "10.12.0.4:443",
			xff:        []string{"1.1.1.1, 198.51.100.77, 10.2.3.4"},
			want:       "198.51.100.77",
		},
		{
			name:       "configured_loopback_proxy_multiple_xff_headers_rightmost_untrusted",
			trusted:    privateTrusted,
			remoteAddr: "127.0.0.1:8080",
			xff:        []string{"1.1.1.1", "198.51.100.88, 172.16.0.9"},
			want:       "198.51.100.88",
		},
		{
			name:       "configured_rfc4193_ipv6_proxy_rightmost_untrusted",
			trusted:    privateTrusted,
			remoteAddr: "[fd00::10]:8443",
			xff:        []string{"2001:db8::1, 198.51.100.91, fd00::20"},
			want:       "198.51.100.91",
		},
		{
			name:       "configured_proxy_all_trusted_xff_falls_back_to_rightmost_hop",
			trusted:    privateTrusted,
			remoteAddr: "192.168.1.2:443",
			xff:        []string{"10.0.0.5, 192.168.1.9"},
			want:       "192.168.1.9",
		},
		{
			name:       "configured_proxy_without_xff_uses_x_real_ip",
			trusted:    privateTrusted,
			remoteAddr: "10.0.0.1:8080",
			xRealIP:    "198.51.100.99",
			want:       "198.51.100.99",
		},
		{
			name:       "configured_proxy_with_invalid_xff_falls_back_to_peer",
			trusted:    gkeTrusted,
			remoteAddr: "127.0.0.1:8080",
			xff:        []string{"not-an-ip"},
			want:       "127.0.0.1",
		},
		{
			name:       "ipv4_mapped_ipv6_configured_proxy_honors_xff",
			trusted:    privateTrusted,
			remoteAddr: "[::ffff:10.0.0.7]:443",
			xff:        []string{"1.2.3.4, 198.51.100.55"},
			want:       "198.51.100.55",
		},
		{
			name:       "nil_request_returns_unknown",
			trusted:    gkeTrusted,
			remoteAddr: "",
			want:       "unknown",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lim := NewRateLimiter(10, time.Minute, nil)
			lim.TrustedProxyCIDRs = tc.trusted
			if tc.name == "nil_request_returns_unknown" {
				if got := lim.ExtractClientIP(nil); got != tc.want {
					t.Fatalf("ExtractClientIP(nil) = %q, want %q", got, tc.want)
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
			if got := lim.ExtractClientIP(req); got != tc.want {
				t.Fatalf("ExtractClientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveTrustedProxyCIDRs(t *testing.T) {
	emptyLookup := func(string) (string, bool) { return "", false }

	if got := ResolveTrustedProxyCIDRs("local", emptyLookup); len(got) != 0 {
		t.Fatalf("ResolveTrustedProxyCIDRs(local, empty) = %v, want nil", got)
	}
	if got := ResolveTrustedProxyCIDRs("dev", emptyLookup); len(got) != 0 {
		t.Fatalf("ResolveTrustedProxyCIDRs(dev, empty) = %v, want nil", got)
	}

	explicit := ResolveTrustedProxyCIDRs("local", func(k string) (string, bool) {
		if k == EnvTrustedProxyCIDRs {
			return "35.191.0.0/16, 130.211.0.0/22, 127.0.0.1", true
		}
		return "", false
	})
	if len(explicit) != 3 {
		t.Fatalf("ResolveTrustedProxyCIDRs(explicit) len = %d, want 3", len(explicit))
	}

	withEdge := ResolveTrustedProxyCIDRs("dev", func(k string) (string, bool) {
		if k == "HUGO_EDGE_STATIC_IP" {
			return "34.160.60.200", true
		}
		return "", false
	})
	if len(withEdge) != 5 {
		t.Fatalf("ResolveTrustedProxyCIDRs(dev + HUGO_EDGE_STATIC_IP) len = %d, want 5", len(withEdge))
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

func TestRateLimiter_LargeScaleEvictionAvoidsQuadraticScanAndPreservesLockedOut(t *testing.T) {
	clk := &stubClock{now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	lim := NewRateLimiter(2, 5*time.Minute, clk)

	const lockedCount = 100
	for i := 0; i < lockedCount; i++ {
		key := fmt.Sprintf("locked-%d", i)
		if ok, _ := lim.Allow(key); !ok {
			t.Fatalf("locked-%d attempt 1 failed", i)
		}
		if ok, _ := lim.Allow(key); !ok {
			t.Fatalf("locked-%d attempt 2 failed", i)
		}
	}
	for i := 0; i < maxRateBuckets-lockedCount; i++ {
		if ok, _ := lim.Allow(fmt.Sprintf("idle-%d", i)); !ok {
			t.Fatalf("idle-%d attempt 1 failed", i)
		}
	}
	if len(lim.buckets) != maxRateBuckets {
		t.Fatalf("bucket count = %d, want %d", len(lim.buckets), maxRateBuckets)
	}

	// Trigger full-capacity eviction in O(N log N) (not O(N^2)).
	if ok, _ := lim.Allow("trigger-evict"); !ok {
		t.Fatal("expected trigger-evict allowed")
	}
	wantBuckets := maxRateBuckets/2 + 1
	if len(lim.buckets) != wantBuckets {
		t.Fatalf("post-eviction bucket count = %d, want %d", len(lim.buckets), wantBuckets)
	}
	for i := 0; i < lockedCount; i++ {
		if ok, _ := lim.Allow(fmt.Sprintf("locked-%d", i)); ok {
			t.Fatalf("locked-%d was evicted during capacity reclamation", i)
		}
	}
}
