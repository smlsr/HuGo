package runs

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

// TestCR049_CloudExecutor_IsAccountBlockedFailClosed verifies that
// `CloudExecutor.isAccountBlocked` distinguishes active vs blocked accounts
// and returns a non-nil error (failing closed) when the account row is missing
// or the database query fails.
func TestCR049_CloudExecutor_IsAccountBlockedFailClosed(t *testing.T) {
	ctx := context.Background()
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "runs_blocked.db"),
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	const activeAcctID = "01J00000000000000000ACT001"
	const blockedAcctID = "01J00000000000000000BLK001"
	const missingAcctID = "01J00000000000000000MIS001"
	if err := cs.DB().Exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES
		(?, 'Active', 'active', 'pro', 'org', ?),
		(?, 'Blocked', 'blocked', 'blocked', 'personal', ?)`,
		activeAcctID, now, blockedAcctID, now).Error; err != nil {
		t.Fatalf("insert accounts: %v", err)
	}

	exec := &CloudExecutor{db: cs.DB(), dialect: "sqlite"}

	blocked, err := exec.isAccountBlocked(ctx, activeAcctID)
	if err != nil || blocked {
		t.Fatalf("active account: got (%v, %v) want (false, nil)", blocked, err)
	}

	blocked, err = exec.isAccountBlocked(ctx, blockedAcctID)
	if err != nil || !blocked {
		t.Fatalf("blocked account: got (%v, %v) want (true, nil)", blocked, err)
	}

	// Missing account row fails closed with error.
	if _, err := exec.isAccountBlocked(ctx, missingAcctID); err == nil {
		t.Fatalf("missing account row: expected error (fail-closed), got nil")
	}

	// Closed DB fails closed with error rather than returning (false, nil).
	_ = cs.Close()
	if _, err := exec.isAccountBlocked(ctx, blockedAcctID); err == nil {
		t.Fatalf("closed DB lookup: expected error (fail-closed), got nil")
	}
}
