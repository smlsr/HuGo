package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/sink"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

func postRPC(t *testing.T, h http.Handler, target string, headers map[string]string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal RPC payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeRPC(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode JSON-RPC response: %v; body=%s", err, rec.Body.String())
	}
	return out
}

// AC-1: Given the fake MCP server, when a client lists tools, then four tools
// are returned and `echo` carries `readOnlyHint: true`. Also verifies MCP
// handshake, all four fixture tools (including >= 200 KB big_result), one
// resource, one prompt, and SSE response framing.
func TestAC1_HandshakeToolListAnnotationsToolsResourcesPrompts(t *testing.T) {
	h := NewHandler()

	// 1. Handshake: initialize + notifications/initialized + ping.
	initRec := postRPC(t, h, "/", nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"clientInfo":      map[string]any{"name": "test-client", "version": "1.0"},
		},
	})
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize status = %d, want 200; body=%s", initRec.Code, initRec.Body.String())
	}
	sessionID := initRec.Header().Get(headerSessionID)
	if sessionID == "" {
		t.Errorf("initialize response missing %s header", headerSessionID)
	}
	initResp := decodeRPC(t, initRec)
	initResult, ok := initResp["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize missing result object: %#v", initResp)
	}
	if initResult["protocolVersion"] != "2025-03-26" {
		t.Errorf("protocolVersion = %v, want 2025-03-26", initResult["protocolVersion"])
	}
	caps, _ := initResult["capabilities"].(map[string]any)
	for _, capKey := range []string{"tools", "resources", "prompts"} {
		if _, exists := caps[capKey]; !exists {
			t.Errorf("capabilities missing %q: %#v", capKey, caps)
		}
	}

	notifRec := postRPC(t, h, "/", map[string]string{headerSessionID: sessionID}, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})
	if notifRec.Code != http.StatusAccepted {
		t.Errorf("notifications/initialized status = %d, want 202", notifRec.Code)
	}

	pingRec := postRPC(t, h, "/", map[string]string{headerSessionID: sessionID}, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "ping",
	})
	if pingRec.Code != http.StatusOK {
		t.Fatalf("ping status = %d, want 200", pingRec.Code)
	}

	// 2. tools/list: four tools and explicit annotations.
	listRec := postRPC(t, h, "/", map[string]string{headerSessionID: sessionID}, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/list",
	})
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
	}
	var listPayload struct {
		Result struct {
			Tools []struct {
				Name        string          `json:"name"`
				InputSchema json.RawMessage `json:"inputSchema"`
				Annotations struct {
					ReadOnlyHint    bool `json:"readOnlyHint"`
					DestructiveHint bool `json:"destructiveHint"`
					OpenWorldHint   bool `json:"openWorldHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listPayload); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if got := len(listPayload.Result.Tools); got != 4 {
		t.Fatalf("tools/list count = %d, want 4", got)
	}

	byName := make(map[string]struct {
		readOnly    bool
		destructive bool
		openWorld   bool
	}, 4)
	for _, tool := range listPayload.Result.Tools {
		byName[tool.Name] = struct {
			readOnly    bool
			destructive bool
			openWorld   bool
		}{
			readOnly:    tool.Annotations.ReadOnlyHint,
			destructive: tool.Annotations.DestructiveHint,
			openWorld:   tool.Annotations.OpenWorldHint,
		}
	}

	echoAnn, ok := byName["echo"]
	if !ok {
		t.Fatalf("tools/list missing echo tool")
	}
	if !echoAnn.readOnly || echoAnn.destructive || echoAnn.openWorld {
		t.Errorf("echo annotations = %+v, want readOnly=true destructive=false openWorld=false", echoAnn)
	}
	createAnn, ok := byName["create_note"]
	if !ok {
		t.Fatalf("tools/list missing create_note tool")
	}
	if createAnn.readOnly || createAnn.openWorld {
		t.Errorf("create_note annotations = %+v, want readOnly=false openWorld=false", createAnn)
	}
	sendAnn, ok := byName["send_note"]
	if !ok {
		t.Fatalf("tools/list missing send_note tool")
	}
	if sendAnn.readOnly || !sendAnn.openWorld {
		t.Errorf("send_note annotations = %+v, want readOnly=false openWorld=true", sendAnn)
	}
	bigAnn, ok := byName["big_result"]
	if !ok {
		t.Fatalf("tools/list missing big_result tool")
	}
	if !bigAnn.readOnly {
		t.Errorf("big_result annotations = %+v, want readOnly=true", bigAnn)
	}

	// 3. Call each of the 4 tools.
	t.Run("call_echo", func(t *testing.T) {
		rec := postRPC(t, h, "/", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      10,
			"method":  "tools/call",
			"params":  map[string]any{"name": "echo", "arguments": map[string]any{"text": "hello-hugo"}},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("echo status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "hello-hugo") {
			t.Errorf("echo response did not echo input: %s", rec.Body.String())
		}
	})

	t.Run("call_create_note", func(t *testing.T) {
		rec := postRPC(t, h, "/", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      11,
			"method":  "tools/call",
			"params":  map[string]any{"name": "create_note", "arguments": map[string]any{"title": "Sprint", "body": "Ship INF-FAKES-MCP"}},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("create_note status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "note-1") {
			t.Errorf("create_note response missing note-1: %s", rec.Body.String())
		}
		if got := len(h.session.Notes()); got != 1 {
			t.Errorf("stored notes count = %d, want 1", got)
		}
	})

	t.Run("call_send_note", func(t *testing.T) {
		rec := postRPC(t, h, "/", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      12,
			"method":  "tools/call",
			"params":  map[string]any{"name": "send_note", "arguments": map[string]any{"to": "owner@acme.test", "subject": "Hi", "body": "Ping"}},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("send_note status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "sent-1") {
			t.Errorf("send_note response missing sent-1: %s", rec.Body.String())
		}
	})

	t.Run("call_big_result_at_least_200KB", func(t *testing.T) {
		rec := postRPC(t, h, "/", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      13,
			"method":  "tools/call",
			"params":  map[string]any{"name": "big_result", "arguments": map[string]any{}},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("big_result status = %d, want 200", rec.Code)
		}
		var out struct {
			Result struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode big_result: %v", err)
		}
		if len(out.Result.Content) != 1 {
			t.Fatalf("big_result content items = %d, want 1", len(out.Result.Content))
		}
		text := out.Result.Content[0].Text
		if len(text) < mcpfake.BigResultBytes {
			t.Errorf("big_result length = %d, want >= %d", len(text), mcpfake.BigResultBytes)
		}
		if !strings.HasPrefix(text, "HEAD:") || !strings.HasSuffix(text, ":TAIL") {
			t.Errorf("big_result missing HEAD:/:TAIL markers")
		}
	})

	// 4. Resource list + read.
	t.Run("resources_list_and_read", func(t *testing.T) {
		resList := postRPC(t, h, "/", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      20,
			"method":  "resources/list",
		})
		if resList.Code != http.StatusOK || !strings.Contains(resList.Body.String(), mcpfake.DefaultResourceURI) {
			t.Fatalf("resources/list failed: code=%d body=%s", resList.Code, resList.Body.String())
		}

		resRead := postRPC(t, h, "/", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      21,
			"method":  "resources/read",
			"params":  map[string]any{"uri": mcpfake.DefaultResourceURI},
		})
		if resRead.Code != http.StatusOK || !strings.Contains(resRead.Body.String(), "Welcome to the HUGO MCP fixture server.") {
			t.Fatalf("resources/read failed: code=%d body=%s", resRead.Code, resRead.Body.String())
		}
	})

	// 5. Prompt list + get.
	t.Run("prompts_list_and_get", func(t *testing.T) {
		pList := postRPC(t, h, "/", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      30,
			"method":  "prompts/list",
		})
		if pList.Code != http.StatusOK || !strings.Contains(pList.Body.String(), mcpfake.DefaultPromptName) {
			t.Fatalf("prompts/list failed: code=%d body=%s", pList.Code, pList.Body.String())
		}

		pGet := postRPC(t, h, "/", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      31,
			"method":  "prompts/get",
			"params":  map[string]any{"name": mcpfake.DefaultPromptName, "arguments": map[string]string{"topic": "release"}},
		})
		if pGet.Code != http.StatusOK || !strings.Contains(pGet.Body.String(), "release") {
			t.Fatalf("prompts/get failed: code=%d body=%s", pGet.Code, pGet.Body.String())
		}
	})

	// 6. SSE response framing when Accept: text/event-stream is requested.
	t.Run("sse_response_mode", func(t *testing.T) {
		sseRec := postRPC(t, h, "/", map[string]string{"Accept": "text/event-stream"}, map[string]any{
			"jsonrpc": "2.0",
			"id":      40,
			"method":  "ping",
		})
		if sseRec.Code != http.StatusOK {
			t.Fatalf("SSE ping status = %d, want 200", sseRec.Code)
		}
		if got := sseRec.Header().Get("Content-Type"); got != "text/event-stream" {
			t.Errorf("SSE Content-Type = %q, want text/event-stream", got)
		}
		if !strings.Contains(sseRec.Body.String(), "event: message\ndata: ") {
			t.Errorf("SSE body missing event: message framing: %s", sseRec.Body.String())
		}
	})
}

// AC-2: Given `?auth=bearer` without a token, when initialize is sent, then the
// status is 401 with a `WWW-Authenticate` header. Also covers `?auth=oauth`
// 401 + resource_metadata discovery and full OAuth 2.1 PKCE token/refresh/revoke flow.
func TestAC2_AuthBearerAndOAuthVariants(t *testing.T) {
	h := NewHandler()

	initPayload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	}

	t.Run("bearer_missing_token_returns_401_with_www_authenticate", func(t *testing.T) {
		rec := postRPC(t, h, "/?auth=bearer", nil, initPayload)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
		}
		www := rec.Header().Get("WWW-Authenticate")
		if !strings.HasPrefix(www, "Bearer ") || !strings.Contains(www, `realm="hugo-fake-mcp"`) {
			t.Errorf("WWW-Authenticate = %q, want Bearer realm=\"hugo-fake-mcp\"", www)
		}
	})

	t.Run("bearer_invalid_token_returns_401", func(t *testing.T) {
		for _, hdr := range []string{"Basic dXNlcjpwYXNz", "Bearer ", "Bearer invalid"} {
			rec := postRPC(t, h, "/?auth=bearer", map[string]string{"Authorization": hdr}, initPayload)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("Authorization %q: status = %d, want 401", hdr, rec.Code)
			}
			if www := rec.Header().Get("WWW-Authenticate"); !strings.Contains(www, `error="invalid_token"`) {
				t.Errorf("Authorization %q: WWW-Authenticate = %q, want error=\"invalid_token\"", hdr, www)
			}
		}
	})

	t.Run("bearer_valid_token_succeeds", func(t *testing.T) {
		rec := postRPC(t, h, "/?auth=bearer", map[string]string{"Authorization": "Bearer test-secret-token"}, initPayload)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("oauth_missing_token_returns_401_with_resource_metadata_and_pkce_flow", func(t *testing.T) {
		unauthRec := postRPC(t, h, "/?auth=oauth", nil, initPayload)
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("oauth unauth status = %d, want 401", unauthRec.Code)
		}
		www := unauthRec.Header().Get("WWW-Authenticate")
		if !strings.HasPrefix(www, "Bearer ") || !strings.Contains(www, `resource_metadata="`) {
			t.Fatalf("oauth WWW-Authenticate = %q, want Bearer with resource_metadata", www)
		}

		// 1. Protected resource metadata.
		prmReq := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil)
		prmRec := httptest.NewRecorder()
		h.ServeHTTP(prmRec, prmReq)
		if prmRec.Code != http.StatusOK || !strings.Contains(prmRec.Body.String(), `"authorization_servers"`) {
			t.Fatalf("protected-resource metadata failed: code=%d body=%s", prmRec.Code, prmRec.Body.String())
		}

		// 2. Authorization server metadata.
		asmReq := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil)
		asmRec := httptest.NewRecorder()
		h.ServeHTTP(asmRec, asmReq)
		if asmRec.Code != http.StatusOK || !strings.Contains(asmRec.Body.String(), `/oauth/token`) {
			t.Fatalf("authorization-server metadata failed: code=%d body=%s", asmRec.Code, asmRec.Body.String())
		}

		// 3. Dynamic client registration.
		regBody := `{"client_name":"hugo-test","redirect_uris":["http://127.0.0.1:43210/callback"]}`
		regReq := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(regBody))
		regReq.Header.Set("Content-Type", "application/json")
		regRec := httptest.NewRecorder()
		h.ServeHTTP(regRec, regReq)
		if regRec.Code != http.StatusCreated {
			t.Fatalf("oauth register status = %d, want 201; body=%s", regRec.Code, regRec.Body.String())
		}
		var regResp struct {
			ClientID string `json:"client_id"`
		}
		if err := json.Unmarshal(regRec.Body.Bytes(), &regResp); err != nil || regResp.ClientID == "" {
			t.Fatalf("decode client registration: err=%v body=%s", err, regRec.Body.String())
		}

		// 4. Authorize with PKCE S256.
		verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
		sum := sha256.Sum256([]byte(verifier))
		challenge := base64.RawURLEncoding.EncodeToString(sum[:])

		authQ := url.Values{
			"response_type":         {"code"},
			"client_id":             {regResp.ClientID},
			"redirect_uri":          {"http://127.0.0.1:43210/callback"},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
			"state":                 {"st-123"},
		}
		authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+authQ.Encode(), nil)
		authRec := httptest.NewRecorder()
		h.ServeHTTP(authRec, authReq)
		if authRec.Code != http.StatusFound {
			t.Fatalf("oauth authorize status = %d, want 302; body=%s", authRec.Code, authRec.Body.String())
		}
		loc, err := url.Parse(authRec.Header().Get("Location"))
		if err != nil {
			t.Fatalf("parse Location header: %v", err)
		}
		code := loc.Query().Get("code")
		if code == "" || loc.Query().Get("state") != "st-123" {
			t.Fatalf("unexpected authorize redirect: %s", loc.String())
		}

		// 5. Exchange code + verifier for access + refresh tokens.
		tokForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"client_id":     {regResp.ClientID},
			"redirect_uri":  {"http://127.0.0.1:43210/callback"},
			"code_verifier": {verifier},
		}
		tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
		tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		tokRec := httptest.NewRecorder()
		h.ServeHTTP(tokRec, tokReq)
		if tokRec.Code != http.StatusOK {
			t.Fatalf("oauth token exchange status = %d, want 200; body=%s", tokRec.Code, tokRec.Body.String())
		}
		var tokResp struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			TokenType    string `json:"token_type"`
		}
		if err := json.Unmarshal(tokRec.Body.Bytes(), &tokResp); err != nil || tokResp.AccessToken == "" || tokResp.RefreshToken == "" {
			t.Fatalf("decode token response: err=%v body=%s", err, tokRec.Body.String())
		}

		// 6. Use minted access token against /?auth=oauth.
		okRec := postRPC(t, h, "/?auth=oauth", map[string]string{"Authorization": "Bearer " + tokResp.AccessToken}, initPayload)
		if okRec.Code != http.StatusOK {
			t.Fatalf("oauth initialize with minted token status = %d, want 200; body=%s", okRec.Code, okRec.Body.String())
		}

		// 7. Refresh token rotation.
		refForm := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {tokResp.RefreshToken},
		}
		refReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
		refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		refRec := httptest.NewRecorder()
		h.ServeHTTP(refRec, refReq)
		if refRec.Code != http.StatusOK {
			t.Fatalf("oauth refresh status = %d, want 200; body=%s", refRec.Code, refRec.Body.String())
		}

		// 8. Revoke access token -> subsequent call returns 401.
		revForm := url.Values{"token": {tokResp.AccessToken}}
		revReq := httptest.NewRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(revForm.Encode()))
		revReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		revRec := httptest.NewRecorder()
		h.ServeHTTP(revRec, revReq)
		if revRec.Code != http.StatusOK {
			t.Fatalf("oauth revoke status = %d, want 200", revRec.Code)
		}
		revokedRec := postRPC(t, h, "/?auth=oauth", map[string]string{"Authorization": "Bearer " + tokResp.AccessToken}, initPayload)
		if revokedRec.Code != http.StatusUnauthorized {
			t.Fatalf("revoked token status = %d, want 401", revokedRec.Code)
		}
	})

	t.Run("standalone_httptest_server_follows_discovered_oauth_urls_at_root", func(t *testing.T) {
		srv := httptest.NewServer(NewHandler())
		defer srv.Close()

		client := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}

		// 1. Unauthenticated initialize -> 401 with resource_metadata rooted at srv.URL.
		initBytes, _ := json.Marshal(initPayload)
		resp, err := client.Post(srv.URL+"/?auth=oauth", "application/json", bytes.NewReader(initBytes))
		if err != nil {
			t.Fatalf("POST /?auth=oauth: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
		www := resp.Header.Get("WWW-Authenticate")
		const prefix = `resource_metadata="`
		idx := strings.Index(www, prefix)
		if idx < 0 {
			t.Fatalf("WWW-Authenticate missing resource_metadata: %q", www)
		}
		rest := www[idx+len(prefix):]
		end := strings.IndexByte(rest, '"')
		if end < 0 {
			t.Fatalf("malformed resource_metadata in %q", www)
		}
		metaURL := rest[:end]
		if metaURL != srv.URL+"/.well-known/oauth-protected-resource" {
			t.Fatalf("resource_metadata = %q, want %q", metaURL, srv.URL+"/.well-known/oauth-protected-resource")
		}

		// 2. Follow resource_metadata URL -> discover authorization server.
		prmResp, err := client.Get(metaURL)
		if err != nil {
			t.Fatalf("GET resource_metadata: %v", err)
		}
		defer prmResp.Body.Close()
		if prmResp.StatusCode != http.StatusOK {
			t.Fatalf("resource_metadata status = %d, want 200", prmResp.StatusCode)
		}
		var prm struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
		}
		if err := json.NewDecoder(prmResp.Body).Decode(&prm); err != nil {
			t.Fatalf("decode resource_metadata: %v", err)
		}
		if len(prm.AuthorizationServers) != 1 || prm.AuthorizationServers[0] != srv.URL {
			t.Fatalf("authorization_servers = %v, want [%s]", prm.AuthorizationServers, srv.URL)
		}
		if prm.Resource != srv.URL+"/?auth=oauth" {
			t.Fatalf("resource = %q, want %q", prm.Resource, srv.URL+"/?auth=oauth")
		}

		// 2b. Trailing-slash RFC 9728 path-inserted probe for root "/" endpoint.
		prmSlashResp, err := client.Get(srv.URL + "/.well-known/oauth-protected-resource/")
		if err != nil {
			t.Fatalf("GET /.well-known/oauth-protected-resource/: %v", err)
		}
		defer prmSlashResp.Body.Close()
		if prmSlashResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /.well-known/oauth-protected-resource/ status = %d, want 200", prmSlashResp.StatusCode)
		}
		var prmSlash struct {
			Resource string `json:"resource"`
		}
		if err := json.NewDecoder(prmSlashResp.Body).Decode(&prmSlash); err != nil {
			t.Fatalf("decode trailing-slash resource_metadata: %v", err)
		}
		if prmSlash.Resource != srv.URL+"/?auth=oauth" {
			t.Fatalf("trailing-slash resource = %q, want %q", prmSlash.Resource, srv.URL+"/?auth=oauth")
		}

		// 3. Follow both RFC 8414 and OIDC discovery endpoints on the discovered issuer.
		var asMeta struct {
			Issuer               string `json:"issuer"`
			AuthorizationURL     string `json:"authorization_endpoint"`
			TokenURL             string `json:"token_endpoint"`
			RegistrationEndpoint string `json:"registration_endpoint"`
		}
		for _, suffix := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
			r, err := client.Get(prm.AuthorizationServers[0] + suffix)
			if err != nil {
				t.Fatalf("GET %s: %v", suffix, err)
			}
			if r.StatusCode != http.StatusOK {
				r.Body.Close()
				t.Fatalf("GET %s status = %d, want 200", suffix, r.StatusCode)
			}
			if err := json.NewDecoder(r.Body).Decode(&asMeta); err != nil {
				r.Body.Close()
				t.Fatalf("decode %s: %v", suffix, err)
			}
			r.Body.Close()
		}
		if asMeta.Issuer != srv.URL || asMeta.TokenURL != srv.URL+"/oauth/token" {
			t.Fatalf("unexpected AS metadata: %+v", asMeta)
		}

		// 4. Register client, authorize with PKCE S256, exchange token using discovered URLs.
		regResp, err := client.Post(asMeta.RegistrationEndpoint, "application/json", strings.NewReader(`{"client_name":"standalone","redirect_uris":["http://127.0.0.1:43211/cb"]}`))
		if err != nil {
			t.Fatalf("POST registration: %v", err)
		}
		defer regResp.Body.Close()
		if regResp.StatusCode != http.StatusCreated {
			t.Fatalf("registration status = %d, want 201", regResp.StatusCode)
		}
		var reg struct {
			ClientID string `json:"client_id"`
		}
		if err := json.NewDecoder(regResp.Body).Decode(&reg); err != nil || reg.ClientID == "" {
			t.Fatalf("decode registration: err=%v id=%q", err, reg.ClientID)
		}

		verifier := "standalone-pkce-verifier-0123456789abcdef0123456789"
		sum := sha256.Sum256([]byte(verifier))
		challenge := base64.RawURLEncoding.EncodeToString(sum[:])

		authQ := url.Values{
			"response_type":         {"code"},
			"client_id":             {reg.ClientID},
			"redirect_uri":          {"http://127.0.0.1:43211/cb"},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
			"state":                 {"st-standalone"},
		}
		authResp, err := client.Get(asMeta.AuthorizationURL + "?" + authQ.Encode())
		if err != nil {
			t.Fatalf("GET authorize: %v", err)
		}
		authResp.Body.Close()
		if authResp.StatusCode != http.StatusFound {
			t.Fatalf("authorize status = %d, want 302", authResp.StatusCode)
		}
		loc, err := url.Parse(authResp.Header.Get("Location"))
		if err != nil {
			t.Fatalf("parse redirect: %v", err)
		}
		code := loc.Query().Get("code")
		if code == "" {
			t.Fatalf("redirect missing code: %s", loc.String())
		}

		tokForm := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"client_id":     {reg.ClientID},
			"redirect_uri":  {"http://127.0.0.1:43211/cb"},
			"code_verifier": {verifier},
		}
		tokResp, err := client.PostForm(asMeta.TokenURL, tokForm)
		if err != nil {
			t.Fatalf("POST token: %v", err)
		}
		defer tokResp.Body.Close()
		if tokResp.StatusCode != http.StatusOK {
			t.Fatalf("token status = %d, want 200", tokResp.StatusCode)
		}
		var tok struct {
			AccessToken string `json:"access_token"`
		}
		if err := json.NewDecoder(tokResp.Body).Decode(&tok); err != nil || tok.AccessToken == "" {
			t.Fatalf("decode token: err=%v", err)
		}

		// 5. Call discovered resource URL with the minted Bearer token.
		rpcReq, _ := http.NewRequest(http.MethodPost, prm.Resource, bytes.NewReader(initBytes))
		rpcReq.Header.Set("Content-Type", "application/json")
		rpcReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		rpcResp, err := client.Do(rpcReq)
		if err != nil {
			t.Fatalf("POST %s: %v", prm.Resource, err)
		}
		rpcResp.Body.Close()
		if rpcResp.StatusCode != http.StatusOK {
			t.Fatalf("authorized initialize status = %d, want 200", rpcResp.StatusCode)
		}
	})

	t.Run("mounted_prefix_supports_path_inserted_and_path_appended_discovery", func(t *testing.T) {
		mounted := NewHandlerWithConfig(Config{MountPrefix: "/fake/mcp"})

		for _, path := range []string{
			"/.well-known/oauth-authorization-server",
			"/.well-known/openid-configuration",
			"/.well-known/oauth-authorization-server/fake/mcp",
			"/.well-known/openid-configuration/fake/mcp",
			"/fake/mcp/.well-known/oauth-authorization-server",
			"/fake/mcp/.well-known/openid-configuration",
		} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Host = "hugo.localtest.me"
			req.Header.Set("X-Forwarded-Proto", "https")
			rec := httptest.NewRecorder()
			mounted.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200; body=%s", path, rec.Code, rec.Body.String())
			}
			var meta map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
				t.Fatalf("GET %s decode: %v", path, err)
			}
			if meta["issuer"] != "https://hugo.localtest.me/fake/mcp" {
				t.Errorf("GET %s issuer = %v, want https://hugo.localtest.me/fake/mcp", path, meta["issuer"])
			}
		}

		for _, path := range []string{
			"/.well-known/oauth-protected-resource",
			"/.well-known/oauth-protected-resource/fake/mcp",
			"/fake/mcp/.well-known/oauth-protected-resource",
		} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Host = "hugo.localtest.me"
			req.Header.Set("X-Forwarded-Proto", "https")
			rec := httptest.NewRecorder()
			mounted.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200; body=%s", path, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"https://hugo.localtest.me/fake/mcp"`) {
				t.Errorf("GET %s missing mounted authorization_servers: %s", path, rec.Body.String())
			}
		}
	})
}

// AC-3: Verify contract for webhook sink: POST /fake/sink/t1 -d x && GET /fake/sink/t1
// shows one recorded request, preserving method, headers, query, body, and timestamp.
func TestAC3_WebhookSinkRecordsAndReturnsRequests(t *testing.T) {
	sh := sink.NewHandler()

	postReq := httptest.NewRequest(http.MethodPost, "/t1?event=approval", strings.NewReader("x"))
	postReq.Header.Set("X-Hugo-Signature", "sha256=deadbeef")
	postReq.Header.Set("Content-Type", "text/plain")
	postRec := httptest.NewRecorder()
	sh.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST /t1 status = %d, want 200; body=%s", postRec.Code, postRec.Body.String())
	}

	getRec := httptest.NewRecorder()
	sh.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/t1", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /t1 status = %d, want 200; body=%s", getRec.Code, getRec.Body.String())
	}

	var bucket sink.BucketResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &bucket); err != nil {
		t.Fatalf("decode bucket response: %v", err)
	}
	if bucket.Name != "t1" || bucket.Count != 1 || len(bucket.Requests) != 1 {
		t.Fatalf("unexpected bucket response: %+v", bucket)
	}
	rec := bucket.Requests[0]
	if rec.Method != http.MethodPost || rec.Body != "x" || rec.Query != "event=approval" {
		t.Errorf("unexpected recorded request: %+v", rec)
	}
	if got := rec.Headers["X-Hugo-Signature"]; len(got) != 1 || got[0] != "sha256=deadbeef" {
		t.Errorf("X-Hugo-Signature header = %v, want [sha256=deadbeef]", got)
	}
	if rec.ReceivedAt == "" {
		t.Errorf("received_at should be populated")
	}

	// Clear bucket with DELETE /t1?clear=true.
	clrRec := httptest.NewRecorder()
	sh.ServeHTTP(clrRec, httptest.NewRequest(http.MethodDelete, "/t1?clear=true", nil))
	if clrRec.Code != http.StatusOK {
		t.Fatalf("DELETE /t1?clear=true status = %d, want 200", clrRec.Code)
	}
	afterClr := httptest.NewRecorder()
	sh.ServeHTTP(afterClr, httptest.NewRequest(http.MethodGet, "/t1", nil))
	var emptyBucket sink.BucketResponse
	if err := json.Unmarshal(afterClr.Body.Bytes(), &emptyBucket); err != nil {
		t.Fatalf("decode empty bucket: %v", err)
	}
	if emptyBucket.Count != 0 || len(emptyBucket.Requests) != 0 {
		t.Errorf("expected cleared bucket to have 0 requests, got %+v", emptyBucket)
	}
}

// AC-4: Concurrent MCP + sink access under -race and buildinfo version headers on every response.
func TestAC4_ConcurrentAccessAndBuildInfoHeaders(t *testing.T) {
	h := NewHandler()
	sh := sink.NewHandler()

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			rec := postRPC(t, h, "/", nil, map[string]any{
				"jsonrpc": "2.0",
				"id":      idx + 1,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "echo",
					"arguments": map[string]any{"text": fmt.Sprintf("msg-%d", idx)},
				},
			})
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent MCP echo %d status = %d", idx, rec.Code)
			}
			if rec.Header().Get(buildinfo.HeaderVersion) == "" || rec.Header().Get(buildinfo.HeaderCommit) == "" {
				t.Errorf("concurrent MCP echo %d missing version headers", idx)
			}
		}(i)

		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			sh.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/conc", strings.NewReader(fmt.Sprintf("item-%d", idx))))
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent sink POST %d status = %d", idx, rec.Code)
			}
			if rec.Header().Get(buildinfo.HeaderVersion) == "" || rec.Header().Get(buildinfo.HeaderCommit) == "" {
				t.Errorf("concurrent sink POST %d missing version headers", idx)
			}
		}(i)
	}
	wg.Wait()

	getRec := httptest.NewRecorder()
	sh.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/conc", nil))
	var bucket sink.BucketResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &bucket); err != nil {
		t.Fatalf("decode concurrent bucket: %v", err)
	}
	if bucket.Count != 20 {
		t.Errorf("concurrent sink count = %d, want 20", bucket.Count)
	}
}
