package platform

import (
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func newTestService(t *testing.T) (*Service, *platformadmin.Store, *vault.EnvelopeCipher) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "platform_svc_test.db")
	st, err := platformadmin.Open(ctx, platformadmin.DialectSQLite, dbPath)
	if err != nil {
		t.Fatalf("platformadmin.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sqlDB, err := st.DB().DB()
	if err != nil {
		t.Fatalf("st.DB().DB(): %v", err)
	}
	if err := platformadmin.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("ApplySQLiteSchema: %v", err)
	}

	wrapper, err := vault.NewLocalKeyRingFromString("test-kms-v1:" + hex.EncodeToString([]byte(strings.Repeat("K", 32))))
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		Store:  st,
		Cipher: cipher,
		Clock:  fakes.NewFakeClock(now),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, st, cipher
}

func TestService_SecretKMSIsolationAndScrubbing(t *testing.T) {
	ctx := context.Background()
	svc, st, cipher := newTestService(t)

	const plaintext = "sk-platform-secret-plaintext-999999"

	res, err := svc.CreateOrReplaceSecret(ctx, CreateSecretInput{
		Actor:       "operator@hugo.test",
		Name:        "bifrost/openai/api_key",
		Plane:       platformadmin.PlanePlatformManaged,
		Provider:    "openai",
		Service:     "bifrost",
		SecretRef:   "gsm://hugo-517401/openai",
		SecretValue: plaintext,
	})
	if err != nil {
		t.Fatalf("CreateOrReplaceSecret: %v", err)
	}
	// Returned metadata must NEVER retain Ciphertext or DEKWrapped.
	if len(res.Secret.Ciphertext) != 0 || len(res.Secret.DEKWrapped) != 0 {
		t.Fatalf("CreateOrReplaceSecret returned ciphertext/DEK bytes in metadata response")
	}
	if res.Secret.Plane != platformadmin.PlanePlatformManaged {
		t.Fatalf("plane = %q, want %q", res.Secret.Plane, platformadmin.PlanePlatformManaged)
	}

	// Internal runtime consumer can resolve the sealed plaintext.
	resolved, err := svc.ResolveSecret(ctx, res.Secret.ID)
	if err != nil {
		t.Fatalf("ResolveSecret: %v", err)
	}
	if resolved != plaintext {
		t.Fatalf("ResolveSecret mismatch: got %q, want %q", resolved, plaintext)
	}

	// Cross-plane cryptographic isolation: opening platform ciphertext under a tenant AAD scope MUST fail!
	stored, err := st.Secrets().Get(ctx, res.Secret.ID)
	if err != nil {
		t.Fatalf("st.Secrets().Get: %v", err)
	}
	if _, err := cipher.Open(ctx, "acct:acme", stored.ID, stored.KMSKeyVersion, stored.Ciphertext, stored.DEKWrapped); err == nil {
		t.Fatal("expected AAD mismatch when opening platform ciphertext under tenant scope acct:acme")
	}

	// Reject tenant_byok plane with 422 ValidationError + refusal audit row.
	_, err = svc.CreateOrReplaceSecret(ctx, CreateSecretInput{
		Actor:    "operator@hugo.test",
		Name:     "bifrost/openai/tenant_leak",
		Plane:    "tenant_byok",
		Provider: "openai",
		Service:  "bifrost",
	})
	var vErr *ValidationError
	if !errors.As(err, &vErr) {
		t.Fatalf("CreateOrReplaceSecret(tenant_byok) err = %v, want *ValidationError", err)
	}

	// Revoke must scrub Ciphertext and DEKWrapped at rest across secret and versions.
	revRes, err := svc.RevokeSecret(ctx, "operator@hugo.test", res.Secret.ID, "key compromised")
	if err != nil {
		t.Fatalf("RevokeSecret: %v", err)
	}
	if revRes.Secret.Status != platformadmin.SecretStatusRevoked {
		t.Fatalf("revoked status = %q, want revoked", revRes.Secret.Status)
	}
	storedAfter, err := st.Secrets().Get(ctx, res.Secret.ID)
	if err != nil {
		t.Fatalf("Get after revoke: %v", err)
	}
	if len(storedAfter.Ciphertext) != 0 || len(storedAfter.DEKWrapped) != 0 {
		t.Fatalf("expected revoked secret ciphertext & DEK to be scrubbed at rest")
	}
	versions, err := st.Secrets().ListVersions(ctx, res.Secret.ID)
	if err != nil || len(versions) != 1 {
		t.Fatalf("ListVersions = (%d, %v), want 1", len(versions), err)
	}
	if len(versions[0].Ciphertext) != 0 || len(versions[0].DEKWrapped) != 0 {
		t.Fatalf("expected revoked secret version ciphertext & DEK to be scrubbed at rest")
	}
	if _, err := svc.ResolveSecret(ctx, res.Secret.ID); !errors.Is(err, ErrAlreadyRevoked) {
		t.Fatalf("ResolveSecret after revoke = %v, want ErrAlreadyRevoked", err)
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestService_LastActiveAdminConcurrentGuard(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t)

	a1, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{Actor: "seed", Email: "operator@hugo.test"})
	if err != nil {
		t.Fatalf("CreateOrPromoteAdmin #1: %v", err)
	}
	a2, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{Actor: "seed", Email: "platform-admin@hugo.test"})
	if err != nil {
		t.Fatalf("CreateOrPromoteAdmin #2: %v", err)
	}

	// Race two concurrent revocations of BOTH admins; serialized locking must allow
	// exactly ONE to succeed and refuse the second with ErrLastActiveAdmin!
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		succeeded   int
		lastAdmin49 int
	)
	for _, id := range []string{a1.Admin.ID, a2.Admin.ID} {
		wg.Add(1)
		go func(targetID string) {
			defer wg.Done()
			_, err := svc.RemoveAdmin(ctx, "operator@hugo.test", targetID, "concurrent revoke")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrLastActiveAdmin):
				lastAdmin49++
			default:
				t.Errorf("unexpected error removing %s: %v", targetID, err)
			}
		}(id)
	}
	wg.Wait()

	if succeeded != 1 || lastAdmin49 != 1 {
		t.Fatalf("concurrent revoke results: succeeded=%d ErrLastActiveAdmin=%d, want 1/1", succeeded, lastAdmin49)
	}
	active, err := st.Admins().CountActive(ctx)
	if err != nil || active != 1 {
		t.Fatalf("remaining active admins = (%d, %v), want 1", active, err)
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain after concurrent revokes: %v", err)
	}
}

func TestService_MaintenanceCASAndConfigRevisions(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t)

	m0, err := svc.GetMaintenance(ctx)
	if err != nil {
		t.Fatalf("GetMaintenance: %v", err)
	}
	if m0.Version != 1 || m0.MaintenanceMode {
		t.Fatalf("initial maintenance = %+v, want version=1 maintenance_mode=false", m0)
	}

	modeTrue := true
	exp1 := int64(1)
	res1, err := svc.UpdateMaintenance(ctx, UpdateMaintenanceInput{
		Actor:           "operator@hugo.test",
		MaintenanceMode: &modeTrue,
		DrainState:      platformadmin.DrainStateDraining,
		CacheState:      platformadmin.CacheStateReconciling,
		Reason:          "rolling upgrade",
		ExpectedVersion: &exp1,
	})
	if err != nil {
		t.Fatalf("UpdateMaintenance(v1->v2): %v", err)
	}
	if res1.State.Version != 2 || !res1.State.MaintenanceMode || res1.State.FleetHealth != platformadmin.FleetHealthMaintenance {
		t.Fatalf("updated maintenance = %+v", res1.State)
	}

	// Stale expected_version=1 must fail with ErrVersionConflict.
	_, err = svc.UpdateMaintenance(ctx, UpdateMaintenanceInput{
		Actor:           "operator@hugo.test",
		DrainState:      platformadmin.DrainStateDrained,
		ExpectedVersion: &exp1,
	})
	if !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale UpdateMaintenance err = %v, want ErrVersionConflict", err)
	}

	// Config revision table recorded the update.
	revs, err := st.ConfigRevisions().ListByComponent(ctx, platformadmin.ConfigComponentMaintenance, 10)
	if err != nil || len(revs) != 1 {
		t.Fatalf("ListByComponent(maintenance) = (%d, %v), want 1", len(revs), err)
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestService_AuditBeforeMutationBlocksSideEffectOnFailure(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t)

	// Force audit write failure by dropping platform_admin_audit table inside this isolated test DB.
	if err := st.DB().Exec(`DROP TABLE platform_admin_audit`).Error; err != nil {
		t.Fatalf("drop platform_admin_audit: %v", err)
	}
	if _, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{Actor: "operator@hugo.test", Email: "blocked@hugo.test"}); err == nil {
		t.Fatal("expected CreateOrPromoteAdmin to fail when immutable audit write fails")
	}
	if _, err := st.Admins().GetByEmail(ctx, "blocked@hugo.test"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected no admin row after failed audit write, got err=%v", err)
	}
}
