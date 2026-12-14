package inferencetiers_test

import (
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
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

func openTestStore(t *testing.T) (*inferencetiers.Store, *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	clk := fixedClock{t: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "inferencetiers.db"),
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
		('01J0000000000000000000ACME', 'acme', 'Acme Corp', 'org', 'pro', '2026-12-13T00:00:00Z'),
		('01J0000000000000000000GLOB', 'globex', 'Globex Solo', 'personal', 'free', '2026-12-13T00:00:00Z')`).Error; err != nil {
		t.Fatalf("insert accounts: %v", err)
	}
	if err := db.Exec(`INSERT INTO users(id, email, display_name, auth_type, status, created_at) VALUES
		('01J00000000000000000ACME01', 'owner@acme.test', 'Acme Owner', 'oidc', 'active', '2026-12-13T00:00:00Z'),
		('01J00000000000000000ACME03', 'member@acme.test', 'Acme Member', 'oidc', 'active', '2026-12-13T00:00:00Z')`).Error; err != nil {
		t.Fatalf("insert users: %v", err)
	}

	st, err := inferencetiers.New(
		inferencetiers.DialectSQLite,
		db,
		inferencetiers.WithClock(clk),
		inferencetiers.WithCipher(cipher),
	)
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	return st, db
}

func TestStore_TeamPolicyAndOrgAllowlistEvaluation(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)

	pol, err := st.PutTeamPolicy(ctx, inferencetiers.TeamInferencePolicy{
		AccountID:           "01J0000000000000000000ACME",
		TeamTokenEnabled:    true,
		MonthlyBudgetMicros: 250_000_000,
		TeamByokEnabled:     true,
		EnabledModels:       []string{"hugo/fast", "claude-sonnet-4-6", "team_byok:openai/gpt-4.1-mini"},
		UpdatedBy:           "user:01J00000000000000000ACME01",
	}, nil)
	if err != nil {
		t.Fatalf("PutTeamPolicy: %v", err)
	}
	if pol.Version != 1 {
		t.Fatalf("version=%d want 1", pol.Version)
	}

	if err := st.EvaluateOrgInferenceAccess(ctx, "01J0000000000000000000ACME", "hugo/fast", nil); err != nil {
		t.Fatalf("expected hugo/fast allowed: %v", err)
	}
	if err := st.EvaluateOrgInferenceAccess(ctx, "01J0000000000000000000ACME", "gpt-5", nil); !errors.Is(err, inferencetiers.ErrModelNotEnabledByOrgAdmin) {
		t.Fatalf("expected ErrModelNotEnabledByOrgAdmin for gpt-5, got %v", err)
	}
	if err := st.EvaluateOrgInferenceAccess(ctx, "01J0000000000000000000ACME", "team_byok:openai/gpt-4.1-mini", nil); err != nil {
		t.Fatalf("expected enabled team_byok allowed: %v", err)
	}

	ver := int64(1)
	if _, err := st.PutTeamPolicy(ctx, inferencetiers.TeamInferencePolicy{
		AccountID:           "01J0000000000000000000ACME",
		TeamTokenEnabled:    false,
		MonthlyBudgetMicros: 250_000_000,
		TeamByokEnabled:     true,
		EnabledModels:       []string{"hugo/fast", "team_byok:openai/gpt-4.1-mini"},
	}, &ver); err != nil {
		t.Fatalf("PutTeamPolicy disable token: %v", err)
	}
	if err := st.EvaluateOrgInferenceAccess(ctx, "01J0000000000000000000ACME", "hugo/fast", nil); !errors.Is(err, inferencetiers.ErrTeamTokenDisabled) {
		t.Fatalf("expected ErrTeamTokenDisabled, got %v", err)
	}

	stale := int64(1)
	if _, err := st.PutTeamPolicy(ctx, inferencetiers.TeamInferencePolicy{
		AccountID:        "01J0000000000000000000ACME",
		TeamTokenEnabled: true,
	}, &stale); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale version, got %v", err)
	}

	if err := st.EvaluateOrgInferenceAccess(ctx, "01J0000000000000000000GLOB", "team_byok:openai/gpt-4.1-mini", nil); !errors.Is(err, inferencetiers.ErrOrgRequired) {
		t.Fatalf("expected ErrOrgRequired for personal account team_byok, got %v", err)
	}
}

func TestStore_ByokKeyEncryptionRotationRevokeScrubAndUserIsolation(t *testing.T) {
	ctx := context.Background()
	st, db := openTestStore(t)

	const secret1 = "sk-proj-super-secret-acme-team-key-0001"
	const secret2 = "sk-proj-super-secret-acme-team-key-0002"

	k, err := st.CreateTeamByokKey(ctx, "01J0000000000000000000ACME", "user:01J00000000000000000ACME01", "openai", "Acme Prod OpenAI", "", secret1)
	if err != nil {
		t.Fatalf("CreateTeamByokKey: %v", err)
	}
	if strings.Contains(k.Fingerprint, secret1) || strings.Contains(k.LogValue().String(), secret1) {
		t.Fatalf("plaintext secret leaked into key metadata or log value")
	}

	plain, err := st.UnsealTeamByokKey(ctx, "01J0000000000000000000ACME", k.ID)
	if err != nil || plain != secret1 {
		t.Fatalf("UnsealTeamByokKey=%q err=%v", plain, err)
	}
	var row struct{ Ciphertext []byte }
	if err := db.Raw(`SELECT ciphertext FROM team_byok_keys WHERE id = ?`, k.ID).Scan(&row).Error; err != nil {
		t.Fatalf("select ciphertext: %v", err)
	}
	if len(row.Ciphertext) == 0 || strings.Contains(string(row.Ciphertext), secret1) {
		t.Fatalf("plaintext secret appeared in DB ciphertext column or ciphertext empty")
	}

	rot, err := st.RotateTeamByokKey(ctx, "01J0000000000000000000ACME", k.ID, secret2, nil, nil)
	if err != nil {
		t.Fatalf("RotateTeamByokKey: %v", err)
	}
	if rot.Fingerprint == k.Fingerprint || rot.Version != 2 {
		t.Fatalf("expected new fingerprint and version=2, got %+v", rot)
	}
	plain2, err := st.UnsealTeamByokKey(ctx, "01J0000000000000000000ACME", k.ID)
	if err != nil || plain2 != secret2 {
		t.Fatalf("UnsealTeamByokKey after rotate=%q err=%v", plain2, err)
	}

	rev, err := st.RevokeTeamByokKey(ctx, "01J0000000000000000000ACME", k.ID)
	if err != nil || rev.Status != inferencetiers.StatusRevoked {
		t.Fatalf("RevokeTeamByokKey: %+v err=%v", rev, err)
	}
	if _, err := st.UnsealTeamByokKey(ctx, "01J0000000000000000000ACME", k.ID); !errors.Is(err, inferencetiers.ErrKeyRevoked) {
		t.Fatalf("expected ErrKeyRevoked after revoke, got %v", err)
	}
	var scrubbedRow struct{ Ciphertext []byte }
	_ = db.Raw(`SELECT ciphertext FROM team_byok_keys WHERE id = ?`, k.ID).Scan(&scrubbedRow)
	if len(scrubbedRow.Ciphertext) != 0 {
		t.Fatalf("expected ciphertext scrubbed on revoke, got %d bytes", len(scrubbedRow.Ciphertext))
	}

	ownerKey, err := st.CreateUserByokKey(ctx, "01J0000000000000000000ACME", "01J00000000000000000ACME01", "anthropic", "Owner Anthropic", "", "sk-ant-personal-9999")
	if err != nil {
		t.Fatalf("CreateUserByokKey: %v", err)
	}
	if _, err := st.GetUserByokKey(ctx, "01J0000000000000000000ACME", "01J00000000000000000ACME03", ownerKey.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-user key read, got %v", err)
	}
	if _, err := st.UnsealUserByokKey(ctx, "01J0000000000000000000ACME", "01J00000000000000000ACME03", ownerKey.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-user unseal, got %v", err)
	}
	if _, err := st.CreateUserByokModel(ctx, inferencetiers.UserByokModel{
		AccountID:   "01J0000000000000000000ACME",
		UserID:      "01J00000000000000000ACME03",
		KeyID:       ownerKey.ID,
		ModelID:     "claude-sonnet-4-6",
		DisplayName: "Stolen Key Model",
		Enabled:     true,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound when binding another user's personal key, got %v", err)
	}

	// Bugbot R2/R3 regression: monthly Team/Org Token budget exhaustion blocks HuGo Inference using real usage_ledger.at.
	if err := db.Exec(`CREATE TABLE usage_ledger (
		id TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		hosted_by TEXT NOT NULL,
		billed_cost_micros INTEGER NOT NULL,
		at DATETIME NOT NULL
	)`).Error; err != nil {
		t.Fatalf("create usage_ledger: %v", err)
	}
	if _, err := st.PutTeamPolicy(ctx, inferencetiers.TeamInferencePolicy{
		AccountID:           "01J0000000000000000000ACME",
		TeamTokenEnabled:    true,
		TeamByokEnabled:     true,
		MonthlyBudgetMicros: 5_000_000,
		EnabledModels:       []string{"hugo/fast", "team_byok:openai/gpt-4.1-mini"},
		UpdatedBy:           "01J00000000000000000ACME01",
	}, nil); err != nil {
		t.Fatalf("PutTeamPolicy budget: %v", err)
	}
	if err := st.EvaluateOrgInferenceAccess(ctx, "01J0000000000000000000ACME", "hugo/fast", nil); err != nil {
		t.Fatalf("expected allow before budget exhausted, got %v", err)
	}
	if err := db.Exec(`INSERT INTO usage_ledger (id, account_id, hosted_by, billed_cost_micros, at)
		VALUES ('ul1', '01J0000000000000000000ACME', 'hugo_cloud', 5000000, CURRENT_TIMESTAMP)`).Error; err != nil {
		t.Fatalf("insert usage_ledger: %v", err)
	}
	if err := st.EvaluateOrgInferenceAccess(ctx, "01J0000000000000000000ACME", "hugo/fast", nil); !errors.Is(err, inferencetiers.ErrTeamTokenDisabled) {
		t.Fatalf("expected ErrTeamTokenDisabled when monthly Team/Org budget exhausted, got %v", err)
	}
	// Team BYOK continues working directly even when Org Token monthly budget is exhausted.
	if err := st.EvaluateOrgInferenceAccess(ctx, "01J0000000000000000000ACME", "team_byok:openai/gpt-4.1-mini", nil); err != nil {
		t.Fatalf("Team BYOK should not be blocked by Org Token budget: %v", err)
	}

	// Bugbot R3 regression: BuildOrgCloudModelFilter must not match by upstreamModel when logical ID is disabled.
	if _, err := st.PutTeamPolicy(ctx, inferencetiers.TeamInferencePolicy{
		AccountID:           "01J0000000000000000000ACME",
		TeamTokenEnabled:    true,
		TeamByokEnabled:     true,
		MonthlyBudgetMicros: 0,
		EnabledModels:       []string{"openai/gpt-4.1-mini"},
		UpdatedBy:           "01J00000000000000000ACME01",
	}, nil); err != nil {
		t.Fatalf("PutTeamPolicy filter: %v", err)
	}
	keepFn, err := st.BuildOrgCloudModelFilter(ctx, "01J0000000000000000000ACME")
	if err != nil {
		t.Fatalf("BuildOrgCloudModelFilter: %v", err)
	}
	if keepFn("hugo/fast", "openai/gpt-4.1-mini", nil) {
		t.Fatalf("disabled logical model hugo/fast must NOT pass allowlist merely via shared upstreamModel")
	}
	if !keepFn("openai/gpt-4.1-mini", "openai/gpt-4.1-mini", nil) {
		t.Fatalf("explicitly allowed openai/gpt-4.1-mini must pass allowlist")
	}

	// Bugbot R3 regression: CreateUserByokModel rejects malformed model_id failing ParseModelRef.
	if _, err := st.CreateUserByokModel(ctx, inferencetiers.UserByokModel{
		AccountID:   "01J0000000000000000000ACME",
		UserID:      "01J00000000000000000ACME01",
		KeyID:       ownerKey.ID,
		ModelID:     "../bad/model",
		DisplayName: "Bad Ref",
		Enabled:     true,
	}); !errors.Is(err, inferencetiers.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid model_id, got %v", err)
	}
}
