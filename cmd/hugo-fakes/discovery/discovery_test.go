package discovery_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	fakediscovery "github.com/hugo-ai/hugo/cmd/hugo-fakes/discovery"
	mcpdiscovery "github.com/hugo-ai/hugo/internal/mcp/discovery"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap/conformance"
)

func fixturesDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "fixtures", "data")
}

func TestAC1_FakeDiscoveryDirectoryDNSAndWellKnownEndpoints(t *testing.T) {
	h, err := fakediscovery.NewHandlerFromDir(fixturesDir(t))
	if err != nil {
		t.Fatalf("NewHandlerFromDir: %v", err)
	}

	mux := http.NewServeMux()
	mux.Handle("/fake/discovery/", http.StripPrefix("/fake/discovery", h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// 1. Directory public key & valid signed directory.json.
	resp, err := srv.Client().Get(srv.URL + "/fake/discovery/directory-pubkey")
	if err != nil {
		t.Fatalf("GET directory-pubkey: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET directory-pubkey status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("X-Hugo-Version") == "" || resp.Header.Get("X-Hugo-Commit") == "" {
		t.Fatalf("missing X-Hugo-Version/X-Hugo-Commit headers on directory-pubkey")
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
	}

	dirResp, err := srv.Client().Get(srv.URL + "/fake/discovery/directory.json")
	if err != nil {
		t.Fatalf("GET directory.json: %v", err)
	}
	defer dirResp.Body.Close()
	if dirResp.StatusCode != http.StatusOK {
		t.Fatalf("GET directory.json status = %d, want 200", dirResp.StatusCode)
	}
	var feed mcpdiscovery.SignedDirectoryFeed
	if err := json.NewDecoder(dirResp.Body).Decode(&feed); err != nil {
		t.Fatalf("decode directory.json: %v", err)
	}
	payload, err := mcpdiscovery.VerifyDirectoryFeed(
		context.Background(),
		feed,
		h.PublicKeys(),
		time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC),
		mcpdiscovery.URLValidationOptions{},
	)
	if err != nil {
		t.Fatalf("VerifyDirectoryFeed(valid fixture): %v", err)
	}
	if len(payload.Entries) < 6 {
		t.Fatalf("directory.json entries = %d, want >= 6", len(payload.Entries))
	}

	// Negative modes: tampered, expired, wrong_key.
	for _, tc := range []struct {
		mode    string
		wantErr error
	}{
		{mode: "tampered", wantErr: mcpdiscovery.ErrInvalidSignature},
		{mode: "expired", wantErr: mcpdiscovery.ErrDirectoryExpired},
		{mode: "wrong_key", wantErr: mcpdiscovery.ErrUntrustedKey},
	} {
		r, err := srv.Client().Get(srv.URL + "/fake/discovery/directory.json?mode=" + tc.mode)
		if err != nil {
			t.Fatalf("GET directory.json?mode=%s: %v", tc.mode, err)
		}
		var negFeed mcpdiscovery.SignedDirectoryFeed
		if err := json.NewDecoder(r.Body).Decode(&negFeed); err != nil {
			r.Body.Close()
			t.Fatalf("decode mode=%s: %v", tc.mode, err)
		}
		r.Body.Close()
		if _, err := mcpdiscovery.VerifyDirectoryFeed(
			context.Background(),
			negFeed,
			h.PublicKeys(),
			time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC),
			mcpdiscovery.URLValidationOptions{},
		); !errors.Is(err, tc.wantErr) {
			t.Fatalf("mode=%s verify err = %v, want %v", tc.mode, err, tc.wantErr)
		}
	}

	// 2. DNS TXT & SRV endpoints (valid + spoofed/SSRF fixture presence).
	dnsResp, err := srv.Client().Get(srv.URL + "/fake/discovery/dns?type=TXT&name=_poppy.poppy-demo.example.test")
	if err != nil {
		t.Fatalf("GET /fake/discovery/dns TXT: %v", err)
	}
	defer dnsResp.Body.Close()
	if dnsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET dns TXT status = %d, want 200", dnsResp.StatusCode)
	}
	var txtOut struct {
		DNSSECValid *bool    `json:"dnssec_valid"`
		Records     []string `json:"records"`
	}
	if err := json.NewDecoder(dnsResp.Body).Decode(&txtOut); err != nil {
		t.Fatalf("decode dns TXT: %v", err)
	}
	if txtOut.DNSSECValid == nil || !*txtOut.DNSSECValid || len(txtOut.Records) == 0 {
		t.Fatalf("unexpected dns TXT response: %+v", txtOut)
	}

	// 3. Well-known endpoints + HEAD Link header + oversize & redirect fixtures.
	headReq, _ := http.NewRequest(http.MethodHead, srv.URL+"/fake/discovery/wellknown/wellknown-demo.example.test/", nil)
	headResp, err := srv.Client().Do(headReq)
	if err != nil {
		t.Fatalf("HEAD wellknown root: %v", err)
	}
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK || len(headResp.Header.Values("Link")) == 0 {
		t.Fatalf("HEAD wellknown root status=%d Link=%v", headResp.StatusCode, headResp.Header.Values("Link"))
	}

	noFollowClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	redResp, err := noFollowClient.Get(srv.URL + "/fake/discovery/wellknown/redirect-ssrf.example.test/.well-known/mcp.json")
	if err != nil {
		t.Fatalf("GET redirect-ssrf: %v", err)
	}
	redResp.Body.Close()
	if redResp.StatusCode != http.StatusFound || redResp.Header.Get("Location") != "https://169.254.169.254/latest/meta-data" {
		t.Fatalf("redirect-ssrf status=%d location=%q", redResp.StatusCode, redResp.Header.Get("Location"))
	}
}

func TestAC4_FakeDNSResolverConformance(t *testing.T) {
	h, err := fakediscovery.NewHandlerFromDir(fixturesDir(t))
	if err != nil {
		t.Fatalf("NewHandlerFromDir: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/fake/discovery/", http.StripPrefix("/fake/discovery", h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	conformance.RunDNSResolverSuite(t, func(_ *testing.T) prodcap.DNSResolver {
		return h.DNSResolver()
	}, "_mcp.poppy-demo.example.test", "mcp", "tcp", "poppy-demo.example.test")

	conformance.RunDNSResolverSuite(t, func(_ *testing.T) prodcap.DNSResolver {
		return fakediscovery.NewHTTPDNSResolver(srv.URL+"/fake/discovery/dns", srv.Client())
	}, "_mcp.poppy-demo.example.test", "mcp", "tcp", "poppy-demo.example.test")
}
