package peer

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// OptionalStringPtr returns nil when trimmed s is empty, otherwise a pointer to trimmed s.
func OptionalStringPtr(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// AppendAuditEventTx writes ev into `audit_events` inside tx using the canonical
// linear SHA-256 hash chain protocol of internal/store/approvals.AuditChain so
// AuditChain.Verify succeeds across all accounts. It fails closed and returns
// every database or validation error without swallowing missing-table errors.
func AppendAuditEventTx(tx *gorm.DB, ev approvals.AuditEvent) (approvals.AuditEvent, error) {
	if tx == nil {
		return approvals.AuditEvent{}, errors.New("audit: transaction is required")
	}
	acct := strings.TrimSpace(ev.AccountID)
	if acct == "" {
		return approvals.AuditEvent{}, ports.ErrMissingAccount
	}
	actor := strings.TrimSpace(ev.Actor)
	action := strings.TrimSpace(ev.Action)
	outcome := strings.TrimSpace(ev.Outcome)
	if actor == "" || action == "" || outcome == "" {
		return approvals.AuditEvent{}, fmt.Errorf("%w: audit event requires actor, action, and outcome", ports.ErrInvalidInput)
	}

	if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+acct).Error; err != nil {
			return approvals.AuditEvent{}, fmt.Errorf("audit: lock chain: %w", err)
		}
	}

	var tip struct {
		ID   string `gorm:"column:id"`
		Hash string `gorm:"column:hash"`
	}
	prevID := ""
	hashPrev := approvals.GenesisHash
	tipErr := tx.Table("audit_events").
		Select("id, hash").
		Where("account_id = ?", acct).
		Order("id DESC").
		Limit(1).
		Take(&tip).Error
	switch {
	case errors.Is(tipErr, gorm.ErrRecordNotFound):
		// Genesis row for this account.
	case tipErr != nil:
		return approvals.AuditEvent{}, fmt.Errorf("audit: read chain tip: %w", tipErr)
	default:
		prevID = strings.TrimRight(tip.ID, " ")
		hashPrev = tip.Hash
	}

	at := ev.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	at = at.UTC().Truncate(time.Microsecond)

	id, err := approvals.NextMonotonicULID(at, prevID)
	if err != nil {
		return approvals.AuditEvent{}, fmt.Errorf("audit: next monotonic ulid: %w", err)
	}

	row := approvals.AuditEvent{
		ID:        id,
		AccountID: acct,
		At:        at,
		Actor:     actor,
		BotID:     cleanOptionalPtr(ev.BotID),
		RunID:     cleanOptionalPtr(ev.RunID),
		Action:    action,
		Kind:      cleanOptionalPtr(ev.Kind),
		Target:    cleanOptionalPtr(ev.Target),
		RuleID:    cleanOptionalPtr(ev.RuleID),
		Outcome:   outcome,
		HashPrev:  hashPrev,
	}
	row.Hash = approvals.ComputeAuditHash(hashPrev, row)

	if err := tx.Create(&row).Error; err != nil {
		return approvals.AuditEvent{}, fmt.Errorf("audit: insert audit event: %w", err)
	}
	return row, nil
}

func cleanOptionalPtr(p *string) *string {
	if p == nil {
		return nil
	}
	return OptionalStringPtr(*p)
}
