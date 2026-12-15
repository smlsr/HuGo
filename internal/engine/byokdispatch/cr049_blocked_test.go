package byokdispatch_test

import (
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"testing"

	"github.com/hugo-ai/hugo/internal/engine/byokdispatch"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/internal/vault"
)

// TestCR049_StoreKeyResolver_PersonalByokBlocked verifies that
// `StoreKeyResolver.ResolvePersonalByokCredential` refuses runtime credential
// dispatch with `inferencetiers.ErrAccountBlocked` when either the target
// account OR the caller's personal workspace is on the `blocked` plan.
func TestCR049_StoreKeyResolver_PersonalByokBlocked(t *testing.T) {
	ctx := context.Background()
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "byok_blocked.db"),
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": kek})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(ring.Close)
	cipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	st, err := inferencetiers.New(inferencetiers.DialectSQLite, cs.DB(), inferencetiers.WithCipher(cipher))
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	const blockedAcctID = "01J00000000000000000BLK101"
	const activeOrgID = "01J00000000000000000ORG101"
	const personalBlockedID = "01J00000000000000000PRB101"
	const userID = "01J00000000000000000USR101"

	for _, stmt := range []string{
		`INSERT INTO accounts (id, slug, name, plan_id, kind, created_at) VALUES ('` + blockedAcctID + `', 'blocked-a', 'Blocked A', 'blocked', 'personal', CURRENT_TIMESTAMP)`,
		`INSERT INTO accounts (id, slug, name, plan_id, kind, created_at) VALUES ('` + activeOrgID + `', 'active-org', 'Active Org', 'team', 'org', CURRENT_TIMESTAMP)`,
		`INSERT INTO accounts (id, slug, name, plan_id, kind, created_at) VALUES ('` + personalBlockedID + `', 'personal-b', 'Personal B', 'blocked', 'personal', CURRENT_TIMESTAMP)`,
		`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES ('` + userID + `', 'u@acme.test', 'User', 'sso', 'active', CURRENT_TIMESTAMP)`,
		`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J00000000000000000MEM101', '` + personalBlockedID + `', '` + userID + `', CURRENT_TIMESTAMP)`,
	} {
		if err := cs.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("seed %s: %v", stmt, err)
		}
	}

	k1, err := st.CreateUserByokKey(ctx, blockedAcctID, "01J00000000000000000USR102", "openai", "k1", "", "sk-test-k1")
	if err != nil {
		t.Fatalf("CreateUserByokKey k1: %v", err)
	}
	if _, err := st.CreateUserByokModel(ctx, inferencetiers.UserByokModel{
		AccountID:     blockedAcctID,
		UserID:        "01J00000000000000000USR102",
		KeyID:         k1.ID,
		Provider:      "openai",
		ModelID:       "gpt-4o",
		DisplayName:   "GPT-4o",
		Enabled:       true,
		ContextWindow: 128000,
	}); err != nil {
		t.Fatalf("CreateUserByokModel k1: %v", err)
	}

	k2, err := st.CreateUserByokKey(ctx, activeOrgID, userID, "openai", "k2", "", "sk-test-k2")
	if err != nil {
		t.Fatalf("CreateUserByokKey k2: %v", err)
	}
	if _, err := st.CreateUserByokModel(ctx, inferencetiers.UserByokModel{
		AccountID:     activeOrgID,
		UserID:        userID,
		KeyID:         k2.ID,
		Provider:      "openai",
		ModelID:       "gpt-4o",
		DisplayName:   "GPT-4o",
		Enabled:       true,
		ContextWindow: 128000,
	}); err != nil {
		t.Fatalf("CreateUserByokModel k2: %v", err)
	}

	resolver := byokdispatch.StoreKeyResolver{Store: st}
	if _, err := resolver.ResolvePersonalByokCredential(ctx, blockedAcctID, "01J00000000000000000USR102", "openai", "personal_byok:openai/gpt-4o"); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("ResolvePersonalByokCredential(blocked account) err=%v want ErrAccountBlocked", err)
	}
	if _, err := resolver.ResolvePersonalByokCredential(ctx, activeOrgID, userID, "openai", "personal_byok:openai/gpt-4o"); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("ResolvePersonalByokCredential(blocked personal workspace) err=%v want ErrAccountBlocked", err)
	}
}
