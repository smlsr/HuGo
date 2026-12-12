package integrations_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/integrations"
	"github.com/hugo-ai/hugo/internal/integrations/catalog"
)

type blockingTransport struct{}

func (blockingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return nil, errors.New("outbound network call forbidden during offline double test: " + req.URL.String())
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for range 6 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("repo root not found from %s", wd)
	return ""
}

func mountTestMux(t *testing.T) *http.ServeMux {
	t.Helper()
	fixturesDir := filepath.Join(repoRoot(t), "fixtures", "data")
	h, err := integrations.NewHandlerFromDir(fixturesDir)
	if err != nil {
		t.Fatalf("NewHandlerFromDir(%q): %v", fixturesDir, err)
	}
	mux := http.NewServeMux()
	prefix := "/fake/integrations"
	mux.Handle(prefix, http.StripPrefix(prefix, h))
	mux.Handle(prefix+"/", http.StripPrefix(prefix, h))
	return mux
}

func TestAC3_All20FakeIntegrationEndpointsDeterministicOffline(t *testing.T) {
	// Poison http.DefaultTransport for the duration of the test so any accidental
	// outbound network call fails loudly.
	origTransport := http.DefaultTransport
	http.DefaultTransport = blockingTransport{}
	t.Cleanup(func() { http.DefaultTransport = origTransport })

	mux := mountTestMux(t)
	cat := catalog.MustNew()

	// 1. Index endpoint lists all 20 connectors in deterministic rank order.
	idxRec := httptest.NewRecorder()
	mux.ServeHTTP(idxRec, httptest.NewRequest(http.MethodGet, "/fake/integrations", nil))
	if idxRec.Code != http.StatusOK {
		t.Fatalf("GET /fake/integrations status = %d, want 200; body=%s", idxRec.Code, idxRec.Body.String())
	}
	if idxRec.Header().Get("X-Hugo-Version") == "" || idxRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing version or cache-control header: %+v", idxRec.Header())
	}
	var idxDoc struct {
		Offline      bool `json:"offline"`
		Count        int  `json:"count"`
		Integrations []struct {
			ID   string `json:"id"`
			Rank int    `json:"rank"`
		} `json:"integrations"`
	}
	if err := json.Unmarshal(idxRec.Body.Bytes(), &idxDoc); err != nil {
		t.Fatalf("unmarshal index: %v", err)
	}
	if !idxDoc.Offline || idxDoc.Count != 20 || len(idxDoc.Integrations) != 20 {
		t.Fatalf("index response mismatch: %+v", idxDoc)
	}

	// 2. Every single one of the 20 canonical connectors responds deterministically
	//    on GET /fake/integrations/{id}, /healthz, /tools, and MCP JSON-RPC POST
	//    (initialize, tools/list, tools/call), matching the canonical YAML catalog!
	for i, id := range integrations.CanonicalTop20IDs {
		if idxDoc.Integrations[i].ID != id || idxDoc.Integrations[i].Rank != i+1 {
			t.Fatalf("index[%d] = %+v, want id=%s rank=%d", i, idxDoc.Integrations[i], id, i+1)
		}

		manifest, err := cat.GetManifest(context.Background(), id)
		if err != nil {
			t.Fatalf("catalog.GetManifest(%s): %v", id, err)
		}

		// Two identical GET calls must produce byte-for-byte deterministic output.
		rec1 := httptest.NewRecorder()
		mux.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/fake/integrations/"+id, nil))
		rec2 := httptest.NewRecorder()
		mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/fake/integrations/"+id, nil))
		if rec1.Code != http.StatusOK || rec2.Code != http.StatusOK {
			t.Fatalf("GET /fake/integrations/%s status = %d/%d, want 200", id, rec1.Code, rec2.Code)
		}
		if !bytes.Equal(rec1.Body.Bytes(), rec2.Body.Bytes()) {
			t.Fatalf("GET /fake/integrations/%s is non-deterministic", id)
		}
		if strings.Contains(strings.ToLower(rec1.Body.String()), "human"+"ify") {
			t.Fatalf("GET /fake/integrations/%s contains forbidden legacy branding", id)
		}

		var doc struct {
			ID         string                     `json:"id"`
			Offline    bool                       `json:"offline"`
			Status     string                     `json:"status"`
			SampleData map[string]any             `json:"sample_data"`
			Tools      []integrations.ToolFixture `json:"tools"`
		}
		if err := json.Unmarshal(rec1.Body.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal /fake/integrations/%s: %v", id, err)
		}
		if doc.ID != id || !doc.Offline || doc.Status != "ok" || len(doc.SampleData) == 0 {
			t.Fatalf("/fake/integrations/%s unexpected payload: %+v", id, doc)
		}

		// Assert 1:1 tool & annotation parity between YAML manifest and offline double fixture!
		if len(doc.Tools) != len(manifest.Tools) {
			t.Fatalf("%s: fixture tools=%d, catalog manifest tools=%d", id, len(doc.Tools), len(manifest.Tools))
		}
		for ti, mt := range manifest.Tools {
			ft := doc.Tools[ti]
			if ft.Name != mt.Name || ft.PolicyDefault != string(mt.Policy) {
				t.Fatalf("%s tool[%d]: fixture=(%s,%s) catalog=(%s,%s)", id, ti, ft.Name, ft.PolicyDefault, mt.Name, mt.Policy)
			}
			if *ft.Annotations.ReadOnlyHint != *mt.Annotations.ReadOnlyHint ||
				*ft.Annotations.DestructiveHint != *mt.Annotations.DestructiveHint ||
				*ft.Annotations.OpenWorldHint != *mt.Annotations.OpenWorldHint ||
				*ft.Annotations.IdempotentHint != *mt.Annotations.IdempotentHint {
				t.Fatalf("%s.%s annotation mismatch between fixture and YAML catalog", id, mt.Name)
			}
		}

		// Health endpoint.
		hz := httptest.NewRecorder()
		mux.ServeHTTP(hz, httptest.NewRequest(http.MethodGet, "/fake/integrations/"+id+"/healthz", nil))
		if hz.Code != http.StatusOK {
			t.Fatalf("GET /fake/integrations/%s/healthz status = %d", id, hz.Code)
		}

		// MCP JSON-RPC initialize -> tools/list -> tools/call -> DELETE session.
		initRec := postRPC(mux, "/fake/integrations/"+id, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`, "Bearer super-secret-do-not-echo")
		if initRec.Code != http.StatusOK {
			t.Fatalf("POST initialize %s status = %d; body=%s", id, initRec.Code, initRec.Body.String())
		}
		sid := initRec.Header().Get("Mcp-Session-Id")
		if sid == "" {
			t.Fatalf("%s initialize missing Mcp-Session-Id header", id)
		}
		if strings.Contains(initRec.Body.String(), "super-secret-do-not-echo") {
			t.Fatalf("%s echoed Authorization header into response", id)
		}

		listRec := postRPC(mux, "/fake/integrations/"+id, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "")
		if listRec.Code != http.StatusOK {
			t.Fatalf("POST tools/list %s status = %d", id, listRec.Code)
		}

		firstTool := manifest.Tools[0].Name
		callPayload := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"` + firstTool + `","arguments":{}}}`
		callRec1 := postRPC(mux, "/fake/integrations/"+id, callPayload, "Bearer secret-caller-token-999")
		callRec2 := postRPC(mux, "/fake/integrations/"+id, callPayload, "Bearer secret-caller-token-999")
		if callRec1.Code != http.StatusOK || !bytes.Equal(callRec1.Body.Bytes(), callRec2.Body.Bytes()) {
			t.Fatalf("POST tools/call %s.%s failed or non-deterministic: code=%d body=%s", id, firstTool, callRec1.Code, callRec1.Body.String())
		}
		if strings.Contains(callRec1.Body.String(), "secret-caller-token-999") {
			t.Fatalf("%s tools/call echoed secret token", id)
		}

		delReq := httptest.NewRequest(http.MethodDelete, "/fake/integrations/"+id, nil)
		delReq.Header.Set("Mcp-Session-Id", sid)
		delRec := httptest.NewRecorder()
		mux.ServeHTTP(delRec, delReq)
		if delRec.Code != http.StatusNoContent {
			t.Fatalf("DELETE /fake/integrations/%s status = %d, want 204", id, delRec.Code)
		}
	}
}

func TestAC3_NegativeCasesAuthFaultsSSEAndConcurrency(t *testing.T) {
	mux := mountTestMux(t)

	// Unknown connector and traversal paths must return 404.
	for _, p := range []string{
		"/fake/integrations/does-not-exist",
		"/fake/integrations/stripe/unknown/deep",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", p, rec.Code)
		}
	}
	// Direct handler traversal guard (bypassing ServeMux path cleaning) must return 404.
	directH, err := integrations.NewHandlerFromDir(filepath.Join(repoRoot(t), "fixtures", "data"))
	if err != nil {
		t.Fatalf("NewHandlerFromDir: %v", err)
	}
	for _, p := range []string{"/../etc/passwd", "/stripe/../../secret", `/..\etc`} {
		rec := httptest.NewRecorder()
		directH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("direct GET %s status = %d, want 404", p, rec.Code)
		}
	}

	// Auth mode enforcement (missing or negative token -> 401; valid token -> 200).
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/fake/integrations/stripe?auth=bearer", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("missing bearer token status = %d, want 401", unauthRec.Code)
	}
	badTokReq := httptest.NewRequest(http.MethodGet, "/fake/integrations/stripe?auth=bearer", nil)
	badTokReq.Header.Set("Authorization", "Bearer expired")
	badTokRec := httptest.NewRecorder()
	mux.ServeHTTP(badTokRec, badTokReq)
	if badTokRec.Code != http.StatusUnauthorized {
		t.Fatalf("expired bearer token status = %d, want 401", badTokRec.Code)
	}
	okTokReq := httptest.NewRequest(http.MethodGet, "/fake/integrations/stripe?auth=bearer", nil)
	okTokReq.Header.Set("Authorization", "Bearer fixture-valid-token")
	okTokRec := httptest.NewRecorder()
	mux.ServeHTTP(okTokRec, okTokReq)
	if okTokRec.Code != http.StatusOK {
		t.Fatalf("valid bearer token status = %d, want 200", okTokRec.Code)
	}

	// Fault injection (429 and 503).
	f429 := httptest.NewRecorder()
	mux.ServeHTTP(f429, httptest.NewRequest(http.MethodGet, "/fake/integrations/github?fault=429", nil))
	if f429.Code != http.StatusTooManyRequests || f429.Header().Get("Retry-After") != "1" {
		t.Fatalf("fault=429 got code=%d retry-after=%q", f429.Code, f429.Header().Get("Retry-After"))
	}
	f503 := httptest.NewRecorder()
	mux.ServeHTTP(f503, httptest.NewRequest(http.MethodGet, "/fake/integrations/slack?fault=503", nil))
	if f503.Code != http.StatusServiceUnavailable {
		t.Fatalf("fault=503 got code=%d", f503.Code)
	}

	// SSE response mode on JSON-RPC POST.
	sseRec := postRPC(mux, "/fake/integrations/stripe?stream=sse", `{"jsonrpc":"2.0","id":9,"method":"ping"}`, "")
	if sseRec.Code != http.StatusOK || !strings.Contains(sseRec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE response failed: code=%d ct=%q body=%s", sseRec.Code, sseRec.Header().Get("Content-Type"), sseRec.Body.String())
	}

	// Unknown MCP tool returns JSON-RPC -32602 error.
	unkRec := postRPC(mux, "/fake/integrations/stripe", `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"nope"}}`, "")
	if unkRec.Code != http.StatusOK || !strings.Contains(unkRec.Body.String(), "-32602") {
		t.Fatalf("unknown tool expected JSON-RPC -32602: code=%d body=%s", unkRec.Code, unkRec.Body.String())
	}

	// Concurrent race-safety across all 20 connectors.
	var wg sync.WaitGroup
	for _, id := range integrations.CanonicalTop20IDs {
		wg.Add(1)
		go func(cid string) {
			defer wg.Done()
			for range 5 {
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fake/integrations/"+cid, nil))
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent GET %s status=%d", cid, rec.Code)
				}
				rpcRec := postRPC(mux, "/fake/integrations/"+cid, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, "")
				if rpcRec.Code != http.StatusOK {
					t.Errorf("concurrent POST %s status=%d", cid, rpcRec.Code)
				}
			}
		}(id)
	}
	wg.Wait()
}

func TestAC4_EndToEndMaterializedConfigAgainstFakeServer(t *testing.T) {
	mux := mountTestMux(t)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	cat := catalog.MustNew()
	for _, tc := range []struct {
		id        string
		secretKey string
		secretRef string
		readTool  string
		askTool   string
	}{
		{id: "github", secretKey: "GITHUB_TOKEN", secretRef: "keychain:github/token", readTool: "list_issues", askTool: "merge_pull_request"},
		{id: "slack", secretKey: "SLACK_BOT_TOKEN", secretRef: "gsm:SLACK_BOT_TOKEN", readTool: "list_channels", askTool: "post_message"},
		{id: "stripe", secretKey: "STRIPE_API_KEY", secretRef: "gsm:STRIPE_API_KEY", readTool: "list_invoices", askTool: "create_charge"},
	} {
		cfg, err := cat.MaterializeRegistryConfig(context.Background(), catalog.RegistryMaterializeRequest{
			TemplateID:       tc.id,
			ServerID:         "srv-" + tc.id,
			AccountID:        "acct-acme",
			Scope:            "account",
			EndpointOverride: ts.URL + "/fake/integrations/" + tc.id,
			SecretRefs:       map[string]string{tc.secretKey: tc.secretRef},
		})
		if err != nil {
			t.Fatalf("MaterializeRegistryConfig(%s): %v", tc.id, err)
		}
		if cfg.Tools[tc.readTool] != "allow" || cfg.Tools[tc.askTool] != "ask" {
			t.Fatalf("%s tool policies = %+v", tc.id, cfg.Tools)
		}

		// Hit the live loopback fake integration double over HTTP JSON-RPC.
		reqBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.readTool + `","arguments":{}}}`
		resp, err := ts.Client().Post(cfg.URL, "application/json", strings.NewReader(reqBody))
		if err != nil {
			t.Fatalf("POST %s: %v", cfg.URL, err)
		}
		var rpcDoc struct {
			Result struct {
				IsError           bool           `json:"isError"`
				StructuredContent map[string]any `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&rpcDoc); err != nil {
			_ = resp.Body.Close()
			t.Fatalf("decode %s response: %v", tc.id, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || rpcDoc.Result.IsError || rpcDoc.Result.StructuredContent["connector"] != tc.id {
			t.Fatalf("%s live fake call failed: status=%d result=%+v", tc.id, resp.StatusCode, rpcDoc.Result)
		}
	}
}

func postRPC(mux *http.ServeMux, target, body, authHeader string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}
