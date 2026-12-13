package tokenpolicy

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func openTestStore(t *testing.T, now time.Time) *Store {
	t.Helper()
	db, err := gorm.Open(corestore.NewSQLiteDialector("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{
		Logger: logger.Discard,
	})
	if err != nil {
		t.Fatalf("open sqlite gorm: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	st, err := OpenGORM(context.Background(), db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("OpenGORM: %v", err)
	}
	return st
}

func TestMigrateSQLiteIdempotent(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	st := openTestStore(t, now)
	if err := MigrateSQLite(context.Background(), st.DB()); err != nil {
		t.Fatalf("second MigrateSQLite failed: %v", err)
	}
}

func TestPlatformAndTenantPolicyCRUD(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	st := openTestStore(t, now)
	ctx := context.Background()

	savedPlat, err := st.Platform.Upsert(ctx, PlatformTokenPolicy{
		TokenClass:            ClassCompanionDaemon,
		MinAccessTTLSec:       300,
		MaxAccessTTLSec:       86400,
		DefaultAccessTTLSec:   3600,
		MinMaxLifetimeSec:     300,
		MaxMaxLifetimeSec:     7776000,
		DefaultMaxLifetimeSec: 2592000,
		MinIdleExpirySec:      60,
		MaxIdleExpirySec:      2592000,
		DefaultIdleExpirySec:  604800,
		ReauthGraceSec:        300,
		UpdatedBy:             "operator:1",
	})
	if err != nil {
		t.Fatalf("platform upsert: %v", err)
	}
	if savedPlat.TokenClass != ClassCompanionDaemon {
		t.Fatalf("unexpected token_class: %q", savedPlat.TokenClass)
	}

	gotPlat, err := st.Platform.Get(ctx, ClassCompanionDaemon)
	if err != nil {
		t.Fatalf("platform get: %v", err)
	}
	if gotPlat.MaxMaxLifetimeSec != 7776000 {
		t.Fatalf("expected ceiling 7776000, got %d", gotPlat.MaxMaxLifetimeSec)
	}

	acctA := "01J00000000000000000000010"
	acctB := "01J00000000000000000000020"
	p1, err := st.Tenant.Upsert(ctx, TokenPolicy{
		AccountID:      acctA,
		TokenClass:     ClassCompanionDaemon,
		AccessTTLSec:   1800,
		MaxLifetimeSec: 1209600,
		IdleExpirySec:  259200,
		ReauthGraceSec: 600,
	})
	if err != nil {
		t.Fatalf("tenant upsert 1: %v", err)
	}
	if p1.Version != 1 {
		t.Fatalf("expected version 1, got %d", p1.Version)
	}

	p2, err := st.Tenant.Upsert(ctx, TokenPolicy{
		AccountID:      acctA,
		TokenClass:     ClassCompanionDaemon,
		AccessTTLSec:   900,
		MaxLifetimeSec: 864000,
		IdleExpirySec:  86400,
		ReauthGraceSec: 300,
	})
	if err != nil {
		t.Fatalf("tenant upsert 2: %v", err)
	}
	if p2.Version != 2 || p2.ID != p1.ID {
		t.Fatalf("expected version 2 with same ID %s, got v=%d id=%s", p1.ID, p2.Version, p2.ID)
	}

	// Tenant B must not see Tenant A's policy.
	if _, err := st.Tenant.Get(ctx, acctB, ClassCompanionDaemon); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for tenant B, got %v", err)
	}
}

func TestReauthAtomicSingleUseConsumptionRace(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	st := openTestStore(t, now)
	ctx := context.Background()

	acctA := "01J00000000000000000000010"
	acctB := "01J00000000000000000000020"
	userA := "01J00000000000000000000001"
	secret := "rps_super_secret_token_value"
	hash := HashSecret(secret)
	runID := "01J00000000000000000000601"

	created, err := st.Reauth.Create(ctx, ReauthRequest{
		AccountID:     acctA,
		UserID:        userA,
		TokenClass:    ClassCompanionDaemon,
		RunID:         &runID,
		ChallengeHash: hash,
		Reason:        "token_expired",
		ExpiresAt:     now.Add(15 * time.Minute),
	})
	if err != nil {
		t.Fatalf("create reauth: %v", err)
	}

	// Cross-tenant approve must fail with ErrCrossTenant.
	if _, err := st.Reauth.Decide(ctx, acctB, userA, created.ID, ReauthStatusApproved, userA, now.Add(time.Minute)); !errors.Is(err, ErrCrossTenant) {
		t.Fatalf("expected ErrCrossTenant on cross-tenant approve, got %v", err)
	}

	// Wrong poll secret returns ErrInvalidCredentials.
	if _, err := st.Reauth.PollAndConsume(ctx, created.ID, HashSecret("wrong"), now.Add(time.Minute)); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for wrong secret, got %v", err)
	}

	// Pending poll returns pending, Consumed=false.
	pending, err := st.Reauth.PollAndConsume(ctx, created.ID, hash, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("poll pending: %v", err)
	}
	if pending.Consumed || pending.Request.Status != ReauthStatusPending {
		t.Fatalf("expected pending non-consumed, got %+v", pending)
	}

	// Owner approves.
	approved, err := st.Reauth.Decide(ctx, acctA, userA, created.ID, ReauthStatusApproved, userA, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if approved.Status != ReauthStatusApproved {
		t.Fatalf("expected approved status, got %q", approved.Status)
	}

	// Concurrent poll race: exactly 1 caller wins consumption, all others get ErrInvalidCredentials.
	const workers = 12
	var wins atomic.Int32
	var denied atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out, pollErr := st.Reauth.PollAndConsume(ctx, created.ID, hash, now.Add(3*time.Minute))
			if pollErr == nil && out.Consumed {
				wins.Add(1)
				return
			}
			if errors.Is(pollErr, ErrInvalidCredentials) {
				denied.Add(1)
				return
			}
			t.Errorf("unexpected concurrent poll outcome: out=%+v err=%v", out, pollErr)
		}()
	}
	close(start)
	wg.Wait()

	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 winning consumption, got %d", wins.Load())
	}
	if denied.Load() != workers-1 {
		t.Fatalf("expected %d replay refusals, got %d", workers-1, denied.Load())
	}

	// Subsequent replay must return ErrInvalidCredentials.
	if _, err := st.Reauth.PollAndConsume(ctx, created.ID, hash, now.Add(4*time.Minute)); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials on replay, got %v", err)
	}
}

func TestReauthRunIDLongAndTrimmed(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	st := openTestStore(t, now)
	ctx := context.Background()

	acctID := "01J0000000000000000000ACME"
	userID := "01J00000000000000000ACME01"
	longRunID := "run-0123456789abcdefghijklmnopqrstuvwxyz-0123456789abcdefghijklm" // 64 chars
	if len(longRunID) != 64 {
		t.Fatalf("test setup error: want 64-char run_id, got %d", len(longRunID))
	}
	longActor := "key:01J00000000000000000000099" // 30 chars (> char(26))

	// Round-trip 64-char run_id and 30-char approved_by without truncation.
	created, err := st.Reauth.Create(ctx, ReauthRequest{
		AccountID:     acctID,
		UserID:        userID,
		TokenClass:    ClassSubagentWorker,
		RunID:         &longRunID,
		ChallengeHash: HashSecret("rps_long_run_test"),
		Reason:        "token_expired",
		ExpiresAt:     now.Add(15 * time.Minute),
	})
	if err != nil {
		t.Fatalf("create reauth with 64-char run_id: %v", err)
	}
	if _, err := st.Reauth.Decide(ctx, acctID, userID, created.ID, ReauthStatusApproved, longActor, now.Add(time.Minute)); err != nil {
		t.Fatalf("decide with 30-char approved_by: %v", err)
	}
	loaded, err := st.Reauth.GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if loaded.RunID == nil || *loaded.RunID != longRunID {
		t.Fatalf("run_id = %v, want %q", loaded.RunID, longRunID)
	}
	if loaded.ApprovedBy == nil || *loaded.ApprovedBy != longActor {
		t.Fatalf("approved_by = %v, want %q", loaded.ApprovedBy, longActor)
	}

	// Simulate PostgreSQL char(26) right-padding in storage and confirm AfterFind trims it.
	paddedID := "01J00000000000000000000999"
	if err := st.DB().Exec(
		`INSERT INTO reauth_requests (id, account_id, user_id, token_class, device_id, run_id, challenge_hash, reason, status, approved_by, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		paddedID, acctID+"   ", userID+"  ", ClassCompanionDaemon, "01J00000000000000000000105   ", "  "+longRunID+"  ",
		HashSecret("rps_pad"), "token_expired", ReauthStatusPending, " "+longActor+" ", now.Add(10*time.Minute), now,
	).Error; err != nil {
		t.Fatalf("insert padded reauth_requests row: %v", err)
	}
	trimmed, err := st.Reauth.GetByID(ctx, paddedID)
	if err != nil {
		t.Fatalf("GetByID padded: %v", err)
	}
	if trimmed.AccountID != acctID || trimmed.UserID != userID {
		t.Fatalf("expected trimmed account/user IDs, got acct=%q user=%q", trimmed.AccountID, trimmed.UserID)
	}
	if trimmed.DeviceID == nil || *trimmed.DeviceID != "01J00000000000000000000105" {
		t.Fatalf("expected trimmed device_id, got %v", trimmed.DeviceID)
	}
	if trimmed.RunID == nil || *trimmed.RunID != longRunID {
		t.Fatalf("expected trimmed run_id, got %v", trimmed.RunID)
	}
	if trimmed.ApprovedBy == nil || *trimmed.ApprovedBy != longActor {
		t.Fatalf("expected trimmed approved_by, got %v", trimmed.ApprovedBy)
	}

	// TokenPolicy updated_by supports 30-char principals and trims whitespace on load.
	tp, err := st.Tenant.Upsert(ctx, TokenPolicy{
		AccountID:      acctID,
		TokenClass:     ClassWebSession,
		AccessTTLSec:   900,
		MaxLifetimeSec: 86400,
		IdleExpirySec:  3600,
		ReauthGraceSec: 300,
		UpdatedBy:      &longActor,
	})
	if err != nil {
		t.Fatalf("upsert token_policy with 30-char updated_by: %v", err)
	}
	loadedTP, err := st.Tenant.Get(ctx, acctID, ClassWebSession)
	if err != nil {
		t.Fatalf("get token_policy: %v", err)
	}
	if loadedTP.ID != tp.ID || loadedTP.UpdatedBy == nil || *loadedTP.UpdatedBy != longActor {
		t.Fatalf("unexpected loaded token_policy: %+v", loadedTP)
	}
}
