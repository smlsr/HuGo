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

	corestore "github.com/hugo-ai/hugo/internal/store/core"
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

type recordingGrantSyncer struct {
	mu          sync.Mutex
	ensureCalls []string
	grantCalls  []string
	revokeCalls []string
	notifyCalls int
	emailToUID  map[string]string
}

func (r *recordingGrantSyncer) EnsurePlatformAdminUser(_ context.Context, email, _, requestedUserID string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureCalls = append(r.ensureCalls, email)
	if uid, ok := r.emailToUID[strings.ToLower(strings.TrimSpace(email))]; ok {
		return uid, nil
	}
	if strings.TrimSpace(requestedUserID) != "" {
		return strings.TrimSpace(requestedUserID), nil
	}
	uid := "uid-" + strings.ToLower(strings.TrimSpace(email))
	if r.emailToUID == nil {
		r.emailToUID = make(map[string]string)
	}
	r.emailToUID[strings.ToLower(strings.TrimSpace(email))] = uid
	return uid, nil
}

func (r *recordingGrantSyncer) GrantPlatformOperator(_ context.Context, userID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.grantCalls = append(r.grantCalls, userID)
	return nil
}

func (r *recordingGrantSyncer) RevokePlatformOperator(_ context.Context, userID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revokeCalls = append(r.revokeCalls, userID)
	return nil
}

func (r *recordingGrantSyncer) NotifyPolicyChanged(_ context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notifyCalls++
}

func TestBugbot3_AdminLifecycleDistinctUserIDAndReactivation(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "bugbot3_admin_lifecycle.db")
	st, err := platformadmin.Open(ctx, platformadmin.DialectSQLite, dbPath)
	if err != nil {
		t.Fatalf("platformadmin.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sqlDB, err := st.DB().DB()
	if err != nil {
		t.Fatalf("DB().DB(): %v", err)
	}
	if err := platformadmin.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("ApplySQLiteSchema: %v", err)
	}

	syncer := &recordingGrantSyncer{
		emailToUID: map[string]string{
			"alice@hugo.test":       "01J0000000000000000ALICE01",
			"alice-alias@hugo.test": "01J0000000000000000ALICE01", // shares alice's UserID
			"bob@hugo.test":         "01J000000000000000000BOB02",
		},
	}
	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		Store:       st,
		GrantSyncer: syncer,
		Clock:       fakes.NewFakeClock(now),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// 1. Create alice@hugo.test -> binds user_id and calls GrantPlatformOperator.
	alice, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor: "seed",
		Email: "alice@hugo.test",
	})
	if err != nil {
		t.Fatalf("CreateOrPromoteAdmin(alice): %v", err)
	}
	if alice.Admin.UserID != "01J0000000000000000ALICE01" {
		t.Fatalf("alice.UserID = %q, want 01J0000000000000000ALICE01", alice.Admin.UserID)
	}

	// 2. Promoting a second email resolving to the SAME active UserID must fail with ErrAlreadyActive.
	if _, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor: "seed",
		Email: "alice-alias@hugo.test",
	}); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("CreateOrPromoteAdmin(duplicate user_id) err = %v, want ErrAlreadyActive", err)
	}

	// 3. Insert a legacy revoked row with EMPTY user_id directly into SQLite, then
	// reactivate it via UpdateAdmin -> MUST call EnsurePlatformAdminUser + GrantPlatformOperator!
	revokedAt := now.Add(-time.Hour)
	revokedRow := platformadmin.PlatformAdmin{
		ID:            "legacy-revoked-bob",
		UserID:        "",
		Email:         "bob@hugo.test",
		CanonicalRole: platformadmin.CanonicalPlatformRole,
		RoleLabel:     platformadmin.AdminStatusRevoked,
		Status:        platformadmin.AdminStatusRevoked,
		CreatedBy:     "legacy",
		CreatedAt:     now.Add(-2 * time.Hour),
		UpdatedBy:     "legacy",
		UpdatedAt:     revokedAt,
		RevokedAt:     &revokedAt,
	}
	if err := st.DB().Create(&revokedRow).Error; err != nil {
		t.Fatalf("insert legacy revoked row with empty user_id: %v", err)
	}

	activeStatus := platformadmin.AdminStatusActive
	reactivated, err := svc.UpdateAdmin(ctx, UpdateAdminInput{
		Actor:   "seed",
		AdminID: "legacy-revoked-bob",
		Status:  &activeStatus,
		Reason:  "reactivate legacy admin",
	})
	if err != nil {
		t.Fatalf("UpdateAdmin(reactivate empty user_id): %v", err)
	}
	if reactivated.Admin.UserID != "01J000000000000000000BOB02" {
		t.Fatalf("reactivated.UserID = %q, want 01J000000000000000000BOB02", reactivated.Admin.UserID)
	}
	if reactivated.Admin.Status != platformadmin.AdminStatusActive {
		t.Fatalf("reactivated.Status = %q, want active", reactivated.Admin.Status)
	}
	syncer.mu.Lock()
	grantCount := len(syncer.grantCalls)
	lastGrant := syncer.grantCalls[grantCount-1]
	syncer.mu.Unlock()
	if grantCount != 2 || lastGrant != "01J000000000000000000BOB02" {
		t.Fatalf("expected GrantPlatformOperator called on reactivation: calls=%v", syncer.grantCalls)
	}

	// 4. CountActive counts distinct non-empty user_ids (= 2: alice + bob).
	cnt, err := st.Admins().CountActive(ctx)
	if err != nil || cnt != 2 {
		t.Fatalf("CountActive = (%d, %v), want (2, nil)", cnt, err)
	}

	// 5. Removing bob leaves alice as last active distinct admin -> bob revoked, then alice blocked.
	if _, err := svc.RemoveAdmin(ctx, "seed", "legacy-revoked-bob", "offboard bob"); err != nil {
		t.Fatalf("RemoveAdmin(bob): %v", err)
	}
	syncer.mu.Lock()
	revokeCalls := append([]string(nil), syncer.revokeCalls...)
	syncer.mu.Unlock()
	if len(revokeCalls) != 1 || revokeCalls[0] != "01J000000000000000000BOB02" {
		t.Fatalf("revokeCalls = %v, want [01J000000000000000000BOB02]", revokeCalls)
	}

	if _, err := svc.RemoveAdmin(ctx, "seed", alice.Admin.ID, "attempt remove last"); !errors.Is(err, ErrLastActiveAdmin) {
		t.Fatalf("RemoveAdmin(last active alice) err = %v, want ErrLastActiveAdmin", err)
	}

	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestBugbot4And8_SecretRotateRevokeCrossPlaneAndRefusalAudit(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t)

	// Seed a valid platform_managed secret AND a rogue non-platform row directly in DB.
	valid, err := svc.CreateOrReplaceSecret(ctx, CreateSecretInput{
		Actor:       "user:operator1",
		Name:        "bifrost/openai/bugbot48",
		Plane:       platformadmin.PlanePlatformManaged,
		Provider:    "openai",
		Service:     "bifrost",
		SecretValue: "sk-initial-platform-secret",
	})
	if err != nil {
		t.Fatalf("CreateOrReplaceSecret: %v", err)
	}

	now := time.Date(2026, 12, 12, 16, 5, 0, 0, time.UTC)
	rogue := platformadmin.PlatformSecret{
		ID:            "rogue-non-platform-sec",
		Name:          "tenant/rogue/byok",
		Plane:         "tenant_byok",
		Provider:      "openai",
		Service:       "bifrost",
		Fingerprint:   "sha256:rogue",
		ActiveVersion: 1,
		Status:        platformadmin.SecretStatusActive,
		Health:        platformadmin.SecretHealthOK,
		CreatedBy:     "rogue",
		UpdatedBy:     "rogue",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.DB().Exec(`DROP TRIGGER IF EXISTS trg_platform_secrets_plane_insert`).Error; err != nil {
		t.Fatalf("drop insert trigger for test: %v", err)
	}
	if err := st.DB().Exec(`PRAGMA ignore_check_constraints = ON`).Error; err != nil {
		t.Fatalf("disable check constraints for test: %v", err)
	}
	if err := st.DB().Create(&rogue).Error; err != nil {
		t.Fatalf("insert rogue row: %v", err)
	}
	if err := st.DB().Exec(`PRAGMA ignore_check_constraints = OFF`).Error; err != nil {
		t.Fatalf("re-enable check constraints for test: %v", err)
	}

	// Finding #8a: RotateSecret with tenant/BYOK secret_ref MUST reject with /secret_ref validation error AND record cross_plane_refused audit.
	var valErr *ValidationError
	if _, err := svc.RotateSecret(ctx, RotateSecretInput{
		Actor:     "operator@hugo.test",
		SecretID:  valid.Secret.ID,
		SecretRef: "tenant://acme/byok-key",
	}); !errors.As(err, &valErr) || len(valErr.Fields) == 0 || valErr.Fields[0].Pointer != "/secret_ref" {
		t.Fatalf("RotateSecret(BYOK ref) err = %v, want *ValidationError at /secret_ref", err)
	}

	// Finding #8b: RotateSecret against non-platform stored row MUST return ErrCrossPlaneRefused AND record refusal audit.
	if _, err := svc.RotateSecret(ctx, RotateSecretInput{
		Actor:       "operator@hugo.test",
		SecretID:    rogue.ID,
		SecretValue: "sk-rotate-rogue",
	}); !errors.Is(err, ErrCrossPlaneRefused) {
		t.Fatalf("RotateSecret(non-platform row) err = %v, want ErrCrossPlaneRefused", err)
	}

	// Finding #4a: RevokeSecretWithInput with non-platform plane MUST return ErrCrossPlaneRefused AND record refusal audit.
	if _, err := svc.RevokeSecretWithInput(ctx, RevokeSecretInput{
		Actor:    "operator@hugo.test",
		SecretID: valid.Secret.ID,
		Plane:    "tenant_byok",
	}); !errors.Is(err, ErrCrossPlaneRefused) {
		t.Fatalf("RevokeSecretWithInput(tenant_byok plane) err = %v, want ErrCrossPlaneRefused", err)
	}

	// Finding #4b: RevokeSecretWithInput with BYOK target ID MUST return ErrCrossPlaneRefused AND record refusal audit.
	if _, err := svc.RevokeSecretWithInput(ctx, RevokeSecretInput{
		Actor:    "operator@hugo.test",
		SecretID: "cred_tenant_123",
	}); !errors.Is(err, ErrCrossPlaneRefused) {
		t.Fatalf("RevokeSecretWithInput(BYOK secretID) err = %v, want ErrCrossPlaneRefused", err)
	}

	// Finding #4c: RevokeSecretWithInput against non-platform stored row MUST return ErrCrossPlaneRefused AND record refusal audit.
	if _, err := svc.RevokeSecretWithInput(ctx, RevokeSecretInput{
		Actor:    "operator@hugo.test",
		SecretID: rogue.ID,
	}); !errors.Is(err, ErrCrossPlaneRefused) {
		t.Fatalf("RevokeSecretWithInput(non-platform row) err = %v, want ErrCrossPlaneRefused", err)
	}

	// Verify all 5 cross_plane_refused audit rows exist and chain verifies cleanly.
	audits, err := st.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	crossPlaneCount := 0
	for _, ev := range audits {
		if ev.Outcome == "deny" && ev.Reason == "cross_plane_refused" {
			crossPlaneCount++
			if strings.Contains(ev.Actor, "@") {
				t.Errorf("refusal audit row %s leaked unredacted email actor %q", ev.ID, ev.Actor)
			}
		}
	}
	if crossPlaneCount < 5 {
		t.Fatalf("cross_plane_refused audit count = %d, want >= 5", crossPlaneCount)
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestBugbot5_RefusalAuditRedactsCallerEmail(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t)

	// Record authz refusal with raw email actor AND email-shaped resource ID.
	if err := svc.RecordAuthzRefusal(ctx, "bob@acme.test", "authz.platform_admin.read", "platform_admin", "bob@acme.test", "forbidden"); err != nil {
		t.Fatalf("RecordAuthzRefusal(email): %v", err)
	}
	if err := svc.RecordAuthzRefusal(ctx, "user:carol@globex.test", "authz.platform_secret.write", "platform_secret", "plat-sec-1", "cross_tenant"); err != nil {
		t.Fatalf("RecordAuthzRefusal(user:email): %v", err)
	}
	// Non-email canonical ULID subject must remain intact.
	if err := svc.RecordAuthzRefusal(ctx, "user:01J000000000000000000BOB02", "authz.platform_secret.write", "platform_secret", "plat-sec-1", "forbidden"); err != nil {
		t.Fatalf("RecordAuthzRefusal(ulid): %v", err)
	}

	audits, err := st.Audit().List(ctx, 20)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	if len(audits) != 3 {
		t.Fatalf("expected 3 audit rows, got %d", len(audits))
	}

	redactedCount := 0
	preservedULID := false
	for _, ev := range audits {
		if strings.Contains(ev.Actor, "@") || strings.Contains(ev.ResourceID, "@") {
			t.Errorf("refusal audit row %s leaked email address: actor=%q resource_id=%q", ev.ID, ev.Actor, ev.ResourceID)
		}
		if ev.Actor == "user:redacted" {
			redactedCount++
		}
		if ev.Actor == "user:01J000000000000000000BOB02" {
			preservedULID = true
		}
	}
	if redactedCount != 2 {
		t.Errorf("redacted actor count = %d, want 2", redactedCount)
	}
	if !preservedULID {
		t.Errorf("expected canonical ULID actor to be preserved on refusal audit")
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

type provisionalGrantSyncer struct {
	inner            GrantSyncer
	st               *platformadmin.Store
	resolvedUserID   string
	provisionalEmail string
	calls            int
}

func (p *provisionalGrantSyncer) EnsurePlatformAdminUser(ctx context.Context, email, displayName, requestedUserID string) (string, error) {
	p.calls++
	// Write a provisional row inside the caller's active SQL transaction before
	// returning a conflicting user_id so tests prove InSerializedTx rolls it back.
	if p.provisionalEmail != "" {
		u := corestore.User{
			ID:        platformadmin.NewULID(nil),
			Email:     p.provisionalEmail,
			AuthType:  "oidc",
			Status:    "active",
			CreatedAt: time.Now().UTC(),
		}
		if err := p.st.TxDB(ctx).Create(&u).Error; err != nil {
			return "", err
		}
	}
	if p.resolvedUserID != "" {
		return p.resolvedUserID, nil
	}
	return p.inner.EnsurePlatformAdminUser(ctx, email, displayName, requestedUserID)
}

func (p *provisionalGrantSyncer) GrantPlatformOperator(ctx context.Context, userID string) error {
	if p.inner != nil {
		return p.inner.GrantPlatformOperator(ctx, userID)
	}
	return nil
}

func (p *provisionalGrantSyncer) RevokePlatformOperator(ctx context.Context, userID string) error {
	if p.inner != nil {
		return p.inner.RevokePlatformOperator(ctx, userID)
	}
	return nil
}

func (p *provisionalGrantSyncer) NotifyPolicyChanged(ctx context.Context) {
	if p.inner != nil {
		p.inner.NotifyPolicyChanged(ctx)
	}
}

func TestBugbotR2_CreateOrPromoteAdminPreChecksUserIDAndRollsBackTxOnConflict(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "platform_r2_add_admin.db")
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
	if err := st.DB().Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			display_name TEXT,
			auth_type TEXT NOT NULL,
			idp TEXT,
			idp_subject TEXT,
			password_hash TEXT,
			status TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS casbin_rule (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ptype TEXT, v0 TEXT, v1 TEXT, v2 TEXT, v3 TEXT, v4 TEXT, v5 TEXT
		);
	`).Error; err != nil {
		t.Fatalf("create users/casbin_rule tables: %v", err)
	}

	wrapper, err := vault.NewLocalKeyRingFromString("test-kms-v1:" + hex.EncodeToString([]byte(strings.Repeat("R", 32))))
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	realSyncer := NewStoreGrantSyncer(st, nil, clk)
	svc, err := NewService(Config{
		Store:       st,
		Cipher:      cipher,
		Clock:       clk,
		GrantSyncer: realSyncer,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	first, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:     "seed",
		Email:     "primary-op@hugo.test",
		RoleLabel: "Platform Admin",
	})
	if err != nil {
		t.Fatalf("CreateOrPromoteAdmin(primary): %v", err)
	}

	// Finding #3a: Caller passes BOTH user_id of existing active admin AND a new alias email.
	// MUST return ErrAlreadyActive (NOT a 500 PK duplicate error), MUST NOT insert any new user,
	// and MUST record an already_active refusal audit row.
	if _, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:     "operator@hugo.test",
		Email:     "alias-conflict@hugo.test",
		UserID:    first.Admin.UserID,
		RoleLabel: "Platform Admin",
	}); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("CreateOrPromoteAdmin(duplicate user_id + alias email) err = %v, want ErrAlreadyActive", err)
	}
	var aliasUserCount int64
	if err := st.DB().Model(&corestore.User{}).Where("LOWER(email) = ?", "alias-conflict@hugo.test").Count(&aliasUserCount).Error; err != nil {
		t.Fatalf("count alias user: %v", err)
	}
	if aliasUserCount != 0 {
		t.Fatalf("expected 0 users created for conflicting alias email, got %d", aliasUserCount)
	}

	// Finding #3b: When EnsurePlatformAdminUser provisions a row inside txCtx and resolves to
	// an existing active admin's user_id, InSerializedTx MUST return a non-nil error so the
	// provisional users row is ROLLED BACK cleanly before recording the refusal audit row.
	provSyncer := &provisionalGrantSyncer{
		inner:            realSyncer,
		st:               st,
		resolvedUserID:   first.Admin.UserID,
		provisionalEmail: "must-roll-back@hugo.test",
	}
	svcRollback, err := NewService(Config{
		Store:       st,
		Cipher:      cipher,
		Clock:       clk,
		GrantSyncer: provSyncer,
	})
	if err != nil {
		t.Fatalf("NewService(rollback): %v", err)
	}
	if _, err := svcRollback.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:     "operator@hugo.test",
		Email:     "resolved-conflict@hugo.test",
		RoleLabel: "Platform Admin",
	}); !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("CreateOrPromoteAdmin(post-ensure conflict) err = %v, want ErrAlreadyActive", err)
	}
	if provSyncer.calls != 1 {
		t.Fatalf("expected provisionalGrantSyncer called once, got %d", provSyncer.calls)
	}
	var rolledBackCount int64
	if err := st.DB().Model(&corestore.User{}).Where("LOWER(email) = ?", "must-roll-back@hugo.test").Count(&rolledBackCount).Error; err != nil {
		t.Fatalf("count rolled-back user: %v", err)
	}
	if rolledBackCount != 0 {
		t.Fatalf("expected provisional users row to roll back on 409 conflict, found %d committed rows", rolledBackCount)
	}

	audits, err := st.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	refusalCount := 0
	for _, ev := range audits {
		if ev.Action == "platform.admin.create" && ev.Outcome == "deny" && ev.Reason == "already_active" {
			refusalCount++
		}
	}
	if refusalCount < 2 {
		t.Fatalf("expected >= 2 already_active refusal audits, got %d", refusalCount)
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestBugbotR2_UpdateAdminBackfillEmptyUserIDChecksActiveUserConflict(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "platform_r2_update_backfill.db")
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
	if err := st.DB().Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			display_name TEXT,
			auth_type TEXT NOT NULL,
			idp TEXT,
			idp_subject TEXT,
			password_hash TEXT,
			status TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS casbin_rule (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ptype TEXT, v0 TEXT, v1 TEXT, v2 TEXT, v3 TEXT, v4 TEXT, v5 TEXT
		);
	`).Error; err != nil {
		t.Fatalf("create users/casbin_rule tables: %v", err)
	}

	wrapper, err := vault.NewLocalKeyRingFromString("test-kms-v1:" + hex.EncodeToString([]byte(strings.Repeat("U", 32))))
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	now := time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	activeOwnerUID := "01J00000000000000000OWNER1"
	if _, err := st.Admins().Upsert(ctx, platformadmin.PlatformAdmin{
		ID:            "plat-admin-owner",
		UserID:        activeOwnerUID,
		Email:         "owner-op@hugo.test",
		CanonicalRole: platformadmin.CanonicalPlatformRole,
		RoleLabel:     "Platform Admin",
		Status:        platformadmin.AdminStatusActive,
		CreatedBy:     "seed",
		UpdatedBy:     "seed",
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatalf("seed active owner admin: %v", err)
	}
	// Legacy active row with empty user_id (e.g. imported prior to application-layer
	// Upsert validation) awaiting backfill on UpdateAdmin.
	legacyRow := platformadmin.PlatformAdmin{
		ID:            "plat-admin-legacy-empty-uid",
		UserID:        "",
		Email:         "legacy-alias@hugo.test",
		CanonicalRole: platformadmin.CanonicalPlatformRole,
		RoleLabel:     "Platform Admin",
		Status:        platformadmin.AdminStatusActive,
		CreatedBy:     "seed",
		UpdatedBy:     "seed",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.DB().Create(&legacyRow).Error; err != nil {
		t.Fatalf("seed legacy empty-uid admin: %v", err)
	}

	provSyncer := &provisionalGrantSyncer{
		st:               st,
		resolvedUserID:   activeOwnerUID,
		provisionalEmail: "backfill-rollback@hugo.test",
	}
	svc, err := NewService(Config{
		Store:       st,
		Cipher:      cipher,
		Clock:       clk,
		GrantSyncer: provSyncer,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	note := "attempt backfill note"
	_, err = svc.UpdateAdmin(ctx, UpdateAdminInput{
		Actor:   "operator@hugo.test",
		AdminID: "plat-admin-legacy-empty-uid",
		Note:    &note,
	})
	if !errors.Is(err, ErrAlreadyActive) {
		t.Fatalf("UpdateAdmin(backfill conflict) err = %v, want ErrAlreadyActive", err)
	}

	var rolledBackCount int64
	if err := st.DB().Model(&corestore.User{}).Where("LOWER(email) = ?", "backfill-rollback@hugo.test").Count(&rolledBackCount).Error; err != nil {
		t.Fatalf("count rolled-back user: %v", err)
	}
	if rolledBackCount != 0 {
		t.Fatalf("expected provisional users row rolled back on UpdateAdmin conflict, got %d", rolledBackCount)
	}
	unchanged, err := st.Admins().Get(ctx, "plat-admin-legacy-empty-uid")
	if err != nil {
		t.Fatalf("Get legacy row: %v", err)
	}
	if unchanged.UserID != "" || unchanged.Note != "" {
		t.Fatalf("expected legacy row unchanged after conflict, got user_id=%q note=%q", unchanged.UserID, unchanged.Note)
	}

	audits, err := st.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	foundRefusal := false
	for _, ev := range audits {
		if ev.Action == "platform.admin.update" && ev.ResourceID == "plat-admin-legacy-empty-uid" && ev.Outcome == "deny" && ev.Reason == "already_active" {
			foundRefusal = true
		}
	}
	if !foundRefusal {
		t.Fatalf("expected platform.admin.update deny/already_active audit row, audits=%+v", audits)
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestBugbotR3_EnsurePlatformAdminUserMismatchFailsClosed(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "platform_r3_uid_email_mismatch.db")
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
	if err := st.DB().Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			display_name TEXT,
			auth_type TEXT NOT NULL,
			idp TEXT,
			idp_subject TEXT,
			password_hash TEXT,
			status TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS casbin_rule (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ptype TEXT, v0 TEXT, v1 TEXT, v2 TEXT, v3 TEXT, v4 TEXT, v5 TEXT
		);
	`).Error; err != nil {
		t.Fatalf("create users/casbin_rule tables: %v", err)
	}

	wrapper, err := vault.NewLocalKeyRingFromString("test-kms-v1:" + hex.EncodeToString([]byte(strings.Repeat("M", 32))))
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	now := time.Date(2026, 12, 12, 21, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	syncer := NewStoreGrantSyncer(st, nil, clk)
	svc, err := NewService(Config{
		Store:       st,
		Cipher:      cipher,
		Clock:       clk,
		GrantSyncer: syncer,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	uidA := "01J00000000000000000USERA1"
	uidB := "01J00000000000000000USERB2"
	uidC := "01J00000000000000000USERC3"
	for _, u := range []corestore.User{
		{ID: uidA, Email: "alice-user@hugo.test", AuthType: "oidc", Status: "active", CreatedAt: now},
		{ID: uidB, Email: "bob-user@hugo.test", AuthType: "oidc", Status: "active", CreatedAt: now},
		{ID: uidC, Email: "carol-revoked@hugo.test", AuthType: "oidc", Status: "active", CreatedAt: now},
	} {
		if err := st.DB().Create(&u).Error; err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}
	// Seed a revoked platform admin row for carol-revoked@hugo.test so uidC belongs to a revoked user.
	revokedAt := now.Add(-time.Hour)
	revokedBy := "seed"
	if _, err := st.Admins().Upsert(ctx, platformadmin.PlatformAdmin{
		ID:            "plat-admin-carol-revoked",
		UserID:        uidC,
		Email:         "carol-revoked@hugo.test",
		CanonicalRole: platformadmin.CanonicalPlatformRole,
		RoleLabel:     "revoked",
		Status:        platformadmin.AdminStatusRevoked,
		CreatedBy:     "seed",
		UpdatedBy:     "seed",
		CreatedAt:     now.Add(-2 * time.Hour),
		UpdatedAt:     revokedAt,
		RevokedAt:     &revokedAt,
		RevokedBy:     &revokedBy,
	}); err != nil {
		t.Fatalf("seed revoked carol admin: %v", err)
	}

	assertZeroOperatorGrants := func(t *testing.T, label string) {
		t.Helper()
		var cnt int64
		if err := st.DB().Model(&corestore.CasbinRule{}).Where("ptype = ? AND v1 = ?", "g", "role:operator").Count(&cnt).Error; err != nil {
			t.Fatalf("%s: count casbin grants: %v", label, err)
		}
		if cnt != 0 {
			t.Fatalf("%s: expected 0 role:operator casbin grants, got %d", label, cnt)
		}
	}
	assertUserCount := func(t *testing.T, label string, want int64) {
		t.Helper()
		var cnt int64
		if err := st.DB().Model(&corestore.User{}).Count(&cnt).Error; err != nil {
			t.Fatalf("%s: count users: %v", label, err)
		}
		if cnt != want {
			t.Fatalf("%s: users count = %d, want %d", label, cnt, want)
		}
	}

	// 1a. CreateOrPromoteAdmin: existing email (user A) + user_id naming non-admin user B -> ErrUserIDEmailMismatch.
	if _, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:  "operator@hugo.test",
		Email:  "alice-user@hugo.test",
		UserID: uidB,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("CreateOrPromoteAdmin(email=A, user_id=B) err = %v, want ErrUserIDEmailMismatch", err)
	}

	// 1b. CreateOrPromoteAdmin: existing email (user A) + fresh UUID -> ErrUserIDEmailMismatch.
	if _, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:  "operator@hugo.test",
		Email:  "alice-user@hugo.test",
		UserID: "550e8400-e29b-41d4-a716-446655440000",
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("CreateOrPromoteAdmin(email=A, user_id=fresh-uuid) err = %v, want ErrUserIDEmailMismatch", err)
	}

	// 2a. CreateOrPromoteAdmin: brand-new email + user_id naming existing non-admin user B -> ErrUserIDEmailMismatch.
	if _, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:  "operator@hugo.test",
		Email:  "spoofed-new@hugo.test",
		UserID: uidB,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("CreateOrPromoteAdmin(email=new, user_id=B) err = %v, want ErrUserIDEmailMismatch", err)
	}

	// 2b. CreateOrPromoteAdmin: brand-new email + user_id naming existing revoked user C -> ErrUserIDEmailMismatch.
	if _, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:  "operator@hugo.test",
		Email:  "spoofed-revoked@hugo.test",
		UserID: uidC,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("CreateOrPromoteAdmin(email=new, user_id=revoked-C) err = %v, want ErrUserIDEmailMismatch", err)
	}

	// 2c. CreateOrPromoteAdmin: re-promoting revoked carol-revoked@hugo.test with mismatched user_id=uidB -> ErrUserIDEmailMismatch.
	if _, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:  "operator@hugo.test",
		Email:  "carol-revoked@hugo.test",
		UserID: uidB,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("CreateOrPromoteAdmin(revoked email=C, user_id=B) err = %v, want ErrUserIDEmailMismatch", err)
	}

	assertZeroOperatorGrants(t, "after mismatched CreateOrPromoteAdmin calls")
	assertUserCount(t, "after mismatched CreateOrPromoteAdmin calls", 3)

	// 3. UpdateAdmin: both mismatch directions on revoked-row reactivation (while uidB is non-admin)
	// AND active-row metadata update.
	revokedMismatchRows := []platformadmin.PlatformAdmin{
		{
			ID:            "plat-admin-rev-emailA-uidB",
			UserID:        uidB,
			Email:         "alice-user@hugo.test",
			CanonicalRole: platformadmin.CanonicalPlatformRole,
			RoleLabel:     "revoked",
			Status:        platformadmin.AdminStatusRevoked,
			CreatedBy:     "seed",
			UpdatedBy:     "seed",
			CreatedAt:     now.Add(-time.Hour),
			UpdatedAt:     now.Add(-time.Hour),
			RevokedAt:     &revokedAt,
			RevokedBy:     &revokedBy,
		},
		{
			ID:            "plat-admin-rev-emailA-uuid",
			UserID:        "550e8400-e29b-41d4-a716-446655440000",
			Email:         "alice-user-uuid@hugo.test",
			CanonicalRole: platformadmin.CanonicalPlatformRole,
			RoleLabel:     "revoked",
			Status:        platformadmin.AdminStatusRevoked,
			CreatedBy:     "seed",
			UpdatedBy:     "seed",
			CreatedAt:     now.Add(-time.Hour),
			UpdatedAt:     now.Add(-time.Hour),
			RevokedAt:     &revokedAt,
			RevokedBy:     &revokedBy,
		},
		{
			ID:            "plat-admin-rev-emailNew-uidB",
			UserID:        uidB,
			Email:         "brandnew-revoked@hugo.test",
			CanonicalRole: platformadmin.CanonicalPlatformRole,
			RoleLabel:     "revoked",
			Status:        platformadmin.AdminStatusRevoked,
			CreatedBy:     "seed",
			UpdatedBy:     "seed",
			CreatedAt:     now.Add(-time.Hour),
			UpdatedAt:     now.Add(-time.Hour),
			RevokedAt:     &revokedAt,
			RevokedBy:     &revokedBy,
		},
	}
	// Seed user for alice-user-uuid@hugo.test with a different ULID so fresh UUID mismatches it.
	if err := st.DB().Create(&corestore.User{
		ID:        "01J00000000000000000USERD4",
		Email:     "alice-user-uuid@hugo.test",
		AuthType:  "oidc",
		Status:    "active",
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed user alice-user-uuid: %v", err)
	}
	for _, row := range revokedMismatchRows {
		r := row
		if err := st.DB().Create(&r).Error; err != nil {
			t.Fatalf("seed mismatched row %s: %v", r.ID, err)
		}
	}

	activeStatus := platformadmin.AdminStatusActive
	if _, err := svc.UpdateAdmin(ctx, UpdateAdminInput{
		Actor:   "operator@hugo.test",
		AdminID: "plat-admin-rev-emailA-uidB",
		Status:  &activeStatus,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("UpdateAdmin(reactivate email=A, user_id=B) err = %v, want ErrUserIDEmailMismatch", err)
	}
	if _, err := svc.UpdateAdmin(ctx, UpdateAdminInput{
		Actor:   "operator@hugo.test",
		AdminID: "plat-admin-rev-emailA-uuid",
		Status:  &activeStatus,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("UpdateAdmin(reactivate email=D, user_id=fresh-uuid) err = %v, want ErrUserIDEmailMismatch", err)
	}
	if _, err := svc.UpdateAdmin(ctx, UpdateAdminInput{
		Actor:   "operator@hugo.test",
		AdminID: "plat-admin-rev-emailNew-uidB",
		Status:  &activeStatus,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("UpdateAdmin(reactivate email=new, user_id=B) err = %v, want ErrUserIDEmailMismatch", err)
	}

	// Now seed an already-active row with mismatched user_id=uidB and verify metadata UpdateAdmin fails closed.
	activeMismatched := platformadmin.PlatformAdmin{
		ID:            "plat-admin-act-emailNew-uidB",
		UserID:        uidB,
		Email:         "brandnew-active@hugo.test",
		CanonicalRole: platformadmin.CanonicalPlatformRole,
		RoleLabel:     "Platform Admin",
		Status:        platformadmin.AdminStatusActive,
		CreatedBy:     "seed",
		UpdatedBy:     "seed",
		CreatedAt:     now.Add(-time.Hour),
		UpdatedAt:     now.Add(-time.Hour),
	}
	if err := st.DB().Create(&activeMismatched).Error; err != nil {
		t.Fatalf("seed active mismatched row: %v", err)
	}
	note := "should not apply"
	if _, err := svc.UpdateAdmin(ctx, UpdateAdminInput{
		Actor:   "operator@hugo.test",
		AdminID: "plat-admin-act-emailNew-uidB",
		Note:    &note,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("UpdateAdmin(active note email=new, user_id=B) err = %v, want ErrUserIDEmailMismatch", err)
	}

	// Verify zero users inserted, zero role:operator grants created, and rows remained unchanged.
	assertZeroOperatorGrants(t, "after mismatched UpdateAdmin calls")
	assertUserCount(t, "after mismatched UpdateAdmin calls", 4)
	if got, err := st.Admins().Get(ctx, "plat-admin-rev-emailNew-uidB"); err != nil || got.Status != platformadmin.AdminStatusRevoked {
		t.Fatalf("revoked row mutated unexpectedly: status=%q err=%v", got.Status, err)
	}
	if got, err := st.Admins().Get(ctx, "plat-admin-act-emailNew-uidB"); err != nil || got.Note != "" {
		t.Fatalf("active mismatched row mutated unexpectedly: note=%q err=%v", got.Note, err)
	}

	// Verify refusal audits for all 9 mismatch refusals exist on a valid chain without leaking emails.
	audits, err := st.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	createRefusals, updateRefusals := 0, 0
	for _, ev := range audits {
		if ev.Outcome == "deny" && ev.Reason == "user_id_email_mismatch" {
			if strings.Contains(ev.Actor, "@") || strings.Contains(ev.ResourceID, "@") {
				t.Errorf("refusal audit %s leaked email: actor=%q resource_id=%q", ev.ID, ev.Actor, ev.ResourceID)
			}
			switch ev.Action {
			case "platform.admin.create":
				createRefusals++
			case "platform.admin.update":
				updateRefusals++
			}
		}
	}
	if createRefusals != 5 || updateRefusals != 4 {
		t.Fatalf("refusal audit counts = (create=%d update=%d), want (5, 4)", createRefusals, updateRefusals)
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestBugbotR4_NonULIDUserIDRejectedAndUpdateAdminNeverMintsDifferentID(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "platform_r4_non_ulid.db")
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
	if err := st.DB().Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			display_name TEXT,
			auth_type TEXT NOT NULL,
			idp TEXT,
			idp_subject TEXT,
			password_hash TEXT,
			status TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS casbin_rule (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ptype TEXT, v0 TEXT, v1 TEXT, v2 TEXT, v3 TEXT, v4 TEXT, v5 TEXT
		);
	`).Error; err != nil {
		t.Fatalf("create users/casbin_rule tables: %v", err)
	}

	wrapper, err := vault.NewLocalKeyRingFromString("test-kms-v1:" + hex.EncodeToString([]byte(strings.Repeat("V", 32))))
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	now := time.Date(2026, 12, 12, 21, 30, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	syncer := NewStoreGrantSyncer(st, nil, clk)
	svc, err := NewService(Config{
		Store:       st,
		Cipher:      cipher,
		Clock:       clk,
		GrantSyncer: syncer,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// 1. Non-ULID user_id values on CreateOrPromoteAdmin MUST fail closed with *ValidationError at /user_id
	// and MUST NOT mint any users row, platform_admins row, or casbin_rule grant.
	invalidIDs := []string{
		"not-a-ulid",
		"550e8400-e29b-41d4-a716-446655440000",
		"01J0000000000000000000000I", // disallowed Crockford char 'I'
		"80000000000000000000000000", // overflow first char '8'
		"01j00000000000000000000000", // lowercase
	}
	for i, badID := range invalidIDs {
		var valErr *ValidationError
		_, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
			Actor:  "operator@hugo.test",
			Email:  "invalid-uid-" + string(rune('a'+i)) + "@hugo.test",
			UserID: badID,
		})
		if !errors.As(err, &valErr) || len(valErr.Fields) == 0 || valErr.Fields[0].Pointer != "/user_id" {
			t.Fatalf("CreateOrPromoteAdmin(badID=%q) err = %v, want *ValidationError at /user_id", badID, err)
		}
	}

	var userCnt, adminCnt, grantCnt int64
	_ = st.DB().Model(&corestore.User{}).Count(&userCnt).Error
	_ = st.DB().Model(&platformadmin.PlatformAdmin{}).Count(&adminCnt).Error
	_ = st.DB().Model(&corestore.CasbinRule{}).Count(&grantCnt).Error
	if userCnt != 0 || adminCnt != 0 || grantCnt != 0 {
		t.Fatalf("expected zero rows after invalid user_id creates, got users=%d admins=%d grants=%d", userCnt, adminCnt, grantCnt)
	}

	// 2. Valid 26-char Crockford Base32 ULID succeeds and creates users row with the exact requested ID.
	const validUID = "01J00000000000000000000077"
	created, err := svc.CreateOrPromoteAdmin(ctx, CreateAdminInput{
		Actor:  "operator@hugo.test",
		Email:  "valid-ulid@hugo.test",
		UserID: validUID,
	})
	if err != nil {
		t.Fatalf("CreateOrPromoteAdmin(valid ULID): %v", err)
	}
	if created.Admin.UserID != validUID {
		t.Fatalf("created.Admin.UserID = %q, want %q", created.Admin.UserID, validUID)
	}
	var persistedUser corestore.User
	if err := st.DB().Where("id = ?", validUID).First(&persistedUser).Error; err != nil {
		t.Fatalf("lookup persisted valid ULID user: %v", err)
	}

	// 3. UpdateAdmin on an active row with non-ULID platform_admins.user_id MUST fail closed with
	// *ValidationError at /user_id and MUST NOT mint a mismatched users row under a different ULID!
	legacyNonULID := platformadmin.PlatformAdmin{
		ID:            "plat-admin-legacy-non-ulid",
		UserID:        "legacy-non-ulid-id",
		Email:         "legacy-non-ulid@hugo.test",
		CanonicalRole: platformadmin.CanonicalPlatformRole,
		RoleLabel:     "Platform Admin",
		Status:        platformadmin.AdminStatusActive,
		CreatedBy:     "seed",
		UpdatedBy:     "seed",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.DB().Create(&legacyNonULID).Error; err != nil {
		t.Fatalf("seed legacy non-ULID active admin: %v", err)
	}
	note := "should fail closed"
	var valErr *ValidationError
	if _, err := svc.UpdateAdmin(ctx, UpdateAdminInput{
		Actor:   "operator@hugo.test",
		AdminID: "plat-admin-legacy-non-ulid",
		Note:    &note,
	}); !errors.As(err, &valErr) || len(valErr.Fields) == 0 || valErr.Fields[0].Pointer != "/user_id" {
		t.Fatalf("UpdateAdmin(legacy non-ULID active row) err = %v, want *ValidationError at /user_id", err)
	}
	var legacyUserCnt int64
	if err := st.DB().Model(&corestore.User{}).Where("LOWER(email) = ?", "legacy-non-ulid@hugo.test").Count(&legacyUserCnt).Error; err != nil {
		t.Fatalf("count legacy-non-ulid users: %v", err)
	}
	if legacyUserCnt != 0 {
		t.Fatalf("expected 0 users rows minted for legacy-non-ulid@hugo.test, got %d", legacyUserCnt)
	}
	if got, err := st.Admins().Get(ctx, "plat-admin-legacy-non-ulid"); err != nil || got.Note != "" {
		t.Fatalf("legacy non-ULID row mutated unexpectedly: note=%q err=%v", got.Note, err)
	}

	// 4. Defense-in-depth: if a custom GrantSyncer returns a different resolvedUID than
	// platform_admins.user_id on UpdateAdmin, UpdateAdmin rolls back any provisional users write
	// and fails closed with ErrUserIDEmailMismatch.
	driftSyncer := &provisionalGrantSyncer{
		inner:            syncer,
		st:               st,
		resolvedUserID:   "01J00000000000000000000088",
		provisionalEmail: "drifted-mint@hugo.test",
	}
	svcDrift, err := NewService(Config{
		Store:       st,
		Cipher:      cipher,
		Clock:       clk,
		GrantSyncer: driftSyncer,
	})
	if err != nil {
		t.Fatalf("NewService(drift): %v", err)
	}
	if _, err := svcDrift.UpdateAdmin(ctx, UpdateAdminInput{
		Actor:   "operator@hugo.test",
		AdminID: created.Admin.ID,
		Note:    &note,
	}); !errors.Is(err, ErrUserIDEmailMismatch) {
		t.Fatalf("UpdateAdmin(drifted GrantSyncer resolvedUID) err = %v, want ErrUserIDEmailMismatch", err)
	}
	var driftedCnt int64
	if err := st.DB().Model(&corestore.User{}).Where("LOWER(email) = ?", "drifted-mint@hugo.test").Count(&driftedCnt).Error; err != nil {
		t.Fatalf("count drifted user: %v", err)
	}
	if driftedCnt != 0 {
		t.Fatalf("expected provisional drifted user rolled back, got %d", driftedCnt)
	}

	// 5. Confirm invalid_user_id refusal audits (5 create + 1 update) and drift mismatch audit exist on a valid chain.
	audits, err := st.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	invalidCreate, invalidUpdate, driftMismatch := 0, 0, 0
	for _, ev := range audits {
		if ev.Outcome == "deny" && ev.Reason == "invalid_user_id" {
			switch ev.Action {
			case "platform.admin.create":
				invalidCreate++
			case "platform.admin.update":
				invalidUpdate++
			}
		}
		if ev.Outcome == "deny" && ev.Reason == "user_id_email_mismatch" && ev.Action == "platform.admin.update" {
			driftMismatch++
		}
	}
	if invalidCreate != len(invalidIDs) || invalidUpdate != 1 || driftMismatch != 1 {
		t.Fatalf("refusal audit counts = (invalidCreate=%d invalidUpdate=%d driftMismatch=%d), want (%d, 1, 1)",
			invalidCreate, invalidUpdate, driftMismatch, len(invalidIDs))
	}
	if _, err := st.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}
