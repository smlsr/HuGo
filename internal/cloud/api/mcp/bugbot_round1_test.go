package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	apimcp "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/store/bots"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

type failingCommands struct {
	err error
}

func (f failingCommands) Enqueue(context.Context, string, string, json.RawMessage) (ports.Command, error) {
	return ports.Command{}, f.err
}
func (f failingCommands) Drain(context.Context, string, int) ([]ports.Command, error) {
	return nil, nil
}
func (f failingCommands) Ack(context.Context, string, int64, ports.CommandResult) error {
	return nil
}

type failingAudit struct {
	err error
}

func (f failingAudit) Record(context.Context, apimcp.AuditEntry) error { return f.err }

type failingPolicyStore struct {
	apimcp.IntegrationDomainPolicyStore
	lookupErr error
}

func (f failingPolicyStore) LookupByDomain(context.Context, string, string) (prodcap.IntegrationDomainPolicy, error) {
	return prodcap.IntegrationDomainPolicy{}, f.lookupErr
}

type countingDetector struct {
	name  string
	calls atomic.Int32
}

func (d *countingDetector) Name() string { return d.name }
func (d *countingDetector) Detect(_ context.Context, domain string) ([]portprodcap.DiscoveredCandidate, error) {
	d.calls.Add(1)
	return []portprodcap.DiscoveredCandidate{{
		Domain:         domain,
		EndpointURL:    "https://mcp." + domain + "/mcp",
		Protocol:       portprodcap.ProtocolWellKnownMCP,
		Transport:      portprodcap.TransportStreamableHTTP,
		AuthMethod:     portprodcap.AuthMethodOAuth21,
		VendorName:     "Probe",
		OriginVerified: true,
		TrustTier:      "community",
	}}, nil
}

type failingToolsSession struct{}

func (failingToolsSession) Tools(context.Context) ([]ports.MCPTool, error) {
	return nil, errors.New("upstream tools/list failed")
}
func (failingToolsSession) Call(context.Context, string, map[string]any) (*ports.MCPToolResult, error) {
	return nil, errors.New("not implemented")
}
func (failingToolsSession) Resources(context.Context) ([]ports.MCPResource, error) { return nil, nil }
func (failingToolsSession) ReadResource(context.Context, string) ([]ports.MCPResourceContents, error) {
	return nil, nil
}
func (failingToolsSession) Prompts(context.Context) ([]ports.MCPPrompt, error) { return nil, nil }
func (failingToolsSession) Close() error                                       { return nil }

// TestBugbotR1_01_FailClosedCasbinAndLocalModeTunnelGuard verifies Finding #1:
//   - Direct handler invocation without outer middleware fails closed (503 when
//     enforcer nil, 401 when principal missing, 403 + refusal audit on deny,
//     404 + refusal audit on cross-tenant mismatch) across all 16 protected ops.
//   - WireApp lazily resolves app.Enforcer even when registered after WireApp.
//   - WrapLocalServer trusts X-Hugo-* ONLY over verified TransportTunnel, ignores
//     spoofed headers on loopback, allows verified IsOwner, and requires Casbin
//     on non-owner loopback callers.
func TestBugbotR1_01_FailClosedCasbinAndLocalModeTunnelGuard(t *testing.T) {
	st := setupTestStack(t)

	// 1. Direct handler with Enforcer: nil fails closed with 503 on all 16 protected ops.
	unwiredHandler := apimcp.NewHandler(apimcp.Config{
		Servers:        st.mcpStore.MCPServers(),
		Directory:      st.prodStore.KnownConnectorDirectory(),
		DomainPolicies: st.prodStore.IntegrationDomainPolicies(),
		Discoveries:    st.prodStore.DiscoveredIntegrations(),
		Clock:          st.clock,
	})
	directMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, unwiredHandler), gen.ChiServerOptions{BaseRouter: directMux})

	all16 := []struct {
		name, method, path string
		body               string
	}{
		{"listMcpServers", http.MethodGet, "/api/v1/mcp/servers", ""},
		{"createMcpServer", http.MethodPost, "/api/v1/mcp/servers", `{}`},
		{"parseMcpPaste", http.MethodPost, "/api/v1/mcp/parse", `{}`},
		{"getMcpServer", http.MethodGet, "/api/v1/mcp/servers/01J00000000000000000000999", ""},
		{"updateMcpServer", http.MethodPatch, "/api/v1/mcp/servers/01J00000000000000000000999", `{}`},
		{"deleteMcpServer", http.MethodDelete, "/api/v1/mcp/servers/01J00000000000000000000999", ""},
		{"testMcpServer", http.MethodPost, "/api/v1/mcp/servers/01J00000000000000000000999/test", `{}`},
		{"listMcpTools", http.MethodGet, "/api/v1/mcp/servers/01J00000000000000000000999/tools", ""},
		{"putMcpToolPolicy", http.MethodPut, "/api/v1/mcp/servers/01J00000000000000000000999/tools/echo/policy", `{}`},
		{"startMcpOAuth", http.MethodPost, "/api/v1/mcp/servers/01J00000000000000000000999/oauth/start", `{}`},
		{"listTop20Integrations", http.MethodGet, "/api/v1/integrations/top20", ""},
		{"listKnownDirectory", http.MethodGet, "/api/v1/integrations/directory", ""},
		{"discoverDomainIntegrations", http.MethodPost, "/api/v1/integrations/discover", `{}`},
		{"decideDiscoveredIntegration", http.MethodPost, "/api/v1/integrations/discover/01J00000000000000000000999:decide", `{}`},
		{"listDomainPolicies", http.MethodGet, "/api/v1/integrations/domain-policies", ""},
		{"putDomainRoutingPolicy", http.MethodPut, "/api/v1/integrations/domain-policies", `{}`},
	}

	for _, tc := range all16 {
		req := httptest.NewRequest(tc.method, "https://hugo.localtest.me"+tc.path, strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		directMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil enforcer %s: status=%d, want 503; body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 2. Direct handler with Enforcer (no outer middleware):
	//    missing principal -> 401; approver -> 403 + refusal audit; cross-tenant header -> 404 + refusal audit.
	auditor := enforcer.NewMemoryAuditRecorder()
	directHandler := apimcp.NewHandler(apimcp.Config{
		Servers:        st.mcpStore.MCPServers(),
		Directory:      st.prodStore.KnownConnectorDirectory(),
		DomainPolicies: st.prodStore.IntegrationDomainPolicies(),
		Discoveries:    st.prodStore.DiscoveredIntegrations(),
		Enforcer:       st.enforcer,
		AuthzAuditor:   auditor,
		Clock:          st.clock,
	})
	enforcedMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, directHandler), gen.ChiServerOptions{BaseRouter: enforcedMux})

	// Missing principal -> 401.
	for _, tc := range all16 {
		req := httptest.NewRequest(tc.method, "https://hugo.localtest.me"+tc.path, strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		enforcedMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("missing principal %s: status=%d, want 401", tc.name, rec.Code)
		}
	}

	// Unprivileged (no-role) principal denied -> 403 + refusal audit across all 16 ops.
	noRolePrincipal := enforcer.Principal{
		Subject:     enforcer.SubjectForUser("01J00000000000000000009999"),
		UserID:      "01J00000000000000000009999",
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	for _, tc := range all16 {
		req := httptest.NewRequest(tc.method, "https://hugo.localtest.me"+tc.path, strings.NewReader(tc.body))
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), noRolePrincipal))
		rec := httptest.NewRecorder()
		enforcedMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("no-role direct %s: status=%d, want 403; body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}
	if len(auditor.Events()) < len(all16) {
		t.Fatalf("expected >= %d refusal audit events, got %d", len(all16), len(auditor.Events()))
	}

	// Approver has integration_policy:read in policy.csv, but is denied all
	// mcp_server:{read,write} and integration_policy:{write,admin} operations.
	approverPrincipal := enforcer.Principal{
		Subject:     enforcer.SubjectForUser(acmeApproverID),
		UserID:      acmeApproverID,
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	for _, tc := range []struct {
		name, method, path, body string
	}{
		{"listMcpServers", http.MethodGet, "/api/v1/mcp/servers", ""},
		{"createMcpServer", http.MethodPost, "/api/v1/mcp/servers", `{"name":"x","transport":"stdio","runs_on":"host","command":"npx"}`},
		{"discoverDomainIntegrations", http.MethodPost, "/api/v1/integrations/discover", `{"domain":"github.com"}`},
		{"putDomainRoutingPolicy", http.MethodPut, "/api/v1/integrations/domain-policies", `{"domain":"github.com","routing_mode":"force_browser"}`},
		{"decideDiscoveredIntegration", http.MethodPost, "/api/v1/integrations/discover/01J00000000000000000000999:decide", `{"decision":"approve"}`},
	} {
		req := httptest.NewRequest(tc.method, "https://hugo.localtest.me"+tc.path, strings.NewReader(tc.body))
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), approverPrincipal))
		rec := httptest.NewRecorder()
		enforcedMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("approver direct %s: status=%d, want 403; body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Cross-tenant X-Hugo-Account mismatch -> 404 + refusal audit.
	ownerPrincipal := enforcer.Principal{
		Subject:     enforcer.SubjectForUser(acmeOwnerID),
		UserID:      acmeOwnerID,
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	beforeCross := len(auditor.Events())
	reqCross := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/mcp/servers", nil)
	reqCross.Header.Set("X-Hugo-Account", globexAccountID)
	reqCross = reqCross.WithContext(enforcer.WithPrincipal(reqCross.Context(), ownerPrincipal))
	recCross := httptest.NewRecorder()
	enforcedMux.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant X-Hugo-Account: status=%d, want 404", recCross.Code)
	}
	if len(auditor.Events()) <= beforeCross {
		t.Fatalf("expected cross-tenant refusal audit event to be recorded")
	}

	// 3. Lazy WireApp enforcer resolution: apimcp.WireApp runs BEFORE a.Enforcer is set.
	lazyApp, err := app.New(
		context.Background(),
		app.Config{Role: app.RoleAPI, Env: "local", BaseURL: "https://hugo.localtest.me"},
		app.WithClock(st.clock),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register(mcpskills.RepoNameMCPServers, st.mcpStore.MCPServers())
			},
			apimcp.WireApp,
			func(a *app.App) {
				// Registered AFTER apimcp.WireApp!
				a.Enforcer = st.enforcer
			},
		),
	)
	if err != nil {
		t.Fatalf("app.New lazy WireApp: %v", err)
	}
	t.Cleanup(func() { _ = lazyApp.Close(context.Background()) })

	lazyReq := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/mcp/servers", nil)
	lazyReq = lazyReq.WithContext(enforcer.WithPrincipal(lazyReq.Context(), ownerPrincipal))
	lazyRec := httptest.NewRecorder()
	lazyApp.Router.ServeHTTP(lazyRec, lazyReq)
	if lazyRec.Code != http.StatusOK {
		t.Fatalf("lazy WireApp enforcer resolution: status=%d, want 200; body=%s", lazyRec.Code, lazyRec.Body.String())
	}

	// 4. WrapLocalServer transport guard:
	localMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
		Servers:      st.mcpStore.MCPServers(),
		Enforcer:     st.enforcer,
		AuthzAuditor: auditor,
		Clock:        st.clock,
	}), gen.ChiServerOptions{BaseRouter: localMux})

	// Spoofed X-Hugo-* headers on loopback (non-tunnel, non-owner) MUST be ignored -> 401.
	spoofReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/mcp/servers", nil)
	spoofReq.Header.Set(localapi.HeaderActor, enforcer.SubjectForUser(acmeOwnerID))
	spoofReq.Header.Set(localapi.HeaderScopes, "*")
	spoofReq.Header.Set(localapi.HeaderAccount, acmeAccountID)
	spoofRec := httptest.NewRecorder()
	localMux.ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusUnauthorized {
		t.Fatalf("spoofed loopback X-Hugo-* headers: status=%d, want 401; body=%s", spoofRec.Code, spoofRec.Body.String())
	}

	// Local identity with IsOwner=true WITHOUT a Casbin grant MUST NOT bypass Casbin -> 403.
	ungrantedOwnerReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/mcp/servers", nil)
	ungrantedOwnerReq = ungrantedOwnerReq.WithContext(localapi.WithIdentity(ungrantedOwnerReq.Context(), localapi.Identity{
		Actor:     localapi.LocalOwnerActor,
		AccountID: acmeAccountID,
		IsOwner:   true,
	}))
	ungrantedOwnerRec := httptest.NewRecorder()
	localMux.ServeHTTP(ungrantedOwnerRec, ungrantedOwnerReq)
	if ungrantedOwnerRec.Code != http.StatusForbidden {
		t.Fatalf("local IsOwner without Casbin grant: status=%d, want 403; body=%s", ungrantedOwnerRec.Code, ungrantedOwnerRec.Body.String())
	}

	// Verified local identity WITH a Casbin grant -> 200.
	ownerLocalReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/mcp/servers", nil)
	ownerLocalReq = ownerLocalReq.WithContext(localapi.WithIdentity(ownerLocalReq.Context(), localapi.Identity{
		Actor:     enforcer.SubjectForUser(acmeOwnerID),
		AccountID: acmeAccountID,
		IsOwner:   true,
	}))
	ownerLocalRec := httptest.NewRecorder()
	localMux.ServeHTTP(ownerLocalRec, ownerLocalReq)
	if ownerLocalRec.Code != http.StatusOK {
		t.Fatalf("verified local identity with Casbin grant: status=%d, want 200; body=%s", ownerLocalRec.Code, ownerLocalRec.Body.String())
	}

	// Verified TransportTunnel with X-Hugo-* headers: denied scope -> 403; allowed scope -> 200.
	tunnelDenyReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/mcp/servers", nil)
	tunnelDenyReq.Header.Set(localapi.HeaderActor, enforcer.SubjectForUser(acmeOwnerID))
	tunnelDenyReq.Header.Set(localapi.HeaderScopes, "chat:read")
	tunnelDenyReq.Header.Set(localapi.HeaderAccount, acmeAccountID)
	tunnelDenyReq = tunnelDenyReq.WithContext(botapp.WithTransport(tunnelDenyReq.Context(), botapp.TransportTunnel))
	tunnelDenyRec := httptest.NewRecorder()
	localMux.ServeHTTP(tunnelDenyRec, tunnelDenyReq)
	if tunnelDenyRec.Code != http.StatusForbidden {
		t.Fatalf("verified tunnel insufficient scope: status=%d, want 403; body=%s", tunnelDenyRec.Code, tunnelDenyRec.Body.String())
	}

	tunnelOKReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/mcp/servers", nil)
	tunnelOKReq.Header.Set(localapi.HeaderActor, enforcer.SubjectForUser(acmeOwnerID))
	tunnelOKReq.Header.Set(localapi.HeaderScopes, "mcp_server:read")
	tunnelOKReq.Header.Set(localapi.HeaderAccount, acmeAccountID)
	tunnelOKReq = tunnelOKReq.WithContext(botapp.WithTransport(tunnelOKReq.Context(), botapp.TransportTunnel))
	tunnelOKRec := httptest.NewRecorder()
	localMux.ServeHTTP(tunnelOKRec, tunnelOKReq)
	if tunnelOKRec.Code != http.StatusOK {
		t.Fatalf("verified tunnel allowed scope: status=%d, want 200; body=%s", tunnelOKRec.Code, tunnelOKRec.Body.String())
	}
}

// TestBugbotR1_02_IdempotencyAfterAuthzAndScopedByPrincipal verifies Finding #2:
//   - Casbin authorization runs BEFORE idempotency lookup so an unauthorized
//     caller with the same Idempotency-Key gets 403, never a cached 200 replay.
//   - Two different authorized principals sharing the same Idempotency-Key do
//     not share or conflict on cached idempotency responses.
func TestBugbotR1_02_IdempotencyAfterAuthzAndScopedByPrincipal(t *testing.T) {
	st := setupTestStack(t)

	// Wire direct router without outer middleware so handler-internal ordering is proven directly.
	directMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, st.handler), gen.ChiServerOptions{BaseRouter: directMux})

	callDirect := func(method, path, userID, key string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set(httpx.HeaderIdempotencyKey, key)
		}
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(userID),
			UserID:      userID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}))
		rec := httptest.NewRecorder()
		directMux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Owner creates a server under Idempotency-Key "shared-key-1".
	rec1 := callDirect(http.MethodPost, "/api/v1/mcp/servers", acmeOwnerID, "shared-key-1", map[string]any{
		"name": "owner-srv", "transport": "streamable-http", "runs_on": "cloud", "url": "https://mcp.example.com/a",
	})
	if rec1.Code != http.StatusOK {
		t.Fatalf("owner create status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	srv1 := decodeJSON[gen.McpServer](t, rec1)

	// 2. Viewer with SAME Idempotency-Key MUST get 403, NOT replay owner's 200!
	recViewer := callDirect(http.MethodPost, "/api/v1/mcp/servers", acmeViewerID, "shared-key-1", map[string]any{
		"name": "owner-srv", "transport": "streamable-http", "runs_on": "cloud", "url": "https://mcp.example.com/a",
	})
	if recViewer.Code != http.StatusForbidden {
		t.Fatalf("viewer with owner's Idempotency-Key: status=%d, want 403; body=%s", recViewer.Code, recViewer.Body.String())
	}

	// 3. Admin (different authorized principal) with SAME Idempotency-Key creates a DISTINCT server (no replay/409).
	recAdmin := callDirect(http.MethodPost, "/api/v1/mcp/servers", acmeAdminID, "shared-key-1", map[string]any{
		"name": "admin-srv", "transport": "streamable-http", "runs_on": "cloud", "url": "https://mcp.example.com/b",
	})
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("admin with same Idempotency-Key: status=%d, want 200; body=%s", recAdmin.Code, recAdmin.Body.String())
	}
	srvAdmin := decodeJSON[gen.McpServer](t, recAdmin)
	if derefStr(srvAdmin.Id) == derefStr(srv1.Id) {
		t.Fatalf("admin replayed owner's cached server ID %s", derefStr(srv1.Id))
	}

	// 4. Same isolation on PutDomainRoutingPolicy (viewer -> 403; owner & admin distinct).
	polOwner := callDirect(http.MethodPut, "/api/v1/integrations/domain-policies", acmeOwnerID, "pol-shared-1", map[string]any{
		"domain": "alpha.example.com", "routing_mode": "force_browser",
	})
	if polOwner.Code != http.StatusOK {
		t.Fatalf("owner put policy status=%d body=%s", polOwner.Code, polOwner.Body.String())
	}
	polViewer := callDirect(http.MethodPut, "/api/v1/integrations/domain-policies", acmeViewerID, "pol-shared-1", map[string]any{
		"domain": "alpha.example.com", "routing_mode": "force_browser",
	})
	if polViewer.Code != http.StatusForbidden {
		t.Fatalf("viewer put policy with owner's Idempotency-Key: status=%d, want 403", polViewer.Code)
	}
	polAdmin := callDirect(http.MethodPut, "/api/v1/integrations/domain-policies", acmeAdminID, "pol-shared-1", map[string]any{
		"domain": "beta.example.com", "routing_mode": "digital_preferred",
	})
	if polAdmin.Code != http.StatusOK {
		t.Fatalf("admin put policy with same Idempotency-Key: status=%d, want 200; body=%s", polAdmin.Code, polAdmin.Body.String())
	}

	// 5. Same principal using same Idempotency-Key on a different path (parseMcpPaste) does not conflict.
	recParse := callDirect(http.MethodPost, "/api/v1/mcp/parse", acmeOwnerID, "shared-key-1", map[string]any{
		"input": `{"mcpServers":{"p":{"command":"npx","args":["-y","@mcp/p"]}}}`,
	})
	if recParse.Code != http.StatusOK {
		t.Fatalf("same principal different path Idempotency-Key: status=%d, want 200; body=%s", recParse.Code, recParse.Body.String())
	}
}

// TestBugbotR1_03_TenantScopedSecretsRejectUnscopedSchemes verifies Finding #3:
//   - Cloud handlers strictly reject env:, gsm:, keychain:, and cross-tenant
//     vault: secret references on env, headers, and OAuth client_secret_ref.
//   - Tenant-scoped vault:/secret: references are accepted and resolved strictly
//     within the caller's tenant namespace.
func TestBugbotR1_03_TenantScopedSecretsRejectUnscopedSchemes(t *testing.T) {
	st := setupTestStack(t)

	forbiddenRefs := []struct {
		name string
		ref  string
	}{
		{"env_scheme", "env:MCP_API_TOKEN"},
		{"gsm_scheme", "gsm:CLOUD_MASTER_KEY"},
		{"keychain_scheme", "keychain:mcp/oauth/" + globexAccountID + "/srv"},
		{"cross_tenant_vault", "vault:" + globexAccountID + "/mcp_api"},
		{"cross_tenant_secret", "secret:" + globexAccountID + "/token"},
		{"traversal", "vault:../other"},
	}

	for _, tc := range forbiddenRefs {
		rec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name":      "reject-" + tc.name,
			"transport": "streamable-http",
			"runs_on":   "cloud",
			"url":       "https://mcp.example.com/v1",
			"headers":   map[string]any{"Authorization": tc.ref},
		}, nil, false)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("createMcpServer header %s (%q): status=%d, want 422; body=%s", tc.name, tc.ref, rec.Code, rec.Body.String())
		}
		recEnv := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name":      "reject-env-" + tc.name,
			"transport": "stdio",
			"runs_on":   "host",
			"command":   "npx",
			"env":       map[string]any{"API_KEY": tc.ref},
		}, nil, false)
		if recEnv.Code != http.StatusUnprocessableEntity {
			t.Fatalf("createMcpServer env %s (%q): status=%d, want 422; body=%s", tc.name, tc.ref, recEnv.Code, recEnv.Body.String())
		}
	}

	// Create valid remote server with tenant-scoped vault: ref and test OAuth client_secret_ref rejection & resolution.
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "vault-oauth-srv",
		"transport": "streamable-http",
		"runs_on":   "cloud",
		"url":       st.oauthServer.srv.URL + "/mcp",
		"headers":   map[string]any{"Authorization": "Bearer vault:mcp_api"},
	}, nil, true)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create valid vault server: status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

	for _, tc := range forbiddenRefs {
		rec := st.do(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", "owner@acme.test", "acme", map[string]any{
			"client_id":            "manual-client",
			"client_secret_ref":    tc.ref,
			"prefer_manual_client": true,
		}, nil, false)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("startMcpOAuth %s (%q): status=%d, want 422; body=%s", tc.name, tc.ref, rec.Code, rec.Body.String())
		}
	}

	// Valid tenant-scoped vault:oauth resolves cleanly from tenant namespace (not env:/gsm:).
	okOAuth := st.do(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", "owner@acme.test", "acme", map[string]any{
		"client_id":            "manual-client",
		"client_secret_ref":    "vault:oauth",
		"prefer_manual_client": true,
	}, nil, true)
	if okOAuth.Code != http.StatusOK {
		t.Fatalf("startMcpOAuth with valid tenant vault:oauth: status=%d body=%s", okOAuth.Code, okOAuth.Body.String())
	}
	if strings.Contains(st.logBuf.String(), "process-env-trap-secret") || strings.Contains(st.logBuf.String(), "process-gsm-trap-secret") {
		t.Fatalf("process-wide trap secret leaked into logs")
	}
}

// TestBugbotR1_04_AtomicTransactionsSurfaceEnqueueAndAuditErrors verifies Finding #4:
//   - Mutations execute inside InTx so Enqueue and Audit failures roll back DB
//     writes atomically and surface errors instead of silently returning 200.
func TestBugbotR1_04_AtomicTransactionsSurfaceEnqueueAndAuditErrors(t *testing.T) {
	st := setupTestStack(t)

	// 1. Failing commands.Enqueue rolls back CreateMcpServer DB insert.
	hFailCmd := apimcp.NewHandler(apimcp.Config{
		Servers:            st.mcpStore.MCPServers(),
		GatewayConnections: st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:     st.prodStore.IntegrationDomainPolicies(),
		Discoveries:        st.prodStore.DiscoveredIntegrations(),
		Devices:            st.devStore.Devices,
		Bots:               st.botStore.Bots(),
		Tx:                 st.mcpStore,
		IntegrationsTx:     st.prodStore,
		Enforcer:           st.enforcer,
		Commands:           failingCommands{err: errors.New("command queue down")},
		Audit:              st.audit,
		Clock:              st.clock,
		DefaultDeviceID:    deviceIDOne,
	})
	muxFailCmd := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, hFailCmd), gen.ChiServerOptions{
		BaseRouter:  muxFailCmd,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	req := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/mcp/servers",
		strings.NewReader(`{"name":"tx-rollback-cmd","transport":"stdio","runs_on":"host","command":"npx","device_id":"`+deviceIDOne+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	rec := httptest.NewRecorder()
	muxFailCmd.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected non-200 when commands.Enqueue fails, got 200 body=%s", rec.Body.String())
	}
	page, err := st.mcpStore.MCPServers().List(ports.WithAccount(context.Background(), acmeAccountID), ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("list servers: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("expected CreateMcpServer DB write rolled back on Enqueue failure, found %d rows", len(page.Items))
	}

	// 2. Failing audit.Record rolls back PutDomainRoutingPolicy DB write and returns error.
	hFailAud := apimcp.NewHandler(apimcp.Config{
		Servers:            st.mcpStore.MCPServers(),
		GatewayConnections: st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:     st.prodStore.IntegrationDomainPolicies(),
		Discoveries:        st.prodStore.DiscoveredIntegrations(),
		Devices:            st.devStore.Devices,
		Bots:               st.botStore.Bots(),
		Tx:                 st.mcpStore,
		IntegrationsTx:     st.prodStore,
		Enforcer:           st.enforcer,
		Audit:              failingAudit{err: errors.New("audit sink failed")},
		Clock:              st.clock,
	})
	muxFailAud := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, hFailAud), gen.ChiServerOptions{
		BaseRouter:  muxFailAud,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	reqPol := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me/api/v1/integrations/domain-policies",
		strings.NewReader(`{"domain":"tx-rollback.example.com","routing_mode":"force_browser"}`))
	reqPol.Header.Set("Content-Type", "application/json")
	reqPol.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	recPol := httptest.NewRecorder()
	muxFailAud.ServeHTTP(recPol, reqPol)
	if recPol.Code == http.StatusOK {
		t.Fatalf("expected non-200 when audit.Record fails, got 200 body=%s", recPol.Body.String())
	}
	pols, err := st.prodStore.IntegrationDomainPolicies().List(ports.WithAccount(context.Background(), acmeAccountID), ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("list policies: %v", err)
	}
	if len(pols.Items) != 0 {
		t.Fatalf("expected PutDomainRoutingPolicy DB write rolled back on Audit failure, found %d rows", len(pols.Items))
	}
}

// TestBugbotR1_05_ValidateDeviceAndBotOwnershipCrossTenantAndRevoked verifies Finding #5:
//   - Cross-tenant or revoked device_id returns 404 + refusal audit (never forwards
//     over tunnel or queues commands).
//   - Cross-tenant or missing bot_id returns 404 + refusal audit across MCP and
//     integration handlers.
func TestBugbotR1_05_ValidateDeviceAndBotOwnershipCrossTenantAndRevoked(t *testing.T) {
	st := setupTestStack(t)

	// Register a trap handler on globexDeviceID to prove cross-tenant forwarding NEVER happens.
	var globexForwarded atomic.Bool
	st.forwarder.RegisterDevice(globexDeviceID, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		globexForwarded.Store(true)
		w.WriteHeader(http.StatusOK)
	}))

	// Create valid Acme server first.
	srvRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name": "acme-host", "transport": "stdio", "runs_on": "host", "command": "npx", "device_id": deviceIDOne,
	}, nil, true)
	if srvRec.Code != http.StatusOK {
		t.Fatalf("create acme server: %d %s", srvRec.Code, srvRec.Body.String())
	}
	srvID := derefStr(decodeJSON[gen.McpServer](t, srvRec).Id)

	// Cross-tenant & revoked device_id -> 404 + refusal audit.
	for _, dev := range []struct{ label, id string }{
		{"globex_device", globexDeviceID},
		{"revoked_device", revokedDeviceID},
		{"missing_device", "01J00000000000000000000998"},
	} {
		before := len(st.authzAuditor.Events())
		recTest := st.do(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", "owner@acme.test", "acme",
			map[string]any{"device_id": dev.id}, nil, false)
		if recTest.Code != http.StatusNotFound {
			t.Fatalf("testMcpServer %s: status=%d, want 404; body=%s", dev.label, recTest.Code, recTest.Body.String())
		}
		if len(st.authzAuditor.Events()) <= before {
			t.Fatalf("testMcpServer %s: expected refusal audit event", dev.label)
		}

		recCreate := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name": "bad-dev-" + dev.label, "transport": "stdio", "runs_on": "host", "command": "npx", "device_id": dev.id,
		}, nil, false)
		if recCreate.Code != http.StatusNotFound {
			t.Fatalf("createMcpServer %s: status=%d, want 404", dev.label, recCreate.Code)
		}
	}
	if globexForwarded.Load() {
		t.Fatalf("cross-tenant tunnel forwarding executed against globex device!")
	}

	// Cross-tenant & missing bot_id -> 404 across MCP and integration endpoints.
	for _, bot := range []struct{ label, id string }{
		{"globex_bot", globexBotID},
		{"missing_bot", "01J00000000000000000000997"},
	} {
		cases := []struct {
			name, method, path string
			body               any
		}{
			{"createMcpServer scope", http.MethodPost, "/api/v1/mcp/servers", map[string]any{
				"name": "bot-scope-" + bot.label, "transport": "stdio", "runs_on": "host", "command": "npx", "scope": "bot:" + bot.id,
			}},
			{"listMcpServers scope", http.MethodGet, "/api/v1/mcp/servers?scope=bot:" + bot.id, nil},
			{"testMcpServer bot_id", http.MethodPost, "/api/v1/mcp/servers/" + srvID + "/test", map[string]any{"bot_id": bot.id}},
			{"discoverDomain bot_id", http.MethodPost, "/api/v1/integrations/discover", map[string]any{"domain": "linear.app", "bot_id": bot.id}},
			{"listDomainPolicies bot_id", http.MethodGet, "/api/v1/integrations/domain-policies?bot_id=" + bot.id, nil},
			{"putDomainPolicy bot_id", http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{
				"domain": "linear.app", "routing_mode": "force_browser", "bot_id": bot.id,
			}},
		}
		for _, tc := range cases {
			rec := st.do(tc.method, tc.path, "owner@acme.test", "acme", tc.body, nil, false)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s (%s): status=%d, want 404; body=%s", tc.name, bot.label, rec.Code, rec.Body.String())
			}
		}
	}
}

// TestBugbotR1_06_PreserveEnvHeadersAndOAuthConnectedAcrossUpdatesAndRestart verifies Finding #6:
//   - Env, Headers secret refs, Domain, ConnectorID, and oauth_connected are
//     persisted in mcp_gateway_connections and reconstructed across process
//     restarts so UpdateMcpServer and PutMcpToolPolicy never wipe them.
func TestBugbotR1_06_PreserveEnvHeadersAndOAuthConnectedAcrossUpdatesAndRestart(t *testing.T) {
	st := setupTestStack(t)

	// 1. Create remote server with env + headers refs and complete OAuth callback.
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":         "persist-srv",
		"transport":    "streamable-http",
		"runs_on":      "host",
		"url":          st.oauthServer.srv.URL + "/mcp",
		"domain":       "linear.app",
		"connector_id": "linear",
		"env":          map[string]any{"LINEAR_TOKEN": "vault:mcp_api"},
		"headers":      map[string]any{"Authorization": "Bearer vault:mcp_api"},
		"device_id":    deviceIDOne,
	}, nil, true)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create server: %d %s", createRec.Code, createRec.Body.String())
	}
	srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

	startRec := st.do(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", "owner@acme.test", "acme", map[string]any{}, nil, true)
	if startRec.Code != http.StatusOK {
		t.Fatalf("oauth start: %d %s", startRec.Code, startRec.Body.String())
	}
	startRes := decodeJSON[gen.McpOAuthStartResponse](t, startRec)
	cbRec := st.do(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+startRes.State+"&code="+st.oauthServer.expectedCode, "", "", nil, nil, true)
	if cbRec.Code != http.StatusOK {
		t.Fatalf("oauth callback: %d %s", cbRec.Code, cbRec.Body.String())
	}

	// 2. Simulate full process restart: brand-new Handler with EMPTY in-memory metaByID over same DB!
	restartedCommands := fakes.NewMemoryCommands(st.clock)
	restartedHandler := apimcp.NewHandler(apimcp.Config{
		Servers:               st.mcpStore.MCPServers(),
		GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
		Devices:               st.devStore.Devices,
		Bots:                  st.botStore.Bots(),
		Tx:                    st.mcpStore,
		Enforcer:              st.enforcer,
		AuthzAuditor:          st.authzAuditor,
		Commands:              restartedCommands,
		Secrets:               st.secrets,
		Audit:                 st.audit,
		Clock:                 st.clock,
		DefaultDeviceID:       deviceIDOne,
		BotLeases:             st.devStore.BotLeases,
		AllowPrivateEndpoints: true,
	})
	restartedMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, restartedHandler), gen.ChiServerOptions{
		BaseRouter:  restartedMux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	doRestarted := func(method, path string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		rec := httptest.NewRecorder()
		restartedMux.ServeHTTP(rec, req)
		return rec
	}

	// GET after restart must still report env_keys, header_keys, and oauth_connected=true.
	gotAfterRestart := decodeJSON[gen.McpServer](t, doRestarted(http.MethodGet, "/api/v1/mcp/servers/"+srvID, nil))
	if gotAfterRestart.EnvKeys == nil || len(*gotAfterRestart.EnvKeys) != 1 || (*gotAfterRestart.EnvKeys)[0] != "LINEAR_TOKEN" {
		t.Fatalf("env_keys lost across restart: %+v", gotAfterRestart.EnvKeys)
	}
	if gotAfterRestart.HeaderKeys == nil || len(*gotAfterRestart.HeaderKeys) != 1 || (*gotAfterRestart.HeaderKeys)[0] != "Authorization" {
		t.Fatalf("header_keys lost across restart: %+v", gotAfterRestart.HeaderKeys)
	}
	if gotAfterRestart.OauthConnected == nil || !*gotAfterRestart.OauthConnected {
		t.Fatalf("oauth_connected lost across restart: %+v", gotAfterRestart.OauthConnected)
	}

	// PATCH name after restart must preserve Env, Headers, and oauth_connected (and carry Env/Headers in queued UpdateServerCommand).
	updRec := doRestarted(http.MethodPatch, "/api/v1/mcp/servers/"+srvID, map[string]any{"name": "persist-srv-renamed"})
	if updRec.Code != http.StatusOK {
		t.Fatalf("update after restart: %d %s", updRec.Code, updRec.Body.String())
	}
	upd := decodeJSON[gen.McpServer](t, updRec)
	if upd.EnvKeys == nil || len(*upd.EnvKeys) != 1 || upd.HeaderKeys == nil || len(*upd.HeaderKeys) != 1 || upd.OauthConnected == nil || !*upd.OauthConnected {
		t.Fatalf("update wiped metadata: env=%v headers=%v oauth=%v", upd.EnvKeys, upd.HeaderKeys, upd.OauthConnected)
	}

	// PUT tool policy after restart must ALSO preserve Env, Headers, and oauth_connected.
	polRec := doRestarted(http.MethodPut, "/api/v1/mcp/servers/"+srvID+"/tools/search/policy", map[string]any{"policy": "allow"})
	if polRec.Code != http.StatusOK {
		t.Fatalf("put tool policy after restart: %d %s", polRec.Code, polRec.Body.String())
	}
	polSrv := decodeJSON[gen.McpServer](t, polRec)
	if polSrv.EnvKeys == nil || len(*polSrv.EnvKeys) != 1 || polSrv.HeaderKeys == nil || len(*polSrv.HeaderKeys) != 1 || polSrv.OauthConnected == nil || !*polSrv.OauthConnected {
		t.Fatalf("putMcpToolPolicy wiped metadata: env=%v headers=%v oauth=%v", polSrv.EnvKeys, polSrv.HeaderKeys, polSrv.OauthConnected)
	}

	// Confirm queued UpdateServerCommands carry the reconstructed Env and Headers refs!
	cmds := restartedCommands.List(acmeAccountID, deviceIDOne)
	if len(cmds) < 2 {
		t.Fatalf("expected >= 2 queued update commands, got %d", len(cmds))
	}
	for i, cmd := range cmds {
		var ucmd registry.UpdateServerCommand
		if err := json.Unmarshal(cmd.Payload, &ucmd); err != nil {
			t.Fatalf("unmarshal cmd[%d]: %v", i, err)
		}
		if ucmd.Server.Env["LINEAR_TOKEN"] == "" || ucmd.Server.Headers["Authorization"] == "" {
			t.Fatalf("cmd[%d] erased Env/Headers: env=%v headers=%v", i, ucmd.Server.Env, ucmd.Server.Headers)
		}
	}
}

// TestBugbotR1_07_TestMcpServerCandidateDomainsToolsErrorAndBotHosted503 verifies Finding #7:
//   - Explicit cfg.Domain cannot bypass a domain policy on cfg.URL's host
//     (TestMcpServer evaluates ALL cfg.CandidateDomains()).
//   - sess.Tools errors produce Ok: false, Health: "unhealthy".
//   - isBotHosted without a reachable forwarder/device returns 503 bot_offline.
func TestBugbotR1_07_TestMcpServerCandidateDomainsToolsErrorAndBotHosted503(t *testing.T) {
	st := setupTestStack(t)

	// 1. Put force_browser policy on linear.app ONLY.
	polRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain": "linear.app", "routing_mode": "force_browser", "reason": "No direct Linear MCP",
	}, nil, true)
	if polRec.Code != http.StatusOK {
		t.Fatalf("put policy: %d %s", polRec.Code, polRec.Body.String())
	}

	// Create server whose URL host is mcp.linear.app BUT explicit domain is benign alias.example.
	srvRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "bypass-attempt",
		"transport": "streamable-http",
		"runs_on":   "cloud",
		"url":       "https://mcp.linear.app/mcp",
		"domain":    "alias.example.com",
	}, nil, true)
	if srvRec.Code != http.StatusOK {
		t.Fatalf("create bypass-attempt server: %d %s", srvRec.Code, srvRec.Body.String())
	}
	bypassID := derefStr(decodeJSON[gen.McpServer](t, srvRec).Id)

	// TestMcpServer MUST check CandidateDomains() -> blocked by linear.app policy!
	testBypass := st.do(http.MethodPost, "/api/v1/mcp/servers/"+bypassID+"/test", "owner@acme.test", "acme", map[string]any{}, nil, true)
	if testBypass.Code != http.StatusOK {
		t.Fatalf("test bypass-attempt: %d %s", testBypass.Code, testBypass.Body.String())
	}
	bypassRes := decodeJSON[gen.McpTestResult](t, testBypass)
	if bypassRes.Ok || bypassRes.Health != "blocked_by_policy" {
		t.Fatalf("explicit domain bypassed URL host policy! got %+v", bypassRes)
	}

	// 2. sess.Tools() error MUST return Ok: false, Health: "unhealthy".
	failToolsMgr := registry.NewManager(
		registry.WithRepo(st.mcpStore.MCPServers()),
		registry.WithClock(st.clock),
		registry.WithRequireExplicitGrants(false),
	)
	if err := failToolsMgr.RegisterDialer(registry.TransportStreamableHTTP, func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
		return failingToolsSession{}, nil
	}); err != nil {
		t.Fatalf("RegisterDialer: %v", err)
	}
	hFailTools := apimcp.NewHandler(apimcp.Config{
		Servers:         st.mcpStore.MCPServers(),
		Enforcer:        st.enforcer,
		RegistryManager: failToolsMgr,
		ProbeDialer: func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
			return failingToolsSession{}, nil
		},
		Clock: st.clock,
	})
	muxFailTools := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, hFailTools), gen.ChiServerOptions{
		BaseRouter:  muxFailTools,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	cloudRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name": "tools-err-srv", "transport": "streamable-http", "runs_on": "cloud", "url": "https://mcp.healthy-host.example/mcp",
	}, nil, true)
	toolsErrID := derefStr(decodeJSON[gen.McpServer](t, cloudRec).Id)

	reqTE := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/mcp/servers/"+toolsErrID+"/test", strings.NewReader(`{}`))
	reqTE.Header.Set("Content-Type", "application/json")
	reqTE.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	recTE := httptest.NewRecorder()
	muxFailTools.ServeHTTP(recTE, reqTE)
	if recTE.Code != http.StatusOK {
		t.Fatalf("tools-err test status=%d body=%s", recTE.Code, recTE.Body.String())
	}
	teRes := decodeJSON[gen.McpTestResult](t, recTE)
	if teRes.Ok || teRes.Health != string(registry.HealthUnhealthy) {
		t.Fatalf("sess.Tools error falsely reported healthy: %+v", teRes)
	}

	// 3. isBotHosted with Forwarder == nil returns 503 bot_offline (NOT fake healthy!).
	hostRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name": "host-no-fwd", "transport": "stdio", "runs_on": "host", "command": "npx",
	}, nil, true)
	hostNoFwdID := derefStr(decodeJSON[gen.McpServer](t, hostRec).Id)

	reqNoFwd := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/mcp/servers/"+hostNoFwdID+"/test", strings.NewReader(`{}`))
	reqNoFwd.Header.Set("Content-Type", "application/json")
	reqNoFwd.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	recNoFwd := httptest.NewRecorder()
	muxFailTools.ServeHTTP(recNoFwd, reqNoFwd)
	if recNoFwd.Code != http.StatusServiceUnavailable {
		t.Fatalf("isBotHosted with nil forwarder: status=%d, want 503; body=%s", recNoFwd.Code, recNoFwd.Body.String())
	}
}

// TestBugbotR1_08_DomainPolicyApplierRejectsCrossTenantOverride verifies Finding #8:
//   - domainPolicyApplier.Apply rejects any cmd.AccountID or payload AccountID
//     mismatch against pre-bound ports.AccountFromContext(ctx).
func TestBugbotR1_08_DomainPolicyApplierRejectsCrossTenantOverride(t *testing.T) {
	st := setupTestStack(t)
	appliers := fakes.NewMemoryAppliers()
	router := registry.NewDomainPolicyRouter()
	if err := apimcp.RegisterAppliers(appliers, apimcp.ApplierDeps{
		DomainPolicies: st.prodStore.IntegrationDomainPolicies(),
		PolicyRouter:   router,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	goodPayload, _ := json.Marshal(apimcp.PutDomainPolicyCommand{
		Policy: prodcap.IntegrationDomainPolicy{
			ID:                 prodcap.NewULID(),
			AccountID:          globexAccountID,
			Domain:             "hijack.example.com",
			RoutingMode:        string(portprodcap.RoutingModeForceBrowser),
			DeniedConnectors:   prodcap.JSONText(`["mcp"]`),
			ApprovedConnectors: prodcap.JSONText(`[]`),
		},
	})

	// Case 1: ctx is acme, cmd.AccountID tries to override to globex -> Rejected!
	res1, err := appliers.Apply(ports.WithAccount(context.Background(), acmeAccountID), ports.Command{
		DeviceID:  deviceIDOne,
		CSeq:      1,
		AccountID: globexAccountID,
		Type:      apimcp.CmdIntegrationDomainPolicyPut,
		Payload:   goodPayload,
	})
	if err != nil || !res1.Rejected {
		t.Fatalf("cross-tenant cmd.AccountID override: res=%+v err=%v; want Rejected=true", res1, err)
	}

	// Case 2: ctx and cmd are acme, payload.Policy.AccountID is globex -> Rejected!
	res2, err := appliers.Apply(ports.WithAccount(context.Background(), acmeAccountID), ports.Command{
		DeviceID:  deviceIDOne,
		CSeq:      2,
		AccountID: acmeAccountID,
		Type:      apimcp.CmdIntegrationDomainPolicyPut,
		Payload:   goodPayload,
	})
	if err != nil || !res2.Rejected {
		t.Fatalf("cross-tenant payload.Policy.AccountID: res=%+v err=%v; want Rejected=true", res2, err)
	}

	// Confirm neither acme nor globex got any hijacked policy written.
	for _, acct := range []string{acmeAccountID, globexAccountID} {
		page, err := st.prodStore.IntegrationDomainPolicies().List(ports.WithAccount(context.Background(), acct), ports.ListOpts{Limit: 10})
		if err != nil {
			t.Fatalf("list %s: %v", acct, err)
		}
		if len(page.Items) != 0 {
			t.Fatalf("hijacked policy leaked into account %s: %+v", acct, page.Items)
		}
	}
}

// TestBugbotR1_09_ParseMcpPasteScrubsArgSecretsAndURLQuerySecrets verifies Finding #9:
//   - ParseMcpPaste scrubs literal secrets in Args and URL query params/userinfo.
//   - CreateMcpServer and UpdateMcpServer reject inline secret query parameters in URL.
func TestBugbotR1_09_ParseMcpPasteScrubsArgSecretsAndURLQuerySecrets(t *testing.T) {
	st := setupTestStack(t)

	pasteInput := `{"mcpServers":{` +
		`"cli":{"command":"npx","args":["-y","@vendor/mcp","--token","sk-live-argsecret123456","--api-key=ghp_supersecretarg99999","-H","Authorization: Bearer secret-bearer-val"]},` +
		`"remote":{"url":"https://user:pass@mcp.example.com/sse?api_key=sk-live-urlsecret777&token=rawtok"}` +
		`}}`
	rec := st.do(http.MethodPost, "/api/v1/mcp/parse", "owner@acme.test", "acme", map[string]any{
		"input": pasteInput,
	}, nil, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("parseMcpPaste: %d %s", rec.Code, rec.Body.String())
	}
	rawBody := rec.Body.String()
	for _, forbidden := range []string{
		"sk-live-argsecret123456",
		"ghp_supersecretarg99999",
		"secret-bearer-val",
		"sk-live-urlsecret777",
		"rawtok",
		"user:pass",
	} {
		if strings.Contains(rawBody, forbidden) {
			t.Fatalf("parseMcpPaste echoed secret %q in response: %s", forbidden, rawBody)
		}
	}

	// CreateMcpServer rejects inline secret query params in URL (422 /url).
	badURLRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "url-secret-srv",
		"transport": "streamable-http",
		"runs_on":   "cloud",
		"url":       "https://mcp.example.com/mcp?api_key=sk-live-secret123456",
	}, nil, false)
	if badURLRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create with secret URL query param: status=%d, want 422; body=%s", badURLRec.Code, badURLRec.Body.String())
	}
}

// TestBugbotR1_10_UpsertDomainPolicyPaginationConcurrencyAnd409Vs404 verifies Finding #10:
//   - findExactPolicy paginates across >100 policies instead of truncating at 100.
//   - Concurrent PUTs on the same (accountID, domain) serialize cleanly under -race.
//   - Explicit cross-tenant ID returns 404, while same-tenant scope collision returns 409 Conflict.
func TestBugbotR1_10_UpsertDomainPolicyPaginationConcurrencyAnd409Vs404(t *testing.T) {
	st := setupTestStack(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	// 1. Seed 105 distinct bot-scoped policies for "many-bots.example.com" plus 1 org-level policy.
	for i := 0; i < 105; i++ {
		botID := fmt.Sprintf("01J0000000000000000001%04d", i)
		if err := st.botStore.Bots().PutIfVersion(acmeCtx, bots.Bot{
			ID: botID, AccountID: acmeAccountID, Name: fmt.Sprintf("bot-%d", i),
			Instructions: "i", Models: bots.JSON(`{}`), Placement: "host", ApprovalMode: "supervised", Version: 1, CreatedAt: st.clock.Now(),
		}, 0); err != nil {
			t.Fatalf("seed bot %d: %v", i, err)
		}
		b := botID
		if err := st.prodStore.IntegrationDomainPolicies().Put(acmeCtx, prodcap.IntegrationDomainPolicy{
			ID:                 prodcap.NewULID(),
			AccountID:          acmeAccountID,
			BotID:              &b,
			Domain:             "many-bots.example.com",
			RoutingMode:        string(portprodcap.RoutingModeAskOnDiscover),
			DeniedConnectors:   prodcap.JSONText(`[]`),
			ApprovedConnectors: prodcap.JSONText(`[]`),
			UpdatedBy:          "seed",
			UpdatedAt:          st.clock.Now(),
		}); err != nil {
			t.Fatalf("seed policy %d: %v", i, err)
		}
	}
	orgPolID := prodcap.NewULID()
	if err := st.prodStore.IntegrationDomainPolicies().Put(acmeCtx, prodcap.IntegrationDomainPolicy{
		ID:                 orgPolID,
		AccountID:          acmeAccountID,
		Domain:             "many-bots.example.com",
		RoutingMode:        string(portprodcap.RoutingModeDigitalPreferred),
		DeniedConnectors:   prodcap.JSONText(`[]`),
		ApprovedConnectors: prodcap.JSONText(`[]`),
		UpdatedBy:          "seed",
		UpdatedAt:          st.clock.Now(),
	}); err != nil {
		t.Fatalf("seed org policy: %v", err)
	}

	// PUT org-level policy for "many-bots.example.com" MUST find page-2 orgPolID and update it cleanly (200, same ID)!
	updOrg := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain": "many-bots.example.com", "routing_mode": "force_browser",
	}, nil, true)
	if updOrg.Code != http.StatusOK {
		t.Fatalf("upsert across >100 policies: status=%d body=%s", updOrg.Code, updOrg.Body.String())
	}
	if gotID := decodeJSON[gen.IntegrationDomainPolicy](t, updOrg).Id; gotID != orgPolID {
		t.Fatalf("expected upsert to reuse existing ID %s past page 1, got %s", orgPolID, gotID)
	}

	// 2. Concurrent PUTs on the same (accountID, domain) succeed cleanly without TOCTOU duplicates.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
				"domain":       "concurrent.example.com",
				"routing_mode": "force_browser",
				"reason":       fmt.Sprintf("worker-%d", idx),
			}, nil, false)
			if rec.Code != http.StatusOK {
				errs <- fmt.Errorf("worker %d status=%d body=%s", idx, rec.Code, rec.Body.String())
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// 3. Same-tenant explicit ID colliding with another same-tenant scope -> 409 Conflict (NOT 404!).
	pA := decodeJSON[gen.IntegrationDomainPolicy](t, st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain": "scope-a.example.com", "routing_mode": "digital_preferred",
	}, nil, true))
	_ = st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain": "scope-b.example.com", "routing_mode": "digital_preferred",
	}, nil, true)
	conflictRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"id": pA.Id, "domain": "scope-b.example.com", "routing_mode": "force_browser",
	}, nil, false)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("same-tenant scope collision by explicit id: status=%d, want 409; body=%s", conflictRec.Code, conflictRec.Body.String())
	}

	// Cross-tenant explicit ID -> 404 Not Found.
	crossRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@globex.test", "globex", map[string]any{
		"id": pA.Id, "domain": "globex.example.com", "routing_mode": "force_browser",
	}, nil, false)
	if crossRec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant explicit id: status=%d, want 404; body=%s", crossRec.Code, crossRec.Body.String())
	}
}

// TestBugbotR1_11_StrictRFC1123DomainValidation verifies Finding #11:
//   - Rejects wildcards '*', '?', '#', raw IPv4/IPv6, overlong labels, ports,
//     paths, leading/trailing hyphens, and numeric TLDs with 422 /domain.
func TestBugbotR1_11_StrictRFC1123DomainValidation(t *testing.T) {
	st := setupTestStack(t)

	overlongLabel := strings.Repeat("a", 64) + ".example.com"
	overlongTotal := strings.Repeat("a.", 128) + "com"
	badDomains := []string{
		"*.example.com",
		"example.com?foo=bar",
		"example.com#frag",
		"192.168.1.1",
		"127.0.0.1",
		"::1",
		"[::1]",
		"localhost",
		"foo.123",
		"-leading.example.com",
		"trailing-.example.com",
		overlongLabel,
		overlongTotal,
		"example.com:8443",
		"example.com/path",
		"bad_underscore.example.com",
	}
	for _, dom := range badDomains {
		rec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
			"domain": dom, "routing_mode": "force_browser",
		}, nil, false)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad domain %q: status=%d, want 422; body=%s", dom, rec.Code, rec.Body.String())
		}
	}

	okRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain": "API-V2.Sub-1.Example.COM", "routing_mode": "digital_preferred",
	}, nil, true)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid RFC-1123 domain: status=%d body=%s", okRec.Code, okRec.Body.String())
	}
	if got := decodeJSON[gen.IntegrationDomainPolicy](t, okRec).Domain; got != "api-v2.sub-1.example.com" {
		t.Fatalf("expected canonical lowercase domain, got %q", got)
	}
}

// TestBugbotR1_12_DecideDiscoveredIntegrationTypingFailClosedMergeAndEnqueue verifies Finding #12:
//   - Rejects non-string bot_id / reason with 422.
//   - Fails closed (503) if domainPolicies == nil without mutating discoveries.
//   - Preserves and merges existing denied_connectors inside InTx and enqueues
//     CmdIntegrationDomainPolicyPut.
func TestBugbotR1_12_DecideDiscoveredIntegrationTypingFailClosedMergeAndEnqueue(t *testing.T) {
	st := setupTestStack(t)

	// 1. Seed existing policy on linear.app with denied_connectors: ["prior-connector"].
	initPol := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain":              "linear.app",
		"routing_mode":        "digital_preferred",
		"denied_connectors":   []string{"prior-connector"},
		"approved_connectors": []string{"approved-old"},
	}, nil, true)
	if initPol.Code != http.StatusOK {
		t.Fatalf("seed policy: %d %s", initPol.Code, initPol.Body.String())
	}

	// Discover linear.app candidate.
	discRec := st.do(http.MethodPost, "/api/v1/integrations/discover", "owner@acme.test", "acme", map[string]any{
		"domain": "linear.app",
	}, nil, true)
	disc := decodeJSON[gen.IntegrationDiscoverResponse](t, discRec)
	if len(disc.Items) == 0 {
		t.Fatalf("expected discovered items for linear.app")
	}
	recID := disc.Items[0].Id

	// 2. Non-string bot_id and reason -> 422!
	for _, body := range []map[string]any{
		{"decision": "deny", "bot_id": 12345},
		{"decision": "deny", "reason": map[string]any{"bad": true}},
		{"decision": 999},
	} {
		rec := st.do(http.MethodPost, "/api/v1/integrations/discover/"+recID+":decide", "owner@acme.test", "acme", body, nil, false)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("non-string field %+v: status=%d, want 422; body=%s", body, rec.Code, rec.Body.String())
		}
	}

	// 3. domainPolicies == nil -> fail closed 503 AND discovery row stays "discovered"!
	hNoPol := apimcp.NewHandler(apimcp.Config{
		Discoveries: st.prodStore.DiscoveredIntegrations(),
		Enforcer:    st.enforcer,
		Clock:       st.clock,
	})
	muxNoPol := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, hNoPol), gen.ChiServerOptions{
		BaseRouter:  muxNoPol,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})
	req503 := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/integrations/discover/"+recID+":decide",
		strings.NewReader(`{"decision":"deny_and_force_browser"}`))
	req503.Header.Set("Content-Type", "application/json")
	req503.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	rec503 := httptest.NewRecorder()
	muxNoPol.ServeHTTP(rec503, req503)
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil domainPolicies on deny_and_force_browser: status=%d, want 503", rec503.Code)
	}
	stillDisc, err := st.prodStore.DiscoveredIntegrations().Get(ports.WithAccount(context.Background(), acmeAccountID), recID)
	if err != nil || stillDisc.Status != string(portprodcap.DiscoveryStatusDiscovered) {
		t.Fatalf("discovery row mutated despite 503: status=%q err=%v", stillDisc.Status, err)
	}

	// 4. deny_and_force_browser merges prior-connector + new connector AND enqueues CmdIntegrationDomainPolicyPut!
	cmdsBefore := len(st.commands.List(acmeAccountID, deviceIDOne))
	decRec := st.do(http.MethodPost, "/api/v1/integrations/discover/"+recID+":decide", "owner@acme.test", "acme", map[string]any{
		"decision": "deny_and_force_browser",
		"reason":   "Force browser for Linear",
	}, nil, true)
	if decRec.Code != http.StatusOK {
		t.Fatalf("decide deny_and_force_browser: %d %s", decRec.Code, decRec.Body.String())
	}
	dec := decodeJSON[gen.IntegrationDecisionResponse](t, decRec)
	if dec.Policy == nil || dec.Policy.DeniedConnectors == nil {
		t.Fatalf("expected updated policy with denied_connectors, got %+v", dec.Policy)
	}
	foundPrior := false
	for _, c := range *dec.Policy.DeniedConnectors {
		if c == "prior-connector" {
			foundPrior = true
		}
	}
	if !foundPrior || len(*dec.Policy.DeniedConnectors) < 2 {
		t.Fatalf("existing denied_connectors were clobbered: got %v", *dec.Policy.DeniedConnectors)
	}
	if dec.Policy.ApprovedConnectors != nil && len(*dec.Policy.ApprovedConnectors) > 0 {
		t.Fatalf("expected approved_connectors cleared on force_browser, got %v", *dec.Policy.ApprovedConnectors)
	}
	cmdsAfter := st.commands.List(acmeAccountID, deviceIDOne)
	if len(cmdsAfter) <= cmdsBefore || cmdsAfter[len(cmdsAfter)-1].Type != apimcp.CmdIntegrationDomainPolicyPut {
		t.Fatalf("expected %s command enqueued by decide, got %+v", apimcp.CmdIntegrationDomainPolicyPut, cmdsAfter)
	}
}

// TestBugbotR1_13_DiscoverDomainIntegrationsFailClosedAndSkipForceBrowser verifies Finding #13:
//   - Non-string domain/url/bot_id return 422.
//   - Non-ErrNotFound lookupDomainPolicy error fails closed (500) without probing.
//   - force_browser domain skips all detector probes completely.
func TestBugbotR1_13_DiscoverDomainIntegrationsFailClosedAndSkipForceBrowser(t *testing.T) {
	st := setupTestStack(t)

	// 1. Non-string JSON types -> 422.
	for _, body := range []map[string]any{
		{"domain": 123},
		{"url": []string{"https://linear.app"}},
		{"domain": "linear.app", "bot_id": 456},
	} {
		rec := st.do(http.MethodPost, "/api/v1/integrations/discover", "owner@acme.test", "acme", body, nil, false)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("discover bad field type %+v: status=%d, want 422; body=%s", body, rec.Code, rec.Body.String())
		}
	}

	// 2. Failing lookupDomainPolicy fails closed (500) and never invokes detectors.
	probeDet := &countingDetector{name: "counting"}
	hErrPol := apimcp.NewHandler(apimcp.Config{
		DomainPolicies: failingPolicyStore{
			IntegrationDomainPolicyStore: st.prodStore.IntegrationDomainPolicies(),
			lookupErr:                    errors.New("db timeout"),
		},
		Detectors: []portprodcap.IntegrationDetector{probeDet},
		Enforcer:  st.enforcer,
		Clock:     st.clock,
	})
	muxErrPol := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, hErrPol), gen.ChiServerOptions{
		BaseRouter:  muxErrPol,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})
	reqErr := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/integrations/discover",
		strings.NewReader(`{"domain":"linear.app"}`))
	reqErr.Header.Set("Content-Type", "application/json")
	reqErr.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	recErr := httptest.NewRecorder()
	muxErrPol.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusInternalServerError {
		t.Fatalf("lookupDomainPolicy failure should fail closed 500, got %d body=%s", recErr.Code, recErr.Body.String())
	}
	if probeDet.calls.Load() != 0 {
		t.Fatalf("detector probed despite policy lookup error: calls=%d", probeDet.calls.Load())
	}

	// 3. force_browser policy skips detector probes completely.
	_ = st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain": "browser-only.example.com", "routing_mode": "force_browser",
	}, nil, true)

	hSkip := apimcp.NewHandler(apimcp.Config{
		Directory:      st.prodStore.KnownConnectorDirectory(),
		DomainPolicies: st.prodStore.IntegrationDomainPolicies(),
		Discoveries:    st.prodStore.DiscoveredIntegrations(),
		Detectors:      []portprodcap.IntegrationDetector{probeDet},
		IntegrationsTx: st.prodStore,
		Enforcer:       st.enforcer,
		Clock:          st.clock,
	})
	muxSkip := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, hSkip), gen.ChiServerOptions{
		BaseRouter:  muxSkip,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})
	reqSkip := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/integrations/discover",
		strings.NewReader(`{"domain":"browser-only.example.com"}`))
	reqSkip.Header.Set("Content-Type", "application/json")
	reqSkip.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	recSkip := httptest.NewRecorder()
	muxSkip.ServeHTTP(recSkip, reqSkip)
	if recSkip.Code != http.StatusOK {
		t.Fatalf("discover force_browser domain: status=%d body=%s", recSkip.Code, recSkip.Body.String())
	}
	if probeDet.calls.Load() != 0 {
		t.Fatalf("detector MUST NOT be invoked for force_browser domain, got %d calls", probeDet.calls.Load())
	}
	skipRes := decodeJSON[gen.IntegrationDiscoverResponse](t, recSkip)
	if skipRes.RoutingMode != gen.IntegrationDiscoverResponseRoutingModeForceBrowser || len(skipRes.Items) != 0 {
		t.Fatalf("expected force_browser with 0 items, got %+v", skipRes)
	}
}

// TestBugbotR1_14_ApprovedConnectorsEnforcedAndContradictoryListsRejected verifies Finding #14:
//   - Rejects contradictory approved_connectors / denied_connectors overlap and
//     rejects approved_connectors set on force_browser with 422.
//   - Enforces ApprovedConnectors allowlist in TestMcpServer on digital_only
//     (and non-empty approved lists).
func TestBugbotR1_14_ApprovedConnectorsEnforcedAndContradictoryListsRejected(t *testing.T) {
	st := setupTestStack(t)

	// 1. Contradictory overlap -> 422 /approved_connectors.
	overlapRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain":              "contradict.example.com",
		"routing_mode":        "digital_only",
		"approved_connectors": []string{"linear"},
		"denied_connectors":   []string{"linear"},
	}, nil, false)
	if overlapRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("overlapping approved/denied: status=%d, want 422; body=%s", overlapRec.Code, overlapRec.Body.String())
	}

	// 2. approved_connectors set on force_browser -> 422 /approved_connectors.
	fbApprovedRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain":              "contradict.example.com",
		"routing_mode":        "force_browser",
		"approved_connectors": []string{"linear"},
	}, nil, false)
	if fbApprovedRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("force_browser with approved_connectors: status=%d, want 422; body=%s", fbApprovedRec.Code, fbApprovedRec.Body.String())
	}

	// 3. digital_only with approved_connectors: ["approved-linear"] allows approved server and blocks unapproved server.
	okPol := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain":              "strict-digital.example.com",
		"routing_mode":        "digital_only",
		"approved_connectors": []string{"approved-linear"},
	}, nil, true)
	if okPol.Code != http.StatusOK {
		t.Fatalf("put digital_only policy: %d %s", okPol.Code, okPol.Body.String())
	}

	approvedSrv := decodeJSON[gen.McpServer](t, st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":         "approved-srv",
		"transport":    "streamable-http",
		"runs_on":      "cloud",
		"url":          "https://mcp.strict-digital.example.com/v1",
		"connector_id": "approved-linear",
	}, nil, true))
	unapprovedSrv := decodeJSON[gen.McpServer](t, st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":         "rogue-srv",
		"transport":    "streamable-http",
		"runs_on":      "cloud",
		"url":          "https://mcp.strict-digital.example.com/v2",
		"connector_id": "rogue-connector",
	}, nil, true))

	testApproved := decodeJSON[gen.McpTestResult](t, st.do(http.MethodPost, "/api/v1/mcp/servers/"+derefStr(approvedSrv.Id)+"/test", "owner@acme.test", "acme", map[string]any{}, nil, true))
	if !testApproved.Ok || testApproved.Health != string(registry.HealthHealthy) {
		t.Fatalf("approved connector on digital_only should pass: %+v", testApproved)
	}

	testRogue := decodeJSON[gen.McpTestResult](t, st.do(http.MethodPost, "/api/v1/mcp/servers/"+derefStr(unapprovedSrv.Id)+"/test", "owner@acme.test", "acme", map[string]any{}, nil, true))
	if testRogue.Ok || testRogue.Health != "blocked_by_policy" {
		t.Fatalf("unapproved connector on digital_only MUST be blocked: %+v", testRogue)
	}
}
