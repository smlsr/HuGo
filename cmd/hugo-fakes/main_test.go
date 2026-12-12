package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestMuxServesPathInsertedAndPathAppendedMCPDiscovery(t *testing.T) {
	mux, err := newMux(filepath.Join("..", "..", "fixtures", "data"))
	if err != nil {
		t.Fatalf("newMux: %v", err)
	}

	authServerPaths := []string{
		"/.well-known/oauth-authorization-server/fake/mcp",
		"/.well-known/openid-configuration/fake/mcp",
		"/fake/mcp/.well-known/oauth-authorization-server",
		"/fake/mcp/.well-known/openid-configuration",
	}
	for _, p := range authServerPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Host = "hugo.localtest.me"
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body=%s", p, rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("GET %s invalid JSON: %v", p, err)
		}
		if doc["issuer"] != "https://hugo.localtest.me/fake/mcp" {
			t.Errorf("GET %s issuer = %v, want https://hugo.localtest.me/fake/mcp", p, doc["issuer"])
		}
		if doc["token_endpoint"] != "https://hugo.localtest.me/fake/mcp/oauth/token" {
			t.Errorf("GET %s token_endpoint = %v", p, doc["token_endpoint"])
		}
	}

	protectedPaths := []string{
		"/.well-known/oauth-protected-resource/fake/mcp",
		"/fake/mcp/.well-known/oauth-protected-resource",
	}
	for _, p := range protectedPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Host = "hugo.localtest.me"
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body=%s", p, rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("GET %s invalid JSON: %v", p, err)
		}
		if doc["resource"] != "https://hugo.localtest.me/fake/mcp?auth=oauth" {
			t.Errorf("GET %s resource = %v", p, doc["resource"])
		}
	}
}

func TestMuxMountsBrowserMCPDoubles(t *testing.T) {
	mux, err := newMux(filepath.Join("..", "..", "fixtures", "data"))
	if err != nil {
		t.Fatalf("newMux: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/fake/browser-mcp/devtools/json/list", nil)
	req.Host = "hugo.localtest.me"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /fake/browser-mcp/devtools/json/list status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var tabs []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &tabs); err != nil {
		t.Fatalf("invalid JSON from /fake/browser-mcp/devtools/json/list: %v", err)
	}
	if len(tabs) != 3 {
		t.Fatalf("tabs count = %d, want 3", len(tabs))
	}
}
