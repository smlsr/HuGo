package peer

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestEvaluateAdmission_LazyExpiryConflictRollsBack verifies that expirePendingTx
// fails closed with ports.ErrConflict when another writer already transitioned
// the pending peer_request, leaving the linked approval open and writing no
// spurious peer.request.expire audit row.
func TestEvaluateAdmission_LazyExpiryConflictRollsBack(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "peer_lazy_expiry.db")

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	st, err := New(cs.DB(), DialectSQLite)
	if err != nil {
		t.Fatalf("peer.New: %v", err)
	}

	const (
		acctID     = "01J00000000000000000000A01"
		toBotID    = "01J000000000000000000AT1A5"
		fromBotID  = "01J000000000000000000SC0B1"
		reqID      = "01J000000000000000000PR001"
		approvalID = "01J000000000000000000AP001"
	)
	createdAt := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	expiresAt := createdAt.Add(30 * time.Minute)
	now := expiresAt.Add(5 * time.Minute)

	db := cs.DB()
	if err := db.Exec(`INSERT INTO approvals (id, account_id, run_id, tool_call_id, kind, summary, detail, status, created_at)
	                   VALUES (?, ?, '', ?, 'peer_request', 'Allow ping', '{}', 'open', ?)`,
		approvalID, acctID, reqID, createdAt).Error; err != nil {
		t.Fatalf("insert approval: %v", err)
	}
	// Pre-transition peer_request to 'approved' to simulate a concurrent owner decision.
	if err := db.Exec(`INSERT INTO peer_requests (id, account_id, from_address, from_bot_id, from_account_id, to_address, to_bot_id, channel, preview, status, decision, request_version, approval_id, decided_at, created_at, expires_at)
	                   VALUES (?, ?, '@scout', ?, ?, '@atlas', ?, 'direct_message', 'hi', 'approved', 'allow_once', 1, ?, ?, ?, ?)`,
		reqID, acctID, fromBotID, acctID, toBotID, approvalID, now, createdAt, expiresAt).Error; err != nil {
		t.Fatalf("insert peer_request: %v", err)
	}

	staleRow := PeerRequestRow{
		ID:         reqID,
		AccountID:  acctID,
		ToBotID:    toBotID,
		ApprovalID: approvalID,
		Status:     "pending",
		ExpiresAt:  expiresAt,
	}

	err = st.withTenantTx(ctx, acctID, func(tx *gorm.DB) error {
		return expirePendingTx(tx, acctID, toBotID, staleRow, now)
	})
	if !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("expirePendingTx on concurrently decided row = %v, want ports.ErrConflict", err)
	}

	var approvalStatus string
	if err := db.Table("approvals").Select("status").Where("id = ?", approvalID).Take(&approvalStatus).Error; err != nil {
		t.Fatalf("query approval status: %v", err)
	}
	if approvalStatus != "open" {
		t.Fatalf("approval status = %q, want unchanged 'open'", approvalStatus)
	}

	var expireAuditCount int64
	if err := db.Table("audit_events").Where("account_id = ? AND action = 'peer.request.expire'", acctID).Count(&expireAuditCount).Error; err != nil {
		t.Fatalf("count expire audits: %v", err)
	}
	if expireAuditCount != 0 {
		t.Fatalf("peer.request.expire audit count = %d, want 0", expireAuditCount)
	}
}
