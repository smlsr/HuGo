package loopback

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func openTestSQLiteStore(t *testing.T, clk ports.Clock, logBuf *bytes.Buffer) *Store {
	t.Helper()
	db, err := gorm.Open(corestore.NewSQLiteDialector(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite gorm: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("underlying sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	var l *slog.Logger
	if logBuf != nil {
		l = slog.New(slog.NewJSONHandler(logBuf, nil))
	}
	st, err := NewStore(db, corestore.DialectSQLite, WithClock(clk), WithLogger(l))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := st.MigrateSQLite(context.Background()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	// Idempotent second run must succeed cleanly.
	if err := st.MigrateSQLite(context.Background()); err != nil {
		t.Fatalf("MigrateSQLite (2nd run): %v", err)
	}
	return st
}

func TestStoreLifecycleAndAtomicConsume(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	var logBuf bytes.Buffer
	st := openTestSQLiteStore(t, clk, &logBuf)

	cbURL := "http://127.0.0.1:49215/auth/callback"
	port := 49215
	id := corestore.NewULID()

	handoff := AppAuthHandoff{
		ID:                  id,
		ClientKind:          "desktop",
		CallbackMode:        "loopback_post",
		CallbackURL:         &cbURL,
		LoopbackPort:        &port,
		CodeChallenge:       "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM",
		CodeChallengeMethod: "S256",
		State:               "st_secret_state_value_123456",
		HandoffKeyHash:      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		TokenClass:          "interactive_app",
		Status:              StatusPending,
		ExpiresAt:           now.Add(10 * time.Minute),
		CreatedAt:           now,
	}

	if err := st.Create(ctx, handoff); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := st.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != id || got.Status != StatusPending {
		t.Fatalf("unexpected handoff after Create: %+v", got)
	}

	// Complete once -> succeeds.
	completed, err := st.Complete(ctx, CompleteParams{
		ID:               id,
		AccountID:        "01J00000000000000000000010",
		UserID:           "01J00000000000000000000001",
		ExchangeCodeHash: "ex_hash_secret_1",
		ManualCodeHash:   "man_hash_secret_1",
		CompletedAt:      now.Add(10 * time.Second),
		CodeExpiresAt:    now.Add(130 * time.Second),
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if completed.Status != StatusCompleted || completed.AccountID == nil || *completed.AccountID != "01J00000000000000000000010" {
		t.Fatalf("unexpected completed row: %+v", completed)
	}

	// Second Complete -> conflict.
	if _, err := st.Complete(ctx, CompleteParams{
		ID:               id,
		AccountID:        "01J00000000000000000000010",
		UserID:           "01J00000000000000000000001",
		ExchangeCodeHash: "ex_hash_secret_2",
		ManualCodeHash:   "man_hash_secret_2",
		CompletedAt:      now.Add(11 * time.Second),
		CodeExpiresAt:    now.Add(131 * time.Second),
	}); !errors.Is(err, ErrHandoffConflict) {
		t.Fatalf("second Complete err = %v, want ErrHandoffConflict", err)
	}

	// Failed verify does NOT consume the row.
	if _, err := st.ConsumeAtomic(ctx, id, now.Add(20*time.Second), func(AppAuthHandoff) bool {
		return false
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("failed verify err = %v, want ErrInvalidCredentials", err)
	}

	// Concurrent atomic consume: strictly 1 winner out of 12 goroutines.
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, cErr := st.ConsumeAtomic(ctx, id, now.Add(25*time.Second), func(h AppAuthHandoff) bool {
				return h.ExchangeCodeHash != nil && *h.ExchangeCodeHash == "ex_hash_secret_1"
			})
			if cErr == nil {
				wins.Add(1)
			} else if !errors.Is(cErr, ErrInvalidCredentials) {
				t.Errorf("unexpected concurrent consume err: %v", cErr)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("concurrent ConsumeAtomic wins = %d, want 1", wins.Load())
	}

	// Replay after consumption -> ErrInvalidCredentials.
	if _, err := st.ConsumeAtomic(ctx, id, now.Add(30*time.Second), func(AppAuthHandoff) bool {
		return true
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("replay err = %v, want ErrInvalidCredentials", err)
	}

	// Verify LogValuer redaction and zero secrets in store logs.
	var redBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&redBuf, nil)).Info("check", slog.Any("handoff", completed))
	combined := logBuf.String() + redBuf.String()
	for _, secret := range []string{"st_secret_state_value_123456", "ex_hash_secret_1", "man_hash_secret_1", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("secret %q leaked into logs: %s", secret, combined)
		}
	}
}

func TestStoreExpiredAndNotFound(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	st := openTestSQLiteStore(t, clk, nil)

	if _, err := st.Get(ctx, "01J00000000000000000099999"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get missing err = %v, want ErrNotFound", err)
	}

	id := corestore.NewULID()
	if err := st.Create(ctx, AppAuthHandoff{
		ID:                  id,
		ClientKind:          "cli",
		CallbackMode:        "manual_code",
		CodeChallenge:       "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM",
		CodeChallengeMethod: "S256",
		State:               "st_expired_test_123456",
		HandoffKeyHash:      "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		ExpiresAt:           now.Add(1 * time.Minute),
		CreatedAt:           now,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := st.Complete(ctx, CompleteParams{
		ID:               id,
		AccountID:        "01J00000000000000000000010",
		UserID:           "01J00000000000000000000001",
		ExchangeCodeHash: "ex_hash_exp",
		ManualCodeHash:   "man_hash_exp",
		CompletedAt:      now.Add(2 * time.Minute),
		CodeExpiresAt:    now.Add(4 * time.Minute),
	}); !errors.Is(err, ErrHandoffExpired) {
		t.Fatalf("Complete expired err = %v, want ErrHandoffExpired", err)
	}

	pruned, err := st.PruneExpired(ctx, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("PruneExpired: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("PruneExpired = %d, want 1", pruned)
	}
}
