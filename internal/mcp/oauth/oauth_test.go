// Acceptance tests for MCP-OAUTH (OAuth 2.1 with RFC 9728/8414 discovery,
// RFC 7591 dynamic client registration + manual fallback, PKCE S256, loopback
// and cloud callbacks, cross-process single-flight refresh, single sign-in
// card on refresh failure, SSRF guard, and zero secret leaks).
package mcpoauth_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gen "github.com/hugo-ai/hugo/api/gen"
	mcpfakes "github.com/hugo-ai/hugo/cmd/hugo-fakes/mcp"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type recordingCardPoster struct {
	mu    sync.Mutex
	cards []mcpoauth.SignInCard
}

func (p *recordingCardPoster) PostSignInCard(_ context.Context, card mcpoauth.SignInCard) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cards = append(p.cards, card)
	return nil
}

func (p *recordingCardPoster) Cards() []mcpoauth.SignInCard {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]mcpoauth.SignInCard, len(p.cards))
	copy(out, p.cards)
	return out
}

func noRedirectClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func toolNames(tools []ports.MCPTool) []string {
	out := make([]string, len(tools))
	for i, tool := range tools {
		out[i] = tool.Name
	}
	slices.Sort(out)
	return out
}

// TestAC1_StartOAuthAndCallbackConnectsAndListsTools verifies AC-1:
// Given the OAuth fixture (?auth=oauth), when startMcpOAuth then the callback
// complete (both desktop loopback and cloud callback, plus manual client
// fallback), then the server connects and lists tools.
func TestAC1_StartOAuthAndCallbackConnectsAndListsTools(t *testing.T) {
	t.Parallel()

	fakeMCP := mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"})
	ts := httptest.NewServer(fakeMCP)
	defer ts.Close()

	serverURL := ts.URL + "/fake/mcp?auth=oauth"
	clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))

	t.Run("desktop_loopback_dynamic_registration_and_registry_connect", func(t *testing.T) {
		secrets := corefakes.NewMemorySecrets()
		ctx := ports.WithAccount(context.Background(), "acme")

		// Confirm unauthenticated connect fails with auth_required + resource_metadata.
		_, unauthErr := mcphttp.Connect(ctx, registry.ServerConfig{
			ID:        "srv-oauth-1",
			AccountID: "acme",
			Name:      "fixture_oauth",
			Transport: registry.TransportStreamableHTTP,
			URL:       serverURL,
			RunsOn:    registry.RunsOnHost,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		})
		te, ok := mcphttp.AsTransportError(unauthErr)
		if !ok || te.Class != mcphttp.ErrorClassAuthRequired || te.FixAction != mcphttp.FixActionSignIn || te.ResourceMetadata == "" {
			t.Fatalf("unauthenticated connect err = %v (te=%+v), want auth_required with sign_in + resource_metadata", unauthErr, te)
		}

		tokenMgr := mcpoauth.NewTokenManager(
			secrets,
			mcpoauth.WithTokenClock(clock),
			mcpoauth.WithLockDir(t.TempDir()),
			mcpoauth.WithTokenAllowPrivateEndpoints(true),
		)
		flowMgr := mcpoauth.NewFlowManager(
			tokenMgr,
			mcpoauth.WithFlowClock(clock),
			mcpoauth.WithAllowPrivateEndpoints(true),
		)
		defer func() { _ = flowMgr.Close() }()

		startRes, err := flowMgr.StartOAuth(ctx, mcpoauth.StartRequest{
			AccountID:  "acme",
			ServerID:   "srv-oauth-1",
			ServerName: "fixture_oauth",
			ServerURL:  serverURL,
			Placement:  registry.RunsOnHost,
		})
		if err != nil {
			t.Fatalf("StartOAuth: %v", err)
		}
		defer func() { _ = startRes.Close() }()

		if startRes.CallbackMode != mcpoauth.CallbackModeLoopback {
			t.Fatalf("CallbackMode = %q, want loopback", startRes.CallbackMode)
		}
		if !strings.HasPrefix(startRes.RedirectURI, "http://127.0.0.1:") || !strings.HasSuffix(startRes.RedirectURI, "/oauth/callback") {
			t.Fatalf("RedirectURI = %q, want http://127.0.0.1:<port>/oauth/callback", startRes.RedirectURI)
		}
		if !startRes.DynamicClient || startRes.ClientID == "" {
			t.Fatalf("expected dynamic client registration, got dynamic=%v client_id=%q", startRes.DynamicClient, startRes.ClientID)
		}

		authParsed, err := url.Parse(startRes.AuthorizationURL)
		if err != nil {
			t.Fatalf("parse AuthorizationURL: %v", err)
		}
		if authParsed.Query().Get("code_challenge_method") != "S256" || authParsed.Query().Get("code_challenge") == "" {
			t.Fatalf("AuthorizationURL missing PKCE S256: %s", startRes.AuthorizationURL)
		}
		if authParsed.Query().Get("state") != startRes.State {
			t.Fatalf("AuthorizationURL state mismatch")
		}

		// Simulate the user's browser following AuthorizationURL -> 302 -> desktop loopback server.
		waitDone := make(chan struct{})
		var cbRes *mcpoauth.CallbackResult
		var waitErr error
		go func() {
			defer close(waitDone)
			cbRes, waitErr = startRes.WaitCallback(ctx)
		}()

		browserResp, err := http.Get(startRes.AuthorizationURL)
		if err != nil {
			t.Fatalf("browser GET AuthorizationURL: %v", err)
		}
		_, _ = io.Copy(io.Discard, browserResp.Body)
		_ = browserResp.Body.Close()
		if browserResp.StatusCode != http.StatusOK {
			t.Fatalf("loopback callback HTTP status = %d, want 200", browserResp.StatusCode)
		}

		<-waitDone
		if waitErr != nil {
			t.Fatalf("WaitCallback: %v", waitErr)
		}
		wantRef, _ := mcpoauth.TokenSecretRef("acme", "srv-oauth-1")
		if cbRes.SecretRef != wantRef {
			t.Fatalf("SecretRef = %q, want %q", cbRes.SecretRef, wantRef)
		}

		// Connect via registry.Manager wired with TokenManager.NewDialer and list tools.
		mgr := registry.NewManager(registry.WithRequireExplicitGrants(false))
		if err := mgr.RegisterDialer(registry.TransportStreamableHTTP, tokenMgr.NewDialer()); err != nil {
			t.Fatalf("RegisterDialer: %v", err)
		}
		defer func() { _ = mgr.CloseAll(ctx) }()

		srvCfg := registry.ServerConfig{
			ID:        "srv-oauth-1",
			AccountID: "acme",
			Name:      "fixture_oauth",
			Transport: registry.TransportStreamableHTTP,
			URL:       serverURL,
			RunsOn:    registry.RunsOnHost,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		}
		sess, err := mgr.Connect(ctx, srvCfg)
		if err != nil {
			t.Fatalf("registry.Manager.Connect after OAuth: %v", err)
		}
		tools, err := sess.Tools(ctx)
		if err != nil {
			t.Fatalf("sess.Tools: %v", err)
		}
		wantTools := []string{"big_result", "create_note", "echo", "send_note"}
		if got := toolNames(tools); !slices.Equal(got, wantTools) {
			t.Fatalf("tools = %v, want %v", got, wantTools)
		}

		callRes, err := sess.Call(ctx, "echo", map[string]any{"text": "hello oauth"})
		if err != nil {
			t.Fatalf("sess.Call(echo): %v", err)
		}
		if len(callRes.Content) == 0 || !strings.Contains(callRes.Content[0].Text, "hello oauth") {
			t.Fatalf("unexpected echo result: %+v", callRes)
		}
	})

	t.Run("cloud_callback_single_use_and_tenant_bound_state", func(t *testing.T) {
		secrets := corefakes.NewMemorySecrets()
		ctx := ports.WithAccount(context.Background(), "acme")

		tokenMgr := mcpoauth.NewTokenManager(
			secrets,
			mcpoauth.WithTokenClock(clock),
			mcpoauth.WithTokenAllowPrivateEndpoints(true),
		)
		flowMgr := mcpoauth.NewFlowManager(
			tokenMgr,
			mcpoauth.WithFlowClock(clock),
			mcpoauth.WithCloudCallbackURL("https://api.hugo.example/v1/mcp/oauth/callback"),
			mcpoauth.WithAllowPrivateEndpoints(true),
		)
		defer func() { _ = flowMgr.Close() }()

		startRes, err := flowMgr.StartOAuth(ctx, mcpoauth.StartRequest{
			AccountID:  "acme",
			ServerID:   "srv-cloud-1",
			ServerName: "fixture_cloud",
			ServerURL:  serverURL,
			Placement:  registry.RunsOnGateway,
		})
		if err != nil {
			t.Fatalf("StartOAuth(cloud): %v", err)
		}
		if startRes.CallbackMode != mcpoauth.CallbackModeCloud {
			t.Fatalf("CallbackMode = %q, want cloud", startRes.CallbackMode)
		}
		if startRes.RedirectURI != "https://api.hugo.example/v1/mcp/oauth/callback" {
			t.Fatalf("RedirectURI = %q", startRes.RedirectURI)
		}

		// Follow /oauth/authorize without following the redirect to https://api.hugo.example.
		resp, err := noRedirectClient().Get(startRes.AuthorizationURL)
		if err != nil {
			t.Fatalf("GET authorize: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("authorize status = %d, want 302", resp.StatusCode)
		}
		loc, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			t.Fatalf("parse Location: %v", err)
		}
		code := loc.Query().Get("code")
		state := loc.Query().Get("state")

		// Cross-tenant callback attempt must fail WITHOUT consuming acme's pending state.
		otherCtx := ports.WithAccount(context.Background(), "globex")
		if _, err := flowMgr.HandleCallback(otherCtx, mcpoauth.CallbackRequest{State: state, Code: code}); !errors.Is(err, mcpoauth.ErrInvalidState) {
			t.Fatalf("cross-tenant callback err = %v, want ErrInvalidState", err)
		}

		// Legitimate tenant callback succeeds.
		if _, err := flowMgr.HandleCallback(ctx, mcpoauth.CallbackRequest{State: state, Code: code}); err != nil {
			t.Fatalf("HandleCallback: %v", err)
		}

		// Replaying the same state must fail (single-use).
		if _, err := flowMgr.HandleCallback(ctx, mcpoauth.CallbackRequest{State: state, Code: code}); !errors.Is(err, mcpoauth.ErrInvalidState) {
			t.Fatalf("replayed state err = %v, want ErrInvalidState", err)
		}

		// Connect and list tools with the stored token.
		sess, err := tokenMgr.Connect(ctx, registry.ServerConfig{
			ID:        "srv-cloud-1",
			AccountID: "acme",
			Name:      "fixture_cloud",
			Transport: registry.TransportStreamableHTTP,
			URL:       serverURL,
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		}, nil)
		if err != nil {
			t.Fatalf("tokenMgr.Connect: %v", err)
		}
		defer func() { _ = sess.Close() }()

		tools, err := sess.Tools(ctx)
		if err != nil {
			t.Fatalf("sess.Tools: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("got %d tools, want 4", len(tools))
		}
	})

	t.Run("manual_client_fallback_when_registration_unavailable", func(t *testing.T) {
		var sawBasicAuth atomic.Bool
		var manualTS *httptest.Server
		manualTS = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/oauth-protected-resource":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"resource":              manualTS.URL + "/mcp",
					"authorization_servers": []string{manualTS.URL},
				})
			case "/.well-known/oauth-authorization-server":
				// Intentionally omit registration_endpoint to force manual client fallback.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer":                                manualTS.URL,
					"authorization_endpoint":                manualTS.URL + "/authorize",
					"token_endpoint":                        manualTS.URL + "/token",
					"code_challenge_methods_supported":      []string{"S256"},
					"token_endpoint_auth_methods_supported": []string{"client_secret_basic"},
				})
			case "/token":
				auth := r.Header.Get("Authorization")
				want := "Basic " + base64.StdEncoding.EncodeToString([]byte("manual-client-id:manual-secret-xyz"))
				if auth != want {
					http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
					return
				}
				sawBasicAuth.Store(true)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "manual-at-123",
					"token_type":    "Bearer",
					"expires_in":    3600,
					"refresh_token": "manual-rt-123",
				})
			default:
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+manualTS.URL+`/.well-known/oauth-protected-resource"`)
				w.WriteHeader(http.StatusUnauthorized)
			}
		}))
		defer manualTS.Close()

		secrets := corefakes.NewMemorySecrets(map[string]string{
			"keychain:mcp/manual/client_secret": "manual-secret-xyz",
		})
		ctx := ports.WithAccount(context.Background(), "acme")
		tokenMgr := mcpoauth.NewTokenManager(secrets, mcpoauth.WithTokenClock(clock), mcpoauth.WithTokenAllowPrivateEndpoints(true))
		flowMgr := mcpoauth.NewFlowManager(tokenMgr, mcpoauth.WithFlowClock(clock), mcpoauth.WithAllowPrivateEndpoints(true))
		defer func() { _ = flowMgr.Close() }()

		// Without manual client, must return ErrManualClientRequired.
		if _, err := flowMgr.StartOAuth(ctx, mcpoauth.StartRequest{
			AccountID: "acme",
			ServerID:  "srv-manual",
			ServerURL: manualTS.URL + "/mcp",
			Placement: registry.RunsOnGateway,
		}); !errors.Is(err, mcpoauth.ErrManualClientRequired) {
			t.Fatalf("without manual client err = %v, want ErrManualClientRequired", err)
		}

		// With ManualClient + ClientSecretRef resolved from ports.Secrets, flow succeeds.
		startRes, err := flowMgr.StartOAuth(ctx, mcpoauth.StartRequest{
			AccountID: "acme",
			ServerID:  "srv-manual",
			ServerURL: manualTS.URL + "/mcp",
			Placement: registry.RunsOnGateway,
			ManualClient: &mcpoauth.ManualClient{
				ClientID:                "manual-client-id",
				ClientSecretRef:         "keychain:mcp/manual/client_secret",
				TokenEndpointAuthMethod: "client_secret_basic",
			},
		})
		if err != nil {
			t.Fatalf("StartOAuth(manual): %v", err)
		}
		if startRes.DynamicClient || startRes.ClientID != "manual-client-id" {
			t.Fatalf("unexpected manual client result: dynamic=%v client_id=%q", startRes.DynamicClient, startRes.ClientID)
		}
		if _, err := flowMgr.HandleCallback(ctx, mcpoauth.CallbackRequest{
			AccountID: "acme",
			State:     startRes.State,
			Code:      "manual-auth-code",
		}); err != nil {
			t.Fatalf("HandleCallback(manual): %v", err)
		}
		if !sawBasicAuth.Load() {
			t.Fatalf("expected client_secret_basic Authorization header at token endpoint")
		}
	})
}

// TestAC2_ConcurrentExpiredTokenSingleFlightRefresh verifies AC-2:
// Given two (or more) concurrent calls with an expired token, when both run
// (both in-process goroutines and simulated multi-process TokenManagers sharing
// LockDir + ports.Secrets), then exactly one refresh request is made.
func TestAC2_ConcurrentExpiredTokenSingleFlightRefresh(t *testing.T) {
	t.Parallel()

	fakeMCP := mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"})
	var refreshCalls atomic.Int32
	refreshEntered := make(chan struct{}, 16)
	releaseRefresh := make(chan struct{})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/oauth/token") {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if vals, err := url.ParseQuery(string(raw)); err == nil && vals.Get("grant_type") == "refresh_token" {
				refreshCalls.Add(1)
				select {
				case refreshEntered <- struct{}{}:
				default:
				}
				<-releaseRefresh
			}
		}
		fakeMCP.ServeHTTP(w, r)
	}))
	defer ts.Close()

	serverURL := ts.URL + "/fake/mcp?auth=oauth"
	clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	secrets := corefakes.NewMemorySecrets()
	lockDir := t.TempDir()
	ctx := ports.WithAccount(context.Background(), "acme")

	tokenMgr := mcpoauth.NewTokenManager(
		secrets,
		mcpoauth.WithTokenClock(clock),
		mcpoauth.WithLockDir(lockDir),
		mcpoauth.WithTokenAllowPrivateEndpoints(true),
	)
	flowMgr := mcpoauth.NewFlowManager(
		tokenMgr,
		mcpoauth.WithFlowClock(clock),
		mcpoauth.WithAllowPrivateEndpoints(true),
	)
	defer func() { _ = flowMgr.Close() }()

	// Complete initial OAuth sign-in against the fixture.
	startRes, err := flowMgr.StartOAuth(ctx, mcpoauth.StartRequest{
		AccountID: "acme",
		ServerID:  "srv-race",
		ServerURL: serverURL,
		Placement: registry.RunsOnGateway,
	})
	if err != nil {
		t.Fatalf("StartOAuth: %v", err)
	}
	authResp, err := noRedirectClient().Get(startRes.AuthorizationURL)
	if err != nil {
		t.Fatalf("GET authorize: %v", err)
	}
	_ = authResp.Body.Close()
	loc, _ := url.Parse(authResp.Header.Get("Location"))
	if _, err := flowMgr.HandleCallback(ctx, mcpoauth.CallbackRequest{
		AccountID: "acme",
		State:     loc.Query().Get("state"),
		Code:      loc.Query().Get("code"),
	}); err != nil {
		t.Fatalf("HandleCallback: %v", err)
	}

	initialTok, err := tokenMgr.LoadToken(ctx, mcpoauth.TokenRequest{AccountID: "acme", ServerID: "srv-race"})
	if err != nil {
		t.Fatalf("LoadToken: %v", err)
	}

	// Open a live session, then advance the fake clock past ExpiresAt so the token is expired.
	sess, err := tokenMgr.Connect(ctx, registry.ServerConfig{
		ID:        "srv-race",
		AccountID: "acme",
		Name:      "fixture_race",
		Transport: registry.TransportStreamableHTTP,
		URL:       serverURL,
		RunsOn:    registry.RunsOnGateway,
		Scope:     registry.ScopeAccount,
		Enabled:   true,
	}, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = sess.Close() }()

	clock.Advance(2 * time.Hour)

	// Launch two concurrent in-process session calls + two concurrent cross-process
	// TokenManager instances sharing the same LockDir and ports.Secrets store.
	tokenMgrProc2 := mcpoauth.NewTokenManager(
		secrets,
		mcpoauth.WithTokenClock(clock),
		mcpoauth.WithLockDir(lockDir),
		mcpoauth.WithTokenAllowPrivateEndpoints(true),
	)

	const callers = 4
	var wg sync.WaitGroup
	errs := make([]error, callers)
	tokens := make([]string, callers)

	// Two concurrent MCP session calls on Process 1.
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tools, callErr := sess.Tools(ctx)
			if callErr != nil {
				errs[idx] = callErr
				return
			}
			if len(tools) != 4 {
				errs[idx] = errors.New("unexpected tool count after refresh")
			}
		}(i)
	}
	// Two concurrent EnsureValidToken calls on separate TokenManager instances (cross-process lock).
	for i := 2; i < callers; i++ {
		mgr := tokenMgr
		if i == 3 {
			mgr = tokenMgrProc2
		}
		wg.Add(1)
		go func(idx int, m *mcpoauth.TokenManager) {
			defer wg.Done()
			tok, tokErr := m.EnsureValidToken(ctx, mcpoauth.TokenRequest{AccountID: "acme", ServerID: "srv-race"})
			if tokErr != nil {
				errs[idx] = tokErr
				return
			}
			tokens[idx] = tok.AccessToken
		}(i, mgr)
	}

	// Wait until the single winning refresh request reaches the token endpoint,
	// give other goroutines a brief moment to contend on the singleflight + flock,
	// then release the refresh response.
	select {
	case <-refreshEntered:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for refresh request")
	}
	time.Sleep(40 * time.Millisecond)
	close(releaseRefresh)

	wg.Wait()
	for i, callErr := range errs {
		if callErr != nil {
			t.Fatalf("caller %d failed: %v", i, callErr)
		}
	}

	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("refresh request count = %d, want exactly 1", got)
	}
	if tokens[2] == "" || tokens[2] != tokens[3] || tokens[2] == initialTok.AccessToken {
		t.Fatalf("expected rotated identical access token across callers: initial=%q got=%q/%q", initialTok.AccessToken, tokens[2], tokens[3])
	}

	// Verify server-side 401 on a non-expired access token triggers transparent
	// single-flight ForceRefresh + reconnect + retry on Session.Tools.
	afterFirstRefresh, err := tokenMgr.LoadToken(ctx, mcpoauth.TokenRequest{AccountID: "acme", ServerID: "srv-race"})
	if err != nil {
		t.Fatalf("LoadToken after refresh: %v", err)
	}
	// Revoke ONLY the current access token on the server (refresh token remains valid).
	revResp, err := http.PostForm(ts.URL+"/fake/mcp/oauth/revoke", url.Values{"token": {afterFirstRefresh.AccessToken}})
	if err != nil {
		t.Fatalf("POST /oauth/revoke access token: %v", err)
	}
	_ = revResp.Body.Close()

	tools, err := sess.Tools(ctx)
	if err != nil {
		t.Fatalf("sess.Tools after access-token 401 refresh: %v", err)
	}
	if len(tools) != 4 {
		t.Fatalf("got %d tools after 401 refresh, want 4", len(tools))
	}
	if got := refreshCalls.Load(); got != 2 {
		t.Fatalf("refresh request count after 401 force-refresh = %d, want 2", got)
	}
}

// TestAC3_RevokedTokenSignInCardSSRFAndSecretHygiene verifies AC-3 & NFR-1:
// revoked token fails cleanly and emits exactly one SignInCard (and one bus
// event) across retries and processes; SSRF guard blocks private/link-local/
// HTTP/redirect targets by default; zero tokens, client_secret, PKCE verifiers,
// or emails leak into errors, logs, or cards.
func TestAC3_RevokedTokenSignInCardSSRFAndSecretHygiene(t *testing.T) {
	t.Parallel()

	t.Run("revoked_token_posts_exactly_one_sign_in_card", func(t *testing.T) {
		fakeMCP := mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"})
		ts := httptest.NewServer(fakeMCP)
		defer ts.Close()

		serverURL := ts.URL + "/fake/mcp?auth=oauth"
		clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
		secrets := corefakes.NewMemorySecrets()
		bus := corefakes.NewMemoryBus(clock)
		poster := &recordingCardPoster{}
		lockDir := t.TempDir()
		ctx := ports.WithAccount(context.Background(), "acme")

		tokenMgr := mcpoauth.NewTokenManager(
			secrets,
			mcpoauth.WithTokenClock(clock),
			mcpoauth.WithLockDir(lockDir),
			mcpoauth.WithSignInCardPoster(poster),
			mcpoauth.WithTokenBus(bus),
			mcpoauth.WithTokenAllowPrivateEndpoints(true),
		)
		flowMgr := mcpoauth.NewFlowManager(
			tokenMgr,
			mcpoauth.WithFlowClock(clock),
			mcpoauth.WithAllowPrivateEndpoints(true),
		)
		defer func() { _ = flowMgr.Close() }()

		// Complete OAuth sign-in.
		startRes, err := flowMgr.StartOAuth(ctx, mcpoauth.StartRequest{
			AccountID:  "acme",
			ServerID:   "srv-revoked",
			ServerName: "fixture_revoked",
			ServerURL:  serverURL,
			Placement:  registry.RunsOnHost,
		})
		if err != nil {
			t.Fatalf("StartOAuth: %v", err)
		}
		defer func() { _ = startRes.Close() }()

		authResp, err := noRedirectClient().Get(startRes.AuthorizationURL)
		if err != nil {
			t.Fatalf("GET authorize: %v", err)
		}
		_ = authResp.Body.Close()
		loc, _ := url.Parse(authResp.Header.Get("Location"))
		if _, err := flowMgr.HandleCallback(ctx, mcpoauth.CallbackRequest{
			AccountID: "acme",
			State:     loc.Query().Get("state"),
			Code:      loc.Query().Get("code"),
		}); err != nil {
			t.Fatalf("HandleCallback: %v", err)
		}

		stored, err := tokenMgr.LoadToken(ctx, mcpoauth.TokenRequest{AccountID: "acme", ServerID: "srv-revoked"})
		if err != nil {
			t.Fatalf("LoadToken: %v", err)
		}

		// Revoke both access and refresh tokens on the fixture server directly (simulating server-side revocation).
		for _, tok := range []string{stored.AccessToken, stored.RefreshToken} {
			resp, err := http.PostForm(ts.URL+"/fake/mcp/oauth/revoke", url.Values{"token": {tok}})
			if err != nil {
				t.Fatalf("POST /oauth/revoke: %v", err)
			}
			_ = resp.Body.Close()
		}

		// Advance clock past expiry and call EnsureValidToken repeatedly (including from a second manager instance).
		clock.Advance(2 * time.Hour)
		req := mcpoauth.TokenRequest{
			AccountID:  "acme",
			ServerID:   "srv-revoked",
			ServerName: "fixture_revoked",
			Placement:  registry.RunsOnHost,
		}
		for i := 0; i < 3; i++ {
			_, err := tokenMgr.EnsureValidToken(ctx, req)
			if !errors.Is(err, mcpoauth.ErrTokenRevoked) {
				t.Fatalf("attempt %d err = %v, want ErrTokenRevoked", i, err)
			}
		}

		// Second TokenManager instance (simulating another process) must also NOT emit a second card.
		tokenMgr2 := mcpoauth.NewTokenManager(
			secrets,
			mcpoauth.WithTokenClock(clock),
			mcpoauth.WithLockDir(lockDir),
			mcpoauth.WithSignInCardPoster(poster),
			mcpoauth.WithTokenBus(bus),
			mcpoauth.WithTokenAllowPrivateEndpoints(true),
		)
		if _, err := tokenMgr2.EnsureValidToken(ctx, req); !errors.Is(err, mcpoauth.ErrTokenRevoked) {
			t.Fatalf("proc2 err = %v, want ErrTokenRevoked", err)
		}

		cards := poster.Cards()
		if len(cards) != 1 {
			t.Fatalf("SignInCard count = %d, want exactly 1 (cards=%+v)", len(cards), cards)
		}
		if cards[0].Action != mcphttp.FixActionSignIn || cards[0].State != "auth_expired" || cards[0].ServerID != "srv-revoked" {
			t.Fatalf("unexpected SignInCard: %+v", cards[0])
		}

		msgs := bus.Published(mcpoauth.EventTopicMCPReconnectNeeded)
		if len(msgs) != 1 {
			t.Fatalf("bus mcp.reconnect.needed count = %d, want 1", len(msgs))
		}
		var env gen.EventEnvelope
		if err := json.Unmarshal(msgs[0].Payload, &env); err != nil {
			t.Fatalf("unmarshal EventEnvelope: %v", err)
		}
		if env.AccountID != "acme" || env.Type != mcpoauth.EventTopicMCPReconnectNeeded {
			t.Fatalf("unexpected EventEnvelope: %+v", env)
		}

		// Stored record must have zeroed out secret fields and marked Revoked=true.
		after, err := tokenMgr.LoadToken(ctx, req)
		if err != nil {
			t.Fatalf("LoadToken after revocation: %v", err)
		}
		if !after.Revoked || after.AccessToken != "" || after.RefreshToken != "" {
			t.Fatalf("expected revoked cleared tombstone, got %+v", after)
		}

		// Re-authenticating resets the sign-in card latch; explicit Revoke clears secrets and calls /oauth/revoke.
		startRes2, err := flowMgr.StartOAuth(ctx, mcpoauth.StartRequest{
			AccountID:  "acme",
			ServerID:   "srv-revoked",
			ServerName: "fixture_revoked",
			ServerURL:  serverURL,
			Placement:  registry.RunsOnGateway,
		})
		if err != nil {
			t.Fatalf("StartOAuth(re-auth): %v", err)
		}
		authResp2, err := noRedirectClient().Get(startRes2.AuthorizationURL)
		if err != nil {
			t.Fatalf("GET authorize(re-auth): %v", err)
		}
		_ = authResp2.Body.Close()
		loc2, _ := url.Parse(authResp2.Header.Get("Location"))
		if _, err := flowMgr.HandleCallback(ctx, mcpoauth.CallbackRequest{
			AccountID: "acme",
			State:     loc2.Query().Get("state"),
			Code:      loc2.Query().Get("code"),
		}); err != nil {
			t.Fatalf("HandleCallback(re-auth): %v", err)
		}
		if err := tokenMgr.Revoke(ctx, req); err != nil {
			t.Fatalf("TokenManager.Revoke: %v", err)
		}
		if _, err := tokenMgr.EnsureValidToken(ctx, req); !errors.Is(err, mcpoauth.ErrTokenRevoked) {
			t.Fatalf("EnsureValidToken after Revoke err = %v, want ErrTokenRevoked", err)
		}
		if got := len(poster.Cards()); got != 2 {
			t.Fatalf("SignInCard count after re-auth + new revocation = %d, want 2", got)
		}
	})

	t.Run("ssrf_guard_and_redirect_blocking_by_default", func(t *testing.T) {
		secrets := corefakes.NewMemorySecrets()
		tokenMgr := mcpoauth.NewTokenManager(secrets) // allowPrivate defaults to false
		flowMgr := mcpoauth.NewFlowManager(tokenMgr)  // allowPrivate defaults to false
		ctx := ports.WithAccount(context.Background(), "acme")

		blockedURLs := []string{
			"http://example.com/mcp",
			"https://127.0.0.1/mcp",
			"https://169.254.169.254/latest/meta-data",
			"https://10.0.0.1/mcp",
			"https://172.16.0.5/mcp",
			"https://192.168.1.10/mcp",
			"https://100.64.0.1/mcp",
			"https://[::1]/mcp",
			"https://[::ffff:169.254.169.254]/mcp",
			"https://localhost/mcp",
			"https://metadata.google.internal/computeMetadata/v1",
			"file:///etc/passwd",
		}
		for _, bad := range blockedURLs {
			_, err := flowMgr.Discover(ctx, bad, "")
			if !errors.Is(err, mcpoauth.ErrSSRFBlocked) {
				t.Errorf("Discover(%q) err = %v, want ErrSSRFBlocked", bad, err)
			}
		}

		// Embedded credentials in URL are rejected.
		if _, err := flowMgr.Discover(ctx, "https://user:secret@example.com/mcp", ""); !errors.Is(err, ports.ErrInvalidInput) {
			t.Errorf("Discover with userinfo err = %v, want ErrInvalidInput", err)
		}

		// Redirects on POST token/register endpoints are refused even when AllowPrivateEndpoints=true.
		redirTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/oauth-protected-resource":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"resource":              "http://redir/mcp",
					"authorization_servers": []string{"http://" + r.Host},
				})
			case "/.well-known/oauth-authorization-server":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer":                           "http://" + r.Host,
					"authorization_endpoint":           "http://" + r.Host + "/authorize",
					"token_endpoint":                   "http://" + r.Host + "/token",
					"registration_endpoint":            "http://" + r.Host + "/register",
					"code_challenge_methods_supported": []string{"S256"},
				})
			case "/register":
				http.Redirect(w, r, "http://"+r.Host+"/evil", http.StatusFound)
			default:
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="http://`+r.Host+`/.well-known/oauth-protected-resource"`)
				w.WriteHeader(http.StatusUnauthorized)
			}
		}))
		defer redirTS.Close()

		privFlow := mcpoauth.NewFlowManager(
			mcpoauth.NewTokenManager(secrets, mcpoauth.WithTokenAllowPrivateEndpoints(true)),
			mcpoauth.WithAllowPrivateEndpoints(true),
		)
		defer func() { _ = privFlow.Close() }()

		_, err := privFlow.StartOAuth(ctx, mcpoauth.StartRequest{
			AccountID: "acme",
			ServerID:  "srv-redir",
			ServerURL: redirTS.URL + "/mcp",
			Placement: registry.RunsOnGateway,
		})
		if !errors.Is(err, mcpoauth.ErrRedirectBlocked) {
			t.Fatalf("redirect on POST /register err = %v, want ErrRedirectBlocked", err)
		}

		// Issuer mismatch and expired state are rejected cleanly.
		mismatchTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/oauth-protected-resource":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"resource":              "http://" + r.Host + "/mcp",
					"authorization_servers": []string{"http://" + r.Host},
				})
			case "/.well-known/oauth-authorization-server":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer":                           "http://evil.issuer.example",
					"authorization_endpoint":           "http://" + r.Host + "/authorize",
					"token_endpoint":                   "http://" + r.Host + "/token",
					"code_challenge_methods_supported": []string{"S256"},
				})
			default:
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="http://`+r.Host+`/.well-known/oauth-protected-resource"`)
				w.WriteHeader(http.StatusUnauthorized)
			}
		}))
		defer mismatchTS.Close()

		if _, err := privFlow.Discover(ctx, mismatchTS.URL+"/mcp", ""); !errors.Is(err, mcpoauth.ErrDiscoveryFailed) {
			t.Fatalf("issuer mismatch err = %v, want ErrDiscoveryFailed", err)
		}

		// Expired state test.
		expClock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		fakeMCP := mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"})
		expTS := httptest.NewServer(fakeMCP)
		defer expTS.Close()
		expFlow := mcpoauth.NewFlowManager(
			mcpoauth.NewTokenManager(secrets, mcpoauth.WithTokenClock(expClock), mcpoauth.WithTokenAllowPrivateEndpoints(true)),
			mcpoauth.WithFlowClock(expClock),
			mcpoauth.WithStateTTL(2*time.Minute),
			mcpoauth.WithAllowPrivateEndpoints(true),
		)
		defer func() { _ = expFlow.Close() }()
		sr, err := expFlow.StartOAuth(ctx, mcpoauth.StartRequest{
			AccountID: "acme",
			ServerID:  "srv-exp",
			ServerURL: expTS.URL + "/fake/mcp?auth=oauth",
			Placement: registry.RunsOnGateway,
		})
		if err != nil {
			t.Fatalf("StartOAuth(exp): %v", err)
		}
		expClock.Advance(3 * time.Minute)
		if _, err := expFlow.HandleCallback(ctx, mcpoauth.CallbackRequest{
			AccountID: "acme",
			State:     sr.State,
			Code:      "late-code",
		}); !errors.Is(err, mcpoauth.ErrStateExpired) {
			t.Fatalf("expired state err = %v, want ErrStateExpired", err)
		}
	})

	t.Run("zero_secret_and_email_leaks_in_errors_and_logs", func(t *testing.T) {
		const (
			secretAccess  = "oauth-at-supersecret-99999"
			secretRefresh = "oauth-rt-supersecret-88888"
			secretClient  = "client-secret-supersecret-77777"
			leakedEmail   = "owner@acme.test"
		)

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugod-test", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		// Token endpoint intentionally echoes back sensitive strings in its error body.
		echoErrTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":             "invalid_grant",
				"error_description": "rejected refresh_token=" + secretRefresh + " client_secret=" + secretClient + " access_token=" + secretAccess + " for " + leakedEmail,
			})
		}))
		defer echoErrTS.Close()

		secrets := corefakes.NewMemorySecrets()
		clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
		poster := &recordingCardPoster{}
		ctx := ports.WithAccount(context.Background(), "acme")

		tokenMgr := mcpoauth.NewTokenManager(
			secrets,
			mcpoauth.WithTokenClock(clock),
			mcpoauth.WithTokenLogger(logger),
			mcpoauth.WithSignInCardPoster(poster),
			mcpoauth.WithTokenAllowPrivateEndpoints(true),
		)

		tok := mcpoauth.StoredToken{
			AccessToken:             secretAccess,
			TokenType:               "Bearer",
			RefreshToken:            secretRefresh,
			ExpiresAt:               clock.Now().Add(-time.Minute),
			ClientID:                "cid-hygiene",
			ClientSecret:            secretClient,
			TokenEndpointAuthMethod: "client_secret_post",
			TokenEndpoint:           echoErrTS.URL + "/token",
		}
		if err := tokenMgr.SaveToken(ctx, mcpoauth.TokenRequest{AccountID: "acme", ServerID: "srv-hygiene"}, tok); err != nil {
			t.Fatalf("SaveToken: %v", err)
		}

		// Formatting StoredToken or logging it must never leak secret values.
		formatted := tok.String()
		logger.InfoContext(ctx, "inspect_token", "token_meta", tok)

		_, err := tokenMgr.EnsureValidToken(ctx, mcpoauth.TokenRequest{
			AccountID:  "acme",
			ServerID:   "srv-hygiene",
			ServerName: "hygiene_srv",
		})
		if !errors.Is(err, mcpoauth.ErrTokenRevoked) {
			t.Fatalf("EnsureValidToken err = %v, want ErrTokenRevoked", err)
		}

		errText := err.Error()
		logText := logBuf.String()
		cardsJSON, _ := json.Marshal(poster.Cards())
		combined := formatted + "\n" + errText + "\n" + logText + "\n" + string(cardsJSON)

		for _, forbidden := range []string{secretAccess, secretRefresh, secretClient, leakedEmail} {
			if strings.Contains(combined, forbidden) {
				t.Fatalf("secret/email %q leaked in output:\n%s", forbidden, combined)
			}
		}
		if !strings.Contains(logText, mcpoauth.LogEvent) {
			t.Fatalf("expected structured log event %q in logs:\n%s", mcpoauth.LogEvent, logText)
		}
	})
}
