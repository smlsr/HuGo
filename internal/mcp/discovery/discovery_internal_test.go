package discovery

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

type testIPResolver map[string][]net.IPAddr

func (r testIPResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if ips, ok := r[host]; ok {
		return ips, nil
	}
	return nil, errors.New("no test DNS entry for " + host)
}

func TestBugbotR2_1_WellKnownDefaultIPResolver(t *testing.T) {
	prod := NewWellKnownDetector(WellKnownDetectorConfig{})
	if prod.cfg.IPResolver != net.DefaultResolver {
		t.Fatalf("NewWellKnownDetector(default).cfg.IPResolver = %T (%v), want net.DefaultResolver", prod.cfg.IPResolver, prod.cfg.IPResolver)
	}

	testMode := NewWellKnownDetector(WellKnownDetectorConfig{AllowPrivateForTest: true})
	if testMode.cfg.IPResolver != nil {
		t.Fatalf("NewWellKnownDetector(AllowPrivateForTest).cfg.IPResolver = %v, want nil", testMode.cfg.IPResolver)
	}

	custom := testIPResolver{
		"rebind.acme.example": {{IP: net.ParseIP("169.254.169.254")}},
		"loop.acme.example":   {{IP: net.ParseIP("127.0.0.1")}},
		"pub.acme.example":    {{IP: net.ParseIP("93.184.216.34")}},
	}
	withCustom := NewWellKnownDetector(WellKnownDetectorConfig{IPResolver: custom})
	if withCustom.cfg.IPResolver == nil {
		t.Fatal("expected custom IPResolver to be retained")
	}

	ctx := context.Background()
	for _, host := range []string{"rebind.acme.example", "loop.acme.example"} {
		cand, rej := withCustom.validateWellKnownCandidate(ctx, "acme.example", "/.well-known/mcp.json", prodcap.ProtocolWellKnownMCP, parsedWellKnownEndpoint{
			endpointURL: "https://" + host + "/mcp",
			transport:   "streamable-http",
		})
		if cand != nil {
			t.Fatalf("validateWellKnownCandidate(%s) unexpectedly accepted %+v", host, cand)
		}
		if rej == nil || !errors.Is(rej.Err, ErrSSRFBlocked) || rej.Reason != "ssrf_blocked" || rej.Candidate.OriginVerified {
			t.Fatalf("validateWellKnownCandidate(%s) rejection = %+v, want ErrSSRFBlocked", host, rej)
		}
	}

	cand, rej := withCustom.validateWellKnownCandidate(ctx, "acme.example", "/.well-known/mcp.json", prodcap.ProtocolWellKnownMCP, parsedWellKnownEndpoint{
		endpointURL: "https://pub.acme.example/mcp",
		transport:   "streamable-http",
	})
	if rej != nil || cand == nil || !cand.OriginVerified {
		t.Fatalf("validateWellKnownCandidate(pub.acme.example) = (%+v, %+v), want accepted origin-verified candidate", cand, rej)
	}
}

func TestBugbotR2_5_DomainLookupOrderNestedPublicSuffixes(t *testing.T) {
	cases := []struct {
		domain string
		want   []string
	}{
		{
			domain: "foo.s3.amazonaws.com",
			want:   []string{"foo.s3.amazonaws.com", "s3.amazonaws.com", "amazonaws.com"},
		},
		{
			domain: "s3.amazonaws.com",
			want:   []string{"s3.amazonaws.com", "amazonaws.com"},
		},
		{
			domain: "shop.acme.co.uk",
			want:   []string{"shop.acme.co.uk", "acme.co.uk", "co.uk"},
		},
		{
			domain: "co.uk",
			want:   []string{"co.uk"},
		},
		{
			domain: "sub.myorg.github.io",
			want:   []string{"sub.myorg.github.io", "myorg.github.io", "github.io"},
		},
		{
			domain: "example.com",
			want:   []string{"example.com"},
		},
	}

	for _, tc := range cases {
		got := domainLookupOrder(tc.domain)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("domainLookupOrder(%q) = %v, want %v", tc.domain, got, tc.want)
		}
	}
}
