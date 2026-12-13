package platformadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func openTestSQLiteStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "platform_admin_test.db")
	st, err := Open(ctx, DialectSQLite, dbPath)
	if err != nil {
		t.Fatalf("Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sqlDB, err := st.DB().DB()
	if err != nil {
		t.Fatalf("st.DB().DB(): %v", err)
	}
	if err := ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("ApplySQLiteSchema: %v", err)
	}
	return st
}

func TestStore_SQLiteSchemaConstraintsAndImmutability(t *testing.T) {
	ctx := context.Background()
	st := openTestSQLiteStore(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	// 1. Platform admins CRUD + active count.
	a1 := PlatformAdmin{
		ID:            "plat-admin-1",
		UserID:        "7NK72YPNBKGVYH14XZYFNHH5J0",
		Email:         "operator@hugo.test",
		CanonicalRole: CanonicalPlatformRole,
		RoleLabel:     "Platform Admin",
		Status:        AdminStatusActive,
		CreatedBy:     "seed",
		UpdatedBy:     "seed",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := st.Admins().Upsert(ctx, a1); err != nil {
		t.Fatalf("Admins().Upsert: %v", err)
	}
	gotA1, err := st.Admins().GetByEmail(ctx, "OPERATOR@HUGO.TEST")
	if err != nil {
		t.Fatalf("Admins().GetByEmail: %v", err)
	}
	if gotA1.ID != a1.ID || gotA1.CanonicalRole != CanonicalPlatformRole {
		t.Fatalf("got admin = %+v, want ID=%s role=operator", gotA1, a1.ID)
	}
	cnt, err := st.Admins().CountActive(ctx)
	if err != nil || cnt != 1 {
		t.Fatalf("CountActive = (%d, %v), want (1, nil)", cnt, err)
	}

	// Canonical role CHECK constraint must reject non-operator roles at DB level.
	if err := st.DB().Exec(
		`INSERT INTO platform_admins (id, user_id, email, canonical_role, role_label, status, created_by, updated_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"plat-admin-bad", "u-bad", "bad@hugo.test", "owner", "Owner", "active", "seed", "seed", now, now,
	).Error; err == nil {
		t.Fatal("expected CHECK constraint failure for canonical_role != 'operator'")
	}

	// 2. Maintenance state default upsert & read.
	m := PlatformMaintenance{
		ID:              DefaultMaintenanceID,
		MaintenanceMode: true,
		DrainState:      DrainStateDraining,
		CacheState:      CacheStateReconciling,
		FleetVersion:    "0.1.0.0.dev",
		FleetHealth:     FleetHealthMaintenance,
		Reason:          "upgrade window",
		UpdatedBy:       "operator@hugo.test",
		UpdatedAt:       now,
		Version:         2,
	}
	if _, err := st.Maintenance().Upsert(ctx, m); err != nil {
		t.Fatalf("Maintenance().Upsert: %v", err)
	}
	gotM, err := st.Maintenance().GetDefault(ctx)
	if err != nil {
		t.Fatalf("Maintenance().GetDefault: %v", err)
	}
	if !gotM.MaintenanceMode || gotM.DrainState != DrainStateDraining || gotM.Version != 2 {
		t.Fatalf("got maintenance = %+v", gotM)
	}

	// 3. Platform secrets: plane CHECK + json/slog redaction.
	sec := PlatformSecret{
		ID:            "plat-sec-1",
		Name:          "bifrost/openai/api_key",
		Plane:         PlanePlatformManaged,
		Provider:      "openai",
		Service:       "bifrost",
		SecretRef:     "gsm://hugo-517401/openai",
		Fingerprint:   "sha256:abcdef0123456789",
		ActiveVersion: 1,
		Status:        SecretStatusActive,
		Health:        SecretHealthOK,
		Ciphertext:    []byte("SUPER_SECRET_CIPHERTEXT_BYTES"),
		DEKWrapped:    []byte("SUPER_SECRET_DEK_BYTES"),
		KMSKeyVersion: "local-dev-v1",
		CreatedBy:     "operator@hugo.test",
		UpdatedBy:     "operator@hugo.test",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := st.Secrets().Upsert(ctx, sec); err != nil {
		t.Fatalf("Secrets().Upsert: %v", err)
	}
	rawJSON, err := json.Marshal(sec)
	if err != nil {
		t.Fatalf("json.Marshal(PlatformSecret): %v", err)
	}
	if strings.Contains(string(rawJSON), "SUPER_SECRET_CIPHERTEXT_BYTES") || strings.Contains(string(rawJSON), "SUPER_SECRET_DEK_BYTES") {
		t.Fatalf("json.Marshal leaked ciphertext/DEK: %s", string(rawJSON))
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("secret-check", "secret", sec)
	if strings.Contains(logBuf.String(), "SUPER_SECRET_CIPHERTEXT_BYTES") || strings.Contains(logBuf.String(), "SUPER_SECRET_DEK_BYTES") {
		t.Fatalf("slog.LogValuer leaked ciphertext/DEK: %s", logBuf.String())
	}

	// Plane CHECK constraint must reject tenant_byok at DB level.
	if err := st.DB().Exec(
		`INSERT INTO platform_secrets (id, name, plane, provider, service, fingerprint, active_version, status, health, created_by, updated_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"plat-sec-bad", "tenant/byok/leak", "tenant_byok", "openai", "bifrost", "sha256:bad", 1, "active", "ok", "seed", "seed", now, now,
	).Error; err == nil {
		t.Fatal("expected CHECK constraint failure for plane != 'platform_managed'")
	}

	// 4. Config revisions.
	rev1, err := st.ConfigRevisions().AppendNext(ctx, PlatformConfigRevision{
		Component:  ConfigComponentMaintenance,
		Digest:     "sha256:1234",
		StorageRef: "platform_maintenance/default@v1",
		Status:     "active",
		Metadata:   JSONMap{"drain_state": "draining"},
		CreatedBy:  "operator@hugo.test",
		CreatedAt:  now,
	})
	if err != nil || rev1.Revision != 1 {
		t.Fatalf("AppendNext #1 = (%+v, %v), want revision=1", rev1, err)
	}
	rev2, err := st.ConfigRevisions().AppendNext(ctx, PlatformConfigRevision{
		Component:  ConfigComponentMaintenance,
		Digest:     "sha256:5678",
		StorageRef: "platform_maintenance/default@v2",
		Status:     "active",
		Metadata:   JSONMap{"drain_state": "drained"},
		CreatedBy:  "operator@hugo.test",
		CreatedAt:  now.Add(time.Second),
	})
	if err != nil || rev2.Revision != 2 {
		t.Fatalf("AppendNext #2 = (%+v, %v), want revision=2", rev2, err)
	}

	// 5. Immutable audit hash chain + BEFORE UPDATE trigger enforcement.
	ev1, err := st.Audit().Append(ctx, PlatformAdminAudit{
		At:           now,
		Actor:        "operator@hugo.test",
		Action:       "platform_maintenance.update",
		ResourceType: "platform_maintenance",
		ResourceID:   DefaultMaintenanceID,
		Outcome:      "allow",
		Reason:       "upgrade window",
		Metadata:     JSONMap{"version": 2},
	})
	if err != nil {
		t.Fatalf("Audit().Append #1: %v", err)
	}
	ev2, err := st.Audit().Append(ctx, PlatformAdminAudit{
		At:           now.Add(time.Second),
		Actor:        "operator@hugo.test",
		Action:       "platform_admin.remove",
		ResourceType: "platform_admin",
		ResourceID:   "plat-admin-1",
		Outcome:      "deny",
		Reason:       "last_active_platform_admin",
		Metadata:     JSONMap{"active_count": 1},
	})
	if err != nil {
		t.Fatalf("Audit().Append #2: %v", err)
	}
	if ev1.HashPrev != AuditGenesisHash {
		t.Errorf("ev1.HashPrev = %q, want genesis zeros", ev1.HashPrev)
	}
	if ev2.HashPrev != ev1.Hash {
		t.Errorf("ev2.HashPrev = %q, want ev1.Hash %q", ev2.HashPrev, ev1.Hash)
	}
	verified, err := st.Audit().VerifyChain(ctx)
	if err != nil || verified != 2 {
		t.Fatalf("VerifyChain = (%d, %v), want (2, nil)", verified, err)
	}

	// SQLite BEFORE UPDATE trigger must block mutating any audit row.
	if err := st.DB().Exec(`UPDATE platform_admin_audit SET reason = 'tampered' WHERE id = ?`, ev1.ID).Error; err == nil {
		t.Fatal("expected BEFORE UPDATE trigger to reject mutation of platform_admin_audit")
	} else if !strings.Contains(err.Error(), "immutable") {
		t.Errorf("trigger error = %q, want mention of immutable", err.Error())
	}

	// Missing records map cleanly to ports.ErrNotFound.
	if _, err := st.Admins().Get(ctx, "does-not-exist"); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("Get missing admin err = %v, want ports.ErrNotFound", err)
	}
	if _, err := st.Secrets().Get(ctx, "does-not-exist"); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("Get missing secret err = %v, want ports.ErrNotFound", err)
	}
}

func TestStore_AuditVerifyChainDetectsTampering(t *testing.T) {
	ctx := context.Background()
	st := openTestSQLiteStore(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	if _, err := st.Audit().Append(ctx, PlatformAdminAudit{
		At:           now,
		Actor:        "operator@hugo.test",
		Action:       "platform_secret.create",
		ResourceType: "platform_secret",
		ResourceID:   "plat-sec-1",
		Outcome:      "allow",
	}); err != nil {
		t.Fatalf("Append #1: %v", err)
	}
	forged := PlatformAdminAudit{
		ID:           NewULID(nil),
		At:           now.Add(time.Second),
		Actor:        "operator@hugo.test",
		Action:       "platform_secret.rotate",
		ResourceType: "platform_secret",
		ResourceID:   "plat-sec-1",
		Outcome:      "allow",
		HashPrev:     strings.Repeat("f", 64),
		Hash:         strings.Repeat("a", 64),
	}
	if err := st.DB().Create(&forged).Error; err != nil {
		t.Fatalf("insert forged row: %v", err)
	}
	if _, err := st.Audit().VerifyChain(ctx); !errors.Is(err, ErrAuditChainBroken) {
		t.Fatalf("VerifyChain = %v, want ErrAuditChainBroken", err)
	}
}

func TestBugbot2_AuditAppendMonotonicUnderClockSkewAndExplicitID(t *testing.T) {
	ctx := context.Background()
	st := openTestSQLiteStore(t)

	// Start with an audit row stamped far in the future to simulate another
	// replica with forward clock skew or a process restart after backward clock step.
	tFuture := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	ev1, err := st.Audit().Append(ctx, PlatformAdminAudit{
		At:           tFuture,
		Actor:        "operator@hugo.test",
		Action:       "platform.maintenance.update",
		ResourceType: "platform_maintenance",
		ResourceID:   "default",
		Outcome:      "allow",
		Reason:       "future clock replica",
	})
	if err != nil {
		t.Fatalf("Append(future): %v", err)
	}

	// Simulate an auto-generated append with a timestamp 5 years in the past
	// AND reset process-local ULID state to mimic another replica / process restart.
	ulidMu.Lock()
	ulidLastMS = 0
	ulidMu.Unlock()

	tPast := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	ev2, err := st.Audit().Append(ctx, PlatformAdminAudit{
		At:           tPast,
		Actor:        "operator@hugo.test",
		Action:       "platform.maintenance.update",
		ResourceType: "platform_maintenance",
		ResourceID:   "default",
		Outcome:      "allow",
		Reason:       "skewed clock replica",
	})
	if err != nil {
		t.Fatalf("Append(skewed clock): %v", err)
	}
	if ev2.ID <= ev1.ID {
		t.Fatalf("expected strictly monotonic audit ID under backward clock skew: ev2.ID=%q <= ev1.ID=%q", ev2.ID, ev1.ID)
	}
	if ev2.HashPrev != ev1.Hash {
		t.Fatalf("ev2.HashPrev = %q, want %q", ev2.HashPrev, ev1.Hash)
	}

	// Caller-supplied explicit ID <= prev.ID must be rejected cleanly with ErrInvalidInput.
	if _, err := st.Audit().Append(ctx, PlatformAdminAudit{
		ID:           "00000000000000000000000001",
		At:           tFuture.Add(time.Second),
		Actor:        "operator@hugo.test",
		Action:       "platform.maintenance.update",
		ResourceType: "platform_maintenance",
		ResourceID:   "default",
		Outcome:      "allow",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Append(explicit non-monotonic ID) err = %v, want ports.ErrInvalidInput", err)
	}

	// Equal explicit ID == prev.ID must also be rejected.
	if _, err := st.Audit().Append(ctx, PlatformAdminAudit{
		ID:           ev2.ID,
		At:           tFuture.Add(2 * time.Second),
		Actor:        "operator@hugo.test",
		Action:       "platform.maintenance.update",
		ResourceType: "platform_maintenance",
		ResourceID:   "default",
		Outcome:      "allow",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("Append(explicit equal ID) err = %v, want ports.ErrInvalidInput", err)
	}

	// Subsequent append still links cleanly and VerifyChain succeeds over all rows.
	ev3, err := st.Audit().Append(ctx, PlatformAdminAudit{
		At:           tPast.Add(-time.Hour),
		Actor:        "operator@hugo.test",
		Action:       "platform.secret.rotate",
		ResourceType: "platform_secret",
		ResourceID:   "plat-sec-1",
		Outcome:      "allow",
	})
	if err != nil {
		t.Fatalf("Append(#3): %v", err)
	}
	if ev3.ID <= ev2.ID {
		t.Fatalf("ev3.ID=%q <= ev2.ID=%q", ev3.ID, ev2.ID)
	}
	verified, err := st.Audit().VerifyChain(ctx)
	if err != nil || verified != 3 {
		t.Fatalf("VerifyChain = (%d, %v), want (3, nil)", verified, err)
	}
}
