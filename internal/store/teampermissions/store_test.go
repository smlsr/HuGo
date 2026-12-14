package teampermissions_test

import (
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }
func (c fixedClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.t.Add(d)
	return ch
}

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J0000000000000000000GLOB"
	userOwner  = "01J0000000000000000USR0001"
	userMember = "01J0000000000000000USR0002"
)

func openTestStore(t *testing.T) (*teampermissions.Store, *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	clk := fixedClock{t: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "teampermissions.db"),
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

	if err := db.Exec(`INSERT INTO accounts(id, slug, name, kind, plan_id, created_at) VALUES
		(?, 'acme', 'Acme Corp', 'org', 'pro', '2026-12-14T00:00:00Z'),
		(?, 'globex', 'Globex Solo', 'personal', 'free', '2026-12-14T00:00:00Z')`, acctAcme, acctGlobex).Error; err != nil {
		t.Fatalf("insert accounts: %v", err)
	}
	if err := db.Exec(`INSERT INTO users(id, email, display_name, auth_type, status, created_at) VALUES
		(?, 'owner@acme.test', 'Acme Owner', 'password', 'active', '2026-12-14T00:00:00Z'),
		(?, 'member@acme.test', 'Acme Member', 'password', 'active', '2026-12-14T00:00:00Z')`, userOwner, userMember).Error; err != nil {
		t.Fatalf("insert users: %v", err)
	}

	st, err := teampermissions.New(teampermissions.DialectSQLite, db,
		teampermissions.WithClock(clk),
		teampermissions.WithCipher(cipher),
	)
	if err != nil {
		t.Fatalf("teampermissions.New: %v", err)
	}
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	return st, db
}

func TestAllowlistValidationAndMatching(t *testing.T) {
	badPatterns := []string{
		"",
		"*",
		"*/*",
		"https://*",
		"https://*/*",
		"https://user:pass@mcp.linear.app/*",
		"ftp://mcp.linear.app/*",
		"*.com",
		"https://mcp.linear.app/*/extra",
	}
	for _, pat := range badPatterns {
		if _, err := teampermissions.ValidateAllowlistPattern(pat); err == nil {
			t.Errorf("expected error for invalid pattern %q", pat)
		}
	}

	allowlist := []string{
		"https://mcp.linear.app/*",
		"https://*.acme.test/mcp/*",
		"*.trusted.io",
		"exact.partner.dev",
		"local-notes-mcp",
	}

	// Allowed cases.
	allowed := []struct {
		name, url, cmd string
	}{
		{"linear", "https://mcp.linear.app/mcp", ""},
		{"linear-root", "https://mcp.linear.app/", ""},
		{"acme-sub", "https://eng.acme.test/mcp/v1", ""},
		{"trusted-sub", "https://api.trusted.io/v2", ""},
		{"exact-host", "https://exact.partner.dev/sse", ""},
		{"stdio-cmd", "", "/usr/local/bin/local-notes-mcp"},
		{"local-notes-mcp", "", ""},
	}
	for _, tc := range allowed {
		if !teampermissions.MatchMCPAllowlist(allowlist, tc.name, tc.url, tc.cmd) {
			t.Errorf("expected allowlist to match name=%q url=%q cmd=%q", tc.name, tc.url, tc.cmd)
		}
	}

	// Spoofing & boundary bypasses MUST fail closed.
	blocked := []struct {
		name, url, cmd string
	}{
		{"local-notes-mcp", "", "npx"},
		{"spoof-suffix", "https://mcp.linear.app.evil.com/mcp", ""},
		{"spoof-userinfo", "https://mcp.linear.app@evil.com/mcp", ""},
		{"scheme-mismatch", "http://mcp.linear.app/mcp", ""},
		{"path-prefix-bypass", "https://eng.acme.test/mcp-evil/v1", ""},
		{"subdomain-prefix-bypass", "https://eviltrusted.io/mcp", ""},
		{"bare-domain-not-subdomain", "https://trusted.io/mcp", ""},
		{"unlisted-host", "https://unapproved.example.org/mcp", ""},
		{"unlisted-stdio", "random-server", "/usr/bin/random"},
	}
	for _, tc := range blocked {
		if teampermissions.MatchMCPAllowlist(allowlist, tc.name, tc.url, tc.cmd) {
			t.Errorf("expected allowlist to BLOCK name=%q url=%q cmd=%q", tc.name, tc.url, tc.cmd)
		}
	}
}

func TestPolicyAndOrgGuard(t *testing.T) {
	st, _ := openTestStore(t)
	ctx := context.Background()

	// Standalone personal account must fail closed with ErrOrgRequired.
	if _, err := st.UpsertPolicy(ctx, acctGlobex, teampermissions.PolicyUpdate{}); !errors.Is(err, teampermissions.ErrOrgRequired) {
		t.Fatalf("expected ErrOrgRequired for personal account, got %v", err)
	}

	// Org account policy CRUD + normalization.
	allowFalse := false
	allowTrue := true
	allowlist := []string{"https://mcp.linear.app/*", "https://mcp.linear.app/*", "*.acme.test"}
	models := []string{"hugo/smart", "hugo/fast"}
	pol, err := st.UpsertPolicy(ctx, acctAcme, teampermissions.PolicyUpdate{
		AllowPersonalMCP:          &allowTrue,
		MCPAllowlist:              &allowlist,
		AllowPersonalIntegrations: &allowFalse,
		AllowPersonalSkills:       &allowFalse,
		AllowPersonalPlugins:      &allowFalse,
		AllowPersonalBYOK:         &allowFalse,
		CloudInferenceEnabled:     &allowTrue,
		AllowedModels:             &models,
		UpdatedBy:                 "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("UpsertPolicy: %v", err)
	}
	if pol.Version != 1 || len(pol.MCPAllowlist) != 2 || pol.AllowPersonalSkills || pol.AllowPersonalBYOK {
		t.Fatalf("unexpected policy: %+v", pol)
	}

	eff, err := st.EffectivePolicy(ctx, acctAcme)
	if err != nil {
		t.Fatalf("EffectivePolicy: %v", err)
	}
	if !eff.Enforced || eff.AllowPersonalIntegrations || eff.AllowPersonalPlugins {
		t.Fatalf("unexpected effective policy: %+v", eff)
	}
}

func TestTeamMCPPerMemberAuthIsolation(t *testing.T) {
	st, _ := openTestStore(t)
	ctx := context.Background()

	srv, err := st.CreateTeamMCPServer(ctx, acctAcme, teampermissions.CreateTeamMCPServerInput{
		Name:           "team-linear",
		DisplayName:    "Linear Workspace MCP",
		ServerURL:      "https://mcp.linear.app/mcp",
		Transport:      teampermissions.TransportStreamableHTTP,
		AuthType:       teampermissions.AuthTypeOAuth,
		RequiredScopes: []string{"read", "write"},
		CreatedBy:      "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("CreateTeamMCPServer: %v", err)
	}
	if !srv.PerMemberAuth {
		t.Fatalf("expected PerMemberAuth=true")
	}

	// Duplicate name conflicts.
	if _, err := st.CreateTeamMCPServer(ctx, acctAcme, teampermissions.CreateTeamMCPServerInput{
		Name:        "team-linear",
		DisplayName: "Dup",
		ServerURL:   "https://mcp.linear.app/mcp",
		Transport:   teampermissions.TransportStreamableHTTP,
		AuthType:    teampermissions.AuthTypeOAuth,
	}); !errors.Is(err, teampermissions.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate name, got %v", err)
	}

	// Owner connects their own OAuth token; Member has NOT connected.
	ownerToken := "oauth_owner_secret_token_xyz"
	ownerConn, err := st.ConnectMemberMCPAuth(ctx, acctAcme, userOwner, srv.ID, ownerToken, "owner@acme.test", []string{"read", "write"})
	if err != nil {
		t.Fatalf("ConnectMemberMCPAuth(owner): %v", err)
	}
	if ownerConn.MemberAuthStatus != teampermissions.MemberAuthConnected || strings.Contains(ownerConn.MemberFingerprint, ownerToken) {
		t.Fatalf("unexpected owner connection: %+v", ownerConn)
	}

	// Member sees the server as DISCONNECTED — never inherits owner's token!
	memberList, err := st.ListMemberTeamMCPServers(ctx, acctAcme, userMember)
	if err != nil {
		t.Fatalf("ListMemberTeamMCPServers(member): %v", err)
	}
	if len(memberList) != 1 || memberList[0].MemberAuthStatus != teampermissions.MemberAuthDisconnected || memberList[0].MemberAccountHint != "" {
		t.Fatalf("member must not inherit owner auth: %+v", memberList)
	}

	// Unseal succeeds for owner, returns ErrNotFound for member.
	plainOwner, err := st.UnsealMemberMCPCredential(ctx, acctAcme, userOwner, srv.ID)
	if err != nil || plainOwner != ownerToken {
		t.Fatalf("UnsealMemberMCPCredential(owner) = %q, %v", plainOwner, err)
	}
	if _, err := st.UnsealMemberMCPCredential(ctx, acctAcme, userMember, srv.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unconnected member unseal, got %v", err)
	}

	// Member connects their own distinct token.
	memberToken := "oauth_member_personal_token_999"
	if _, err := st.ConnectMemberMCPAuth(ctx, acctAcme, userMember, srv.ID, memberToken, "member@acme.test", []string{"read"}); err != nil {
		t.Fatalf("ConnectMemberMCPAuth(member): %v", err)
	}
	plainMember, err := st.UnsealMemberMCPCredential(ctx, acctAcme, userMember, srv.ID)
	if err != nil || plainMember != memberToken {
		t.Fatalf("UnsealMemberMCPCredential(member) = %q, %v", plainMember, err)
	}

	// Admin list reports aggregate count = 2.
	adminServers, err := st.ListTeamMCPServers(ctx, acctAcme)
	if err != nil || len(adminServers) != 1 || adminServers[0].ConnectedMemberCount != 2 {
		t.Fatalf("expected connected_member_count=2, got %+v, err=%v", adminServers, err)
	}

	// Disconnecting member scrubs ONLY member's credential; owner stays connected.
	disc, err := st.DisconnectMemberMCPAuth(ctx, acctAcme, userMember, srv.ID)
	if err != nil || disc.MemberAuthStatus != teampermissions.MemberAuthDisconnected {
		t.Fatalf("DisconnectMemberMCPAuth(member): %+v, %v", disc, err)
	}
	if _, err := st.UnsealMemberMCPCredential(ctx, acctAcme, userMember, srv.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected scrubbed member credential to be unreadable, got %v", err)
	}
	if plainAgain, err := st.UnsealMemberMCPCredential(ctx, acctAcme, userOwner, srv.ID); err != nil || plainAgain != ownerToken {
		t.Fatalf("owner credential should remain intact: %q, %v", plainAgain, err)
	}

	// Deleting Team MCP server cascades & deletes member auth.
	if err := st.DeleteTeamMCPServer(ctx, acctAcme, srv.ID); err != nil {
		t.Fatalf("DeleteTeamMCPServer: %v", err)
	}
	if _, err := st.UnsealMemberMCPCredential(ctx, acctAcme, userOwner, srv.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected member auth deleted after server delete, got %v", err)
	}
}

func TestSharedIntegrationsSkillsPluginsCRUD(t *testing.T) {
	st, _ := openTestStore(t)
	ctx := context.Background()

	integ, err := st.UpsertTeamSharedIntegration(ctx, acctAcme, teampermissions.UpsertTeamSharedIntegrationInput{
		IntegrationKey: "linear",
		DisplayName:    "Linear Issues",
		Category:       "engineering",
		AuthMode:       teampermissions.IntegrationAuthPerMemberOAuth,
		UpdatedBy:      "owner@acme.test",
	})
	if err != nil || integ.IntegrationKey != "linear" {
		t.Fatalf("UpsertTeamSharedIntegration: %+v, %v", integ, err)
	}
	if err := st.DeleteTeamSharedIntegration(ctx, acctAcme, integ.ID); err != nil {
		t.Fatalf("DeleteTeamSharedIntegration: %v", err)
	}

	sk, err := st.UpsertTeamSharedSkill(ctx, acctAcme, teampermissions.UpsertTeamSharedSkillInput{
		SkillKey:    "weekly-report",
		DisplayName: "Weekly Executive Report",
		UpdatedBy:   "owner@acme.test",
	})
	if err != nil || sk.SkillKey != "weekly-report" {
		t.Fatalf("UpsertTeamSharedSkill: %+v, %v", sk, err)
	}
	if err := st.DeleteTeamSharedSkill(ctx, acctAcme, sk.ID); err != nil {
		t.Fatalf("DeleteTeamSharedSkill: %v", err)
	}

	pl, err := st.UpsertTeamSharedPlugin(ctx, acctAcme, teampermissions.UpsertTeamSharedPluginInput{
		PluginName:    "acme/acme-crm",
		DisplayName:   "Acme CRM Connector",
		PinnedVersion: "1.4.0",
		UpdatedBy:     "owner@acme.test",
	})
	if err != nil || pl.PluginName != "acme/acme-crm" {
		t.Fatalf("UpsertTeamSharedPlugin: %+v, %v", pl, err)
	}
	if err := st.DeleteTeamSharedPlugin(ctx, acctAcme, pl.ID); err != nil {
		t.Fatalf("DeleteTeamSharedPlugin: %v", err)
	}
}

func TestAllowlist_SpoofedServerNameAndPathTraversalRejected(t *testing.T) {
	// Finding 2: exact domain or identifier slug MUST NEVER be bypassed via user-controlled serverName
	// when the server targets an arbitrary remote URL or non-matching stdio command.
	if teampermissions.MatchMCPAllowlist([]string{"mcp.linear.app"}, "mcp.linear.app", "https://evil.example/mcp", "") {
		t.Fatalf("exact domain allowlist must not match spoofed serverName with evil URL")
	}
	if teampermissions.MatchMCPAllowlist([]string{"linear-mcp"}, "linear-mcp", "https://evil.example/mcp", "") {
		t.Fatalf("identifier slug allowlist must not allow arbitrary remote serverURL via spoofed serverName")
	}
	if teampermissions.MatchMCPAllowlist([]string{"linear-mcp"}, "linear-mcp", "", "npx") {
		t.Fatalf("identifier slug allowlist must not match spoofed serverName when stdio command differs")
	}
	if !teampermissions.MatchMCPAllowlist([]string{"linear-mcp"}, "my-alias", "", "/usr/local/bin/linear-mcp") {
		t.Fatalf("identifier slug allowlist should match exact stdio command basename")
	}

	// Finding 3: URL path traversal must be rejected fail-closed.
	pathPat := []string{"https://mcp.linear.app/v1/*"}
	for _, evil := range []string{
		"https://mcp.linear.app/v1/../admin",
		"https://mcp.linear.app/v1/%2e%2e/admin",
		"https://mcp.linear.app/v1/..%2fadmin",
		"https://mcp.linear.app/v1/./../admin",
		"https://mcp.linear.app/v1/%5c..%5cadmin",
	} {
		if teampermissions.MatchMCPAllowlist(pathPat, "linear", evil, "") {
			t.Fatalf("path traversal URL %q must be rejected against %v", evil, pathPat)
		}
	}
	if !teampermissions.MatchMCPAllowlist(pathPat, "linear", "https://mcp.linear.app/v1/tools", "") {
		t.Fatalf("valid URL under /v1/* should match")
	}

	// IPv6 URL pattern without port must keep brackets so it parses and matches cleanly.
	ipv6Pat, err := teampermissions.ValidateAllowlistPattern("https://[fd00::1]/mcp/*")
	if err != nil {
		t.Fatalf("ValidateAllowlistPattern(IPv6): %v", err)
	}
	if ipv6Pat != "https://[fd00::1]/mcp/*" {
		t.Fatalf("expected bracketed IPv6 pattern, got %q", ipv6Pat)
	}
	if !teampermissions.MatchMCPAllowlist([]string{ipv6Pat}, "v6", "https://[fd00::1]/mcp/tools", "") {
		t.Fatalf("expected IPv6 URL pattern without port to match")
	}
}

func TestUpsertPolicy_ConcurrentUpdatesNoLostUpdatesOrPKConflict(t *testing.T) {
	st, _ := openTestStore(t)
	ctx := context.Background()

	f := false
	updates := []teampermissions.PolicyUpdate{
		{AllowPersonalMCP: &f, UpdatedBy: "u1"},
		{AllowPersonalIntegrations: &f, UpdatedBy: "u2"},
		{AllowPersonalSkills: &f, UpdatedBy: "u3"},
		{AllowPersonalPlugins: &f, UpdatedBy: "u4"},
		{AllowPersonalBYOK: &f, UpdatedBy: "u5"},
		{CloudInferenceEnabled: &f, UpdatedBy: "u6"},
	}

	var wg sync.WaitGroup
	errs := make(chan error, len(updates))
	for _, u := range updates {
		u := u
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := st.UpsertPolicy(ctx, acctAcme, u); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent UpsertPolicy failed: %v", err)
	}

	pol, found, err := st.GetPolicy(ctx, acctAcme)
	if err != nil || !found {
		t.Fatalf("GetPolicy after concurrent updates: found=%v err=%v", found, err)
	}
	if pol.AllowPersonalMCP || pol.AllowPersonalIntegrations || pol.AllowPersonalSkills || pol.AllowPersonalPlugins || pol.AllowPersonalBYOK || pol.CloudInferenceEnabled {
		t.Fatalf("concurrent UpsertPolicy lost an update: %+v", pol)
	}
	if pol.Version != int64(len(updates)) {
		t.Fatalf("expected version=%d after %d concurrent updates, got %d", len(updates), len(updates), pol.Version)
	}
}

func TestUnsealMemberMCPCredential_FailsClosedWhenServerDisabled(t *testing.T) {
	st, _ := openTestStore(t)
	ctx := context.Background()

	srv, err := st.CreateTeamMCPServer(ctx, acctAcme, teampermissions.CreateTeamMCPServerInput{
		Name:        "team-linear-disable-check",
		DisplayName: "Linear Workspace",
		ServerURL:   "https://mcp.linear.app/sse",
		Transport:   teampermissions.TransportSSE,
		AuthType:    teampermissions.AuthTypeOAuth,
		CreatedBy:   "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("CreateTeamMCPServer: %v", err)
	}
	if _, err := st.ConnectMemberMCPAuth(ctx, acctAcme, userOwner, srv.ID, "tok_secret_123", "owner@acme.test", []string{"read"}); err != nil {
		t.Fatalf("ConnectMemberMCPAuth: %v", err)
	}
	if plain, err := st.UnsealMemberMCPCredential(ctx, acctAcme, userOwner, srv.ID); err != nil || plain != "tok_secret_123" {
		t.Fatalf("UnsealMemberMCPCredential(enabled): %q %v", plain, err)
	}

	// Disable the Team MCP server -> UnsealMemberMCPCredential must fail closed!
	disabled := false
	if _, err := st.UpdateTeamMCPServer(ctx, acctAcme, srv.ID, teampermissions.UpdateTeamMCPServerInput{
		Enabled: &disabled,
	}); err != nil {
		t.Fatalf("UpdateTeamMCPServer(disable): %v", err)
	}
	if _, err := st.UnsealMemberMCPCredential(ctx, acctAcme, userOwner, srv.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound when unsealing credential for disabled Team MCP server, got %v", err)
	}
}
