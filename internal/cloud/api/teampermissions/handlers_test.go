package teampermissions_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/load"
	inferencetiersapi "github.com/hugo-ai/hugo/internal/cloud/api/inferencetiers"
	mcpapi "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	pluginsapi "github.com/hugo-ai/hugo/internal/cloud/api/plugins"
	skillsapi "github.com/hugo-ai/hugo/internal/cloud/api/skills"
	teampermissionsapi "github.com/hugo-ai/hugo/internal/cloud/api/teampermissions"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	acmeAcctID   = "01J0000000000000000000ACME"
	globexAcctID = "01J0000000000000000000GLOB"
	acmeOwnerID  = "01J00000000000000000ACME01"
	acmeAdminID  = "01J00000000000000000ACME02"
	acmeMemberID = "01J00000000000000000ACME03"
	acmeViewerID = "01J00000000000000000ACME04"
	acmeApprID   = "01J00000000000000000ACME05"
	operatorID   = "01J00000000000000000OPER01"
	globexOwnID  = "01J00000000000000000GLOB01"
)

type fixedClk struct{ t time.Time }

func (c fixedClk) Now() time.Time { return c.t }
func (c fixedClk) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.t.Add(d)
	return ch
}

type testHarness struct {
	permHandler   *teampermissionsapi.Handler
	permStore     *permstore.Store
	tiersHandler  *inferencetiersapi.Handler
	tiersStore    *tiersstore.Store
	mcpHandler    *mcpapi.Handler
	skillsHandler *skillsapi.Handler
	pluginHandler *pluginsapi.Handler
	discoveries   ports.Repo[prodcap.DiscoveredIntegration]
	enforcer      *authzenforcer.Enforcer
	db            *gorm.DB
	clk           fixedClk
}

func newHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()
	clk := fixedClk{t: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
	dbPath := filepath.Join(t.TempDir(), "cr036.db")
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	db := cs.DB()
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB: %v", err)
	}
	if err := prodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	if err := db.Exec(`INSERT INTO accounts(id, slug, name, kind, plan_id, created_at) VALUES
		(?, 'acme', 'Acme Corp', 'org', 'pro', '2026-12-14T00:00:00Z'),
		(?, 'globex', 'Globex Solo', 'personal', 'free', '2026-12-14T00:00:00Z')`, acmeAcctID, globexAcctID).Error; err != nil {
		t.Fatalf("insert accounts: %v", err)
	}
	if err := db.Exec(`INSERT INTO users(id, email, display_name, auth_type, status, created_at) VALUES
		(?, 'owner@acme.test', 'Acme Owner', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'admin@acme.test', 'Acme Admin', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'member@acme.test', 'Acme Member', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'viewer@acme.test', 'Acme Viewer', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'approver@acme.test', 'Acme Approver', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'operator@hugo.test', 'Platform Operator', 'oidc', 'active', '2026-12-14T00:00:00Z'),
		(?, 'owner@globex.test', 'Globex Solo', 'oidc', 'active', '2026-12-14T00:00:00Z')`,
		acmeOwnerID, acmeAdminID, acmeMemberID, acmeViewerID, acmeApprID, operatorID, globexOwnID).Error; err != nil {
		t.Fatalf("insert users: %v", err)
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("test-kek-v1", map[string][]byte{"test-kek-v1": raw[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(ring.Close)
	cipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	pStore, err := permstore.New(permstore.DialectSQLite, db, permstore.WithClock(clk), permstore.WithCipher(cipher))
	if err != nil {
		t.Fatalf("permstore.New: %v", err)
	}
	if err := pStore.EnsureSchema(ctx); err != nil {
		t.Fatalf("permstore.EnsureSchema: %v", err)
	}

	tStore, err := tiersstore.New(tiersstore.DialectSQLite, db, tiersstore.WithClock(clk), tiersstore.WithCipher(cipher))
	if err != nil {
		t.Fatalf("tiersstore.New: %v", err)
	}
	if err := tStore.EnsureSchema(ctx); err != nil {
		t.Fatalf("tiersstore.EnsureSchema: %v", err)
	}

	if _, err := load.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default casbin policy: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: db, Clock: clk})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// Bind roles via Casbin g-rules (real Casbin policy matrix).
	roleBindings := []struct {
		uid, role, dom string
	}{
		{acmeOwnerID, "role:owner", authzenforcer.DomainForAccount(acmeAcctID)},
		{acmeAdminID, "role:admin", authzenforcer.DomainForAccount(acmeAcctID)},
		{acmeMemberID, "role:member", authzenforcer.DomainForAccount(acmeAcctID)},
		{acmeViewerID, "role:viewer", authzenforcer.DomainForAccount(acmeAcctID)},
		{acmeApprID, "role:approver", authzenforcer.DomainForAccount(acmeAcctID)},
		{operatorID, "role:operator", authzenforcer.PlatformDomain},
		{operatorID, "role:operator", authzenforcer.DomainForAccount(acmeAcctID)},
		{globexOwnID, "role:owner", authzenforcer.DomainForAccount(globexAcctID)},
	}
	for _, b := range roleBindings {
		if _, err := enf.Synced().AddGroupingPolicy(authzenforcer.SubjectForUser(b.uid), b.role, b.dom); err != nil {
			t.Fatalf("AddGroupingPolicy(%s,%s): %v", b.uid, b.role, err)
		}
	}

	permLookup := func() *permstore.Store { return pStore }
	tiersLookup := func() *tiersstore.Store { return tStore }

	permH, err := teampermissionsapi.New(teampermissionsapi.Config{
		Store:      pStore,
		TiersStore: tiersLookup,
		Enforcer:   enf,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("teampermissionsapi.New: %v", err)
	}

	tiersH, err := inferencetiersapi.New(inferencetiersapi.Config{
		Store:           tStore,
		DB:              db,
		Enforcer:        enf,
		TeamPermissions: permLookup,
		Clock:           clk,
	})
	if err != nil {
		t.Fatalf("inferencetiersapi.New: %v", err)
	}

	// Real SQLite repos sharing the migrated test DB for MCP, Prodcap, Skills, and Plugins enforcement verification.
	mcpStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, dbPath, mcpskills.WithClock(clk))
	if err != nil {
		t.Fatalf("mcpskills.Open: %v", err)
	}
	t.Cleanup(func() { _ = mcpStore.Close() })

	prodStore, err := prodcap.Open(ctx, prodcap.DialectSQLite, dbPath, prodcap.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcap.Open: %v", err)
	}
	t.Cleanup(func() { _ = prodStore.Close() })

	mcpH := mcpapi.NewHandler(mcpapi.Config{
		Servers:               mcpStore.MCPServers(),
		Discoveries:           prodStore.DiscoveredIntegrations(),
		DomainPolicies:        prodStore.IntegrationDomainPolicies(),
		Enforcer:              enf,
		Clock:                 clk,
		AllowPrivateEndpoints: true,
		TeamPermissions:       permLookup,
	})

	skillsH, err := skillsapi.New(skillsapi.Config{
		Skills:          mcpStore.Skills(),
		Revisions:       mcpStore.SkillRevisions(),
		Blobs:           fakes.NewMemoryBlobs(clk),
		Clock:           clk,
		TeamPermissions: permLookup,
	})
	if err != nil {
		t.Fatalf("skillsapi.New: %v", err)
	}

	plugH, err := pluginsapi.NewHandler(pluginsapi.Config{
		Repo:            mcpStore.PluginsInstalled(),
		Clock:           clk,
		TeamPermissions: permLookup,
	})
	if err != nil {
		t.Fatalf("pluginsapi.NewHandler: %v", err)
	}

	return &testHarness{
		permHandler:   permH,
		permStore:     pStore,
		tiersHandler:  tiersH,
		tiersStore:    tStore,
		mcpHandler:    mcpH,
		skillsHandler: skillsH,
		pluginHandler: plugH,
		discoveries:   prodStore.DiscoveredIntegrations(),
		enforcer:      enf,
		db:            cs.DB(),
		clk:           clk,
	}
}

func reqWithAuth(method, path, accountID, userID string, body any) *http.Request {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	ctx := ports.WithAccount(req.Context(), accountID)
	ctx = authzenforcer.WithPrincipal(ctx, authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(userID),
		AccountID: accountID,
		UserID:    userID,
	})
	return req.WithContext(ctx)
}

func decodeErrCode(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &env)
	if env.Error.Code != "" {
		return env.Error.Code
	}
	return env.Code
}

func TestCR036_AC1_PersonalMCPAndAllowlistGovernance(t *testing.T) {
	h := newHarness(t)

	// 1. Reject bare wildcard allowlist pattern with 422.
	rec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(rec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_mcp": true,
		"mcp_allowlist":      []string{"*"},
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for bare wildcard allowlist, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Disable personal MCP -> POST /api/v1/mcp/servers fails closed with 403 personal_mcp_disabled.
	rec = httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(rec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_mcp": false,
		"mcp_allowlist":      []string{"https://mcp.linear.app/*"},
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions: %d %s", rec.Code, rec.Body.String())
	}

	mcpRec := httptest.NewRecorder()
	h.mcpHandler.CreateMcpServer(mcpRec, reqWithAuth(http.MethodPost, "/api/v1/mcp/servers", acmeAcctID, acmeMemberID, map[string]any{
		"name":      "linear-personal",
		"transport": "streamable-http",
		"url":       "https://mcp.linear.app/mcp",
	}), gen.CreateMcpServerParams{})
	if mcpRec.Code != http.StatusForbidden || decodeErrCode(t, mcpRec.Body.Bytes()) != permstore.CodePersonalMCPDisabled {
		t.Fatalf("expected 403 %s, got %d %s", permstore.CodePersonalMCPDisabled, mcpRec.Code, mcpRec.Body.String())
	}

	// 3. Re-enable personal MCP with strict allowlist -> non-allowlisted host & spoofed suffix fail with 403 mcp_not_allowlisted.
	rec = httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(rec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_mcp": true,
		"mcp_allowlist":      []string{"https://mcp.linear.app/*"},
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions re-enable: %d %s", rec.Code, rec.Body.String())
	}

	spoofRec := httptest.NewRecorder()
	h.mcpHandler.CreateMcpServer(spoofRec, reqWithAuth(http.MethodPost, "/api/v1/mcp/servers", acmeAcctID, acmeMemberID, map[string]any{
		"name":      "spoof-linear",
		"transport": "streamable-http",
		"url":       "https://mcp.linear.app.evil.com/mcp",
	}), gen.CreateMcpServerParams{})
	if spoofRec.Code != http.StatusForbidden || decodeErrCode(t, spoofRec.Body.Bytes()) != permstore.CodeMCPNotAllowlisted {
		t.Fatalf("expected 403 %s for spoofed host, got %d %s", permstore.CodeMCPNotAllowlisted, spoofRec.Code, spoofRec.Body.String())
	}

	// 4. Allowlisted URL succeeds!
	okRec := httptest.NewRecorder()
	h.mcpHandler.CreateMcpServer(okRec, reqWithAuth(http.MethodPost, "/api/v1/mcp/servers", acmeAcctID, acmeMemberID, map[string]any{
		"name":      "linear-personal",
		"transport": "streamable-http",
		"url":       "https://mcp.linear.app/mcp",
	}), gen.CreateMcpServerParams{})
	if okRec.Code != http.StatusOK && okRec.Code != http.StatusCreated {
		t.Fatalf("expected 200/201 for allowlisted personal MCP, got %d %s", okRec.Code, okRec.Body.String())
	}
}

func TestCR036_AC2_TeamMCPServersAndPerMemberAuthIsolation(t *testing.T) {
	h := newHarness(t)

	// Admin creates Team-Enabled MCP Server.
	rec := httptest.NewRecorder()
	h.permHandler.CreateTeamMcpServer(rec, reqWithAuth(http.MethodPost, "/api/v1/accounts/"+acmeAcctID+"/permissions/mcp-servers", acmeAcctID, acmeOwnerID, map[string]any{
		"name":            "team-linear",
		"display_name":    "Linear Engineering MCP",
		"server_url":      "https://mcp.linear.app/mcp",
		"transport":       "streamable_http",
		"auth_type":       "oauth",
		"required_scopes": []string{"read", "write"},
		"enabled":         true,
	}), acmeAcctID, gen.CreateTeamMcpServerParams{})
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateTeamMcpServer: %d %s", rec.Code, rec.Body.String())
	}
	var created gen.TeamMcpServer
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if !created.PerMemberAuth {
		t.Fatalf("expected per_member_auth=true")
	}

	// Owner connects their own personal token (never echoed).
	ownerSecret := "oauth_owner_super_secret_token_987"
	connRec := httptest.NewRecorder()
	h.permHandler.ConnectMyTeamMcpAuth(connRec, reqWithAuth(http.MethodPut, "/api/v1/me/team-mcp-servers/"+created.Id+"/auth", acmeAcctID, acmeOwnerID, map[string]any{
		"credential":   ownerSecret,
		"account_hint": "owner@acme.test",
		"scopes":       []string{"read", "write"},
	}), created.Id, gen.ConnectMyTeamMcpAuthParams{})
	if connRec.Code != http.StatusOK {
		t.Fatalf("ConnectMyTeamMcpAuth(owner): %d %s", connRec.Code, connRec.Body.String())
	}
	if strings.Contains(connRec.Body.String(), ownerSecret) {
		t.Fatalf("response leaked plaintext owner token")
	}

	// Member lists Team MCP servers -> MUST see disconnected, NEVER owner's token/hint.
	memRec := httptest.NewRecorder()
	h.permHandler.ListMyTeamMcpServers(memRec, reqWithAuth(http.MethodGet, "/api/v1/me/team-mcp-servers", acmeAcctID, acmeMemberID, nil))
	if memRec.Code != http.StatusOK {
		t.Fatalf("ListMyTeamMcpServers(member): %d %s", memRec.Code, memRec.Body.String())
	}
	var memList gen.MemberTeamMcpServerList
	_ = json.Unmarshal(memRec.Body.Bytes(), &memList)
	if len(memList.Items) != 1 || memList.Items[0].MemberAuthStatus != gen.MemberTeamMcpServerMemberAuthStatusDisconnected || memList.Items[0].MemberAccountHint != nil {
		t.Fatalf("member must NOT share owner auth: %+v", memList.Items)
	}

	// Member connects & disconnects own token; Owner stays connected.
	memConnRec := httptest.NewRecorder()
	h.permHandler.ConnectMyTeamMcpAuth(memConnRec, reqWithAuth(http.MethodPut, "/api/v1/me/team-mcp-servers/"+created.Id+"/auth", acmeAcctID, acmeMemberID, map[string]any{
		"credential":   "oauth_member_own_token_456",
		"account_hint": "member@acme.test",
		"scopes":       []string{"read"},
	}), created.Id, gen.ConnectMyTeamMcpAuthParams{})
	if memConnRec.Code != http.StatusOK {
		t.Fatalf("ConnectMyTeamMcpAuth(member): %d %s", memConnRec.Code, memConnRec.Body.String())
	}

	discRec := httptest.NewRecorder()
	h.permHandler.DisconnectMyTeamMcpAuth(discRec, reqWithAuth(http.MethodDelete, "/api/v1/me/team-mcp-servers/"+created.Id+"/auth", acmeAcctID, acmeMemberID, nil), created.Id)
	if discRec.Code != http.StatusOK {
		t.Fatalf("DisconnectMyTeamMcpAuth(member): %d %s", discRec.Code, discRec.Body.String())
	}

	// Owner remains connected (aggregate connected_member_count == 1).
	adminListRec := httptest.NewRecorder()
	h.permHandler.ListTeamMcpServers(adminListRec, reqWithAuth(http.MethodGet, "/api/v1/accounts/"+acmeAcctID+"/permissions/mcp-servers", acmeAcctID, acmeOwnerID, nil), acmeAcctID)
	var adminList gen.TeamMcpServerList
	_ = json.Unmarshal(adminListRec.Body.Bytes(), &adminList)
	if len(adminList.Items) != 1 || adminList.Items[0].ConnectedMemberCount != 1 {
		t.Fatalf("expected connected_member_count=1 after member disconnect, got %+v", adminList.Items)
	}
}

func TestCR036_AC3_IntegrationsGovernance(t *testing.T) {
	h := newHarness(t)

	// Upsert Team Integration + disable personal integrations.
	rec := httptest.NewRecorder()
	h.permHandler.UpsertTeamSharedIntegration(rec, reqWithAuth(http.MethodPost, "/api/v1/accounts/"+acmeAcctID+"/permissions/integrations", acmeAcctID, acmeOwnerID, map[string]any{
		"integration_key": "linear",
		"display_name":    "Linear Issue Tracking",
		"category":        "engineering",
		"auth_mode":       "per_member_oauth",
		"enabled":         true,
	}), acmeAcctID, gen.UpsertTeamSharedIntegrationParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("UpsertTeamSharedIntegration: %d %s", rec.Code, rec.Body.String())
	}

	putRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(putRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_integrations": false,
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions: %d %s", putRec.Code, putRec.Body.String())
	}

	// Seed a pending discovered integration and verify `approve` returns 403 while `deny` is allowed.
	discID := "01J0000000000000000DISC001"
	ctx := ports.WithAccount(context.Background(), acmeAcctID)
	if err := h.discoveries.Put(ctx, prodcap.DiscoveredIntegration{
		ID:             discID,
		AccountID:      acmeAcctID,
		Domain:         "notion.so",
		Protocol:       string(portprodcap.ProtocolWellKnownMCP),
		EndpointURL:    "https://mcp.notion.so/mcp",
		OriginVerified: true,
		TrustTier:      "verified",
		Status:         string(portprodcap.DiscoveryStatusDiscovered),
		Metadata:       prodcap.JSONText(`{}`),
		DiscoveredAt:   h.clk.Now(),
		ExpiresAt:      h.clk.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed discovery: %v", err)
	}

	approveRec := httptest.NewRecorder()
	h.mcpHandler.DecideDiscoveredIntegration(approveRec, reqWithAuth(http.MethodPost, "/api/v1/integrations/discover/"+discID+":decide", acmeAcctID, acmeOwnerID, map[string]any{
		"decision": "approve",
	}), discID, gen.DecideDiscoveredIntegrationParams{})
	if approveRec.Code != http.StatusForbidden || decodeErrCode(t, approveRec.Body.Bytes()) != permstore.CodePersonalIntegrationsDisabled {
		t.Fatalf("expected 403 %s on approve, got %d %s", permstore.CodePersonalIntegrationsDisabled, approveRec.Code, approveRec.Body.String())
	}

	// Enabling digital routing policy fails closed with 403 personal_integrations_disabled.
	polRec := httptest.NewRecorder()
	h.mcpHandler.PutDomainRoutingPolicy(polRec, reqWithAuth(http.MethodPut, "/api/v1/integrations/domain-policies", acmeAcctID, acmeOwnerID, map[string]any{
		"domain":       "notion.so",
		"routing_mode": "digital_preferred",
	}), gen.PutDomainRoutingPolicyParams{})
	if polRec.Code != http.StatusForbidden || decodeErrCode(t, polRec.Body.Bytes()) != permstore.CodePersonalIntegrationsDisabled {
		t.Fatalf("expected 403 %s on PutDomainRoutingPolicy, got %d %s", permstore.CodePersonalIntegrationsDisabled, polRec.Code, polRec.Body.String())
	}
}

func TestCR036_AC4_SkillsGovernance(t *testing.T) {
	h := newHarness(t)

	rec := httptest.NewRecorder()
	h.permHandler.UpsertTeamSharedSkill(rec, reqWithAuth(http.MethodPost, "/api/v1/accounts/"+acmeAcctID+"/permissions/skills", acmeAcctID, acmeOwnerID, map[string]any{
		"skill_key":    "weekly-report",
		"display_name": "Weekly Executive Report",
		"enabled":      true,
	}), acmeAcctID, gen.UpsertTeamSharedSkillParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("UpsertTeamSharedSkill: %d %s", rec.Code, rec.Body.String())
	}

	putRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(putRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_skills": false,
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions: %d %s", putRec.Code, putRec.Body.String())
	}

	// POST /api/v1/skills MUST fail closed with 403 personal_skills_disabled.
	skRec := httptest.NewRecorder()
	h.skillsHandler.CreateSkill(skRec, reqWithAuth(http.MethodPost, "/api/v1/skills", acmeAcctID, acmeMemberID, map[string]any{
		"skill_md": "---\nname: my-personal-skill\ndescription: test\n---\nBody",
	}), gen.CreateSkillParams{})
	if skRec.Code != http.StatusForbidden || decodeErrCode(t, skRec.Body.Bytes()) != permstore.CodePersonalSkillsDisabled {
		t.Fatalf("expected 403 %s on CreateSkill, got %d %s", permstore.CodePersonalSkillsDisabled, skRec.Code, skRec.Body.String())
	}
}

func TestCR036_AC5_PluginsGovernance(t *testing.T) {
	h := newHarness(t)

	// Approve one Team plugin and disable personal plugins.
	rec := httptest.NewRecorder()
	h.permHandler.UpsertTeamSharedPlugin(rec, reqWithAuth(http.MethodPost, "/api/v1/accounts/"+acmeAcctID+"/permissions/plugins", acmeAcctID, acmeOwnerID, map[string]any{
		"plugin_name":    "acme-crm",
		"display_name":   "Acme CRM Connector",
		"pinned_version": "1.4.0",
		"enabled":        true,
	}), acmeAcctID, gen.UpsertTeamSharedPluginParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("UpsertTeamSharedPlugin: %d %s", rec.Code, rec.Body.String())
	}

	putRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(putRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_plugins": false,
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions: %d %s", putRec.Code, putRec.Body.String())
	}

	// Installing an unlisted personal plugin fails closed with 403 personal_plugins_disabled.
	plugRec := httptest.NewRecorder()
	h.pluginHandler.InstallPlugin(plugRec, reqWithAuth(http.MethodPost, "/api/v1/plugins", acmeAcctID, acmeMemberID, map[string]any{
		"name":         "unlisted-personal-plugin",
		"version":      "1.0.0",
		"digest":       "sha256:0000000000000000000000000000000000000000000000000000000000000001",
		"signature_ok": true,
		"consent":      map[string]any{"granted": true},
	}), gen.InstallPluginParams{})
	if plugRec.Code != http.StatusForbidden || decodeErrCode(t, plugRec.Body.Bytes()) != permstore.CodePersonalPluginsDisabled {
		t.Fatalf("expected 403 %s on unlisted InstallPlugin, got %d %s", permstore.CodePersonalPluginsDisabled, plugRec.Code, plugRec.Body.String())
	}

	// Installing the Team-approved plugin succeeds even while allow_personal_plugins is false.
	teamPlugRec := httptest.NewRecorder()
	h.pluginHandler.InstallPlugin(teamPlugRec, reqWithAuth(http.MethodPost, "/api/v1/plugins", acmeAcctID, acmeMemberID, map[string]any{
		"name":         "acme-crm",
		"version":      "1.4.0",
		"digest":       "sha256:0000000000000000000000000000000000000000000000000000000000000002",
		"signature_ok": true,
		"consent":      map[string]any{"granted": true},
	}), gen.InstallPluginParams{})
	if teamPlugRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for Team-approved plugin install, got %d %s", teamPlugRec.Code, teamPlugRec.Body.String())
	}
}

func TestCR036_AC6_ModelsBYOKAndCloudInferenceSync(t *testing.T) {
	h := newHarness(t)

	// Disable allow_personal_byok and cloud_inference_enabled via Team Permissions.
	putRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(putRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_byok":     false,
		"cloud_inference_enabled": false,
		"allowed_models":          []string{"hugo/fast"},
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions: %d %s", putRec.Code, putRec.Body.String())
	}

	// Verify sync to team_inference_policies.
	tPol, exists, err := h.tiersStore.GetTeamPolicy(context.Background(), acmeAcctID)
	if err != nil || !exists || tPol.TeamTokenEnabled || len(tPol.EnabledModels) != 1 || tPol.EnabledModels[0] != "hugo/fast" {
		t.Fatalf("expected synced team_inference_policies, got exists=%v pol=%+v err=%v", exists, tPol, err)
	}

	// Member attempting to add a Personal BYOK key fails closed with 403 personal_byok_disabled.
	byokRec := httptest.NewRecorder()
	h.tiersHandler.CreateMyByokKey(byokRec, reqWithAuth(http.MethodPost, "/api/v1/me/byok/keys", acmeAcctID, acmeMemberID, map[string]any{
		"provider": "openai",
		"label":    "Personal OpenAI",
		"api_key":  "sk-personal-test-key-123456",
	}), gen.CreateMyByokKeyParams{})
	if byokRec.Code != http.StatusForbidden || decodeErrCode(t, byokRec.Body.Bytes()) != permstore.CodePersonalBYOKDisabled {
		t.Fatalf("expected 403 %s on CreateMyByokKey, got %d %s", permstore.CodePersonalBYOKDisabled, byokRec.Code, byokRec.Body.String())
	}

	// Available models suppresses team_token_available and personal_byok when disabled.
	availRec := httptest.NewRecorder()
	h.tiersHandler.ListMyAvailableModels(availRec, reqWithAuth(http.MethodGet, "/api/v1/me/available-models", acmeAcctID, acmeMemberID, nil))
	if availRec.Code != http.StatusOK {
		t.Fatalf("ListMyAvailableModels: %d %s", availRec.Code, availRec.Body.String())
	}
	var avail gen.AvailableModelsResponse
	_ = json.Unmarshal(availRec.Body.Bytes(), &avail)
	if avail.TeamTokenAvailable || len(avail.PersonalByok) != 0 {
		t.Fatalf("expected team_token_available=false and empty personal_byok, got %+v", avail)
	}
}

func TestCR036_AC7_WorkspaceCapabilitiesTenancyPromptsAndStorage(t *testing.T) {
	h := newHarness(t)

	// Set restrictive Team Permissions for acme.
	putRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(putRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_skills":  false,
		"allow_personal_plugins": false,
		"allow_personal_byok":    false,
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions: %d", putRec.Code)
	}

	// 1. Regular Org member: Prompts HIDDEN, Storage HIDDEN, personal flags false.
	memRec := httptest.NewRecorder()
	h.permHandler.GetMyWorkspaceCapabilities(memRec, reqWithAuth(http.MethodGet, "/api/v1/me/workspace-capabilities", acmeAcctID, acmeMemberID, nil))
	if memRec.Code != http.StatusOK {
		t.Fatalf("member capabilities: %d %s", memRec.Code, memRec.Body.String())
	}
	var memCaps gen.WorkspaceCapabilities
	_ = json.Unmarshal(memRec.Body.Bytes(), &memCaps)
	if memCaps.MembershipStatus != gen.WorkspaceCapabilitiesMembershipStatusMember || memCaps.CanAccessPrompts || memCaps.CanAccessUserStorage || memCaps.CanAccessPortalStorage {
		t.Fatalf("regular Org member must hide Prompts and User Storage: %+v", memCaps)
	}
	if memCaps.SettingsMenu.Prompts.Visible || memCaps.SettingsMenu.Storage.Visible || memCaps.SettingsMenu.Skills.Enabled || memCaps.SettingsMenu.Byok.Enabled {
		t.Fatalf("unexpected member settings_menu: %+v", memCaps.SettingsMenu)
	}

	// 2. Org Owner: Prompts VISIBLE, User Storage HIDDEN, Portal Storage TRUE.
	ownRec := httptest.NewRecorder()
	h.permHandler.GetMyWorkspaceCapabilities(ownRec, reqWithAuth(http.MethodGet, "/api/v1/me/workspace-capabilities", acmeAcctID, acmeOwnerID, nil))
	var ownCaps gen.WorkspaceCapabilities
	_ = json.Unmarshal(ownRec.Body.Bytes(), &ownCaps)
	if !ownCaps.IsOrgAdmin || !ownCaps.CanAccessPrompts || ownCaps.CanAccessUserStorage || !ownCaps.CanAccessPortalStorage {
		t.Fatalf("Org owner capabilities mismatch: %+v", ownCaps)
	}

	// 3. Platform Operator: Prompts VISIBLE.
	opRec := httptest.NewRecorder()
	h.permHandler.GetMyWorkspaceCapabilities(opRec, reqWithAuth(http.MethodGet, "/api/v1/me/workspace-capabilities", acmeAcctID, operatorID, nil))
	var opCaps gen.WorkspaceCapabilities
	_ = json.Unmarshal(opRec.Body.Bytes(), &opCaps)
	if !opCaps.IsPlatformAdmin || !opCaps.CanAccessPrompts {
		t.Fatalf("Platform operator capabilities mismatch: %+v", opCaps)
	}

	// 4. Standalone Individual (globex): Prompts VISIBLE, User Storage VISIBLE.
	indRec := httptest.NewRecorder()
	h.permHandler.GetMyWorkspaceCapabilities(indRec, reqWithAuth(http.MethodGet, "/api/v1/me/workspace-capabilities", globexAcctID, globexOwnID, nil))
	var indCaps gen.WorkspaceCapabilities
	_ = json.Unmarshal(indRec.Body.Bytes(), &indCaps)
	if indCaps.MembershipStatus != gen.WorkspaceCapabilitiesMembershipStatusIndividual || !indCaps.CanAccessPrompts || !indCaps.CanAccessUserStorage || !indCaps.SettingsMenu.Prompts.Visible || !indCaps.SettingsMenu.Storage.Visible {
		t.Fatalf("Individual capabilities mismatch: %+v", indCaps)
	}
}

func TestCR036_AC8_CasbinAllowDenyCrossTenantAndPersonalOrgGuard(t *testing.T) {
	h := newHarness(t)

	// Casbin read allow: owner, admin, member, viewer.
	for _, uid := range []string{acmeOwnerID, acmeAdminID, acmeMemberID, acmeViewerID} {
		rec := httptest.NewRecorder()
		h.permHandler.GetTeamPermissions(rec, reqWithAuth(http.MethodGet, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, uid, nil), acmeAcctID)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 for team_permissions:read user=%s, got %d %s", uid, rec.Code, rec.Body.String())
		}
	}
	// Casbin read deny: approver, operator.
	for _, uid := range []string{acmeApprID, operatorID} {
		rec := httptest.NewRecorder()
		h.permHandler.GetTeamPermissions(rec, reqWithAuth(http.MethodGet, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, uid, nil), acmeAcctID)
		if rec.Code != http.StatusForbidden {
			t.Errorf("expected 403 for team_permissions:read denied user=%s, got %d", uid, rec.Code)
		}
	}

	// Casbin admin allow: owner, admin.
	for _, uid := range []string{acmeOwnerID, acmeAdminID} {
		rec := httptest.NewRecorder()
		h.permHandler.PutTeamPermissions(rec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, uid, map[string]any{
			"allow_personal_mcp": true,
		}), acmeAcctID, gen.PutTeamPermissionsParams{})
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 for team_permissions:admin user=%s, got %d", uid, rec.Code)
		}
	}
	// Casbin admin deny: member, viewer, approver, operator.
	for _, uid := range []string{acmeMemberID, acmeViewerID, acmeApprID, operatorID} {
		rec := httptest.NewRecorder()
		h.permHandler.PutTeamPermissions(rec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, uid, map[string]any{
			"allow_personal_mcp": false,
		}), acmeAcctID, gen.PutTeamPermissionsParams{})
		if rec.Code != http.StatusForbidden {
			t.Errorf("expected 403 for team_permissions:admin denied user=%s, got %d", uid, rec.Code)
		}
	}

	// Cross-tenant accountId MUST return 404.
	crossRec := httptest.NewRecorder()
	h.permHandler.GetTeamPermissions(crossRec, reqWithAuth(http.MethodGet, "/api/v1/accounts/"+globexAcctID+"/permissions", acmeAcctID, acmeOwnerID, nil), globexAcctID)
	if crossRec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for cross-tenant accountId, got %d", crossRec.Code)
	}

	// Standalone personal account calling Org Permissions returns 403 team_permissions_org_required.
	persRec := httptest.NewRecorder()
	h.permHandler.GetTeamPermissions(persRec, reqWithAuth(http.MethodGet, "/api/v1/accounts/"+globexAcctID+"/permissions", globexAcctID, globexOwnID, nil), globexAcctID)
	if persRec.Code != http.StatusForbidden || decodeErrCode(t, persRec.Body.Bytes()) != teampermissionsapi.CodeTeamPermissionsOrgRequired {
		t.Errorf("expected 403 %s for personal account, got %d %s", teampermissionsapi.CodeTeamPermissionsOrgRequired, persRec.Code, persRec.Body.String())
	}
}

func TestCR036_BugbotRound2_Regressions(t *testing.T) {
	h := newHarness(t)

	// 1. PutTeamPermissions rejects personal_byok / local model refs in allowed_models.
	badModelsRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(badModelsRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allowed_models": []string{"hugo/fast", "personal_byok:openai/gpt-4.1"},
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if badModelsRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting personal_byok in allowed_models, got %d %s", badModelsRec.Code, badModelsRec.Body.String())
	}

	// 2. UpdateMcpServer enforces allowlist & allow_personal_mcp, while allowing disable-only.
	setAllowRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(setAllowRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_mcp": true,
		"mcp_allowlist":      []string{"https://mcp.linear.app/*"},
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if setAllowRec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions allowlist: %d %s", setAllowRec.Code, setAllowRec.Body.String())
	}

	createMCPRec := httptest.NewRecorder()
	h.mcpHandler.CreateMcpServer(createMCPRec, reqWithAuth(http.MethodPost, "/api/v1/mcp/servers", acmeAcctID, acmeMemberID, map[string]any{
		"name":      "my-linear",
		"transport": "sse",
		"url":       "https://mcp.linear.app/sse",
	}), gen.CreateMcpServerParams{})
	if createMCPRec.Code != http.StatusOK && createMCPRec.Code != http.StatusCreated {
		t.Fatalf("CreateMcpServer allowlisted: %d %s", createMCPRec.Code, createMCPRec.Body.String())
	}
	var createdMCP struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(createMCPRec.Body.Bytes(), &createdMCP)

	// Attempting to mutate URL to a non-allowlisted domain MUST fail with 403 mcp_not_allowlisted.
	evilPatchRec := httptest.NewRecorder()
	h.mcpHandler.UpdateMcpServer(evilPatchRec, reqWithAuth(http.MethodPatch, "/api/v1/mcp/servers/"+createdMCP.ID, acmeAcctID, acmeMemberID, map[string]any{
		"url": "https://evil.example/mcp",
	}), createdMCP.ID, gen.UpdateMcpServerParams{})
	if evilPatchRec.Code != http.StatusForbidden || decodeErrCode(t, evilPatchRec.Body.Bytes()) != permstore.CodeMCPNotAllowlisted {
		t.Fatalf("expected 403 %s on UpdateMcpServer non-allowlisted URL, got %d %s", permstore.CodeMCPNotAllowlisted, evilPatchRec.Code, evilPatchRec.Body.String())
	}

	// Disable personal MCP completely -> disable-only PATCH succeeds, re-enable fails with 403.
	disMCPRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(disMCPRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_mcp": false,
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if disMCPRec.Code != http.StatusOK {
		t.Fatalf("disable personal MCP: %d", disMCPRec.Code)
	}
	turnOffRec := httptest.NewRecorder()
	h.mcpHandler.UpdateMcpServer(turnOffRec, reqWithAuth(http.MethodPatch, "/api/v1/mcp/servers/"+createdMCP.ID, acmeAcctID, acmeMemberID, map[string]any{
		"enabled": false,
	}), createdMCP.ID, gen.UpdateMcpServerParams{})
	if turnOffRec.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling existing MCP server, got %d %s", turnOffRec.Code, turnOffRec.Body.String())
	}
	reEnableRec := httptest.NewRecorder()
	h.mcpHandler.UpdateMcpServer(reEnableRec, reqWithAuth(http.MethodPatch, "/api/v1/mcp/servers/"+createdMCP.ID, acmeAcctID, acmeMemberID, map[string]any{
		"enabled": true,
	}), createdMCP.ID, gen.UpdateMcpServerParams{})
	if reEnableRec.Code != http.StatusForbidden || decodeErrCode(t, reEnableRec.Body.Bytes()) != permstore.CodePersonalMCPDisabled {
		t.Fatalf("expected 403 %s re-enabling MCP server while disabled, got %d %s", permstore.CodePersonalMCPDisabled, reEnableRec.Code, reEnableRec.Body.String())
	}

	// 3. Plugins: pinned_version enforcement + UpdatePlugin & StrictInstall/UpdatePlugin enforcement.
	addTeamPlugRec := httptest.NewRecorder()
	h.permHandler.UpsertTeamSharedPlugin(addTeamPlugRec, reqWithAuth(http.MethodPost, "/api/v1/accounts/"+acmeAcctID+"/permissions/plugins", acmeAcctID, acmeOwnerID, map[string]any{
		"plugin_name":    "acme-crm",
		"display_name":   "Acme CRM",
		"pinned_version": "1.4.0",
		"enabled":        true,
	}), acmeAcctID, gen.UpsertTeamSharedPluginParams{})
	if addTeamPlugRec.Code != http.StatusOK && addTeamPlugRec.Code != http.StatusCreated {
		t.Fatalf("UpsertTeamSharedPlugin: %d %s", addTeamPlugRec.Code, addTeamPlugRec.Body.String())
	}
	disPlugRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(disPlugRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_plugins": false,
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if disPlugRec.Code != http.StatusOK {
		t.Fatalf("disable personal plugins: %d", disPlugRec.Code)
	}
	digest1 := "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	// Wrong version for pinned team plugin -> 403.
	wrongVerRec := httptest.NewRecorder()
	h.pluginHandler.InstallPlugin(wrongVerRec, reqWithAuth(http.MethodPost, "/api/v1/plugins", acmeAcctID, acmeMemberID, map[string]any{
		"name":         "acme-crm",
		"version":      "1.5.0",
		"digest":       digest1,
		"signature_ok": true,
		"consent":      map[string]any{"granted": true},
	}), gen.InstallPluginParams{})
	if wrongVerRec.Code != http.StatusForbidden || decodeErrCode(t, wrongVerRec.Body.Bytes()) != permstore.CodePersonalPluginsDisabled {
		t.Fatalf("expected 403 for unpinned version on Team plugin, got %d %s", wrongVerRec.Code, wrongVerRec.Body.String())
	}
	// Exact pinned version -> 200.
	rightVerRec := httptest.NewRecorder()
	h.pluginHandler.InstallPlugin(rightVerRec, reqWithAuth(http.MethodPost, "/api/v1/plugins", acmeAcctID, acmeMemberID, map[string]any{
		"name":         "acme-crm",
		"version":      "1.4.0",
		"digest":       digest1,
		"signature_ok": true,
		"consent":      map[string]any{"granted": true},
	}), gen.InstallPluginParams{})
	if rightVerRec.Code != http.StatusOK {
		t.Fatalf("expected 200 installing Team plugin at pinned version, got %d %s", rightVerRec.Code, rightVerRec.Body.String())
	}
	// UpdatePlugin to non-pinned version -> 403.
	updWrongRec := httptest.NewRecorder()
	h.pluginHandler.UpdatePlugin(updWrongRec, reqWithAuth(http.MethodPost, "/api/v1/plugins/acme-crm/update", acmeAcctID, acmeMemberID, map[string]any{
		"version":      "2.0.0",
		"digest":       digest1,
		"signature_ok": true,
		"consent":      map[string]any{"granted": true},
	}), "acme-crm", gen.UpdatePluginParams{})
	if updWrongRec.Code != http.StatusForbidden || decodeErrCode(t, updWrongRec.Body.Bytes()) != permstore.CodePersonalPluginsDisabled {
		t.Fatalf("expected 403 on UpdatePlugin violating pinned_version, got %d %s", updWrongRec.Code, updWrongRec.Body.String())
	}
	// StrictInstallPlugin for unapproved plugin -> 403 error.
	strictCtx := ports.WithAccount(context.Background(), acmeAcctID)
	strictBody := gen.InstallPluginJSONRequestBody{
		"name":         "rogue-plug",
		"version":      "1.0.0",
		"digest":       digest1,
		"signature_ok": true,
		"consent":      map[string]any{"granted": true},
	}
	if _, err := h.pluginHandler.StrictInstallPlugin(strictCtx, gen.InstallPluginRequestObject{Body: &strictBody}); err == nil {
		t.Fatalf("expected StrictInstallPlugin to fail closed for unapproved plugin")
	}
	strictUpdBody := gen.UpdatePluginJSONRequestBody{
		"version":      "2.0.0",
		"digest":       digest1,
		"signature_ok": true,
		"consent":      map[string]any{"granted": true},
	}
	if _, err := h.pluginHandler.StrictUpdatePlugin(strictCtx, gen.UpdatePluginRequestObject{Name: "acme-crm", Body: &strictUpdBody}); err == nil {
		t.Fatalf("expected StrictUpdatePlugin to fail closed for unpinned version")
	}

	// 4. Skills mutation endpoints (PutSkill, PutSkillFile, RollbackSkill, ApproveSkillScript) enforce allow_personal_skills.
	createSkRec := httptest.NewRecorder()
	h.skillsHandler.CreateSkill(createSkRec, reqWithAuth(http.MethodPost, "/api/v1/skills", acmeAcctID, acmeMemberID, map[string]any{
		"skill_md": "---\nname: member-notes\ndescription: Member notes skill\n---\n# Member Notes\n",
	}), gen.CreateSkillParams{})
	if createSkRec.Code != http.StatusOK && createSkRec.Code != http.StatusCreated {
		t.Fatalf("CreateSkill before disabling: %d %s", createSkRec.Code, createSkRec.Body.String())
	}
	var createdSk struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(createSkRec.Body.Bytes(), &createdSk)

	disSkRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(disSkRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_skills": false,
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if disSkRec.Code != http.StatusOK {
		t.Fatalf("disable personal skills: %d", disSkRec.Code)
	}
	putSkRec := httptest.NewRecorder()
	h.skillsHandler.PutSkill(putSkRec, reqWithAuth(http.MethodPut, "/api/v1/skills/"+createdSk.ID, acmeAcctID, acmeMemberID, map[string]any{
		"skill_md": "---\nname: member-notes\ndescription: Mutated\n---\n# Mutated\n",
	}), createdSk.ID, gen.PutSkillParams{})
	if putSkRec.Code != http.StatusForbidden || decodeErrCode(t, putSkRec.Body.Bytes()) != permstore.CodePersonalSkillsDisabled {
		t.Fatalf("expected 403 on PutSkill content mutation when disabled, got %d %s", putSkRec.Code, putSkRec.Body.String())
	}
	putFileRec := httptest.NewRecorder()
	h.skillsHandler.PutSkillFile(putFileRec, reqWithAuth(http.MethodPut, "/api/v1/skills/"+createdSk.ID+"/files/content", acmeAcctID, acmeMemberID, map[string]any{
		"path":    "references/a.md",
		"content": "hello",
	}), createdSk.ID, gen.PutSkillFileParams{})
	if putFileRec.Code != http.StatusForbidden || decodeErrCode(t, putFileRec.Body.Bytes()) != permstore.CodePersonalSkillsDisabled {
		t.Fatalf("expected 403 on PutSkillFile when disabled, got %d %s", putFileRec.Code, putFileRec.Body.String())
	}
	rbRec := httptest.NewRecorder()
	h.skillsHandler.RollbackSkill(rbRec, reqWithAuth(http.MethodPost, "/api/v1/skills/"+createdSk.ID+"/rollback", acmeAcctID, acmeMemberID, map[string]any{
		"target_revision": 1,
	}), createdSk.ID, gen.RollbackSkillParams{})
	if rbRec.Code != http.StatusForbidden || decodeErrCode(t, rbRec.Body.Bytes()) != permstore.CodePersonalSkillsDisabled {
		t.Fatalf("expected 403 on RollbackSkill when disabled, got %d %s", rbRec.Code, rbRec.Body.String())
	}
	appScrRec := httptest.NewRecorder()
	h.skillsHandler.ApproveSkillScript(appScrRec, reqWithAuth(http.MethodPost, "/api/v1/skills/"+createdSk.ID+"/scripts/approve", acmeAcctID, acmeMemberID, map[string]any{
		"script_path": "scripts/run.sh",
		"sha256":      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}), createdSk.ID, gen.ApproveSkillScriptParams{})
	if appScrRec.Code != http.StatusForbidden || decodeErrCode(t, appScrRec.Body.Bytes()) != permstore.CodePersonalSkillsDisabled {
		t.Fatalf("expected 403 on ApproveSkillScript when disabled, got %d %s", appScrRec.Code, appScrRec.Body.String())
	}
	delFileRec := httptest.NewRecorder()
	h.skillsHandler.DeleteSkillFile(delFileRec, reqWithAuth(http.MethodDelete, "/api/v1/skills/"+createdSk.ID+"/files/content?path=references/a.md", acmeAcctID, acmeMemberID, nil), createdSk.ID, gen.DeleteSkillFileParams{Path: "references/a.md"})
	if delFileRec.Code != http.StatusForbidden || decodeErrCode(t, delFileRec.Body.Bytes()) != permstore.CodePersonalSkillsDisabled {
		t.Fatalf("expected 403 on DeleteSkillFile when disabled, got %d %s", delFileRec.Code, delFileRec.Body.String())
	}
	// Disable-only PutSkill remains allowed.
	disOnlySkRec := httptest.NewRecorder()
	h.skillsHandler.PutSkill(disOnlySkRec, reqWithAuth(http.MethodPut, "/api/v1/skills/"+createdSk.ID, acmeAcctID, acmeMemberID, map[string]any{
		"enabled": false,
	}), createdSk.ID, gen.PutSkillParams{})
	if disOnlySkRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on disable-only PutSkill, got %d %s", disOnlySkRec.Code, disOnlySkRec.Body.String())
	}

	// 5. BYOK RotateMyByokKey & UpdateMyByokModel enforce allow_personal_byok (disable-only allowed).
	createKeyRec := httptest.NewRecorder()
	h.tiersHandler.CreateMyByokKey(createKeyRec, reqWithAuth(http.MethodPost, "/api/v1/me/byok/keys", acmeAcctID, acmeMemberID, map[string]any{
		"provider": "openai",
		"label":    "Member OpenAI",
		"api_key":  "sk-member-initial-key-123456",
	}), gen.CreateMyByokKeyParams{})
	if createKeyRec.Code != http.StatusCreated {
		t.Fatalf("CreateMyByokKey before disable: %d %s", createKeyRec.Code, createKeyRec.Body.String())
	}
	var createdKey struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(createKeyRec.Body.Bytes(), &createdKey)

	createModRec := httptest.NewRecorder()
	h.tiersHandler.CreateMyByokModel(createModRec, reqWithAuth(http.MethodPost, "/api/v1/me/byok/models", acmeAcctID, acmeMemberID, map[string]any{
		"key_id":       createdKey.ID,
		"model_id":     "gpt-4.1-mini",
		"display_name": "My Mini",
	}), gen.CreateMyByokModelParams{})
	if createModRec.Code != http.StatusCreated {
		t.Fatalf("CreateMyByokModel before disable: %d %s", createModRec.Code, createModRec.Body.String())
	}
	var createdMod struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(createModRec.Body.Bytes(), &createdMod)

	disByokRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(disByokRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"allow_personal_byok": false,
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if disByokRec.Code != http.StatusOK {
		t.Fatalf("disable personal BYOK: %d", disByokRec.Code)
	}
	rotRec := httptest.NewRecorder()
	h.tiersHandler.RotateMyByokKey(rotRec, reqWithAuth(http.MethodPost, "/api/v1/me/byok/keys/"+createdKey.ID+"/rotate", acmeAcctID, acmeMemberID, map[string]any{
		"api_key": "sk-member-rotated-key-999999",
	}), createdKey.ID, gen.RotateMyByokKeyParams{})
	if rotRec.Code != http.StatusForbidden || decodeErrCode(t, rotRec.Body.Bytes()) != permstore.CodePersonalBYOKDisabled {
		t.Fatalf("expected 403 on RotateMyByokKey when disabled, got %d %s", rotRec.Code, rotRec.Body.String())
	}
	updModEnableRec := httptest.NewRecorder()
	h.tiersHandler.UpdateMyByokModel(updModEnableRec, reqWithAuth(http.MethodPatch, "/api/v1/me/byok/models/"+createdMod.ID, acmeAcctID, acmeMemberID, map[string]any{
		"display_name": "Sneaky Rename",
	}), createdMod.ID)
	if updModEnableRec.Code != http.StatusForbidden || decodeErrCode(t, updModEnableRec.Body.Bytes()) != permstore.CodePersonalBYOKDisabled {
		t.Fatalf("expected 403 on UpdateMyByokModel metadata edit when disabled, got %d %s", updModEnableRec.Code, updModEnableRec.Body.String())
	}
	updModDisRec := httptest.NewRecorder()
	h.tiersHandler.UpdateMyByokModel(updModDisRec, reqWithAuth(http.MethodPatch, "/api/v1/me/byok/models/"+createdMod.ID, acmeAcctID, acmeMemberID, map[string]any{
		"enabled": false,
	}), createdMod.ID)
	if updModDisRec.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling personal BYOK model, got %d %s", updModDisRec.Code, updModDisRec.Body.String())
	}

	// 5b. Models menu capability is disabled when both Cloud Inference and Personal BYOK are
	// disabled and allowed_models contains only cloud models.
	disBothRec := httptest.NewRecorder()
	h.permHandler.PutTeamPermissions(disBothRec, reqWithAuth(http.MethodPut, "/api/v1/accounts/"+acmeAcctID+"/permissions", acmeAcctID, acmeOwnerID, map[string]any{
		"cloud_inference_enabled": false,
		"allow_personal_byok":     false,
		"allowed_models":          []string{"hugo/fast"},
	}), acmeAcctID, gen.PutTeamPermissionsParams{})
	if disBothRec.Code != http.StatusOK {
		t.Fatalf("PutTeamPermissions disable cloud+byok: %d %s", disBothRec.Code, disBothRec.Body.String())
	}
	capsRec := httptest.NewRecorder()
	h.permHandler.GetMyWorkspaceCapabilities(capsRec, reqWithAuth(http.MethodGet, "/api/v1/me/workspace-capabilities", acmeAcctID, acmeMemberID, nil))
	if capsRec.Code != http.StatusOK {
		t.Fatalf("GetMyWorkspaceCapabilities: %d %s", capsRec.Code, capsRec.Body.String())
	}
	var caps gen.WorkspaceCapabilities
	_ = json.Unmarshal(capsRec.Body.Bytes(), &caps)
	if caps.SettingsMenu.Models.Enabled {
		t.Fatalf("expected settings_menu.models.enabled=false when cloud inference and personal BYOK are both disabled, got %+v", caps.SettingsMenu.Models)
	}

	// 6. ListMyAvailableModels fails CLOSED (500) on Team Permissions store failure instead of failing open.
	if err := h.db.Exec(`DROP TABLE team_permissions_policies`).Error; err != nil {
		t.Fatalf("drop team_permissions_policies: %v", err)
	}
	availFailRec := httptest.NewRecorder()
	h.tiersHandler.ListMyAvailableModels(availFailRec, reqWithAuth(http.MethodGet, "/api/v1/me/available-models", acmeAcctID, acmeMemberID, nil))
	if availFailRec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 fail-closed on ListMyAvailableModels when Team Permissions store errors, got %d %s", availFailRec.Code, availFailRec.Body.String())
	}
}
