package seed_test

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/internal/vault"
)

func TestCR036_TeamPermissionsSeedManifest_ValidIdempotentAndAuditChainIntact(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, _, logger := openSeedOpsSQLite(t)

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	rep1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if rep1.TotalRecords != seedOpsFullTotal {
		t.Fatalf("Run #1 TotalRecords=%d want %d", rep1.TotalRecords, seedOpsFullTotal)
	}

	// Second run must be strictly idempotent (zero rows changed).
	rep2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if rep2.RowsChanged != 0 {
		t.Fatalf("Run #2 RowsChanged=%d want 0 (idempotent)", rep2.RowsChanged)
	}

	// Verify seeded rows through the teampermissions store.
	var kek [32]byte
	if _, err := rand.Read(kek[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("seed-test-v1", map[string][]byte{"seed-test-v1": kek[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(ring.Close)
	cipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	ps, err := permstore.New(permstore.DialectSQLite, store.DB(), permstore.WithCipher(cipher))
	if err != nil {
		t.Fatalf("permstore.New: %v", err)
	}
	pol, found, err := ps.GetPolicy(ctx, seedCoreAcmeID)
	if err != nil || !found {
		t.Fatalf("GetPolicy(acme): found=%v err=%v", found, err)
	}
	if !pol.AllowPersonalMCP || !pol.AllowPersonalIntegrations || !pol.AllowPersonalSkills || !pol.AllowPersonalPlugins || !pol.AllowPersonalBYOK || !pol.CloudInferenceEnabled {
		t.Fatalf("expected permissive acme seed baseline policy, got %+v", pol)
	}
	if len(pol.MCPAllowlist) < 3 {
		t.Fatalf("expected >= 3 MCP allowlist patterns in acme seed, got %+v", pol.MCPAllowlist)
	}
	if !permstore.MatchMCPAllowlist(pol.MCPAllowlist, "fixture", "https://hugo.localtest.me/fake/mcp", "") {
		t.Fatalf("acme seed MCP allowlist must allow localtest.me fake MCP")
	}

	servers, err := ps.ListTeamMCPServers(ctx, seedCoreAcmeID)
	if err != nil || len(servers) != 2 {
		t.Fatalf("expected 2 seeded Team MCP servers, got %d err=%v", len(servers), err)
	}
	for _, s := range servers {
		if !s.PerMemberAuth {
			t.Fatalf("Team MCP server %s must enforce per_member_auth=true", s.Name)
		}
	}

	// Verify per-member auth starts cleanly disconnected (never statically seeded) and
	// that re-running seed preserves live per-member vault credentials without conflict.
	ownerSrvs, err := ps.ListMemberTeamMCPServers(ctx, seedCoreAcmeID, "01J00000000000000000ACME01")
	if err != nil || len(ownerSrvs) != 2 {
		t.Fatalf("ListMemberTeamMCPServers(owner): %+v err=%v", ownerSrvs, err)
	}
	for _, os := range ownerSrvs {
		if os.MemberAuthStatus != permstore.MemberAuthDisconnected {
			t.Fatalf("fresh seed must leave owner disconnected on %s, got %s", os.Name, os.MemberAuthStatus)
		}
	}
	if _, err := ps.ConnectMemberMCPAuth(ctx, seedCoreAcmeID, "01J00000000000000000ACME01", ownerSrvs[0].ID, "live-owner-oauth-token-must-survive-reseed", "owner@acme.test", []string{"read"}); err != nil {
		t.Fatalf("ConnectMemberMCPAuth(owner): %v", err)
	}
	// Re-run seed after live member auth exists: must not error or wipe live ciphertext.
	rep3, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #3 after live member auth: %v", err)
	}
	if rep3.RowsChanged != 0 {
		t.Fatalf("Run #3 RowsChanged=%d want 0", rep3.RowsChanged)
	}
	unsealed, err := ps.UnsealMemberMCPCredential(ctx, seedCoreAcmeID, "01J00000000000000000ACME01", ownerSrvs[0].ID)
	if err != nil || unsealed != "live-owner-oauth-token-must-survive-reseed" {
		t.Fatalf("expected live member credential to survive re-seed, got %q err=%v", unsealed, err)
	}
	memberSrvs, err := ps.ListMemberTeamMCPServers(ctx, seedCoreAcmeID, "01J00000000000000000ACME03")
	if err != nil || len(memberSrvs) != 2 {
		t.Fatalf("ListMemberTeamMCPServers(member): %+v err=%v", memberSrvs, err)
	}
	for _, ms := range memberSrvs {
		if ms.MemberAuthStatus != permstore.MemberAuthDisconnected {
			t.Fatalf("member must remain disconnected on %s when owner connects, got %s", ms.Name, ms.MemberAuthStatus)
		}
	}

	ints, err := ps.ListTeamSharedIntegrations(ctx, seedCoreAcmeID, false)
	if err != nil || len(ints) != 3 {
		t.Fatalf("expected 3 seeded Team integrations, got %d err=%v", len(ints), err)
	}
	skills, err := ps.ListTeamSharedSkills(ctx, seedCoreAcmeID, false)
	if err != nil || len(skills) != 2 {
		t.Fatalf("expected 2 seeded Team skills, got %d err=%v", len(skills), err)
	}
	plugins, err := ps.ListTeamSharedPlugins(ctx, seedCoreAcmeID, false)
	if err != nil || len(plugins) != 1 {
		t.Fatalf("expected 1 seeded Team plugin, got %d err=%v", len(plugins), err)
	}

	// Verify platform_admin_audit hash chain stays completely valid.
	paStore, err := platformadmin.NewFromGORM(store.DB(), platformadmin.DialectSQLite)
	if err != nil {
		t.Fatalf("platformadmin.NewFromGORM: %v", err)
	}
	if _, err := paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("platform_admin_audit chain_valid must remain true after CR-036 seed: %v", err)
	}
}
