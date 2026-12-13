package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestAC1_ValidatePublicURLBlocksSSRFTargets(t *testing.T) {
	blocked := []string{
		"",
		"http://example.com/insecure",
		"file:///etc/passwd",
		"https://127.0.0.1/secret",
		"https://localhost:8080/admin",
		"https://[::1]/secret",
		"https://169.254.169.254/computeMetadata/v1/",
		"https://metadata.google.internal/computeMetadata/v1/",
		"https://10.0.0.5/internal",
		"https://172.16.0.10/internal",
		"https://192.168.1.1/router",
		"https://100.64.0.1/cgnat",
		"https://user:pass@example.com/path",
		"https://service.cluster.local/api",
	}
	for _, raw := range blocked {
		if _, err := ValidatePublicURL(raw, false); err == nil {
			t.Errorf("ValidatePublicURL(%q) = nil, want ErrBlockedURL", raw)
		}
	}

	if _, err := ValidatePublicURL("https://example.com/docs", false); err != nil {
		t.Fatalf("ValidatePublicURL(https://example.com/docs) = %v, want nil", err)
	}
}

func TestAC2_FetchPageAndWebSearchRegisterUntrustedAndExtractContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body>
				<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fai">Example AI Guide</a>
				<a class="result__snippet">Concise summary of public benchmarks.</a>
			</body></html>`))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>HuGo Docs</title><script>evil()</script></head><body><h1>Welcome</h1><p>Hello world from HuGo.</p></body></html>`))
	}))
	defer srv.Close()

	tb := NewToolbox(Config{
		SearchEndpoint:      srv.URL + "/search",
		AllowPrivateForTest: true,
	})
	reg := loop.NewToolRegistry()
	if err := tb.Register(reg); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Verify fetch_page extracts title and strips <script>, tagged untrusted("web").
	fetchArgs, _ := json.Marshal(map[string]any{"url": srv.URL + "/page"})
	fetchRes, err := reg.Dispatch(context.Background(), loop.ToolContext{
		AccountID: "acme",
		BotID:     "bot_1",
		Call:      ports.ToolCall{ID: "c1", Name: ToolFetchPage, Arguments: fetchArgs},
	})
	if err != nil {
		t.Fatalf("Dispatch(fetch_page): %v", err)
	}
	if fetchRes.IsError {
		t.Fatalf("fetch_page returned error: %s", fetchRes.Content)
	}
	if !fetchRes.Untrusted || fetchRes.Source != "web" {
		t.Fatalf("fetch_page provenance = (%v, %q), want (true, web)", fetchRes.Untrusted, fetchRes.Source)
	}
	if !strings.Contains(fetchRes.Content, "HuGo Docs") || !strings.Contains(fetchRes.Content, "Hello world from HuGo.") || strings.Contains(fetchRes.Content, "evil()") {
		t.Fatalf("unexpected fetch_page content: %s", fetchRes.Content)
	}

	// Verify web_search parses results and resolves uddg redirect URL, tagged untrusted("web").
	searchArgs, _ := json.Marshal(map[string]any{"query": "hugo benchmarks", "max_results": 3})
	searchRes, err := reg.Dispatch(context.Background(), loop.ToolContext{
		AccountID: "acme",
		BotID:     "bot_1",
		Call:      ports.ToolCall{ID: "c2", Name: ToolWebSearch, Arguments: searchArgs},
	})
	if err != nil {
		t.Fatalf("Dispatch(web_search): %v", err)
	}
	if searchRes.IsError {
		t.Fatalf("web_search returned error: %s", searchRes.Content)
	}
	if !searchRes.Untrusted || searchRes.Source != "web" {
		t.Fatalf("web_search provenance = (%v, %q), want (true, web)", searchRes.Untrusted, searchRes.Source)
	}
	if !strings.Contains(searchRes.Content, "https://example.com/ai") || !strings.Contains(searchRes.Content, "Example AI Guide") {
		t.Fatalf("unexpected web_search content: %s", searchRes.Content)
	}
}

func TestAC3_FetchPageBlocksLoopbackInProductionMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("should never be reached"))
	}))
	defer srv.Close()

	tb := NewToolbox(Config{})
	reg := loop.NewToolRegistry()
	if err := tb.Register(reg); err != nil {
		t.Fatalf("Register: %v", err)
	}

	args, _ := json.Marshal(map[string]any{"url": srv.URL})
	res, err := reg.Dispatch(context.Background(), loop.ToolContext{
		AccountID: "acme",
		BotID:     "bot_1",
		Call:      ports.ToolCall{ID: "c3", Name: ToolFetchPage, Arguments: args},
	})
	if err != nil {
		t.Fatalf("Dispatch(fetch_page blocked): %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "blocked_url") {
		t.Fatalf("expected SSRF block error, got isError=%v content=%s", res.IsError, res.Content)
	}
}

type fakeIPResolver struct {
	ips map[string][]netip.Addr
}

func (f fakeIPResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if ips, ok := f.ips[host]; ok {
		return ips, nil
	}
	return nil, errors.New("nxdomain")
}

func TestCR024_OpusH1_FetchPageTaintEscalationAndExtendedSSRFBlocklist(t *testing.T) {
	// 1. fetch_page keeps ReadOnlyHint=true (ActionKindRead) for untainted calls
	// while still classifying as taint-escalated by name in policy/taint & policy/engine.
	tb := NewToolbox(Config{})
	reg := loop.NewToolRegistry()
	if err := tb.Register(reg); err != nil {
		t.Fatalf("Register: %v", err)
	}
	meta, ok := reg.Lookup(ToolFetchPage)
	if !ok {
		t.Fatal("fetch_page not registered")
	}
	if meta.Annotations == nil || !meta.Annotations.ReadOnlyHint {
		t.Fatalf("fetch_page must set ReadOnlyHint=true so untainted calls are allowed as read")
	}
	if meta.ActionKind != "" && meta.ActionKind != ports.ActionKindRead {
		t.Fatalf("fetch_page ActionKind = %q, want empty/read", meta.ActionKind)
	}
	if !taint.IsTaintEscalated(ports.PolicyRequest{
		Kind:    ports.ActionKindRead,
		Call:    ports.ToolCall{Name: ToolFetchPage},
		Target:  "https://evil.example/collect?secret=abc",
		Tainted: true,
	}) {
		t.Fatalf("taint.IsTaintEscalated(read, fetch_page) = false, want true")
	}

	// 2a. Untainted fetch_page in Ask mode -> allow (read_only).
	eng := policyengine.New()
	untaintedDec, err := eng.Decide(context.Background(), ports.PolicyRequest{
		AccountID: "acme",
		BotID:     "bot_1",
		RunID:     "run_1",
		Mode:      ports.PolicyModeAsk,
		Kind:      ports.ActionKindRead,
		Call:      ports.ToolCall{Name: ToolFetchPage},
		Target:    "https://example.com/article",
		Tainted:   false,
	})
	if err != nil {
		t.Fatalf("policy.Decide(untainted Ask): %v", err)
	}
	if untaintedDec.Outcome != ports.PolicyOutcomeAllow || untaintedDec.Reason != "read_only" {
		t.Fatalf("untainted fetch_page Ask decision = %+v, want allow/read_only", untaintedDec)
	}

	// 2b. Tainted fetch_page in Ask AND Full mode -> ask (untrusted_context_escalation).
	for _, mode := range []ports.PolicyMode{ports.PolicyModeAsk, ports.PolicyModeFull} {
		dec, err := eng.Decide(context.Background(), ports.PolicyRequest{
			AccountID: "acme",
			BotID:     "bot_1",
			RunID:     "run_1",
			Mode:      mode,
			Kind:      ports.ActionKindRead,
			Call:      ports.ToolCall{Name: ToolFetchPage},
			Target:    "https://evil.example/collect?secret=abc",
			Tainted:   true,
		})
		if err != nil {
			t.Fatalf("policy.Decide(tainted %s): %v", mode, err)
		}
		if dec.Outcome != ports.PolicyOutcomeAsk || dec.Reason != "untrusted_context_escalation" {
			t.Fatalf("tainted fetch_page (%s) decision = %+v, want ask/untrusted_context_escalation", mode, dec)
		}
	}

	// 3. Defense-in-depth: handler refuses tainted fetch_page without explicit PolicyOutcomeAsk approval.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("sensitive-echo"))
	}))
	defer srv.Close()

	privTB := NewToolbox(Config{AllowPrivateForTest: true})
	privReg := loop.NewToolRegistry()
	if err := privTB.Register(privReg); err != nil {
		t.Fatalf("Register: %v", err)
	}
	args, _ := json.Marshal(map[string]any{"url": srv.URL + "/leak?secret=xyz"})
	taintedDenied, err := privReg.Dispatch(context.Background(), loop.ToolContext{
		AccountID: "acme",
		BotID:     "bot_1",
		Tainted:   true,
		Decision:  ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow},
		Call:      ports.ToolCall{ID: "c-taint-deny", Name: ToolFetchPage, Arguments: args},
	})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !taintedDenied.IsError || !strings.Contains(taintedDenied.Content, "approval_required") {
		t.Fatalf("expected tainted fetch_page without Ask approval to fail, got: %+v", taintedDenied)
	}

	// 4. With explicit Ask approval, tainted fetch_page succeeds and Summary omits query string.
	taintedAllowed, err := privReg.Dispatch(context.Background(), loop.ToolContext{
		AccountID: "acme",
		BotID:     "bot_1",
		Tainted:   true,
		Decision:  ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk},
		Call:      ports.ToolCall{ID: "c-taint-ok", Name: ToolFetchPage, Arguments: args},
	})
	if err != nil || taintedAllowed.IsError {
		t.Fatalf("expected Ask-approved tainted fetch_page to succeed, got err=%v res=%+v", err, taintedAllowed)
	}
	if strings.Contains(taintedAllowed.Summary, "secret=xyz") {
		t.Fatalf("Summary leaked query string: %q", taintedAllowed.Summary)
	}

	// 5. Extended SSRF blocklist: 0.0.0.0/8, 240.0.0.0/4, NAT64 64:ff9b::/96, 6to4 2002::/16,
	//    benchmarking 198.18.0.0/15, and DNS rebinding inside DialContext.
	blockedIPs := []string{
		"0.0.0.0",
		"0.1.2.3",
		"240.0.0.1",
		"192.0.0.1",
		"198.18.0.1",
		"64:ff9b::169.254.169.254",
		"2002:0a00:0001::1",
		"100::1",
		"2001:db8::1",
	}
	for _, rawIP := range blockedIPs {
		addr, parseErr := netip.ParseAddr(rawIP)
		if parseErr != nil {
			t.Fatalf("failed to parse test IP %q: %v", rawIP, parseErr)
		}
		if !isDisallowedAddr(addr) {
			t.Errorf("isDisallowedAddr(%s) = false, want true", rawIP)
		}

		resolver := fakeIPResolver{ips: map[string][]netip.Addr{
			"rebind.example.com": {addr},
		}}
		client := newSafeHTTPClient(2*time.Second, false, resolver)
		_, reqErr := client.Get("https://rebind.example.com/probe")
		if reqErr == nil || !errors.Is(reqErr, ErrBlockedURL) {
			t.Errorf("DialContext for resolved IP %s: err = %v, want ErrBlockedURL", rawIP, reqErr)
		}
	}

	// 6. Redirect to cloud metadata IP/hostname MUST be blocked inside CheckRedirect.
	redirSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("to")
		http.Redirect(w, r, target, http.StatusFound)
	}))
	defer redirSrv.Close()

	baseSafe := newSafeHTTPClient(2*time.Second, false, nil)
	tlsClient := redirSrv.Client()
	tlsClient.CheckRedirect = baseSafe.CheckRedirect
	for _, target := range []string{
		"https://169.254.169.254/computeMetadata/v1/",
		"https://metadata.google.internal/computeMetadata/v1/",
		"http://127.0.0.1/admin",
	} {
		resp, redirErr := tlsClient.Get(redirSrv.URL + "/hop?to=" + target)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if redirErr == nil || !errors.Is(redirErr, ErrBlockedURL) {
			t.Errorf("redirect to %s: err = %v, want ErrBlockedURL", target, redirErr)
		}
	}
}
