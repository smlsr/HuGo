package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/agent/loop"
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
